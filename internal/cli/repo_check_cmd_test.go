package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marrow-nsot/marrow/internal/schema"
)

func TestRunRepoCheck_PassFailAndInfraError(t *testing.T) {
	t.Run("real repo passes exit 0 with empty diagnostics json", func(t *testing.T) {
		root := filepath.Join("..", "..")
		docsRoot := filepath.Join(root, "docs", "architecture")
		var out, errBuf bytes.Buffer
		code := RunRepoCheck([]string{"--root", root, "--docs-root", docsRoot, "--json"}, &out, &errBuf)
		if code != 0 {
			t.Fatalf("expected exit 0, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
		if !strings.Contains(out.String(), `"diagnostics": []`) && !strings.Contains(out.String(), `"diagnostics":[]`) {
			t.Fatalf("expected empty diagnostics array, got: %s", out.String())
		}
		var rep schema.LintReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, out.String())
		}
		if rep.Tool != "marrow repo check" || rep.Status != "pass" || len(rep.Diagnostics) != 0 {
			t.Fatalf("unexpected report: %+v", rep)
		}
	})

	t.Run("violation exits 1 with json diagnostics", func(t *testing.T) {
		tmp := t.TempDir()
		if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module example.com/test\n\ngo 1.23\n"), 0o644); err != nil {
			t.Fatalf("write go.mod: %v", err)
		}
		if err := os.Mkdir(filepath.Join(tmp, "utils"), 0o755); err != nil {
			t.Fatalf("mkdir utils: %v", err)
		}
		if err := os.WriteFile(filepath.Join(tmp, "utils", "x.go"), []byte("package utils\n"), 0o644); err != nil {
			t.Fatalf("write x.go: %v", err)
		}
		docsDir := filepath.Join(tmp, "docs", "architecture")
		if err := os.MkdirAll(docsDir, 0o755); err != nil {
			t.Fatalf("mkdir docs: %v", err)
		}
		if err := os.WriteFile(filepath.Join(docsDir, "ARCHITECTURE.md"), []byte("# Architecture\n"), 0o644); err != nil {
			t.Fatalf("write ARCHITECTURE.md: %v", err)
		}

		var out, errBuf bytes.Buffer
		code := RunRepoCheck([]string{"--root=" + tmp, "--json"}, &out, &errBuf)
		if code != 1 {
			t.Fatalf("expected exit 1, got %d; stdout=%s stderr=%s", code, out.String(), errBuf.String())
		}
		var rep schema.LintReport
		if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, out.String())
		}
		if rep.Status != "fail" || len(rep.Diagnostics) == 0 {
			t.Fatalf("expected fail diagnostics, got %+v", rep)
		}
	})

	t.Run("usage and missing go.mod infra errors exit 2", func(t *testing.T) {
		cases := [][]string{
			{"--unknown"},
			{"--root"},
			{"--docs-root"},
			{"extra"},
			{"--root", t.TempDir()},
		}
		for _, args := range cases {
			var out, errBuf bytes.Buffer
			if code := RunRepoCheck(args, &out, &errBuf); code != 2 {
				t.Fatalf("args=%v expected exit 2, got %d; stderr=%s", args, code, errBuf.String())
			}
		}
	})
}
