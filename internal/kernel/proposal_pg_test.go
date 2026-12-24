package kernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func openProposalTestStore(t *testing.T) (*PGStore, context.Context, context.CancelFunc) {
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

func registerProposalTestKind(t *testing.T, ctx context.Context, store *PGStore, packID, kindName string) string {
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
			{Name: "peer_secret_ref", SQLType: "text"},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL(%s): %v", kindID, err)
	}
	return kindID
}

func mustConstraintCode(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected ConstraintError %q, got nil", want)
	}
	var ce *ConstraintError
	if !errors.As(err, &ce) {
		t.Fatalf("expected *ConstraintError(%s), got %T: %v", want, err, err)
	}
	if ce.Code != want {
		t.Fatalf("got ConstraintError code %q, want %q (msg=%q)", ce.Code, want, ce.Message)
	}
}

func TestPG_ProposalLifecycleAndTransitions(t *testing.T) {
	store, ctx, cancel := openProposalTestStore(t)
	defer cancel()

	// Double-Bootstrap idempotency covers all 4 new tables.
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("second Bootstrap failed: %v", err)
	}

	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 8101, Name: "b/prop-life", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	// Reject >512 byte rationale_ref.
	_, err := store.CreateProposal(ctx, ProposalRecord{
		BranchID:      8101,
		PrincipalID:   "agt_1",
		PrincipalType: "agent",
		RationaleRef:  strings.Repeat("x", 513),
	})
	mustConstraintCode(t, err, "INVALID_REQUEST")

	p, err := store.CreateProposal(ctx, ProposalRecord{
		BranchID:      8101,
		PrincipalID:   "agt_1",
		PrincipalType: "agent",
		RationaleRef:  "note://ok",
	})
	if err != nil {
		t.Fatalf("CreateProposal: %v", err)
	}
	if p.Status != "open" || p.TargetSchemaBundleID != defaultBundleID || p.ProposalID == "" {
		t.Fatalf("unexpected proposal defaults: %+v", p)
	}

	got, ok, err := store.GetProposal(ctx, p.ProposalID)
	if err != nil || !ok || got.ProposalID != p.ProposalID {
		t.Fatalf("GetProposal: ok=%v err=%v got=%+v", ok, err, got)
	}
	if _, ok, err := store.GetProposal(ctx, "prop_missing"); err != nil || ok {
		t.Fatalf("expected missing proposal ok=false err=nil, got ok=%v err=%v", ok, err)
	}

	digest := bytes.Repeat([]byte{0xab}, 32)
	p2, err := store.TransitionProposal(ctx, p.ProposalID, "pending_human_approval", "NEEDS_APPROVAL", digest)
	if err != nil {
		t.Fatalf("TransitionProposal: %v", err)
	}
	if p2.Status != "pending_human_approval" || p2.LastErrorCode != "NEEDS_APPROVAL" || !bytes.Equal(p2.PolicyEvalDigest, digest) {
		t.Fatalf("unexpected transitioned proposal: %+v", p2)
	}
	// Preserve digest when passing nil on next transition.
	p3, err := store.TransitionProposal(ctx, p.ProposalID, "aborted", "", nil)
	if err != nil {
		t.Fatalf("TransitionProposal(aborted): %v", err)
	}
	if p3.Status != "aborted" || !bytes.Equal(p3.PolicyEvalDigest, digest) {
		t.Fatalf("expected digest preserved on aborted transition: %+v", p3)
	}
	// Terminal proposal rejects transition back to open.
	_, err = store.TransitionProposal(ctx, p.ProposalID, "open", "", nil)
	mustConstraintCode(t, err, "BRANCH_NOT_OPEN")
}

func TestPG_RetryRingWraparoundAndLimits(t *testing.T) {
	store, ctx, cancel := openProposalTestStore(t)
	defer cancel()

	// Part 1: 16-slot wraparound with >= 18 distinct failures, zero raw 23505, duplicate detection after wraparound,
	// and bundle change allowing retry.
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 8201, Name: "b/ring-wrap", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	p, err := store.CreateProposal(ctx, ProposalRecord{BranchID: 8201, PrincipalID: "agt_ring", PrincipalType: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	pol := []byte("pol-v1")
	for i := 0; i < 18; i++ {
		if i > 0 && i%4 == 0 {
			// Reset validation_failures to exercise pure 16-slot ring wraparound across 18 distinct digests.
			if _, err := store.pool.Exec(ctx, `UPDATE proposals SET validation_failures=0 WHERE proposal_id=$1`, p.ProposalID); err != nil {
				t.Fatal(err)
			}
		}
		delta := []byte(fmt.Sprintf("delta-%02d", i))
		p, err = store.RetryRingStep(ctx, 8201, delta, defaultBundleID, pol, "CONSTRAINT_VIOLATION", false)
		if err != nil {
			t.Fatalf("step %d failed unexpectedly: %v", i, err)
		}
		wantCursor := int16((i + 1) % 16)
		if p.RingCursor != wantCursor {
			t.Fatalf("step %d: got ring_cursor=%d, want %d", i, p.RingCursor, wantCursor)
		}
	}
	var ringCount int
	if err := store.pool.QueryRow(ctx, `SELECT count(*) FROM retry_hash_ring WHERE branch_id=8201`).Scan(&ringCount); err != nil || ringCount != 16 {
		t.Fatalf("expected exactly 16 ring rows after wraparound, got %d (err=%v)", ringCount, err)
	}
	// Repeating step 17 (still in slot 1 after wraparound) MUST return DUPLICATE_FAILED_STATE, never raw 23505.
	_, err = store.RetryRingStep(ctx, 8201, []byte("delta-17"), defaultBundleID, pol, "CONSTRAINT_VIOLATION", false)
	mustConstraintCode(t, err, "DUPLICATE_FAILED_STATE")
	// Repeating step 17 with a new schema bundle MUST succeed.
	if _, err := store.RetryRingStep(ctx, 8201, []byte("delta-17"), "bndl_0000000000000002", pol, "CONSTRAINT_VIOLATION", false); err != nil {
		t.Fatalf("bundle change should allow retry, got: %v", err)
	}
	// Repeating evicted step 0 (overwritten at step 16) MUST succeed.
	if _, err := store.pool.Exec(ctx, `UPDATE proposals SET validation_failures=0 WHERE proposal_id=$1`, p.ProposalID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RetryRingStep(ctx, 8201, []byte("delta-00"), defaultBundleID, pol, "CONSTRAINT_VIOLATION", false); err != nil {
		t.Fatalf("evicted digest should be allowed again, got: %v", err)
	}

	// Part 2: Exact validation limit (5 failures -> expired_retry_limit + RETRY_LIMIT_EXCEEDED).
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 8202, Name: "b/ring-val-limit", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	pv, err := store.CreateProposal(ctx, ProposalRecord{BranchID: 8202, PrincipalID: "agt_ring", PrincipalType: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		if _, err := store.RetryRingStep(ctx, 8202, []byte(fmt.Sprintf("v-%d", i)), defaultBundleID, pol, "CONSTRAINT_VIOLATION", false); err != nil {
			t.Fatalf("validation failure %d should not expire yet: %v", i, err)
		}
	}
	pv, err = store.RetryRingStep(ctx, 8202, []byte("v-5"), defaultBundleID, pol, "CONSTRAINT_VIOLATION", false)
	mustConstraintCode(t, err, "RETRY_LIMIT_EXCEEDED")
	if pv.Status != "expired_retry_limit" || pv.LastErrorCode != "RETRY_LIMIT_EXCEEDED" || pv.ValidationFailures != 5 {
		t.Fatalf("unexpected expired proposal state: %+v", pv)
	}
	// Verify committed persistence.
	pvCheck, ok, err := store.GetProposal(ctx, pv.ProposalID)
	if err != nil || !ok || pvCheck.Status != "expired_retry_limit" {
		t.Fatalf("expired_retry_limit not persisted: ok=%v err=%v rec=%+v", ok, err, pvCheck)
	}
	brV, err := store.GetBranch(ctx, 8202)
	if err != nil || brV.Status != "expired_retry_limit" {
		t.Fatalf("expected branch expired_retry_limit, got %+v (err=%v)", brV, err)
	}

	// Part 3: Exact rebase limit (3 rebase attempts -> expired_retry_limit + RETRY_LIMIT_EXCEEDED).
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 8203, Name: "b/ring-reb-limit", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	pr, err := store.CreateProposal(ctx, ProposalRecord{BranchID: 8203, PrincipalID: "agt_ring", PrincipalType: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := store.RetryRingStep(ctx, 8203, []byte(fmt.Sprintf("r-%d", i)), defaultBundleID, pol, "MERGE_CONFLICT", true); err != nil {
			t.Fatalf("rebase failure %d should not expire yet: %v", i, err)
		}
	}
	pr, err = store.RetryRingStep(ctx, 8203, []byte("r-3"), defaultBundleID, pol, "MERGE_CONFLICT", true)
	mustConstraintCode(t, err, "RETRY_LIMIT_EXCEEDED")
	if pr.Status != "expired_retry_limit" || pr.RebaseAttempts != 3 {
		t.Fatalf("unexpected rebase-expired proposal: %+v", pr)
	}
}

func TestPG_ExternalChecksGateAndStaleTransition(t *testing.T) {
	store, ctx, cancel := openProposalTestStore(t)
	defer cancel()

	kindID := registerProposalTestKind(t, ctx, store, "prop.checks", "Node")
	entID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 8301, Name: "b/ext-check", ParentBranchID: 0}); err != nil {
		t.Fatal(err)
	}
	c1, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        8301,
		CommitPlane:     "intended",
		PrincipalID:     "agt_chk",
		PrincipalType:   "agent",
		CausalRequestID: "chk-1",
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
	p, err := store.CreateProposal(ctx, ProposalRecord{BranchID: 8301, PrincipalID: "agt_chk", PrincipalType: "agent"})
	if err != nil {
		t.Fatal(err)
	}

	// Reject >256 byte summary.
	_, err = store.RecordExternalCheck(ctx, ExternalCheckRecord{
		ProposalID:        p.ProposalID,
		SnapshotID:        c1.SnapshotID,
		ProducerPrincipal: "ci_1",
		Name:              "lint",
		Status:            "pass",
		RequiredForMerge:  true,
		Summary:           strings.Repeat("s", 257),
	})
	mustConstraintCode(t, err, "INVALID_REQUEST")

	// Required pending check blocks merge.
	chkPending, err := store.RecordExternalCheck(ctx, ExternalCheckRecord{
		ProposalID:        p.ProposalID,
		SnapshotID:        c1.SnapshotID,
		ProducerPrincipal: "ci_1",
		Name:              "policy_ci",
		Status:            "pending",
		RequiredForMerge:  true,
		Summary:           "running",
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := store.MergeBranch(ctx, MergeRequest{SourceBranchID: 8301, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "m-pend"})
	if err != nil || res.HTTPStatus != 409 || res.ErrorCode != "EXTERNAL_CHECK_BLOCKED" {
		t.Fatalf("expected 409 EXTERNAL_CHECK_BLOCKED on pending, got res=%+v err=%v", res, err)
	}

	// Required failing check also blocks merge.
	_, err = store.pool.Exec(ctx, `UPDATE external_checks SET status='fail' WHERE check_id=$1`, chkPending.CheckID)
	if err != nil {
		t.Fatal(err)
	}
	res, err = store.MergeBranch(ctx, MergeRequest{SourceBranchID: 8301, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "m-fail"})
	if err != nil || res.HTTPStatus != 409 || res.ErrorCode != "EXTERNAL_CHECK_BLOCKED" {
		t.Fatalf("expected 409 EXTERNAL_CHECK_BLOCKED on fail, got res=%+v err=%v", res, err)
	}

	// Mark check passing at c1, then commit c2 -> auto-marks check stale in DB & read.
	if _, err := store.pool.Exec(ctx, `UPDATE external_checks SET status='pass' WHERE check_id=$1`, chkPending.CheckID); err != nil {
		t.Fatal(err)
	}
	c2, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        8301,
		CommitPlane:     "intended",
		PrincipalID:     "agt_chk",
		PrincipalType:   "agent",
		CausalRequestID: "chk-2",
		Entities: []EntityMutation{{
			Op:       "update",
			KindID:   kindID,
			EntityID: entID,
			Fields:   map[string]any{"mtu": int32(9000)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	checks, err := store.ListExternalChecks(ctx, p.ProposalID)
	if err != nil || len(checks) != 1 || checks[0].Status != "stale" {
		t.Fatalf("expected stale check after branch commit, got %+v (err=%v)", checks, err)
	}
	var dbStatus string
	if err := store.pool.QueryRow(ctx, `SELECT status FROM external_checks WHERE check_id=$1`, chkPending.CheckID).Scan(&dbStatus); err != nil || dbStatus != "stale" {
		t.Fatalf("expected persisted status='stale', got %q (err=%v)", dbStatus, err)
	}
	res, err = store.MergeBranch(ctx, MergeRequest{SourceBranchID: 8301, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "m-stale"})
	if err != nil || res.HTTPStatus != 409 || res.ErrorCode != "EXTERNAL_CHECK_BLOCKED" {
		t.Fatalf("expected 409 EXTERNAL_CHECK_BLOCKED on stale, got res=%+v err=%v", res, err)
	}

	// Replace old required check with passing check at c2 -> merge succeeds and marks proposal merged.
	if _, err := store.pool.Exec(ctx, `UPDATE external_checks SET required_for_merge=false WHERE check_id=$1`, chkPending.CheckID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordExternalCheck(ctx, ExternalCheckRecord{
		ProposalID:        p.ProposalID,
		SnapshotID:        c2.SnapshotID,
		ProducerPrincipal: "ci_1",
		Name:              "policy_ci",
		Status:            "pass",
		RequiredForMerge:  true,
		Summary:           "all checks green",
	}); err != nil {
		t.Fatal(err)
	}
	res, err = store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:   8301,
		TargetBranchID:   0,
		PrincipalID:      "usr_1",
		PrincipalType:    "human",
		CausalRequestID:  "m-ok",
		ProposalID:       p.ProposalID,
		CapabilityID:     "cap_human_merge",
		RationaleRef:     "note://approved",
		PolicyEvalDigest: bytes.Repeat([]byte{0x42}, 32),
	})
	if err != nil || res.HTTPStatus != 200 {
		t.Fatalf("expected 200 merge after passing check, got res=%+v err=%v", res, err)
	}
	pAfter, ok, err := store.GetProposal(ctx, p.ProposalID)
	if err != nil || !ok || pAfter.Status != "merged" {
		t.Fatalf("expected proposal status='merged', got ok=%v err=%v rec=%+v", ok, err, pAfter)
	}
	prov, ok, err := store.GetProvenance(ctx, res.ProvenanceID)
	if err != nil || !ok || prov.CapabilityID != "cap_human_merge" || prov.RationaleRef != "note://approved" || len(prov.PolicyEvalDigest) != 32 {
		t.Fatalf("expected persisted provenance metadata, got ok=%v err=%v prov=%+v", ok, err, prov)
	}
}

func TestPG_PrepareRevert_IntendedOnlySecretRoundTripAndForceRBAC(t *testing.T) {
	store, ctx, cancel := openProposalTestStore(t)
	defer cancel()

	kindID := registerProposalTestKind(t, ctx, store, "prop.revert", "Link")
	entID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	origSecret := "vault://team-alpha/prod/orig-token"
	newSecret := "vault://team-alpha/prod/rotated-token"
	overrideSecret := "vault://team-alpha/prod/override-token"

	// M1: create intended + observed state.
	r1, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "usr_1",
		PrincipalType:   "human",
		CausalRequestID: "rev-m1",
		SecretFields:    map[string][]string{kindID: {"peer_secret_ref"}},
		DirectEntities: []EntityMutation{
			{Op: "create", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"mtu": int32(1500), "admin_state": "active", "peer_secret_ref": origSecret}},
			{Op: "create", KindID: kindID, EntityID: entID, Plane: "observed", Fields: map[string]any{"mtu": int32(1400), "oper_status": "degraded", "peer_secret_ref": "vault://obs/live/val"}},
		},
	})
	if err != nil || r1.HTTPStatus != 200 {
		t.Fatalf("M1 failed: res=%+v err=%v", r1, err)
	}

	// M2: update intended secret_ref + mtu AND observed oper_status concurrently.
	r2, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "agt_1",
		PrincipalType:   "system",
		CausalRequestID: "rev-m2",
		SecretFields:    map[string][]string{kindID: {"peer_secret_ref"}},
		DirectEntities: []EntityMutation{
			{Op: "update", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"mtu": int32(9000), "peer_secret_ref": newSecret}},
			{Op: "update", KindID: kindID, EntityID: entID, Plane: "observed", Fields: map[string]any{"oper_status": "up"}},
		},
	})
	if err != nil || r2.HTTPStatus != 200 {
		t.Fatalf("M2 failed: res=%+v err=%v", r2, err)
	}

	// Verify provenance_deltas captured intended ONLY and never leaked into diff_summary/outbox_events.
	var diffSummaryRaw, outboxRaw, deltaRaw string
	if err := store.pool.QueryRow(ctx, `SELECT diff_summary::text FROM provenance_records WHERE provenance_id=$1`, r2.ProvenanceID).Scan(&diffSummaryRaw); err != nil {
		t.Fatal(err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT payload_json::text FROM outbox_events WHERE branch_id=0 AND snapshot_seq=$1`, r2.SnapshotSeq).Scan(&outboxRaw); err != nil {
		t.Fatal(err)
	}
	if err := store.pool.QueryRow(ctx, `SELECT pre_post_cells::text FROM provenance_deltas WHERE provenance_id=$1`, r2.ProvenanceID).Scan(&deltaRaw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(diffSummaryRaw, newSecret) || strings.Contains(outboxRaw, newSecret) || strings.Contains(diffSummaryRaw, "team-alpha") {
		t.Fatalf("secret leaked into diff_summary/outbox: diff=%s outbox=%s", diffSummaryRaw, outboxRaw)
	}
	if strings.Contains(deltaRaw, "oper_status") || !strings.Contains(deltaRaw, origSecret) || !strings.Contains(deltaRaw, newSecret) {
		t.Fatalf("unexpected provenance_deltas content: %s", deltaRaw)
	}

	// Agent / reconciler with HasRevertForceCap MUST fail closed with FIELD_OWNER_VIOLATION.
	for _, pt := range []string{"agent", "reconciler"} {
		_, err := store.PrepareRevert(ctx, RevertRequest{
			TargetProvenanceID: r2.ProvenanceID,
			PrincipalID:        "agt_force",
			PrincipalType:      pt,
			HasRevertForceCap:  true,
		})
		mustConstraintCode(t, err, "FIELD_OWNER_VIOLATION")
	}

	// Clean revert of M2 onto a new branch restores unmasked secret_ref + mtu without touching observed.
	revClean, err := store.PrepareRevert(ctx, RevertRequest{
		TargetProvenanceID: r2.ProvenanceID,
		PrincipalID:        "agt_rev",
		PrincipalType:      "agent",
		RationaleRef:       "note://rollback-m2",
	})
	if err != nil {
		t.Fatalf("PrepareRevert(clean): %v", err)
	}
	if revClean.BranchID <= 0 || revClean.InvertedEntities != 1 || revClean.Forced {
		t.Fatalf("unexpected clean revert result: %+v", revClean)
	}
	view, found, err := store.ReadEntity(ctx, revClean.BranchID, revClean.SnapshotSeq, kindID, entID)
	if err != nil || !found {
		t.Fatalf("ReadEntity(revert branch): found=%v err=%v", found, err)
	}
	if got := view.Intended["peer_secret_ref"]; got != origSecret {
		t.Fatalf("expected unmasked orig secret restored, got %#v", got)
	}
	if got := view.Intended["mtu"]; got != int32(1500) {
		t.Fatalf("expected mtu=1500 restored, got %#v", got)
	}
	// Observed plane must remain completely untouched ("up").
	if got := view.Observed["oper_status"]; got != "up" {
		t.Fatalf("expected observed oper_status='up' untouched, got %#v", got)
	}
	revProv, ok, err := store.GetProvenance(ctx, revClean.ProvenanceID)
	if err != nil || !ok || revProv.RevertsProvenanceID != r2.ProvenanceID {
		t.Fatalf("expected reverts_provenance_id=%s, got ok=%v err=%v prov=%+v", r2.ProvenanceID, ok, err, revProv)
	}
	var revSummary string
	if err := store.pool.QueryRow(ctx, `SELECT diff_summary::text FROM provenance_records WHERE provenance_id=$1`, revClean.ProvenanceID).Scan(&revSummary); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(revSummary, origSecret) || strings.Contains(revSummary, "team-alpha") {
		t.Fatalf("unmasked secret leaked into revert diff_summary: %s", revSummary)
	}

	// M3: overwrite peer_secret_ref on main -> normal revert MUST fail with REVERT_CONFLICT and masked witness.
	r3, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "usr_2",
		PrincipalType:   "human",
		CausalRequestID: "rev-m3",
		SecretFields:    map[string][]string{kindID: {"peer_secret_ref"}},
		DirectEntities: []EntityMutation{
			{Op: "update", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"peer_secret_ref": overrideSecret}},
		},
	})
	if err != nil || r3.HTTPStatus != 200 {
		t.Fatalf("M3 failed: res=%+v err=%v", r3, err)
	}
	confRes, err := store.PrepareRevert(ctx, RevertRequest{
		TargetProvenanceID: r2.ProvenanceID,
		PrincipalID:        "agt_rev",
		PrincipalType:      "agent",
	})
	mustConstraintCode(t, err, "REVERT_CONFLICT")
	if len(confRes.Conflicts) == 0 {
		t.Fatalf("expected conflict witnesses on REVERT_CONFLICT")
	}
	witnessText := fmt.Sprintf("%+v", confRes.Conflicts)
	if strings.Contains(witnessText, newSecret) || strings.Contains(witnessText, overrideSecret) || strings.Contains(witnessText, "team-alpha") {
		t.Fatalf("raw secret leaked into REVERT_CONFLICT witness: %s", witnessText)
	}

	// Human with HasRevertForceCap succeeds and stages forced inverse restoring origSecret.
	revForced, err := store.PrepareRevert(ctx, RevertRequest{
		TargetProvenanceID: r2.ProvenanceID,
		BranchName:         "b/revert-forced-m2",
		PrincipalID:        "usr_admin",
		PrincipalType:      "human",
		HasRevertForceCap:  true,
		RationaleRef:       "note://break-glass",
	})
	if err != nil {
		t.Fatalf("forced human PrepareRevert failed: %v", err)
	}
	if !revForced.Forced || revForced.InvertedEntities != 1 {
		t.Fatalf("expected Forced=true, got %+v", revForced)
	}
	fv, found, err := store.ReadEntity(ctx, revForced.BranchID, revForced.SnapshotSeq, kindID, entID)
	if err != nil || !found || fv.Intended["peer_secret_ref"] != origSecret {
		t.Fatalf("expected forced revert to restore origSecret, found=%v err=%v intended=%+v", found, err, fv.Intended)
	}
}

func TestPG_PrepareRevert_CustomSecretFieldsAndABADeleteRecreate(t *testing.T) {
	store, ctx, cancel := openProposalTestStore(t)
	defer cancel()

	kindID := registerProposalTestKind(t, ctx, store, "prop.aba", "Link")
	entID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	secretFields := map[string][]string{kindID: {"admin_state"}}
	secretOrig := "sops://team-a/orig"
	secretNew := "sops://team-b/new"
	secretOverride := "sops://team-c/override"

	// Negative check: plaintext write to a SecretField MUST fail with CONSTRAINT_VIOLATION (domain_range).
	plainRes, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba-plain-reject",
		SecretFields:   secretFields,
		DirectEntities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"mtu": int32(1500), "admin_state": "custom-secret-orig-8899"}}},
	})
	if err != nil || plainRes.HTTPStatus != 422 || plainRes.ErrorCode != "CONSTRAINT_VIOLATION" {
		t.Fatalf("expected 422 CONSTRAINT_VIOLATION on plaintext secret_ref, got res=%+v err=%v", plainRes, err)
	}
	plainDR, err := store.DryRunMerge(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba-plain-dryrun",
		SecretFields:   secretFields,
		DirectEntities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"mtu": int32(1500), "admin_state": "custom-secret-orig-8899"}}},
	})
	if err != nil || plainDR.HTTPStatus != 422 || plainDR.ErrorCode != "CONSTRAINT_VIOLATION" {
		t.Fatalf("expected DryRunMerge 422 CONSTRAINT_VIOLATION on plaintext secret_ref, got res=%+v err=%v", plainDR, err)
	}
	if err := validateEntityFieldRules(EntityMutation{Op: "create", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"admin_state": "custom-secret-orig-8899"}}, nil, KindTableRecord{KindID: kindID}, secretFields); err == nil {
		t.Fatal("expected validateEntityFieldRules to reject plaintext secret_ref")
	} else {
		var ce *ConstraintError
		if !errors.As(err, &ce) || ce.Code != "CONSTRAINT_VIOLATION" || ce.ConstraintKind != "domain_range" {
			t.Fatalf("expected CONSTRAINT_VIOLATION/domain_range, got %v", err)
		}
	}

	// Part 1: SecretFields URIs masked in REVERT_CONFLICT witnesses and revert diff_summary.
	m1, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba-m1",
		SecretFields:   secretFields,
		DirectEntities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"mtu": int32(1500), "admin_state": secretOrig}}},
	})
	if err != nil || m1.HTTPStatus != 200 {
		t.Fatalf("M1 failed: res=%+v err=%v", m1, err)
	}
	m2, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba-m2",
		SecretFields:   secretFields,
		DirectEntities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"mtu": int32(9000), "admin_state": secretNew}}},
	})
	if err != nil || m2.HTTPStatus != 200 {
		t.Fatalf("M2 failed: res=%+v err=%v", m2, err)
	}
	m3, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba-m3",
		SecretFields:   secretFields,
		DirectEntities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: entID, Plane: "intended", Fields: map[string]any{"admin_state": secretOverride}}},
	})
	if err != nil || m3.HTTPStatus != 200 {
		t.Fatalf("M3 failed: res=%+v err=%v", m3, err)
	}
	confRes, err := store.PrepareRevert(ctx, RevertRequest{
		TargetProvenanceID: m2.ProvenanceID,
		PrincipalID:        "agt_rev",
		PrincipalType:      "agent",
		SecretFields:       secretFields,
	})
	mustConstraintCode(t, err, "REVERT_CONFLICT")
	if len(confRes.Conflicts) == 0 {
		t.Fatal("expected conflict witnesses")
	}
	witnessDump := fmt.Sprintf("%+v", confRes.Conflicts)
	if strings.Contains(witnessDump, secretNew) || strings.Contains(witnessDump, secretOverride) {
		t.Fatalf("custom non-URI SecretField leaked in REVERT_CONFLICT witness: %s", witnessDump)
	}
	foundMasked := false
	for _, c := range confRes.Conflicts {
		if c.Field == "admin_state" {
			foundMasked = true
			if c.BaseValue != RedactSecretRef(secretNew) || c.TargetValue != RedactSecretRef(secretOverride) {
				t.Fatalf("unexpected masked values: base=%v target=%v", c.BaseValue, c.TargetValue)
			}
		}
	}
	if !foundMasked {
		t.Fatalf("expected conflict on admin_state, got %+v", confRes.Conflicts)
	}

	// Part 2: ABA delete -> recreate with identical field values MUST conflict on PrepareRevert(m2).
	abaID, err := newUUIDv7String()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba2-c1",
		DirectEntities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: abaID, Plane: "intended", Fields: map[string]any{"mtu": int32(1500), "admin_state": "active"}}},
	}); err != nil {
		t.Fatal(err)
	}
	abaM2, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba2-u2",
		DirectEntities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: abaID, Plane: "intended", Fields: map[string]any{"mtu": int32(9000)}}},
	})
	if err != nil || abaM2.HTTPStatus != 200 {
		t.Fatalf("abaM2 failed: res=%+v err=%v", abaM2, err)
	}
	if _, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba2-d3",
		DirectEntities: []EntityMutation{{Op: "delete", KindID: kindID, EntityID: abaID, Plane: "intended"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "aba2-r4",
		DirectEntities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: abaID, Plane: "intended", Fields: map[string]any{"mtu": int32(9000), "admin_state": "active"}}},
	}); err != nil {
		t.Fatal(err)
	}
	abaConf, err := store.PrepareRevert(ctx, RevertRequest{
		TargetProvenanceID: abaM2.ProvenanceID,
		PrincipalID:        "agt_rev",
		PrincipalType:      "agent",
		SecretFields:       secretFields,
	})
	mustConstraintCode(t, err, "REVERT_CONFLICT")
	if len(abaConf.Conflicts) == 0 {
		t.Fatal("expected ABA delete->recreate conflict witness")
	}
	// Human with revert:force can override ABA conflict and mask custom SecretFields in provenance diff_summary.
	abaForced, err := store.PrepareRevert(ctx, RevertRequest{
		TargetProvenanceID: m2.ProvenanceID,
		BranchName:         "b/revert-custom-secret",
		PrincipalID:        "usr_admin",
		PrincipalType:      "human",
		HasRevertForceCap:  true,
		SecretFields:       secretFields,
	})
	if err != nil {
		t.Fatalf("forced revert with SecretFields failed: %v", err)
	}
	var revSummary string
	if err := store.pool.QueryRow(ctx, `SELECT diff_summary::text FROM provenance_records WHERE provenance_id=$1`, abaForced.ProvenanceID).Scan(&revSummary); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(revSummary, secretOrig) {
		t.Fatalf("custom SecretField leaked into revert diff_summary: %s", revSummary)
	}
}

func TestPG_DryRunMerge_ConcurrencyCapNoBranchLockAndRollback(t *testing.T) {
	store, ctx, cancel := openProposalTestStore(t)
	defer cancel()

	kindID := registerProposalTestKind(t, ctx, store, "prop.dryrun", "Slot")
	var bID int64
	if err := store.pool.QueryRow(ctx, `INSERT INTO constraint_bindings (pack_id,target_kind,constraint_id,primitive,plane,scope_fields,target_fields,definition_digest,schema_bundle_id) VALUES ('prop.dryrun',$1,'no_overlap','range_non_overlap','intended','{}','{mtu}','dryrun-d1',$2) RETURNING binding_id`, kindID, defaultBundleID).Scan(&bID); err != nil {
		t.Fatal(err)
	}
	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	e3, _ := newUUIDv7String()

	// Commit baseline range [100, 200) on main.
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID:        0,
		CommitPlane:     "intended",
		PrincipalID:     "usr_1",
		PrincipalType:   "human",
		CausalRequestID: "dr-seed",
		Entities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: e1,
			Fields:   map[string]any{"mtu": int32(1500), "admin_state": "active"},
			Slots:    []SlotWrite{{BindingID: bID, Primitive: "range_non_overlap", RangeKind: "int4range", RangeLiteral: "[100,200)"}},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify 12 concurrent dry-runs against cap 8 return DRY_RUN_BUSY non-blockingly when semaphore is saturated.
	for i := 0; i < 8; i++ {
		store.dryRunSem <- struct{}{}
	}
	busyCh := make(chan MergeResult, 12)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := store.DryRunMerge(ctx, MergeRequest{SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "agt_1", PrincipalType: "system"})
			if err != nil {
				t.Errorf("unexpected error when saturated: %v", err)
			}
			busyCh <- res
		}()
	}
	wg.Wait()
	close(busyCh)
	for i := 0; i < 8; i++ {
		<-store.dryRunSem
	}
	busyCount := 0
	for res := range busyCh {
		if res.HTTPStatus == 429 && res.ErrorCode == "DRY_RUN_BUSY" {
			busyCount++
		}
	}
	if busyCount != 12 {
		t.Fatalf("expected all 12 calls to fail fast with 429 DRY_RUN_BUSY, got %d", busyCount)
	}

	// Verify DryRunMerge does NOT block while another tx holds branches FOR UPDATE, AND rolls back 23P01 cleanly.
	lockTx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lockTx.Rollback(context.WithoutCancel(ctx)) }()
	var lockedID int64
	if err := lockTx.QueryRow(ctx, `SELECT branch_id FROM branches WHERE branch_id=0 FOR UPDATE`).Scan(&lockedID); err != nil {
		t.Fatal(err)
	}

	done := make(chan MergeResult, 1)
	errCh := make(chan error, 1)
	go func() {
		res, dErr := store.DryRunMerge(ctx, MergeRequest{
			SourceBranchID:  0,
			TargetBranchID:  0,
			PrincipalID:     "agt_1",
			PrincipalType:   "system",
			CausalRequestID: "dr-overlap",
			DirectEntities: []EntityMutation{{
				Op:       "create",
				KindID:   kindID,
				EntityID: e2,
				Plane:    "intended",
				Fields:   map[string]any{"mtu": int32(1500), "admin_state": "active"},
				Slots:    []SlotWrite{{BindingID: bID, Primitive: "range_non_overlap", RangeKind: "int4range", RangeLiteral: "[150,250)"}},
			}},
		})
		done <- res
		errCh <- dErr
	}()
	select {
	case res := <-done:
		if dErr := <-errCh; dErr != nil {
			t.Fatalf("DryRunMerge overlap error: %v", dErr)
		}
		if res.HTTPStatus != 422 || res.ErrorCode != "CONSTRAINT_VIOLATION" {
			t.Fatalf("expected 422 CONSTRAINT_VIOLATION on 23P01 overlap, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("DryRunMerge blocked while branches FOR UPDATE was held")
	}

	// Non-overlapping dry-run while branches FOR UPDATE is held must return 200 and STILL leave main unchanged.
	beforeMain, err := store.GetBranch(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	okRes, err := store.DryRunMerge(ctx, MergeRequest{
		SourceBranchID:  0,
		TargetBranchID:  0,
		PrincipalID:     "agt_1",
		PrincipalType:   "system",
		CausalRequestID: "dr-valid",
		DirectEntities: []EntityMutation{{
			Op:       "create",
			KindID:   kindID,
			EntityID: e3,
			Plane:    "intended",
			Fields:   map[string]any{"mtu": int32(9000), "admin_state": "active"},
			Slots:    []SlotWrite{{BindingID: bID, Primitive: "range_non_overlap", RangeKind: "int4range", RangeLiteral: "[300,400)"}},
		}},
	})
	if err != nil || okRes.HTTPStatus != 200 {
		t.Fatalf("expected 200 valid DryRunMerge, got res=%+v err=%v", okRes, err)
	}
	if err := lockTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	afterMain, err := store.GetBranch(ctx, 0)
	if err != nil || afterMain.LastSnapshotSeq != beforeMain.LastSnapshotSeq {
		t.Fatalf("DryRunMerge mutated main snapshot seq: before=%d after=%d err=%v", beforeMain.LastSnapshotSeq, afterMain.LastSnapshotSeq, err)
	}
	if _, found, err := store.ReadEntity(ctx, 0, afterMain.LastSnapshotSeq, kindID, e3); err != nil || found {
		t.Fatalf("DryRunMerge persisted entity e3: found=%v err=%v", found, err)
	}
}

func TestPG_DryRunMerge_ConcurrentReversedOrderNoDeadlock_AndRelationRevert(t *testing.T) {
	store, ctx, cancel := openProposalTestStore(t)
	defer cancel()

	kindID := registerProposalTestKind(t, ctx, store, "prop.s4f1", "Node")
	eA, _ := newUUIDv7String()
	eB, _ := newUUIDv7String()
	relID, _ := newUUIDv7String()

	// Seed A, B, and intended non-DAG relation A->B via MergeBranch so provenance_deltas captures it.
	if _, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "s4f1-seed",
		DirectEntities: []EntityMutation{
			{Op: "create", KindID: kindID, EntityID: eA, Plane: "intended", Fields: map[string]any{"mtu": int32(1500), "admin_state": "active"}},
			{Op: "create", KindID: kindID, EntityID: eB, Plane: "intended", Fields: map[string]any{"mtu": int32(1500), "admin_state": "active"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	relCreate, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "s4f1-rel-create",
		DirectRelations: []RelationEdge{{Op: "create", RelationID: relID, RelationKind: "links_to", Plane: "intended", SrcID: eA, DstID: eB, Attrs: map[string]any{"note": "v1"}}},
	})
	if err != nil || relCreate.HTTPStatus != 200 {
		t.Fatalf("relCreate failed: res=%+v err=%v", relCreate, err)
	}
	relUpdate, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human", CausalRequestID: "s4f1-rel-upd",
		DirectRelations: []RelationEdge{{Op: "update", RelationID: relID, RelationKind: "links_to", Plane: "intended", SrcID: eA, DstID: eB, Attrs: map[string]any{"note": "v2"}}},
	})
	if err != nil || relUpdate.HTTPStatus != 200 {
		t.Fatalf("relUpdate failed: res=%+v err=%v", relUpdate, err)
	}
	// PrepareRevert on relation update restores attrs.note = "v1" on the staged revert branch.
	revUpd, err := store.PrepareRevert(ctx, RevertRequest{TargetProvenanceID: relUpdate.ProvenanceID, PrincipalID: "usr_1", PrincipalType: "human"})
	if err != nil {
		t.Fatalf("PrepareRevert(relUpdate): %v", err)
	}
	nb, err := store.QueryNeighborhood(ctx, NeighborhoodQuery{BranchID: revUpd.BranchID, SnapshotSeq: revUpd.SnapshotSeq, SeedIDs: []string{eA}, MaxHops: 1})
	if err != nil || len(nb.Relations) != 1 || nb.Relations[0].Attrs["note"] != "v1" {
		t.Fatalf("expected reverted relation note='v1', got %+v err=%v", nb.Relations, err)
	}

	// Concurrent reversed-order DryRunMerge calls must hit 0 unhandled 40P01 deadlocks.
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ents := []EntityMutation{
				{Op: "update", KindID: kindID, EntityID: eA, Plane: "intended", Fields: map[string]any{"mtu": int32(2000 + idx)}},
				{Op: "update", KindID: kindID, EntityID: eB, Plane: "intended", Fields: map[string]any{"mtu": int32(3000 + idx)}},
			}
			if idx%2 == 1 {
				ents[0], ents[1] = ents[1], ents[0]
			}
			res, dErr := store.DryRunMerge(ctx, MergeRequest{
				SourceBranchID: 0, TargetBranchID: 0, PrincipalID: "usr_1", PrincipalType: "human",
				CausalRequestID: fmt.Sprintf("dr-rev-%d", idx),
				DirectEntities:  ents,
			})
			if dErr != nil {
				errCh <- fmt.Errorf("goroutine %d unhandled error: %w", idx, dErr)
				return
			}
			if res.HTTPStatus != 200 && res.HTTPStatus != 429 && res.HTTPStatus != 503 {
				errCh <- fmt.Errorf("goroutine %d unexpected status: %+v", idx, res)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Error(e)
	}
}
