package kernel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

func openPoolQueryPGStore(t *testing.T) (*PGStore, context.Context, context.CancelFunc) {
	t.Helper()
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	return store, ctx, cancel
}

func TestPoolParallelAllocSafeguard2EvictionPreemptAndRelease_PG(t *testing.T) {
	store, ctx, cancel := openPoolQueryPGStore(t)
	defer cancel()

	kindID := registerMergeTestKind(t, ctx, store, "pq.pool", "Link")
	const cidrBinding int64 = 9101
	const rangeBinding int64 = 9102

	containerID, _ := newUUIDv7String()
	rSeed, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_pool", PrincipalType: "human", CausalRequestID: "seed-container",
		Entities: []EntityMutation{{
			Op: "create", KindID: kindID, EntityID: containerID, Fields: map[string]any{"mtu": int32(1500), "admin_state": "active"},
			Slots: []SlotWrite{{BindingID: cidrBinding, Primitive: "prefix_containment_or_disjoint", CIDRMode: "hierarchy_disjoint_peers", PrefixRole: "container", CIDR: "10.10.0.0/22"}},
		}},
	})
	if err != nil {
		t.Fatalf("seed container: %v", err)
	}

	// Safeguard #2 setup: fork branch 4101 BEFORE main commits 10.10.0.0/30.
	bStale, err := store.CreateBranch(ctx, BranchSpec{BranchID: 4101, Name: "pq-stale-fork", ParentBranchID: 0, HotPinTTL: 2 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if bStale.BaseSnapshotSeq != rSeed.SnapshotSeq {
		t.Fatalf("expected BaseSnapshotSeq=%d, got %d", rSeed.SnapshotSeq, bStale.BaseSnapshotSeq)
	}

	// Commit 10.10.0.0/30 on live main@2 after branch 4101 forked.
	mainLeafID, _ := newUUIDv7String()
	rMain2, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_pool", PrincipalType: "human", CausalRequestID: "main-leaf-1",
		Entities: []EntityMutation{{
			Op: "create", KindID: kindID, EntityID: mainLeafID, Fields: map[string]any{"mtu": int32(1500), "admin_state": "active"},
			Slots: []SlotWrite{{BindingID: cidrBinding, Primitive: "prefix_containment_or_disjoint", CIDRMode: "hierarchy_disjoint_peers", PrefixRole: "leaf", CIDR: "10.10.0.0/30"}},
		}},
	})
	if err != nil {
		t.Fatalf("commit main@2 leaf: %v", err)
	}

	// Safeguard #2: branch 4101 MUST skip live main's 10.10.0.0/30 and pick 10.10.0.4/30 (container /22 excluded).
	lStale, err := store.AllocateFromPool(ctx, PoolAllocRequest{
		BranchID: 4101, BindingID: cidrBinding, SupernetCIDR: "10.10.0.0/22", PrefixLen: 30, TTL: 6 * time.Hour,
	})
	if err != nil {
		t.Fatalf("AllocateFromPool(4101): %v", err)
	}
	if lStale.LeasedCIDR != "10.10.0.4/30" {
		t.Fatalf("Safeguard #2 violated: got %q, want 10.10.0.4/30", lStale.LeasedCIDR)
	}
	if bStale.HotPinExpiresAt != nil && lStale.ExpiresAt.After(*bStale.HotPinExpiresAt) {
		t.Fatalf("lease ExpiresAt %v exceeded HotPinExpiresAt %v", lStale.ExpiresAt, *bStale.HotPinExpiresAt)
	}

	// Parallel branches allocate disjoint /30 CIDRs & int4range spans.
	bPar1, bPar2 := int64(4102), int64(4103)
	for _, id := range []int64{bPar1, bPar2} {
		if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: id, Name: fmt.Sprintf("pq-par-%d", id), ParentBranchID: 0}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	cidrRes, rangeRes := make([]PoolLease, 2), make([]PoolLease, 2)
	errs := make([]error, 4)
	for i, bid := range []int64{bPar1, bPar2} {
		wg.Add(2)
		go func(idx int, br int64) {
			defer wg.Done()
			cidrRes[idx], errs[idx] = store.AllocateFromPool(ctx, PoolAllocRequest{BranchID: br, BindingID: cidrBinding, SupernetCIDR: "10.10.0.0/22", PrefixLen: 30})
		}(i, bid)
		go func(idx int, br int64) {
			defer wg.Done()
			rangeRes[idx], errs[idx+2] = store.AllocateFromPool(ctx, PoolAllocRequest{BranchID: br, BindingID: rangeBinding, RangeKind: "int4range", PoolMin: 100, PoolMax: 120, SpanSize: 2})
		}(i, bid)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("parallel alloc[%d]: %v", i, e)
		}
	}
	if cidrRes[0].LeasedCIDR == cidrRes[1].LeasedCIDR || cidrRes[0].LeasedCIDR == "10.10.0.4/30" || cidrRes[1].LeasedCIDR == "10.10.0.4/30" {
		t.Fatalf("parallel CIDR collision: %q vs %q", cidrRes[0].LeasedCIDR, cidrRes[1].LeasedCIDR)
	}
	if rangeRes[0].LeasedRange == rangeRes[1].LeasedRange {
		t.Fatalf("parallel range collision: %q vs %q", rangeRes[0].LeasedRange, rangeRes[1].LeasedRange)
	}

	// Lazy expiry eviction: force-expire an extra lease on 10.20.0.0/30 and verify reuse.
	const evictBinding int64 = 9103
	lExp, err := store.AllocateFromPool(ctx, PoolAllocRequest{BranchID: bPar1, BindingID: evictBinding, SupernetCIDR: "10.20.0.0/28", PrefixLen: 30})
	if err != nil || lExp.LeasedCIDR != "10.20.0.0/30" {
		t.Fatalf("evict seed alloc: lease=%+v err=%v", lExp, err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE pool_leases SET expires_at = now() - interval '5 minutes' WHERE lease_id = $1::uuid`, lExp.LeaseID); err != nil {
		t.Fatal(err)
	}
	lReused, err := store.AllocateFromPool(ctx, PoolAllocRequest{BranchID: bPar2, BindingID: evictBinding, SupernetCIDR: "10.20.0.0/28", PrefixLen: 30})
	if err != nil || lReused.LeasedCIDR != "10.20.0.0/30" {
		t.Fatalf("expected evicted prefix reuse 10.20.0.0/30, got %+v err=%v", lReused, err)
	}
	if err := store.ReleasePoolLease(ctx, bPar2, lReused.LeaseID); err != nil {
		t.Fatalf("ReleasePoolLease: %v", err)
	}

	// Direct main preemption returning 409 LEASE_PREEMPTED with witness {0@<seq>, entity_id}.
	preemptEntID, _ := newUUIDv7String()
	rPreempt, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_pool", PrincipalType: "human", CausalRequestID: "preempt-leaf",
		Entities: []EntityMutation{{
			Op: "create", KindID: kindID, EntityID: preemptEntID, Fields: map[string]any{"mtu": int32(1500), "admin_state": "active"},
			Slots: []SlotWrite{{BindingID: cidrBinding, Primitive: "prefix_containment_or_disjoint", CIDRMode: "hierarchy_disjoint_peers", PrefixRole: "leaf", CIDR: "10.10.0.4/30"}},
		}},
	})
	if err != nil {
		t.Fatalf("commit preempting leaf on main: %v", err)
	}
	_ = rMain2
	mergePreempt, err := store.MergeBranch(ctx, MergeRequest{SourceBranchID: 4101, TargetBranchID: 0, PrincipalID: "usr_pool", PrincipalType: "human", CausalRequestID: "merge-preempted"})
	if err != nil {
		t.Fatalf("MergeBranch(4101->0): %v", err)
	}
	if mergePreempt.HTTPStatus != 409 || mergePreempt.ErrorCode != "LEASE_PREEMPTED" || len(mergePreempt.Conflicts) != 1 {
		t.Fatalf("expected 409 LEASE_PREEMPTED, got %+v", mergePreempt)
	}
	c := mergePreempt.Conflicts[0]
	wantWitness := fmt.Sprintf("0@%d", rPreempt.SnapshotSeq)
	if c.Kind != "lease_preempted" || c.EntityID != preemptEntID || c.WitnessID != wantWitness {
		t.Fatalf("unexpected preemption witness: %+v (want entity=%s witness=%s)", c, preemptEntID, wantWitness)
	}

	// Clean merge of bPar1 releases all of bPar1's leases.
	if _, err := store.MergeBranch(ctx, MergeRequest{SourceBranchID: bPar1, TargetBranchID: 0, PrincipalID: "usr_pool", PrincipalType: "human", CausalRequestID: "merge-clean-par1"}); err != nil {
		t.Fatalf("MergeBranch(bPar1->0): %v", err)
	}
	var remaining int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM pool_leases WHERE branch_id=$1`, bPar1).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expected 0 leases left for merged branch %d, got %d", bPar1, remaining)
	}
}

func TestOverlayQueryCursorReplayEpochAndZeroMatchScan_PG(t *testing.T) {
	store, ctx, cancel := openPoolQueryPGStore(t)
	defer cancel()

	kindID := registerMergeTestKind(t, ctx, store, "pq.query", "Item")
	otherNS := "11111111-1111-1111-1111-111111111111"
	if _, err := store.pool.Exec(ctx, `INSERT INTO namespaces (namespace_id, name) VALUES ($1::uuid, 'tenant-b') ON CONFLICT DO NOTHING`, otherNS); err != nil {
		t.Fatal(err)
	}

	// Seed 5 rows on main with mtu=1500 (none match mtu=9999).
	for i := 0; i < 5; i++ {
		eid, _ := newUUIDv7String()
		if _, err := store.CommitMutation(ctx, MutationBatch{
			BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_q", PrincipalType: "human", CausalRequestID: fmt.Sprintf("q-seed-%d", i),
			Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: eid, Fields: map[string]any{"mtu": int32(1500), "admin_state": "active"}}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 4201, Name: "pq-query-br", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	keys := []CursorKey{{KID: "k1", Secret: []byte("pg-test-cursor-secret")}}

	// OFFSET > 0 rejected with CURSOR_INVALID.
	_, err := store.QueryOverlay(ctx, OverlayQuery{BranchID: 0, KindID: kindID, Offset: 1, CursorKeys: keys})
	var ce *ConstraintError
	if !errors.As(err, &ce) || ce.Code != "CURSOR_INVALID" {
		t.Fatalf("expected CURSOR_INVALID on Offset>0, got %v", err)
	}

	// 0-match bounded scan advances NextCursor cleanly across 3 pages (2 + 2 + 1).
	cursor, pages, totalScanned := "", 0, 0
	var firstCursor string
	for {
		page, err := store.QueryOverlay(ctx, OverlayQuery{
			BranchID: 0, KindID: kindID, IncludeIntended: true,
			EqualsFilters: map[string]any{"mtu": 9999}, AllowBoundedScan: true,
			MaxScanRows: 2, Limit: 10, Cursor: cursor, CursorKeys: keys, SigningKeyID: "k1",
		})
		if err != nil {
			t.Fatalf("bounded scan page %d: %v", pages, err)
		}
		if len(page.Items) != 0 {
			t.Fatalf("expected 0 matching items, got %d", len(page.Items))
		}
		pages++
		totalScanned += page.ScannedRows
		if pages == 1 {
			firstCursor = page.NextCursor
		}
		if !page.Truncated {
			if page.NextCursor != "" {
				t.Fatalf("expected empty NextCursor on final page, got %q", page.NextCursor)
			}
			break
		}
		if page.NextCursor == "" {
			t.Fatalf("expected non-empty NextCursor when Truncated=true on page %d", pages)
		}
		cursor = page.NextCursor
		if pages > 5 {
			t.Fatal("0-match bounded scan failed to terminate")
		}
	}
	if pages != 3 || totalScanned != 5 || firstCursor == "" {
		t.Fatalf("unexpected 0-match scan progression: pages=%d totalScanned=%d", pages, totalScanned)
	}

	// Safeguard #3: cross-branch replay -> CURSOR_INVALID.
	_, err = store.QueryOverlay(ctx, OverlayQuery{
		BranchID: 4201, KindID: kindID, IncludeIntended: true,
		EqualsFilters: map[string]any{"mtu": 9999}, AllowBoundedScan: true,
		MaxScanRows: 2, Cursor: firstCursor, CursorKeys: keys,
	})
	assertCode(t, err, "CURSOR_INVALID")

	// Safeguard #3: cross-namespace replay -> CURSOR_INVALID.
	_, err = store.QueryOverlay(ctx, OverlayQuery{
		BranchID: 0, NamespaceID: otherNS, KindID: kindID, IncludeIntended: true,
		EqualsFilters: map[string]any{"mtu": 9999}, AllowBoundedScan: true,
		MaxScanRows: 2, Cursor: firstCursor, CursorKeys: keys,
	})
	assertCode(t, err, "CURSOR_INVALID")

	// restore_epoch rotation -> CURSOR_EXPIRED (restore original epoch on exit).
	var origEpoch string
	if err := store.pool.QueryRow(ctx, `SELECT restore_epoch::text FROM kernel_meta WHERE singleton=true`).Scan(&origEpoch); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = store.pool.Exec(context.WithoutCancel(ctx), `UPDATE kernel_meta SET restore_epoch=$1::uuid WHERE singleton=true`, origEpoch)
	}()
	newEpoch, _ := newUUIDv7String()
	if _, err := store.pool.Exec(ctx, `UPDATE kernel_meta SET restore_epoch=$1::uuid WHERE singleton=true`, newEpoch); err != nil {
		t.Fatal(err)
	}
	_, err = store.QueryOverlay(ctx, OverlayQuery{
		BranchID: 0, KindID: kindID, IncludeIntended: true,
		EqualsFilters: map[string]any{"mtu": 9999}, AllowBoundedScan: true,
		MaxScanRows: 2, Cursor: firstCursor, CursorKeys: keys,
	})
	assertCode(t, err, "CURSOR_EXPIRED")
}

func TestOverlayQuerySnapshotSeqMismatchAndBatchHydration_PG(t *testing.T) {
	store, ctx, cancel := openPoolQueryPGStore(t)
	defer cancel()

	kindID := registerMergeTestKind(t, ctx, store, "pq.batch", "Record")
	const totalMain = 160
	ids := make([]string, totalMain)
	for batchStart := 0; batchStart < totalMain; batchStart += 40 {
		ents := make([]EntityMutation, 0, 40)
		for i := batchStart; i < batchStart+40; i++ {
			eid, _ := newUUIDv7String()
			ids[i] = eid
			mtu := int32(1500)
			if i%4 == 0 {
				mtu = 9000
			}
			ents = append(ents, EntityMutation{
				Op: "create", KindID: kindID, EntityID: eid,
				Fields: map[string]any{"mtu": mtu, "admin_state": "active"},
			})
		}
		if _, err := store.CommitMutation(ctx, MutationBatch{
			BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_batch", PrincipalType: "human",
			CausalRequestID: fmt.Sprintf("batch-seed-%d", batchStart), Entities: ents,
		}); err != nil {
			t.Fatalf("seed batch %d: %v", batchStart, err)
		}
	}

	keys := []CursorKey{{KID: "k1", Secret: []byte("pg-batch-cursor-secret")}}
	p1, err := store.QueryOverlay(ctx, OverlayQuery{
		BranchID: 0, KindID: kindID, IncludeIntended: true, Limit: 25, CursorKeys: keys, SigningKeyID: "k1",
	})
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if len(p1.Items) != 25 || !p1.Truncated || p1.NextCursor == "" {
		t.Fatalf("unexpected page 1: len=%d trunc=%v cursor=%q", len(p1.Items), p1.Truncated, p1.NextCursor)
	}
	wrongSeq := int64(999999)
	_, err = store.QueryOverlay(ctx, OverlayQuery{
		BranchID: 0, KindID: kindID, IncludeIntended: true, SnapshotSeq: &wrongSeq,
		Cursor: p1.NextCursor, CursorKeys: keys,
	})
	assertCode(t, err, "CURSOR_INVALID")

	// Fork overlay branch: update 10 inherited rows (mtu->9200), tombstone 10 rows, create 5 new rows (mtu=9000).
	const overlayID int64 = 4301
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: overlayID, Name: "pq-batch-overlay", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	overlayEnts := make([]EntityMutation, 0, 25)
	for i := 0; i < 10; i++ {
		overlayEnts = append(overlayEnts, EntityMutation{
			Op: "update", KindID: kindID, EntityID: ids[i], Fields: map[string]any{"mtu": int32(9200)},
		})
	}
	for i := 10; i < 20; i++ {
		overlayEnts = append(overlayEnts, EntityMutation{
			Op: "delete", KindID: kindID, EntityID: ids[i],
		})
	}
	for i := 0; i < 5; i++ {
		eid, _ := newUUIDv7String()
		overlayEnts = append(overlayEnts, EntityMutation{
			Op: "create", KindID: kindID, EntityID: eid, Fields: map[string]any{"mtu": int32(9000), "admin_state": "active"},
		})
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: overlayID, CommitPlane: "intended", PrincipalID: "usr_batch", PrincipalType: "human",
		CausalRequestID: "batch-overlay-writes", Entities: overlayEnts,
	}); err != nil {
		t.Fatalf("overlay commit: %v", err)
	}

	// Full overlay read: 160 main - 10 tombstoned + 5 branch-created = 155 live items.
	allPage, err := store.QueryOverlay(ctx, OverlayQuery{
		BranchID: overlayID, KindID: kindID, IncludeIntended: true, Limit: 200, MaxScanRows: 200,
	})
	if err != nil {
		t.Fatalf("overlay batch read: %v", err)
	}
	if len(allPage.Items) != 155 || allPage.Truncated {
		t.Fatalf("expected 155 live overlay items (truncated=false), got len=%d truncated=%v", len(allPage.Items), allPage.Truncated)
	}

	// Verify updated items carry mtu=9200 and admin_state='active', and tombstoned items are absent.
	seenByID := make(map[string]map[string]any, len(allPage.Items))
	for _, item := range allPage.Items {
		seenByID[item.EntityID] = item.Intended
	}
	for i := 0; i < 10; i++ {
		row := seenByID[ids[i]]
		if row == nil || fmt.Sprint(row["mtu"]) != "9200" || row["admin_state"] != "active" {
			t.Fatalf("updated entity %s unexpected row: %+v", ids[i], row)
		}
	}
	for i := 10; i < 20; i++ {
		if _, exists := seenByID[ids[i]]; exists {
			t.Fatalf("tombstoned entity %s leaked into overlay page", ids[i])
		}
	}

	// EqualsFilters: originally 40 rows had mtu=9000 (i%4==0); indices 0,4,8 updated to 9200 (-3), indices 12,16 deleted (-2), +5 new = 40.
	filtPage, err := store.QueryOverlay(ctx, OverlayQuery{
		BranchID: overlayID, KindID: kindID, IncludeIntended: true,
		EqualsFilters: map[string]any{"mtu": 9000}, AllowBoundedScan: true,
		Limit: 200, MaxScanRows: 200,
	})
	if err != nil {
		t.Fatalf("filtered overlay batch read: %v", err)
	}
	if len(filtPage.Items) != 40 || filtPage.Truncated {
		t.Fatalf("expected 40 mtu=9000 items, got len=%d truncated=%v", len(filtPage.Items), filtPage.Truncated)
	}
}
