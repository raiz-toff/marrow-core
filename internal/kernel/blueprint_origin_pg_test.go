package kernel

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func openBlueprintOriginTestStore(t *testing.T) (*PGStore, context.Context, context.CancelFunc) {
	t.Helper()
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	store, ts, err := OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		cancel()
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	t.Cleanup(func() {
		store.Close()
		if err := DropTempSchema(context.Background(), ts); err != nil {
			t.Errorf("DropTempSchema(%s): %v", ts.Name, err)
		}
		cancel()
	})
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	return store, ctx, func() {}
}

func registerBlueprintSwitchKind(t *testing.T, ctx context.Context, store *PGStore) string {
	t.Helper()
	const packID, kindName = "net.dcim", "Switch"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs")
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID:         packID,
		KindName:       kindName,
		KindID:         kindID,
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecTable:      specTbl,
		ObsTable:       obsTbl,
		SpecColumns: []ColumnDef{
			{Name: "hostname", SQLType: "text"},
			{Name: "ports", SQLType: "integer"},
		},
		ObsColumns: []ColumnDef{
			{Name: "oper_status", SQLType: "text"},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL(%s): %v", kindID, err)
	}
	return kindID
}

func TestBlueprintOriginOfflineGuards(t *testing.T) {
	err := validateColumns([]ColumnDef{{Name: "template_origin_ref", SQLType: "text"}})
	if err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("expected reserved column error for template_origin_ref, got %v", err)
	}

	const origin = "net.dcim@1.0.0/switch-48p-sfp28"
	intended := map[string]any{"hostname": "leaf-01", "ports": int64(48)}
	if !matchesEqualsFilters(map[string]any{"template_origin_ref": origin, "hostname": "leaf-01"}, origin, intended, nil) {
		t.Fatal("expected exact template_origin_ref + field filter to match")
	}
	if matchesEqualsFilters(map[string]any{"template_origin_ref": "net.dcim@1.0.0/other"}, origin, intended, nil) {
		t.Fatal("expected mismatched template_origin_ref filter to fail")
	}
	if matchesEqualsFilters(map[string]any{"template_origin_ref": origin}, "", intended, nil) {
		t.Fatal("expected empty templateOriginRef to fail non-empty filter")
	}
	if !matchesEqualsFilters(map[string]any{"template_origin_ref": nil}, "", intended, nil) {
		t.Fatal("expected nil template_origin_ref filter to match empty origin")
	}
	if matchesEqualsFilters(map[string]any{"template_origin_ref": nil}, origin, intended, nil) {
		t.Fatal("expected nil template_origin_ref filter to reject non-empty origin")
	}
}

func TestPG_BlueprintTemplateOriginRefLifecycle(t *testing.T) {
	store, ctx, cancel := openBlueprintOriginTestStore(t)
	defer cancel()

	// Verify second Bootstrap succeeds with idempotent ALTER TABLE on entity_index.
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("second Bootstrap: %v", err)
	}

	kindID := registerBlueprintSwitchKind(t, ctx, store)
	const originRef = "net.dcim@1.0.0/switch-48p-sfp28"

	swID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	peerID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	relID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}

	// (a) Create entities on a branch with TemplateOriginRef and verify reads, filter, neighborhood, and diff.
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 6101, Name: "b/bp-create", ParentBranchID: 0}); err != nil {
		t.Fatalf("CreateBranch(6101): %v", err)
	}
	cr, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        6101,
		CommitPlane:     "intended",
		PrincipalID:     "agt_bp",
		PrincipalType:   "agent",
		CausalRequestID: "req-bp-create",
		Entities: []EntityMutation{
			{
				Op:                "create",
				KindID:            kindID,
				EntityID:          swID,
				Plane:             "intended",
				TemplateOriginRef: originRef,
				Fields:            map[string]any{"hostname": "leaf-01", "ports": int32(48)},
			},
			{
				Op:       "create",
				KindID:   kindID,
				EntityID: peerID,
				Plane:    "intended",
				Fields:   map[string]any{"hostname": "spine-01", "ports": int32(32)},
			},
		},
		Relations: []RelationEdge{
			{
				Op:           "create",
				RelationID:   relID,
				RelationKind: "net.dcim.uplink",
				Plane:        "intended",
				SrcID:        swID,
				DstID:        peerID,
			},
		},
	})
	if err != nil {
		t.Fatalf("CommitMutation create: %v", err)
	}

	ev, found, err := store.ReadEntity(ctx, 6101, cr.SnapshotSeq, kindID, swID)
	if err != nil || !found {
		t.Fatalf("ReadEntity(6101): found=%v err=%v", found, err)
	}
	if ev.TemplateOriginRef != originRef {
		t.Fatalf("ReadEntity(6101) TemplateOriginRef=%q, want %q", ev.TemplateOriginRef, originRef)
	}

	pageAll, err := store.QueryOverlay(ctx, OverlayQuery{
		BranchID:        6101,
		KindID:          kindID,
		IncludeIntended: true,
	})
	if err != nil || len(pageAll.Items) != 2 {
		t.Fatalf("QueryOverlay all: items=%d err=%v", len(pageAll.Items), err)
	}
	byID := map[string]EntityView{}
	for _, it := range pageAll.Items {
		byID[it.EntityID] = it
	}
	if byID[swID].TemplateOriginRef != originRef || byID[peerID].TemplateOriginRef != "" {
		t.Fatalf("QueryOverlay origins: sw=%q peer=%q", byID[swID].TemplateOriginRef, byID[peerID].TemplateOriginRef)
	}

	pageFiltered, err := store.QueryOverlay(ctx, OverlayQuery{
		BranchID:         6101,
		KindID:           kindID,
		IncludeIntended:  true,
		AllowBoundedScan: true,
		MaxScanRows:      100,
		EqualsFilters:    map[string]any{"template_origin_ref": originRef},
	})
	if err != nil {
		t.Fatalf("QueryOverlay filtered: %v", err)
	}
	if len(pageFiltered.Items) != 1 || pageFiltered.Items[0].EntityID != swID || pageFiltered.Items[0].TemplateOriginRef != originRef {
		t.Fatalf("QueryOverlay filtered items=%+v, want only %s with %q", pageFiltered.Items, swID, originRef)
	}

	nb, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{
		BranchID:    6101,
		SnapshotSeq: cr.SnapshotSeq,
		SeedIDs:     []string{swID},
		MaxHops:     1,
	})
	if err != nil {
		t.Fatalf("QueryNeighborhood(6101): %v", err)
	}
	nbByID := map[string]EntityView{}
	for _, it := range nb.Entities {
		nbByID[it.EntityID] = it
	}
	if nbByID[swID].TemplateOriginRef != originRef || nbByID[peerID].TemplateOriginRef != "" {
		t.Fatalf("QueryNeighborhood origins: sw=%q peer=%q", nbByID[swID].TemplateOriginRef, nbByID[peerID].TemplateOriginRef)
	}

	diff, err := store.DiffBranch(ctx, 6101, 0, nil)
	if err != nil {
		t.Fatalf("DiffBranch(6101->0): %v", err)
	}
	diffOrigins := map[string]string{}
	for _, m := range diff.Mutations {
		diffOrigins[m.EntityID] = m.TemplateOriginRef
	}
	if diffOrigins[swID] != originRef || diffOrigins[peerID] != "" {
		t.Fatalf("DiffBranch origins=%+v", diffOrigins)
	}

	// (b.1) Update on the same branch with empty TemplateOriginRef preserves originRef.
	upd1, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        6101,
		CommitPlane:     "intended",
		PrincipalID:     "agt_bp",
		PrincipalType:   "agent",
		CausalRequestID: "req-bp-upd1",
		Entities: []EntityMutation{
			{
				Op:       "update",
				KindID:   kindID,
				EntityID: swID,
				Plane:    "intended",
				Fields:   map[string]any{"hostname": "leaf-01a"},
			},
		},
	})
	if err != nil {
		t.Fatalf("CommitMutation same-branch update: %v", err)
	}
	ev, found, err = store.ReadEntity(ctx, 6101, upd1.SnapshotSeq, kindID, swID)
	if err != nil || !found || ev.TemplateOriginRef != originRef {
		t.Fatalf("after same-branch update: found=%v origin=%q err=%v", found, ev.TemplateOriginRef, err)
	}

	// (c) MergeBranch to main (branch_id = 0) preserves TemplateOriginRef on main.
	mr1, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  6101,
		TargetBranchID:  0,
		PrincipalID:     "usr_admin",
		PrincipalType:   "human",
		CausalRequestID: "req-bp-merge1",
	})
	if err != nil || mr1.HTTPStatus != 200 {
		t.Fatalf("MergeBranch(6101->0): status=%d code=%s msg=%s err=%v", mr1.HTTPStatus, mr1.ErrorCode, mr1.Message, err)
	}

	evMain, found, err := store.ReadEntity(ctx, 0, mr1.SnapshotSeq, kindID, swID)
	if err != nil || !found || evMain.TemplateOriginRef != originRef {
		t.Fatalf("ReadEntity(main@%d): found=%v origin=%q err=%v", mr1.SnapshotSeq, found, evMain.TemplateOriginRef, err)
	}
	mainFiltered, err := store.QueryOverlay(ctx, OverlayQuery{
		BranchID:         0,
		KindID:           kindID,
		IncludeIntended:  true,
		AllowBoundedScan: true,
		MaxScanRows:      100,
		EqualsFilters:    map[string]any{"template_origin_ref": originRef},
	})
	if err != nil || len(mainFiltered.Items) != 1 || mainFiltered.Items[0].EntityID != swID || mainFiltered.Items[0].TemplateOriginRef != originRef {
		t.Fatalf("QueryOverlay(main) filtered items=%+v err=%v", mainFiltered.Items, err)
	}

	// (b.2) Update on a second branch opened after merging to main with empty TemplateOriginRef preserves originRef.
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 6102, Name: "b/bp-upd2", ParentBranchID: 0}); err != nil {
		t.Fatalf("CreateBranch(6102): %v", err)
	}
	upd2, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        6102,
		CommitPlane:     "intended",
		PrincipalID:     "agt_bp",
		PrincipalType:   "agent",
		CausalRequestID: "req-bp-upd2",
		Entities: []EntityMutation{
			{
				Op:       "update",
				KindID:   kindID,
				EntityID: swID,
				Plane:    "intended",
				Fields:   map[string]any{"ports": int32(52)},
			},
		},
	})
	if err != nil {
		t.Fatalf("CommitMutation second-branch update: %v", err)
	}
	evBr2, found, err := store.ReadEntity(ctx, 6102, upd2.SnapshotSeq, kindID, swID)
	if err != nil || !found || evBr2.TemplateOriginRef != originRef {
		t.Fatalf("ReadEntity(6102) overlay update: found=%v origin=%q err=%v", found, evBr2.TemplateOriginRef, err)
	}
	br2Filtered, err := store.QueryOverlay(ctx, OverlayQuery{
		BranchID:         6102,
		KindID:           kindID,
		IncludeIntended:  true,
		AllowBoundedScan: true,
		MaxScanRows:      100,
		EqualsFilters:    map[string]any{"template_origin_ref": originRef},
	})
	if err != nil || len(br2Filtered.Items) != 1 || br2Filtered.Items[0].TemplateOriginRef != originRef {
		t.Fatalf("QueryOverlay(6102) filtered items=%+v err=%v", br2Filtered.Items, err)
	}
	diff2, err := store.DiffBranch(ctx, 6102, 0, nil)
	if err != nil || len(diff2.Mutations) != 1 || diff2.Mutations[0].TemplateOriginRef != originRef {
		t.Fatalf("DiffBranch(6102->0): muts=%+v err=%v", diff2.Mutations, err)
	}
	mr2, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  6102,
		TargetBranchID:  0,
		PrincipalID:     "usr_admin",
		PrincipalType:   "human",
		CausalRequestID: "req-bp-merge2",
	})
	if err != nil || mr2.HTTPStatus != 200 {
		t.Fatalf("MergeBranch(6102->0): status=%d code=%s msg=%s err=%v", mr2.HTTPStatus, mr2.ErrorCode, mr2.Message, err)
	}
	evMain2, found, err := store.ReadEntity(ctx, 0, mr2.SnapshotSeq, kindID, swID)
	if err != nil || !found || evMain2.TemplateOriginRef != originRef {
		t.Fatalf("ReadEntity(main@%d) after second merge: found=%v origin=%q err=%v", mr2.SnapshotSeq, found, evMain2.TemplateOriginRef, err)
	}

	// (d) Delete the entity (and its incident relation) on a branch, merge to main, then PrepareRevert + merge revert branch.
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 6103, Name: "b/bp-del", ParentBranchID: 0}); err != nil {
		t.Fatalf("CreateBranch(6103): %v", err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        6103,
		CommitPlane:     "intended",
		PrincipalID:     "agt_bp",
		PrincipalType:   "agent",
		CausalRequestID: "req-bp-del",
		Entities: []EntityMutation{
			{
				Op:       "delete",
				KindID:   kindID,
				EntityID: swID,
				Plane:    "intended",
			},
		},
		Relations: []RelationEdge{
			{
				Op:           "delete",
				RelationID:   relID,
				RelationKind: "net.dcim.uplink",
				Plane:        "intended",
				SrcID:        swID,
				DstID:        peerID,
			},
		},
	}); err != nil {
		t.Fatalf("CommitMutation delete: %v", err)
	}
	mrDel, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  6103,
		TargetBranchID:  0,
		PrincipalID:     "usr_admin",
		PrincipalType:   "human",
		CausalRequestID: "req-bp-merge-del",
	})
	if err != nil || mrDel.HTTPStatus != 200 {
		t.Fatalf("MergeBranch(6103->0): status=%d code=%s msg=%s err=%v", mrDel.HTTPStatus, mrDel.ErrorCode, mrDel.Message, err)
	}
	if _, found, err := store.ReadEntity(ctx, 0, mrDel.SnapshotSeq, kindID, swID); err != nil || found {
		t.Fatalf("expected deleted entity on main@%d, got found=%v err=%v", mrDel.SnapshotSeq, found, err)
	}

	revRes, err := store.PrepareRevert(ctx, RevertRequest{
		TargetProvenanceID: mrDel.ProvenanceID,
		PrincipalID:        "usr_admin",
		PrincipalType:      "human",
		RationaleRef:       "restore deleted blueprint switch",
	})
	if err != nil {
		t.Fatalf("PrepareRevert(%s): %v", mrDel.ProvenanceID, err)
	}
	evRevBr, found, err := store.ReadEntity(ctx, revRes.BranchID, revRes.SnapshotSeq, kindID, swID)
	if err != nil || !found || evRevBr.TemplateOriginRef != originRef {
		t.Fatalf("ReadEntity(revert branch %d@%d): found=%v origin=%q err=%v", revRes.BranchID, revRes.SnapshotSeq, found, evRevBr.TemplateOriginRef, err)
	}

	mrRev, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  revRes.BranchID,
		TargetBranchID:  0,
		PrincipalID:     "usr_admin",
		PrincipalType:   "human",
		CausalRequestID: "req-bp-merge-revert",
	})
	if err != nil || mrRev.HTTPStatus != 200 {
		t.Fatalf("MergeBranch(revert->0): status=%d code=%s msg=%s err=%v", mrRev.HTTPStatus, mrRev.ErrorCode, mrRev.Message, err)
	}

	evRestored, found, err := store.ReadEntity(ctx, 0, mrRev.SnapshotSeq, kindID, swID)
	if err != nil || !found {
		t.Fatalf("ReadEntity(main@%d) after revert: found=%v err=%v", mrRev.SnapshotSeq, found, err)
	}
	if evRestored.TemplateOriginRef != originRef {
		t.Fatalf("restored TemplateOriginRef=%q, want %q", evRestored.TemplateOriginRef, originRef)
	}
	if evRestored.Intended["hostname"] != "leaf-01a" || evRestored.Intended["ports"] != int32(52) && evRestored.Intended["ports"] != int64(52) {
		t.Fatalf("restored Intended fields=%+v", evRestored.Intended)
	}

	nbRestored, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{
		BranchID:    0,
		SnapshotSeq: mrRev.SnapshotSeq,
		SeedIDs:     []string{swID},
		MaxHops:     1,
	})
	if err != nil {
		t.Fatalf("QueryNeighborhood(main restored): %v", err)
	}
	foundInNB := false
	for _, it := range nbRestored.Entities {
		if it.EntityID == swID {
			foundInNB = true
			if it.TemplateOriginRef != originRef {
				t.Fatalf("restored neighborhood TemplateOriginRef=%q, want %q", it.TemplateOriginRef, originRef)
			}
		}
	}
	if !foundInNB {
		t.Fatalf("restored entity %s missing from QueryNeighborhood", swID)
	}
}
