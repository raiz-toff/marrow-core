package kernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestPG_AuditBootstrapTablesAndColumns(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Second Bootstrap verifies idempotency of all new tables and ALTER TABLE statements.
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("second Bootstrap failed: %v", err)
	}

	for _, tbl := range []string{"auth_principals", "auth_credentials", "security_audit_log", "principal_ui_prefs"} {
		var exists bool
		if err := store.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname=current_schema() AND tablename=$1)`, tbl).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", tbl, err)
		}
		if !exists {
			t.Fatalf("expected table %q to exist", tbl)
		}
	}

	cols := []struct{ table, col string }{
		{"namespaces", "description"},
		{"namespaces", "enforce_4eyes_on_admins"},
		{"namespaces", "archived_at"},
		{"provenance_records", "actor_id"},
		{"provenance_records", "prev_provenance_hash"},
		{"provenance_records", "entry_hash"},
	}
	for _, tc := range cols {
		var exists bool
		if err := store.pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema=current_schema() AND table_name=$1 AND column_name=$2
			)`, tc.table, tc.col).Scan(&exists); err != nil {
			t.Fatalf("check column %s.%s: %v", tc.table, tc.col, err)
		}
		if !exists {
			t.Fatalf("expected column %s.%s to exist", tc.table, tc.col)
		}
	}
}

func TestPG_SecurityAuditConcurrentNoBranchLockAndTamper(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Hold branches(0) FOR UPDATE in a separate transaction to prove zero lock contention.
	lockTx, err := store.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin lock tx: %v", err)
	}
	defer func() { _ = lockTx.Rollback(context.WithoutCancel(ctx)) }()
	var lockedID int64
	if err := lockTx.QueryRow(ctx, `SELECT branch_id FROM branches WHERE branch_id=0 FOR UPDATE`).Scan(&lockedID); err != nil {
		t.Fatalf("lock main branch: %v", err)
	}

	const n = 20
	results := make([]SecurityAuditRecord, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			aCtx, aCancel := context.WithTimeout(WithActorID(ctx, fmt.Sprintf("agt_00000000-0000-7000-8000-%012d", idx)), 5*time.Second)
			defer aCancel()
			results[idx], errs[idx] = store.AppendSecurityAudit(aCtx, SecurityAuditEntry{
				EventKind:   "auth.token_verified",
				PrincipalID: fmt.Sprintf("usr_%02d", idx),
				NamespaceID: defaultNamespaceID,
				Outcome:     "allow",
				ReasonCode:  "OK",
				Detail:      map[string]any{"idx": idx, "nested": map[string]any{"b": 2, "a": 1.5}},
			})
		}(i)
	}
	wg.Wait()
	_ = lockTx.Rollback(ctx)

	seenSeq := make(map[int64]SecurityAuditRecord, n)
	for i, err := range errs {
		if err != nil {
			t.Fatalf("append %d failed while branch 0 locked: %v", i, err)
		}
		if results[i].AuditID == "" || len(results[i].EntryHash) != 32 || len(results[i].PrevHash) != 32 {
			t.Fatalf("invalid audit record %d: %+v", i, results[i])
		}
		if _, dup := seenSeq[results[i].AuditSeq]; dup {
			t.Fatalf("duplicate audit_seq %d", results[i].AuditSeq)
		}
		seenSeq[results[i].AuditSeq] = results[i]
	}
	for seq := int64(1); seq <= n; seq++ {
		rec, ok := seenSeq[seq]
		if !ok {
			t.Fatalf("missing audit_seq %d", seq)
		}
		if seq == 1 && !bytes.Equal(rec.PrevHash, zeroHash32()) {
			t.Fatalf("expected genesis prev_hash to be 32 zero bytes")
		}
		if seq > 1 && !bytes.Equal(rec.PrevHash, seenSeq[seq-1].EntryHash) {
			t.Fatalf("broken link between seq %d and %d", seq-1, seq)
		}
	}

	report, err := store.VerifyAuditChains(ctx, nil)
	if err != nil {
		t.Fatalf("VerifyAuditChains: %v", err)
	}
	if !report.Valid || report.SecurityChecked != n {
		t.Fatalf("expected valid security chain of %d rows, got %+v", n, report)
	}

	// Mutate row 10 in SQL and confirm tamper witness pinpoints exact seq and audit_id.
	target := seenSeq[10]
	if _, err := store.pool.Exec(ctx, `UPDATE security_audit_log SET outcome='deny' WHERE audit_seq=10`); err != nil {
		t.Fatalf("tamper audit row: %v", err)
	}
	tampered, err := store.VerifyAuditChains(ctx, nil)
	if err != nil {
		t.Fatalf("VerifyAuditChains after tamper: %v", err)
	}
	if tampered.Valid || tampered.BrokenSecuritySeq == nil || *tampered.BrokenSecuritySeq != 10 || tampered.BrokenSecurityAuditID != target.AuditID {
		t.Fatalf("unexpected tamper report: %+v (want seq=10 id=%s)", tampered, target.AuditID)
	}
}

func TestPG_ProvenanceChainsPerBranchActorIDAndTamper(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	const kindID = "audit_pack.item"
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		KindID: kindID, PackID: "audit_pack", KindName: "item", StorageEpoch: 1, SchemaBundleID: defaultBundleID,
		SpecTable:   "kind_audit_item_e1_spec",
		ObsTable:    "kind_audit_item_e1_obs",
		SpecColumns: []ColumnDef{{Name: "code", SQLType: "text"}, {Name: "rank", SQLType: "integer"}},
		ObsColumns:  []ColumnDef{{Name: "code", SQLType: "text"}},
	}); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}

	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	e3, _ := newUUIDv7String()
	actorA := "agt_01950000-0000-7000-8000-0000000000aa"
	actorB := "ext_ui-plugin-1"

	r0a, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_human", ActorID: actorA, PrincipalType: "human", CausalRequestID: "req-1",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"code": "a1", "rank": 1}}},
	})
	if err != nil {
		t.Fatalf("commit main 1: %v", err)
	}
	r0b, err := store.CommitMutation(WithActorID(ctx, actorB), MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_human", PrincipalType: "human", CausalRequestID: "req-2",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e2, Plane: "intended", Fields: map[string]any{"code": "a2", "rank": 2}}},
	})
	if err != nil {
		t.Fatalf("commit main 2: %v", err)
	}

	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 1, Name: "b/audit-1", ParentBranchID: 0}); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	r1a, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 0, TargetBranchID: 1, PrincipalID: "usr_human", ActorID: actorA, PrincipalType: "human", CausalRequestID: "req-3",
		DirectEntities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: e3, Plane: "intended", Fields: map[string]any{"code": "b1", "rank": 3}}},
	})
	if err != nil || r1a.HTTPStatus != 200 {
		t.Fatalf("direct merge branch 1: res=%+v err=%v", r1a, err)
	}

	// Verify ActorID persistence and NULL storage for empty ActorID.
	r0c, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "usr_human", PrincipalType: "human", CausalRequestID: "req-4",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: e1, Plane: "intended", Fields: map[string]any{"code": "a1-v2", "rank": 10}}},
	})
	if err != nil {
		t.Fatalf("commit main 3: %v", err)
	}
	p0a, ok, err := store.GetProvenance(ctx, r0a.ProvenanceID)
	if err != nil || !ok || p0a.ActorID != actorA || !bytes.Equal(p0a.PrevProvenanceHash, zeroHash32()) || len(p0a.EntryHash) != 32 {
		t.Fatalf("unexpected p0a: ok=%v err=%v rec=%+v", ok, err, p0a)
	}
	p0b, ok, err := store.GetProvenance(ctx, r0b.ProvenanceID)
	if err != nil || !ok || p0b.ActorID != actorB || !bytes.Equal(p0b.PrevProvenanceHash, p0a.EntryHash) {
		t.Fatalf("unexpected p0b: ok=%v err=%v rec=%+v", ok, err, p0b)
	}
	p0c, ok, err := store.GetProvenance(ctx, r0c.ProvenanceID)
	if err != nil || !ok || p0c.ActorID != "" || !bytes.Equal(p0c.PrevProvenanceHash, p0b.EntryHash) {
		t.Fatalf("unexpected p0c: ok=%v err=%v rec=%+v", ok, err, p0c)
	}
	var actorIsNull bool
	if err := store.pool.QueryRow(ctx, `SELECT actor_id IS NULL FROM provenance_records WHERE provenance_id=$1`, r0c.ProvenanceID).Scan(&actorIsNull); err != nil || !actorIsNull {
		t.Fatalf("expected empty ActorID stored as SQL NULL, isNull=%v err=%v", actorIsNull, err)
	}

	b0, b1 := int64(0), int64(1)
	if rep, err := store.VerifyAuditChains(ctx, nil); err != nil || !rep.Valid || rep.ProvenanceChecked != 4 {
		t.Fatalf("expected all 4 provenance rows valid, rep=%+v err=%v", rep, err)
	}

	// Tamper branch 1 provenance row and confirm branch 0 stays valid while branch 1 fails.
	if _, err := store.pool.Exec(ctx, `UPDATE provenance_records SET diff_summary = '{"tampered":true}'::jsonb WHERE provenance_id=$1`, r1a.ProvenanceID); err != nil {
		t.Fatalf("tamper provenance row: %v", err)
	}
	if rep0, err := store.VerifyAuditChains(ctx, &b0); err != nil || !rep0.Valid || rep0.ProvenanceChecked != 3 {
		t.Fatalf("expected branch 0 still valid, rep=%+v err=%v", rep0, err)
	}
	rep1, err := store.VerifyAuditChains(ctx, &b1)
	if err != nil || rep1.Valid || rep1.BrokenBranchID == nil || *rep1.BrokenBranchID != 1 || rep1.BrokenProvenanceID != r1a.ProvenanceID {
		t.Fatalf("expected branch 1 tamper witness %s, got rep=%+v err=%v", r1a.ProvenanceID, rep1, err)
	}
}

func TestPG_AuthPrincipalGDPRAndRevocation(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const pid = "usr_01950000-0000-7000-8000-000000000099"
	if err := store.UpsertAuthPrincipal(ctx, AuthPrincipalRecord{
		PrincipalID:   pid,
		PrincipalType: "human",
		ExternalSub:   "oidc|alice-123",
		DisplayName:   "Alice Example",
		Email:         "alice@example.com",
	}); err != nil {
		t.Fatalf("UpsertAuthPrincipal: %v", err)
	}
	if _, err := store.AppendSecurityAudit(ctx, SecurityAuditEntry{
		EventKind: "auth.login", PrincipalID: pid, Outcome: "allow",
	}); err != nil {
		t.Fatalf("AppendSecurityAudit: %v", err)
	}

	if err := store.EraseAuthPrincipalPII(ctx, pid); err != nil {
		t.Fatalf("EraseAuthPrincipalPII: %v", err)
	}
	var emailPtr, subPtr *string
	var displayName string
	var erasedAt *time.Time
	if err := store.pool.QueryRow(ctx, `
		SELECT email, external_sub, display_name, erased_at
		FROM auth_principals WHERE principal_id=$1`, pid).Scan(&emailPtr, &subPtr, &displayName, &erasedAt); err != nil {
		t.Fatalf("read erased principal: %v", err)
	}
	if emailPtr != nil || subPtr != nil || displayName != "[erased]" || erasedAt == nil {
		t.Fatalf("unexpected erased row: email=%v sub=%v display=%q erased_at=%v", emailPtr, subPtr, displayName, erasedAt)
	}
	if rep, err := store.VerifyAuditChains(ctx, nil); err != nil || !rep.Valid || rep.SecurityChecked != 1 {
		t.Fatalf("expected audit chain valid after GDPR erasure, rep=%+v err=%v", rep, err)
	}
	if err := store.EraseAuthPrincipalPII(ctx, "usr_missing"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected ErrNoRows for missing principal, got %v", err)
	}

	// Revocation watermark is monotonic and clears cleanly.
	t1 := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	if err := store.RevokePrincipal(ctx, pid, t1); err != nil {
		t.Fatalf("RevokePrincipal t1: %v", err)
	}
	if err := store.RevokePrincipal(ctx, pid, t1.Add(-5*time.Minute)); err != nil {
		t.Fatalf("RevokePrincipal older: %v", err)
	}
	revoked, err := store.IsPrincipalRevoked(ctx, pid, t1.Add(-time.Second))
	if err != nil || !revoked {
		t.Fatalf("expected revoked=true before watermark, got %v err=%v", revoked, err)
	}
	notRevoked, err := store.IsPrincipalRevoked(ctx, pid, t1.Add(time.Second))
	if err != nil || notRevoked {
		t.Fatalf("expected revoked=false after watermark, got %v err=%v", notRevoked, err)
	}
	if err := store.ClearPrincipalRevocation(ctx, pid); err != nil {
		t.Fatalf("ClearPrincipalRevocation: %v", err)
	}
	afterClear, err := store.IsPrincipalRevoked(ctx, pid, t1.Add(-time.Hour))
	if err != nil || afterClear {
		t.Fatalf("expected revoked=false after clear, got %v err=%v", afterClear, err)
	}
}
