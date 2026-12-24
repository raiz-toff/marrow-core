package kernel

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func dsnWithSearchPath(t *testing.T, dsn, schema string) string {
	t.Helper()
	qSchema, err := QuoteIdentifier(schema)
	if err != nil {
		t.Fatalf("QuoteIdentifier(%q): %v", schema, err)
	}
	sp := qSchema + ",public"
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		q := u.Query()
		q.Set("search_path", sp)
		u.RawQuery = q.Encode()
		return u.String()
	}
	return dsn + " search_path='" + sp + "'"
}

func openTestPGStore(t *testing.T) (*PGStore, string) {
	t.Helper()
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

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
	return store, dsnWithSearchPath(t, ts.DSN, ts.Name)
}

func TestPG_BootstrapIdempotentAndCatalogClean(t *testing.T) {
	store, dsn := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := store.Bootstrap(ctx); err != nil {
		t.Fatalf("second Bootstrap failed: %v", err)
	}

	meta, err := store.Meta(ctx)
	if err != nil {
		t.Fatalf("Meta: %v", err)
	}
	if meta.DDLEpoch < 1 || meta.RestoreEpoch == "" {
		t.Fatalf("unexpected kernel_meta: %+v", meta)
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()

	expectedTables := []string{
		"kernel_meta", "namespaces", "revoked_principals", "schema_bundles",
		"schema_kind_registry", "constraint_bindings", "schema_upgrades",
		"upgrade_violations", "branches", "snapshots", "branch_tombstones",
		"entity_index", "relations", "branch_slot_overrides", "managed_fields",
		"constraint_unique_slots", "constraint_int4range_slots",
		"constraint_int8range_slots", "constraint_tstzrange_slots",
		"constraint_cidr_slots", "constraint_dag_edges", "pool_leases",
		"drift_records", "provenance_records", "idempotency_keys", "outbox_events",
	}
	for _, tbl := range expectedTables {
		var exists bool
		if err := conn.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM pg_tables
				WHERE schemaname = current_schema() AND tablename = $1
			)`, tbl).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", tbl, err)
		}
		if !exists {
			t.Fatalf("expected core table %q to exist", tbl)
		}
	}

	var deprecatedCount int
	if err := conn.QueryRow(ctx, `
		SELECT count(*)
		FROM pg_index ind
		JOIN pg_class i ON i.oid = ind.indexrelid
		JOIN pg_namespace tn ON tn.oid = i.relnamespace
		JOIN pg_opclass o ON o.oid = ANY(ind.indclass)
		WHERE tn.nspname = current_schema()
		  AND o.opcname IN ('gist_inet_ops', 'gist_cidr_ops')`).Scan(&deprecatedCount); err != nil {
		t.Fatal(err)
	}
	if deprecatedCount != 0 {
		t.Fatalf("found %d deprecated gist_inet_ops/gist_cidr_ops indexes", deprecatedCount)
	}

	var coreInetCount int
	if err := conn.QueryRow(ctx, `
		SELECT count(*)
		FROM pg_index ind
		JOIN pg_class i ON i.oid = ind.indexrelid
		JOIN pg_namespace tn ON tn.oid = i.relnamespace
		JOIN pg_opclass o ON o.oid = ANY(ind.indclass)
		JOIN pg_namespace n ON n.oid = o.opcnamespace
		WHERE tn.nspname = current_schema()
		  AND n.nspname = 'pg_catalog'
		  AND o.opcname = 'inet_ops'
		  AND i.relname IN ('idx_cidr_slots_gist', 'idx_pool_leases_cidr_gist')`).Scan(&coreInetCount); err != nil {
		t.Fatal(err)
	}
	if coreInetCount != 2 {
		t.Fatalf("expected 2 core pg_catalog.inet_ops indexes, got %d", coreInetCount)
	}

	// Verify immediate writes to outbox_events succeed for both today and a synthetic past date.
	ev1, _ := newUUIDv7String()
	ev2, _ := newUUIDv7String()
	today := time.Now().UTC().Format("2006-01-02")
	for _, tc := range []struct {
		date string
		seq  int64
		evID string
	}{
		{today, 1001, ev1},
		{"2025-01-15", 1002, ev2},
	} {
		if _, err := conn.Exec(ctx, `
			INSERT INTO outbox_events (
				partition_date, branch_id, snapshot_seq, event_idx, outbox_seq,
				event_id, event_type, schema_bundle_id, principal_id,
				causal_request_id, changed_planes, entity_refs, payload_json
			) VALUES (
				$1::date, 0, $2, 0, NULL,
				$3::uuid, 'test.bootstrap', 'bndl_0000000000000000', 'usr_test',
				'req_bootstrap', ARRAY['intended'], ARRAY[]::uuid[], '{}'::jsonb
			) ON CONFLICT DO NOTHING`, tc.date, tc.seq, tc.evID); err != nil {
			t.Fatalf("outbox insert for %s failed: %v", tc.date, err)
		}
	}
}

func TestPG_WithRetry0A000_AbortedTxRollbackSafety(t *testing.T) {
	store, dsn := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	packID := "retry.test"
	kindName := "RowItem"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_row_item", "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_row_item", "_e1_obs")

	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID:         packID,
		KindName:       kindName,
		KindID:         kindID,
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecTable:      specTbl,
		ObsTable:       obsTbl,
		SpecColumns:    []ColumnDef{{Name: "label", SQLType: "text"}},
	}); err != nil {
		t.Fatal(err)
	}

	sideConn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sideConn.Close(ctx) }()

	qTable, err := QuoteIdentifier(specTbl)
	if err != nil {
		t.Fatal(err)
	}

	var attempts atomic.Int32
	var sawAborted bool
	var altered bool

	err = store.WithRetry0A000(ctx, func(c context.Context, conn *pgx.Conn) error {
		n := attempts.Add(1)
		query := fmt.Sprintf(`SELECT "label" FROM %s WHERE "branch_id" = $1 LIMIT 1`, qTable)

		// On attempt 1, cache the prepared statement and release locks before changing column type.
		if !altered {
			if _, pErr := conn.Prepare(c, "ps_composite_retry", query); pErr != nil {
				return pErr
			}
			var warmup string
			if qErr := conn.QueryRow(c, "ps_composite_retry", 0).Scan(&warmup); qErr != nil && qErr != pgx.ErrNoRows {
				return qErr
			}
			// Changing text -> varchar(256) changes the cached plan result OID and fires real SQLSTATE 0A000.
			if _, aErr := sideConn.Exec(c, fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN "label" TYPE varchar(256)`, qTable)); aErr != nil {
				return aErr
			}
			altered = true
		}

		tx, txErr := conn.Begin(c)
		if txErr != nil {
			return txErr
		}
		if n > 1 {
			if _, pErr := tx.Prepare(c, "ps_composite_retry", query); pErr != nil {
				_ = tx.Rollback(c)
				return pErr
			}
		}
		var dummy string
		qErr := tx.QueryRow(c, "ps_composite_retry", 0).Scan(&dummy)
		if qErr != nil && qErr != pgx.ErrNoRows {
			if conn.PgConn().TxStatus() == 'E' {
				sawAborted = true
			}
			// Deliberately return the 0A000 error without rolling back inside fn.
			return qErr
		}
		return tx.Commit(c)
	})
	if err != nil {
		t.Fatalf("WithRetry0A000 failed: %v", err)
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts (1 failure + 1 retry), got %d", attempts.Load())
	}
	if !sawAborted {
		t.Fatalf("expected PostgreSQL to enter aborted tx state ('E' / 25P02) on first attempt")
	}
}

func TestPG_Concurrent16Workers_AddColumnAndEpochCutover(t *testing.T) {
	store, dsn := openTestPGStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	packID := "stress.core"
	kindName := "Node"
	kindID := packID + "." + kindName
	specE1 := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_node", "_e1_spec")
	obsE1 := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_node", "_e1_obs")
	specE2 := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_node", "_e2_spec")
	obsE2 := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_node", "_e2_obs")

	baseCols := []ColumnDef{
		{Name: "name", SQLType: "text"},
		{Name: "mtu", SQLType: "integer"},
	}
	if err := store.ApplyKindDDL(ctx, KindDDLPlan{
		PackID:         packID,
		KindName:       kindName,
		KindID:         kindID,
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecTable:      specE1,
		ObsTable:       obsE1,
		SpecColumns:    baseCols,
	}); err != nil {
		t.Fatal(err)
	}

	qE1, err := QuoteIdentifier(specE1)
	if err != nil {
		t.Fatal(err)
	}

	// Verify AddKindColumns retries cleanly on transient SQLSTATE 55P03 (lock_timeout).
	blocker, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = blocker.Close(ctx) }()
	bTx, err := blocker.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bTx.Exec(ctx, fmt.Sprintf(`LOCK TABLE %s IN ACCESS SHARE MODE`, qE1)); err != nil {
		t.Fatal(err)
	}
	blockerDone := make(chan struct{})
	go func() {
		defer close(blockerDone)
		time.Sleep(2400 * time.Millisecond)
		_ = bTx.Rollback(context.WithoutCancel(ctx))
	}()
	defer func() { <-blockerDone }()

	epochAfterLockRetry, err := store.AddKindColumns(ctx, AddColumnsSpec{
		KindID:         kindID,
		SchemaBundleID: defaultBundleID,
		StorageEpoch:   1,
		SpecColumns:    []ColumnDef{{Name: "lock_retry_note", SQLType: "text"}},
	})
	if err != nil {
		t.Fatalf("AddKindColumns lock_timeout retry failed: %v", err)
	}
	if epochAfterLockRetry < 2 {
		t.Fatalf("expected ddl_epoch >= 2 after AddKindColumns, got %d", epochAfterLockRetry)
	}

	const workers = 16
	const opsPerWorker = 25

	var escaped0A000 atomic.Int64
	var escaped25P02 atomic.Int64
	var otherErrs atomic.Int64
	var okOps atomic.Int64
	var firstErr atomic.Value

	recordErr := func(err error) {
		if IsSQLState(err, "0A000") {
			escaped0A000.Add(1)
		}
		if IsSQLState(err, "25P02") {
			escaped25P02.Add(1)
		}
		otherErrs.Add(1)
		firstErr.CompareAndSwap(nil, err.Error())
	}

	var wg sync.WaitGroup
	startCh := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			<-startCh
			for i := 0; i < opsPerWorker; i++ {
				entID, uErr := newUUIDv7String()
				if uErr != nil {
					recordErr(uErr)
					continue
				}
				err := store.WithRetry0A000(ctx, func(c context.Context, conn *pgx.Conn) error {
					tx, txErr := conn.Begin(c)
					if txErr != nil {
						return txErr
					}
					ins := fmt.Sprintf(
						`INSERT INTO %s ("branch_id", "entity_id", "sys_range", "name", "mtu") VALUES (0, $1::uuid, int8range(0, NULL, '[)'), $2, $3)`,
						qE1,
					)
					if _, eErr := tx.Exec(c, ins, entID, fmt.Sprintf("w%d-i%d", workerID, i), 1500); eErr != nil {
						return eErr
					}
					sel := fmt.Sprintf(`SELECT t::text FROM %s t WHERE t.branch_id = 0 AND t.entity_id = $1::uuid`, qE1)
					var rowText string
					if sErr := tx.QueryRow(c, sel, entID).Scan(&rowText); sErr != nil {
						return sErr
					}
					return tx.Commit(c)
				})
				if err != nil {
					recordErr(err)
					continue
				}
				okOps.Add(1)
			}
		}(w)
	}

	ddlDone := make(chan error, 1)
	go func() {
		<-startCh
		for c := 0; c < 3; c++ {
			col := fmt.Sprintf("tier2_col_%d", c)
			if _, err := store.AddKindColumns(ctx, AddColumnsSpec{
				KindID:         kindID,
				SchemaBundleID: defaultBundleID,
				StorageEpoch:   1,
				SpecColumns:    []ColumnDef{{Name: col, SQLType: "text"}},
			}); err != nil {
				ddlDone <- fmt.Errorf("AddKindColumns %s: %w", col, err)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := store.CutoverKindEpoch(ctx, KindDDLPlan{
			PackID:         packID,
			KindName:       kindName,
			KindID:         kindID,
			SchemaBundleID: defaultBundleID,
			StorageEpoch:   2,
			SpecTable:      specE2,
			ObsTable:       obsE2,
			SpecColumns: []ColumnDef{
				{Name: "name", SQLType: "text"},
				{Name: "mtu", SQLType: "text"},
			},
		}); err != nil {
			ddlDone <- fmt.Errorf("CutoverKindEpoch: %w", err)
			return
		}
		ddlDone <- nil
	}()

	close(startCh)
	wg.Wait()
	if err := <-ddlDone; err != nil {
		t.Fatalf("concurrent DDL failed: %v", err)
	}

	if escaped0A000.Load() != 0 || escaped25P02.Load() != 0 || otherErrs.Load() != 0 {
		msg, _ := firstErr.Load().(string)
		t.Fatalf("concurrent errors: 0A000=%d 25P02=%d total=%d first=%q",
			escaped0A000.Load(), escaped25P02.Load(), otherErrs.Load(), msg)
	}
	if okOps.Load() != workers*opsPerWorker {
		t.Fatalf("dropped writes: got %d, want %d", okOps.Load(), workers*opsPerWorker)
	}

	active, err := store.ActiveKindTable(ctx, kindID)
	if err != nil {
		t.Fatal(err)
	}
	if active.StorageEpoch != 2 || active.SpecTable != specE2 {
		t.Fatalf("expected active epoch 2 (%s), got epoch %d (%s)", specE2, active.StorageEpoch, active.SpecTable)
	}
	meta, err := store.Meta(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if store.CurrentDDLEpoch() != meta.DDLEpoch {
		t.Fatalf("local ddl_epoch %d != persisted %d", store.CurrentDDLEpoch(), meta.DDLEpoch)
	}
}

func TestPG_DDLEpochListenCrossStoreAndApplyDDL(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Opening before Bootstrap must tolerate missing kernel_meta (42P01) and close cleanly.
	storeA, ts, err := OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	closedA, closedB := false, false
	defer func() {
		if !closedA {
			storeA.Close()
		}
		if err := DropTempSchema(context.Background(), ts); err != nil {
			t.Errorf("DropTempSchema failed: %v", err)
		}
	}()

	if err := storeA.Bootstrap(ctx); err != nil {
		t.Fatalf("Bootstrap: %v", err)
	}

	storeB, err := openPGStoreWithSchema(ctx, ts.DSN, ts.Name)
	if err != nil {
		t.Fatalf("openPGStoreWithSchema(storeB): %v", err)
	}
	defer func() {
		if !closedB {
			storeB.Close()
		}
	}()

	waitEpoch := func(label string, want int64) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if storeB.CurrentDDLEpoch() >= want {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("%s: storeB ddl_epoch=%d, want >= %d", label, storeB.CurrentDDLEpoch(), want)
	}

	// Verify ApplyBundleDDL bumps ddl_epoch and notifies storeB on the schema-scoped channel.
	beforeBundle := storeA.CurrentDDLEpoch()
	if err := storeA.ApplyBundleDDL(ctx, BundleDDLPlan{
		BundleID:           "bndl_notify_test_01",
		CompatibilityClass: "additive_compatible",
		PackDigests:        map[string]string{"notify.pack": "sha256:abc"},
	}); err != nil {
		t.Fatalf("ApplyBundleDDL: %v", err)
	}
	if storeA.CurrentDDLEpoch() <= beforeBundle {
		t.Fatalf("ApplyBundleDDL did not bump epoch: before=%d after=%d", beforeBundle, storeA.CurrentDDLEpoch())
	}
	waitEpoch("ApplyBundleDDL", storeA.CurrentDDLEpoch())

	// Second bump via ApplyKindDDL after storeB is already listening verifies LISTEN/NOTIFY delivery.
	beforeKind := storeA.CurrentDDLEpoch()
	packID, kindName := "notify.pack", "Item"
	kindID := packID + "." + kindName
	specTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_item", "_e1_spec")
	obsTbl := BuildIdentifier("kind_", packID+"\x00"+kindName, packID+"_item", "_e1_obs")
	if err := storeA.ApplyKindDDL(ctx, KindDDLPlan{
		PackID:         packID,
		KindName:       kindName,
		KindID:         kindID,
		SchemaBundleID: "bndl_notify_test_01",
		StorageEpoch:   1,
		SpecTable:      specTbl,
		ObsTable:       obsTbl,
		SpecColumns: []ColumnDef{
			{Name: "name", SQLType: "text"},
			{Name: "mtu", SQLType: "integer"},
		},
		FieldConstraints: []FieldConstraintSpec{
			{KindID: kindID, Field: "name", Plane: "intended", ObservedConstraint: "warn_and_drift", Required: true},
		},
	}); err != nil {
		t.Fatalf("ApplyKindDDL: %v", err)
	}
	if storeA.CurrentDDLEpoch() <= beforeKind {
		t.Fatalf("ApplyKindDDL did not bump epoch: before=%d after=%d", beforeKind, storeA.CurrentDDLEpoch())
	}
	waitEpoch("ApplyKindDDL", storeA.CurrentDDLEpoch())

	// Verify field_rules_json and append-only field_ids_json persistence across AddKindColumns.
	rec1, err := storeA.ActiveKindTable(ctx, kindID)
	if err != nil {
		t.Fatalf("ActiveKindTable before AddKindColumns: %v", err)
	}
	if len(rec1.FieldConstraints) != 1 || rec1.FieldConstraints[0].Field != "name" || !rec1.FieldConstraints[0].Required {
		t.Fatalf("unexpected persisted FieldConstraints: %+v", rec1.FieldConstraints)
	}
	origNameID, okName := rec1.FieldIDs["name"]
	origMTUID, okMTU := rec1.FieldIDs["mtu"]
	if !okName || !okMTU {
		t.Fatalf("missing initial field IDs: %+v", rec1.FieldIDs)
	}

	if _, err := storeA.AddKindColumns(ctx, AddColumnsSpec{
		KindID:         kindID,
		SchemaBundleID: "bndl_notify_test_01",
		StorageEpoch:   1,
		SpecColumns:    []ColumnDef{{Name: "aaa_first", SQLType: "text"}},
	}); err != nil {
		t.Fatalf("AddKindColumns: %v", err)
	}
	rec2, err := storeA.ActiveKindTable(ctx, kindID)
	if err != nil {
		t.Fatalf("ActiveKindTable after AddKindColumns: %v", err)
	}
	if rec2.FieldIDs["name"] != origNameID || rec2.FieldIDs["mtu"] != origMTUID {
		t.Fatalf("existing field IDs shifted: before=%+v after=%+v", rec1.FieldIDs, rec2.FieldIDs)
	}
	if _, ok := rec2.FieldIDs["aaa_first"]; !ok {
		t.Fatalf("new column aaa_first missing from FieldIDs: %+v", rec2.FieldIDs)
	}

	// Deterministic Close() drain before DropTempSchema.
	storeB.Close()
	closedB = true
	storeA.Close()
	closedA = true
}
