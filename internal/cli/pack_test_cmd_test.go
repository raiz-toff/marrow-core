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
}
