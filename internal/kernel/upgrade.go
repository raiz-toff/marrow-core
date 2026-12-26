package kernel

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	upgradeSpecJSONKey = "_marrow_upgrade_spec"
	defaultBackfillMax = 500
	upgradeCols        = `upgrade_id::text,target_branch_id,from_bundle_id,to_bundle_id,migration_bundle_id,status,cutover_start_snap,backfill_cursor_entity_id::text,pending_violations_count`
)

// FieldConstraintSpec declares a field-level validation rule enforced during schema upgrade.
type FieldConstraintSpec struct {
	KindID             string   `json:"kind_id"`
	Field              string   `json:"field"`
	Plane              string   `json:"plane"`
	ObservedConstraint string   `json:"observed_constraint"`
	Required           bool     `json:"required"`
	Min                *float64 `json:"min,omitempty"`
	Max                *float64 `json:"max,omitempty"`
	AllowedValues      []string `json:"allowed_values,omitempty"`
	IsSecretRef        bool     `json:"is_secret_ref,omitempty"`
	TargetKind         string   `json:"target_kind,omitempty"`
}

var secretRefURIRe = regexp.MustCompile(`^(?:vault|env|sops|k8s-secret)://[A-Za-z0-9._:/@=-]+$`)

func validateEntityFieldRules(ent EntityMutation, _ map[string]any, tbl KindTableRecord, extraSecrets map[string][]string) error {
	if ent.Op == "delete" {
		return nil
	}
	secretFields := make(map[string]bool)
	for _, c := range tbl.FieldConstraints {
		if c.IsSecretRef && (c.KindID == "" || c.KindID == ent.KindID) {
			secretFields[c.Field] = true
		}
	}
	for _, f := range extraSecrets[ent.KindID] {
		secretFields[f] = true
	}
	for f := range secretFields {
		if val, ok := ent.Fields[f]; ok && val != nil {
			if s, isStr := val.(string); !isStr || len(s) > 512 || !secretRefURIRe.MatchString(s) {
				return newCE("CONSTRAINT_VIOLATION", "domain_range", 0, ent.EntityID, "", "secret_ref must be a valid vault://, env://, sops://, or k8s-secret:// URI within 512 bytes.", "Store a secret_ref URI instead of plaintext.")
			}
		}
	}
	for _, c := range tbl.FieldConstraints {
		if (c.KindID != "" && c.KindID != ent.KindID) || (ent.Plane != "intended" && !(ent.Plane == "observed" && c.ObservedConstraint == "enforce")) {
			continue
		}
		val, present := ent.Fields[c.Field]
		if c.Required && ((ent.Op == "create" && val == nil) || (ent.Op == "update" && present && val == nil)) {
			return newCE("CONSTRAINT_VIOLATION", "required_field", 0, ent.EntityID, "", fmt.Sprintf("MISSING_REQUIRED_FIELD: %s.%s is required.", ent.KindID, c.Field), "Provide a non-null value for the required field.")
		}
		if present && val != nil {
			if code, msg, bad := evaluateFieldConstraint(c, val); bad {
				return newCE("CONSTRAINT_VIOLATION", "domain_range", 0, ent.EntityID, "", code+": "+msg, "Provide a value satisfying the declared field constraint.")
			}
		}
	}
	return nil
}

// MigrationRuleSpec declares a deterministic backfill transform or cycle gate.
type MigrationRuleSpec struct {
	Target string   `json:"target"`
	Plane  string   `json:"plane"`
	Op     string   `json:"op"`
	Value  any      `json:"value,omitempty"`
	Min    *float64 `json:"min,omitempty"`
	Max    *float64 `json:"max,omitempty"`
}

// UpgradeSpec configures a zero-downtime dual-write and backfill schema bundle upgrade.
type UpgradeSpec struct {
	TargetBranchID     int64
	FromBundleID       string
	ToBundlePlan       BundleDDLPlan
	FieldConstraints   []FieldConstraintSpec
	DAGBindings        []int64
	MigrationID        string
	MigrationKeyID     string
	MigrationPayload   []byte
	MigrationSignature []byte
	TrustedPubKeys     map[string]ed25519.PublicKey
	MigrationRules     []MigrationRuleSpec
}

// UpgradeRecord captures the persisted state of one schema_upgrades row.
type UpgradeRecord struct {
	UpgradeID              string `json:"upgrade_id"`
	TargetBranchID         int64  `json:"target_branch_id"`
	FromBundleID           string `json:"from_bundle_id"`
	ToBundleID             string `json:"to_bundle_id"`
	MigrationBundleID      string `json:"migration_bundle_id,omitempty"`
	Status                 string `json:"status"`
	CutoverStartSnap       int64  `json:"cutover_start_snap"`
	BackfillCursorEntityID string `json:"backfill_cursor_entity_id,omitempty"`
	PendingViolationsCount int64  `json:"pending_violations_count"`
}

// UpgradeViolation captures one persisted upgrade_violations row.
type UpgradeViolation struct {
	UpgradeID       string   `json:"upgrade_id"`
	EntityID        string   `json:"entity_id"`
	BindingID       int64    `json:"binding_id"`
	FieldOrRelation string   `json:"field_or_relation"`
	ErrorCode       string   `json:"error_code"`
	Actual          any      `json:"actual,omitempty"`
	WitnessPath     []string `json:"witness_path,omitempty"`
}

type persistedUpgradeSpec struct {
	FieldConstraints []FieldConstraintSpec `json:"field_constraints,omitempty"`
	DAGBindings      []int64               `json:"dag_bindings,omitempty"`
	MigrationRules   []MigrationRuleSpec   `json:"migration_rules,omitempty"`
}

func validateUpgradeSpec(spec UpgradeSpec) error {
	if spec.TargetBranchID < 0 || spec.FromBundleID == "" || spec.ToBundlePlan.BundleID == "" {
		return fmt.Errorf("invalid UpgradeSpec: target, from_bundle_id, and to_bundle_plan.bundle_id required")
	}
	for i, c := range spec.FieldConstraints {
		if c.KindID == "" || c.Field == "" || (c.Plane != "" && c.Plane != "intended" && c.Plane != "paired") || (c.ObservedConstraint != "" && c.ObservedConstraint != "warn_and_drift" && c.ObservedConstraint != "enforce") || (c.Min != nil && c.Max != nil && *c.Min > *c.Max) {
			return fmt.Errorf("invalid field_constraints[%d]", i)
		}
	}
	needsSig := false
	for i, r := range spec.MigrationRules {
		if r.Plane == "observed" {
			return newCE("OBSERVED_PLANE_MUTATION_FORBIDDEN", "migration", 0, "", "", fmt.Sprintf("rules[%d] cannot target observed plane", i), "Set rule plane to intended.")
		}
		if r.Op == "clamp_range" || r.Op == "set_default_if_null" {
			needsSig = true
			if r.Plane != "intended" {
				return newCE("INVALID_MIGRATION_PLANE", "migration", 0, "", "", fmt.Sprintf("rules[%d] %s requires plane=intended", i, r.Op), "Set plane to intended.")
			}
			if (r.Op == "clamp_range" && (r.Min == nil || r.Max == nil || *r.Min > *r.Max)) || (r.Op == "set_default_if_null" && r.Value == nil) {
				return fmt.Errorf("invalid rules[%d] %s parameters", i, r.Op)
			}
		} else if r.Op != "reject_on_cycle" {
			return fmt.Errorf("rules[%d] unsupported op %q", i, r.Op)
		}
	}
	if !needsSig && len(spec.MigrationSignature) == 0 {
		return nil
	}
	if len(spec.TrustedPubKeys) == 0 {
		return newCE("UNSIGNED_MIGRATION_RULE", "migration", 0, "", "", "TrustedPubKeys is empty", "Provide trusted Ed25519 public keys.")
	}
	pub, ok := spec.TrustedPubKeys[spec.MigrationKeyID]
	if !ok || len(pub) != ed25519.PublicKeySize {
		return newCE("MIGRATION_SIGNATURE_INVALID", "migration", 0, "", "", fmt.Sprintf("unknown Ed25519 key %q", spec.MigrationKeyID), "Register key in TrustedPubKeys.")
	}
	if len(spec.MigrationSignature) != ed25519.SignatureSize || len(spec.MigrationPayload) == 0 {
		return newCE("UNSIGNED_MIGRATION_RULE", "migration", 0, "", "", "missing payload or 64-byte signature", "Sign migration payload with Ed25519.")
	}
	if !ed25519.Verify(pub, spec.MigrationPayload, spec.MigrationSignature) {
		return newCE("MIGRATION_SIGNATURE_INVALID", "migration", 0, "", "", "Ed25519 signature verification failed", "Re-sign MigrationPayload.")
	}
	trimmed, pr := bytes.TrimSpace(spec.MigrationPayload), []MigrationRuleSpec{}
	var err error
	if len(trimmed) > 0 && trimmed[0] == '[' {
		err = json.Unmarshal(trimmed, &pr)
	} else {
		var env struct {
			Rules []MigrationRuleSpec `json:"rules"`
		}
		err, pr = json.Unmarshal(trimmed, &env), env.Rules
	}
	ab, ae := json.Marshal(append([]MigrationRuleSpec{}, pr...))
	bb, be := json.Marshal(append([]MigrationRuleSpec{}, spec.MigrationRules...))
	if err != nil || ae != nil || be != nil || !bytes.Equal(ab, bb) {
		return newCE("MIGRATION_PAYLOAD_MISMATCH", "migration", 0, "", "", "MigrationPayload rules differ from MigrationRules", "Sign matching MigrationRules.")
	}
	return nil
}

func toFloat64(v any) (float64, bool) {
	if v == nil || v == true || v == false {
		return 0, false
	}
	b, err := json.Marshal(v)
	var f float64
	return f, err == nil && len(b) > 0 && b[0] != '"' && json.Unmarshal(b, &f) == nil
}
func coerceNumericLike(val, ref any) any {
	f, ok := toFloat64(val)
	if !ok {
		return val
	}
	if _, isI32 := ref.(int32); isI32 {
		return int32(f)
	}
	if _, isF := ref.(float64); !isF && math.Trunc(f) == f {
		return int64(f)
	}
	return f
}
func evaluateFieldConstraint(c FieldConstraintSpec, val any) (string, string, bool) {
	if val == nil {
		return "MISSING_REQUIRED_FIELD", fmt.Sprintf("required field %s.%s is missing", c.KindID, c.Field), c.Required
	}
	if c.Min != nil || c.Max != nil {
		if n, ok := toFloat64(val); !ok || (c.Min != nil && n < *c.Min) || (c.Max != nil && n > *c.Max) {
			return "RANGE_VIOLATION", fmt.Sprintf("field %s.%s value %v violates numeric bounds", c.KindID, c.Field, val), true
		}
	}
	if len(c.AllowedValues) > 0 && !slices.Contains(c.AllowedValues, fmt.Sprint(val)) {
		return "INVALID_ENUM_VALUE", fmt.Sprintf("field %s.%s value %v is not allowed", c.KindID, c.Field, val), true
	}
	return "", "", false
}
func applyRulesToIntendedRow(kindID string, cols []string, row map[string]any, rules []MigrationRuleSpec) int {
	changed := 0
	for _, r := range rules {
		if r.Plane != "intended" || (r.Op != "set_default_if_null" && r.Op != "clamp_range") {
			continue
		}
		for _, col := range cols {
			idx := strings.LastIndexByte(r.Target, '.')
			if !(r.Target == col || r.Target == kindID+"."+col || (idx > 0 && r.Target[idx+1:] == col && (r.Target[:idx] == kindID || strings.HasSuffix(kindID, "."+r.Target[:idx])))) {
				continue
			}
			cur := row[col]
			if r.Op == "set_default_if_null" && cur == nil {
				row[col], changed = coerceNumericLike(r.Value, cur), changed+1
			} else if r.Op == "clamp_range" && cur != nil && r.Min != nil && r.Max != nil {
				if n, ok := toFloat64(cur); ok {
					if cl := math.Min(math.Max(n, *r.Min), *r.Max); cl != n {
						row[col], changed = coerceNumericLike(cl, cur), changed+1
					}
				}
			}
		}
	}
	return changed
}

// StartSchemaUpgrade validates and registers ToBundlePlan, verifies branch pin, and opens dual_write_backfill.
func (s *PGStore) StartSchemaUpgrade(ctx context.Context, spec UpgradeSpec) (UpgradeRecord, error) {
	if err := firstErr(validateUpgradeSpec(spec), s.ApplyBundleDDL(ctx, spec.ToBundlePlan)); err != nil {
		return UpgradeRecord{}, err
	}
	specJSON, pErr := json.Marshal(persistedUpgradeSpec{spec.FieldConstraints, spec.DAGBindings, spec.MigrationRules})
	digests := spec.ToBundlePlan.PackDigests
	if digests == nil {
		digests = map[string]string{}
	}
	digestsJSON, dErr := json.Marshal(digests)
	compat := map[bool]string{true: spec.ToBundlePlan.CompatibilityClass, false: "additive_compatible"}[spec.ToBundlePlan.CompatibilityClass != ""]
	upgradeID, uErr := newUUIDv7String()
	tx, tErr := s.pool.Begin(ctx)
	if err := firstErr(pErr, dErr, uErr, tErr); err != nil {
		return UpgradeRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := execTx(ctx, tx, `INSERT INTO schema_bundles (bundle_id,pack_manifest_digests,compatibility_class) VALUES ($1,$2::jsonb||jsonb_build_object($4::text,$5::jsonb),$3) ON CONFLICT (bundle_id) DO UPDATE SET pack_manifest_digests=schema_bundles.pack_manifest_digests||jsonb_build_object($4::text,$5::jsonb)`,
		spec.ToBundlePlan.BundleID, digestsJSON, compat, upgradeSpecJSONKey, specJSON); err != nil {
		return UpgradeRecord{}, err
	}
	branch, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, spec.TargetBranchID))
	if err != nil {
		return UpgradeRecord{}, err
	}
	if branch.PinnedSchemaBundleID != spec.FromBundleID {
		return UpgradeRecord{}, newCE("SCHEMA_INCOMPATIBLE", "schema_upgrade", 0, "", "", fmt.Sprintf("branch %d pinned to %q, expected %q", branch.BranchID, branch.PinnedSchemaBundleID, spec.FromBundleID), "Verify FromBundleID matches target branch pin.")
	}
	var migID *string
	if spec.MigrationID != "" {
		migID = &spec.MigrationID
	}
	rec, err := scanUpgradeRecord(tx.QueryRow(ctx, `INSERT INTO schema_upgrades (upgrade_id,target_branch_id,from_bundle_id,to_bundle_id,migration_bundle_id,status,cutover_start_snap,backfill_cursor_entity_id,pending_violations_count) VALUES ($1::uuid,$2,$3,$4,$5,'dual_write_backfill',$6,NULL,0) RETURNING `+upgradeCols,
		upgradeID, spec.TargetBranchID, spec.FromBundleID, spec.ToBundlePlan.BundleID, migID, branch.LastSnapshotSeq))
	return rec, firstErr(err, tx.Commit(ctx))
}

func (s *PGStore) lockUpgradeTx(ctx context.Context, upgradeID string) (pgx.Tx, BranchRecord, UpgradeRecord, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, BranchRecord{}, UpgradeRecord{}, err
	}
	var tid int64
	var br BranchRecord
	var upg UpgradeRecord
	if err = tx.QueryRow(ctx, `SELECT target_branch_id FROM schema_upgrades WHERE upgrade_id=$1::uuid`, upgradeID).Scan(&tid); err == nil {
		if br, err = scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id=$1 FOR UPDATE`, tid)); err == nil {
			if upg, err = scanUpgradeRecord(tx.QueryRow(ctx, `SELECT `+upgradeCols+` FROM schema_upgrades WHERE upgrade_id=$1::uuid FOR UPDATE`, upgradeID)); err == nil {
				return tx, br, upg, nil
			}
		}
	}
	_ = tx.Rollback(context.WithoutCancel(ctx))
	return nil, BranchRecord{}, UpgradeRecord{}, err
}
func scanUpgradeRecord(row pgx.Row) (UpgradeRecord, error) {
	var r UpgradeRecord
	var mig, cur *string
	err := row.Scan(&r.UpgradeID, &r.TargetBranchID, &r.FromBundleID, &r.ToBundleID, &mig, &r.Status, &r.CutoverStartSnap, &cur, &r.PendingViolationsCount)
	if mig != nil {
		r.MigrationBundleID = *mig
	}
	if cur != nil {
		r.BackfillCursorEntityID = *cur
	}
	return r, err
}
func loadPersistedUpgradeSpecTx(ctx context.Context, tx pgx.Tx, bundleID string) (persistedUpgradeSpec, bool, error) {
	var raw []byte
	if err := tx.QueryRow(ctx, `SELECT pack_manifest_digests->$2 FROM schema_bundles WHERE bundle_id=$1`, bundleID, upgradeSpecJSONKey).Scan(&raw); errors.Is(err, pgx.ErrNoRows) || (err == nil && len(raw) == 0) {
		return persistedUpgradeSpec{}, false, nil
	} else if err != nil {
		return persistedUpgradeSpec{}, false, err
	}
	var spec persistedUpgradeSpec
	err := json.Unmarshal(raw, &spec)
	return spec, err == nil && (len(spec.FieldConstraints) > 0 || len(spec.DAGBindings) > 0 || len(spec.MigrationRules) > 0), err
}
func upsertViolationTx(ctx context.Context, tx pgx.Tx, v UpgradeViolation, update bool) error {
	actualJSON, _ := json.Marshal(walkValue(v.Actual, true))
	var witnessJSON []byte
	if len(v.WitnessPath) > 0 {
		witnessJSON, _ = json.Marshal(v.WitnessPath)
	}
	clause := map[bool]string{true: `DO UPDATE SET error_code=EXCLUDED.error_code,actual=EXCLUDED.actual,witness_path=EXCLUDED.witness_path`, false: `DO NOTHING`}[update]
	return execTx(ctx, tx, `INSERT INTO upgrade_violations (upgrade_id,entity_id,binding_id,field_or_relation,error_code,actual,witness_path) VALUES ($1::uuid,$2::uuid,$3,$4,$5,$6::jsonb,$7::jsonb) ON CONFLICT (upgrade_id,entity_id,binding_id,field_or_relation) `+clause, v.UpgradeID, v.EntityID, v.BindingID, v.FieldOrRelation, v.ErrorCode, actualJSON, witnessJSON)
}

func evalFieldConstraintsForEntityTx(ctx context.Context, tx pgx.Tx, br BranchRecord, snap int64, kid, eid string, tbl KindTableRecord, cs []FieldConstraintSpec, onViol func(plane, field, code, msg string, actual any) error) error {
	var intRow, obsRow map[string]any
	var err error
	iDone, oDone := false, false
	for _, c := range cs {
		if c.KindID != kid {
			continue
		}
		if !iDone {
			intRow, err = readPlaneRowTx(ctx, tx, br, snap, kid, eid, "intended", tbl.SpecTable, tbl.SpecColumns)
			iDone = true
		}
		if err == nil && intRow != nil {
			if code, msg, bad := evaluateFieldConstraint(c, intRow[c.Field]); bad {
				err = onViol("intended", c.Field, code, msg, intRow[c.Field])
			}
		}
		if err == nil && c.Plane == "paired" && c.ObservedConstraint == "enforce" {
			if !oDone {
				obsRow, err = readPlaneRowTx(ctx, tx, br, snap, kid, eid, "observed", tbl.ObsTable, tbl.ObsColumns)
				oDone = true
			}
			if err == nil && obsRow != nil {
				if code, msg, bad := evaluateFieldConstraint(c, obsRow[c.Field]); bad {
					err = onViol("observed", c.Field, code, msg, obsRow[c.Field])
				}
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func loadLiveEntitiesAndTablesTx(ctx context.Context, tx pgx.Tx, branchID int64, cursor string, limit int) ([][2]string, map[string]KindTableRecord, error) {
	var curArg *string
	if cursor != "" {
		curArg = &cursor
	}
	q, args := `SELECT entity_id::text,kind_id FROM entity_index WHERE branch_id=$1 AND upper_inf(sys_range) AND ($2::uuid IS NULL OR entity_id>$2::uuid) ORDER BY entity_id ASC`, []any{branchID, curArg}
	if limit > 0 {
		q, args = q+` LIMIT $3`, append(args, limit)
	}
	rows, err := tx.Query(ctx, q, args...)
	var id, kid string
	var ents []EntityMutation
	var out [][2]string
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&id, &kid}, func() error {
			out, ents = append(out, [2]string{id, kid}), append(ents, EntityMutation{KindID: kid})
			return nil
		})
	}
	kt, kErr := loadKindTablesTx(ctx, tx, ents)
	return out, kt, firstErr(err, kErr)
}

func checkDAGCycleTx(ctx context.Context, tx pgx.Tx, srcBr, tgtBr BranchRecord, snap, bindingID int64, sk []byte, srcID, dstID string) (bool, []string, error) {
	if srcID == dstID {
		return true, []string{srcID, dstID}, nil
	}
	if srcBr.BranchID == tgtBr.BranchID {
		var cyclic bool
		if err := tx.QueryRow(ctx, `WITH RECURSIVE reach(node_id) AS (SELECT $1::uuid UNION SELECT e.dst_id FROM constraint_dag_edges e JOIN reach r ON e.src_id=r.node_id WHERE e.branch_id=$2 AND e.binding_id=$3 AND e.scope_key=$4 AND upper_inf(e.sys_range)), bounded AS (SELECT node_id FROM reach LIMIT $5) SELECT COALESCE(bool_or(node_id=$6::uuid),false) FROM bounded`, dstID, srcBr.BranchID, bindingID, sk, defaultMaxTraversalNodes+1, srcID).Scan(&cyclic); err != nil || !cyclic {
			return false, nil, err
		}
		path, _ := findDAGWitnessPathTx(ctx, tx, srcBr, snap, bindingID, sk, srcID, dstID, defaultMaxWitnessHops)
		return true, path, nil
	}
	rows, err := tx.Query(ctx, `SELECT d.src_id::text,d.dst_id::text FROM constraint_dag_edges d WHERE d.branch_id=$1 AND d.binding_id=$2 AND d.scope_key=$3 AND upper_inf(d.sys_range) UNION SELECT m.src_id::text,m.dst_id::text FROM constraint_dag_edges m WHERE m.branch_id=$4 AND m.binding_id=$2 AND m.scope_key=$3 AND upper_inf(m.sys_range) AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id=$1 AND o.binding_id=$2 AND o.entity_id=m.edge_id AND o.last_override_kind='deleted')`, srcBr.BranchID, bindingID, sk, tgtBr.BranchID)
	adj, u, v := map[string][]string{}, "", ""
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&u, &v}, func() error { adj[u] = append(adj[u], v); return nil })
	}
	for parent, queue := map[string]string{dstID: ""}, []string{dstID}; err == nil && len(queue) > 0 && len(parent) <= defaultMaxTraversalNodes; {
		cur := queue[0]
		queue = queue[1:]
		for _, nxt := range adj[cur] {
			if _, seen := parent[nxt]; !seen {
				if parent[nxt] = cur; nxt == srcID {
					path := []string{srcID}
					for n := srcID; parent[n] != ""; n = parent[n] {
						path = append(path, parent[n])
					}
					slices.Reverse(path)
					return true, append([]string{srcID}, path...), nil
				}
				queue = append(queue, nxt)
			}
		}
	}
	return false, nil, err
}

func evalStoredDAGCyclesTx(ctx context.Context, tx pgx.Tx, srcBr, tgtBr BranchRecord, bindings []int64, srcEntity string, onCycle func(edgeID string, bindingID int64, path []string) error) error {
	q, args := `SELECT binding_id,scope_key,edge_id::text,src_id::text,dst_id::text FROM constraint_dag_edges WHERE branch_id=$1 AND binding_id=ANY($2::bigint[]) AND upper_inf(sys_range)`, []any{srcBr.BranchID, bindings}
	if srcEntity != "" {
		q, args = q+` AND src_id=$3::uuid`, append(args, srcEntity)
	}
	rows, err := tx.Query(ctx, q+` ORDER BY binding_id ASC,edge_id ASC`, args...)
	type dRec struct {
		b       int64
		k       []byte
		e, s, d string
	}
	var cur dRec
	var list []dRec
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&cur.b, &cur.k, &cur.e, &cur.s, &cur.d}, func() error { list = append(list, cur); return nil })
	}
	for _, er := range list {
		cyclic, path, cErr := checkDAGCycleTx(ctx, tx, srcBr, tgtBr, srcBr.LastSnapshotSeq, er.b, er.k, er.s, er.d)
		if err = firstErr(err, cErr); err == nil && cyclic {
			err = onCycle(er.e, er.b, path)
		}
	}
	return err
}

func evalActiveUpgradesDualWriteTx(ctx context.Context, tx pgx.Tx, target BranchRecord, newSnapSeq int64, entities []EntityMutation, edges []DAGEdgeWrite) error {
	rows, err := tx.Query(ctx, `SELECT upgrade_id::text,to_bundle_id,status FROM schema_upgrades WHERE target_branch_id=$1 AND status IN ('dual_write_backfill','ready_to_cutover') ORDER BY created_at ASC,upgrade_id ASC`, target.BranchID)
	var id, toB, st string
	var active [][3]string
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&id, &toB, &st}, func() error { active = append(active, [3]string{id, toB, st}); return nil })
	}
	if err != nil || len(active) == 0 {
		return err
	}
	kindTables, err := loadKindTablesTx(ctx, tx, entities)
	touched := uniqueEntityKeys(entities)
	for _, u := range active {
		spec, ok, sErr := loadPersistedUpgradeSpecTx(ctx, tx, u[1])
		if err = firstErr(err, sErr); err != nil {
			return err
		}
		if ok {
			for _, ek := range touched {
				err = firstErr(execTx(ctx, tx, `DELETE FROM upgrade_violations WHERE upgrade_id=$1::uuid AND entity_id=$2::uuid AND binding_id=0`, u[0], ek.entityID),
					evalFieldConstraintsForEntityTx(ctx, tx, target, newSnapSeq, ek.kindID, ek.entityID, kindTables[ek.kindID], spec.FieldConstraints, func(p, f, c, _ string, a any) error {
						return upsertViolationTx(ctx, tx, UpgradeViolation{UpgradeID: u[0], EntityID: ek.entityID, FieldOrRelation: map[bool]string{true: "observed." + f, false: f}[p == "observed"], ErrorCode: c, Actual: a}, true)
					}))
				if err != nil {
					return err
				}
			}
			for _, e := range edges {
				if !slices.Contains(spec.DAGBindings, e.BindingID) {
					continue
				}
				if e.Op == "delete" {
					err = execTx(ctx, tx, `DELETE FROM upgrade_violations WHERE upgrade_id=$1::uuid AND entity_id=$2::uuid AND binding_id=$3`, u[0], e.EdgeID, e.BindingID)
				} else if sk, skErr := EncodeScopeKey(e.NamespaceID, e.ScopeValues); skErr != nil {
					err = skErr
				} else if cyc, path, cErr := checkDAGCycleTx(ctx, tx, target, target, newSnapSeq, e.BindingID, sk, e.SrcID, e.DstID); cErr != nil {
					err = cErr
				} else if cyc {
					err = upsertViolationTx(ctx, tx, UpgradeViolation{UpgradeID: u[0], EntityID: e.EdgeID, BindingID: e.BindingID, FieldOrRelation: "dag_acyclic", ErrorCode: "CYCLE_DETECTED", WitnessPath: path}, true)
				}
				if err != nil {
					return err
				}
			}
		}
		var count int64
		if err = tx.QueryRow(ctx, `SELECT count(*) FROM upgrade_violations WHERE upgrade_id=$1::uuid`, u[0]).Scan(&count); err != nil {
			return err
		}
		nextSt := map[bool]string{true: "dual_write_backfill", false: u[2]}[u[2] == "ready_to_cutover" && count > 0]
		if err = execTx(ctx, tx, `UPDATE schema_upgrades SET pending_violations_count=$1,status=$2 WHERE upgrade_id=$3::uuid`, count, nextSt, u[0]); err != nil {
			return err
		}
	}
	return nil
}

// RunUpgradeBackfillBatch migrates and validates up to maxRows (1..500) live entities on the target branch.
func (s *PGStore) RunUpgradeBackfillBatch(ctx context.Context, upgradeID string, maxRows int) (UpgradeRecord, int, error) {
	if maxRows <= 0 || maxRows > defaultBackfillMax {
		maxRows = defaultBackfillMax
	}
	tx, br, upg, err := s.lockUpgradeTx(ctx, upgradeID)
	if err != nil {
		return UpgradeRecord{}, 0, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if upg.Status == "committed" || upg.Status == "aborted" {
		return UpgradeRecord{}, 0, fmt.Errorf("upgrade %s status %q rejects backfill", upgradeID, upg.Status)
	}
	spec, _, sErr := loadPersistedUpgradeSpecTx(ctx, tx, upg.ToBundleID)
	batch, kt, lErr := loadLiveEntitiesAndTablesTx(ctx, tx, br.BranchID, upg.BackfillCursorEntityID, maxRows)
	if err = firstErr(sErr, lErr); err != nil {
		return UpgradeRecord{}, 0, err
	}
	nextCur := upg.BackfillCursorEntityID
	for _, item := range batch {
		nextCur = item[0]
		eid, kid, tbl := item[0], item[1], kt[item[1]]
		qTbl, qErr := QuoteIdentifier(tbl.SpecTable)
		if qErr != nil {
			return UpgradeRecord{}, 0, qErr
		}
		var lowerSeq int64
		lErr := tx.QueryRow(ctx, fmt.Sprintf(`SELECT lower("sys_range") FROM %s WHERE "branch_id"=$1 AND "entity_id"=$2::uuid AND upper_inf("sys_range") LIMIT 1`, qTbl), br.BranchID, eid).Scan(&lowerSeq)
		if lErr != nil && !errors.Is(lErr, pgx.ErrNoRows) {
			return UpgradeRecord{}, 0, lErr
		}
		if lErr == nil && lowerSeq > upg.CutoverStartSnap {
			continue
		}
		if lErr == nil && len(spec.MigrationRules) > 0 {
			if row, _, rErr := queryPlaneRowAtTx(ctx, tx, br.BranchID, br.LastSnapshotSeq, eid, tbl.SpecTable, tbl.SpecColumns); rErr != nil {
				return UpgradeRecord{}, 0, rErr
			} else if applyRulesToIntendedRow(kid, tbl.SpecColumns, row, spec.MigrationRules) > 0 {
				if err = writeBackfillIntendedRowTx(ctx, tx, br.BranchID, br.LastSnapshotSeq, lowerSeq, eid, tbl.SpecTable, tbl.SpecColumns, row); err != nil {
					return UpgradeRecord{}, 0, err
				}
			}
		}
		err = evalFieldConstraintsForEntityTx(ctx, tx, br, br.LastSnapshotSeq, kid, eid, tbl, spec.FieldConstraints, func(p, f, c, _ string, a any) error {
			return upsertViolationTx(ctx, tx, UpgradeViolation{UpgradeID: upg.UpgradeID, EntityID: eid, FieldOrRelation: map[bool]string{true: "observed." + f, false: f}[p == "observed"], ErrorCode: c, Actual: a}, false)
		})
		if err == nil && len(spec.DAGBindings) > 0 {
			err = evalStoredDAGCyclesTx(ctx, tx, br, br, spec.DAGBindings, eid, func(edge string, bID int64, path []string) error {
				return upsertViolationTx(ctx, tx, UpgradeViolation{UpgradeID: upg.UpgradeID, EntityID: edge, BindingID: bID, FieldOrRelation: "dag_acyclic", ErrorCode: "CYCLE_DETECTED", WitnessPath: path}, false)
			})
		}
		if err != nil {
			return UpgradeRecord{}, 0, err
		}
	}
	var count int64
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM upgrade_violations WHERE upgrade_id=$1::uuid`, upg.UpgradeID).Scan(&count); err != nil {
		return UpgradeRecord{}, 0, err
	}
	nextSt := upg.Status
	if len(batch) < maxRows {
		nextSt = map[bool]string{true: "ready_to_cutover", false: "failed_violations"}[count == 0]
	}
	var curOut *string
	if nextCur != "" {
		curOut = &nextCur
	}
	upd, err := scanUpgradeRecord(tx.QueryRow(ctx, `UPDATE schema_upgrades SET backfill_cursor_entity_id=$1::uuid,pending_violations_count=$2,status=$3 WHERE upgrade_id=$4::uuid RETURNING `+upgradeCols, curOut, count, nextSt, upg.UpgradeID))
	return upd, len(batch), firstErr(err, tx.Commit(ctx))
}

func writeBackfillIntendedRowTx(ctx context.Context, tx pgx.Tx, branchID, snapSeq, lowerSeq int64, entityID, tableName string, cols []string, row map[string]any) error {
	qTbl, err := QuoteIdentifier(tableName)
	if err != nil {
		return err
	}
	if lowerSeq >= snapSeq {
		sets, args := make([]string, 0, len(cols)), []any{branchID, entityID}
		for _, c := range cols {
			qCol, qErr := QuoteIdentifier(c)
			if qErr != nil {
				return qErr
			}
			args, sets = append(args, row[c]), append(sets, fmt.Sprintf(`%s=$%d`, qCol, len(args)+1))
		}
		return execTx(ctx, tx, fmt.Sprintf(`UPDATE %s SET %s WHERE "branch_id"=$1 AND "entity_id"=$2::uuid AND upper_inf("sys_range")`, qTbl, strings.Join(sets, ",")), args...)
	}
	return firstErr(execTx(ctx, tx, fmt.Sprintf(`UPDATE %s SET "sys_range"=int8range(lower("sys_range"),$1,'[)') WHERE "branch_id"=$2 AND "entity_id"=$3::uuid AND upper_inf("sys_range")`, qTbl), snapSeq, branchID, entityID),
		insertEntityPhaseBTx(ctx, tx, branchID, snapSeq, EntityMutation{Op: "update", NamespaceID: defaultNamespaceID, EntityID: entityID, Fields: row}, tableName, cols, nil))
}

// CutoverSchemaUpgrade switches branches.pinned_schema_bundle_id atomically when 0 violations remain.
func (s *PGStore) CutoverSchemaUpgrade(ctx context.Context, upgradeID string) (UpgradeRecord, error) {
	nowUTC := time.Now().UTC()
	if err := s.ensureTodayOutboxPartition(ctx, nowUTC); err != nil {
		return UpgradeRecord{}, err
	}
	tx, br, upg, err := s.lockUpgradeTx(ctx, upgradeID)
	if err != nil {
		return UpgradeRecord{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if upg.Status == "committed" || upg.Status == "aborted" {
		return UpgradeRecord{}, fmt.Errorf("upgrade %s status %q cannot cut over", upgradeID, upg.Status)
	}
	if upg.Status == "dual_write_backfill" {
		var curArg *string
		if upg.BackfillCursorEntityID != "" {
			curArg = &upg.BackfillCursorEntityID
		}
		var rem bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entity_index WHERE branch_id=$1 AND upper_inf(sys_range) AND ($2::uuid IS NULL OR entity_id>$2::uuid))`, br.BranchID, curArg).Scan(&rem); err != nil || rem {
			if err != nil {
				return UpgradeRecord{}, err
			}
			return UpgradeRecord{}, newCE("BACKFILL_INCOMPLETE", "schema_upgrade", 0, "", "", "backfill incomplete", "Run backfill batches to completion.")
		}
	}
	var count int64
	if err = tx.QueryRow(ctx, `SELECT count(*) FROM upgrade_violations WHERE upgrade_id=$1::uuid`, upg.UpgradeID).Scan(&count); err != nil {
		return UpgradeRecord{}, err
	}
	if count > 0 {
		failed, fErr := scanUpgradeRecord(tx.QueryRow(ctx, `UPDATE schema_upgrades SET status='failed_violations',pending_violations_count=$1 WHERE upgrade_id=$2::uuid RETURNING `+upgradeCols, count, upg.UpgradeID))
		if err = firstErr(fErr, tx.Commit(ctx)); err != nil {
			return UpgradeRecord{}, err
		}
		return failed, newCE("SCHEMA_INCOMPATIBLE", "schema_upgrade", 0, "", "", fmt.Sprintf("cutover blocked: %d violation(s) remain", count), "Fix violating rows and retry.")
	}
	newSnap := br.LastSnapshotSeq + 1
	provUUID, pErr := newUUIDv7String()
	evUUID, eErr := newUUIDv7String()
	provID, snapID := "prov_"+provUUID, fmt.Sprintf("%d@%d", br.BranchID, newSnap)
	summary, _ := json.Marshal(map[string]any{"upgrade_id": upg.UpgradeID, "from_bundle_id": upg.FromBundleID, "to_bundle_id": upg.ToBundleID, "snapshot_id": snapID})
	sum := sha256.Sum256(summary)
	outboxSeq, oErr := nextOutboxSeqAndNotifyTx(ctx, tx, br.BranchID)
	parentSnap := br.LastSnapshotSeq
	if err = firstErr(pErr, eErr, oErr,
		execTx(ctx, tx, `UPDATE branches SET pinned_schema_bundle_id=$1,last_snapshot_seq=$2 WHERE branch_id=$3`, upg.ToBundleID, newSnap, br.BranchID),
		execTx(ctx, tx, `INSERT INTO snapshots (branch_id,snapshot_seq,parent_snapshot_seq,schema_bundle_id,commit_plane,provenance_id) VALUES ($1,$2,$3,$4,'schema',$5)`, br.BranchID, newSnap, parentSnap, upg.ToBundleID, provID),
		insertProvenanceChainedTx(ctx, tx, provenanceInsert{
			provenanceID:      provID,
			branchID:          br.BranchID,
			snapshotSeq:       newSnap,
			parentSnapshotSeq: &parentSnap,
			principalID:       "system",
			principalType:     "system",
			schemaBundleID:    upg.ToBundleID,
			causalRequestID:   "upgrade:" + upg.UpgradeID,
			diffDigest:        sum[:],
			diffSummary:       summary,
			committedAt:       nowUTC,
		}),
		execTx(ctx, tx, `INSERT INTO outbox_events (`+outboxCols+`) VALUES ($1::date,$2::bigint,$3,0,$4,$5::uuid,'schema.upgraded',$6,'system',$7,ARRAY['schema'],ARRAY[]::uuid[],$8::jsonb,$9)`, nowUTC.Format("2006-01-02"), br.BranchID, newSnap, outboxSeq, evUUID, upg.ToBundleID, "upgrade:"+upg.UpgradeID, summary, nowUTC),
	); err != nil {
		return UpgradeRecord{}, err
	}
	done, err := scanUpgradeRecord(tx.QueryRow(ctx, `UPDATE schema_upgrades SET status='committed',pending_violations_count=0 WHERE upgrade_id=$1::uuid RETURNING `+upgradeCols, upg.UpgradeID))
	return done, firstErr(err, tx.Commit(ctx))
}

// ListUpgradeViolations returns all persisted upgrade_violations for upgradeID.
func (s *PGStore) ListUpgradeViolations(ctx context.Context, upgradeID string) ([]UpgradeViolation, error) {
	rows, err := s.pool.Query(ctx, `SELECT upgrade_id::text,entity_id::text,binding_id,field_or_relation,error_code,actual,witness_path FROM upgrade_violations WHERE upgrade_id=$1::uuid ORDER BY entity_id ASC,binding_id ASC,field_or_relation ASC`, upgradeID)
	var out []UpgradeViolation
	var v UpgradeViolation
	var actRaw, witRaw []byte
	if err == nil {
		_, err = pgx.ForEachRow(rows, []any{&v.UpgradeID, &v.EntityID, &v.BindingID, &v.FieldOrRelation, &v.ErrorCode, &actRaw, &witRaw}, func() error {
			rec := v
			_ = json.Unmarshal(actRaw, &rec.Actual)
			_ = json.Unmarshal(witRaw, &rec.WitnessPath)
			out = append(out, rec)
			return nil
		})
	}
	return out, err
}

func evalSchemaDeltaConflictsTx(ctx context.Context, tx pgx.Tx, source, target BranchRecord, secretFields map[string][]string) ([]MergeConflict, error) {
	spec, ok, err := loadPersistedUpgradeSpecTx(ctx, tx, target.PinnedSchemaBundleID)
	if err != nil || !ok {
		return nil, err
	}
	ents, kt, err := loadLiveEntitiesAndTablesTx(ctx, tx, source.BranchID, "", 0)
	var conflicts []MergeConflict
	for _, item := range ents {
		if err != nil {
			return nil, err
		}
		eid, kid := item[0], item[1]
		err = evalFieldConstraintsForEntityTx(ctx, tx, source, source.LastSnapshotSeq, kid, eid, kt[kid], spec.FieldConstraints, func(p, f, c, msg string, a any) error {
			conflicts = append(conflicts, MergeConflict{Kind: "schema_delta_violation", EntityID: eid, KindID: kid, Plane: p, Field: f, SourceValue: walkValue(maskSecretValue(kid, f, a, secretFields), true), Message: c + ": " + msg, FixHint: "Update entity to satisfy target schema bundle."})
			return nil
		})
	}
	if err == nil && len(spec.DAGBindings) > 0 {
		err = evalStoredDAGCyclesTx(ctx, tx, source, target, spec.DAGBindings, "", func(edge string, _ int64, path []string) error {
			w := strings.Join(path, "->")
			conflicts = append(conflicts, MergeConflict{Kind: "schema_delta_violation", EntityID: edge, Plane: "intended", Field: "dag_acyclic", WitnessID: w, Message: "CYCLE_DETECTED: " + w, FixHint: "Remove or reroute an edge on the cycle path."})
			return nil
		})
	}
	sort.Slice(conflicts, func(i, j int) bool {
		a, b := conflicts[i], conflicts[j]
		return a.Kind+a.KindID+a.EntityID+a.Plane+a.Field+a.WitnessID < b.Kind+b.KindID+b.EntityID+b.Plane+b.Field+b.WitnessID
	})
	return conflicts, err
}
