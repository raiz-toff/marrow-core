package kernel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func openTransportTestStore(t *testing.T) (*PGStore, context.Context, context.CancelFunc) {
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
		_ = DropTempSchema(context.Background(), ts)
	})
	if err := store.Bootstrap(ctx); err != nil {
		cancel()
		t.Fatalf("Bootstrap: %v", err)
	}
	return store, ctx, cancel
}

func registerTransportKind(t *testing.T, ctx context.Context, store *PGStore, packID, kindName string) string {
	t.Helper()
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs")
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID: packID, KindName: kindName, KindID: kindID,
		SchemaBundleID: defaultBundleID, StorageEpoch: 1,
		SpecTable: specTbl, ObsTable: obsTbl,
		SpecColumns: []ColumnDef{
			{Name: "label", SQLType: "text"},
			{Name: "mtu", SQLType: "integer"},
			{Name: "token_ref", SQLType: "text"},
		},
		ObsColumns: []ColumnDef{
			{Name: "oper_status", SQLType: "text"},
			{Name: "mtu", SQLType: "integer"},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL(%s): %v", kindID, err)
	}
	return kindID
}

func TestNormalizeNeighborhoodQuery_Offline(t *testing.T) {
	seed, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	q, err := normalizeNeighborhoodQuery(NeighborhoodQuery{BranchID: 0, SnapshotSeq: 0, SeedIDs: []string{seed}})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if q.MaxHops != 2 || q.MaxEntities != 50 || q.MaxRelations != 100 {
		t.Fatalf("unexpected defaults: %+v", q)
	}
	for _, bad := range []NeighborhoodQuery{
		{MaxHops: -1},
		{MaxEntities: -1},
		{MaxRelations: -1},
		{MaxHops: 5},
		{MaxEntities: 201},
		{MaxRelations: 501},
		{MaxHops: 2, Cursor: seed},
		{MaxHops: 1, Cursor: "not-a-uuid"},
		{Plane: "bogus"},
		{SeedIDs: []string{"bad-uuid"}},
	} {
		var ce *ConstraintError
		if _, err := normalizeNeighborhoodQuery(bad); err == nil {
			t.Fatalf("expected error for %+v", bad)
		} else if bad.MaxHops < 0 || bad.MaxEntities < 0 || bad.MaxRelations < 0 {
			if !errors.As(err, &ce) || ce.Code != "INVALID_REQUEST" {
				t.Fatalf("expected INVALID_REQUEST for %+v, got %v", bad, err)
			}
		}
	}
}

func TestPG_TransportKindsBranchesAbortAndRevocation(t *testing.T) {
	store, ctx, cancel := openTransportTestStore(t)
	defer cancel()

	kindID := registerTransportKind(t, ctx, store, "tr.core", "Item")
	kinds, err := store.ListActiveKinds(ctx)
	if err != nil {
		t.Fatalf("ListActiveKinds: %v", err)
	}
	if len(kinds) != 1 || kinds[0].KindID != kindID {
		t.Fatalf("unexpected active kinds: %+v", kinds)
	}

	b, err := store.CreateBranch(ctx, BranchSpec{BranchID: 101, Name: "abort-me", ParentBranchID: 0})
	if err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	if _, err := store.AllocateFromPool(ctx, PoolAllocRequest{
		BranchID: b.BranchID, BindingID: 77, SupernetCIDR: "10.200.0.0/24", PrefixLen: 26, TTL: time.Hour,
	}); err != nil {
		t.Fatalf("AllocateFromPool: %v", err)
	}

	branches, err := store.ListBranches(ctx)
	if err != nil {
		t.Fatalf("ListBranches: %v", err)
	}
	if len(branches) != 2 || branches[0].BranchID != 0 || branches[1].BranchID != 101 {
		t.Fatalf("unexpected branches: %+v", branches)
	}

	revAt := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := store.pool.Exec(ctx, `INSERT INTO revoked_principals (principal_id, min_issued_at) VALUES ($1, $2)`, "usr_rev", revAt); err != nil {
		t.Fatalf("insert revoked_principals: %v", err)
	}
	if revoked, err := store.IsPrincipalRevoked(ctx, "usr_rev", revAt.Add(-time.Second)); err != nil || !revoked {
		t.Fatalf("expected revoked=true before min_issued_at, got %v err=%v", revoked, err)
	}
	if revoked, err := store.IsPrincipalRevoked(ctx, "usr_rev", revAt.Add(time.Second)); err != nil || revoked {
		t.Fatalf("expected revoked=false after min_issued_at, got %v err=%v", revoked, err)
	}
	if revoked, err := store.IsPrincipalRevoked(ctx, "", revAt); err != nil || revoked {
		t.Fatalf("expected empty principal not revoked, got %v err=%v", revoked, err)
	}

	if _, err := store.AbortBranch(ctx, 0, "usr_ok", revAt); err == nil {
		t.Fatal("expected error aborting main branch")
	}
	if _, err := store.AbortBranch(ctx, b.BranchID, "usr_rev", revAt); err == nil || !strings.Contains(err.Error(), "PRINCIPAL_REVOKED") {
		t.Fatalf("expected PRINCIPAL_REVOKED, got %v", err)
	}

	aborted, err := store.AbortBranch(ctx, b.BranchID, "usr_ok", revAt)
	if err != nil {
		t.Fatalf("AbortBranch: %v", err)
	}
	if aborted.Status != "aborted" || aborted.PinState != "released" || aborted.HotPinExpiresAt != nil {
		t.Fatalf("unexpected aborted branch state: %+v", aborted)
	}
	var leases int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM pool_leases WHERE branch_id=$1`, b.BranchID).Scan(&leases); err != nil {
		t.Fatal(err)
	}
	if leases != 0 {
		t.Fatalf("expected 0 remaining pool leases, got %d", leases)
	}
	var ce *ConstraintError
	if _, err := store.AbortBranch(ctx, b.BranchID, "usr_ok", revAt); !errors.As(err, &ce) || ce.Code != "BRANCH_NOT_OPEN" {
		t.Fatalf("expected BRANCH_NOT_OPEN on second abort, got %v", err)
	}
}

func TestPG_TransportDiffBranchSecretMasking(t *testing.T) {
	store, ctx, cancel := openTransportTestStore(t)
	defer cancel()

	kindID := registerTransportKind(t, ctx, store, "tr.diff", "Item")
	entID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	secretBase := "vault://team-alpha/app/basekey"
	secretSrc := "vault://team-beta/app/srckey"
	secretTgt := "vault://team-gamma/app/tgtkey"
	secretFields := map[string][]string{kindID: {"token_ref"}}

	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_h", PrincipalType: "human", CausalRequestID: "req-1",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"label": "a", "mtu": 1500, "token_ref": secretBase}}},
	}); err != nil {
		t.Fatal(err)
	}
	br, err := store.CreateBranch(ctx, BranchSpec{BranchID: 202, Name: "diff-br", ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: br.BranchID, CommitPlane: "intended", PrincipalID: "agent_1", PrincipalType: "agent", CausalRequestID: "req-2",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"label": "src", "token_ref": secretSrc}}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_h", PrincipalType: "human", CausalRequestID: "req-3",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"token_ref": secretTgt}}},
	}); err != nil {
		t.Fatal(err)
	}

	diff, err := store.DiffBranch(ctx, br.BranchID, 0, secretFields)
	if err != nil {
		t.Fatalf("DiffBranch: %v", err)
	}
	if len(diff.Mutations) != 1 || diff.Mutations[0].Fields["label"] != "src" {
		t.Fatalf("unexpected diff mutations: %+v", diff.Mutations)
	}
	if len(diff.Conflicts) != 1 || diff.Conflicts[0].Field != "token_ref" {
		t.Fatalf("expected 1 conflict on token_ref, got %+v", diff.Conflicts)
	}
	c := diff.Conflicts[0]
	if c.BaseValue != RedactSecretRef(secretBase) || c.SourceValue != RedactSecretRef(secretSrc) || c.TargetValue != RedactSecretRef(secretTgt) {
		t.Fatalf("secret values not masked: base=%v src=%v tgt=%v", c.BaseValue, c.SourceValue, c.TargetValue)
	}
	if strings.Contains(fmt.Sprint(c), "team-alpha") || strings.Contains(fmt.Sprint(c), "team-beta") || strings.Contains(fmt.Sprint(c), "team-gamma") {
		t.Fatalf("leaked secret segment in conflict: %+v", c)
	}
}

func TestPG_TransportRelationsAndNeighborhood(t *testing.T) {
	store, ctx, cancel := openTransportTestStore(t)
	defer cancel()

	kindID := registerTransportKind(t, ctx, store, "tr.nb", "Node")
	ids := make([]string, 6)
	ents := make([]EntityMutation, 6)
	for i := range ids {
		id, err := newUUIDv7String()
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
		ents[i] = EntityMutation{Op: "create", KindID: kindID, EntityID: id, Plane: "intended", Fields: map[string]any{"label": fmt.Sprintf("n%d", i), "mtu": 1500 + i}}
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_h", PrincipalType: "human", CausalRequestID: "req-seed", Entities: ents,
	}); err != nil {
		t.Fatal(err)
	}

	relIDs := make([]string, 5)
	chain := make([]RelationEdge, 5)
	for i := range relIDs {
		rid, err := newUUIDv7String()
		if err != nil {
			t.Fatal(err)
		}
		relIDs[i] = rid
		chain[i] = RelationEdge{Op: "create", RelationID: rid, RelationKind: "links_to", Plane: "intended", SrcID: ids[i], DstID: ids[i+1], Attrs: map[string]any{"weight": i + 1}}
	}
	// Reject duplicate relation_id within one StageRelations call.
	if _, err := store.StageRelations(ctx, 0, "intended", []RelationEdge{chain[0], chain[0]}); err == nil {
		t.Fatal("expected error for duplicate relation_id")
	}
	mainSeq, err := store.StageRelations(ctx, 0, "intended", chain)
	if err != nil {
		t.Fatalf("StageRelations(main): %v", err)
	}

	// Default 2-hop from ids[0]: should reach ids[0], ids[1], ids[2].
	p2, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: 0, SnapshotSeq: mainSeq, SeedIDs: []string{ids[0]}})
	if err != nil {
		t.Fatalf("QueryNeighborhood(2-hop): %v", err)
	}
	if len(p2.Entities) != 3 || len(p2.Relations) != 2 || p2.Truncated || p2.Paginatable {
		t.Fatalf("unexpected 2-hop page: entities=%d rels=%d trunc=%v pag=%v", len(p2.Entities), len(p2.Relations), p2.Truncated, p2.Paginatable)
	}

	// Explicit 4-hop from ids[0]: should reach ids[0..4].
	p4, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: 0, SnapshotSeq: mainSeq, SeedIDs: []string{ids[0]}, MaxHops: 4})
	if err != nil {
		t.Fatalf("QueryNeighborhood(4-hop): %v", err)
	}
	if len(p4.Entities) != 5 || len(p4.Relations) != 4 || p4.Truncated {
		t.Fatalf("unexpected 4-hop page: entities=%d rels=%d trunc=%v", len(p4.Entities), len(p4.Relations), p4.Truncated)
	}

	// Truncation on 4-hop with MaxEntities=3.
	pt, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: 0, SnapshotSeq: mainSeq, SeedIDs: []string{ids[0]}, MaxHops: 4, MaxEntities: 3})
	if err != nil {
		t.Fatalf("QueryNeighborhood(trunc): %v", err)
	}
	if !pt.Truncated || len(pt.FrontierTruncatedIDs) == 0 || pt.Paginatable {
		t.Fatalf("expected truncated non-paginatable page, got %+v", pt)
	}

	// Overlay branch deletes inherited chain[0] and adds a shortcut ids[0] -> ids[5].
	br, err := store.CreateBranch(ctx, BranchSpec{BranchID: 303, Name: "nb-br", ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	shortcutID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	brSeq, err := store.StageRelations(ctx, br.BranchID, "intended", []RelationEdge{
		{Op: "delete", RelationID: relIDs[0], RelationKind: "links_to", Plane: "intended", SrcID: ids[0], DstID: ids[1]},
		{Op: "create", RelationID: shortcutID, RelationKind: "shortcut", Plane: "intended", SrcID: ids[0], DstID: ids[5]},
	})
	if err != nil {
		t.Fatalf("StageRelations(branch): %v", err)
	}
	pb, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: br.BranchID, SnapshotSeq: brSeq, SeedIDs: []string{ids[0]}, MaxHops: 1})
	if err != nil {
		t.Fatalf("QueryNeighborhood(branch): %v", err)
	}
	if len(pb.Relations) != 1 || pb.Relations[0].RelationID != shortcutID || !pb.Paginatable {
		t.Fatalf("expected only shortcut relation on branch overlay, got %+v", pb.Relations)
	}
	// Historical snapshot brSeq-1 still sees inherited relIDs[0], and repeated delete is a safe no-op.
	pbPrev, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: br.BranchID, SnapshotSeq: brSeq - 1, SeedIDs: []string{ids[0]}, MaxHops: 1})
	if err != nil || len(pbPrev.Relations) != 1 || pbPrev.Relations[0].RelationID != relIDs[0] {
		t.Fatalf("expected historical snapshot %d to see inherited relation, got %+v err=%v", brSeq-1, pbPrev.Relations, err)
	}
	if _, err := store.StageRelations(ctx, br.BranchID, "intended", []RelationEdge{
		{Op: "delete", RelationID: relIDs[0], RelationKind: "links_to", Plane: "intended", SrcID: ids[0], DstID: ids[1]},
	}); err != nil {
		t.Fatalf("repeated delete should be no-op: %v", err)
	}

	// Hop-1 keyset pagination across two edges touching ids[1] on main (relIDs[0], relIDs[1]).
	pg1, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: 0, SnapshotSeq: mainSeq, SeedIDs: []string{ids[1]}, MaxHops: 1, MaxRelations: 1})
	if err != nil {
		t.Fatalf("QueryNeighborhood(page1): %v", err)
	}
	if !pg1.Paginatable || !pg1.Truncated || pg1.NextCursor == "" || len(pg1.Relations) != 1 {
		t.Fatalf("unexpected page1: %+v", pg1)
	}
	pg2, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: 0, SnapshotSeq: mainSeq, SeedIDs: []string{ids[1]}, MaxHops: 1, MaxRelations: 1, Cursor: pg1.NextCursor})
	if err != nil {
		t.Fatalf("QueryNeighborhood(page2): %v", err)
	}
	if len(pg2.Relations) != 1 || pg2.Relations[0].RelationID == pg1.Relations[0].RelationID || pg2.Truncated {
		t.Fatalf("unexpected page2: %+v", pg2)
	}
}

func TestPG_TransportGetProvenanceAndManagedOwners(t *testing.T) {
	store, ctx, cancel := openTransportTestStore(t)
	defer cancel()

	kindID := registerTransportKind(t, ctx, store, "tr.own", "Item")
	entID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	res, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0,
		PrincipalID: "reconciler_1", PrincipalType: "reconciler", CausalRequestID: "req-own",
		UpdateManagedFields: true,
		DirectEntities: []EntityMutation{{
			Op: "create", KindID: kindID, EntityID: entID, Plane: "intended",
			Fields: map[string]any{"label": "managed", "mtu": 1400},
		}},
	})
	if err != nil || res.HTTPStatus != 200 {
		t.Fatalf("MergeBranch: res=%+v err=%v", res, err)
	}

	prov, found, err := store.GetProvenance(ctx, res.ProvenanceID)
	if err != nil || !found {
		t.Fatalf("GetProvenance: found=%v err=%v", found, err)
	}
	if prov.ProvenanceID != res.ProvenanceID || prov.PrincipalID != "reconciler_1" || prov.SnapshotSeq != res.SnapshotSeq || prov.DiffSummary == nil {
		t.Fatalf("unexpected provenance: %+v", prov)
	}
	if _, found, err := store.GetProvenance(ctx, "prov_missing"); err != nil || found {
		t.Fatalf("expected missing provenance, found=%v err=%v", found, err)
	}

	empty, err := store.LoadManagedOwners(ctx, kindID, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty owners map, got %+v err=%v", empty, err)
	}
	owners, err := store.LoadManagedOwners(ctx, kindID, []string{entID})
	if err != nil {
		t.Fatalf("LoadManagedOwners: %v", err)
	}
	if owners[entID+":intended:label"] != "reconciler_1" || owners[entID+":intended:mtu"] != "reconciler_1" {
		t.Fatalf("unexpected managed owners: %+v", owners)
	}
}

func TestPG_TransportListConstraintBindings(t *testing.T) {
	store, ctx, cancel := openTransportTestStore(t)
	defer cancel()

	var id1, id2 int64
	if err := store.pool.QueryRow(ctx, `INSERT INTO constraint_bindings (pack_id,target_kind,constraint_id,primitive,plane,scope_fields,target_fields,config_json,definition_digest,schema_bundle_id) VALUES ('pk.a','pk.a.Alpha','c1','unique_tuple','intended','{label}','{mtu}','{"strict":true}'::jsonb,'dig-1',$1) RETURNING binding_id`, defaultBundleID).Scan(&id1); err != nil {
		t.Fatal(err)
	}
	if err := store.pool.QueryRow(ctx, `INSERT INTO constraint_bindings (pack_id,target_kind,constraint_id,primitive,plane,scope_fields,target_fields,config_json,definition_digest,schema_bundle_id) VALUES ('pk.b','pk.b.Beta','c2','range_non_overlap','intended','{}','{mtu}','{"unit":"bytes"}'::jsonb,'dig-2','bndl_other') RETURNING binding_id`).Scan(&id2); err != nil {
		t.Fatal(err)
	}

	all, err := store.ListConstraintBindings(ctx, "", "")
	if err != nil {
		t.Fatalf("ListConstraintBindings(all): %v", err)
	}
	if len(all) != 2 || all[0].BindingID != id1 || all[1].BindingID != id2 {
		t.Fatalf("unexpected all bindings: %+v", all)
	}
	if all[0].Config["strict"] != true || all[0].DefinitionDigest != "dig-1" || len(all[0].ScopeFields) != 1 || all[0].ScopeFields[0] != "label" {
		t.Fatalf("unexpected binding[0]: %+v", all[0])
	}

	byBundle, err := store.ListConstraintBindings(ctx, defaultBundleID, "")
	if err != nil || len(byBundle) != 1 || byBundle[0].BindingID != id1 {
		t.Fatalf("unexpected byBundle: %+v err=%v", byBundle, err)
	}
	byKind, err := store.ListConstraintBindings(ctx, "", "pk.b.Beta")
	if err != nil || len(byKind) != 1 || byKind[0].BindingID != id2 || byKind[0].Config["unit"] != "bytes" {
		t.Fatalf("unexpected byKind: %+v err=%v", byKind, err)
	}
	byBoth, err := store.ListConstraintBindings(ctx, defaultBundleID, "pk.b.Beta")
	if err != nil || len(byBoth) != 0 {
		t.Fatalf("expected 0 rows for mismatched bundle+kind, got %+v err=%v", byBoth, err)
	}
}

func TestPG_TransportRebaseBranch(t *testing.T) {
	store, ctx, cancel := openTransportTestStore(t)
	defer cancel()

	kindID := registerTransportKind(t, ctx, store, "tr.reb", "Item")
	e1, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	e2, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_h", PrincipalType: "human", CausalRequestID: "reb-seed",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "base", "mtu": 1500}}},
	}); err != nil {
		t.Fatal(err)
	}

	// Reject main branchID <= 0.
	var ce *ConstraintError
	if _, err := store.RebaseBranch(ctx, 0, "usr_h", time.Now().UTC()); !errors.As(err, &ce) || ce.Code != "INVALID_REQUEST" {
		t.Fatalf("expected INVALID_REQUEST for branch 0, got %v", err)
	}

	// Clean rebase branch: modifies e1.label while main modifies e2 and advances bundle.
	brClean, err := store.CreateBranch(ctx, BranchSpec{BranchID: 401, Name: "reb-clean", ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	cClean, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: brClean.BranchID, CommitPlane: "intended", PrincipalID: "agt_1", PrincipalType: "agent", CausalRequestID: "reb-c1",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "br-label"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	prop, err := store.CreateProposal(ctx, ProposalRecord{BranchID: brClean.BranchID, PrincipalID: "agt_1", PrincipalType: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	chk, err := store.RecordExternalCheck(ctx, ExternalCheckRecord{
		ProposalID: prop.ProposalID, SnapshotID: cClean.SnapshotID, ProducerPrincipal: "ci_1", Name: "lint", Status: "pass", RequiredForMerge: true, Summary: "ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE branches SET status='conflict_requires_rebase', pin_state='cold_rebase_required' WHERE branch_id=$1`, brClean.BranchID); err != nil {
		t.Fatal(err)
	}

	// Conflicting branch: modifies e1.mtu while main also modifies e1.mtu.
	brConf, err := store.CreateBranch(ctx, BranchSpec{BranchID: 402, Name: "reb-conf", ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: brConf.BranchID, CommitPlane: "intended", PrincipalID: "agt_1", PrincipalType: "agent", CausalRequestID: "reb-cf1",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"mtu": 1400}}},
	}); err != nil {
		t.Fatal(err)
	}

	// Advance main: update e1.mtu, create e2, and bump main's pinned_schema_bundle_id.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_h", PrincipalType: "human", CausalRequestID: "reb-m1",
		Entities: []EntityMutation{
			{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"mtu": 9000}},
			{Op: "create", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"label": "other", "mtu": 1500}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	const newBundle = "bndl_0000000000000009"
	if _, err := store.pool.Exec(ctx, `INSERT INTO schema_bundles (bundle_id,pack_manifest_digests,compatibility_class) VALUES ($1,'{}'::jsonb,'additive_compatible')`, newBundle); err != nil {
		t.Fatal(err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE branches SET pinned_schema_bundle_id=$1 WHERE branch_id=0`, newBundle); err != nil {
		t.Fatal(err)
	}
	mainAfter, err := store.GetBranch(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}

	// Revoked principal rejected.
	revAt := time.Now().UTC().Truncate(time.Microsecond)
	if _, err := store.pool.Exec(ctx, `INSERT INTO revoked_principals (principal_id,min_issued_at) VALUES ('usr_rev_reb',$1)`, revAt); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RebaseBranch(ctx, brClean.BranchID, "usr_rev_reb", revAt); !errors.As(err, &ce) || ce.Code != "PRINCIPAL_REVOKED" {
		t.Fatalf("expected PRINCIPAL_REVOKED, got %v", err)
	}

	// Clean rebase succeeds: advances base_snapshot_seq + bundle, sets open/pinned/hot_pin, stales external_checks.
	rebased, err := store.RebaseBranch(ctx, brClean.BranchID, "usr_h", revAt.Add(time.Second))
	if err != nil {
		t.Fatalf("RebaseBranch(clean): %v", err)
	}
	if rebased.BaseSnapshotSeq != mainAfter.LastSnapshotSeq || rebased.PinnedSchemaBundleID != newBundle || rebased.Status != "open" || rebased.PinState != "pinned" || rebased.HotPinExpiresAt == nil {
		t.Fatalf("unexpected rebased branch: %+v", rebased)
	}
	var chkStatus string
	if err := store.pool.QueryRow(ctx, `SELECT status FROM external_checks WHERE check_id=$1`, chk.CheckID).Scan(&chkStatus); err != nil || chkStatus != "stale" {
		t.Fatalf("expected external check marked stale after rebase, got %q err=%v", chkStatus, err)
	}

	// Conflicting rebase fails with MERGE_CONFLICT and leaves base_snapshot_seq unchanged.
	if _, err := store.RebaseBranch(ctx, brConf.BranchID, "usr_h", revAt.Add(time.Second)); !errors.As(err, &ce) || ce.Code != "MERGE_CONFLICT" {
		t.Fatalf("expected MERGE_CONFLICT, got %v", err)
	}
	confAfter, err := store.GetBranch(ctx, brConf.BranchID)
	if err != nil || confAfter.BaseSnapshotSeq != brConf.BaseSnapshotSeq {
		t.Fatalf("conflicting rebase modified base_snapshot_seq: before=%d after=%d err=%v", brConf.BaseSnapshotSeq, confAfter.BaseSnapshotSeq, err)
	}

	// Terminal branch status rejected.
	if _, err := store.AbortBranch(ctx, brConf.BranchID, "usr_h", revAt.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RebaseBranch(ctx, brConf.BranchID, "usr_h", revAt.Add(time.Second)); !errors.As(err, &ce) || ce.Code != "BRANCH_NOT_OPEN" {
		t.Fatalf("expected BRANCH_NOT_OPEN on aborted branch, got %v", err)
	}
}

func TestPG_StageRelationsAuditAndManagedOwnersAppendOnlyPlane3(t *testing.T) {
	store, ctx, cancel := openTransportTestStore(t)
	defer cancel()

	kindID := registerTransportKind(t, ctx, store, "tr.s4f1", "Node")
	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	r1, _ := newUUIDv7String()
	r2, _ := newUUIDv7String()

	if _, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_own", PrincipalType: "human", CausalRequestID: "s4f1-own",
		UpdateManagedFields: true,
		DirectEntities: []EntityMutation{
			{Op: "create", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"label": "a", "mtu": 1500}},
			{Op: "create", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"label": "b", "mtu": 1500}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// StageRelations on main writes snapshots, provenance_records, and outbox_events with non-nil outbox_seq.
	mainRelSeq, err := store.StageRelations(ctx, 0, "intended", []RelationEdge{
		{Op: "create", RelationID: r1, RelationKind: "links_to", Plane: "intended", SrcID: e1, DstID: e2, Attrs: map[string]any{"token": "vault://team/x/y"}},
	})
	if err != nil {
		t.Fatalf("StageRelations(main): %v", err)
	}
	var snapCnt, provCnt int
	var outboxSeq *int64
	var outboxPayload string
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM snapshots WHERE branch_id=0 AND snapshot_seq=$1`, mainRelSeq).Scan(&snapCnt); err != nil || snapCnt != 1 {
		t.Fatalf("expected snapshot row for StageRelations(main), cnt=%d err=%v", snapCnt, err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM provenance_records WHERE branch_id=0 AND snapshot_seq=$1`, mainRelSeq).Scan(&provCnt); err != nil || provCnt != 1 {
		t.Fatalf("expected provenance row for StageRelations(main), cnt=%d err=%v", provCnt, err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT outbox_seq, payload_json::text FROM outbox_events WHERE branch_id=0 AND snapshot_seq=$1`, mainRelSeq).Scan(&outboxSeq, &outboxPayload); err != nil || outboxSeq == nil || *outboxSeq <= 0 {
		t.Fatalf("expected non-nil outbox_seq for StageRelations(main), seq=%v err=%v", outboxSeq, err)
	}
	if strings.Contains(outboxPayload, "vault://team") {
		t.Fatalf("secret leaked in StageRelations outbox payload: %s", outboxPayload)
	}

	// StageRelations on branch stales prior external_checks and leaves outbox_seq NULL.
	br, err := store.CreateBranch(ctx, BranchSpec{BranchID: 551, Name: "b/rel-audit", ParentBranchID: 0})
	if err != nil {
		t.Fatal(err)
	}
	prop, err := store.CreateProposal(ctx, ProposalRecord{BranchID: br.BranchID, PrincipalID: "agt_1", PrincipalType: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	chk, err := store.RecordExternalCheck(ctx, ExternalCheckRecord{
		ProposalID: prop.ProposalID, SnapshotID: fmt.Sprintf("%d@0", br.BranchID), ProducerPrincipal: "ci", Name: "rel_check", Status: "pass", RequiredForMerge: true, Summary: "ok",
	})
	if err != nil {
		t.Fatal(err)
	}
	brRelSeq, err := store.StageRelations(ctx, br.BranchID, "intended", []RelationEdge{
		{Op: "create", RelationID: r2, RelationKind: "links_to", Plane: "intended", SrcID: e1, DstID: e2},
	})
	if err != nil {
		t.Fatal(err)
	}
	var chkStatus string
	var brOutboxSeq *int64
	if err := store.pool.QueryRow(ctx, `SELECT status FROM external_checks WHERE check_id=$1`, chk.CheckID).Scan(&chkStatus); err != nil || chkStatus != "stale" {
		t.Fatalf("expected external_check marked stale after branch StageRelations, status=%q err=%v", chkStatus, err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT outbox_seq FROM outbox_events WHERE branch_id=$1 AND snapshot_seq=$2`, br.BranchID, brRelSeq).Scan(&brOutboxSeq); err != nil || brOutboxSeq != nil {
		t.Fatalf("expected nil outbox_seq on branch StageRelations, seq=%v err=%v", brOutboxSeq, err)
	}

	// HIGH-05: AddKindColumns("aaa_first") preserves existing managed_fields lock on label/mtu.
	if _, err := store.AddKindColumns(ctx, AddColumnsSpec{
		KindID: kindID, StorageEpoch: 1, SpecColumns: []ColumnDef{{Name: "aaa_first", SQLType: "text"}},
	}); err != nil {
		t.Fatalf("AddKindColumns(aaa_first): %v", err)
	}
	owners, err := store.LoadManagedOwners(ctx, kindID, []string{e1})
	if err != nil {
		t.Fatalf("LoadManagedOwners after AddKindColumns: %v", err)
	}
	if owners[e1+":intended:label"] != "usr_own" || owners[e1+":intended:mtu"] != "usr_own" {
		t.Fatalf("managed_fields ownership lost after adding aaa_first: %+v", owners)
	}

	// HIGH-05: plane == 3 locks BOTH intended and observed planes in LoadManagedOwners.
	tbl, err := store.ActiveKindTable(ctx, kindID)
	if err != nil {
		t.Fatal(err)
	}
	aaaFID := tbl.FieldIDs["aaa_first"]
	if _, err := store.pool.Exec(ctx, `INSERT INTO managed_fields (entity_id,plane,field_id,principal_id,snapshot_seq,updated_at) VALUES ($1::uuid,3,$2,'usr_both',1,now())`, e1, aaaFID); err != nil {
		t.Fatal(err)
	}
	owners2, err := store.LoadManagedOwners(ctx, kindID, []string{e1})
	if err != nil {
		t.Fatal(err)
	}
	if owners2[e1+":intended:aaa_first"] != "usr_both" || owners2[e1+":observed:aaa_first"] != "usr_both" {
		t.Fatalf("expected plane=3 to lock both intended and observed, got %+v", owners2)
	}
}
