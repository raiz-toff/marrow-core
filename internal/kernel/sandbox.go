package kernel

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

const tempSchemaPrefix = "marrow_test_"

var tempSchemaNameRe = regexp.MustCompile(`^marrow_test_[0-9a-f]{32}$`)

// TempSchema identifies an isolated temporary PostgreSQL schema created for sandbox runs.
type TempSchema struct {
	Name string
	DSN  string
}

// OpenTempSchemaStore ensures btree_gist exists in public, creates a random marrow_test_<hex>
// schema, and opens a PGStore pinned to search_path=<temp_schema>,public.
func OpenTempSchemaStore(ctx context.Context, dsn string) (*PGStore, TempSchema, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, TempSchema{}, fmt.Errorf("generate temp schema id: %w", err)
	}
	name := tempSchemaPrefix + hex.EncodeToString(raw[:])
	if !tempSchemaNameRe.MatchString(name) {
		return nil, TempSchema{}, fmt.Errorf("generated temp schema name %q failed validation", name)
	}
	qName, err := QuoteIdentifier(name)
	if err != nil {
		return nil, TempSchema{}, fmt.Errorf("quote temp schema name: %w", err)
	}

	if err := initTempSchema(ctx, dsn, qName); err != nil {
		return nil, TempSchema{}, err
	}

	ts := TempSchema{Name: name, DSN: dsn}
	store, err := openPGStoreWithSchema(ctx, dsn, name)
	if err != nil {
		_ = DropTempSchema(context.WithoutCancel(ctx), ts)
		return nil, TempSchema{}, err
	}
	return store, ts, nil
}

// DropTempSchema removes a temporary schema matching ^marrow_test_[0-9a-f]{32}$ and cascades its objects.
func DropTempSchema(ctx context.Context, ts TempSchema) error {
	if !tempSchemaNameRe.MatchString(ts.Name) {
		return fmt.Errorf("refusing to drop schema %q: must match %s", ts.Name, tempSchemaNameRe.String())
	}
	qName, err := QuoteIdentifier(ts.Name)
	if err != nil {
		return fmt.Errorf("quote temp schema name: %w", err)
	}

	dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	conn, err := pgx.Connect(dropCtx, ts.DSN)
	if err != nil {
		return fmt.Errorf("connect to drop temp schema %q: %w", ts.Name, err)
	}
	defer func() { _ = conn.Close(dropCtx) }()

	if _, err := conn.Exec(dropCtx, "DROP SCHEMA IF EXISTS "+qName+" CASCADE"); err != nil {
		return fmt.Errorf("drop temp schema %q: %w", ts.Name, err)
	}
	return nil
}

func initTempSchema(ctx context.Context, dsn, qSchema string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect admin session for temp schema: %w", err)
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_ = conn.Close(closeCtx)
		cancel()
	}()

	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext('marrow_kernel_bootstrap'))`); err != nil {
		return fmt.Errorf("acquire bootstrap advisory lock: %w", err)
	}
	unlocked := false
	unlock := func() {
		if unlocked {
			return
		}
		unlocked = true
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtext('marrow_kernel_bootstrap'))`)
		cancel()
	}
	defer unlock()

	if _, err := conn.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS btree_gist WITH SCHEMA public`); err != nil {
		return fmt.Errorf("ensure btree_gist in public: %w", err)
	}
	unlock()

	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+qSchema); err != nil {
		return fmt.Errorf("create temp schema %s: %w", qSchema, err)
	}
	return nil
}
