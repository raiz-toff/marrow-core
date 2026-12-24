package kernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

var testBranchSeq atomic.Int64

func init() {
	testBranchSeq.Store(time.Now().UnixNano()%500_000_000 + 100_000)
}

func nextTestBranchID() int64 {
	return testBranchSeq.Add(1)
}

func registerTestKindAndBinding(t *testing.T, ctx context.Context, store *PGStore, tag, primitive string) (string, int64, []UniqueFieldValue) {
	t.Helper()
	packID := "test.constraints." + tag
	kindName := "Item"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, tag, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, tag, "_e1_obs")
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID:         packID,
		KindName:       kindName,
		KindID:         kindID,
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecTable:      specTbl,
		ObsTable:       obsTbl,
		SpecColumns:    []ColumnDef{{Name: "label", SQLType: "text"}},
	}); err != nil {
		t.Fatalf("ApplyKindDDL(%s): %v", kindID, err)
	}
	var bID int64
	if err := store.pool.QueryRow(ctx, `
		INSERT INTO constraint_bindings (
			pack_id, target_kind, constraint_id, primitive, plane, definition_digest, schema_bundle_id
		) VALUES ($1, $2, $3, $4, 'intended', $5, $6)
		ON CONFLICT (pack_id, target_kind, constraint_id, definition_digest)
		DO UPDATE SET schema_bundle_id = EXCLUDED.schema_bundle_id
		RETURNING binding_id`,
		packID, kindID, "c_"+tag, primitive, "dig_"+tag+"_"+primitive, defaultBundleID).Scan(&bID); err != nil {
		t.Fatalf("insert constraint_bindings: %v", err)
	}
	scope := []UniqueFieldValue{{Tag: 1, Bytes: []byte(tag)}}
	return kindID, bID, scope
}

func mustConstraintErr(t *testing.T, err error, code, kind string) *ConstraintError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ConstraintError %s/%s, got nil", code, kind)
	}
	var ce *ConstraintError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *ConstraintError %s/%s, got %T: %v", code, kind, err, err)
	}
	if ce.Code != code || (kind != "" && ce.ConstraintKind != kind) {
		t.Fatalf("got ConstraintError(%s, %s, msg=%q), want (%s, %s)", ce.Code, ce.ConstraintKind, ce.Message, code, kind)
	}
	return ce
}

func commitHuman(ctx context.Context, store *PGStore, branchID int64, tag string, ents []EntityMutation, edges []DAGEdgeWrite) (CommitReceipt, error) {
	return store.CommitMutation(ctx, MutationBatch{
		BranchID:        branchID,
		CommitPlane:     "intended",
		PrincipalID:     "usr_test",
		PrincipalType:   "human",
		CausalRequestID: "req_" + tag + "_" + fmt.Sprint(time.Now().UnixNano()),
		Entities:        ents,
		DAGEdges:        edges,
	})
}

func TestPG_UniqueTupleEncodingNullsAndBudget(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tag := fmt.Sprintf("uniq_%d", time.Now().UnixNano())
	kindID, bID, scope := registerTestKindAndBinding(t, ctx, store, tag, "unique_tuple")

	// Delimiter collision: ("a|b","c") vs ("a","b|c") must produce distinct canonical bytes & hashes.
	t1 := []UniqueFieldValue{{Tag: 1, Bytes: []byte("a|b")}, {Tag: 1, Bytes: []byte("c")}}
	t2 := []UniqueFieldValue{{Tag: 1, Bytes: []byte("a")}, {Tag: 1, Bytes: []byte("b|c")}}
	c1, h1, hn1, err := EncodeUniqueKey(t1, "nulls_distinct")
	if err != nil || hn1 {
		t.Fatalf("EncodeUniqueKey t1 failed: err=%v hasNull=%v", err, hn1)
	}
	c2, h2, hn2, err := EncodeUniqueKey(t2, "nulls_distinct")
	if err != nil || hn2 {
		t.Fatalf("EncodeUniqueKey t2 failed: err=%v hasNull=%v", err, hn2)
	}
	if bytes.Equal(c1, c2) || bytes.Equal(h1, h2) {
		t.Fatalf("delimiter collision between (a|b,c) and (a,b|c)")
	}

	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "t1"},
			Slots: []SlotWrite{{BindingID: bID, Primitive: "unique_tuple", ScopeValues: scope, TupleValues: t1, NullSemantics: "nulls_distinct"}}},
		{Op: "create", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"label": "t2"},
			Slots: []SlotWrite{{BindingID: bID, Primitive: "unique_tuple", ScopeValues: scope, TupleValues: t2, NullSemantics: "nulls_distinct"}}},
	}, nil); err != nil {
		t.Fatalf("delimiter pair commit failed: %v", err)
	}

	// nulls_distinct allows duplicate NULL tuples.
	nullTuple := []UniqueFieldValue{{Tag: 1, Bytes: []byte("k")}, {IsNull: true}}
	e3, _ := newUUIDv7String()
	e4, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: e3, Plane: "intended", Fields: map[string]any{"label": "nd1"},
			Slots: []SlotWrite{{BindingID: bID, Primitive: "unique_tuple", ScopeValues: scope, TupleValues: nullTuple, NullSemantics: "nulls_distinct"}}},
		{Op: "create", KindID: kindID, EntityID: e4, Plane: "intended", Fields: map[string]any{"label": "nd2"},
			Slots: []SlotWrite{{BindingID: bID, Primitive: "unique_tuple", ScopeValues: scope, TupleValues: nullTuple, NullSemantics: "nulls_distinct"}}},
	}, nil); err != nil {
		t.Fatalf("nulls_distinct duplicates should succeed: %v", err)
	}

	// nulls_not_distinct rejects second NULL tuple with WitnessEntityID.
	nndScope := []UniqueFieldValue{{Tag: 1, Bytes: []byte(tag + "_nnd")}}
	e5, _ := newUUIDv7String()
	e6, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: e5, Plane: "intended", Fields: map[string]any{"label": "nnd1"},
			Slots: []SlotWrite{{BindingID: bID, Primitive: "unique_tuple", ScopeValues: nndScope, TupleValues: nullTuple, NullSemantics: "nulls_not_distinct"}}},
	}, nil); err != nil {
		t.Fatalf("first nulls_not_distinct insert failed: %v", err)
	}
	_, err = commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: e6, Plane: "intended", Fields: map[string]any{"label": "nnd2"},
			Slots: []SlotWrite{{BindingID: bID, Primitive: "unique_tuple", ScopeValues: nndScope, TupleValues: nullTuple, NullSemantics: "nulls_not_distinct"}}},
	}, nil)
	ce := mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "unique_tuple")
	if ce.WitnessEntityID != e5 {
		t.Fatalf("expected witness %s, got %s", e5, ce.WitnessEntityID)
	}

	// > 1024B unique key rejection.
	oversize := []UniqueFieldValue{{Tag: 1, Bytes: bytes.Repeat([]byte("x"), 1022)}} // 3-byte hdr + 1022 = 1025B > 1024B
	_, _, _, err = EncodeUniqueKey(oversize, "nulls_distinct")
	mustConstraintErr(t, err, "CONSTRAINT_BUDGET_EXCEEDED", "unique_tuple")
}

func TestPG_ADR0012_Suite1_RangeMultiCommitAndExplain(t *testing.T) {
	store, dsn := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	tag := fmt.Sprintf("rng_%d", time.Now().UnixNano())
	kindID, bID, scope := registerTestKindAndBinding(t, ctx, store, tag, "range_non_overlap")

	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	e3, _ := newUUIDv7String()
	rngSlot := func(lit string) []SlotWrite {
		return []SlotWrite{{BindingID: bID, Primitive: "range_non_overlap", ScopeValues: scope, RangeKind: "int4range", RangeLiteral: lit}}
	}

	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "e1"}, Slots: rngSlot("[10,20)")},
		{Op: "create", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"label": "e2"}, Slots: rngSlot("[30,40)")},
	}, nil); err != nil {
		t.Fatalf("main seed failed: %v", err)
	}

	br, err := store.CreateBranch(ctx, BranchSpec{BranchID: nextTestBranchID(), Name: "b/" + tag, ParentBranchID: 0})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}

	// B@1: shadowed edit E1 [10,20) -> [10,25)
	r1, err := commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{
		{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "e1-b1"}, Slots: rngSlot("[10,25)")},
	}, nil)
	if err != nil || r1.SnapshotSeq != 1 {
		t.Fatalf("B@1 failed: rec=%+v err=%v", r1, err)
	}
	checkOverride := func(wantSeq int64, wantKind string) {
		t.Helper()
		var gotSeq int64
		var gotKind string
		if qErr := store.pool.QueryRow(ctx, `SELECT first_override_seq, last_override_kind FROM branch_slot_overrides WHERE branch_id = $1 AND binding_id = $2 AND entity_id = $3::uuid`, br.BranchID, bID, e1).Scan(&gotSeq, &gotKind); qErr != nil {
			t.Fatalf("query override: %v", qErr)
		}
		if gotSeq != wantSeq || gotKind != wantKind {
			t.Fatalf("override got (seq=%d, kind=%s), want (seq=%d, kind=%s)", gotSeq, gotKind, wantSeq, wantKind)
		}
	}
	checkOverride(1, "modified")

	// B@2: revert E1 back to [10,20); first_override_seq must remain IMMUTABLE at 1.
	r2, err := commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{
		{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "e1-b2"}, Slots: rngSlot("[10,20)")},
	}, nil)
	if err != nil || r2.SnapshotSeq != 2 {
		t.Fatalf("B@2 failed: rec=%+v err=%v", r2, err)
	}
	checkOverride(1, "modified")

	// Attempt overlap on E1 at B@3 -> must reject with witness E1.
	_, err = commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: e3, Plane: "intended", Fields: map[string]any{"label": "e3-fail"}, Slots: rngSlot("[15,22)")},
	}, nil)
	ce := mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "range_non_overlap")
	if ce.WitnessEntityID != e1 {
		t.Fatalf("expected witness %s, got %s", e1, ce.WitnessEntityID)
	}

	// B@3: non-overlapping insert E3 [50,60), then B@4: delete E1 + E3 reclaims [10,20).
	if _, err := commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: e3, Plane: "intended", Fields: map[string]any{"label": "e3-b3"}, Slots: rngSlot("[50,60)")},
	}, nil); err != nil {
		t.Fatalf("B@3 create E3 failed: %v", err)
	}
	r4, err := commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{
		{Op: "delete", KindID: kindID, EntityID: e1, Plane: "intended"},
		{Op: "update", KindID: kindID, EntityID: e3, Plane: "intended", Fields: map[string]any{"label": "e3-b4"}, Slots: rngSlot("[10,20)")},
	}, nil)
	if err != nil || r4.SnapshotSeq != 4 {
		t.Fatalf("B@4 delete+reclaim failed: rec=%+v err=%v", r4, err)
	}
	checkOverride(1, "deleted")

	// B@5: atomic two-phase swap E3 [10,20) <-> E2 [30,40).
	r5, err := commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{
		{Op: "update", KindID: kindID, EntityID: e3, Plane: "intended", Fields: map[string]any{"label": "e3-b5"}, Slots: rngSlot("[30,40)")},
		{Op: "update", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"label": "e2-b5"}, Slots: rngSlot("[10,20)")},
	}, nil)
	if err != nil || r5.SnapshotSeq != 5 {
		t.Fatalf("B@5 swap failed: rec=%+v err=%v", r5, err)
	}

	// Verify swapped live ranges on Branch B.
	var gotE2, gotE3 string
	if err := store.pool.QueryRow(ctx, `SELECT val_range::text FROM constraint_int4range_slots WHERE branch_id = $1 AND entity_id = $2::uuid AND upper_inf(sys_range)`, br.BranchID, e2).Scan(&gotE2); err != nil {
		t.Fatal(err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT val_range::text FROM constraint_int4range_slots WHERE branch_id = $1 AND entity_id = $2::uuid AND upper_inf(sys_range)`, br.BranchID, e3).Scan(&gotE3); err != nil {
		t.Fatal(err)
	}
	if gotE2 != "[10,20)" || gotE3 != "[30,40)" {
		t.Fatalf("unexpected swapped ranges: e2=%s e3=%s", gotE2, gotE3)
	}

	// EXPLAIN (ANALYZE, BUFFERS) proof on excl_int4range_main with 600 seeded rows.
	sk, err := EncodeScopeKey(defaultNamespaceID, scope)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 600; i++ {
		id, _ := newUUIDv7String()
		lo := 1000 + i*10
		if _, err := store.pool.Exec(ctx, `
			INSERT INTO constraint_int4range_slots (branch_id, binding_id, scope_key, entity_id, val_range, sys_range)
			VALUES (0, $1, $2, $3::uuid, int4range($4, $5, '[)'), int8range(0, NULL, '[)'))`,
			bID, sk, id, lo, lo+5); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `ANALYZE constraint_int4range_slots`); err != nil {
		t.Fatal(err)
	}
	plan := readExplainPlan(t, ctx, conn,
		`EXPLAIN (ANALYZE, BUFFERS) SELECT entity_id FROM constraint_int4range_slots WHERE branch_id = 0 AND binding_id = $1 AND scope_key = $2 AND val_range && int4range(3500, 3505, '[)') AND sys_range @> 0::bigint`,
		bID, sk)
	t.Logf("Suite 1 EXPLAIN:\n%s", plan)
	if !strings.Contains(plan, "excl_int4range_main") || (!strings.Contains(plan, "Index Scan") && !strings.Contains(plan, "Bitmap Index Scan")) {
		t.Fatalf("expected Index Scan/Bitmap Index Scan on excl_int4range_main, got:\n%s", plan)
	}
	if strings.Contains(plan, "Seq Scan") {
		t.Fatalf("unexpected Seq Scan in Suite 1 plan:\n%s", plan)
	}
}

func TestPG_ADR0012_Suite2_LaminarCIDRAndExplain(t *testing.T) {
	store, dsn := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	tag := fmt.Sprintf("cidr_%d", time.Now().UnixNano())
	kindID, bID, scope := registerTestKindAndBinding(t, ctx, store, tag, "prefix_containment_or_disjoint")
	cidrSlot := func(role, prefix string) []SlotWrite {
		return []SlotWrite{{BindingID: bID, Primitive: "prefix_containment_or_disjoint", ScopeValues: scope, CIDRMode: "hierarchy_disjoint_peers", PrefixRole: role, CIDR: prefix}}
	}

	c8, _ := newUUIDv7String()
	c16, _ := newUUIDv7String()
	l1, _ := newUUIDv7String()
	l2, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: c8, Plane: "intended", Fields: map[string]any{"label": "c8"}, Slots: cidrSlot("container", "10.0.0.0/8")},
		{Op: "create", KindID: kindID, EntityID: l1, Plane: "intended", Fields: map[string]any{"label": "l1"}, Slots: cidrSlot("leaf", "10.1.1.0/24")},
		{Op: "create", KindID: kindID, EntityID: l2, Plane: "intended", Fields: map[string]any{"label": "l2"}, Slots: cidrSlot("leaf", "10.1.2.0/24")},
	}, nil); err != nil {
		t.Fatalf("CIDR main seed failed: %v", err)
	}

	var l1Before, l2Before string
	_ = store.pool.QueryRow(ctx, `SELECT ctid::text || ':' || xmin::text FROM constraint_cidr_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range)`, l1).Scan(&l1Before)
	_ = store.pool.QueryRow(ctx, `SELECT ctid::text || ':' || xmin::text FROM constraint_cidr_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range)`, l2).Scan(&l2Before)

	// Insert intermediate 10.1.0.0/16 container: 0 leaf rows updated.
	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "create", KindID: kindID, EntityID: c16, Plane: "intended", Fields: map[string]any{"label": "c16"}, Slots: cidrSlot("container", "10.1.0.0/16")},
	}, nil); err != nil {
		t.Fatalf("intermediate /16 insert failed: %v", err)
	}
	var l1After, l2After string
	_ = store.pool.QueryRow(ctx, `SELECT ctid::text || ':' || xmin::text FROM constraint_cidr_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range)`, l1).Scan(&l1After)
	_ = store.pool.QueryRow(ctx, `SELECT ctid::text || ':' || xmin::text FROM constraint_cidr_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range)`, l2).Scan(&l2After)
	if l1Before != l1After || l2Before != l2After {
		t.Fatalf("intermediate /16 mutated leaf rows: l1 %s->%s l2 %s->%s", l1Before, l1After, l2Before, l2After)
	}

	// Orphan-delete rejection on main.
	_, err := commitHuman(ctx, store, 0, tag, []EntityMutation{{Op: "delete", KindID: kindID, EntityID: c16, Plane: "intended"}}, nil)
	ce := mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint")
	if ce.WitnessEntityID != l1 && ce.WitnessEntityID != l2 {
		t.Fatalf("unexpected orphan witness %s", ce.WitnessEntityID)
	}

	// Leaf-under-leaf and duplicate rejection on main.
	badID, _ := newUUIDv7String()
	_, err = commitHuman(ctx, store, 0, tag, []EntityMutation{{Op: "create", KindID: kindID, EntityID: badID, Plane: "intended", Fields: map[string]any{"label": "sub"}, Slots: cidrSlot("leaf", "10.1.1.128/25")}}, nil)
	mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint")
	_, err = commitHuman(ctx, store, 0, tag, []EntityMutation{{Op: "create", KindID: kindID, EntityID: badID, Plane: "intended", Fields: map[string]any{"label": "dup"}, Slots: cidrSlot("leaf", "10.1.1.0/24")}}, nil)
	mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint")

	// Branch B orphan-delete, leaf-under-leaf, and duplicate checks against inherited main@S_base.
	br, err := store.CreateBranch(ctx, BranchSpec{BranchID: nextTestBranchID(), Name: "b/" + tag, ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	_, err = commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{{Op: "delete", KindID: kindID, EntityID: c16, Plane: "intended"}}, nil)
	ce = mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint")
	if ce.WitnessEntityID != l1 && ce.WitnessEntityID != l2 {
		t.Fatalf("unexpected branch orphan witness %s", ce.WitnessEntityID)
	}
	_, err = commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{{Op: "create", KindID: kindID, EntityID: badID, Plane: "intended", Fields: map[string]any{"label": "bsub"}, Slots: cidrSlot("leaf", "10.1.1.128/25")}}, nil)
	mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint")
	_, err = commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{{Op: "create", KindID: kindID, EntityID: badID, Plane: "intended", Fields: map[string]any{"label": "bdup"}, Slots: cidrSlot("leaf", "10.1.2.0/24")}}, nil)
	mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint")

	// Batch deleting c16 together with its active children succeeds.
	if _, err := commitHuman(ctx, store, br.BranchID, tag, []EntityMutation{
		{Op: "delete", KindID: kindID, EntityID: c16, Plane: "intended"},
		{Op: "delete", KindID: kindID, EntityID: l1, Plane: "intended"},
		{Op: "delete", KindID: kindID, EntityID: l2, Plane: "intended"},
	}, nil); err != nil {
		t.Fatalf("batch delete container+children failed: %v", err)
	}

	// EXPLAIN (ANALYZE, BUFFERS) proof on idx_cidr_slots_gist with 600 seeded rows.
	sk, _ := EncodeScopeKey(defaultNamespaceID, scope)
	for i := 0; i < 600; i++ {
		id, _ := newUUIDv7String()
		cidr := fmt.Sprintf("10.%d.%d.0/24", 10+i/250, i%250)
		if _, err := store.pool.Exec(ctx, `
			INSERT INTO constraint_cidr_slots (branch_id, binding_id, scope_key, entity_id, prefix_role, val_cidr, sys_range)
			VALUES (0, $1, $2, $3::uuid, 'leaf', $4::cidr, int8range(0, NULL, '[)'))`,
			bID, sk, id, cidr); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, `ANALYZE constraint_cidr_slots`); err != nil {
		t.Fatal(err)
	}
	plan := readExplainPlan(t, ctx, conn,
		`EXPLAIN (ANALYZE, BUFFERS)
		 SELECT entity_id FROM constraint_cidr_slots WHERE branch_id = $1 AND binding_id = $2 AND scope_key = $3 AND val_cidr && '10.11.42.0/24'::cidr AND upper_inf(sys_range)
		 UNION ALL
		 SELECT entity_id FROM constraint_cidr_slots WHERE branch_id = 0 AND binding_id = $2 AND scope_key = $3 AND val_cidr && '10.11.42.0/24'::cidr AND sys_range @> 0::bigint`,
		br.BranchID, bID, sk)
	t.Logf("Suite 2 EXPLAIN:\n%s", plan)
	if !strings.Contains(plan, "idx_cidr_slots_gist") || (!strings.Contains(plan, "Index Scan") && !strings.Contains(plan, "Bitmap Index Scan")) {
		t.Fatalf("expected Index Scan on idx_cidr_slots_gist, got:\n%s", plan)
	}
	if strings.Contains(plan, "Seq Scan") {
		t.Fatalf("unexpected Seq Scan in Suite 2 plan:\n%s", plan)
	}
}

func TestPG_ADR0012_Suite5_DAGConcurrencyDiamondBranchAndBudget(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1. 50-layer diamond DAG (151 vertices, 2^50 paths, <50ms cycle probe, zero overflow).
	dTag := fmt.Sprintf("diamond_%d", time.Now().UnixNano())
	dKind, dBind, dScope := registerTestKindAndBinding(t, ctx, store, dTag, "dag_acyclic")
	createNodes := func(count int, kID, tag string) []string {
		ids := make([]string, count)
		muts := make([]EntityMutation, count)
		for i := 0; i < count; i++ {
			id, _ := newUUIDv7String()
			ids[i] = id
			muts[i] = EntityMutation{Op: "create", KindID: kID, EntityID: id, Plane: "intended", Fields: map[string]any{"label": fmt.Sprintf("n%d", i)}}
		}
		if _, err := commitHuman(ctx, store, 0, tag, muts, nil); err != nil {
			t.Fatalf("createNodes failed: %v", err)
		}
		return ids
	}

	nodes := createNodes(151, dKind, dTag)
	edges := make([]DAGEdgeWrite, 0, 200)
	prev := nodes[0]
	idx := 1
	for layer := 0; layer < 50; layer++ {
		a, b, m := nodes[idx], nodes[idx+1], nodes[idx+2]
		idx += 3
		for _, pair := range [][2]string{{prev, a}, {prev, b}, {a, m}, {b, m}} {
			eID, _ := newUUIDv7String()
			edges = append(edges, DAGEdgeWrite{Op: "insert", BindingID: dBind, ScopeValues: dScope, EdgeID: eID, SrcID: pair[0], DstID: pair[1]})
		}
		prev = m
	}
	if _, err := commitHuman(ctx, store, 0, dTag, nil, edges); err != nil {
		t.Fatalf("50-layer diamond insert failed: %v", err)
	}
	closeEdgeID, _ := newUUIDv7String()
	start := time.Now()
	_, err := commitHuman(ctx, store, 0, dTag, nil, []DAGEdgeWrite{
		{Op: "insert", BindingID: dBind, ScopeValues: dScope, EdgeID: closeEdgeID, SrcID: prev, DstID: nodes[0]},
	})
	elapsed := time.Since(start)
	ce := mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "dag_acyclic")
	if len(ce.WitnessPath) < 3 || ce.WitnessPath[0] != prev || ce.WitnessPath[len(ce.WitnessPath)-1] != prev {
		t.Fatalf("invalid diamond witness path (len=%d): %v", len(ce.WitnessPath), ce.WitnessPath)
	}
	t.Logf("Suite 5 50-layer diamond cycle probe (151 vertices, 2^50 paths): %v (witness len=%d)", elapsed, len(ce.WitnessPath))
	if elapsed > 50*time.Millisecond {
		t.Fatalf("diamond cycle probe took %v, expected <50ms", elapsed)
	}

	// 2. CONSTRAINT_BUDGET_EXCEEDED when MaxTraversalNodes exceeded (extra is unreachable from nodes[0]).
	extra := createNodes(1, dKind, dTag)[0]
	budEdgeID, _ := newUUIDv7String()
	_, err = commitHuman(ctx, store, 0, dTag, nil, []DAGEdgeWrite{
		{Op: "insert", BindingID: dBind, ScopeValues: dScope, EdgeID: budEdgeID, SrcID: extra, DstID: nodes[0], MaxTraversalNodes: 5},
	})
	mustConstraintErr(t, err, "CONSTRAINT_BUDGET_EXCEEDED", "dag_acyclic")

	// 3. Branch B hybrid cycle detection + tombstoned-edge cycle break.
	bTag := fmt.Sprintf("dagbr_%d", time.Now().UnixNano())
	bKind, bBind, bScope := registerTestKindAndBinding(t, ctx, store, bTag, "dag_acyclic")
	bn := createNodes(4, bKind, bTag) // A=0, B=1, C=2, D=3
	eAB, _ := newUUIDv7String()
	eBC, _ := newUUIDv7String()
	eCD, _ := newUUIDv7String()
	eDA, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, 0, bTag, nil, []DAGEdgeWrite{
		{Op: "insert", BindingID: bBind, ScopeValues: bScope, EdgeID: eAB, SrcID: bn[0], DstID: bn[1]},
		{Op: "insert", BindingID: bBind, ScopeValues: bScope, EdgeID: eBC, SrcID: bn[1], DstID: bn[2]},
	}); err != nil {
		t.Fatal(err)
	}
	br, err := store.CreateBranch(ctx, BranchSpec{BranchID: nextTestBranchID(), Name: "b/" + bTag, ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commitHuman(ctx, store, br.BranchID, bTag, nil, []DAGEdgeWrite{
		{Op: "insert", BindingID: bBind, ScopeValues: bScope, EdgeID: eCD, SrcID: bn[2], DstID: bn[3]},
	}); err != nil {
		t.Fatal(err)
	}
	_, err = commitHuman(ctx, store, br.BranchID, bTag, nil, []DAGEdgeWrite{
		{Op: "insert", BindingID: bBind, ScopeValues: bScope, EdgeID: eDA, SrcID: bn[3], DstID: bn[0]},
	})
	ce = mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "dag_acyclic")
	if len(ce.WitnessPath) != 5 {
		t.Fatalf("expected 5-element cycle witness [D,A,B,C,D], got %v", ce.WitnessPath)
	}
	// Tombstone main edge B->C and add D->A in same batch -> succeeds!
	if _, err := commitHuman(ctx, store, br.BranchID, bTag, nil, []DAGEdgeWrite{
		{Op: "delete", BindingID: bBind, ScopeValues: bScope, EdgeID: eBC},
		{Op: "insert", BindingID: bBind, ScopeValues: bScope, EdgeID: eDA, SrcID: bn[3], DstID: bn[0]},
	}); err != nil {
		t.Fatalf("tombstoned-edge cycle break failed: %v", err)
	}

	// 4. 32-worker concurrent mixed DAG edge inserts/deletes: 0 40P01 deadlocks, 0 cycles.
	cTag := fmt.Sprintf("dagconc_%d", time.Now().UnixNano())
	cKind, cBind, cScope := registerTestKindAndBinding(t, ctx, store, cTag, "dag_acyclic")
	cn := createNodes(12, cKind, cTag)
	var deadlocks atomic.Int64
	var wg sync.WaitGroup
	startCh := make(chan struct{})
	for w := 0; w < 32; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(id + 1)))
			var owned []string
			<-startCh
			for i := 0; i < 6; i++ {
				if len(owned) > 0 && rng.Intn(3) == 0 {
					delID := owned[0]
					owned = owned[1:]
					_, err := commitHuman(ctx, store, 0, cTag, nil, []DAGEdgeWrite{
						{Op: "delete", BindingID: cBind, ScopeValues: cScope, EdgeID: delID},
					})
					if IsSQLState(err, "40P01") {
						deadlocks.Add(1)
					}
					continue
				}
				u := cn[rng.Intn(len(cn))]
				v := cn[rng.Intn(len(cn))]
				eID, _ := newUUIDv7String()
				_, err := commitHuman(ctx, store, 0, cTag, nil, []DAGEdgeWrite{
					{Op: "insert", BindingID: cBind, ScopeValues: cScope, EdgeID: eID, SrcID: u, DstID: v},
				})
				if IsSQLState(err, "40P01") {
					deadlocks.Add(1)
				} else if err == nil {
					owned = append(owned, eID)
				}
			}
		}(w)
	}
	close(startCh)
	wg.Wait()
	if deadlocks.Load() != 0 {
		t.Fatalf("observed %d SQLSTATE 40P01 deadlocks", deadlocks.Load())
	}

	cSK, _ := EncodeScopeKey(defaultNamespaceID, cScope)
	rows, err := store.pool.Query(ctx, `SELECT src_id::text, dst_id::text FROM constraint_dag_edges WHERE branch_id = 0 AND binding_id = $1 AND scope_key = $2 AND upper_inf(sys_range)`, cBind, cSK)
	if err != nil {
		t.Fatal(err)
	}
	adj := map[string][]string{}
	var u, v string
	if _, err := pgx.ForEachRow(rows, []any{&u, &v}, func() error { adj[u] = append(adj[u], v); return nil }); err != nil {
		t.Fatal(err)
	}
	color := map[string]int{} // 0=unvisited, 1=active, 2=done
	var dfs func(string) bool
	dfs = func(n string) bool {
		color[n] = 1
		for _, nxt := range adj[n] {
			if color[nxt] == 1 || (color[nxt] == 0 && dfs(nxt)) {
				return true
			}
		}
		color[n] = 2
		return false
	}
	for _, n := range cn {
		if color[n] == 0 && dfs(n) {
			t.Fatalf("cycle admitted in concurrent DAG stress test")
		}
	}
	t.Logf("Suite 5 32-worker concurrent DAG stress: 0 deadlocks, 0 cycles admitted")
}

func TestPG_UpdateWithNilSlotsPreservesActiveConstraints(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tag := fmt.Sprintf("nilslots_%d", time.Now().UnixNano())
	kindID, uniqBID, scope := registerTestKindAndBinding(t, ctx, store, tag, "unique_tuple")
	packID := "test.constraints." + tag

	insertBinding := func(primitive string) int64 {
		var bID int64
		if err := store.pool.QueryRow(ctx, `
			INSERT INTO constraint_bindings (
				pack_id, target_kind, constraint_id, primitive, plane, definition_digest, schema_bundle_id
			) VALUES ($1, $2, $3, $4, 'intended', $5, $6)
			ON CONFLICT (pack_id, target_kind, constraint_id, definition_digest)
			DO UPDATE SET schema_bundle_id = EXCLUDED.schema_bundle_id
			RETURNING binding_id`,
			packID, kindID, "c_"+tag+"_"+primitive, primitive, "dig_"+tag+"_"+primitive, defaultBundleID).Scan(&bID); err != nil {
			t.Fatalf("insert constraint_bindings(%s): %v", primitive, err)
		}
		return bID
	}
	rangeBID := insertBinding("range_non_overlap")
	cidrBID := insertBinding("prefix_containment_or_disjoint")

	e1, _ := newUUIDv7String()
	child, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	tuple := []UniqueFieldValue{{Tag: 1, Bytes: []byte("slot-key")}}

	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{
			Op: "create", KindID: kindID, EntityID: e1, Plane: "intended",
			Fields: map[string]any{"label": "initial"},
			Slots: []SlotWrite{
				{BindingID: uniqBID, Primitive: "unique_tuple", ScopeValues: scope, TupleValues: tuple, NullSemantics: "nulls_distinct"},
				{BindingID: rangeBID, Primitive: "range_non_overlap", ScopeValues: scope, RangeKind: "int4range", RangeLiteral: "[10,20)"},
				{BindingID: cidrBID, Primitive: "prefix_containment_or_disjoint", ScopeValues: scope, CIDRMode: "hierarchy_disjoint_peers", PrefixRole: "container", CIDR: "10.50.0.0/16"},
			},
		},
		{
			Op: "create", KindID: kindID, EntityID: child, Plane: "intended",
			Fields: map[string]any{"label": "child"},
			Slots: []SlotWrite{
				{BindingID: cidrBID, Primitive: "prefix_containment_or_disjoint", ScopeValues: scope, CIDRMode: "hierarchy_disjoint_peers", PrefixRole: "leaf", CIDR: "10.50.1.0/24"},
			},
		},
	}, nil); err != nil {
		t.Fatalf("seed entities failed: %v", err)
	}

	// Scalar-only update (Slots: nil) must preserve all active slots and skip CIDR orphan check.
	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "adopted"}, Slots: nil},
	}, nil); err != nil {
		t.Fatalf("scalar update with Slots: nil failed: %v", err)
	}

	countActive := func(query string) int {
		t.Helper()
		var n int
		if err := store.pool.QueryRow(ctx, query, e1).Scan(&n); err != nil {
			t.Fatalf("count active slots: %v", err)
		}
		return n
	}
	if n := countActive(`SELECT count(*) FROM constraint_unique_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND sys_to IS NULL`); n != 1 {
		t.Fatalf("expected 1 active unique slot after Slots:nil update, got %d", n)
	}
	if n := countActive(`SELECT count(*) FROM constraint_int4range_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range)`); n != 1 {
		t.Fatalf("expected 1 active range slot after Slots:nil update, got %d", n)
	}
	if n := countActive(`SELECT count(*) FROM constraint_cidr_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range)`); n != 1 {
		t.Fatalf("expected 1 active CIDR slot after Slots:nil update, got %d", n)
	}

	// Explicit empty slice ([]SlotWrite{}) must still run checkCIDROrphansTx while child is active.
	_, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "clear-blocked"}, Slots: []SlotWrite{}},
	}, nil)
	mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint")

	// After deleting child, explicit empty slice ([]SlotWrite{}) clears all active slots.
	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{Op: "delete", KindID: kindID, EntityID: child, Plane: "intended"},
		{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "cleared"}, Slots: []SlotWrite{}},
	}, nil); err != nil {
		t.Fatalf("explicit clear with Slots: []SlotWrite{} failed: %v", err)
	}
	if n := countActive(`SELECT count(*) FROM constraint_unique_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND sys_to IS NULL`); n != 0 {
		t.Fatalf("expected 0 active unique slots after explicit clear, got %d", n)
	}
	if n := countActive(`SELECT count(*) FROM constraint_int4range_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range)`); n != 0 {
		t.Fatalf("expected 0 active range slots after explicit clear, got %d", n)
	}
	if n := countActive(`SELECT count(*) FROM constraint_cidr_slots WHERE branch_id = 0 AND entity_id = $1::uuid AND upper_inf(sys_range)`); n != 0 {
		t.Fatalf("expected 0 active CIDR slots after explicit clear, got %d", n)
	}

	// Verify reclaimed unique, range, and CIDR slots can now be claimed by e2.
	if _, err := commitHuman(ctx, store, 0, tag, []EntityMutation{
		{
			Op: "create", KindID: kindID, EntityID: e2, Plane: "intended",
			Fields: map[string]any{"label": "reclaimed"},
			Slots: []SlotWrite{
				{BindingID: uniqBID, Primitive: "unique_tuple", ScopeValues: scope, TupleValues: tuple, NullSemantics: "nulls_distinct"},
				{BindingID: rangeBID, Primitive: "range_non_overlap", ScopeValues: scope, RangeKind: "int4range", RangeLiteral: "[10,20)"},
				{BindingID: cidrBID, Primitive: "prefix_containment_or_disjoint", ScopeValues: scope, CIDRMode: "hierarchy_disjoint_peers", PrefixRole: "container", CIDR: "10.50.0.0/16"},
			},
		},
	}, nil); err != nil {
		t.Fatalf("reclaim after explicit slot clear failed: %v", err)
	}
}

func readExplainPlan(t *testing.T, ctx context.Context, conn *pgx.Conn, query string, args ...any) string {
	t.Helper()
	rows, err := conn.Query(ctx, query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN failed: %v", err)
	}
	var line string
	var b strings.Builder
	if _, err := pgx.ForEachRow(rows, []any{&line}, func() error {
		b.WriteString(line)
		b.WriteByte('\n')
		return nil
	}); err != nil {
		t.Fatalf("read EXPLAIN rows: %v", err)
	}
	return b.String()
}

func TestPG_FreeGapsHintAndLiveEntityRef(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	// 1. FreeGapsHint on range_non_overlap (main + branch overlay).
	rTag := fmt.Sprintf("gaps_rng_%d", time.Now().UnixNano())
	rKind, rBID, rScope := registerTestKindAndBinding(t, ctx, store, rTag, "range_non_overlap")
	rngSlot := func(lit string) []SlotWrite {
		return []SlotWrite{{BindingID: rBID, Primitive: "range_non_overlap", ScopeValues: rScope, RangeKind: "int4range", RangeLiteral: lit}}
	}
	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	eBad, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, 0, rTag, []EntityMutation{
		{Op: "create", KindID: rKind, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "r1"}, Slots: rngSlot("[10,20)")},
		{Op: "create", KindID: rKind, EntityID: e2, Plane: "intended", Fields: map[string]any{"label": "r2"}, Slots: rngSlot("[25,35)")},
	}, nil); err != nil {
		t.Fatalf("seed range entities: %v", err)
	}
	_, err := commitHuman(ctx, store, 0, rTag, []EntityMutation{
		{Op: "create", KindID: rKind, EntityID: eBad, Plane: "intended", Fields: map[string]any{"label": "overlap"}, Slots: rngSlot("[12,17)")},
	}, nil)
	ce := mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "range_non_overlap")
	if len(ce.FreeGapsHint) == 0 || len(ce.FreeGapsHint) > 3 || ce.FreeGapsHint[0] != "[20,25)" {
		t.Fatalf("expected [20,25) first in <=3 range FreeGapsHint, got %v", ce.FreeGapsHint)
	}
	br, err := store.CreateBranch(ctx, BranchSpec{BranchID: nextTestBranchID(), Name: "b/" + rTag, ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	_, err = commitHuman(ctx, store, br.BranchID, rTag, []EntityMutation{
		{Op: "create", KindID: rKind, EntityID: eBad, Plane: "intended", Fields: map[string]any{"label": "b-overlap"}, Slots: rngSlot("[12,17)")},
	}, nil)
	ce = mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "range_non_overlap")
	if len(ce.FreeGapsHint) == 0 || len(ce.FreeGapsHint) > 3 || ce.FreeGapsHint[0] != "[20,25)" {
		t.Fatalf("expected branch overlay FreeGapsHint [20,25), got %v", ce.FreeGapsHint)
	}

	// 2. FreeGapsHint on prefix_containment_or_disjoint under container 10.90.0.0/16.
	cTag := fmt.Sprintf("gaps_cidr_%d", time.Now().UnixNano())
	cKind, cBID, cScope := registerTestKindAndBinding(t, ctx, store, cTag, "prefix_containment_or_disjoint")
	cidrSlot := func(role, pfx string) []SlotWrite {
		return []SlotWrite{{BindingID: cBID, Primitive: "prefix_containment_or_disjoint", ScopeValues: cScope, CIDRMode: "hierarchy_disjoint_peers", PrefixRole: role, CIDR: pfx}}
	}
	cParent, _ := newUUIDv7String()
	cLeaf1, _ := newUUIDv7String()
	cConflict, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, 0, cTag, []EntityMutation{
		{Op: "create", KindID: cKind, EntityID: cParent, Plane: "intended", Fields: map[string]any{"label": "parent"}, Slots: cidrSlot("container", "10.90.0.0/16")},
		{Op: "create", KindID: cKind, EntityID: cLeaf1, Plane: "intended", Fields: map[string]any{"label": "leaf1"}, Slots: cidrSlot("leaf", "10.90.0.0/24")},
	}, nil); err != nil {
		t.Fatalf("seed cidr entities: %v", err)
	}
	_, err = commitHuman(ctx, store, 0, cTag, []EntityMutation{
		{Op: "create", KindID: cKind, EntityID: cConflict, Plane: "intended", Fields: map[string]any{"label": "dup"}, Slots: cidrSlot("leaf", "10.90.0.0/24")},
	}, nil)
	ce = mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "prefix_containment_or_disjoint")
	if len(ce.FreeGapsHint) == 0 || len(ce.FreeGapsHint) > 3 || ce.FreeGapsHint[0] != "10.90.1.0/24" {
		t.Fatalf("expected CIDR FreeGapsHint starting with 10.90.1.0/24, got %v", ce.FreeGapsHint)
	}

	// 3. Live entity_ref verification (missing_entity_ref, same-batch parent+child, branch tombstones).
	refTag := fmt.Sprintf("entref_%d", time.Now().UnixNano())
	packID := "test.refs." + refTag
	// Name child "Alpha" and parent "Parent" so child sorts BEFORE parent alphabetically in sortEntitiesAndSlots.
	parentKind := packID + ".Parent"
	childKind := packID + ".Alpha"
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID: packID, KindName: "Parent", KindID: parentKind, SchemaBundleID: defaultBundleID, StorageEpoch: 1,
		SpecTable:   BuildIdentifier("kind_", packID+"\x00Parent", refTag, "_e1_spec"),
		ObsTable:    BuildIdentifier("kind_", packID+"\x00Parent", refTag, "_e1_obs"),
		SpecColumns: []ColumnDef{{Name: "title", SQLType: "text"}},
	}); err != nil {
		t.Fatalf("ApplyKindDDL parent: %v", err)
	}
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID: packID, KindName: "Alpha", KindID: childKind, SchemaBundleID: defaultBundleID, StorageEpoch: 1,
		SpecTable:   BuildIdentifier("kind_", packID+"\x00Alpha", refTag, "_e1_spec"),
		ObsTable:    BuildIdentifier("kind_", packID+"\x00Alpha", refTag, "_e1_obs"),
		SpecColumns: []ColumnDef{{Name: "parent_id", SQLType: "uuid"}, {Name: "title", SQLType: "text"}},
		FieldConstraints: []FieldConstraintSpec{
			{KindID: childKind, Field: "parent_id", Plane: "intended", Required: true, TargetKind: parentKind},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL child: %v", err)
	}

	missingParent, _ := newUUIDv7String()
	orphanChild, _ := newUUIDv7String()
	_, err = commitHuman(ctx, store, 0, refTag, []EntityMutation{
		{Op: "create", KindID: childKind, EntityID: orphanChild, Plane: "intended", Fields: map[string]any{"parent_id": missingParent, "title": "orphan"}},
	}, nil)
	mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "missing_entity_ref")

	// Same-batch create of Parent + Alpha child succeeds.
	p1, _ := newUUIDv7String()
	c1, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, 0, refTag, []EntityMutation{
		{Op: "create", KindID: childKind, EntityID: c1, Plane: "intended", Fields: map[string]any{"parent_id": p1, "title": "c1"}},
		{Op: "create", KindID: parentKind, EntityID: p1, Plane: "intended", Fields: map[string]any{"title": "p1"}},
	}, nil); err != nil {
		t.Fatalf("same-batch parent+child create failed: %v", err)
	}

	// Branch overlay: referencing inherited main parent succeeds; referencing tombstoned parent fails.
	refBr, err := store.CreateBranch(ctx, BranchSpec{BranchID: nextTestBranchID(), Name: "b/" + refTag, ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	c2, _ := newUUIDv7String()
	if _, err := commitHuman(ctx, store, refBr.BranchID, refTag, []EntityMutation{
		{Op: "create", KindID: childKind, EntityID: c2, Plane: "intended", Fields: map[string]any{"parent_id": p1, "title": "c2-ok"}},
	}, nil); err != nil {
		t.Fatalf("branch child referencing main parent failed: %v", err)
	}
	if _, err := commitHuman(ctx, store, refBr.BranchID, refTag, []EntityMutation{
		{Op: "delete", KindID: parentKind, EntityID: p1, Plane: "intended"},
	}, nil); err != nil {
		t.Fatalf("branch tombstone parent failed: %v", err)
	}
	c3, _ := newUUIDv7String()
	_, err = commitHuman(ctx, store, refBr.BranchID, refTag, []EntityMutation{
		{Op: "create", KindID: childKind, EntityID: c3, Plane: "intended", Fields: map[string]any{"parent_id": p1, "title": "c3-tombstoned"}},
	}, nil)
	mustConstraintErr(t, err, "CONSTRAINT_VIOLATION", "missing_entity_ref")
}
