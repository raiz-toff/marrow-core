package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/marrow-nsot/marrow/internal/kernel"
	"github.com/marrow-nsot/marrow/internal/schema"
)

func writeCLITestFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", p, err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}

func cliPluginDigest(indexJS string) string {
	s := sha256.Sum256([]byte(indexJS))
	h := sha256.New()
	h.Write([]byte("index.js\x00" + hex.EncodeToString(s[:]) + "\n"))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func writeCLIWorkerPlugin(t *testing.T, dir, id, ver, code string, ops []string) {
	t.Helper()
	writeCLITestFile(t, filepath.Join(dir, "ui", "index.js"), code)
	dig := cliPluginDigest(code)
	opsJSON, _ := json.Marshal(ops)
	manifest := fmt.Sprintf(`ui_extensions:
  - id: %s
    version: %s
    sdk_protocol_range: "^1.0"
    entrypoint:
      tier: declarative_worker
      asset_bundle: "ui"
      bundle_digest: %q
      index: "index.js"
      csp: "default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'"
    slots:
      - { slot_id: "entity.summary_card", target_kinds: ["net.dcim.Device"], label: "Card" }
    requested_capabilities:
      operations: %s
      schema_kinds: ["net.dcim.Device"]
      planes: ["intended"]
      clipboard_write: false
`, id, ver, dig, string(opsJSON))
	writeCLITestFile(t, filepath.Join(dir, "plugin.yaml"), manifest)
}

func scopedTestDSN(t *testing.T, dsn, schemaName string) string {
	return testDSNWithSearchPath(t, dsn, schemaName, true)
}

func strictSchemaTestDSN(t *testing.T, dsn, schemaName string) string {
	return testDSNWithSearchPath(t, dsn, schemaName, false)
}

func testDSNWithSearchPath(t *testing.T, dsn, schemaName string, includePublic bool) string {
	t.Helper()
	qSchema, err := kernel.QuoteIdentifier(schemaName)
	if err != nil {
		t.Fatal(err)
	}
	sp := qSchema
	if includePublic {
		sp = qSchema + ",public"
	}
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		q := u.Query()
		q.Set("search_path", sp)
		u.RawQuery = q.Encode()
		return u.String()
	}
	return dsn + " search_path='" + sp + "'"
}

func runSyncJSON(t *testing.T, args ...string) (int, schema.LintReport, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := RunWorkspaceSync(append(args, "--json"), &out, &errBuf)
	var rep schema.LintReport
	if out.Len() > 0 {
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("decode LintReport JSON: %v (raw=%s)", err, out.String())
		}
	}
	return code, rep, errBuf.String()
}

func TestWorkspaceSyncCLI_OfflineLockfileCapabilityRelockAndCheck(t *testing.T) {
	ws := t.TempDir()
	noSys := filepath.Join(t.TempDir(), "no-sys")

	// Cross-pack net.dcim <- dcim.poe (short target_kind in net.dcim + cross-pack entity_ref in dcim.poe).
	writeCLITestFile(t, filepath.Join(ws, "packs", "dcim", "pack.yaml"), `api_version: marrow.pack/v1
id: net.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
  - name: Device
    fields:
      hostname: { type: string, plane: intended, required: true }
      rack_id: { type: entity_ref, target_kind: "Rack", plane: intended, required: true }
`)
	writeCLITestFile(t, filepath.Join(ws, "packs", "poe", "pack.yaml"), `api_version: marrow.pack/v1
id: dcim.poe
version: 0.1.0
kernel_api_range: ">=1.0.0 <2.0.0"
dependencies:
  - id: net.dcim
    version_range: "^1.0.0"
schema_kinds:
  - name: BudgetAspect
    fields:
      device_id: { type: entity_ref, target_kind: "net.dcim.Device", plane: intended, required: true }
      watts: { type: int32, plane: intended }
`)
	writeCLIWorkerPlugin(t, filepath.Join(ws, "plugins", "card"), "org/dcim-card", "0.1.0", "self.onmessage=()=>{};", []string{"read_entities"})

	lockPath := filepath.Join(ws, "extensions.lock.yaml")

	// 1. Read-only --check fails with LOCKFILE_MISSING and does not create lockfile.
	code, rep, _ := runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--check")
	if code != 1 || len(rep.Diagnostics) == 0 || rep.Diagnostics[0].Code != "LOCKFILE_MISSING" {
		t.Fatalf("expected LOCKFILE_MISSING exit=1, got code=%d rep=%+v", code, rep)
	}
	if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
		t.Fatal("--check must not create extensions.lock.yaml")
	}

	// 2. Sync without --approve-capabilities blocks on plugin capabilities.
	code, rep, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys)
	if code != 1 || len(rep.Diagnostics) == 0 || rep.Diagnostics[0].Code != "CAPABILITY_WIDENING_BLOCKED" {
		t.Fatalf("expected CAPABILITY_WIDENING_BLOCKED, got code=%d rep=%+v", code, rep)
	}

	// 3. Sync with --approve-capabilities writes canonical snake_case extensions.lock.yaml; --check passes.
	code, rep, stderr := runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--approve-capabilities")
	if code != 0 || rep.Status != "pass" {
		t.Fatalf("approved sync failed: code=%d rep=%+v stderr=%s", code, rep, stderr)
	}
	lockRaw, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read lockfile: %v", err)
	}
	if !strings.Contains(string(lockRaw), "schema_kinds:") || !strings.Contains(string(lockRaw), "clipboard_write:") {
		t.Fatalf("expected snake_case capability keys in lockfile:\n%s", string(lockRaw))
	}
	code, rep, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--check")
	if code != 0 || rep.Status != "pass" {
		t.Fatalf("--check after sync failed: code=%d rep=%+v", code, rep)
	}

	// 4. Local authoring edit at unchanged version 0.1.0 -> LOCKFILE_DIGEST_MISMATCH until --relock.
	writeCLIWorkerPlugin(t, filepath.Join(ws, "plugins", "card"), "org/dcim-card", "0.1.0", "self.onmessage=(e)=>{void e;};", []string{"read_entities"})
	code, rep, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--approve-capabilities")
	if code != 1 || len(rep.Diagnostics) == 0 || rep.Diagnostics[0].Code != "LOCKFILE_DIGEST_MISMATCH" {
		t.Fatalf("expected LOCKFILE_DIGEST_MISMATCH without --relock, got code=%d rep=%+v", code, rep)
	}
	code, rep, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--relock")
	if code != 0 || rep.Status != "pass" {
		t.Fatalf("--relock failed: code=%d rep=%+v", code, rep)
	}

	// 5. Embedded-only (--workspace="") skips lockfile creation cleanly; bad flags & DSN redaction return exit 2.
	emptyDir := t.TempDir()
	code, rep, _ = runSyncJSON(t, "--workspace=", "--system-dir", noSys)
	if code != 0 || rep.Status != "pass" {
		t.Fatalf("embedded-only sync failed: code=%d rep=%+v", code, rep)
	}
	if entries, _ := os.ReadDir(emptyDir); len(entries) != 0 {
		t.Fatalf("unexpected files written: %v", entries)
	}

	var out, errBuf bytes.Buffer
	if c := RunWorkspaceSync([]string{"--workspace", ws, "--system-dir", noSys, "--approve-capabilities", "--dsn", "postgres://marrow:topSecretSyncPW!@127.0.0.1:1/marrow?sslmode=disable"}, &out, &errBuf); c != 2 {
		t.Fatalf("expected exit 2 on unreachable DSN, got %d", c)
	}
	if strings.Contains(errBuf.String(), "topSecretSyncPW") {
		t.Fatalf("DSN password leaked to stderr: %s", errBuf.String())
	}
}

func TestPG_WorkspaceSyncCLI_CheckReadOnlyAndAdditiveDDLSync(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	tempStore, ts, err := kernel.OpenTempSchemaStore(ctx, dsn)
	if err != nil {
		t.Fatalf("OpenTempSchemaStore: %v", err)
	}
	tempStore.Close()
	t.Cleanup(func() {
		_ = kernel.DropTempSchema(context.Background(), ts)
	})
	scopedDSN := scopedTestDSN(t, ts.DSN, ts.Name)

	ws := t.TempDir()
	noSys := filepath.Join(t.TempDir(), "no-sys")
	packFile := filepath.Join(ws, "packs", "dcim", "pack.yaml")
	writeCLITestFile(t, packFile, `api_version: marrow.pack/v1
id: net.dcim
version: 1.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
`)

	// Sync offline lockfile first so --check isolates PostgreSQL read-only detection on unbootstrapped schema.
	if code, rep, stderr := runSyncJSON(t, "--workspace", ws, "--system-dir", noSys); code != 0 {
		t.Fatalf("offline lockfile sync failed: %+v stderr=%s", rep, stderr)
	}

	// 1. --check against unbootstrapped temp schema reports WORKSPACE_DDL_UNAPPLIED and MUST NOT bootstrap tables!
	code, rep, _ := runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--dsn", scopedDSN, "--check")
	if code != 1 || len(rep.Diagnostics) == 0 || rep.Diagnostics[0].Code != "WORKSPACE_DDL_UNAPPLIED" {
		t.Fatalf("expected WORKSPACE_DDL_UNAPPLIED on unbootstrapped DB, got code=%d rep=%+v", code, rep)
	}
	verifyStore, err := kernel.OpenPGStore(ctx, strictSchemaTestDSN(t, ts.DSN, ts.Name))
	if err != nil {
		t.Fatal(err)
	}
	if _, kErr := verifyStore.ListActiveKinds(ctx); !kernel.IsSQLState(kErr, "42P01") {
		verifyStore.Close()
		t.Fatalf("--check mutated unbootstrapped database! ListActiveKinds err=%v", kErr)
	}
	verifyStore.Close()

	// 2. Live sync bootstraps and applies net.dcim.Rack; subsequent --check passes!
	code, rep, stderr := runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--dsn", scopedDSN)
	if code != 0 || rep.Status != "pass" {
		t.Fatalf("live workspace sync failed: code=%d rep=%+v stderr=%s", code, rep, stderr)
	}
	code, rep, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--dsn", scopedDSN, "--check")
	if code != 0 || rep.Status != "pass" {
		t.Fatalf("--check after live sync failed: code=%d rep=%+v", code, rep)
	}

	// 3. Add nullable column site on net.dcim.Rack (v1.1.0): --check flags WORKSPACE_DDL_UNAPPLIED, sync applies it!
	writeCLITestFile(t, packFile, `api_version: marrow.pack/v1
id: net.dcim
version: 1.1.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: Rack
    fields:
      name: { type: string, plane: intended, required: true }
      site: { type: string, plane: intended }
`)
	if code, _, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys); code != 0 {
		t.Fatal("offline lock update for v1.1.0 failed")
	}
	code, rep, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--dsn", scopedDSN, "--check")
	if code != 1 || len(rep.Diagnostics) == 0 || rep.Diagnostics[0].Code != "WORKSPACE_DDL_UNAPPLIED" {
		t.Fatalf("expected WORKSPACE_DDL_UNAPPLIED for additive column, got code=%d rep=%+v", code, rep)
	}
	code, rep, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--dsn", scopedDSN)
	if code != 0 || rep.Status != "pass" {
		t.Fatalf("additive column sync failed: code=%d rep=%+v", code, rep)
	}
	code, rep, _ = runSyncJSON(t, "--workspace", ws, "--system-dir", noSys, "--dsn", scopedDSN, "--check")
	if code != 0 || rep.Status != "pass" {
		t.Fatalf("--check after additive column sync failed: code=%d rep=%+v", code, rep)
	}
}
