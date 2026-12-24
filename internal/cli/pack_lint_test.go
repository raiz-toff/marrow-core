package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/schema"
)

func TestRunPackLint_ValidJSONAndPubKeys(t *testing.T) {
	dir := filepath.Join("..", "..", "testdata", "packs", "net-core-valid")
	pubKeys := filepath.Join(dir, "pubkeys.json")
	var out, errBuf bytes.Buffer

	code := RunPackLint([]string{"--json", "--pubkeys", pubKeys, dir}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}

	var rep schema.LintReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON envelope: %v\n%s", err, out.String())
	}
	if rep.Tool != "marrow pack lint" || rep.Status != "pass" || len(rep.Diagnostics) != 0 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if rep.ElapsedMs >= 200 {
		t.Fatalf("expected < 200 ms, got %d ms", rep.ElapsedMs)
	}
}

func TestRunPackLint_InvalidExitsOneAndHumanFormat(t *testing.T) {
	badFile := filepath.Join("..", "..", "testdata", "packs", "invalid", "unsigned-migration.yaml")
	var out, errBuf bytes.Buffer

	code := RunPackLint([]string{badFile}, &out, &errBuf)
	if code != 1 {
		t.Fatalf("expected exit 1, got %d; stderr=%s stdout=%s", code, errBuf.String(), out.String())
	}
	if !strings.Contains(out.String(), "UNSIGNED_MIGRATION_RULE") {
		t.Fatalf("expected UNSIGNED_MIGRATION_RULE in output: %s", out.String())
	}
}

func TestRunPackLint_MissingPathExitsTwo(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := RunPackLint([]string{"--json", "does-not-exist"}, &out, &errBuf)
	if code != 2 {
		t.Fatalf("expected exit 2, got %d", code)
	}
}
