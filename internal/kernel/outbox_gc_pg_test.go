package kernel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func openOutboxTestStore(t *testing.T) (*PGStore, TempSchema, string) {
	t.Helper()
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx := context.Background()
	store, ts, err := OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	t.Cleanup(func() {
		store.Close()
		_ = DropTempSchema(context.Background(), ts)
	})
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}
	qSchema, err := QuoteIdentifier(ts.Name)
	if err != nil {
		t.Fatalf("QuoteIdentifier: %v", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	q := u.Query()
	q.Set("search_path", qSchema+",public")
	u.RawQuery = q.Encode()
	return store, ts, u.String()
}

func seedOutboxTestKind(t *testing.T, ctx context.Context, store *PGStore) string {
	t.Helper()
	plan := KindDDLPlan{
		PackID:         "test_pack",
		KindName:       "item",
		KindID:         "test_pack.item",
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecTable:      "spec_test_item_e1",
		ObsTable:       "obs_test_item_e1",
		SpecColumns:    []ColumnDef{{Name: "code", SQLType: "text"}, {Name: "note", SQLType: "text"}},
		ObsColumns:     []ColumnDef{{Name: "state", SQLType: "text"}},
	}
	if err := store.ApplyKindDDL(ctx, plan); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}
	return plan.KindID
}

func TestOutbox_CursorDecodeInvalidOffline(t *testing.T) {
	badInputs := []string{
		"!!!not-base64!!!",
		base64.RawURLEncoding.EncodeToString([]byte(`{bad json`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"restore_epoch":"e1","partition_date":"not-a-date","branch_id":0,"snapshot_seq":1,"event_idx":0,"outbox_seq":1}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"restore_epoch":"e1","partition_date":"2026-12-24","branch_id":2,"snapshot_seq":1,"event_idx":0,"outbox_seq":1}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"restore_epoch":"","partition_date":"2026-12-24","branch_id":0,"snapshot_seq":1,"event_idx":0,"outbox_seq":1}`)),
		base64.RawURLEncoding.EncodeToString([]byte(`{"restore_epoch":"e1","partition_date":"2026-12-24","branch_id":0,"snapshot_seq":1,"event_idx":0,"outbox_seq":1,"extra":true}`)),
	}
	for _, raw := range badInputs {
		_, err := decodeOutboxCursor(raw)
		var ce *ConstraintError
		if !errors.As(err, &ce) || ce.Code != "CURSOR_INVALID" {
			t.Fatalf("decodeOutboxCursor(%q) = %v, want CURSOR_INVALID", raw, err)
		}
	}
}

func TestPG_OutboxMonotonicAcrossDetach(t *testing.T) {
	store, _, schemaDSN := openOutboxTestStore(t)
	ctx := context.Background()
	kindID := seedOutboxTestKind(t, ctx, store)

	id1, _ := newUUIDv7String()
	id2, _ := newUUIDv7String()
	r1, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "admin", PrincipalType: "human", CausalRequestID: "req-1",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: id1, Fields: map[string]any{"code": "a"}}},
	})
	if err != nil {
		t.Fatalf("CommitMutation 1: %v", err)
	}
	r2, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "admin", PrincipalType: "human", CausalRequestID: "req-2",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: id2, Fields: map[string]any{"code": "b"}}},
	})
	if err != nil {
		t.Fatalf("CommitMutation 2: %v", err)
	}
	if r1.OutboxSeq == nil || *r1.OutboxSeq != 1 || r2.OutboxSeq == nil || *r2.OutboxSeq != 2 {
		t.Fatalf("unexpected initial outbox seqs: %v, %v", r1.OutboxSeq, r2.OutboxSeq)
	}

	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 10, Name: "b10", ParentBranchID: 0}); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	idB, _ := newUUIDv7String()
	rb, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 10, CommitPlane: "intended", PrincipalID: "agent", PrincipalType: "agent", CausalRequestID: "req-b",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: idB, Fields: map[string]any{"code": "br"}}},
	})
	if err != nil {
		t.Fatalf("branch CommitMutation: %v", err)
	}
	if rb.OutboxSeq != nil {
		t.Fatalf("branch commit outbox_seq = %v, want nil", *rb.OutboxSeq)
	}

	// Detach ALL daily outbox_events_YYYYMMDD partitions.
	conn, err := pgx.Connect(ctx, schemaDSN)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	rows, err := conn.Query(ctx, `
		SELECT c.relname FROM pg_inherits i
		JOIN pg_class p ON p.oid = i.inhparent
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_namespace n ON n.oid = p.relnamespace
		WHERE n.nspname = current_schema() AND p.relname = 'outbox_events' AND c.relname ~ '^outbox_events_[0-9]{8}$'`)
	if err != nil {
		t.Fatalf("list partitions: %v", err)
	}
	var parts []string
	var name string
	if _, err := pgx.ForEachRow(rows, []any{&name}, func() error { parts = append(parts, name); return nil }); err != nil {
		t.Fatalf("scan partitions: %v", err)
	}
	if len(parts) == 0 {
		t.Fatalf("expected daily partitions before detach")
	}
	for _, p := range parts {
		qp, _ := QuoteIdentifier(p)
		if _, err := conn.Exec(ctx, "ALTER TABLE outbox_events DETACH PARTITION "+qp); err != nil {
			t.Fatalf("detach %s: %v", p, err)
		}
	}

	// New commits must continue monotonically at 3 and 4 (never reset to 1).
	r3, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 0, CommitPlane: "intended", PrincipalID: "admin", PrincipalType: "human", CausalRequestID: "req-3",
		Entities: []EntityMutation{{Op: "update", KindID: kindID, EntityID: id1, Fields: map[string]any{"code": "a2"}}},
	})
	if err != nil {
		t.Fatalf("CommitMutation 3: %v", err)
	}
	mr, err := store.MergeBranch(ctx, MergeRequest{
		SourceBranchID: 10, TargetBranchID: 0, PrincipalID: "admin", PrincipalType: "human", CausalRequestID: "req-4",
	})
	if err != nil || mr.HTTPStatus != 200 {
		t.Fatalf("MergeBranch: status=%d err=%v", mr.HTTPStatus, err)
	}
	if r3.OutboxSeq == nil || *r3.OutboxSeq != 3 || mr.OutboxSeq == nil || *mr.OutboxSeq != 4 {
		t.Fatalf("expected monotonic outbox_seq 3, 4 after full detach; got %v, %v", r3.OutboxSeq, mr.OutboxSeq)
	}

	evs, _, err := store.PollOutbox(ctx, "", 10)
	if err != nil {
		t.Fatalf("PollOutbox: %v", err)
	}
	if len(evs) != 2 || *evs[0].OutboxSeq != 3 || *evs[1].OutboxSeq != 4 {
		t.Fatalf("unexpected polled events after full detach: len=%d", len(evs))
	}
}

func TestPG_OutboxListenNoPoolStarvation(t *testing.T) {
	store, _, schemaDSN := openOutboxTestStore(t)
	ctx := context.Background()

	// Saturate every connection in store.pool.
	maxConns := int(store.pool.Config().MaxConns)
	if maxConns < 1 {
		maxConns = 1
	}
	held := make([]*pgx.Conn, 0, maxConns)
	released := make([]func(), 0, maxConns)
	for i := 0; i < maxConns; i++ {
		ac, err := store.pool.Acquire(ctx)
		if err != nil {
			t.Fatalf("acquire pool slot %d/%d: %v", i+1, maxConns, err)
		}
		held = append(held, ac.Conn())
		released = append(released, ac.Release)
	}
	defer func() {
		for _, fn := range released {
			fn()
		}
	}()
	_ = held

	listenCtx, cancel := context.WithCancel(ctx)
	var signals atomic.Int64
	readyCh := make(chan struct{}, 1)
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- store.ListenOutbox(listenCtx, func() {
			if signals.Add(1) == 1 {
				select {
				case readyCh <- struct{}{}:
				default:
				}
			}
		})
	}()

	select {
	case <-readyCh:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatalf("ListenOutbox failed to connect and emit initial signal while pool was 100%% saturated")
	}

	// Send schema-scoped notification over an independent connection.
	ext, err := pgx.Connect(ctx, schemaDSN)
	if err != nil {
		cancel()
		t.Fatalf("pgx.Connect ext: %v", err)
	}
	defer func() { _ = ext.Close(ctx) }()
	if _, err := ext.Exec(ctx, `SELECT pg_notify(CASE WHEN current_schema() = 'public' THEN 'marrow_outbox' ELSE 'marrow_outbox_' || substr(md5(current_schema()), 1, 16) END, '0')`); err != nil {
		cancel()
		t.Fatalf("pg_notify: %v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for signals.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if signals.Load() < 2 {
		cancel()
		t.Fatalf("expected ListenOutbox notification callback; got count=%d", signals.Load())
	}

	cancel()
	select {
	case err := <-doneCh:
		if err != nil {
			t.Fatalf("ListenOutbox returned error on cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("ListenOutbox did not exit promptly on context cancel")
	}
}

func TestPG_OutboxPollMaskingAndCursors(t *testing.T) {
	store, _, schemaDSN := openOutboxTestStore(t)
	ctx := context.Background()
	kindID := seedOutboxTestKind(t, ctx, store)

	// Commit one branch event (must never appear in PollOutbox).
	if _, err := store.CreateBranch(ctx, BranchSpec{BranchID: 20, Name: "b20", ParentBranchID: 0}); err != nil {
		t.Fatalf("CreateBranch: %v", err)
	}
	idB, _ := newUUIDv7String()
	if _, err := store.CommitMutation(ctx, MutationBatch{
		BranchID: 20, CommitPlane: "intended", PrincipalID: "agent", PrincipalType: "agent", CausalRequestID: "req-b",
		Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: idB, Fields: map[string]any{"code": "branch-only"}}},
	}); err != nil {
		t.Fatalf("branch CommitMutation: %v", err)
	}

	// Commit 3 main events.
	for i := 1; i <= 3; i++ {
		id, _ := newUUIDv7String()
		if _, err := store.CommitMutation(ctx, MutationBatch{
			BranchID: 0, CommitPlane: "intended", PrincipalID: "admin", PrincipalType: "human", CausalRequestID: fmt.Sprintf("req-%d", i),
			Entities: []EntityMutation{{Op: "create", KindID: kindID, EntityID: id, Fields: map[string]any{"code": fmt.Sprintf("c%d", i)}}},
		}); err != nil {
			t.Fatalf("CommitMutation %d: %v", i, err)
		}
	}

	// Inject a secret_ref payload into outbox event 1 to verify masking.
	conn, err := pgx.Connect(ctx, schemaDSN)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	payloadWithSecret, _ := json.Marshal(map[string]any{
		"note":   "vault://prod/db/rootpass",
		"nested": map[string]any{"tokens": []any{"env://API_TOKEN_SECRET", "plain"}},
	})
	if _, err := conn.Exec(ctx, `UPDATE outbox_events SET payload_json = $1::jsonb WHERE branch_id = 0 AND outbox_seq = 1`, payloadWithSecret); err != nil {
		t.Fatalf("inject secret payload: %v", err)
	}

	// Invalid cursor check.
	if _, _, err := store.PollOutbox(ctx, "not-valid!!!", 10); err == nil {
		t.Fatalf("expected CURSOR_INVALID")
	} else if ce, ok := err.(*ConstraintError); !ok || ce.Code != "CURSOR_INVALID" {
		t.Fatalf("expected CURSOR_INVALID, got %v", err)
	}

	// Paginate 2 then 1 then 0 (cursor unchanged).
	p1, cur1, err := store.PollOutbox(ctx, "", 2)
	if err != nil {
		t.Fatalf("PollOutbox p1: %v", err)
	}
	if len(p1) != 2 || *p1[0].OutboxSeq != 1 || *p1[1].OutboxSeq != 2 {
		t.Fatalf("unexpected p1: len=%d", len(p1))
	}
	rawJSON, _ := json.Marshal(p1[0].Payload)
	if strings.Contains(string(rawJSON), "vault://prod/db/rootpass") || strings.Contains(string(rawJSON), "prod/db") || strings.Contains(string(rawJSON), "env://API_TOKEN_SECRET") {
		t.Fatalf("unredacted secret_ref leaked in PollOutbox payload: %s", rawJSON)
	}
	if !strings.Contains(string(rawJSON), "vault://\u2026/") || !strings.Contains(string(rawJSON), "env://\u2026/") || !strings.Contains(string(rawJSON), "#") {
		t.Fatalf("expected RedactSecretRef format in payload: %s", rawJSON)
	}

	p2, cur2, err := store.PollOutbox(ctx, cur1, 2)
	if err != nil {
		t.Fatalf("PollOutbox p2: %v", err)
	}
	if len(p2) != 1 || *p2[0].OutboxSeq != 3 {
		t.Fatalf("unexpected p2: len=%d", len(p2))
	}
	p3, cur3, err := store.PollOutbox(ctx, cur2, 2)
	if err != nil {
		t.Fatalf("PollOutbox p3: %v", err)
	}
	if len(p3) != 0 || cur3 != cur2 {
		t.Fatalf("expected empty page with unchanged cursor; len=%d same=%v", len(p3), cur3 == cur2)
	}

	// CURSOR_EXPIRED on restore_epoch mismatch.
	meta, err := store.Meta(ctx)
	if err != nil {
		t.Fatalf("Meta: %v", err)
	}
	wrongEpochCur := encodeOutboxCursor(outboxCursor{
		RestoreEpoch:  "00000000-0000-7000-8000-000000000099",
		PartitionDate: p1[0].PartitionDate,
		BranchID:      0,
		SnapshotSeq:   1,
		EventIdx:      0,
		OutboxSeq:     1,
	})
	if _, _, err := store.PollOutbox(ctx, wrongEpochCur, 10); err == nil {
		t.Fatalf("expected CURSOR_EXPIRED on restore_epoch mismatch")
	} else if ce, ok := err.(*ConstraintError); !ok || ce.Code != "CURSOR_EXPIRED" {
		t.Fatalf("expected CURSOR_EXPIRED, got %v", err)
	}

	// CURSOR_EXPIRED on detached partition date.
	oldDay := time.Now().UTC().AddDate(0, 0, -25)
	oldDateCur := encodeOutboxCursor(outboxCursor{
		RestoreEpoch:  meta.RestoreEpoch,
		PartitionDate: oldDay.Format("2006-01-02"),
		BranchID:      0,
		SnapshotSeq:   1,
		EventIdx:      0,
		OutboxSeq:     1,
	})
	if _, _, err := store.PollOutbox(ctx, oldDateCur, 10); err == nil {
		t.Fatalf("expected CURSOR_EXPIRED on detached partition date")
	} else if ce, ok := err.(*ConstraintError); !ok || ce.Code != "CURSOR_EXPIRED" || !strings.Contains(ce.FixHint, "earliest partition") {
		t.Fatalf("expected CURSOR_EXPIRED with earliest partition hint, got %v", err)
	}
}

func TestPG_GCBatchWatermarkCapAndRetention(t *testing.T) {
	store, _, schemaDSN := openOutboxTestStore(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	conn, err := pgx.Connect(ctx, schemaDSN)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	// Advance main to snapshot_seq=5.
	if _, err := conn.Exec(ctx, `UPDATE branches SET last_snapshot_seq = 5 WHERE branch_id = 0`); err != nil {
		t.Fatalf("set main last_snapshot_seq: %v", err)
	}
	// Branch 30: expired at now+1h (base=1). Branch 31: still pinned at now+1h (base=2).
	if _, err := conn.Exec(ctx, `
		INSERT INTO branches (branch_id, name, parent_branch_id, base_snapshot_seq, pinned_schema_bundle_id, status, pin_state, hot_pin_expires_at)
		VALUES
			(30, 'expired-b', 0, 1, $1, 'open', 'pinned', $2),
			(31, 'active-b',  0, 2, $1, 'open', 'pinned', $3)`,
		defaultBundleID, now.Add(10*time.Minute), now.Add(3*time.Hour)); err != nil {
		t.Fatalf("seed branches: %v", err)
	}

	// Seed 5 expired + 1 live idempotency keys.
	for i := 0; i < 6; i++ {
		exp := now.Add(-1 * time.Hour)
		if i == 5 {
			exp = now.Add(24 * time.Hour)
		}
		if _, err := conn.Exec(ctx, `
			INSERT INTO idempotency_keys (principal_id, branch_id, idempotency_key, request_digest, http_status, cached_receipt, expires_at)
			VALUES ('p', 0, $1, $2, 200, '{}'::jsonb, $3)`,
			fmt.Sprintf("k-%d", i), []byte{byte(i)}, exp); err != nil {
			t.Fatalf("seed idempotency_keys %d: %v", i, err)
		}
	}

	// Seed closed main slot rows: 4 with upper <= 2 (eligible once branch 30 expires), 2 with upper = 4 (above watermark 2!).
	for i := 0; i < 6; i++ {
		eid, _ := newUUIDv7String()
		hi := int64(2)
		if i >= 4 {
			hi = 4
		}
		if _, err := conn.Exec(ctx, `
			INSERT INTO constraint_unique_slots (branch_id, binding_id, scope_key, entity_id, key_hash, key_canonical, has_null, sys_from, sys_to, sys_range)
			VALUES (0, 1, $1, $2::uuid, $3, $4, false, $5, $6, int8range($5, $6, '[)'))`,
			[]byte{0}, eid, []byte{byte(i)}, []byte{byte(i)}, int64(0), hi); err != nil {
			t.Fatalf("seed slot %d: %v", i, err)
		}
	}

	// Seed provenance_records and drift_records (must NEVER be deleted by GC).
	entID, _ := newUUIDv7String()
	if _, err := conn.Exec(ctx, `
		INSERT INTO provenance_records (provenance_id, branch_id, snapshot_seq, principal_id, principal_type, schema_bundle_id, causal_request_id, diff_digest, diff_summary, prev_provenance_hash, entry_hash)
		VALUES ('prov_keep_1', 0, 1, 'admin', 'human', $1, 'req-keep', '\x01', '{}'::jsonb, decode(repeat('00', 32), 'hex'), decode(repeat('00', 32), 'hex'))`, defaultBundleID); err != nil {
		t.Fatalf("seed provenance: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		INSERT INTO drift_records (drift_id, branch_id, entity_id, kind_id, field_name, status, severity, detected_snap_seq, first_diverged_at, last_observed_at, sys_range)
		VALUES ('drift_keep_1', 0, $1::uuid, 'test_pack.item', 'code', 'open', 'warning', 1, $2, $2, '[1,)')`, entID, now); err != nil {
		t.Fatalf("seed drift: %v", err)
	}

	// Drop tomorrow's partition so GC must create it; create a 20-day-old partition so GC must detach it.
	gcNow := now.Add(1 * time.Hour)
	tomorrowName := "outbox_events_" + gcNow.AddDate(0, 0, 1).UTC().Format("20060102")
	qTomorrow, _ := QuoteIdentifier(tomorrowName)
	if _, err := conn.Exec(ctx, "DROP TABLE IF EXISTS "+qTomorrow); err != nil {
		t.Fatalf("drop tomorrow partition: %v", err)
	}
	oldDay := gcNow.AddDate(0, 0, -20)
	oldName := "outbox_events_" + oldDay.UTC().Format("20060102")
	if err := ensureOutboxDailyPartition(ctx, conn, oldDay); err != nil {
		t.Fatalf("create old partition: %v", err)
	}

	rep1, err := store.RunGCBatch(ctx, GCConfig{Now: gcNow, RetentionDays: 14, MaxRowsPerBatch: 3})
	if err != nil {
		t.Fatalf("RunGCBatch 1: %v", err)
	}
	if rep1.ExpiredPins != 1 || rep1.GCWatermark != 2 {
		t.Fatalf("rep1 pins=%d watermark=%d, want 1, 2", rep1.ExpiredPins, rep1.GCWatermark)
	}
	if rep1.PurgedIdempotency != 3 || rep1.PurgedSlotRows != 0 || rep1.PurgedIdempotency+rep1.PurgedSlotRows > 3 {
		t.Fatalf("rep1 purged idem=%d slots=%d, want 3, 0 (shared MaxRowsPerBatch=3)", rep1.PurgedIdempotency, rep1.PurgedSlotRows)
	}
	if !slices.Contains(rep1.CreatedPartitions, tomorrowName) {
		t.Fatalf("expected tomorrow partition %s created, got %v", tomorrowName, rep1.CreatedPartitions)
	}
	if !slices.Contains(rep1.DetachedPartitions, oldName) {
		t.Fatalf("expected old partition %s detached, got %v", oldName, rep1.DetachedPartitions)
	}

	// Second batch finishes remaining eligible rows, leaves rows above watermark=2 intact.
	rep2, err := store.RunGCBatch(ctx, GCConfig{Now: gcNow, RetentionDays: 14, MaxRowsPerBatch: 5000})
	if err != nil {
		t.Fatalf("RunGCBatch 2: %v", err)
	}
	if rep2.PurgedIdempotency != 2 || rep2.PurgedSlotRows != 4 {
		t.Fatalf("rep2 purged idem=%d slots=%d, want 2, 4", rep2.PurgedIdempotency, rep2.PurgedSlotRows)
	}

	var remainingSlots, remainingIdem, provCount, driftCount int
	var hasDefault bool
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM constraint_unique_slots`).Scan(&remainingSlots); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM idempotency_keys`).Scan(&remainingIdem); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM provenance_records WHERE provenance_id='prov_keep_1'`).Scan(&provCount); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM drift_records WHERE drift_id='drift_keep_1'`).Scan(&driftCount); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_inherits i
			JOIN pg_class p ON p.oid = i.inhparent
			JOIN pg_class c ON c.oid = i.inhrelid
			JOIN pg_namespace n ON n.oid = p.relnamespace
			WHERE n.nspname = current_schema() AND p.relname = 'outbox_events' AND c.relname = 'outbox_events_default'
		)`).Scan(&hasDefault); err != nil {
		t.Fatal(err)
	}
	if remainingSlots != 2 || remainingIdem != 1 || provCount != 1 || driftCount != 1 || !hasDefault {
		t.Fatalf("post-GC state mismatch: slots=%d idem=%d prov=%d drift=%d hasDefault=%v", remainingSlots, remainingIdem, provCount, driftCount, hasDefault)
	}
}

func TestPG_ResolvedDriftGC(t *testing.T) {
	store, _ := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	now := time.Now().UTC().Truncate(time.Microsecond)
	oldTime := now.AddDate(0, 0, -95)
	recentTime := now.AddDate(0, 0, -30)
	e1, _ := newUUIDv7String()
	e2, _ := newUUIDv7String()
	e3, _ := newUUIDv7String()

	rows := []struct {
		id, eid, status string
		observedAt      time.Time
	}{
		{"drf_old_resolved", e1, "resolved", oldTime},
		{"drf_recent_resolved", e2, "resolved", recentTime},
		{"drf_old_open", e3, "open", oldTime},
	}
	for _, r := range rows {
		if _, err := store.pool.Exec(ctx, `
			INSERT INTO drift_records (drift_id, branch_id, entity_id, kind_id, field_name, status, severity, detected_snap_seq, first_diverged_at, last_observed_at, sys_range)
			VALUES ($1, 0, $2::uuid, 'gc_pack.item', 'code', $3, 'warning', 1, $4, $4, '[1,)')`,
			r.id, r.eid, r.status, r.observedAt); err != nil {
			t.Fatalf("seed drift %s: %v", r.id, err)
		}
	}

	rep, err := store.RunGCBatch(ctx, GCConfig{Now: now, DriftRetentionDays: 90, MaxRowsPerBatch: 100})
	if err != nil {
		t.Fatalf("RunGCBatch: %v", err)
	}
	if rep.PurgedResolvedDrift != 1 {
		t.Fatalf("expected PurgedResolvedDrift=1, got %+v", rep)
	}

	var left []string
	qRows, err := store.pool.Query(ctx, `SELECT drift_id FROM drift_records ORDER BY drift_id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer qRows.Close()
	for qRows.Next() {
		var id string
		if err := qRows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		left = append(left, id)
	}
	if len(left) != 2 || left[0] != "drf_old_open" || left[1] != "drf_recent_resolved" {
		t.Fatalf("unexpected remaining drift rows: %v", left)
	}
}
