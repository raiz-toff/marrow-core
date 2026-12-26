package kernel

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPG_SlotBloatAndConcurrentReindex(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Seed and delete rows in constraint_unique_slots to produce dead tuples.
	for i := range 20 {
		eid, _ := newUUIDv7String()
		if _, err := store.pool.Exec(ctx, `
			INSERT INTO constraint_unique_slots (branch_id, binding_id, scope_key, entity_id, key_hash, key_canonical, has_null, sys_from, sys_to, sys_range)
			VALUES (0, 99, $1, $2::uuid, $3, $4, false, 0, NULL, '[0,)')`,
			[]byte{0}, eid, []byte{byte(i)}, []byte{byte(i)}); err != nil {
			t.Fatalf("seed unique slot %d: %v", i, err)
		}
	}
	if _, err := store.pool.Exec(ctx, `DELETE FROM constraint_unique_slots WHERE binding_id = 99`); err != nil {
		t.Fatalf("delete unique slots: %v", err)
	}
	// Flush PG 18 cumulative stats snapshot so n_dead_tup is visible immediately.
	if _, err := store.pool.Exec(ctx, `SELECT pg_stat_force_next_flush()`); err != nil {
		t.Fatalf("pg_stat_force_next_flush: %v", err)
	}
	var stats []IndexBloatStat
	var err error
	for range 20 {
		_, _ = store.pool.Exec(ctx, `SELECT pg_stat_clear_snapshot()`)
		stats, err = store.InspectSlotBloat(ctx)
		if err != nil {
			t.Fatalf("InspectSlotBloat: %v", err)
		}
		foundDead := false
		for _, st := range stats {
			if st.TableName == "constraint_unique_slots" && st.DeadTuples > 0 {
				foundDead = true
				break
			}
		}
		if foundDead {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(stats) == 0 {
		t.Fatal("expected non-empty slot index bloat stats")
	}

	// Dry-run must not reindex anything.
	dry, err := store.RunSlotMaintenance(ctx, 40.0, true)
	if err != nil {
		t.Fatalf("RunSlotMaintenance dry-run: %v", err)
	}
	if !dry.DryRun || len(dry.Reindexed) != 0 {
		t.Fatalf("expected dry-run with 0 reindexed, got %+v", dry)
	}

	// Real maintenance at default 40% threshold executes REINDEX INDEX CONCURRENTLY outside a tx.
	realRep, err := store.RunSlotMaintenance(ctx, 40.0, false)
	if err != nil {
		t.Fatalf("RunSlotMaintenance live: %v", err)
	}
	if realRep.DryRun || len(realRep.Reindexed) == 0 {
		t.Fatalf("expected >=1 concurrently reindexed slot index, got %+v", realRep)
	}
}

func TestPG_PITRDrillRestoreEpochAndCursorExpiry(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const kindID = "pitr_pack.node"
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		KindID: kindID, PackID: "pitr_pack", KindName: "node", StorageEpoch: 1, SchemaBundleID: defaultBundleID,
		SpecTable:   "kind_pitr_node_e1_spec",
		ObsTable:    "kind_pitr_node_e1_obs",
		SpecColumns: []ColumnDef{{Name: "hostname", SQLType: "text"}},
		ObsColumns:  []ColumnDef{{Name: "hostname", SQLType: "text"}},
	}); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}

	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_ops", PrincipalType: "human", CausalRequestID: "pitr-1",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"hostname": "sw-1"}}},
	}); err != nil {
		t.Fatalf("commit S1: %v", err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_ops", PrincipalType: "human", CausalRequestID: "pitr-2",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"hostname": "sw-2"}}},
	}); err != nil {
		t.Fatalf("commit S2: %v", err)
	}
	// Introduce observed divergence to confirm drift survives restore epoch rotation.
	if _, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "rcn_1", PrincipalType: "reconciler", CausalRequestID: "pitr-obs",
		DirectEntities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e1, Plane: "observed", Fields: map[string]any{"hostname": "sw-1-obs"}}},
	}); err != nil {
		t.Fatalf("commit obs drift: %v", err)
	}

	events, cursorAtS2, err := store.PollOutbox(ctx, "", 50)
	if err != nil || len(events) == 0 || cursorAtS2 == "" {
		t.Fatalf("initial PollOutbox: len=%d cursor=%q err=%v", len(events), cursorAtS2, err)
	}

	// Simulate PITR restore by rotating restore_epoch.
	oldEpoch, newEpoch, err := store.RotateRestoreEpoch(ctx)
	if err != nil {
		t.Fatalf("RotateRestoreEpoch: %v", err)
	}
	if oldEpoch == "" || newEpoch == "" || oldEpoch == newEpoch {
		t.Fatalf("expected distinct epochs, old=%q new=%q", oldEpoch, newEpoch)
	}

	// Audit chains (including db.restore_epoch_rotated) must verify cleanly.
	rep, err := store.VerifyAuditChains(ctx, nil)
	if err != nil || !rep.Valid || rep.SecurityChecked < 1 || rep.ProvenanceChecked < 3 {
		t.Fatalf("expected valid audit chains post-rotation, rep=%+v err=%v", rep, err)
	}

	// Stale pre-restore cursor MUST fail with CURSOR_EXPIRED.
	var ce *ConstraintError
	if _, _, err := store.PollOutbox(ctx, cursorAtS2, 50); !errors.As(err, &ce) || ce.Code != "CURSOR_EXPIRED" {
		t.Fatalf("expected CURSOR_EXPIRED for stale cursor, got %v", err)
	}

	// Empty cursor resyncs cleanly from the rotated epoch.
	resyncEvents, newCursor, err := store.PollOutbox(ctx, "", 50)
	if err != nil || len(resyncEvents) != len(events) || newCursor == "" || newCursor == cursorAtS2 {
		t.Fatalf("expected clean resync, len=%d/%d newCursor=%q err=%v", len(resyncEvents), len(events), newCursor, err)
	}
}
