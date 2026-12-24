package kernel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPG_ADR0012_Suite4_TraceA_SchemaUpgradeAndRebaseDiagnostics(t *testing.T) {
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	packID := "upg.tracea"
	kindName := "Node"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs")
	if err := store.ApplyBundleDDL(ctx, BundleDDLPlan{
		BundleID:           defaultBundleID,
		CompatibilityClass: "additive_compatible",
		Kinds: []KindDDLPlan{{
			PackID:         packID,
			KindName:       kindName,
			KindID:         kindID,
			SchemaBundleID: defaultBundleID,
			StorageEpoch:   1,
			SpecTable:      specTbl,
			ObsTable:       obsTbl,
			SpecColumns: []ColumnDef{
				{Name: "mtu", SQLType: "integer"},
				{Name: "secret_ref", SQLType: "text"},
			},
			ObsColumns: []ColumnDef{
				{Name: "mtu", SQLType: "integer"},
			},
			Bindings: []ConstraintBindingSpec{{
				PackID:           packID,
				TargetKind:       kindID,
				ConstraintID:     "dag_links",
				Primitive:        "dag_acyclic",
				Plane:            "intended",
				DefinitionDigest: "sha256:tracea-dag-v1",
			}},
		}},
	}); err != nil {
		t.Fatalf("ApplyBundleDDL v1: %v", err)
	}
	var dagBindingID int64
	if err := store.pool.QueryRow(ctx, `
		SELECT binding_id FROM constraint_bindings
		WHERE pack_id=$1 AND target_kind=$2 AND constraint_id='dag_links' AND definition_digest='sha256:tracea-dag-v1'`,
		packID, kindID).Scan(&dagBindingID); err != nil {
		t.Fatalf("load dag binding_id: %v", err)
	}

	eMainMissing, _ := newUUIDv7String()
	eMainHigh, _ := newUUIDv7String()
	eLive, _ := newUUIDv7String()
	eNodeA, _ := newUUIDv7String()
	eNodeB, _ := newUUIDv7String()
	eBrMissing, _ := newUUIDv7String()
	eBrHigh, _ := newUUIDv7String()
	edgeMainID, _ := newUUIDv7String()
	edgeBrID, _ := newUUIDv7String()

	// Seed main entities (including observed plane value that migration MUST never touch).
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_seed",
		PrincipalType:   "human",
		CausalRequestID: "tracea-seed-i",
		Entities: []EntityMutation{
			{Op: "create", KindID: kindID, EntityID: eMainMissing, Fields: map[string]any{"mtu": nil}},
			{Op: "create", KindID: kindID, EntityID: eMainHigh, Fields: map[string]any{"mtu": int32(9216)}},
			{Op: "create", KindID: kindID, EntityID: eLive, Fields: map[string]any{"mtu": int32(1500)}},
			{Op: "create", KindID: kindID, EntityID: eNodeA, Fields: map[string]any{"mtu": int32(1500)}},
			{Op: "create", KindID: kindID, EntityID: eNodeB, Fields: map[string]any{"mtu": int32(1500)}},
		},
	}); err != nil {
		t.Fatalf("seed main intended: %v", err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "observed",
		PrincipalID:     "rcn_seed",
		PrincipalType:   "reconciler",
		CausalRequestID: "tracea-seed-o",
		Entities: []EntityMutation{
			{Op: "create", KindID: kindID, EntityID: eMainHigh, Fields: map[string]any{"mtu": int32(9216)}},
		},
	}); err != nil {
		t.Fatalf("seed main observed: %v", err)
	}

	// Fork b/agent-42 before main adds eNodeA -> eNodeB.
	const agentBranchID int64 = 742
	if _, err := store.CreateBranch(ctx, BranchSpec{
		BranchID:       agentBranchID,
		Name:           "b/agent-42",
		ParentBranchID: 0,
	}); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	// On b/agent-42: missing mtu, mtu=9216, and edge eNodeB -> eNodeA.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        agentBranchID,
		CommitPlane:     "intended",
		PrincipalID:     "agt_42",
		PrincipalType:   "agent",
		CausalRequestID: "tracea-br-mut",
		Entities: []EntityMutation{
			{Op: "create", KindID: kindID, EntityID: eBrMissing, Fields: map[string]any{"mtu": nil}},
			{Op: "create", KindID: kindID, EntityID: eBrHigh, Fields: map[string]any{"mtu": int32(9216)}},
		},
		DAGEdges: []DAGEdgeWrite{{
			Op:        "insert",
			EdgeID:    edgeBrID,
			BindingID: dagBindingID,
			SrcID:     eNodeB,
			DstID:     eNodeA,
		}},
	}); err != nil {
		t.Fatalf("commit b/agent-42: %v", err)
	}
	// On main: add opposite edge eNodeA -> eNodeB so combined graph has a cycle.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_main",
		PrincipalType:   "human",
		CausalRequestID: "tracea-main-edge",
		DAGEdges: []DAGEdgeWrite{{
			Op:        "insert",
			EdgeID:    edgeMainID,
			BindingID: dagBindingID,
			SrcID:     eNodeA,
			DstID:     eNodeB,
		}},
	}); err != nil {
		t.Fatalf("commit main edge: %v", err)
	}

	constraints := []FieldConstraintSpec{{
		KindID:             kindID,
		Field:              "mtu",
		Plane:              "intended",
		ObservedConstraint: "warn_and_drift",
		Required:           true,
		Min:                f64ptr(1500),
		Max:                f64ptr(9000),
	}}
	v2Plan := BundleDDLPlan{
		BundleID:           "bndl_tracea_v2",
		CompatibilityClass: "tightening_narrowing",
		PackDigests:        map[string]string{packID: "sha256:v2"},
	}

	// Attempt 1 (no migration rules): verify live write capture blocks cutover.
	upg1, err := store.StartSchemaUpgrade(ctx, UpgradeSpec{
		TargetBranchID:   0,
		FromBundleID:     defaultBundleID,
		ToBundlePlan:     v2Plan,
		FieldConstraints: constraints,
		DAGBindings:      []int64{dagBindingID},
	})
	if err != nil {
		t.Fatalf("StartSchemaUpgrade attempt 1: %v", err)
	}
	// Inject live main write mtu=9500 during backfill (lower(sys_range) > cutover_start_snap).
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_live",
		PrincipalType:   "human",
		CausalRequestID: "tracea-live-9500",
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: eLive,
			Fields:   map[string]any{"mtu": int32(9500), "secret_ref": "vault://prod/secret/token"},
		}},
	}); err != nil {
		t.Fatalf("live write mtu=9500: %v", err)
	}
	for {
		rec, n, err := store.RunUpgradeBackfillBatch(ctx, upg1.UpgradeID, 2)
		if err != nil {
			t.Fatalf("RunUpgradeBackfillBatch: %v", err)
		}
		upg1 = rec
		if n < 2 {
			break
		}
	}
	if upg1.Status != "failed_violations" || upg1.PendingViolationsCount < 3 {
		t.Fatalf("expected failed_violations with >=3 violations, got %+v", upg1)
	}
	viols, err := store.ListUpgradeViolations(ctx, upg1.UpgradeID)
	if err != nil {
		t.Fatalf("ListUpgradeViolations: %v", err)
	}
	sawLive9500 := false
	for _, v := range viols {
		if v.EntityID == eLive && v.FieldOrRelation == "mtu" && v.ErrorCode == "RANGE_VIOLATION" {
			sawLive9500 = true
		}
	}
	if !sawLive9500 {
		t.Fatalf("expected live mtu=9500 violation in %+v", viols)
	}
	// Cutover must block and keep main pinned to v1.
	failedCut, err := store.CutoverSchemaUpgrade(ctx, upg1.UpgradeID)
	var ce *ConstraintError
	if !errors.As(err, &ce) || ce.Code != "SCHEMA_INCOMPATIBLE" || failedCut.Status != "failed_violations" {
		t.Fatalf("expected cutover blocked with SCHEMA_INCOMPATIBLE, rec=%+v err=%v", failedCut, err)
	}
	mainAfterFail, err := store.GetBranch(ctx, 0)
	if err != nil || mainAfterFail.PinnedSchemaBundleID != defaultBundleID {
		t.Fatalf("main pin must remain %s, got %+v err=%v", defaultBundleID, mainAfterFail, err)
	}

	// Fix live main row to mtu=1500 and apply signed migration.yaml rules to cut over to v2.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_fix",
		PrincipalType:   "human",
		CausalRequestID: "tracea-fix-live",
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: eLive,
			Fields:   map[string]any{"mtu": int32(1500)},
		}},
	}); err != nil {
		t.Fatalf("fix live row: %v", err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	migRules := []MigrationRuleSpec{
		{Target: kindID + ".mtu", Plane: "intended", Op: "set_default_if_null", Value: float64(1500)},
		{Target: kindID + ".mtu", Plane: "intended", Op: "clamp_range", Min: f64ptr(1500), Max: f64ptr(9000)},
		{Target: "dag_links", Plane: "intended", Op: "reject_on_cycle"},
	}
	migPayload, _ := json.Marshal(migRules)
	migSig := ed25519.Sign(priv, migPayload)

	upg2, err := store.StartSchemaUpgrade(ctx, UpgradeSpec{
		TargetBranchID:     0,
		FromBundleID:       defaultBundleID,
		ToBundlePlan:       v2Plan,
		FieldConstraints:   constraints,
		DAGBindings:        []int64{dagBindingID},
		MigrationID:        "mig_tracea_1_to_2",
		MigrationKeyID:     "release-key-1",
		MigrationPayload:   migPayload,
		MigrationSignature: migSig,
		TrustedPubKeys:     map[string]ed25519.PublicKey{"release-key-1": pub},
		MigrationRules:     migRules,
	})
	if err != nil {
		t.Fatalf("StartSchemaUpgrade attempt 2: %v", err)
	}
	for {
		rec, n, err := store.RunUpgradeBackfillBatch(ctx, upg2.UpgradeID, 2)
		if err != nil {
			t.Fatalf("RunUpgradeBackfillBatch attempt 2: %v", err)
		}
		upg2 = rec
		if n < 2 {
			break
		}
	}
	if upg2.Status != "ready_to_cutover" || upg2.PendingViolationsCount != 0 {
		t.Fatalf("expected ready_to_cutover with 0 violations, got %+v", upg2)
	}
	committed, err := store.CutoverSchemaUpgrade(ctx, upg2.UpgradeID)
	if err != nil || committed.Status != "committed" {
		t.Fatalf("CutoverSchemaUpgrade attempt 2 failed: rec=%+v err=%v", committed, err)
	}
	mainV2, err := store.GetBranch(ctx, 0)
	if err != nil || mainV2.PinnedSchemaBundleID != "bndl_tracea_v2" {
		t.Fatalf("expected main pinned to bndl_tracea_v2, got %+v err=%v", mainV2, err)
	}
	// Verify backfill fixed intended plane and NEVER touched observed plane.
	viewHigh, ok, err := store.ReadEntity(ctx, 0, mainV2.LastSnapshotSeq, kindID, eMainHigh)
	if err != nil || !ok || viewHigh.Intended["mtu"] != int32(9000) || viewHigh.Observed["mtu"] != int32(9216) {
		t.Fatalf("expected intended=9000 observed=9216 (untouched), got ok=%v view=%+v err=%v", ok, viewHigh, err)
	}
	viewMiss, ok, err := store.ReadEntity(ctx, 0, mainV2.LastSnapshotSeq, kindID, eMainMissing)
	if err != nil || !ok || viewMiss.Intended["mtu"] != int32(1500) {
		t.Fatalf("expected default intended=1500, got ok=%v view=%+v err=%v", ok, viewMiss, err)
	}

	// MergeBranch(b/agent-42 -> main) must return 409 SCHEMA_INCOMPATIBLE with missing/range/cycle conflicts.
	mRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  agentBranchID,
		TargetBranchID:  0,
		PrincipalID:     "usr_approver",
		PrincipalType:   "human",
		CausalRequestID: "tracea-merge-blocked",
	})
	if err != nil || mRes.HTTPStatus != 409 || mRes.ErrorCode != "SCHEMA_INCOMPATIBLE" {
		t.Fatalf("expected 409 SCHEMA_INCOMPATIBLE, got res=%+v err=%v", mRes, err)
	}
	var sawMissing, sawRange, sawCycle bool
	for _, c := range mRes.Conflicts {
		if c.Kind != "schema_delta_violation" {
			continue
		}
		if c.EntityID == eBrMissing && c.Field == "mtu" && strings.Contains(c.Message, "MISSING_REQUIRED_FIELD") {
			sawMissing = true
		}
		if c.EntityID == eBrHigh && c.Field == "mtu" && strings.Contains(c.Message, "RANGE_VIOLATION") {
			sawRange = true
		}
		if c.EntityID == edgeBrID && c.Field == "dag_acyclic" && c.WitnessID != "" {
			sawCycle = true
		}
	}
	if !sawMissing || !sawRange || !sawCycle {
		t.Fatalf("missing expected Trace A conflicts (missing=%v range=%v cycle=%v) in %+v", sawMissing, sawRange, sawCycle, mRes.Conflicts)
	}

	// Repair b/agent-42 and rebase pin onto v2, then merge cleanly.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        agentBranchID,
		CommitPlane:     "intended",
		PrincipalID:     "agt_42",
		PrincipalType:   "agent",
		CausalRequestID: "tracea-br-repair",
		Entities: []EntityMutation{
			{Op: "update", KindID: kindID, EntityID: eBrMissing, Fields: map[string]any{"mtu": int32(1500)}},
			{Op: "update", KindID: kindID, EntityID: eBrHigh, Fields: map[string]any{"mtu": int32(9000)}},
		},
		DAGEdges: []DAGEdgeWrite{{
			Op:        "delete",
			EdgeID:    edgeBrID,
			BindingID: dagBindingID,
		}},
	}); err != nil {
		t.Fatalf("repair b/agent-42: %v", err)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE branches SET pinned_schema_bundle_id=$1, base_snapshot_seq=$2 WHERE branch_id=$3`, "bndl_tracea_v2", mainV2.LastSnapshotSeq, agentBranchID); err != nil {
		t.Fatalf("rebase branch pin: %v", err)
	}
	okRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  agentBranchID,
		TargetBranchID:  0,
		PrincipalID:     "usr_approver",
		PrincipalType:   "human",
		CausalRequestID: "tracea-merge-clean",
	})
	if err != nil || okRes.HTTPStatus != 200 {
		t.Fatalf("expected clean merge after repair/rebase, got res=%+v err=%v", okRes, err)
	}
}

func TestPG_CutoverSchemaUpgrade_MonotonicOutboxSeqAndNotifyAfterDetach(t *testing.T) {
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	kindID := "upg.outbox.Node"
	specTbl := BuildIdentifier("kind_", "upg.outbox\x00Node", "upg_outbox_Node", "_e1_spec")
	obsTbl := BuildIdentifier("kind_", "upg.outbox\x00Node", "upg_outbox_Node", "_e1_obs")
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID: "upg.outbox", KindName: "Node", KindID: kindID, SchemaBundleID: defaultBundleID, StorageEpoch: 1,
		SpecTable: specTbl, ObsTable: obsTbl, SpecColumns: []ColumnDef{{Name: "mtu", SQLType: "integer"}}, ObsColumns: []ColumnDef{{Name: "mtu", SQLType: "integer"}},
	}); err != nil {
		t.Fatal(err)
	}
	e1, _ := newUUIDv7String()
	rc, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "upg-seq-seed",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e1, Fields: map[string]any{"mtu": int32(1500)}}},
	})
	if err != nil || rc.OutboxSeq == nil {
		t.Fatalf("seed commit failed: rc=%+v err=%v", rc, err)
	}
	priorSeq := *rc.OutboxSeq

	// Detach all current daily outbox partitions so max(outbox_seq) in outbox_events is NULL.
	rows, err := store.pool.Query(ctx, `SELECT c.relname FROM pg_inherits i JOIN pg_class p ON p.oid=i.inhparent JOIN pg_class c ON c.oid=i.inhrelid JOIN pg_namespace n ON n.oid=p.relnamespace WHERE n.nspname=current_schema() AND p.relname='outbox_events' AND c.relname ~ '^outbox_events_[0-9]{8}$'`)
	if err != nil {
		t.Fatal(err)
	}
	var parts []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		parts = append(parts, p)
	}
	rows.Close()
	if len(parts) == 0 {
		t.Fatal("expected at least one daily outbox partition before detach")
	}
	for _, p := range parts {
		qp, qErr := QuoteIdentifier(p)
		if qErr != nil {
			t.Fatal(qErr)
		}
		if _, err := store.pool.Exec(ctx, "ALTER TABLE outbox_events DETACH PARTITION "+qp); err != nil {
			t.Fatalf("detach %s: %v", p, err)
		}
	}

	// Listen for schema-scoped marrow_outbox notification.
	notifyCh := make(chan struct{}, 4)
	lctx, lcancel := context.WithCancel(ctx)
	defer lcancel()
	go func() {
		_ = store.ListenOutbox(lctx, func() {
			select {
			case notifyCh <- struct{}{}:
			default:
			}
		})
	}()
	// Drain initial connect signal.
	select {
	case <-notifyCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ListenOutbox initial connect signal")
	}

	upg, err := store.StartSchemaUpgrade(ctx, UpgradeSpec{
		TargetBranchID: 0, FromBundleID: defaultBundleID,
		ToBundlePlan: BundleDDLPlan{BundleID: "bndl_upg_outbox_v2", CompatibilityClass: "additive_compatible"},
	})
	if err != nil {
		t.Fatalf("StartSchemaUpgrade: %v", err)
	}
	if _, _, err := store.RunUpgradeBackfillBatch(ctx, upg.UpgradeID, 50); err != nil {
		t.Fatalf("RunUpgradeBackfillBatch: %v", err)
	}
	done, err := store.CutoverSchemaUpgrade(ctx, upg.UpgradeID)
	if err != nil || done.Status != "committed" {
		t.Fatalf("CutoverSchemaUpgrade: done=%+v err=%v", done, err)
	}

	var cutSeq int64
	if err := store.pool.QueryRow(ctx, `SELECT outbox_seq FROM outbox_events WHERE branch_id=0 AND event_type='schema.upgraded'`).Scan(&cutSeq); err != nil {
		t.Fatalf("query cutover outbox_seq: %v", err)
	}
	if cutSeq != priorSeq+1 {
		t.Fatalf("expected monotonic outbox_seq=%d after detach, got %d", priorSeq+1, cutSeq)
	}
	select {
	case <-notifyCh:
	case <-time.After(5 * time.Second):
		t.Fatal("expected pg_notify on marrow_outbox during CutoverSchemaUpgrade")
	}
}
