package kernel

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPG_SyncBundleDDL_IdempotentAndAdditiveSafeguardFieldIDs(t *testing.T) {
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	emptyRep, err := store.SyncBundleDDL(ctx, BundleDDLPlan{}, 0)
	if err != nil || emptyRep.DDLEpoch != store.CurrentDDLEpoch() {
		t.Fatalf("empty SyncBundleDDL: rep=%+v err=%v", emptyRep, err)
	}
	if _, err := store.SyncBundleDDL(ctx, BundleDDLPlan{Kinds: []KindDDLPlan{{KindID: "x"}}}, 0); err == nil {
		t.Fatal("expected empty bundle_id with kinds to fail")
	}

	packID := "net.sync"
	kindName := "Router"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs")

	baseBinding := ConstraintBindingSpec{
		PackID:           packID,
		TargetKind:       kindID,
		ConstraintID:     "uniq_hostname",
		Primitive:        "unique_tuple",
		Plane:            "intended",
		TargetFields:     []string{"hostname"},
		DefinitionDigest: "sha256:uniq-hostname-v1",
	}
	relBinding := ConstraintBindingSpec{
		PackID:           packID,
		TargetKind:       packID + ".uplink",
		ConstraintID:     "dag_uplink",
		Primitive:        "dag_acyclic",
		Plane:            "intended",
		DefinitionDigest: "sha256:dag-uplink-v1",
	}

	planV1 := BundleDDLPlan{
		BundleID:           "bndl_sync_v1",
		CompatibilityClass: "additive_compatible",
		PackDigests:        map[string]string{packID: "sha256:pack-v1"},
		Kinds: []KindDDLPlan{{
			PackID:       packID,
			KindName:     kindName,
			KindID:       kindID,
			StorageEpoch: 1,
			SpecTable:    specTbl,
			ObsTable:     obsTbl,
			SpecColumns: []ColumnDef{
				{Name: "hostname", SQLType: "text"},
				{Name: "mtu", SQLType: "integer"},
				{Name: "updated_at", SQLType: "timestamptz"},
				{Name: "tags", SQLType: "text[]"},
			},
			ObsColumns: []ColumnDef{
				{Name: "mtu", SQLType: "integer"},
				{Name: "uptime_sec", SQLType: "bigint"},
			},
			Bindings: []ConstraintBindingSpec{baseBinding},
			FieldConstraints: []FieldConstraintSpec{
				{KindID: kindID, Field: "hostname", Plane: "intended", ObservedConstraint: "warn_and_drift", Required: true},
				{KindID: kindID, Field: "mtu", Plane: "paired", ObservedConstraint: "warn_and_drift", Min: f64ptr(1280), Max: f64ptr(9216)},
			},
		}},
		RelationBindings: []ConstraintBindingSpec{relBinding},
	}

	epochBefore := store.CurrentDDLEpoch()
	rep1, err := store.SyncBundleDDL(ctx, planV1, 3*time.Second)
	if err != nil {
		t.Fatalf("SyncBundleDDL v1: %v", err)
	}
	if rep1.BundleID != "bndl_sync_v1" || !slices.Equal(rep1.CreatedKinds, []string{kindID}) || len(rep1.AddedColumns) != 0 || rep1.DDLEpoch <= epochBefore {
		t.Fatalf("unexpected v1 report: %+v (epochBefore=%d)", rep1, epochBefore)
	}
	mainBr, err := store.GetBranch(ctx, 0)
	if err != nil || mainBr.PinnedSchemaBundleID != "bndl_sync_v1" {
		t.Fatalf("expected main pinned to bndl_sync_v1, got %+v err=%v", mainBr, err)
	}
	v1Bindings, err := store.ListConstraintBindings(ctx, "bndl_sync_v1", "")
	if err != nil || len(v1Bindings) != 2 {
		t.Fatalf("expected 2 bindings on bndl_sync_v1, got %+v err=%v", v1Bindings, err)
	}

	// Second identical SyncBundleDDL must be an idempotent no-op without bumping ddl_epoch.
	rep1Noop, err := store.SyncBundleDDL(ctx, planV1, 3*time.Second)
	if err != nil {
		t.Fatalf("SyncBundleDDL v1 idempotent re-run: %v", err)
	}
	if rep1Noop.DDLEpoch != rep1.DDLEpoch || len(rep1Noop.CreatedKinds) != 0 || len(rep1Noop.AddedColumns) != 0 {
		t.Fatalf("expected idempotent no-op at epoch %d, got %+v", rep1.DDLEpoch, rep1Noop)
	}

	recV1, err := store.ActiveKindTable(ctx, kindID)
	if err != nil {
		t.Fatalf("ActiveKindTable v1: %v", err)
	}
	origFieldIDs := make(map[string]int16, len(recV1.FieldIDs))
	for k, v := range recV1.FieldIDs {
		origFieldIDs[k] = v
	}
	if len(origFieldIDs) != 5 {
		t.Fatalf("expected 5 initial field IDs, got %+v", origFieldIDs)
	}

	// Commit an entity on v1 before additive sync.
	ent1, _ := newUUIDv7String()
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_ops",
		PrincipalType:   "human",
		CausalRequestID: "sync-seed-v1",
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: ent1,
			Fields:   map[string]any{"hostname": "rtr-01", "mtu": int32(1500)},
		}},
	}); err != nil {
		t.Fatalf("seed v1 entity: %v", err)
	}

	// Plan v2: additive nullable spec ("aaa_token_ref"), obs ("obs_temp"), and paired ("role") columns
	// with optional enum and secret_ref constraints (Required: false).
	planV2 := BundleDDLPlan{
		BundleID:           "bndl_sync_v2",
		CompatibilityClass: "additive_compatible",
		PackDigests:        map[string]string{packID: "sha256:pack-v2"},
		Kinds: []KindDDLPlan{{
			PackID:       packID,
			KindName:     kindName,
			KindID:       kindID,
			StorageEpoch: 1,
			SpecTable:    specTbl,
			ObsTable:     obsTbl,
			SpecColumns: []ColumnDef{
				{Name: "hostname", SQLType: "text"},
				{Name: "mtu", SQLType: "integer"},
				{Name: "updated_at", SQLType: "timestamptz"},
				{Name: "tags", SQLType: "text[]"},
				{Name: "aaa_token_ref", SQLType: "text"},
				{Name: "role", SQLType: "text"},
			},
			ObsColumns: []ColumnDef{
				{Name: "mtu", SQLType: "integer"},
				{Name: "uptime_sec", SQLType: "bigint"},
				{Name: "obs_temp", SQLType: "double precision"},
				{Name: "role", SQLType: "text"},
			},
			Bindings: []ConstraintBindingSpec{baseBinding},
			FieldConstraints: []FieldConstraintSpec{
				{KindID: kindID, Field: "hostname", Plane: "intended", ObservedConstraint: "warn_and_drift", Required: true},
				{KindID: kindID, Field: "mtu", Plane: "paired", ObservedConstraint: "warn_and_drift", Min: f64ptr(1280), Max: f64ptr(9216)},
				{KindID: kindID, Field: "aaa_token_ref", Plane: "intended", ObservedConstraint: "warn_and_drift", IsSecretRef: true},
				{KindID: kindID, Field: "role", Plane: "paired", ObservedConstraint: "warn_and_drift", AllowedValues: []string{"edge", "core", "spine"}},
			},
		}},
		RelationBindings: []ConstraintBindingSpec{relBinding},
	}

	rep2, err := store.SyncBundleDDL(ctx, planV2, 3*time.Second)
	if err != nil {
		t.Fatalf("SyncBundleDDL v2 additive: %v", err)
	}
	if rep2.DDLEpoch <= rep1.DDLEpoch || len(rep2.CreatedKinds) != 0 {
		t.Fatalf("expected epoch bump and 0 CreatedKinds on v2, got %+v", rep2)
	}
	wantAdded := []string{"aaa_token_ref", "obs_temp", "role"}
	if !slices.Equal(rep2.AddedColumns[kindID], wantAdded) {
		t.Fatalf("expected AddedColumns=%v, got %v", wantAdded, rep2.AddedColumns[kindID])
	}

	// Safeguard #1: every pre-existing column's field_id in field_ids_json MUST be 100% unchanged.
	recV2, err := store.ActiveKindTable(ctx, kindID)
	if err != nil {
		t.Fatalf("ActiveKindTable v2: %v", err)
	}
	for col, origID := range origFieldIDs {
		if gotID, ok := recV2.FieldIDs[col]; !ok || gotID != origID {
			t.Fatalf("Safeguard #1 violated for %q: orig=%d got=%d (ok=%v) all=%+v", col, origID, gotID, ok, recV2.FieldIDs)
		}
	}
	for _, addedCol := range wantAdded {
		if _, ok := recV2.FieldIDs[addedCol]; !ok {
			t.Fatalf("expected new field_id for %q in %+v", addedCol, recV2.FieldIDs)
		}
	}
	if len(recV2.FieldConstraints) != 4 {
		t.Fatalf("expected 4 FieldConstraints in field_rules_json, got %+v", recV2.FieldConstraints)
	}

	// Existing bindings must now match planV2.BundleID on ListConstraintBindings with identical BindingIDs.
	v2Bindings, err := store.ListConstraintBindings(ctx, "bndl_sync_v2", "")
	if err != nil || len(v2Bindings) != 2 || v2Bindings[0].BindingID != v1Bindings[0].BindingID {
		t.Fatalf("expected bindings re-associated to bndl_sync_v2 preserving BindingID, v1=%+v v2=%+v err=%v", v1Bindings, v2Bindings, err)
	}

	// Verify CommitMutation and ReadEntity work on newly added spec, obs, and paired columns,
	// and that new optional enum / secret_ref field rules are enforced!
	var ce *ConstraintError
	_, badSecretErr := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_ops",
		PrincipalType:   "human",
		CausalRequestID: "sync-bad-secret",
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: ent1,
			Fields:   map[string]any{"aaa_token_ref": "plaintext-not-allowed"},
		}},
	})
	if !errors.As(badSecretErr, &ce) || ce.Code != "CONSTRAINT_VIOLATION" {
		t.Fatalf("expected secret_ref CONSTRAINT_VIOLATION on new column, got %v", badSecretErr)
	}

	_, badEnumErr := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_ops",
		PrincipalType:   "human",
		CausalRequestID: "sync-bad-enum",
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: ent1,
			Fields:   map[string]any{"role": "invalid_role"},
		}},
	})
	if !errors.As(badEnumErr, &ce) || ce.Code != "CONSTRAINT_VIOLATION" {
		t.Fatalf("expected enum CONSTRAINT_VIOLATION on new column, got %v", badEnumErr)
	}

	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_ops",
		PrincipalType:   "human",
		CausalRequestID: "sync-write-intended-v2",
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: ent1,
			Fields:   map[string]any{"aaa_token_ref": "vault://net/router/token", "role": "spine"},
		}},
	}); err != nil {
		t.Fatalf("CommitMutation intended v2 columns: %v", err)
	}
	rcObs, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "observed",
		PrincipalID:     "rcn_telemetry",
		PrincipalType:   "reconciler",
		CausalRequestID: "sync-write-observed-v2",
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: ent1,
			Fields:   map[string]any{"mtu": int32(1500), "uptime_sec": int64(3600), "obs_temp": float64(42.5), "role": "spine"},
		}},
	})
	if err != nil {
		t.Fatalf("CommitMutation observed v2 columns: %v", err)
	}
	view, ok, err := store.ReadEntity(ctx, 0, rcObs.SnapshotSeq, kindID, ent1)
	if err != nil || !ok {
		t.Fatalf("ReadEntity v2: ok=%v err=%v", ok, err)
	}
	if view.Intended["aaa_token_ref"] != "vault://net/router/token" || view.Intended["role"] != "spine" {
		t.Fatalf("unexpected intended view: %+v", view.Intended)
	}
	if view.Observed["obs_temp"] != float64(42.5) || view.Observed["role"] != "spine" {
		t.Fatalf("unexpected observed view: %+v", view.Observed)
	}
}

func TestPG_SyncBundleDDL_RejectsNarrowingAndBreakingDeltas(t *testing.T) {
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	packID := "net.break"
	kindName := "Switch"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs")

	basePlan := func() BundleDDLPlan {
		return BundleDDLPlan{
			BundleID:           "bndl_break_v1",
			CompatibilityClass: "additive_compatible",
			Kinds: []KindDDLPlan{{
				PackID:       packID,
				KindName:     kindName,
				KindID:       kindID,
				StorageEpoch: 1,
				SpecTable:    specTbl,
				ObsTable:     obsTbl,
				SpecColumns: []ColumnDef{
					{Name: "name", SQLType: "text"},
					{Name: "vlan_count", SQLType: "integer"},
				},
				ObsColumns: []ColumnDef{
					{Name: "vlan_count", SQLType: "integer"},
				},
				FieldConstraints: []FieldConstraintSpec{
					{KindID: kindID, Field: "name", Plane: "intended", ObservedConstraint: "warn_and_drift", Required: true},
				},
			}},
			RelationBindings: []ConstraintBindingSpec{{
				PackID:           packID,
				TargetKind:       packID + ".spine_link",
				ConstraintID:     "dag_spine",
				Primitive:        "dag_acyclic",
				Plane:            "intended",
				DefinitionDigest: "sha256:dag-spine-v1",
			}},
		}
	}

	if _, err := store.SyncBundleDDL(ctx, basePlan(), 3*time.Second); err != nil {
		t.Fatalf("seed SyncBundleDDL: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*BundleDDLPlan)
	}{
		{
			name: "dropped_column",
			mutate: func(p *BundleDDLPlan) {
				p.BundleID = "bndl_drop_col"
				p.Kinds[0].SpecColumns = []ColumnDef{{Name: "name", SQLType: "text"}}
			},
		},
		{
			name: "column_sql_type_change_integer_to_text",
			mutate: func(p *BundleDDLPlan) {
				p.BundleID = "bndl_type_change"
				p.Kinds[0].SpecColumns[1].SQLType = "text"
			},
		},
		{
			name: "new_required_column",
			mutate: func(p *BundleDDLPlan) {
				p.BundleID = "bndl_new_req"
				p.Kinds[0].SpecColumns = append(p.Kinds[0].SpecColumns, ColumnDef{Name: "site_code", SQLType: "text"})
				p.Kinds[0].FieldConstraints = append(p.Kinds[0].FieldConstraints, FieldConstraintSpec{
					KindID: kindID, Field: "site_code", Plane: "intended", ObservedConstraint: "warn_and_drift", Required: true,
				})
			},
		},
		{
			name: "tightened_field_constraints_on_existing_column",
			mutate: func(p *BundleDDLPlan) {
				p.BundleID = "bndl_tighten_fc"
				p.Kinds[0].FieldConstraints = append(p.Kinds[0].FieldConstraints, FieldConstraintSpec{
					KindID: kindID, Field: "vlan_count", Plane: "paired", ObservedConstraint: "enforce", Min: f64ptr(1), Max: f64ptr(4094),
				})
			},
		},
		{
			name: "added_unique_tuple_binding_on_existing_kind",
			mutate: func(p *BundleDDLPlan) {
				p.BundleID = "bndl_add_uniq"
				p.Kinds[0].Bindings = []ConstraintBindingSpec{{
					PackID:           packID,
					TargetKind:       kindID,
					ConstraintID:     "uniq_name",
					Primitive:        "unique_tuple",
					Plane:            "intended",
					TargetFields:     []string{"name"},
					DefinitionDigest: "sha256:uniq-name-new",
				}}
			},
		},
		{
			name: "modified_relation_binding_digest",
			mutate: func(p *BundleDDLPlan) {
				p.BundleID = "bndl_mod_rel"
				p.RelationBindings[0].DefinitionDigest = "sha256:dag-spine-v2"
			},
		},
	}

	epochBefore := store.CurrentDDLEpoch()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := basePlan()
			tc.mutate(&candidate)
			_, err := store.SyncBundleDDL(ctx, candidate, 3*time.Second)
			var ce *ConstraintError
			if !errors.As(err, &ce) || ce.Code != "SCHEMA_MIGRATION_REQUIRED" {
				t.Fatalf("expected SCHEMA_MIGRATION_REQUIRED, got %v", err)
			}
			mainBr, gErr := store.GetBranch(ctx, 0)
			if gErr != nil || mainBr.PinnedSchemaBundleID != "bndl_break_v1" {
				t.Fatalf("main pin mutated after rejected sync: %+v err=%v", mainBr, gErr)
			}
			if store.CurrentDDLEpoch() != epochBefore {
				t.Fatalf("ddl_epoch bumped on rejected sync: before=%d now=%d", epochBefore, store.CurrentDDLEpoch())
			}
		})
	}
}

func TestPG_SyncBundleDDL_LockTimeoutContention(t *testing.T) {
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, dsn := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	packID := "net.lock"
	kindName := "Port"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs")

	plan := BundleDDLPlan{
		BundleID: "bndl_lock_v1",
		Kinds: []KindDDLPlan{{
			PackID:       packID,
			KindName:     kindName,
			KindID:       kindID,
			StorageEpoch: 1,
			SpecTable:    specTbl,
			ObsTable:     obsTbl,
			SpecColumns:  []ColumnDef{{Name: "speed_mbps", SQLType: "integer"}},
			ObsColumns:   []ColumnDef{{Name: "speed_mbps", SQLType: "integer"}},
		}},
	}

	blocker, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect blocker: %v", err)
	}
	defer func() { _ = blocker.Close(ctx) }()

	tx, err := blocker.Begin(ctx)
	if err != nil {
		t.Fatalf("begin blocker tx: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var lockedID int64
	if err := tx.QueryRow(ctx, `SELECT branch_id FROM branches WHERE branch_id = 0 FOR UPDATE`).Scan(&lockedID); err != nil {
		t.Fatalf("lock branches(0): %v", err)
	}

	start := time.Now()
	_, syncErr := store.SyncBundleDDL(ctx, plan, 150*time.Millisecond)
	elapsed := time.Since(start)
	var ce *ConstraintError
	if !errors.As(syncErr, &ce) || ce.Code != "DDL_LOCK_TIMEOUT" {
		t.Fatalf("expected DDL_LOCK_TIMEOUT, got %v", syncErr)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected fast lock_timeout abort (~150ms), took %v", elapsed)
	}

	// Release blocker lock and verify SyncBundleDDL succeeds cleanly afterwards.
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback blocker: %v", err)
	}
	rep, err := store.SyncBundleDDL(ctx, plan, 2*time.Second)
	if err != nil || !slices.Equal(rep.CreatedKinds, []string{kindID}) {
		t.Fatalf("SyncBundleDDL after lock release failed: rep=%+v err=%v", rep, err)
	}

	// Hold ACCESS EXCLUSIVE lock on specTbl and verify additive ALTER TABLE also times out cleanly.
	tx2, err := blocker.Begin(ctx)
	if err != nil {
		t.Fatalf("begin table blocker tx: %v", err)
	}
	defer func() { _ = tx2.Rollback(ctx) }()
	qSpec, err := QuoteIdentifier(specTbl)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Exec(ctx, "LOCK TABLE "+qSpec+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatalf("lock spec table: %v", err)
	}
	planAdd := plan
	planAdd.BundleID = "bndl_lock_v2"
	planAdd.Kinds = []KindDDLPlan{plan.Kinds[0]}
	planAdd.Kinds[0].SpecColumns = []ColumnDef{{Name: "speed_mbps", SQLType: "integer"}, {Name: "desc_text", SQLType: "text"}}
	_, addErr := store.SyncBundleDDL(ctx, planAdd, 150*time.Millisecond)
	if !errors.As(addErr, &ce) || ce.Code != "DDL_LOCK_TIMEOUT" {
		t.Fatalf("expected DDL_LOCK_TIMEOUT on locked spec table, got %v", addErr)
	}
}

func TestPG_SyncBundleDDL_AllAllowedColumnSQLTypesRoundTrip(t *testing.T) {
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	packID := "net.types"
	kindName := "AllTypes"
	kindID := packID + "." + kindName
	cols := []ColumnDef{
		{Name: "c_text", SQLType: "text"},
		{Name: "c_int", SQLType: "integer"},
		{Name: "c_big", SQLType: "bigint"},
		{Name: "c_flt", SQLType: "double precision"},
		{Name: "c_bool", SQLType: "boolean"},
		{Name: "c_ts", SQLType: "timestamptz"},
		{Name: "c_uuid", SQLType: "uuid"},
		{Name: "c_cidr", SQLType: "cidr"},
		{Name: "c_i4r", SQLType: "int4range"},
		{Name: "c_i8r", SQLType: "int8range"},
		{Name: "c_tsr", SQLType: "tstzrange"},
		{Name: "c_arr", SQLType: "text[]"},
		{Name: "c_json", SQLType: "jsonb"},
	}
	plan := BundleDDLPlan{
		BundleID: "bndl_alltypes_v1",
		Kinds: []KindDDLPlan{{
			PackID:       packID,
			KindName:     kindName,
			KindID:       kindID,
			StorageEpoch: 1,
			SpecTable:    BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec"),
			ObsTable:     BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs"),
			SpecColumns:  cols,
			ObsColumns:   cols,
		}},
	}
	rep1, err := store.SyncBundleDDL(ctx, plan, 2*time.Second)
	if err != nil {
		t.Fatalf("SyncBundleDDL all types v1: %v", err)
	}
	rep2, err := store.SyncBundleDDL(ctx, plan, 2*time.Second)
	if err != nil || rep2.DDLEpoch != rep1.DDLEpoch {
		t.Fatalf("SyncBundleDDL all types idempotent v2 failed: rep1=%+v rep2=%+v err=%v", rep1, rep2, err)
	}
}

func TestPG_SyncBundleDDL_DeactivatesRetiredKindsPreservingPhysicalTables(t *testing.T) {
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	kindAID := "net.legacy.LegacyRack"
	specA := BuildIdentifier("kind_", "net.legacy\x00LegacyRack", "net_legacy_LegacyRack", "_e1_spec")
	obsA := BuildIdentifier("kind_", "net.legacy\x00LegacyRack", "net_legacy_LegacyRack", "_e1_obs")
	kindPlanA := KindDDLPlan{
		PackID:       "net.legacy",
		KindName:     "LegacyRack",
		KindID:       kindAID,
		StorageEpoch: 1,
		SpecTable:    specA,
		ObsTable:     obsA,
		SpecColumns:  []ColumnDef{{Name: "rack_code", SQLType: "text"}},
		ObsColumns:   []ColumnDef{{Name: "power_watts", SQLType: "integer"}},
	}

	kindBID := "net.core.ActiveDevice"
	specB := BuildIdentifier("kind_", "net.core\x00ActiveDevice", "net_core_ActiveDevice", "_e1_spec")
	obsB := BuildIdentifier("kind_", "net.core\x00ActiveDevice", "net_core_ActiveDevice", "_e1_obs")
	kindPlanB := KindDDLPlan{
		PackID:       "net.core",
		KindName:     "ActiveDevice",
		KindID:       kindBID,
		StorageEpoch: 1,
		SpecTable:    specB,
		ObsTable:     obsB,
		SpecColumns:  []ColumnDef{{Name: "hostname", SQLType: "text"}},
		ObsColumns:   []ColumnDef{{Name: "uptime_sec", SQLType: "bigint"}},
	}

	planV1 := BundleDDLPlan{
		BundleID: "bndl_retire_v1",
		Kinds:    []KindDDLPlan{kindPlanA, kindPlanB},
	}
	rep1, err := store.SyncBundleDDL(ctx, planV1, 3*time.Second)
	if err != nil {
		t.Fatalf("SyncBundleDDL v1: %v", err)
	}
	if !slices.Equal(rep1.CreatedKinds, []string{kindAID, kindBID}) {
		t.Fatalf("expected created kinds [%s %s], got %+v", kindAID, kindBID, rep1)
	}

	// Seed an entity on kindA and verify historical data + provenance exist before retirement.
	entA, _ := newUUIDv7String()
	rcA, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_ops",
		PrincipalType:   "human",
		CausalRequestID: "retire-seed-a",
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindAID,
			EntityID: entA,
			Fields:   map[string]any{"rack_code": "RACK-42"},
		}},
	})
	if err != nil {
		t.Fatalf("seed kindA entity: %v", err)
	}

	activeV1, err := store.ListActiveKinds(ctx)
	if err != nil {
		t.Fatalf("ListActiveKinds v1: %v", err)
	}
	activeIDsV1 := make([]string, 0, len(activeV1))
	for _, k := range activeV1 {
		activeIDsV1 = append(activeIDsV1, k.KindID)
	}
	if !slices.Contains(activeIDsV1, kindAID) || !slices.Contains(activeIDsV1, kindBID) {
		t.Fatalf("expected both %s and %s active in v1, got %v", kindAID, kindBID, activeIDsV1)
	}

	// Sync Bundle V2 with kindB ONLY (same or new bundle_id -> test same bundle_id too to ensure deactivation alone bumps ddl_epoch!).
	planV2 := BundleDDLPlan{
		BundleID: "bndl_retire_v2",
		Kinds:    []KindDDLPlan{kindPlanB},
	}
	epochBeforeV2 := store.CurrentDDLEpoch()
	rep2, err := store.SyncBundleDDL(ctx, planV2, 3*time.Second)
	if err != nil {
		t.Fatalf("SyncBundleDDL v2 (retire kindA): %v", err)
	}
	if rep2.DDLEpoch <= epochBeforeV2 || rep2.DDLEpoch <= rep1.DDLEpoch {
		t.Fatalf("expected ddl_epoch bump on kind retirement: before=%d got=%d", epochBeforeV2, rep2.DDLEpoch)
	}
	if !slices.Equal(rep2.DeactivatedKinds, []string{kindAID}) {
		t.Fatalf("expected DeactivatedKinds=[%s], got %+v", kindAID, rep2)
	}

	// Re-running planV2 is an idempotent no-op without bumping ddl_epoch.
	rep2Noop, err := store.SyncBundleDDL(ctx, planV2, 3*time.Second)
	if err != nil || rep2Noop.DDLEpoch != rep2.DDLEpoch || len(rep2Noop.DeactivatedKinds) != 0 {
		t.Fatalf("expected idempotent v2 re-run at epoch %d, got rep=%+v err=%v", rep2.DDLEpoch, rep2Noop, err)
	}

	// ListActiveKinds hides retired kindA while keeping kindB active.
	activeV2, err := store.ListActiveKinds(ctx)
	if err != nil {
		t.Fatalf("ListActiveKinds v2: %v", err)
	}
	var activeIDsV2 []string
	for _, k := range activeV2 {
		activeIDsV2 = append(activeIDsV2, k.KindID)
	}
	if slices.Contains(activeIDsV2, kindAID) || !slices.Contains(activeIDsV2, kindBID) {
		t.Fatalf("expected %s deactivated and %s active, got %v", kindAID, kindBID, activeIDsV2)
	}
	if _, err := store.ActiveKindTable(ctx, kindAID); err == nil {
		t.Fatalf("expected ActiveKindTable(%s) to fail after deactivation", kindAID)
	}

	// Physical tables, registry row (is_active=false), historical entity row, and provenance MUST remain intact.
	var regActive, hasSpecTbl, hasObsTbl bool
	if err := store.pool.QueryRow(ctx, `SELECT is_active FROM schema_kind_registry WHERE kind_id = $1 AND storage_epoch = 1`, kindAID).Scan(&regActive); err != nil {
		t.Fatalf("query retired registry row: %v", err)
	}
	if regActive {
		t.Fatalf("expected schema_kind_registry.is_active=false for %s", kindAID)
	}
	if err := store.pool.QueryRow(ctx, `
		SELECT
			to_regclass(pg_catalog.quote_ident(current_schema()) || '.' || pg_catalog.quote_ident($1)) IS NOT NULL,
			to_regclass(pg_catalog.quote_ident(current_schema()) || '.' || pg_catalog.quote_ident($2)) IS NOT NULL`,
		specA, obsA).Scan(&hasSpecTbl, &hasObsTbl); err != nil {
		t.Fatalf("check physical tables for retired kind: %v", err)
	}
	if !hasSpecTbl || !hasObsTbl {
		t.Fatalf("expected physical tables intact for retired kind, got spec=%v obs=%v", hasSpecTbl, hasObsTbl)
	}
	qSpecA, err := QuoteIdentifier(specA)
	if err != nil {
		t.Fatal(err)
	}
	var savedCode string
	if err := store.pool.QueryRow(ctx, `SELECT "rack_code" FROM `+qSpecA+` WHERE "branch_id" = 0 AND "entity_id" = $1::uuid`, entA).Scan(&savedCode); err != nil || savedCode != "RACK-42" {
		t.Fatalf("expected historical entity row preserved in %s, got code=%q err=%v", specA, savedCode, err)
	}
	if prov, ok, err := store.GetProvenance(ctx, rcA.ProvenanceID); err != nil || !ok || prov.ProvenanceID != rcA.ProvenanceID {
		t.Fatalf("expected provenance preserved after kind deactivation, ok=%v err=%v", ok, err)
	}
}
