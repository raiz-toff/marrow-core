package schema

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/marrow-nsot/marrow/internal/kernel"
)

func TestPG_CompileAndApplyNetCoreValidAndCollisions(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	store, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		store.Close()
		_ = kernel.DropTempSchema(context.Background(), ts)
	}()
	if err := store.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	plan, diags, err := CompilePackDDL(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		t.Fatalf("unexpected diagnostics: %+v", diags)
	}
	if err := store.ApplyBundleDDL(ctx, plan); err != nil {
		t.Fatalf("first ApplyBundleDDL failed: %v", err)
	}
	if err := store.ApplyBundleDDL(ctx, plan); err != nil {
		t.Fatalf("second idempotent ApplyBundleDDL failed: %v", err)
	}

	// Prove zero PostgreSQL ENUM types exist in the isolated temp schema.
	qSchema, err := kernel.QuoteIdentifier(ts.Name)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(ts.DSN)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = make(map[string]string)
	}
	cfg.RuntimeParams["search_path"] = qSchema + ",public"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()

	var enumCount int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_type WHERE typtype = 'e' AND typnamespace = to_regnamespace($1)`, ts.Name).Scan(&enumCount); err != nil {
		t.Fatal(err)
	}
	if enumCount != 0 {
		t.Fatalf("expected 0 PostgreSQL ENUM types, got %d", enumCount)
	}

	// Prove two packs defining Device and two >80-byte kinds sharing the first 70 chars stay distinct in pg_class.
	tmpDir := t.TempDir()
	longBase := "VeryLongSchemaKindIdentifier" + strings.Repeat("Ab", 24) // >75 chars
	packDefs := []struct {
		name string
		yaml string
	}{
		{
			name: "alpha",
			yaml: "api_version: marrow.pack/v1\nid: alpha.core\nversion: 1.0.0\nkernel_api_range: \">=1.0.0 <2.0.0\"\nschema_kinds:\n  - name: Device\n    fields:\n      hostname: { type: string, plane: intended }\n  - name: " + longBase + "Alpha\n    fields:\n      label: { type: string, plane: intended }\n",
		},
		{
			name: "beta",
			yaml: "api_version: marrow.pack/v1\nid: beta.core\nversion: 1.0.0\nkernel_api_range: \">=1.0.0 <2.0.0\"\nschema_kinds:\n  - name: Device\n    fields:\n      hostname: { type: string, plane: intended }\n  - name: " + longBase + "Beta\n    fields:\n      label: { type: string, plane: intended }\n",
		},
	}

	expectedTables := make(map[string]bool)
	for _, pd := range packDefs {
		p := filepath.Join(tmpDir, pd.name+".yaml")
		if err := os.WriteFile(p, []byte(pd.yaml), 0o644); err != nil {
			t.Fatal(err)
		}
		bundle, bDiags, err := CompilePackDDL(p, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(bDiags) > 0 {
			t.Fatalf("pack %s diagnostics: %+v", pd.name, bDiags)
		}
		if err := store.ApplyBundleDDL(ctx, bundle); err != nil {
			t.Fatalf("ApplyBundleDDL(%s): %v", pd.name, err)
		}
		for _, k := range bundle.Kinds {
			expectedTables[k.SpecTable] = true
			expectedTables[k.ObsTable] = true
		}
	}

	if len(expectedTables) != 8 {
		t.Fatalf("expected 8 distinct physical tables, got %d: %+v", len(expectedTables), expectedTables)
	}
	for tbl := range expectedTables {
		var exists bool
		if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = $1 AND tablename = $2)`, ts.Name, tbl).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		if !exists {
			t.Fatalf("expected table %q in pg_tables", tbl)
		}
	}
}
