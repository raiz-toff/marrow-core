package schema

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func dsnWithDatabase(t *testing.T, dsn, dbName string) string {
	t.Helper()
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		u.Path = "/" + dbName
		return u.String()
	}
	return dsn + " dbname=" + dbName
}

func createIsolatedLeakCheckDB(t *testing.T, ctx context.Context, adminDSN string) string {
	t.Helper()
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("generate leak-check db id: %v", err)
	}
	dbName := "marrow_leak_check_" + hex.EncodeToString(raw[:])
	qDB := pgx.Identifier{dbName}.Sanitize()

	adminConn, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		t.Fatalf("connect admin for leak-check db: %v", err)
	}
	defer func() { _ = adminConn.Close(ctx) }()

	if _, err := adminConn.Exec(ctx, "CREATE DATABASE "+qDB); err != nil {
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}
	t.Cleanup(func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dropCancel()
		c, err := pgx.Connect(dropCtx, adminDSN)
		if err != nil {
			return
		}
		defer func() { _ = c.Close(dropCtx) }()
		_, _ = c.Exec(dropCtx, "DROP DATABASE IF EXISTS "+qDB+" WITH (FORCE)")
	})
	return dsnWithDatabase(t, adminDSN, dbName)
}

func loadTestPubKeys(t *testing.T, packDir string) map[string]ed25519.PublicKey {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(packDir, "pubkeys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var encoded map[string]string
	if err := json.Unmarshal(raw, &encoded); err != nil {
		t.Fatal(err)
	}
	keys := make(map[string]ed25519.PublicKey, len(encoded))
	for id, b64 := range encoded {
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			t.Fatal(err)
		}
		keys[id] = ed25519.PublicKey(b)
	}
	return keys
}

func TestRunPackTest_FailClosedWithoutPubKeys(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	for _, tc := range []struct {
		name string
		keys map[string]ed25519.PublicKey
	}{
		{name: "nil_pubkeys", keys: nil},
		{name: "empty_pubkeys", keys: map[string]ed25519.PublicKey{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, err := RunPackTest(context.Background(), dir, PackTestOptions{
				DSN:     "postgres://marrow:marrow@127.0.0.1:1/marrow?sslmode=disable",
				PubKeys: tc.keys,
			})
			if err != nil {
				t.Fatalf("expected lint fail report, got error: %v", err)
			}
			if rep.Tool != "marrow pack test" || rep.Status != "fail" || !hasDiagCode(rep, "MIGRATION_SIGNATURE_INVALID") {
				t.Fatalf("expected fail with MIGRATION_SIGNATURE_INVALID, got %+v", rep)
			}
		})
	}
}

func TestRunPackTest_UnreachableDSN(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	pubKeys := loadTestPubKeys(t, dir)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_, err := RunPackTest(ctx, dir, PackTestOptions{
		DSN:     "postgres://marrow:marrow@127.0.0.1:1/marrow?sslmode=disable&connect_timeout=1",
		PubKeys: pubKeys,
	})
	if err == nil {
		t.Fatalf("expected non-nil error for unreachable DSN")
	}
}

func TestPG_RunPackTest_ValidFixturesAndNoSchemaLeak(t *testing.T) {
	adminDSN := os.Getenv("MARROW_TEST_PG_DSN")
	if adminDSN == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dsn := createIsolatedLeakCheckDB(t, ctx, adminDSN)

	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	pubKeys := loadTestPubKeys(t, dir)

	rep, err := RunPackTest(ctx, dir, PackTestOptions{DSN: dsn, PubKeys: pubKeys})
	if err != nil {
		t.Fatalf("RunPackTest(net-core-valid) err: %v", err)
	}
	if rep.Tool != "marrow pack test" || rep.Status != "pass" || len(rep.Diagnostics) > 0 {
		t.Fatalf("expected pass report, got %+v", rep)
	}

	// Build a temporary pack with valid and invalid fixture cases.
	packYAML := `api_version: marrow.pack/v1
id: sample.pack
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Node
    fields:
      name: { type: string, plane: intended, required: true }
      role: { type: enum, values: [edge, core], plane: intended, required: true }
      mtu:
        type: int32
        plane: intended
        intended_constraints: { required: true, range: [1500, 9000] }
`
	goodFix := `valid_entities:
  - kind: Node
    fields: { name: "node-1", role: "core", mtu: 9000 }
invalid_entities:
  - kind: Node
    fields: { role: "edge", mtu: 1500 }
    expected_error_code: MISSING_REQUIRED_FIELD
  - kind: Node
    fields: { name: "node-2", role: "edge", mtu: 64 }
    expected_error_code: RANGE_VIOLATION
  - kind: Node
    fields: { name: "node-3", role: "bogus", mtu: 1500 }
    expected_error_code: INVALID_ENUM_VALUE
`
	tmpPack := writeTempPack(t, packYAML, goodFix)
	rep, err = RunPackTest(ctx, tmpPack, PackTestOptions{DSN: dsn})
	if err != nil {
		t.Fatalf("RunPackTest(temp valid fixtures) err: %v", err)
	}
	if rep.Status != "pass" || len(rep.Diagnostics) > 0 {
		t.Fatalf("expected fixture pass, got %+v", rep)
	}

	badFix := `invalid_entities:
  - kind: Node
    fields: { name: "actually-valid", role: "edge", mtu: 1500 }
    expected_error_code: RANGE_VIOLATION
  - kind: Node
    fields: { name: "wrong-code", role: "bogus", mtu: 1500 }
    expected_error_code: RANGE_VIOLATION
`
	badPack := writeTempPack(t, packYAML, badFix)
	rep, err = RunPackTest(ctx, badPack, PackTestOptions{DSN: dsn})
	if err != nil {
		t.Fatalf("RunPackTest(temp bad fixtures) err: %v", err)
	}
	if rep.Status != "fail" || !hasDiagCode(rep, "FIXTURE_INVALID_ENTITY_ACCEPTED") || !hasDiagCode(rep, "FIXTURE_ERROR_CODE_MISMATCH") {
		t.Fatalf("expected both fixture failure codes, got %+v", rep)
	}

	// Verify 0 leaked marrow_test_* schemas remain in pg_namespace.
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()

	var leaked int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_namespace WHERE nspname LIKE 'marrow_test_%'`).Scan(&leaked); err != nil {
		t.Fatal(err)
	}
	if leaked != 0 {
		t.Fatalf("found %d leaked marrow_test_* schemas", leaked)
	}
}

func writeTempPack(t *testing.T, packYAML, fixtureYAML string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pack.yaml"), []byte(packYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	fixDir := filepath.Join(dir, "fixtures")
	if err := os.Mkdir(fixDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixDir, "cases.yaml"), []byte(fixtureYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
