package kernel

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestDropTempSchema_RejectsUnsafeNames(t *testing.T) {
	badNames := []string{
		"",
		"public",
		"pg_catalog",
		"marrow_test_",
		"marrow_test_short",
		"marrow_test_" + strings.Repeat("A", 32),
		"marrow_test_" + strings.Repeat("a", 31) + "z",
		"marrow_test_" + strings.Repeat("a", 32) + "; DROP SCHEMA public CASCADE",
		"other_prefix_" + strings.Repeat("a", 32),
	}
	for _, name := range badNames {
		if err := DropTempSchema(context.Background(), TempSchema{Name: name, DSN: "postgres://invalid"}); err == nil {
			t.Fatalf("expected DropTempSchema(%q) to fail, got nil", name)
		}
	}
}

func TestPG_TempSchemaIsolationAndConcurrency(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect admin: %v", err)
	}
	defer func() { _ = admin.Close(ctx) }()

	pubBefore := countPublicTables(t, ctx, admin)

	s1, ts1, err := OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore 1: %v", err)
	}
	defer func() {
		s1.Close()
		_ = DropTempSchema(context.WithoutCancel(ctx), ts1)
	}()

	s2, ts2, err := OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore 2: %v", err)
	}
	defer func() {
		s2.Close()
		_ = DropTempSchema(context.WithoutCancel(ctx), ts2)
	}()

	if ts1.Name == ts2.Name || !tempSchemaNameRe.MatchString(ts1.Name) || !tempSchemaNameRe.MatchString(ts2.Name) {
		t.Fatalf("invalid or colliding temp schema names: %q vs %q", ts1.Name, ts2.Name)
	}

	ch1 := scopedNotifyChannel(ts1.Name)
	ch2 := scopedNotifyChannel(ts2.Name)
	if ch1 == ch2 {
		t.Fatalf("expected distinct pg_notify channels, got %q", ch1)
	}

	l1, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l1.Close(ctx) }()
	l2, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l2.Close(ctx) }()

	if _, err := l1.Exec(ctx, "LISTEN "+ch1); err != nil {
		t.Fatal(err)
	}
	if _, err := l2.Exec(ctx, "LISTEN "+ch2); err != nil {
		t.Fatal(err)
	}

	// Bootstrap, bump ddl_epoch, and add columns concurrently on both temp schemas.
	runWorker := func(s *PGStore, packID string, extraBumps int) error {
		if err := s.Bootstrap(ctx); err != nil {
			return fmt.Errorf("bootstrap: %w", err)
		}
		kindID := packID + ".Item"
		specTbl := BuildIdentifier("kind_", packID+"\x00Item", packID+"_item", "_e1_spec")
		obsTbl := BuildIdentifier("kind_", packID+"\x00Item", packID+"_item", "_e1_obs")
		if err := s.ApplyKindDDL(ctx, KindDDLPlan{
			PackID:         packID,
			KindName:       "Item",
			KindID:         kindID,
			SchemaBundleID: defaultBundleID,
			StorageEpoch:   1,
			SpecTable:      specTbl,
			ObsTable:       obsTbl,
			SpecColumns:    []ColumnDef{{Name: "label", SQLType: "text"}},
		}); err != nil {
			return fmt.Errorf("apply kind DDL: %w", err)
		}
		if _, err := s.AddKindColumns(ctx, AddColumnsSpec{
			KindID:         kindID,
			SchemaBundleID: defaultBundleID,
			StorageEpoch:   1,
			SpecColumns:    []ColumnDef{{Name: "extra_note", SQLType: "text"}},
		}); err != nil {
			return fmt.Errorf("add columns: %w", err)
		}
		for i := 0; i < extraBumps; i++ {
			if _, err := s.BumpDDLEpoch(ctx); err != nil {
				return fmt.Errorf("bump epoch %d: %w", i, err)
			}
		}
		return nil
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := runWorker(s1, "sandbox.one", 1); err != nil {
			errs <- err
		}
	}()
	go func() {
		defer wg.Done()
		if err := runWorker(s2, "sandbox.two", 4); err != nil {
			errs <- err
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent sandbox worker failed: %v", err)
	}

	// Verify isolated ddl_epoch watermarks (s1: 1+1+1+1=4, s2: 1+1+1+4=7).
	m1, err := s1.Meta(ctx)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := s2.Meta(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m1.DDLEpoch != 4 || s1.CurrentDDLEpoch() != 4 {
		t.Fatalf("schema 1 epoch mismatch: meta=%d local=%d, want 4", m1.DDLEpoch, s1.CurrentDDLEpoch())
	}
	if m2.DDLEpoch != 7 || s2.CurrentDDLEpoch() != 7 {
		t.Fatalf("schema 2 epoch mismatch: meta=%d local=%d, want 7", m2.DDLEpoch, s2.CurrentDDLEpoch())
	}

	// Confirm each listener receives only its own channel notifications.
	n1 := drainChannelNotifications(t, ctx, l1, ch1, 3)
	n2 := drainChannelNotifications(t, ctx, l2, ch2, 6)
	if n1 != 3 {
		t.Fatalf("expected 3 notifications on %s, got %d", ch1, n1)
	}
	if n2 != 6 {
		t.Fatalf("expected 6 notifications on %s, got %d", ch2, n2)
	}

	// Confirm public schema gained 0 new tables.
	if pubAfter := countPublicTables(t, ctx, admin); pubAfter != pubBefore {
		t.Fatalf("public table count changed from %d to %d", pubBefore, pubAfter)
	}

	// Confirm btree_gist resides in public.
	var extSchema string
	if err := admin.QueryRow(ctx, `
		SELECT n.nspname
		FROM pg_extension e
		JOIN pg_namespace n ON n.oid = e.extnamespace
		WHERE e.extname = 'btree_gist'`).Scan(&extSchema); err != nil {
		t.Fatalf("check btree_gist schema: %v", err)
	}
	if extSchema != "public" {
		t.Fatalf("expected btree_gist in public, got %q", extSchema)
	}

	// Drop both temp schemas and confirm 0 tables/schemas remain while btree_gist stays intact.
	s1.Close()
	s2.Close()
	if err := DropTempSchema(ctx, ts1); err != nil {
		t.Fatalf("DropTempSchema 1: %v", err)
	}
	if err := DropTempSchema(ctx, ts2); err != nil {
		t.Fatalf("DropTempSchema 2: %v", err)
	}
	for _, name := range []string{ts1.Name, ts2.Name} {
		var exists bool
		if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, name).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if exists {
			t.Fatalf("temp schema %q still exists after DropTempSchema", name)
		}
		var tblCount int
		if err := admin.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = $1`, name).Scan(&tblCount); err != nil {
			t.Fatal(err)
		}
		if tblCount != 0 {
			t.Fatalf("temp schema %q left %d tables behind", name, tblCount)
		}
	}
	var gistExists bool
	if err := admin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'btree_gist')`).Scan(&gistExists); err != nil {
		t.Fatal(err)
	}
	if !gistExists {
		t.Fatalf("btree_gist extension disappeared after DropTempSchema")
	}

	if err := DropTempSchema(ctx, TempSchema{Name: "public", DSN: dsn}); err == nil {
		t.Fatalf("expected DropTempSchema(public) to fail")
	}
}

func scopedNotifyChannel(schemaName string) string {
	sum := md5.Sum([]byte(schemaName))
	return "marrow_ddl_epoch_" + hex.EncodeToString(sum[:])[:16]
}

func countPublicTables(t *testing.T, ctx context.Context, conn *pgx.Conn) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func drainChannelNotifications(t *testing.T, ctx context.Context, conn *pgx.Conn, wantChannel string, wantCount int) int {
	t.Helper()
	got := 0
	for i := 0; i < wantCount; i++ {
		wCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		note, err := conn.WaitForNotification(wCtx)
		cancel()
		if err != nil {
			t.Fatalf("WaitForNotification(%s) #%d: %v", wantChannel, i+1, err)
		}
		if note.Channel != wantChannel {
			t.Fatalf("cross-channel notification: got %q, want %q", note.Channel, wantChannel)
		}
		got++
	}
	wCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	extra, err := conn.WaitForNotification(wCtx)
	cancel()
	if err == nil {
		t.Fatalf("unexpected extra notification on %s: %+v", wantChannel, extra)
	}
	return got
}
