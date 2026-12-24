package kernel

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	maxUniqueKeyBytes        = 1024
	defaultMaxTraversalNodes = 10000
	defaultMaxWitnessHops    = 64
)

// UniqueFieldValue encodes one typed field component for scope or unique keys.
type UniqueFieldValue struct {
	Tag    byte
	Bytes  []byte
	IsNull bool
}

// SlotWrite describes one entity-level constraint slot mutation.
type SlotWrite struct {
	BindingID                                                                     int64
	Primitive, NullSemantics, RangeKind, RangeLiteral, CIDRMode, PrefixRole, CIDR string
	ScopeValues, TupleValues                                                      []UniqueFieldValue
}

// DAGEdgeWrite describes one directed edge mutation enforced by dag_acyclic.
type DAGEdgeWrite struct {
	Op, NamespaceID, EdgeID, RelationKind, SrcID, DstID string
	BindingID                                           int64
	ScopeValues                                         []UniqueFieldValue
	MaxTraversalNodes, MaxWitnessHops                   int
}

// ConstraintError reports a structured constraint or budget failure with witness data.
type ConstraintError struct {
	Code, ConstraintKind, EntityID, WitnessEntityID, Message, FixHint string
	BindingID                                                         int64
	WitnessPath                                                       []string
	FreeGapsHint                                                      []string
}

func (e *ConstraintError) Error() string {
	return map[bool]string{true: fmt.Sprintf("%s (%s): %s", e.Code, e.ConstraintKind, e.Message), false: fmt.Sprintf("%s (%s)", e.Code, e.ConstraintKind)}[e.Message != ""]
}
func newCE(code, kind string, bID int64, entID, witness, msg, hint string) *ConstraintError {
	return &ConstraintError{Code: code, ConstraintKind: kind, BindingID: bID, EntityID: entID, WitnessEntityID: witness, Message: msg, FixHint: hint}
}

var (
	rangeTableAllowlist = map[string][2]string{"int4range": {"constraint_int4range_slots", "int4range"}, "int8range": {"constraint_int8range_slots", "int8range"}, "tstzrange": {"constraint_tstzrange_slots", "tstzrange"}}
	entitySlotTables    = []string{"constraint_unique_slots", "constraint_int4range_slots", "constraint_int8range_slots", "constraint_tstzrange_slots", "constraint_cidr_slots"}
)

type advisoryKey struct{ classID, objID int32 }

// EncodeScopeKey prefixes namespaceUUID bytes with length-prefixed scope field values.
func EncodeScopeKey(namespaceUUID string, scopeVals []UniqueFieldValue) ([]byte, error) {
	if namespaceUUID == "" {
		namespaceUUID = defaultNamespaceID
	}
	nsBytes, err := parseUUIDBytes(namespaceUUID)
	if err != nil {
		return nil, fmt.Errorf("invalid namespace UUID %q: %w", namespaceUUID, err)
	}
	out := append(make([]byte, 0, 16+len(scopeVals)*8), nsBytes[:]...)
	for _, v := range scopeVals {
		if out, err = appendEncodedField(out, v); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// EncodeUniqueKey encodes tuple values as length-prefixed bytes (<= 1024B) and hashes them with SHA-256.
func EncodeUniqueKey(vals []UniqueFieldValue, nullSemantics string) ([]byte, []byte, bool, error) {
	if nullSemantics == "" {
		nullSemantics = "nulls_distinct"
	}
	if nullSemantics != "nulls_distinct" && nullSemantics != "nulls_not_distinct" {
		return nil, nil, false, fmt.Errorf("invalid null semantics %q", nullSemantics)
	}
	out, hasNull := make([]byte, 0, len(vals)*8), false
	for _, v := range vals {
		hasNull = hasNull || (v.IsNull && nullSemantics == "nulls_distinct")
		var err error
		if out, err = appendEncodedField(out, v); err != nil || len(out) > maxUniqueKeyBytes {
			return nil, nil, false, firstErr(err, newCE("CONSTRAINT_BUDGET_EXCEEDED", "unique_tuple", 0, "", "", fmt.Sprintf("unique key exceeds %d-byte limit", maxUniqueKeyBytes), "Reduce tuple field lengths or split the uniqueness scope."))
		}
	}
	sum := sha256.Sum256(out)
	return out, sum[:], hasNull, nil
}
func appendEncodedField(dst []byte, v UniqueFieldValue) ([]byte, error) {
	if v.IsNull {
		return append(dst, 0x00, 0, 0), nil
	}
	if len(v.Bytes) > 0xffff {
		return nil, fmt.Errorf("encoded field value length %d exceeds uint16 max", len(v.Bytes))
	}
	return append(append(dst, v.Tag, byte(len(v.Bytes)>>8), byte(len(v.Bytes))), v.Bytes...), nil
}
func parseUUIDBytes(s string) (out [16]byte, err error) {
	if len(s) != 36 || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return out, fmt.Errorf("expected canonical 36-char UUID")
	}
	_, err = hex.Decode(out[:], []byte(s[0:8]+s[9:13]+s[14:18]+s[19:23]+s[24:36]))
	return out, err
}

func acquireSlotAdvisoryLocksTx(ctx context.Context, tx pgx.Tx, entities []EntityMutation, edges []DAGEdgeWrite) error {
	seen := make(map[advisoryKey]struct{})
	add := func(bID int64, ns string, scope []UniqueFieldValue) error {
		sk, err := EncodeScopeKey(ns, scope)
		if err != nil {
			return err
		}
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], uint64(bID))
		sum := sha256.Sum256(append(b[:], sk...))
		seen[advisoryKey{int32(binary.BigEndian.Uint32(sum[0:4])), int32(binary.BigEndian.Uint32(sum[4:8]))}] = struct{}{}
		return nil
	}
	for _, ent := range entities {
		for _, s := range ent.Slots {
			if err := add(s.BindingID, ent.NamespaceID, s.ScopeValues); err != nil {
				return err
			}
		}
	}
	for _, e := range edges {
		if err := add(e.BindingID, e.NamespaceID, e.ScopeValues); err != nil {
			return err
		}
	}
	keys := make([]advisoryKey, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		return keys[i].classID < keys[j].classID || (keys[i].classID == keys[j].classID && keys[i].objID < keys[j].objID)
	})
	for _, k := range keys {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`, k.classID, k.objID); err != nil {
			return err
		}
	}
	return nil
}

func execTx(ctx context.Context, tx pgx.Tx, q string, args ...any) error {
	_, err := tx.Exec(ctx, q, args...)
	return err
}

func closeConstraintSlotsPhaseATx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq int64, entities []EntityMutation, edges []DAGEdgeWrite) error {
	deletedIDs := make([]string, 0)
	for _, ent := range entities {
		if ent.Op == "delete" {
			deletedIDs = append(deletedIDs, ent.EntityID)
		}
	}
	for _, ent := range entities {
		if ent.Op == "delete" || (ent.Op == "update" && ent.Slots != nil) {
			if err := checkCIDROrphansTx(ctx, tx, branch, newSnapSeq, ent, deletedIDs); err != nil {
				return err
			}
		}
	}
	for _, ent := range entities {
		if ent.Op != "delete" && !(ent.Op == "update" && ent.Slots != nil) {
			continue
		}
		bIDs, err := collectEntityBindingsTx(ctx, tx, branch, ent)
		if err == nil {
			err = execTx(ctx, tx, `UPDATE constraint_unique_slots SET sys_to = $1, sys_range = int8range(lower(sys_range), $1, '[)') WHERE branch_id = $2 AND entity_id = $3::uuid AND sys_to IS NULL`, newSnapSeq, branch.BranchID, ent.EntityID)
		}
		for _, tbl := range entitySlotTables[1:] {
			if err == nil {
				err = execTx(ctx, tx, fmt.Sprintf(`UPDATE %s SET sys_range = int8range(lower(sys_range), $1, '[)') WHERE branch_id = $2 AND entity_id = $3::uuid AND upper_inf(sys_range)`, tbl), newSnapSeq, branch.BranchID, ent.EntityID)
			}
		}
		kind := map[bool]string{true: "deleted", false: "modified"}[ent.Op == "delete"]
		for bID := range bIDs {
			if err == nil {
				err = upsertSlotOverrideTx(ctx, tx, branch.BranchID, bID, ent.EntityID, newSnapSeq, kind)
			}
		}
		if err != nil {
			return err
		}
	}
	for _, e := range edges {
		if e.Op != "delete" {
			continue
		}
		err := execTx(ctx, tx, `UPDATE constraint_dag_edges SET sys_range = int8range(lower(sys_range), $1, '[)') WHERE branch_id = $2 AND binding_id = $3 AND edge_id = $4::uuid AND upper_inf(sys_range)`, newSnapSeq, branch.BranchID, e.BindingID, e.EdgeID)
		if err == nil && e.RelationKind != "" {
			err = execTx(ctx, tx, `UPDATE relations SET sys_range = int8range(lower(sys_range), $1, '[)') WHERE branch_id = $2 AND relation_id = $3::uuid AND upper_inf(sys_range)`, newSnapSeq, branch.BranchID, e.EdgeID)
		}
		if err = firstErr(err, upsertSlotOverrideTx(ctx, tx, branch.BranchID, e.BindingID, e.EdgeID, newSnapSeq, "deleted")); err != nil {
			return err
		}
	}
	return nil
}
func pickOverlay(branchID int64, mainQ string, mainArgs []any, branchQ string, branchArgs []any) (string, []any) {
	if branchID > 0 {
		return branchQ, branchArgs
	}
	return mainQ, mainArgs
}

func checkCIDROrphansTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq int64, ent EntityMutation, deletedIDs []string) error {
	kept := make(map[string]bool)
	for _, s := range ent.Slots {
		if ent.Op != "update" || s.Primitive != "prefix_containment_or_disjoint" || s.PrefixRole != "container" || s.CIDR == "" {
			continue
		}
		sk, err := EncodeScopeKey(ent.NamespaceID, s.ScopeValues)
		var norm string
		if err == nil {
			err = tx.QueryRow(ctx, `SELECT ($1::cidr)::text`, s.CIDR).Scan(&norm)
		}
		if err != nil {
			return fmt.Errorf("normalize CIDR %q: %w", s.CIDR, err)
		}
		kept[fmt.Sprintf("%d\x00%x\x00%s", s.BindingID, sk, norm)] = true
	}
	q, args := pickOverlay(branch.BranchID,
		`SELECT binding_id, scope_key, val_cidr::text FROM constraint_cidr_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND prefix_role = 'container' AND upper_inf(sys_range)`, []any{ent.EntityID},
		`SELECT binding_id, scope_key, val_cidr::text FROM constraint_cidr_slots WHERE branch_id = $1 AND entity_id = $2::uuid AND prefix_role = 'container' AND upper_inf(sys_range) UNION ALL SELECT m.binding_id, m.scope_key, m.val_cidr::text FROM constraint_cidr_slots m WHERE m.branch_id = 0 AND m.entity_id = $2::uuid AND m.prefix_role = 'container' AND m.sys_range @> $3::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id = $1 AND o.binding_id = m.binding_id AND o.entity_id = m.entity_id AND o.first_override_seq <= $4::bigint)`, []any{branch.BranchID, ent.EntityID, branch.BaseSnapshotSeq, newSnapSeq})
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("load active container prefixes: %w", err)
	}
	type cRow struct {
		bID  int64
		sk   []byte
		cidr string
	}
	var cur cRow
	var list []cRow
	if _, err = pgx.ForEachRow(rows, []any{&cur.bID, &cur.sk, &cur.cidr}, func() error { list = append(list, cur); return nil }); err != nil {
		return err
	}
	for _, c := range list {
		if kept[fmt.Sprintf("%d\x00%x\x00%s", c.bID, c.sk, c.cidr)] {
			continue
		}
		pq, pargs := pickOverlay(branch.BranchID,
			`SELECT entity_id::text, val_cidr::text FROM constraint_cidr_slots WHERE branch_id = 0 AND binding_id = $1 AND scope_key = $2 AND val_cidr << $3::cidr AND upper_inf(sys_range) AND NOT (entity_id = ANY($4::uuid[])) LIMIT 1`, []any{c.bID, c.sk, c.cidr, deletedIDs},
			`SELECT c.entity_id, c.val_cidr FROM (SELECT d.entity_id::text AS entity_id, d.val_cidr::text AS val_cidr FROM constraint_cidr_slots d WHERE d.branch_id = $1 AND d.binding_id = $2 AND d.scope_key = $3 AND d.val_cidr << $4::cidr AND upper_inf(d.sys_range) UNION ALL SELECT m.entity_id::text, m.val_cidr::text FROM constraint_cidr_slots m WHERE m.branch_id = 0 AND m.binding_id = $2 AND m.scope_key = $3 AND m.val_cidr << $4::cidr AND m.sys_range @> $5::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id = $1 AND o.binding_id = $2 AND o.entity_id = m.entity_id AND o.first_override_seq <= $6::bigint)) c WHERE NOT (c.entity_id::uuid = ANY($7::uuid[])) LIMIT 1`, []any{branch.BranchID, c.bID, c.sk, c.cidr, branch.BaseSnapshotSeq, newSnapSeq, deletedIDs})
		var wID, wCIDR string
		if err = tx.QueryRow(ctx, pq, pargs...).Scan(&wID, &wCIDR); err == nil {
			return newCE("CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint", c.bID, ent.EntityID, wID, fmt.Sprintf("container %s still has active child prefix %s", c.cidr, wCIDR), "Delete or move child prefixes in the same batch before removing this container.")
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("probe container orphans for %s: %w", c.cidr, err)
		}
	}
	return nil
}

func collectEntityBindingsTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, ent EntityMutation) (map[int64]struct{}, error) {
	if branch.BranchID == 0 {
		return nil, nil
	}
	ids := make(map[int64]struct{}, len(ent.Slots))
	for _, s := range ent.Slots {
		ids[s.BindingID] = struct{}{}
	}
	for _, tbl := range entitySlotTables {
		rows, err := tx.Query(ctx, fmt.Sprintf(`SELECT binding_id FROM %s WHERE branch_id = $1 AND entity_id = $2::uuid AND upper_inf(sys_range) UNION SELECT binding_id FROM %s WHERE branch_id = 0 AND entity_id = $2::uuid AND sys_range @> $3::bigint`, tbl, tbl), branch.BranchID, ent.EntityID, branch.BaseSnapshotSeq)
		if err != nil {
			return nil, fmt.Errorf("collect bindings from %s: %w", tbl, err)
		}
		var bID int64
		if _, err = pgx.ForEachRow(rows, []any{&bID}, func() error { ids[bID] = struct{}{}; return nil }); err != nil {
			return nil, err
		}
	}
	return ids, nil
}

func upsertSlotOverrideTx(ctx context.Context, tx pgx.Tx, branchID, bindingID int64, entityID string, seq int64, kind string) error {
	if branchID == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO branch_slot_overrides (branch_id, binding_id, entity_id, first_override_seq, last_override_kind) VALUES ($1, $2, $3::uuid, $4, $5) ON CONFLICT (branch_id, binding_id, entity_id) DO UPDATE SET last_override_kind = EXCLUDED.last_override_kind`, branchID, bindingID, entityID, seq, kind)
	return err
}

func insertSlotAndProbeTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, kind, sqlState, entID string, bID int64, skipOverlay bool, insQ string, insArgs []any, localWQ string, localWArgs []any, ovWQ string, ovWArgs []any, localMsg, ovMsg, hint string) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err = sp.Exec(ctx, insQ, insArgs...); err != nil {
		_ = sp.Rollback(ctx)
		if IsSQLState(err, sqlState) {
			var w string
			_ = tx.QueryRow(ctx, localWQ, localWArgs...).Scan(&w)
			return newCE("CONSTRAINT_VIOLATION", kind, bID, entID, w, localMsg, hint)
		}
		return fmt.Errorf("insert %s slot: %w", kind, err)
	}
	if err = sp.Commit(ctx); err != nil || branch.BranchID == 0 || skipOverlay {
		return err
	}
	var w string
	if err = tx.QueryRow(ctx, ovWQ, ovWArgs...).Scan(&w); errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return fmt.Errorf("probe %s overlay: %w", kind, err)
	}
	return newCE("CONSTRAINT_VIOLATION", kind, bID, entID, w, ovMsg, hint)
}

func insertAndProbeConstraintSlotsPhaseBCTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq int64, entities []EntityMutation, edges []DAGEdgeWrite) error {
	for _, ent := range entities {
		if ent.Op != "create" && ent.Op != "update" {
			continue
		}
		for _, s := range ent.Slots {
			var err error
			switch s.Primitive {
			case "unique_tuple", "range_non_overlap":
				err = applyUniqueOrRangeSlotTx(ctx, tx, branch, newSnapSeq, ent, s)
			case "prefix_containment_or_disjoint":
				err = applyCIDRSlotTx(ctx, tx, branch, newSnapSeq, ent, s)
			default:
				return fmt.Errorf("unknown constraint primitive %q", s.Primitive)
			}
			if err != nil {
				return err
			}
		}
	}
	for _, e := range edges {
		if e.Op == "insert" {
			if err := applyDAGEdgeInsertTx(ctx, tx, branch, newSnapSeq, e); err != nil {
				return err
			}
		}
	}
	return nil
}

func applyUniqueOrRangeSlotTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq int64, ent EntityMutation, slot SlotWrite) error {
	sk, err := EncodeScopeKey(ent.NamespaceID, slot.ScopeValues)
	if err != nil {
		return err
	}
	if slot.Primitive == "unique_tuple" {
		canon, hash, hasNull, err := EncodeUniqueKey(slot.TupleValues, slot.NullSemantics)
		if err != nil {
			if ce, ok := err.(*ConstraintError); ok {
				ce.BindingID, ce.EntityID = slot.BindingID, ent.EntityID
			}
			return err
		}
		return insertSlotAndProbeTx(ctx, tx, branch, "unique_tuple", "23505", ent.EntityID, slot.BindingID, hasNull,
			`INSERT INTO constraint_unique_slots (branch_id, binding_id, scope_key, entity_id, key_hash, key_canonical, has_null, sys_from, sys_to, sys_range) VALUES ($1, $2, $3, $4::uuid, $5, $6, $7, $8, NULL, int8range($8, NULL, '[)'))`, []any{branch.BranchID, slot.BindingID, sk, ent.EntityID, hash, canon, hasNull, newSnapSeq},
			`SELECT entity_id::text FROM constraint_unique_slots WHERE branch_id = $1 AND binding_id = $2 AND scope_key = $3 AND key_hash = $4 AND key_canonical = $5 AND is_live AND NOT has_null LIMIT 1`, []any{branch.BranchID, slot.BindingID, sk, hash, canon},
			`SELECT s.entity_id::text FROM constraint_unique_slots s WHERE s.branch_id = 0 AND s.binding_id = $1 AND s.scope_key = $2 AND s.key_hash = $3 AND s.key_canonical = $4 AND NOT s.has_null AND s.sys_range @> $5::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id = $6 AND o.binding_id = $1 AND o.entity_id = s.entity_id AND o.first_override_seq <= $7::bigint) LIMIT 1`, []any{slot.BindingID, sk, hash, canon, branch.BaseSnapshotSeq, branch.BranchID, newSnapSeq},
			"unique tuple already exists on this branch", "unique tuple collides with inherited main snapshot entity", "Choose a distinct tuple value or override the conflicting entity.")
	}
	spec, ok := rangeTableAllowlist[slot.RangeKind]
	if !ok {
		return fmt.Errorf("unsupported range kind %q", slot.RangeKind)
	}
	err = insertSlotAndProbeTx(ctx, tx, branch, "range_non_overlap", "23P01", ent.EntityID, slot.BindingID, false,
		fmt.Sprintf(`INSERT INTO %s (branch_id, binding_id, scope_key, entity_id, val_range, sys_range) VALUES ($1, $2, $3, $4::uuid, $5::%s, int8range($6, NULL, '[)'))`, spec[0], spec[1]), []any{branch.BranchID, slot.BindingID, sk, ent.EntityID, slot.RangeLiteral, newSnapSeq},
		fmt.Sprintf(`SELECT entity_id::text FROM %s WHERE branch_id = $1 AND binding_id = $2 AND scope_key = $3 AND val_range && $4::%s AND upper_inf(sys_range) LIMIT 1`, spec[0], spec[1]), []any{branch.BranchID, slot.BindingID, sk, slot.RangeLiteral},
		fmt.Sprintf(`SELECT s.entity_id::text FROM %s s WHERE s.branch_id = 0 AND s.binding_id = $1 AND s.scope_key = $2 AND s.val_range && $3::%s AND s.sys_range @> $4::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id = $5 AND o.binding_id = $1 AND o.entity_id = s.entity_id AND o.first_override_seq <= $6::bigint) LIMIT 1`, spec[0], spec[1]), []any{slot.BindingID, sk, slot.RangeLiteral, branch.BaseSnapshotSeq, branch.BranchID, newSnapSeq},
		fmt.Sprintf("range %s overlaps an active slot", slot.RangeLiteral), fmt.Sprintf("range %s overlaps inherited main snapshot entity", slot.RangeLiteral), "Select a non-overlapping range or override the conflicting entity.")
	if ce, ok := err.(*ConstraintError); ok && ce.Code == "CONSTRAINT_VIOLATION" {
		ce.FreeGapsHint = suggestFreeRangeGapsTx(ctx, tx, branch, newSnapSeq, slot.BindingID, sk, ent.EntityID, slot.RangeKind, slot.RangeLiteral)
	}
	return err
}

func applyCIDRSlotTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq int64, ent EntityMutation, slot SlotWrite) error {
	mode := slot.CIDRMode
	if mode == "" {
		mode = "hierarchy_disjoint_peers"
	}
	if (slot.PrefixRole != "container" && slot.PrefixRole != "leaf") || (mode != "disjoint_flat" && mode != "hierarchy_disjoint_peers" && mode != "hierarchy_allow_overlap") {
		return fmt.Errorf("invalid prefix_role %q or CIDR mode %q", slot.PrefixRole, mode)
	}
	sk, err := EncodeScopeKey(ent.NamespaceID, slot.ScopeValues)
	if err != nil {
		return err
	}
	if mode != "hierarchy_allow_overlap" {
		q, args := pickOverlay(branch.BranchID,
			`SELECT entity_id::text, prefix_role, val_cidr::text, (val_cidr = $3::cidr), (val_cidr << $3::cidr), (val_cidr >> $3::cidr) FROM constraint_cidr_slots WHERE branch_id = 0 AND binding_id = $1 AND scope_key = $2 AND val_cidr && $3::cidr AND upper_inf(sys_range)`, []any{slot.BindingID, sk, slot.CIDR},
			`SELECT d.entity_id::text, d.prefix_role, d.val_cidr::text, (d.val_cidr = $4::cidr), (d.val_cidr << $4::cidr), (d.val_cidr >> $4::cidr) FROM constraint_cidr_slots d WHERE d.branch_id = $1 AND d.binding_id = $2 AND d.scope_key = $3 AND d.val_cidr && $4::cidr AND upper_inf(d.sys_range) UNION ALL SELECT m.entity_id::text, m.prefix_role, m.val_cidr::text, (m.val_cidr = $4::cidr), (m.val_cidr << $4::cidr), (m.val_cidr >> $4::cidr) FROM constraint_cidr_slots m WHERE m.branch_id = 0 AND m.binding_id = $2 AND m.scope_key = $3 AND m.val_cidr && $4::cidr AND m.sys_range @> $5::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id = $1 AND o.binding_id = $2 AND o.entity_id = m.entity_id AND o.first_override_seq <= $6::bigint)`, []any{branch.BranchID, slot.BindingID, sk, slot.CIDR, branch.BaseSnapshotSeq, newSnapSeq})
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("probe cidr slot %s: %w", slot.CIDR, err)
		}
		var wID, wRole, wCIDR string
		var isEq, isChild, isParent bool
		var viol *ConstraintError
		_, err = pgx.ForEachRow(rows, []any{&wID, &wRole, &wCIDR, &isEq, &isChild, &isParent}, func() error {
			if viol == nil && (mode == "disjoint_flat" || isEq || (isParent && wRole == "leaf") || (isChild && slot.PrefixRole == "leaf")) {
				viol = newCE("CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint", slot.BindingID, ent.EntityID, wID, fmt.Sprintf("prefix %s conflicts with %s (%s, role=%s)", slot.CIDR, wCIDR, mode, wRole), "Choose a disjoint prefix or adjust prefix_role to container.")
			}
			return nil
		})
		if err != nil {
			return err
		}
		if viol != nil {
			viol.FreeGapsHint = suggestFreeCIDRGapsTx(ctx, tx, branch, newSnapSeq, slot.BindingID, sk, ent.EntityID, mode, slot.PrefixRole, slot.CIDR)
			return viol
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO constraint_cidr_slots (branch_id, binding_id, scope_key, entity_id, prefix_role, val_cidr, sys_range) VALUES ($1, $2, $3, $4::uuid, $5, $6::cidr, int8range($7, NULL, '[)'))`, branch.BranchID, slot.BindingID, sk, ent.EntityID, slot.PrefixRole, slot.CIDR, newSnapSeq)
	return err
}

func clampCap(v, limit int) int {
	if v <= 0 || v > limit {
		return limit
	}
	return v
}

func applyDAGEdgeInsertTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq int64, edge DAGEdgeWrite) error {
	for _, s := range []string{edge.SrcID, edge.DstID, edge.EdgeID} {
		if _, err := parseUUIDBytes(s); err != nil {
			return fmt.Errorf("invalid dag UUID %q: %w", s, err)
		}
	}
	srcID, dstID, edgeID, ns := strings.ToLower(edge.SrcID), strings.ToLower(edge.DstID), strings.ToLower(edge.EdgeID), edge.NamespaceID
	if ns == "" {
		ns = defaultNamespaceID
	}
	sk, err := EncodeScopeKey(ns, edge.ScopeValues)
	if err != nil {
		return err
	}
	for _, ep := range []string{srcID, dstID} {
		q, args := pickOverlay(branch.BranchID,
			`SELECT EXISTS (SELECT 1 FROM entity_index WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range))`, []any{ep},
			`SELECT EXISTS (SELECT 1 FROM entity_index WHERE branch_id = $1 AND entity_id = $2::uuid AND upper_inf(sys_range) UNION ALL SELECT 1 FROM entity_index m WHERE m.branch_id = 0 AND m.entity_id = $2::uuid AND m.sys_range @> $3::bigint AND NOT EXISTS (SELECT 1 FROM branch_tombstones t WHERE t.branch_id = $1 AND t.entity_id = m.entity_id AND t.deleted_at_seq <= $4::bigint))`, []any{branch.BranchID, ep, branch.BaseSnapshotSeq, newSnapSeq})
		var ok bool
		if err = tx.QueryRow(ctx, q, args...).Scan(&ok); err != nil {
			return fmt.Errorf("check dag endpoint %s: %w", ep, err)
		}
		if !ok {
			return newCE("CONSTRAINT_VIOLATION", "missing_entity_ref", edge.BindingID, edgeID, ep, fmt.Sprintf("DAG endpoint %s is not active on branch %d", ep, branch.BranchID), "Ensure both endpoints exist and are not deleted.")
		}
	}
	if srcID == dstID {
		return &ConstraintError{Code: "CONSTRAINT_VIOLATION", ConstraintKind: "dag_acyclic", BindingID: edge.BindingID, EntityID: edgeID, WitnessPath: []string{srcID, dstID}, Message: "self-loop edge is forbidden in DAG", FixHint: "Remove the self-reference so src_id differs from dst_id."}
	}
	maxNodes, maxHops := clampCap(edge.MaxTraversalNodes, defaultMaxTraversalNodes), clampCap(edge.MaxWitnessHops, defaultMaxWitnessHops)
	rq, rargs := pickOverlay(branch.BranchID,
		`WITH RECURSIVE reach(node_id) AS (SELECT $1::uuid UNION SELECT e.dst_id FROM constraint_dag_edges e JOIN reach r ON e.src_id = r.node_id WHERE e.branch_id = 0 AND e.binding_id = $2 AND e.scope_key = $3 AND upper_inf(e.sys_range)), bounded AS (SELECT node_id FROM reach LIMIT $4) SELECT COALESCE(bool_or(node_id = $5::uuid), false), count(*) FROM bounded`, []any{dstID, edge.BindingID, sk, maxNodes + 1, srcID},
		`WITH RECURSIVE reach(node_id) AS (SELECT $1::uuid UNION SELECT e.dst_id FROM (SELECT d.src_id, d.dst_id FROM constraint_dag_edges d WHERE d.branch_id = $2 AND d.binding_id = $3 AND d.scope_key = $4 AND upper_inf(d.sys_range) UNION ALL SELECT m.src_id, m.dst_id FROM constraint_dag_edges m WHERE m.branch_id = 0 AND m.binding_id = $3 AND m.scope_key = $4 AND m.sys_range @> $5::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id = $2 AND o.binding_id = $3 AND o.entity_id = m.edge_id AND o.first_override_seq <= $6::bigint)) e JOIN reach r ON e.src_id = r.node_id), bounded AS (SELECT node_id FROM reach LIMIT $7) SELECT COALESCE(bool_or(node_id = $8::uuid), false), count(*) FROM bounded`, []any{dstID, branch.BranchID, edge.BindingID, sk, branch.BaseSnapshotSeq, newSnapSeq, maxNodes + 1, srcID})
	var wouldCycle bool
	var visited int64
	if err = tx.QueryRow(ctx, rq, rargs...).Scan(&wouldCycle, &visited); err != nil {
		return fmt.Errorf("probe dag reachability: %w", err)
	}
	if wouldCycle {
		path, _ := findDAGWitnessPathTx(ctx, tx, branch, newSnapSeq, edge.BindingID, sk, srcID, dstID, maxHops)
		return &ConstraintError{Code: "CONSTRAINT_VIOLATION", ConstraintKind: "dag_acyclic", BindingID: edge.BindingID, EntityID: edgeID, WitnessPath: path, Message: "adding edge would introduce a cycle", FixHint: "Remove one existing edge on the witness path before inserting this edge."}
	}
	if visited > int64(maxNodes) {
		return newCE("CONSTRAINT_BUDGET_EXCEEDED", "dag_acyclic", edge.BindingID, edgeID, "", fmt.Sprintf("DAG traversal exceeded max_traversal_nodes (%d)", maxNodes), "Partition the graph scope or raise max_traversal_nodes within policy limits.")
	}
	if _, err = tx.Exec(ctx, `INSERT INTO constraint_dag_edges (branch_id, binding_id, scope_key, edge_id, src_id, dst_id, sys_range) VALUES ($1, $2, $3, $4::uuid, $5::uuid, $6::uuid, int8range($7, NULL, '[)'))`, branch.BranchID, edge.BindingID, sk, edgeID, srcID, dstID, newSnapSeq); err != nil {
		if IsSQLState(err, "23505") {
			return newCE("CONSTRAINT_VIOLATION", "dag_acyclic", edge.BindingID, edgeID, "", "edge already exists on this branch", "Delete the existing edge or skip the duplicate insert.")
		}
		return fmt.Errorf("insert dag edge: %w", err)
	}
	if edge.RelationKind != "" {
		_, err = tx.Exec(ctx, `INSERT INTO relations (branch_id, namespace_id, relation_id, relation_kind, plane, src_id, dst_id, attrs_json, sys_range) VALUES ($1, $2::uuid, $3::uuid, $4, 'intended', $5::uuid, $6::uuid, '{}'::jsonb, int8range($7, NULL, '[)'))`, branch.BranchID, ns, edgeID, edge.RelationKind, srcID, dstID, newSnapSeq)
	}
	return err
}

func findDAGWitnessPathTx(ctx context.Context, tx pgx.Tx, branch BranchRecord, newSnapSeq, bindingID int64, sk []byte, srcID, dstID string, maxHops int) ([]string, error) {
	parent, frontier := map[string]string{dstID: ""}, []string{dstID}
	for hop := 0; hop < maxHops && len(frontier) > 0; hop++ {
		q, args := pickOverlay(branch.BranchID,
			`SELECT src_id::text, dst_id::text FROM constraint_dag_edges WHERE branch_id = 0 AND binding_id = $1 AND scope_key = $2 AND src_id = ANY($3::uuid[]) AND upper_inf(sys_range)`, []any{bindingID, sk, frontier},
			`SELECT d.src_id::text, d.dst_id::text FROM constraint_dag_edges d WHERE d.branch_id = $1 AND d.binding_id = $2 AND d.scope_key = $3 AND d.src_id = ANY($4::uuid[]) AND upper_inf(d.sys_range) UNION ALL SELECT m.src_id::text, m.dst_id::text FROM constraint_dag_edges m WHERE m.branch_id = 0 AND m.binding_id = $2 AND m.scope_key = $3 AND m.src_id = ANY($4::uuid[]) AND m.sys_range @> $5::bigint AND NOT EXISTS (SELECT 1 FROM branch_slot_overrides o WHERE o.branch_id = $1 AND o.binding_id = $2 AND o.entity_id = m.edge_id AND o.first_override_seq <= $6::bigint)`, []any{branch.BranchID, bindingID, sk, frontier, branch.BaseSnapshotSeq, newSnapSeq})
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return []string{srcID, dstID, srcID}, err
		}
		var u, v string
		var next []string
		found := false
		if _, err = pgx.ForEachRow(rows, []any{&u, &v}, func() error {
			if _, seen := parent[v]; !seen && !found {
				parent[v], found = u, v == srcID
				if !found {
					next = append(next, v)
				}
			}
			return nil
		}); err != nil {
			return []string{srcID, dstID, srcID}, err
		}
		if found {
			rev := []string{srcID}
			for cur := srcID; parent[cur] != ""; cur = parent[cur] {
				rev = append(rev, parent[cur])
			}
			slices.Reverse(rev)
			return append([]string{srcID}, rev...), nil
		}
		frontier = next
	}
	return []string{srcID, dstID, srcID}, nil
}
