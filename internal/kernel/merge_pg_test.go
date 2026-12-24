package kernel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRedactSecretRef_Offline(t *testing.T) {
	a := "vault://team-a/bgp/peer"
	b := "vault://team-b/bgp/peer"
	ra := RedactSecretRef(a)
	rb := RedactSecretRef(b)
	if strings.Contains(ra, "team-a") || strings.Contains(rb, "team-b") {
		t.Fatalf("leaked middle path segment: ra=%q rb=%q", ra, rb)
	}
	sumA := sha256.Sum256([]byte(a))
	wantA := "vault://\u2026/peer#" + hex.EncodeToString(sumA[:])[:6]
	if ra != wantA {
		t.Fatalf("got %q, want %q", ra, wantA)
	}
	if ra == rb {
		t.Fatalf("expected distinct tags for distinct URIs: %q", ra)
	}
	if got := RedactSecretRef("plain-secret"); !strings.HasPrefix(got, "<redacted>#") || len(got) != len("<redacted>#")+6 {
		t.Fatalf("unexpected non-URI redaction: %q", got)
	}
	if got := RedactSecretRef(""); got != "" {
		t.Fatalf("expected empty string, got %q", got)
	}
	for _, uri := range []string{"env://prod/api/token", "sops://cluster/key/", "k8s-secret://ns/name/data"} {
		r := RedactSecretRef(uri)
		if !strings.Contains(r, "://\u2026/") || len(strings.Split(r, "#")[1]) != 6 {
			t.Fatalf("unexpected redaction for %q: %q", uri, r)
		}
	}
}

func openMergeTestStore(t *testing.T) (*PGStore, context.Context, context.CancelFunc) {
	t.Helper()
	if os.Getenv("MARROW_TEST_PG_DSN") == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	return store, ctx, cancel
}

func registerMergeTestKind(t *testing.T, ctx context.Context, store *PGStore, packID, kindName string) string {
	t.Helper()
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
			{Name: "mtu", SQLType: "integer"},
			{Name: "admin_state", SQLType: "text"},
			{Name: "peer_secret_ref", SQLType: "text"},
		},
		ObsColumns: []ColumnDef{
			{Name: "mtu", SQLType: "integer"},
			{Name: "oper_status", SQLType: "text"},
			{Name: "serial_number", SQLType: "text"},
			{Name: "peer_secret_ref", SQLType: "text"},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL(%s): %v", kindID, err)
	}
	return kindID
}

func runTraceBLockOrder(t *testing.T, lockOrder int) {
	t.Helper()
	store, ctx, cancel := openMergeTestStore(t)
	defer cancel()

	kindID := registerMergeTestKind(t, ctx, store, fmt.Sprintf("merge.traceb%d", lockOrder), "Port")
	entID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}

	// Seed initial intended + observed on main.
	rInit, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_seed",
		PrincipalType:   "human",
		CausalRequestID: fmt.Sprintf("seed-i-%d", lockOrder),
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"mtu": int32(1500), "admin_state": "active"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "observed",
		PrincipalID:     "rcn_seed",
		PrincipalType:   "reconciler",
		CausalRequestID: fmt.Sprintf("seed-o-%d", lockOrder),
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"mtu": int32(1500), "oper_status": "up"},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	branchID := int64(500 + lockOrder)
	if _, err := store.CreateBranch(ctx, BranchSpec{
		BranchID:       branchID,
		Name:           fmt.Sprintf("b/traceb-%d", lockOrder),
		ParentBranchID: 0,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        branchID,
		CommitPlane:     "intended",
		PrincipalID:     "agt_1",
		PrincipalType:   "agent",
		CausalRequestID: fmt.Sprintf("br-upd-%d", lockOrder),
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"mtu": int32(9000), "admin_state": "maintenance"},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	expectedInt := rInit.SnapshotSeq
	mergeReq := MergeRequest{
		SourceBranchID:      branchID,
		TargetBranchID:      0,
		ExpectedBundleID:    defaultBundleID,
		ExpectedIntendedSeq: &expectedInt,
		PrincipalID:         "usr_approver",
		PrincipalType:       "human",
		CausalRequestID:     fmt.Sprintf("merge-%d", lockOrder),
		IdempotencyKey:      fmt.Sprintf("idem-merge-%d", lockOrder),
		UpdateManagedFields: true,
	}
	reconcilerReq := MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "rcn_sync",
		PrincipalType:   "reconciler",
		CausalRequestID: fmt.Sprintf("rcn-207-%d", lockOrder),
		IdempotencyKey:  fmt.Sprintf("idem-rcn-%d", lockOrder),
		PartialRejected: 1,
		RejectedSummary: []string{"admin_state"},
		DirectEntities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: entID,
			Plane:    "observed",
			Fields:   map[string]any{"mtu": int32(1500), "oper_status": "up", "serial_number": "SN-9921"},
		}},
		UpdateManagedFields: true,
	}

	var mRes, rRes MergeResult
	if lockOrder == 1 {
		mRes, err = store.MergeBranch(ctx, mergeReq)
		if err != nil || mRes.HTTPStatus != 200 {
			t.Fatalf("order1 merge failed: res=%+v err=%v", mRes, err)
		}
		rRes, err = store.MergeBranch(ctx, reconcilerReq)
		if err != nil || rRes.HTTPStatus != 207 {
			t.Fatalf("order1 reconciler failed: res=%+v err=%v", rRes, err)
		}
	} else {
		rRes, err = store.MergeBranch(ctx, reconcilerReq)
		if err != nil || rRes.HTTPStatus != 207 {
			t.Fatalf("order2 reconciler failed: res=%+v err=%v", rRes, err)
		}
		// Must NOT return STALE_SNAPSHOT despite observed watermark advancing.
		mRes, err = store.MergeBranch(ctx, mergeReq)
		if err != nil || mRes.HTTPStatus != 200 {
			t.Fatalf("order2 merge failed (expected 200, no STALE_SNAPSHOT): res=%+v err=%v", mRes, err)
		}
	}

	// Verify final dual-plane state is identical for both lock orders.
	mainBr, err := store.GetBranch(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	view, ok, err := store.ReadEntity(ctx, 0, mainBr.LastSnapshotSeq, kindID, entID)
	if err != nil || !ok {
		t.Fatalf("ReadEntity main failed: ok=%v err=%v", ok, err)
	}
	if view.Intended["mtu"] != int32(9000) || view.Observed["mtu"] != int32(1500) ||
		view.Intended["admin_state"] != "maintenance" || view.Observed["oper_status"] != "up" ||
		view.Observed["serial_number"] != "SN-9921" {
		t.Fatalf("order%d unexpected final state: intended=%+v observed=%+v", lockOrder, view.Intended, view.Observed)
	}

	// Verify 1 open drift record on mtu.
	openDrift, err := store.ListOpenDrift(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var entityDrift []DriftRecord
	for _, d := range openDrift {
		if d.EntityID == entID {
			entityDrift = append(entityDrift, d)
		}
	}
	if len(entityDrift) != 1 || entityDrift[0].FieldName != "mtu" {
		t.Fatalf("order%d expected 1 open drift on mtu, got %+v", lockOrder, entityDrift)
	}

	// Idempotent replay produces zero extra snapshots.
	replayRes, err := store.MergeBranch(ctx, mergeReq)
	if err != nil || !replayRes.Replayed || replayRes.SnapshotSeq != mRes.SnapshotSeq {
		t.Fatalf("order%d replay failed: res=%+v err=%v (orig=%+v)", lockOrder, replayRes, err, mRes)
	}
	mainAfterReplay, err := store.GetBranch(ctx, 0)
	if err != nil || mainAfterReplay.LastSnapshotSeq != mainBr.LastSnapshotSeq {
		t.Fatalf("order%d replay bumped snapshot seq: before=%d after=%d err=%v", lockOrder, mainBr.LastSnapshotSeq, mainAfterReplay.LastSnapshotSeq, err)
	}

	// Same idempotency key with different digest -> 409 IDEMPOTENCY_KEY_REUSED.
	badDigest := sha256.Sum256([]byte("different-payload"))
	badReq := mergeReq
	badReq.RequestDigest = badDigest[:]
	mismatchRes, err := store.MergeBranch(ctx, badReq)
	if err != nil || mismatchRes.HTTPStatus != 409 || mismatchRes.ErrorCode != "IDEMPOTENCY_KEY_REUSED" {
		t.Fatalf("order%d expected 409 IDEMPOTENCY_KEY_REUSED, got res=%+v err=%v", lockOrder, mismatchRes, err)
	}

	// Drift auto-resolves when observed.mtu catches up to 9000.
	resResolve, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "rcn_sync",
		PrincipalType:   "reconciler",
		CausalRequestID: fmt.Sprintf("rcn-resolve-%d", lockOrder),
		DirectEntities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: entID,
			Plane:    "observed",
			Fields:   map[string]any{"mtu": int32(9000)},
		}},
	})
	if err != nil || resResolve.HTTPStatus != 200 {
		t.Fatalf("order%d resolve observed mtu failed: res=%+v err=%v", lockOrder, resResolve, err)
	}
	openAfter, err := store.ListOpenDrift(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range openAfter {
		if d.EntityID == entID {
			t.Fatalf("order%d expected drift auto-resolved, still open: %+v", lockOrder, d)
		}
	}
}

func TestPG_ADR0012_Suite4_TraceB_BothLockOrders(t *testing.T) {
	runTraceBLockOrder(t, 1)
	runTraceBLockOrder(t, 2)
}

func TestPG_SecretRefDriftAndMasking(t *testing.T) {
	store, ctx, cancel := openMergeTestStore(t)
	defer cancel()

	kindID := registerMergeTestKind(t, ctx, store, "merge.secret", "Link")
	entID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	secFields := map[string][]string{kindID: {"peer_secret_ref"}}
	uriA := "vault://team-a/bgp/peer"
	uriB := "vault://team-b/bgp/peer"

	if _, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "usr_sec",
		PrincipalType:   "human",
		CausalRequestID: "sec-i",
		SecretFields:    secFields,
		DirectEntities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entID,
			Plane:    "intended",
			Fields:   map[string]any{"mtu": int32(1500), "peer_secret_ref": uriA},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	obsRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "rcn_sec",
		PrincipalType:   "reconciler",
		CausalRequestID: "sec-o",
		SecretFields:    secFields,
		DirectEntities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: entID,
			Plane:    "observed",
			Fields:   map[string]any{"mtu": int32(1500), "peer_secret_ref": uriB},
		}},
	})
	if err != nil || obsRes.HTTPStatus != 200 || len(obsRes.DriftIDs) != 1 {
		t.Fatalf("expected 1 secret_ref drift, res=%+v err=%v", obsRes, err)
	}

	drifts, err := store.ListOpenDrift(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found *DriftRecord
	for i := range drifts {
		if drifts[i].EntityID == entID && drifts[i].FieldName == "peer_secret_ref" {
			found = &drifts[i]
		}
	}
	if found == nil {
		t.Fatalf("missing peer_secret_ref drift in %+v", drifts)
	}
	gotA, _ := found.IntendedValue.(string)
	gotB, _ := found.ObservedValue.(string)
	if gotA == gotB || gotA != RedactSecretRef(uriA) || gotB != RedactSecretRef(uriB) {
		t.Fatalf("unexpected redacted values: int=%q obs=%q", gotA, gotB)
	}

	var provSummary, outboxPayload string
	if err := store.pool.QueryRow(ctx, `SELECT diff_summary::text FROM provenance_records WHERE provenance_id = $1`, obsRes.ProvenanceID).Scan(&provSummary); err != nil {
		t.Fatal(err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT payload_json::text FROM outbox_events WHERE branch_id = 0 AND snapshot_seq = $1`, obsRes.SnapshotSeq).Scan(&outboxPayload); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"drift_int": gotA, "drift_obs": gotB, "provenance": provSummary, "outbox": outboxPayload} {
		if strings.Contains(body, "team-a") || strings.Contains(body, "team-b") {
			t.Fatalf("secret segment leaked in %s: %s", name, body)
		}
	}
}

func TestPG_Conflicts_Revoked_Bundle_ManagedFields_AndOversizedReceipt(t *testing.T) {
	store, ctx, cancel := openMergeTestStore(t)
	defer cancel()

	kindID := registerMergeTestKind(t, ctx, store, "merge.conflicts", "Item")
	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	e3, _ := newUUIDv7String()
	e4, _ := newUUIDv7String()
	relID, _ := newUUIDv7String()

	for _, id := range []string{e1, e2, e3, e4} {
		if _, err := store.CommitMutation(ctx, MutationBatch{
			BranchID:        0,
			CommitPlane:     "intended",
			PrincipalID:     "usr_init",
			PrincipalType:   "human",
			CausalRequestID: "init-" + id,
			Entities: []EntityMutation{{
				Op:       "create",
				KindID:   kindID,
				EntityID: id,
				Fields:   map[string]any{"mtu": int32(1500), "admin_state": "active"},
			}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Live relation on main referencing e3 (src) -> e4 (dst).
	if _, err := store.pool.Exec(ctx, `
		INSERT INTO relations (branch_id, namespace_id, relation_id, relation_kind, plane, src_id, dst_id, attrs_json, sys_range)
		VALUES (0, $1::uuid, $2::uuid, 'links_to', 'intended', $3::uuid, $4::uuid, '{}'::jsonb, int8range(1, NULL, '[)'))`,
		defaultNamespaceID, relID, e3, e4); err != nil {
		t.Fatal(err)
	}

	// Branch 601: value_vs_value on e1, delete_vs_modify on e2, delete_vs_reference on e3.
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 601, Name: "b/conflict-601", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        601,
		CommitPlane:     "intended",
		PrincipalID:     "agt_c",
		PrincipalType:   "agent",
		CausalRequestID: "b601-mut",
		Entities: []EntityMutation{
			{Op: "update", KindID: kindID, EntityID: e1, Fields: map[string]any{"mtu": int32(4000)}},
			{Op: "delete", KindID: kindID, EntityID: e2},
			{Op: "delete", KindID: kindID, EntityID: e3},
		},
	}); err != nil {
		t.Fatal(err)
	}
	// Target modifies e1.mtu and e2.admin_state after branch 601 fork.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_t",
		PrincipalType:   "human",
		CausalRequestID: "m-mod-e1-e2",
		Entities: []EntityMutation{
			{Op: "update", KindID: kindID, EntityID: e1, Fields: map[string]any{"mtu": int32(9000)}},
			{Op: "update", KindID: kindID, EntityID: e2, Fields: map[string]any{"admin_state": "drained"}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	cRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  601,
		TargetBranchID:  0,
		PrincipalID:     "usr_m",
		PrincipalType:   "human",
		CausalRequestID: "merge-601",
	})
	if err != nil || cRes.HTTPStatus != 409 || cRes.ErrorCode != "MERGE_CONFLICT" {
		t.Fatalf("expected 409 MERGE_CONFLICT, got res=%+v err=%v", cRes, err)
	}
	seenKinds := map[string]bool{}
	for _, c := range cRes.Conflicts {
		seenKinds[c.Kind] = true
	}
	for _, want := range []string{"value_vs_value", "delete_vs_modify", "delete_vs_reference"} {
		if !seenKinds[want] {
			t.Fatalf("missing conflict kind %q in %+v", want, cRes.Conflicts)
		}
	}

	// SCHEMA_INCOMPATIBLE check.
	sRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:   601,
		TargetBranchID:   0,
		ExpectedBundleID: "bndl_wrong",
		PrincipalID:      "usr_m",
		PrincipalType:    "human",
		CausalRequestID:  "merge-bad-bundle",
	})
	if err != nil || sRes.HTTPStatus != 409 || sRes.ErrorCode != "SCHEMA_INCOMPATIBLE" {
		t.Fatalf("expected 409 SCHEMA_INCOMPATIBLE, got res=%+v err=%v", sRes, err)
	}

	// Lock-time revoked_principals check -> 403 PRINCIPAL_REVOKED.
	cutoff := time.Now().UTC()
	if _, err := store.pool.Exec(ctx, `
		INSERT INTO revoked_principals (principal_id, min_issued_at) VALUES ($1, $2)
		ON CONFLICT (principal_id) DO UPDATE SET min_issued_at = EXCLUDED.min_issued_at`, "usr_revoked", cutoff); err != nil {
		t.Fatal(err)
	}
	revRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  601,
		TargetBranchID:  0,
		PrincipalID:     "usr_revoked",
		PrincipalType:   "human",
		TokenIssuedAt:   cutoff.Add(-time.Second),
		CausalRequestID: "merge-revoked",
	})
	if err != nil || revRes.HTTPStatus != 403 || revRes.ErrorCode != "PRINCIPAL_REVOKED" {
		t.Fatalf("expected 403 PRINCIPAL_REVOKED, got res=%+v err=%v", revRes, err)
	}

	// Direct agent write to main -> 403 DIRECT_MAIN_WRITE_FORBIDDEN.
	agtRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "agt_direct",
		PrincipalType:   "agent",
		CausalRequestID: "direct-agent",
		DirectEntities:  []EntityMutation{{Op: "update", KindID: kindID, EntityID: e4, Plane: "intended", Fields: map[string]any{"mtu": int32(2000)}}},
	})
	if err != nil || agtRes.HTTPStatus != 403 || agtRes.ErrorCode != "DIRECT_MAIN_WRITE_FORBIDDEN" {
		t.Fatalf("expected 403 DIRECT_MAIN_WRITE_FORBIDDEN, got res=%+v err=%v", agtRes, err)
	}

	// Managed fields update on main + oversized RejectedSummary compacted <= 16384B.
	bigRejected := make([]string, 800)
	for i := range bigRejected {
		bigRejected[i] = fmt.Sprintf("unauthorized_field_%04d_payload_padding", i)
	}
	bigRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:      0,
		TargetBranchID:      0,
		PrincipalID:         "usr_mgr",
		PrincipalType:       "human",
		CausalRequestID:     "big-receipt",
		IdempotencyKey:      "idem-big-receipt",
		PartialRejected:     len(bigRejected),
		RejectedSummary:     bigRejected,
		UpdateManagedFields: true,
		DirectEntities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: e4,
			Plane:    "intended",
			Fields:   map[string]any{"mtu": int32(9000)},
		}},
	})
	if err != nil || bigRes.HTTPStatus != 207 {
		t.Fatalf("expected 207 with compacted receipt, res=%+v err=%v", bigRes, err)
	}
	var receiptSize int
	if err := store.pool.QueryRow(ctx, `
		SELECT pg_column_size(cached_receipt)
		FROM idempotency_keys
		WHERE principal_id = 'usr_mgr' AND branch_id = 0 AND idempotency_key = 'idem-big-receipt'`).Scan(&receiptSize); err != nil {
		t.Fatal(err)
	}
	if receiptSize > 16384 {
		t.Fatalf("cached_receipt pg_column_size=%d exceeds 16384", receiptSize)
	}
	var mfCount int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM managed_fields WHERE entity_id = $1::uuid AND plane = 1 AND principal_id = 'usr_mgr'`, e4).Scan(&mfCount); err != nil {
		t.Fatal(err)
	}
	if mfCount != 1 {
		t.Fatalf("expected 1 managed_fields row for e4, got %d", mfCount)
	}
}

func TestPG_FieldRulesAndSecretRefEnforcement(t *testing.T) {
	store, ctx, cancel := openMergeTestStore(t)
	defer cancel()

	packID, kindName := "merge.rules", "Unit"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_"+kindName, "_e1_obs")
	minMTU, maxMTU := float64(100), float64(9000)
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID: packID, KindName: kindName, KindID: kindID, SchemaBundleID: defaultBundleID, StorageEpoch: 1,
		SpecTable: specTbl, ObsTable: obsTbl,
		SpecColumns: []ColumnDef{{Name: "mtu", SQLType: "integer"}, {Name: "mode", SQLType: "text"}, {Name: "secret_ref", SQLType: "text"}},
		ObsColumns:  []ColumnDef{{Name: "mtu", SQLType: "integer"}, {Name: "mode", SQLType: "text"}, {Name: "secret_ref", SQLType: "text"}},
		FieldConstraints: []FieldConstraintSpec{
			{KindID: kindID, Field: "mtu", Plane: "paired", ObservedConstraint: "warn_and_drift", Required: true, Min: &minMTU, Max: &maxMTU},
			{KindID: kindID, Field: "mode", Plane: "paired", ObservedConstraint: "enforce", Required: true, AllowedValues: []string{"auto", "manual"}},
			{KindID: kindID, Field: "secret_ref", Plane: "paired", ObservedConstraint: "warn_and_drift", IsSecretRef: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	e1, _ := newUUIDv7String()
	var ce *ConstraintError

	// Plaintext secret_ref rejected on intended AND observed.
	for _, plane := range []string{"intended", "observed"} {
		_, err := store.CommitMutation(ctx, MutationBatch{
			BranchID: 0, CommitPlane: plane, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "sec-plain-" + plane,
			Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e1, Fields: map[string]any{"mtu": int32(1500), "mode": "auto", "secret_ref": "plaintext-token"}}},
		})
		if !errors.As(err, &ce) || ce.Code != "CONSTRAINT_VIOLATION" || ce.ConstraintKind != "domain_range" {
			t.Fatalf("plane %s: expected CONSTRAINT_VIOLATION/domain_range for plaintext secret_ref, got %v", plane, err)
		}
	}

	// Create valid intended entity.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "rule-create-i",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e1, Fields: map[string]any{"mtu": int32(1500), "mode": "auto", "secret_ref": "vault://team/svc/key"}}},
	}); err != nil {
		t.Fatalf("valid intended create failed: %v", err)
	}

	// Partial update omitting untouched Required:true fields MUST succeed (Trap #1).
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "rule-partial-upd",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: e1, Fields: map[string]any{"secret_ref": "sops://team/svc/key2"}}},
	}); err != nil {
		t.Fatalf("partial update omitting untouched required fields should succeed: %v", err)
	}

	// Explicit nil clearing of Required:true field fails required_field.
	_, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "rule-clear-req",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: e1, Fields: map[string]any{"mtu": nil}}},
	})
	if !errors.As(err, &ce) || ce.Code != "CONSTRAINT_VIOLATION" || ce.ConstraintKind != "required_field" {
		t.Fatalf("expected CONSTRAINT_VIOLATION/required_field on explicit nil clear, got %v", err)
	}

	// Observed warn_and_drift allows missing/out-of-range mtu, while enforce rejects invalid mode.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "observed", PrincipalID: "rcn_1", PrincipalType: "reconciler", CausalRequestID: "rule-obs-warn",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e1, Fields: map[string]any{"mtu": int32(50), "mode": "auto"}}},
	}); err != nil {
		t.Fatalf("observed warn_and_drift field should allow out-of-range value: %v", err)
	}
	_, err = store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "observed", PrincipalID: "rcn_1", PrincipalType: "reconciler", CausalRequestID: "rule-obs-enforce",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: e1, Fields: map[string]any{"mode": "bogus"}}},
	})
	if !errors.As(err, &ce) || ce.Code != "CONSTRAINT_VIOLATION" || ce.ConstraintKind != "domain_range" {
		t.Fatalf("observed enforce field should reject invalid enum, got %v", err)
	}
}

func TestPG_OverlayRelationsMergeAndConflicts(t *testing.T) {
	store, ctx, cancel := openMergeTestStore(t)
	defer cancel()

	kindID := registerMergeTestKind(t, ctx, store, "merge.rels", "Node")
	n1, _ := newUUIDv7String()
	n2, _ := newUUIDv7String()
	n3, _ := newUUIDv7String()
	rUpd, _ := newUUIDv7String()
	rDel, _ := newUUIDv7String()
	rNew, _ := newUUIDv7String()
	rConf, _ := newUUIDv7String()
	rDang, _ := newUUIDv7String()

	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "rel-seed",
		Entities: []EntityMutation{
			{Op: "create", KindID: kindID, EntityID: n1, Fields: map[string]any{"mtu": int32(1500)}},
			{Op: "create", KindID: kindID, EntityID: n2, Fields: map[string]any{"mtu": int32(1500)}},
			{Op: "create", KindID: kindID, EntityID: n3, Fields: map[string]any{"mtu": int32(1500)}},
		},
		Relations: []RelationEdge{
			{Op: "create", RelationID: rUpd, RelationKind: "links_to", Plane: "intended", SrcID: n1, DstID: n2, Attrs: map[string]any{"w": 1}},
			{Op: "create", RelationID: rDel, RelationKind: "links_to", Plane: "intended", SrcID: n2, DstID: n3, Attrs: map[string]any{"w": 2}},
			{Op: "create", RelationID: rConf, RelationKind: "links_to", Plane: "intended", SrcID: n1, DstID: n3, Attrs: map[string]any{"w": 3}},
		},
	}); err != nil {
		t.Fatalf("seed with Batch.Relations failed: %v", err)
	}

	// Branch 701: clean create rNew, update rUpd, delete rDel -> merges into main cleanly.
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 701, Name: "b/rel-clean", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StageRelations(ctx, 701, "intended", []RelationEdge{
		{Op: "create", RelationID: rNew, RelationKind: "peer", Plane: "intended", SrcID: n1, DstID: n3, Attrs: map[string]any{"tag": "new"}},
		{Op: "update", RelationID: rUpd, RelationKind: "links_to", Plane: "intended", SrcID: n1, DstID: n2, Attrs: map[string]any{"w": 10}},
		{Op: "delete", RelationID: rDel, RelationKind: "links_to", Plane: "intended", SrcID: n2, DstID: n3},
	}); err != nil {
		t.Fatalf("StageRelations(701): %v", err)
	}
	mOK, err := store.MergeBranch(ctx, MergeRequest{SourceBranchID: 701, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "rel-merge-ok"})
	if err != nil || mOK.HTTPStatus != 200 {
		t.Fatalf("expected clean relation merge, got res=%+v err=%v", mOK, err)
	}
	nb, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: 0, SnapshotSeq: mOK.SnapshotSeq, SeedIDs: []string{n1, n2}, MaxHops: 1})
	if err != nil {
		t.Fatal(err)
	}
	gotByID := map[string]RelationEdge{}
	for _, r := range nb.Relations {
		gotByID[r.RelationID] = r
	}
	if _, hasDel := gotByID[rDel]; hasDel {
		t.Fatalf("expected rDel deleted on main, got %+v", gotByID)
	}
	if gotByID[rNew].RelationKind != "peer" || gotByID[rUpd].Attrs["w"] != float64(10) {
		t.Fatalf("unexpected merged relations on main: %+v", gotByID)
	}

	// Branch 702: value_vs_value on rConf and delete_vs_reference on rDang (referencing deleted n3).
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 702, Name: "b/rel-conf", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StageRelations(ctx, 702, "intended", []RelationEdge{
		{Op: "update", RelationID: rConf, RelationKind: "links_to", Plane: "intended", SrcID: n1, DstID: n3, Attrs: map[string]any{"w": 100}},
		{Op: "create", RelationID: rDang, RelationKind: "dangling", Plane: "intended", SrcID: n1, DstID: n3},
	}); err != nil {
		t.Fatal(err)
	}
	// Main modifies rConf and deletes n3 (after removing rConf? No, direct update on rConf & delete n3).
	if _, err := store.StageRelations(ctx, 0, "intended", []RelationEdge{
		{Op: "update", RelationID: rConf, RelationKind: "links_to", Plane: "intended", SrcID: n1, DstID: n2, Attrs: map[string]any{"w": 200}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "rel-del-n3",
		Entities: []EntityMutation{{Op: "delete", KindID: kindID, EntityID: n3}},
	}); err != nil {
		t.Fatal(err)
	}
	mConf, err := store.MergeBranch(ctx, MergeRequest{SourceBranchID: 702, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "rel-merge-conf"})
	if err != nil || mConf.HTTPStatus != 409 || mConf.ErrorCode != "MERGE_CONFLICT" {
		t.Fatalf("expected 409 MERGE_CONFLICT for relations, got res=%+v err=%v", mConf, err)
	}
	var sawVV, sawDR bool
	for _, c := range mConf.Conflicts {
		if c.Kind == "value_vs_value" && c.WitnessID == rConf {
			sawVV = true
		}
		if c.Kind == "delete_vs_reference" && c.WitnessID == rDang {
			sawDR = true
		}
	}
	if !sawVV || !sawDR {
		t.Fatalf("expected value_vs_value(rConf) and delete_vs_reference(rDang), got %+v", mConf.Conflicts)
	}
}
