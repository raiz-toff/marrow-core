package kernel

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func registerOverlayTestKind(t *testing.T, store *PGStore, packID, kindName string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs")
	cols := []ColumnDef{
		{Name: "label", SQLType: "text"},
		{Name: "weight", SQLType: "integer"},
	}
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID:         packID,
		KindName:       kindName,
		KindID:         kindID,
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecTable:      specTbl,
		ObsTable:       obsTbl,
		SpecColumns:    cols,
		ObsColumns:     cols,
	}); err != nil {
		t.Fatalf("ApplyKindDDL(%s): %v", kindID, err)
	}
	return kindID
}

func TestPG_OverlayLifecycle_Watermarks_ShadowAndTimeTravel(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	kindID := registerOverlayTestKind(t, store, "overlay.basic", "Node")
	entID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}

	// DIRECT_MAIN_WRITE_FORBIDDEN for agent principals on branch_id=0.
	_, err = store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "agt_1",
		PrincipalType:   "agent",
		CausalRequestID: "req_forbidden",
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"label": "blocked"},
		}},
	})
	var ce *ConstraintError
	if !errors.As(err, &ce) || ce.Code != "DIRECT_MAIN_WRITE_FORBIDDEN" {
		t.Fatalf("expected DIRECT_MAIN_WRITE_FORBIDDEN, got %v", err)
	}

	// Commit 1 (intended) on main bumps last_snapshot_seq and last_intended_seq only.
	r1, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_1",
		PrincipalType:   "human",
		CausalRequestID: "req_m1",
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"label": "alpha", "weight": int32(10)},
		}},
	})
	if err != nil {
		t.Fatalf("main intended commit: %v", err)
	}
	if r1.OutboxSeq == nil || *r1.OutboxSeq < 1 {
		t.Fatalf("expected non-nil main outbox_seq, got %+v", r1.OutboxSeq)
	}
	mainAfter1, err := store.GetBranch(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if mainAfter1.LastIntendedSeq != r1.SnapshotSeq || mainAfter1.LastObservedSeq == r1.SnapshotSeq {
		t.Fatalf("unexpected watermarks after intended commit: %+v", mainAfter1)
	}

	// Commit 2 (observed) on main bumps last_observed_seq only.
	r2, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "observed",
		PrincipalID:     "rcn_sync",
		PrincipalType:   "reconciler",
		CausalRequestID: "req_m2",
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"label": "alpha-obs", "weight": int32(11)},
		}},
	})
	if err != nil {
		t.Fatalf("main observed commit: %v", err)
	}
	mainAfter2, err := store.GetBranch(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if mainAfter2.LastIntendedSeq != r1.SnapshotSeq || mainAfter2.LastObservedSeq != r2.SnapshotSeq {
		t.Fatalf("split watermarks mismatch: %+v (r1=%d r2=%d)", mainAfter2, r1.SnapshotSeq, r2.SnapshotSeq)
	}

	// CreateBranch is O(1) metadata anchored at main@r2.
	const branchID int64 = 101
	br, err := store.CreateBranch(ctx, BranchSpec{
		BranchID:       branchID,
		Name:           "b/overlay-101",
		ParentBranchID: 0,
	})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	if br.BaseSnapshotSeq != r2.SnapshotSeq || br.Status != "open" || br.PinState != "pinned" || br.HotPinExpiresAt == nil {
		t.Fatalf("unexpected BranchRecord: %+v", br)
	}
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 102, Name: "b/bad-ttl", HotPinTTL: 7 * time.Hour}); err == nil {
		t.Fatal("expected >6h HotPinTTL rejection")
	}

	// SHADOW_ENTITY_CONFLICT (ADR-0012 Defect #4): create on branch for entity live on main@S_base.
	_, err = store.CommitMutation(ctx, MutationBatch{
		BranchID:        branchID,
		CommitPlane:     "intended",
		PrincipalID:     "agt_1",
		PrincipalType:   "agent",
		CausalRequestID: "req_shadow",
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"label": "shadow"},
		}},
	})
	if !errors.As(err, &ce) || ce.Code != "SHADOW_ENTITY_CONFLICT" || ce.ConstraintKind != "entity_index_guard" {
		t.Fatalf("expected SHADOW_ENTITY_CONFLICT, got %v", err)
	}

	// Partial update on branch B@1 carries forward unmodified column ("label"="alpha").
	b1, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        branchID,
		CommitPlane:     "intended",
		PrincipalID:     "agt_1",
		PrincipalType:   "agent",
		CausalRequestID: "req_b1",
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"weight": int32(99)},
		}},
	})
	if err != nil {
		t.Fatalf("branch partial update: %v", err)
	}
	if b1.OutboxSeq != nil {
		t.Fatalf("expected nil outbox_seq on branch commit, got %d", *b1.OutboxSeq)
	}
	if b1.SnapshotSeq != 1 || b1.SnapshotID != "101@1" {
		t.Fatalf("unexpected branch receipt: %+v", b1)
	}

	// Advance main@r3 after branch fork; branch reads must stay isolated at main@r2.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_1",
		PrincipalType:   "human",
		CausalRequestID: "req_m3",
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"label": "main-moved"},
		}},
	}); err != nil {
		t.Fatalf("main update after fork: %v", err)
	}

	// Delete intended plane on branch B@2 (creates tombstone).
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        branchID,
		CommitPlane:     "intended",
		PrincipalID:     "agt_1",
		PrincipalType:   "agent",
		CausalRequestID: "req_b2",
		Entities: []EntityMutation{{
			Op:       "delete",
			KindID:   kindID,
			EntityID: entID,
		}},
	}); err != nil {
		t.Fatalf("branch delete: %v", err)
	}

	// Time-travel ReadEntity checks on B@0, B@1, B@2.
	v0, ok, err := store.ReadEntity(ctx, branchID, 0, kindID, entID)
	if err != nil || !ok {
		t.Fatalf("ReadEntity B@0: ok=%v err=%v", ok, err)
	}
	if v0.Intended["label"] != "alpha" || v0.Observed["label"] != "alpha-obs" {
		t.Fatalf("B@0 unexpected view: %+v", v0)
	}

	v1, ok, err := store.ReadEntity(ctx, branchID, 1, kindID, entID)
	if err != nil || !ok {
		t.Fatalf("ReadEntity B@1: ok=%v err=%v", ok, err)
	}
	if v1.Intended["label"] != "alpha" || v1.Intended["weight"] != int32(99) || v1.Observed["label"] != "alpha-obs" {
		t.Fatalf("B@1 carry-forward or isolation mismatch: %+v", v1)
	}

	v2, ok, err := store.ReadEntity(ctx, branchID, 2, kindID, entID)
	if err != nil || !ok {
		t.Fatalf("ReadEntity B@2 (observed should remain): ok=%v err=%v", ok, err)
	}
	if v2.Intended != nil || v2.Observed["label"] != "alpha-obs" {
		t.Fatalf("B@2 tombstone shadowing mismatch: %+v", v2)
	}

	// ExpireHotPins transitions pending_human_approval branches without deleting deltas.
	if _, err := store.pool.Exec(ctx, `UPDATE branches SET status = 'pending_human_approval' WHERE branch_id = $1`, branchID); err != nil {
		t.Fatal(err)
	}
	expired, err := store.ExpireHotPins(ctx, br.HotPinExpiresAt.Add(time.Minute))
	if err != nil {
		t.Fatalf("ExpireHotPins: %v", err)
	}
	if expired < 1 {
		t.Fatalf("expected >= 1 expired pin, got %d", expired)
	}
	brAfter, err := store.GetBranch(ctx, branchID)
	if err != nil {
		t.Fatal(err)
	}
	if brAfter.PinState != "cold_rebase_required" {
		t.Fatalf("expected cold_rebase_required, got %q", brAfter.PinState)
	}
	// Delta rows remain intact after hot pin expiry.
	v1Still, ok, err := store.ReadEntity(ctx, branchID, 1, kindID, entID)
	if err != nil || !ok || v1Still.Intended["weight"] != int32(99) {
		t.Fatalf("branch delta lost after ExpireHotPins: ok=%v err=%v view=%+v", ok, err, v1Still)
	}
}

func TestPG_Suite6_GaplessMainOnlyOutboxAcrossConcurrentBranches(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	kindID := registerOverlayTestKind(t, store, "overlay.outbox", "Item")

	// Clear any prior outbox rows for deterministic gapless sequence assertion.
	if _, err := store.pool.Exec(ctx, `DELETE FROM outbox_events WHERE branch_id = 0`); err != nil {
		t.Fatal(err)
	}

	const numBranches = 4
	for i := 0; i < numBranches; i++ {
		id := int64(200 + i)
		if _, err := store.CreateBranch(ctx, BranchSpec{
			BranchID:       id,
			Name:           fmt.Sprintf("b/outbox-%d", id),
			ParentBranchID: 0,
		}); err != nil {
			t.Fatal(err)
		}
	}

	const mainCommits = 12
	const commitsPerBranch = 5
	errCh := make(chan error, mainCommits+numBranches*commitsPerBranch)
	var wg sync.WaitGroup

	// Concurrent main commits.
	wg.Add(1)
	go func() {
		defer wg.Done()
		var sub sync.WaitGroup
		for i := 0; i < mainCommits; i++ {
			sub.Add(1)
			go func(idx int) {
				defer sub.Done()
				eid, uErr := newUUIDv7String()
				if uErr != nil {
					errCh <- uErr
					return
				}
				rec, cErr := store.CommitMutation(ctx, MutationBatch{
					BranchID:        0,
					CommitPlane:     "intended",
					PrincipalID:     "usr_outbox",
					PrincipalType:   "human",
					CausalRequestID: fmt.Sprintf("req_main_%d", idx),
					Entities: []EntityMutation{{
						Op:       "create",
						KindID:   kindID,
						EntityID: eid,
						Fields:   map[string]any{"label": fmt.Sprintf("m-%d", idx)},
					}},
				})
				if cErr != nil {
					errCh <- cErr
					return
				}
				if rec.OutboxSeq == nil {
					errCh <- fmt.Errorf("main commit %d returned nil outbox_seq", idx)
				}
			}(i)
		}
		sub.Wait()
	}()

	// Concurrent branch commits interleaved with main.
	for b := 0; b < numBranches; b++ {
		wg.Add(1)
		go func(bIdx int) {
			defer wg.Done()
			bID := int64(200 + bIdx)
			for i := 0; i < commitsPerBranch; i++ {
				eid, uErr := newUUIDv7String()
				if uErr != nil {
					errCh <- uErr
					return
				}
				rec, cErr := store.CommitMutation(ctx, MutationBatch{
					BranchID:        bID,
					CommitPlane:     "intended",
					PrincipalID:     "agt_outbox",
					PrincipalType:   "agent",
					CausalRequestID: fmt.Sprintf("req_b%d_%d", bID, i),
					Entities: []EntityMutation{{
						Op:       "create",
						KindID:   kindID,
						EntityID: eid,
						Fields:   map[string]any{"label": fmt.Sprintf("b%d-%d", bID, i)},
					}},
				})
				if cErr != nil {
					errCh <- cErr
					return
				}
				if rec.OutboxSeq != nil {
					errCh <- fmt.Errorf("branch %d commit %d returned non-nil outbox_seq %d", bID, i, *rec.OutboxSeq)
				}
			}
		}(b)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("Suite 6 concurrent error: %v", err)
	}

	rows, err := store.pool.Query(ctx, `
		SELECT outbox_seq
		FROM outbox_events
		WHERE branch_id = 0
		ORDER BY outbox_seq ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()

	var seqs []int64
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(seqs) != mainCommits {
		t.Fatalf("expected %d main outbox rows, got %d", mainCommits, len(seqs))
	}
	for i, s := range seqs {
		want := int64(i + 1)
		if s != want {
			t.Fatalf("gap or duplicate in main outbox_seq at idx %d: got %d, want %d (all=%v)", i, s, want, seqs)
		}
	}

	var nonNullBranchOutbox int64
	if err := store.pool.QueryRow(ctx, `
		SELECT count(*) FROM outbox_events WHERE branch_id > 0 AND outbox_seq IS NOT NULL`).Scan(&nonNullBranchOutbox); err != nil {
		t.Fatal(err)
	}
	if nonNullBranchOutbox != 0 {
		t.Fatalf("expected 0 branch outbox rows with non-null outbox_seq, got %d", nonNullBranchOutbox)
	}
	t.Logf("Suite 6: verified gapless main outbox_seq 1..%d across %d concurrent branches", len(seqs), numBranches)
}
