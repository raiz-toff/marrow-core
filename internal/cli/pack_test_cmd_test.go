package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/schema"
)

func TestRunPackTest_FlagValidationExitsTwo(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	missingKeys := filepath.Join(t.TempDir(), "missing-pubkeys.json")

	cases := []struct {
		name string
		args []string
	}{
		{"no args", nil},
		{"too many positionals", []string{"--ephemeral-pg18", dir, dir}},
		{"missing both dsn and ephemeral", []string{dir}},
		{"both dsn and ephemeral", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--ephemeral-pg18", dir}},
		{"empty dsn equals with ephemeral", []string{"--dsn=", "--ephemeral-pg18", dir}},
		{"empty dsn value", []string{"--dsn=", dir}},
		{"missing dsn value", []string{"--dsn"}},
		{"missing workspace value", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--workspace"}},
		{"empty workspace equals", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--workspace=", dir}},
		{"whitespace workspace value", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--workspace", "   ", dir}},
		{"nonexistent workspace dir", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--pubkeys", filepath.Join(dir, "pubkeys.json"), "--workspace", filepath.Join(t.TempDir(), "missing-ws"), dir}},
		{"missing pubkeys value", []string{"--pubkeys"}},
		{"unknown flag", []string{"--bogus", dir}},
		{"missing pubkeys file", []string{"--dsn", "postgres://127.0.0.1:5432/marrow", "--pubkeys", missingKeys, dir}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := RunPackTest(tc.args, &out, &errBuf)
			if code != 2 {
				t.Fatalf("expected exit 2, got %d; stdout=%q stderr=%q", code, out.String(), errBuf.String())
			}
			if errBuf.Len() == 0 {
				t.Fatalf("expected error message on stderr")
			}
		})
	}
}

func TestRunPackTest_LivePG(t *testing.T) {
	dsn := os.Getenv("MARROW_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("MARROW_TEST_PG_DSN not set")
	}

	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	pubKeys := filepath.Join(dir, "pubkeys.json")

	t.Run("valid with pubkeys json exits 0", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunPackTest([]string{"--dsn", dsn, "--pubkeys", pubKeys, "--json", dir}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
		var rep schema.LintReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, out.String())
		}
		if rep.Tool != "marrow pack test" || rep.Status != "pass" || len(rep.Diagnostics) != 0 {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})

	t.Run("without pubkeys fails closed exit 1", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		code := RunPackTest([]string{"--dsn=" + dsn, dir}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), "MIGRATION_SIGNATURE_INVALID") {
			t.Fatalf("expected MIGRATION_SIGNATURE_INVALID, got stdout=%s", out.String())
		}
	})

	t.Run("unreachable port exits 2", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()

		badDSN := fmt.Sprintf("postgres://marrow:marrow@127.0.0.1:%d/marrow?sslmode=disable&connect_timeout=2", port)
		var out, errBuf bytes.Buffer
		code := RunPackTest([]string{"--dsn", badDSN, "--pubkeys", pubKeys, dir}, &out, &errBuf)
		if code != 2 {
			t.Fatalf("expected exit 2, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
	})

	t.Run("cross-pack workspace flag and sibling discovery exit 0", func(t *testing.T) {
		ws := t.TempDir()
		dcimDir := filepath.Join(ws, "packs", "net-dcim")
		bgpDir := filepath.Join(ws, "packs", "net-bgp")
		if err := os.MkdirAll(dcimDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(bgpDir, "fixtures"), 0o755); err != nil {
			t.Fatal(err)
		}
		dcimYAML := "api_version: marrow.pack/v1\nid: net.dcim\nversion: 1.0.0\nkernel_api_range: \">=1.0.0 <2.0.0\"\nschema_kinds:\n  - name: Device\n    fields:\n      hostname: { type: string, plane: intended, required: true }\n"
		bgpYAML := "api_version: marrow.pack/v1\nid: net.bgp\nversion: 1.0.0\nkernel_api_range: \">=1.0.0 <2.0.0\"\ndependencies:\n  - { id: net.dcim, version_range: \"^1.0.0\" }\nschema_kinds:\n  - name: PeerAspect\n    fields:\n      device_id: { type: entity_ref, target_kind: \"net.dcim.Device\", plane: intended, required: true }\n      asn: { type: int64, plane: intended, required: true }\n    constraints:\n      - id: one_peer_per_device\n        primitive: unique_tuple\n        enforcement: write_time_invariant\n        scope: []\n        fields: [device_id]\n"
		fixYAML := "valid_entities:\n  - kind: net.dcim.Device\n    entity_id: \"01950000-0000-7000-8000-000000000001\"\n    fields: { hostname: \"spine-01\" }\n  - kind: PeerAspect\n    fields: { device_id: \"01950000-0000-7000-8000-000000000001\", asn: 65001 }\ninvalid_entities:\n  - kind: PeerAspect\n    expected_error_code: CONSTRAINT_VIOLATION\n    fields: { device_id: \"01950000-0000-7000-8000-000000000001\", asn: 65002 }\n"
		if err := os.WriteFile(filepath.Join(dcimDir, "pack.yaml"), []byte(dcimYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bgpDir, "pack.yaml"), []byte(bgpYAML), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bgpDir, "fixtures", "cases.yaml"), []byte(fixYAML), 0o644); err != nil {
			t.Fatal(err)
		}

		for _, cliArgs := range [][]string{
			{"--dsn", dsn, "--workspace", ws, "--json", bgpDir},
			{"--dsn=" + dsn, "--workspace=" + ws, "--json", bgpDir},
			{"--dsn", dsn, "--json", bgpDir},
		} {
			var out, errBuf bytes.Buffer
			code := RunPackTest(cliArgs, &out, &errBuf)
			if code != 0 {
				t.Fatalf("args=%v expected exit 0, got %d; stdout=%s stderr=%s", cliArgs, code, out.String(), errBuf.String())
			}
		}
	})
}
