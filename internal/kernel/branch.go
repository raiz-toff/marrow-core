package kernel

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	defaultHotPinTTL = 4 * time.Hour
	maxHotPinTTL     = 6 * time.Hour
	branchCols       = `branch_id, name, parent_branch_id, base_snapshot_seq, pinned_schema_bundle_id, status, pin_state, last_snapshot_seq, last_intended_seq, last_observed_seq, hot_pin_expires_at`
	outboxCols       = `partition_date, branch_id, snapshot_seq, event_idx, outbox_seq, event_id, event_type, schema_bundle_id, principal_id, causal_request_id, changed_planes, entity_refs, payload_json, occurred_at`
)

type BranchSpec struct {
	BranchID       int64
	Name           string
	ParentBranchID int64
	HotPinTTL      time.Duration
}

type BranchRecord struct {
	BranchID             int64
	Name                 string
	ParentBranchID       *int64
	BaseSnapshotSeq      int64
	PinnedSchemaBundleID string
	Status               string
	PinState             string
	LastSnapshotSeq      int64
	LastIntendedSeq      int64
	LastObservedSeq      int64
	HotPinExpiresAt      *time.Time
}

type EntityMutation struct {
	Op                string // "create", "update", or "delete"
	NamespaceID       string // UUID; empty defaults to defaultNamespaceID
	KindID            string
	EntityID          string // UUIDv7
	Plane             string // "intended" or "observed"
	TemplateOriginRef string // optional "<pack_id>@<ver>/<blueprint_id>" audit tag
	Fields            map[string]any
	Slots             []SlotWrite
}

type MutationBatch struct {
	BranchID        int64
	CommitPlane     string // "intended" or "observed"
	PrincipalID     string
	ActorID         string
	PrincipalType   string // "human", "agent", "reconciler", or "system"
	CausalRequestID string
	ProposalID      string
	Entities        []EntityMutation
	DAGEdges        []DAGEdgeWrite
	Relations       []RelationEdge
	SecretFields    map[string][]string
}

type CommitReceipt struct {
	BranchID     int64
	SnapshotSeq  int64
	SnapshotID   string // "<branch_id>@<snapshot_seq>"
	ProvenanceID string // "prov_<uuidv7>"
	OutboxSeq    *int64 // gapless non-nil ONLY when BranchID == 0; nil when BranchID > 0
	DriftIDs     []string
}

type EntityView struct {
	BranchID          int64
	NamespaceID       string
	KindID            string
	EntityID          string
	TemplateOriginRef string
	SnapshotSeq       int64
	Intended          map[string]any
	Observed          map[string]any
}

func (s *PGStore) CreateBranch(ctx context.Context, spec BranchSpec) (BranchRecord, error) {
	if err := validateBranchSpec(spec); err != nil {
		return BranchRecord{}, err
	}
	ttl := map[bool]time.Duration{true: spec.HotPinTTL, false: defaultHotPinTTL}[spec.HotPinTTL != 0]
	rec, err := scanBranchRecord(s.pool.QueryRow(ctx, `INSERT INTO branches (`+branchCols+`) SELECT $1,$2,branch_id,last_snapshot_seq,pinned_schema_bundle_id,'open','pinned',0,0,0,$4 FROM branches WHERE branch_id=$3 RETURNING `+branchCols, spec.BranchID, spec.Name, spec.ParentBranchID, time.Now().UTC().Add(ttl)))
	if err != nil {
		return BranchRecord{}, fmt.Errorf("create branch %d (parent %d): %w", spec.BranchID, spec.ParentBranchID, err)
	}
	return rec, nil
}
func (s *PGStore) GetBranch(ctx context.Context, branchID int64) (BranchRecord, error) {
	return scanBranchRecord(s.pool.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id = $1`, branchID))
}
func (s *PGStore) CommitMutation(ctx context.Context, batch MutationBatch) (CommitReceipt, error) {
	if batch.BranchID == 0 && batch.PrincipalType == "agent" {
		return CommitReceipt{}, &ConstraintError{Code: "DIRECT_MAIN_WRITE_FORBIDDEN", Message: "Agent principals cannot write directly to main.", FixHint: "Open an isolated Branch and submit a Mutation Proposal."}
	}
	entities, eErr := normalizeAndValidateBatch(batch)
	normRels, rErr := validateRelationEdges(batch.BranchID, batch.CommitPlane, batch.Relations)
	nowUTC := time.Now().UTC()
	if err := firstErr(eErr, rErr, s.ensureTodayOutboxPartition(ctx, nowUTC)); err != nil {
		return CommitReceipt{}, err
	}
	normRels, normEdges := sortRelationEdges(normRels), sortDAGEdges(batch.DAGEdges)
	var receipt CommitReceipt
	return receipt, s.retry0A000(ctx, func(ctx context.Context) error {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		branch, err := scanBranchRecord(tx.QueryRow(ctx, `SELECT `+branchCols+` FROM branches WHERE branch_id = $1 FOR UPDATE`, batch.BranchID))
		if err != nil || isTerminalBranchStatus(branch.Status) {
			return firstErr(err, fmt.Errorf("branch %d status %q rejects mutations", branch.BranchID, branch.Status))
		}
		newSnapSeq := branch.LastSnapshotSeq + 1
		kindTables, kErr := loadKindTablesTx(ctx, tx, entities)
		if err = firstErr(acquireSlotAdvisoryLocksTx(ctx, tx, entities, normEdges), kErr, checkShadowCreateGuardTx(ctx, tx, branch, newSnapSeq, entities)); err != nil {
			return err
		}
		carried, err := prepareEntitiesTx(ctx, tx, branch, entities, kindTables, batch.SecretFields)
		if err != nil {
			return err
		}
		for _, ent := range entities {
			tbl, _ := planeTableAndCols(kindTables[ent.KindID], ent.Plane)
			if err = closeEntityPhaseATx(ctx, tx, branch.BranchID, newSnapSeq, ent, tbl); err != nil {
				return err
			}
		}
		if err = closeConstraintSlotsPhaseATx(ctx, tx, branch, newSnapSeq, entities, normEdges); err != nil {
			return err
		}
		for i, ent := range entities {
			if ent.Op != "delete" {
				tbl, cols := planeTableAndCols(kindTables[ent.KindID], ent.Plane)
				if err = insertEntityPhaseBTx(ctx, tx, branch.BranchID, newSnapSeq, ent, tbl, cols, carried[i]); err != nil {
					return err
				}
			}
		}
		if err = insertAndProbeConstraintSlotsPhaseBCTx(ctx, tx, branch, newSnapSeq, entities, normEdges); err != nil {
			return err
		}
		if len(normRels) > 0 {
			if err = stageRelationsAtSeqTx(ctx, tx, branch, newSnapSeq, normRels); err != nil {
				return err
			}
		}
		if branch.BranchID == 0 {
			if err = evalActiveUpgradesDualWriteTx(ctx, tx, branch, newSnapSeq, entities, normEdges); err != nil {
				return err
			}
		}
		receipt, err = finalizeCommitTx(ctx, tx, branch, newSnapSeq, batch, entities, normEdges, normRels, kindTables, nowUTC)
		return firstErr(err, tx.Commit(ctx))
	})
}

func (s *PGStore) ReadEntity(ctx context.Context, branchID, snapshotSeq int64, kindID, entityID string) (EntityView, bool, error) {
	if snapshotSeq < 0 {
		return EntityView{}, false, fmt.Errorf("snapshotSeq must be >= 0")
	}
	var view EntityView
	var found bool
	return view, found, s.retry0A000(ctx, func(ctx context.Context) error {
		branch, bErr := s.GetBranch(ctx, branchID)
		tbl, tErr := s.ActiveKindTable(ctx, kindID)
		tx, txErr := s.pool.Begin(ctx)
		if err := firstErr(bErr, tErr, txErr); err != nil {
			if txErr == nil {
				_ = tx.Rollback(context.WithoutCancel(ctx))
			}
			return err
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		intended, iErr := readPlaneRowTx(ctx, tx, branch, snapshotSeq, kindID, entityID, "intended", tbl.SpecTable, tbl.SpecColumns)
		observed, oErr := readPlaneRowTx(ctx, tx, branch, snapshotSeq, kindID, entityID, "observed", tbl.ObsTable, tbl.ObsColumns)
		if err := firstErr(iErr, oErr); err != nil || (intended == nil && observed == nil) {
			view, found = EntityView{}, false
			return err
		}
		baseSeq := map[bool]int64{true: branch.BaseSnapshotSeq, false: snapshotSeq}[branch.BranchID > 0]
		var nsID, originRef string
		if err := tx.QueryRow(ctx, `SELECT namespace_id::text, COALESCE(template_origin_ref, '') FROM entity_index WHERE kind_id=$2 AND entity_id=$3::uuid AND ((branch_id=$1 AND sys_range @> $4::bigint) OR (branch_id=0 AND sys_range @> $5::bigint)) ORDER BY branch_id DESC LIMIT 1`, branch.BranchID, kindID, entityID, snapshotSeq, baseSeq).Scan(&nsID, &originRef); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		view, found = EntityView{BranchID: branchID, NamespaceID: nsID, KindID: kindID, EntityID: entityID, TemplateOriginRef: originRef, SnapshotSeq: snapshotSeq, Intended: intended, Observed: observed}, true
		return nil
	})
}
func (s *PGStore) ExpireHotPins(ctx context.Context, now time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE branches SET pin_state='cold_rebase_required' WHERE branch_id>0 AND pin_state='pinned' AND hot_pin_expires_at<=$1`, now.UTC())
	return tag.RowsAffected(), err
}
func validateBranchSpec(spec BranchSpec) error {
	if spec.BranchID <= 0 || strings.TrimSpace(spec.Name) == "" || spec.ParentBranchID < 0 || spec.HotPinTTL < 0 || spec.HotPinTTL > maxHotPinTTL {
		return fmt.Errorf("invalid BranchSpec id=%d name=%q parent=%d ttl=%v", spec.BranchID, spec.Name, spec.ParentBranchID, spec.HotPinTTL)
	}
	return nil
}
func normalizeAndValidateBatch(batch MutationBatch) ([]EntityMutation, error) {
	if batch.BranchID < 0 || (batch.CommitPlane != "intended" && batch.CommitPlane != "observed") {
		return nil, fmt.Errorf("invalid branch_id=%d or commit_plane=%q", batch.BranchID, batch.CommitPlane)
	}
	out := make([]EntityMutation, len(batch.Entities))
	for i, ent := range batch.Entities {
		if ent.NamespaceID == "" {
			ent.NamespaceID = defaultNamespaceID
		}
		if ent.Plane == "" {
			ent.Plane = batch.CommitPlane
		}
		if !slices.Contains([]string{"create", "update", "delete"}, ent.Op) || ent.KindID == "" || ent.EntityID == "" || (ent.Plane != "intended" && ent.Plane != "observed") {
			return nil, fmt.Errorf("entity[%d] invalid op/kind_id/entity_id/plane", i)
		}
		out[i] = ent
	}
	sortEntitiesAndSlots(out)
	return out, nil
}

func sortEntitiesAndSlots(entities []EntityMutation) {
	for i := range entities {
		if len(entities[i].Slots) > 1 {
			slots := append([]SlotWrite(nil), entities[i].Slots...)
			sort.Slice(slots, func(a, b int) bool {
				sa, sb := slots[a], slots[b]
				if sa.BindingID != sb.BindingID {
					return sa.BindingID < sb.BindingID
				}
				return sa.Primitive+"\x00"+sa.RangeLiteral+"\x00"+sa.CIDR < sb.Primitive+"\x00"+sb.RangeLiteral+"\x00"+sb.CIDR
			})
			entities[i].Slots = slots
		}
	}
	sort.Slice(entities, func(i, j int) bool {
		a, b := entities[i], entities[j]
		return a.KindID+"\x00"+a.Plane+"\x00"+a.EntityID < b.KindID+"\x00"+b.Plane+"\x00"+b.EntityID
	})
}
func sortDAGEdges(edges []DAGEdgeWrite) []DAGEdgeWrite {
	out := append([]DAGEdgeWrite(nil), edges...)
	sort.Slice(out, func(i, j int) bool {
		return out[i].BindingID < out[j].BindingID || (out[i].BindingID == out[j].BindingID && out[i].EdgeID < out[j].EdgeID)
	})
	return out
}
func sortRelationEdges(edges []RelationEdge) []RelationEdge {
	out := append([]RelationEdge(nil), edges...)
	sort.Slice(out, func(i, j int) bool { return out[i].RelationID < out[j].RelationID })
	return out
}
func isTerminalBranchStatus(s string) bool {
	return s == "merged" || s == "aborted" || s == "expired_retry_limit"
}
func planeTableAndCols(r KindTableRecord, plane string) (string, []string) {
	if plane == "observed" {
		return r.ObsTable, r.ObsColumns
	}
	return r.SpecTable, r.SpecColumns
}
func validateFieldKeys(fields map[string]any, cols []string) error {
	for k := range fields {
		if !slices.Contains(cols, k) {
			return fmt.Errorf("field %q not declared on plane table", k)
		}
	}
	return nil
}
func scanBranchRecord(row pgx.Row) (BranchRecord, error) {
	var r BranchRecord
	return r, row.Scan(&r.BranchID, &r.Name, &r.ParentBranchID, &r.BaseSnapshotSeq, &r.PinnedSchemaBundleID, &r.Status, &r.PinState, &r.LastSnapshotSeq, &r.LastIntendedSeq, &r.LastObservedSeq, &r.HotPinExpiresAt)
}

func loadKindTablesTx(ctx context.Context, tx pgx.Tx, entities []EntityMutation) (map[string]KindTableRecord, error) {
	out := make(map[string]KindTableRecord)
	for _, ent := range entities {
		if _, ok := out[ent.KindID]; ok {
			continue
		}
		r, err := scanKindTableRecord(tx.QueryRow(ctx, `SELECT `+kindRegistryCols+` FROM schema_kind_registry WHERE kind_id=$1 AND is_active=true ORDER BY storage_epoch DESC LIMIT 1`, ent.KindID))
		if err != nil {
			return nil, fmt.Errorf("load active table for %q: %w", ent.KindID, err)
		}
		out[ent.KindID] = r
	}
	return out, nil
}

func prepareEntitiesTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, entities []EntityMutation, tables map[string]KindTableRecord, extraSecrets map[string][]string) ([]map[string]any, error) {
	batchUpserted, batchDeleted := make(map[[2]string]bool, len(entities)), make(map[[2]string]bool)
	for _, e := range entities {
		if e.Plane == "intended" {
			k := [2]string{e.KindID, strings.ToLower(e.EntityID)}
			if e.Op == "delete" {
				batchDeleted[k] = true
			} else {
				batchUpserted[k] = true
			}
		}
	}
	kindActive := make(map[string]bool, len(tables))
	for k := range tables {
		kindActive[k] = true
	}
	carried := make([]map[string]any, len(entities))
	for i, ent := range entities {
		if ent.Op == "delete" {
			continue
		}
		tbl, cols := planeTableAndCols(tables[ent.KindID], ent.Plane)
		if err := validateFieldKeys(ent.Fields, cols); err != nil {
			return nil, err
		}
		if ent.Op == "update" {
			row, err := readPlaneRowTx(ctx, tx, branch, branch.LastSnapshotSeq, ent.KindID, ent.EntityID, ent.Plane, tbl, cols)
			if err != nil {
				return nil, err
			}
			carried[i] = row
		}
		if err := validateEntityFieldRules(ent, carried[i], tables[ent.KindID], extraSecrets); err != nil {
			return nil, err
		}
		if ent.Plane == "intended" {
			if err := verifyIntendedEntityRefsTx(ctx, tx, branch, ent, tables[ent.KindID].FieldConstraints, kindActive, batchUpserted, batchDeleted); err != nil {
				return nil, err
			}
		}
	}
	return carried, nil
}

func verifyIntendedEntityRefsTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, ent EntityMutation, rules []FieldConstraintSpec, kindActive map[string]bool, batchUpserted, batchDeleted map[[2]string]bool) error {
	for _, c := range rules {
		val, present := ent.Fields[c.Field]
		if c.TargetKind == "" || (c.KindID != "" && c.KindID != ent.KindID) || !present || val == nil {
			continue
		}
		refStr := strings.TrimSpace(fmt.Sprint(val))
		if b, ok := val.([16]byte); ok {
			refStr = fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
		}
		if refStr == "" {
			continue
		}
		if _, err := parseUUIDBytes(refStr); err != nil {
			return newCE("CONSTRAINT_VIOLATION", "missing_entity_ref", 0, ent.EntityID, refStr, fmt.Sprintf("field %s.%s value %q is not a valid entity UUID", ent.KindID, c.Field, refStr), "Provide a valid live target entity UUID.")
		}
		refID := strings.ToLower(refStr)
		key := [2]string{c.TargetKind, refID}
		if batchDeleted[key] {
			return newCE("CONSTRAINT_VIOLATION", "missing_entity_ref", 0, ent.EntityID, refID, fmt.Sprintf("target %s entity %s referenced by %s.%s was deleted", c.TargetKind, refID, ent.KindID, c.Field), "Select an active target entity UUID.")
		}
		if batchUpserted[key] {
			continue
		}
		active, checked := kindActive[c.TargetKind]
		if !checked {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_kind_registry WHERE kind_id=$1 AND is_active=true)`, c.TargetKind).Scan(&active); err != nil {
				return err
			}
			kindActive[c.TargetKind] = active
		}
		if !active {
			continue
		}
		q, args := pickOverlay(branch.BranchID,
			`SELECT EXISTS (SELECT 1 FROM entity_index e WHERE e.branch_id=0 AND e.kind_id=$1 AND e.entity_id=$2::uuid AND upper_inf(e.sys_range))`, []any{c.TargetKind, refID},
			`SELECT EXISTS (SELECT 1 FROM entity_index e WHERE e.kind_id=$2 AND e.entity_id=$3::uuid AND ((e.branch_id=$1 AND upper_inf(e.sys_range)) OR (e.branch_id=0 AND (upper_inf(e.sys_range) OR e.sys_range @> $4::bigint))) AND NOT EXISTS (SELECT 1 FROM branch_tombstones t WHERE t.branch_id=$1 AND t.kind_id=e.kind_id AND t.entity_id=e.entity_id AND t.plane='intended'))`, []any{branch.BranchID, c.TargetKind, refID, branch.BaseSnapshotSeq})
		var live bool
		if err := tx.QueryRow(ctx, q, args...).Scan(&live); err != nil || !live {
			return firstErr(err, newCE("CONSTRAINT_VIOLATION", "missing_entity_ref", 0, ent.EntityID, refID, fmt.Sprintf("target %s entity %s referenced by %s.%s does not exist", c.TargetKind, refID, ent.KindID, c.Field), "Create the referenced target entity first or select an active entity UUID."))
		}
	}
	return nil
}

func checkShadowCreateGuardTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq int64, entities []EntityMutation) error {
	if branch.BranchID == 0 {
		return nil
	}
	for _, ent := range entities {
		var live bool
		if ent.Op == "create" {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entity_index e WHERE e.branch_id=0 AND e.entity_id=$1::uuid AND e.sys_range @> $2::bigint AND NOT EXISTS (SELECT 1 FROM branch_tombstones t WHERE t.branch_id=$3 AND t.kind_id=e.kind_id AND t.entity_id=e.entity_id AND t.plane=$4 AND t.deleted_at_seq<=$5))`,
				ent.EntityID, branch.BaseSnapshotSeq, branch.BranchID, ent.Plane, newSnapSeq).Scan(&live); err != nil {
				return err
			}
		}
		if live {
			return &ConstraintError{Code: "SHADOW_ENTITY_CONFLICT", ConstraintKind: "entity_index_guard", EntityID: ent.EntityID, Message: fmt.Sprintf("Entity %s already exists on main@%d.", ent.EntityID, branch.BaseSnapshotSeq), FixHint: "Use op='update' to modify an inherited entity on an overlay branch."}
		}
	}
	return nil
}

func closeEntityPhaseATx(ctx context.Context, tx pgx.Tx, branchID, newSnapSeq int64, ent EntityMutation, planeTable string) error {
	if ent.Op == "create" {
		return nil
	}
	qTable, err := QuoteIdentifier(planeTable)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET "sys_range"=int8range(lower("sys_range"),$1,'[)') WHERE "branch_id"=$2 AND "entity_id"=$3::uuid AND upper_inf("sys_range") AND lower("sys_range")<$1`, qTable), newSnapSeq, branchID, ent.EntityID); err != nil || ent.Op != "delete" {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE entity_index SET sys_range=int8range(lower(sys_range),$1,'[)') WHERE branch_id=$2 AND entity_id=$3::uuid AND upper_inf(sys_range) AND lower(sys_range)<$1`, newSnapSeq, branchID, ent.EntityID); err != nil || branchID == 0 {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO branch_tombstones (branch_id, kind_id, entity_id, plane, deleted_at_seq) VALUES ($1,$2,$3::uuid,$4,$5) ON CONFLICT (branch_id, kind_id, entity_id, plane) DO UPDATE SET deleted_at_seq=EXCLUDED.deleted_at_seq`, branchID, ent.KindID, ent.EntityID, ent.Plane, newSnapSeq)
	return err
}

func insertEntityPhaseBTx(ctx context.Context, tx pgx.Tx, branchID, newSnapSeq int64, ent EntityMutation, planeTable string, cols []string, carried map[string]any) error {
	originRef := ent.TemplateOriginRef
	if originRef == "" {
		err := tx.QueryRow(ctx, `SELECT COALESCE(template_origin_ref, '') FROM entity_index WHERE branch_id=$1 AND entity_id=$2::uuid AND upper_inf(sys_range) LIMIT 1`, branchID, ent.EntityID).Scan(&originRef)
		if errors.Is(err, pgx.ErrNoRows) && branchID > 0 {
			err = tx.QueryRow(ctx, `SELECT COALESCE(e.template_origin_ref, '') FROM entity_index e JOIN branches b ON b.branch_id=$1 WHERE e.branch_id=0 AND e.entity_id=$2::uuid AND e.sys_range @> b.base_snapshot_seq::bigint AND NOT EXISTS (SELECT 1 FROM branch_tombstones t WHERE t.branch_id=$1 AND t.entity_id=e.entity_id AND t.plane='intended') LIMIT 1`, branchID, ent.EntityID).Scan(&originRef)
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE entity_index SET sys_range=int8range(lower(sys_range),$1,'[)') WHERE branch_id=$2 AND entity_id=$3::uuid AND upper_inf(sys_range) AND lower(sys_range)<$1 AND COALESCE(template_origin_ref,'')<>COALESCE($4,'')`, newSnapSeq, branchID, ent.EntityID, originRef); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO entity_index (branch_id, namespace_id, entity_id, kind_id, template_origin_ref, sys_range) VALUES ($1,$2::uuid,$3::uuid,$4,NULLIF($5,''),int8range($6,NULL,'[)')) ON CONFLICT (branch_id, entity_id) WHERE upper_inf(sys_range) DO UPDATE SET template_origin_ref=COALESCE(EXCLUDED.template_origin_ref, entity_index.template_origin_ref)`, branchID, ent.NamespaceID, ent.EntityID, ent.KindID, originRef, newSnapSeq); err != nil {
		return err
	}
	qTable, err := QuoteIdentifier(planeTable)
	if err != nil {
		return err
	}
	colList, ph, args := []string{`"branch_id"`, `"entity_id"`, `"sys_range"`}, []string{"$1", "$2::uuid", "int8range($3,NULL,'[)')"}, []any{branchID, ent.EntityID, newSnapSeq}
	for _, c := range cols {
		qCol, qErr := QuoteIdentifier(c)
		if qErr != nil {
			return qErr
		}
		val, ok := ent.Fields[c]
		if !ok && carried != nil {
			val = carried[c]
		}
		colList, args, ph = append(colList, qCol), append(args, val), append(ph, fmt.Sprintf("$%d", len(args)+1))
	}
	_, err = tx.Exec(ctx, fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, qTable, strings.Join(colList, ","), strings.Join(ph, ",")), args...)
	return err
}

func finalizeCommitTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq int64, batch MutationBatch, entities []EntityMutation, edges []DAGEdgeWrite, rels []RelationEdge, kindTables map[string]KindTableRecord, nowUTC time.Time) (CommitReceipt, error) {
	changedI, changedO := changedPlanes(entities, edges, rels)
	if !changedI && !changedO {
		changedI, changedO = batch.CommitPlane == "intended", batch.CommitPlane != "intended"
	}
	nextI, nextO := branch.LastIntendedSeq, branch.LastObservedSeq
	if changedI {
		nextI = newSnapSeq
	}
	if changedO {
		nextO = newSnapSeq
	}
	if err := execTx(ctx, tx, `UPDATE branches SET last_snapshot_seq=$1, last_intended_seq=$2, last_observed_seq=$3 WHERE branch_id=$4`, newSnapSeq, nextI, nextO, branch.BranchID); err != nil {
		return CommitReceipt{}, err
	}
	driftIDs, dErr := reconcileDriftTx(ctx, tx, branch, newSnapSeq, nextI, nextO, uniqueEntityKeys(entities), kindTables, batch.SecretFields, nowUTC)
	provUUID, pErr := newUUIDv7String()
	eventUUID, eErr := newUUIDv7String()
	provID, snapID := "prov_"+provUUID, fmt.Sprintf("%d@%d", branch.BranchID, newSnapSeq)
	summary := map[string]any{"snapshot_id": snapID, "provenance_id": provID, "commit_plane": batch.CommitPlane, "entity_count": len(entities), "edge_count": len(edges), "relation_count": len(rels)}
	if len(driftIDs) > 0 {
		summary["drift_ids"] = driftIDs
	}
	summaryJSON, _ := json.Marshal(summary)
	digestIn, mErr := json.Marshal([]any{batch.CommitPlane, entities, edges, rels})
	diffSum := sha256.Sum256(digestIn)
	outboxSeq, oErr := nextOutboxSeqAndNotifyTx(ctx, tx, branch.BranchID)
	parentSnap := branch.LastSnapshotSeq
	if err := firstErr(dErr, pErr, eErr, mErr, oErr,
		execTx(ctx, tx, `INSERT INTO snapshots (branch_id, snapshot_seq, parent_snapshot_seq, schema_bundle_id, commit_plane, provenance_id) VALUES ($1,$2,$3,$4,$5,$6)`, branch.BranchID, newSnapSeq, parentSnap, branch.PinnedSchemaBundleID, batch.CommitPlane, provID),
		insertProvenanceChainedTx(ctx, tx, provenanceInsert{
			provenanceID:      provID,
			proposalID:        batch.ProposalID,
			branchID:          branch.BranchID,
			snapshotSeq:       newSnapSeq,
			parentSnapshotSeq: &parentSnap,
			principalID:       batch.PrincipalID,
			actorID:           batch.ActorID,
			principalType:     batch.PrincipalType,
			schemaBundleID:    branch.PinnedSchemaBundleID,
			causalRequestID:   batch.CausalRequestID,
			diffDigest:        diffSum[:],
			diffSummary:       summaryJSON,
			committedAt:       nowUTC,
		}),
		execTx(ctx, tx, `INSERT INTO outbox_events (`+outboxCols+`) VALUES ($1::date,$2::bigint,$3,0,$4,$5::uuid,'mutation.committed',$6,$7,$8,$9,$10::uuid[],$11::jsonb,$12)`, nowUTC.Format("2006-01-02"), branch.BranchID, newSnapSeq, outboxSeq, eventUUID, branch.PinnedSchemaBundleID, batch.PrincipalID, batch.CausalRequestID, []string{batch.CommitPlane}, uniqueEntityAndRelRefs(entities, rels), summaryJSON, nowUTC),
	); err != nil {
		return CommitReceipt{}, err
	}
	if branch.BranchID > 0 {
		if err := execTx(ctx, tx, `UPDATE external_checks SET status='stale' WHERE proposal_id IN (SELECT proposal_id FROM proposals WHERE branch_id=$1) AND snapshot_id<>$2 AND status<>'stale'`, branch.BranchID, snapID); err != nil {
			return CommitReceipt{}, err
		}
	}
	return CommitReceipt{BranchID: branch.BranchID, SnapshotSeq: newSnapSeq, SnapshotID: snapID, ProvenanceID: provID, OutboxSeq: outboxSeq, DriftIDs: driftIDs}, nil
}

func readPlaneRowTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, snapshotSeq int64, kindID, entityID, plane, tableName string, cols []string) (map[string]any, error) {
	if branch.BranchID > 0 {
		if row, found, err := queryPlaneRowAtTx(ctx, tx, branch.BranchID, snapshotSeq, entityID, tableName, cols); err != nil || found {
			return row, err
		}
		var tombstoned bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM branch_tombstones WHERE branch_id=$1 AND kind_id=$2 AND entity_id=$3::uuid AND plane=$4 AND deleted_at_seq<=$5)`, branch.BranchID, kindID, entityID, plane, snapshotSeq).Scan(&tombstoned); err != nil || tombstoned {
			return nil, err
		}
		snapshotSeq = branch.BaseSnapshotSeq
	}
	row, _, err := queryPlaneRowAtTx(ctx, tx, 0, snapshotSeq, entityID, tableName, cols)
	return row, err
}

func queryPlaneRowAtTx(ctx context.Context, tx pgx.Tx, branchID, snapshotSeq int64, entityID, tableName string, cols []string) (map[string]any, bool, error) {
	qTable, err := QuoteIdentifier(tableName)
	proj := make([]string, len(cols))
	for i, c := range cols {
		if err == nil {
			proj[i], err = QuoteIdentifier(c)
		}
	}
	if err != nil {
		return nil, false, err
	}
	if len(proj) == 0 {
		proj = []string{`"entity_id"`}
	}
	rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE "branch_id"=$1 AND "entity_id"=$2::uuid AND "sys_range" @> $3::bigint LIMIT 1`, strings.Join(proj, ","), qTable), branchID, entityID, snapshotSeq)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, false, rows.Err()
	}
	vals, err := rows.Values()
	if err != nil {
		return nil, false, err
	}
	out := make(map[string]any, len(cols))
	for i, c := range cols {
		out[c] = normalizePGPlaneVal(vals[i])
	}
	return out, true, rows.Err()
}
func formatPGRangeLit(loType, hiType pgtype.BoundType, loStr, hiStr string) string {
	if loType == pgtype.Empty || hiType == pgtype.Empty {
		return "empty"
	}
	return map[bool]string{true: "[", false: "("}[loType == pgtype.Inclusive] + map[bool]string{true: loStr}[loType != pgtype.Unbounded] + "," + map[bool]string{true: hiStr}[hiType != pgtype.Unbounded] + map[bool]string{true: "]", false: ")"}[hiType == pgtype.Inclusive]
}
func formatPGRangeBoundAny(v any) string {
	switch b := v.(type) {
	case nil:
		return ""
	case time.Time:
		return b.UTC().Format(time.RFC3339Nano)
	case pgtype.Timestamptz:
		return map[bool]string{true: b.Time.UTC().Format(time.RFC3339Nano)}[b.Valid]
	case pgtype.Int4:
		return map[bool]string{true: strconv.FormatInt(int64(b.Int32), 10)}[b.Valid]
	case pgtype.Int8:
		return map[bool]string{true: strconv.FormatInt(b.Int64, 10)}[b.Valid]
	default:
		return fmt.Sprint(b)
	}
}
func normalizePGPlaneVal(v any) any {
	switch x := v.(type) {
	case pgtype.Range[any]:
		if !x.Valid {
			return nil
		}
		return formatPGRangeLit(x.LowerType, x.UpperType, formatPGRangeBoundAny(x.Lower), formatPGRangeBoundAny(x.Upper))
	case pgtype.Range[pgtype.Int4]:
		return map[bool]any{true: formatPGRangeLit(x.LowerType, x.UpperType, strconv.FormatInt(int64(x.Lower.Int32), 10), strconv.FormatInt(int64(x.Upper.Int32), 10))}[x.Valid]
	case pgtype.Range[pgtype.Int8]:
		return map[bool]any{true: formatPGRangeLit(x.LowerType, x.UpperType, strconv.FormatInt(x.Lower.Int64, 10), strconv.FormatInt(x.Upper.Int64, 10))}[x.Valid]
	case pgtype.Range[pgtype.Timestamptz]:
		return map[bool]any{true: formatPGRangeLit(x.LowerType, x.UpperType, x.Lower.Time.UTC().Format(time.RFC3339Nano), x.Upper.Time.UTC().Format(time.RFC3339Nano))}[x.Valid]
	case netip.Prefix:
		return map[bool]any{true: x.String()}[x.IsValid()]
	case netip.Addr:
		return map[bool]any{true: x.String()}[x.IsValid()]
	}
	return v
}

func (s *PGStore) ensureTodayOutboxPartition(ctx context.Context, nowUTC time.Time) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT to_regclass(pg_catalog.quote_ident(current_schema()) || '.' || pg_catalog.quote_ident($1)) IS NOT NULL`, "outbox_events_"+nowUTC.Format("20060102")).Scan(&exists); err != nil || exists {
		return err
	}
	pc, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer pc.Release()
	if err = ensureOutboxDailyPartition(ctx, pc.Conn(), nowUTC); !IsSQLState(err, "42P07") && !IsSQLState(err, "23505") {
		return err
	}
	return nil
}

func uniqueEntityRefs(entities []EntityMutation) []string {
	return uniqueEntityAndRelRefs(entities, nil)
}

func uniqueEntityAndRelRefs(entities []EntityMutation, rels []RelationEdge) []string {
	seen, out := make(map[string]bool, len(entities)+len(rels)*2), make([]string, 0, len(entities)+len(rels)*2)
	for _, ent := range entities {
		if ent.EntityID != "" && !seen[ent.EntityID] {
			seen[ent.EntityID], out = true, append(out, ent.EntityID)
		}
	}
	for _, r := range rels {
		for _, ep := range [2]string{r.SrcID, r.DstID} {
			if ep != "" && !seen[ep] {
				seen[ep], out = true, append(out, ep)
			}
		}
	}
	sort.Strings(out)
	return out
}
