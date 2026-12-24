package repocheck

import (
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTempFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

func newTempRepo(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	docs := filepath.Join(root, "docs", "architecture")
	writeTempFile(t, root, "go.mod", "module example.com/testmod\n\ngo 1.23.4\n")
	writeTempFile(t, root, "AGENTS.md", "# Test Agent Contract\n\nKeep code minimal.\n")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatalf("mkdir docs: %v", err)
	}
	return root, docs
}

func hasCode(report Report, code string) bool {
	for _, d := range report.Diagnostics {
		if d.Code == code {
			return true
		}
	}
	return false
}

func TestGOV02_StructuralImplements(t *testing.T) {
	t.Run("zero_impl_fails", func(t *testing.T) {
		root, docs := newTempRepo(t)
		writeTempFile(t, root, "internal/kernel/store.go", "package kernel\n\ntype Reader interface { ReadID() string }\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if !hasCode(rep, "GOV_02_SINGLE_IMPL_INTERFACE") {
			t.Fatalf("expected GOV_02_SINGLE_IMPL_INTERFACE, got %+v", rep.Diagnostics)
		}
	})

	t.Run("one_pointer_impl_in_sibling_pkg_fails", func(t *testing.T) {
		root, docs := newTempRepo(t)
		writeTempFile(t, root, "internal/kernel/store.go", "package kernel\n\ntype Reader interface { ReadID() string }\n")
		writeTempFile(t, root, "internal/api/impl.go", "package api\n\ntype MemReader struct{}\nfunc (*MemReader) ReadID() string { return \"x\" }\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if !hasCode(rep, "GOV_02_SINGLE_IMPL_INTERFACE") {
			t.Fatalf("expected GOV_02_SINGLE_IMPL_INTERFACE, got %+v", rep.Diagnostics)
		}
	})

	t.Run("two_impls_pass", func(t *testing.T) {
		root, docs := newTempRepo(t)
		writeTempFile(t, root, "internal/kernel/store.go", `package kernel

type Reader interface { ReadID() string }
type A struct{}
func (A) ReadID() string { return "a" }
type B struct{}
func (*B) ReadID() string { return "b" }
`)
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if hasCode(rep, "GOV_02_SINGLE_IMPL_INTERFACE") {
			t.Fatalf("unexpected GOV_02 diagnostic: %+v", rep.Diagnostics)
		}
	})

	t.Run("ratified_seam_with_one_impl_passes", func(t *testing.T) {
		root, docs := newTempRepo(t)
		writeTempFile(t, root, "internal/kernel/store.go", `package kernel

type KernelStore interface { Ping() error }
type PGStore struct{}
func (*PGStore) Ping() error { return nil }
`)
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if hasCode(rep, "GOV_02_SINGLE_IMPL_INTERFACE") {
			t.Fatalf("unexpected GOV_02 diagnostic for ratified seam: %+v", rep.Diagnostics)
		}
	})

	t.Run("empty_and_constraint_interfaces_pass", func(t *testing.T) {
		root, docs := newTempRepo(t)
		writeTempFile(t, root, "internal/kernel/types.go", `package kernel

type AnyVal interface{}
type IntLike interface { ~int | ~int64 }
`)
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if hasCode(rep, "GOV_02_SINGLE_IMPL_INTERFACE") {
			t.Fatalf("unexpected GOV_02 diagnostic for empty/constraint interface: %+v", rep.Diagnostics)
		}
	})
}

func TestGOV03_JunkDirectories(t *testing.T) {
	root, docs := newTempRepo(t)
	writeTempFile(t, root, "internal/utils/a.go", "package utils\n")
	writeTempFile(t, root, "helpers/b.go", "package helpers\n")
	rep, err := RunAll(Config{Root: root, DocsRoot: docs})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, d := range rep.Diagnostics {
		if d.Code == "GOV_03_JUNK_DIRECTORY" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("expected 2 GOV_03 diagnostics, got %d: %+v", count, rep.Diagnostics)
	}
}

func TestGOV05_ImportDAG(t *testing.T) {
	t.Run("upward_import_fails", func(t *testing.T) {
		root, docs := newTempRepo(t)
		writeTempFile(t, root, "internal/api/h.go", "package api\n")
		writeTempFile(t, root, "internal/kernel/k.go", "package kernel\nimport _ \"example.com/testmod/internal/api\"\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if !hasCode(rep, "GOV_05_IMPORT_DAG_VIOLATION") {
			t.Fatalf("expected GOV_05_IMPORT_DAG_VIOLATION, got %+v", rep.Diagnostics)
		}
	})

	t.Run("unknown_layer_fails", func(t *testing.T) {
		root, docs := newTempRepo(t)
		writeTempFile(t, root, "internal/mystery/m.go", "package mystery\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if !hasCode(rep, "GOV_05_UNKNOWN_LAYER") {
			t.Fatalf("expected GOV_05_UNKNOWN_LAYER, got %+v", rep.Diagnostics)
		}
	})

	t.Run("allowed_import_passes", func(t *testing.T) {
		root, docs := newTempRepo(t)
		writeTempFile(t, root, "internal/kernel/k.go", "package kernel\nfunc Ping() {}\n")
		writeTempFile(t, root, "internal/api/h.go", "package api\nimport \"example.com/testmod/internal/kernel\"\nfunc Run() { kernel.Ping() }\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if hasCode(rep, "GOV_05_IMPORT_DAG_VIOLATION") || hasCode(rep, "GOV_05_UNKNOWN_LAYER") {
			t.Fatalf("unexpected GOV_05 diagnostic: %+v", rep.Diagnostics)
		}
	})
}

func TestGOV07_RawSQL(t *testing.T) {
	t.Run("wildcard_in_kernel_fails", func(t *testing.T) {
		root, docs := newTempRepo(t)
		badQ := "`" + "SEL" + "ECT * FR" + "OM entities`"
		writeTempFile(t, root, "internal/kernel/q.go", "package kernel\nvar q = "+badQ+"\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if !hasCode(rep, "GOV_07_SELECT_STAR") {
			t.Fatalf("expected GOV_07_SELECT_STAR, got %+v", rep.Diagnostics)
		}
	})

	t.Run("raw_sql_outside_kernel_fails", func(t *testing.T) {
		root, docs := newTempRepo(t)
		badQ := "`" + "INS" + "ERT IN" + "TO foo VALUES (1)`"
		writeTempFile(t, root, "internal/api/q.go", "package api\nvar q = "+badQ+"\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if !hasCode(rep, "GOV_07_RAW_SQL_OUTSIDE_KERNEL") {
			t.Fatalf("expected GOV_07_RAW_SQL_OUTSIDE_KERNEL, got %+v", rep.Diagnostics)
		}
	})

	t.Run("explicit_columns_in_kernel_pass", func(t *testing.T) {
		root, docs := newTempRepo(t)
		okQ := "`" + "SEL" + "ECT id FR" + "OM foo`"
		writeTempFile(t, root, "internal/kernel/q.go", "package kernel\nvar q = "+okQ+"\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		if hasCode(rep, "GOV_07_SELECT_STAR") || hasCode(rep, "GOV_07_RAW_SQL_OUTSIDE_KERNEL") {
			t.Fatalf("unexpected GOV_07 diagnostic: %+v", rep.Diagnostics)
		}
	})
}

func TestGOV10_DocLineCaps(t *testing.T) {
	root, docs := newTempRepo(t)
	writeTempFile(t, root, "AGENTS.md", strings.Repeat("Rule.\n", 150))
	writeTempFile(t, root, "docs/architecture/DESIGN.md", strings.Repeat("Rule.\n", 181))
	writeTempFile(t, root, "docs/architecture/ARCHITECTURE.md", strings.Repeat("Rule.\n", 251))
	rep, err := RunAll(Config{Root: root, DocsRoot: docs})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, d := range rep.Diagnostics {
		if d.Code == "GOV_10_DOC_LINE_CAP" {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("expected 3 GOV_10 diagnostics, got %d: %+v", count, rep.Diagnostics)
	}
}

func TestGOV11_GoIdentifiersAndProse(t *testing.T) {
	t.Run("banned_go_identifiers_fail", func(t *testing.T) {
		root, docs := newTempRepo(t)
		tName := "Branch" + "Man" + "ager"
		fName := "orch" + "estratorInit"
		writeTempFile(t, root, "internal/kernel/bad.go", "package kernel\ntype "+tName+" struct{}\nfunc "+fName+"() {}\n")
		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, d := range rep.Diagnostics {
			if d.Code == "GOV_11_BANNED_IDENTIFIER" {
				count++
			}
		}
		if count != 2 {
			t.Fatalf("expected 2 GOV_11_BANNED_IDENTIFIER diagnostics, got %d: %+v", count, rep.Diagnostics)
		}
	})

	t.Run("prose_length_and_banned_terms", func(t *testing.T) {
		root, docs := newTempRepo(t)
		banned := "seam" + "less"
		longDoc := "# Title\n\n" +
			"This sentence has one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen twenty twenty-one twenty-two words.\n\n" +
			"The tool is " + banned + " here.\n\n" +
			"Backticked `" + banned + "` passes cleanly.\n\n" +
			"| Col1 | Col2 |\n| :--- | :--- |\n| " + strings.Repeat("word ", 30) + "| ok |\n\n" +
			"```text\n" + strings.Repeat("code ", 35) + "\n```\n"
		writeTempFile(t, root, "docs/architecture/spec.md", longDoc)
		writeTempFile(t, root, "docs/architecture/rfcs/01.md", strings.Repeat("word ", 35)+".\n")
		writeTempFile(t, root, "docs/architecture/research.md", strings.Repeat("word ", 35)+".\n")

		rep, err := RunAll(Config{Root: root, DocsRoot: docs})
		if err != nil {
			t.Fatal(err)
		}
		longCount := 0
		termCount := 0
		for _, d := range rep.Diagnostics {
			switch d.Code {
			case "GOV_11_SENTENCE_TOO_LONG":
				longCount++
			case "GOV_11_BANNED_PROSE_TERM":
				termCount++
			}
		}
		if longCount != 1 {
			t.Fatalf("expected 1 GOV_11_SENTENCE_TOO_LONG, got %d: %+v", longCount, rep.Diagnostics)
		}
		if termCount != 1 {
			t.Fatalf("expected 1 GOV_11_BANNED_PROSE_TERM, got %d: %+v", termCount, rep.Diagnostics)
		}
	})
}

func TestGOV02_MissingGoToolchainFailsClosed(t *testing.T) {
	root, _ := newTempRepo(t)
	writeTempFile(t, root, "internal/kernel/ext.go", "package kernel\nimport _ \"example.com/missing/dep\"\n")
	fset := token.NewFileSet()
	pkgs, err := parseWorkspacePackages(root, "example.com/testmod", fset)
	if err != nil {
		t.Fatal(err)
	}
	_, err = checkGOV02InterfacesWithExports(root, "example.com/testmod", fset, pkgs, map[string]string{}, false)
	if err == nil {
		t.Fatal("expected error when go toolchain is unavailable and external import fails resolution")
	}
	if !strings.Contains(err.Error(), "example.com/missing/dep") {
		t.Fatalf("expected unresolved import in error, got %v", err)
	}
}

func TestGOV10_SiblingPrefixDocsRoot(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	docs := filepath.Join(parent, "repo-docs")
	writeTempFile(t, root, "go.mod", "module example.com/testmod\n\ngo 1.23.4\n")
	writeTempFile(t, root, "AGENTS.md", "# Test Agent Contract\n\nKeep code minimal.\n")
	writeTempFile(t, docs, "ARCHITECTURE.md", strings.Repeat("Rule.\n", 251))

	if isWithinDir(docs, root) {
		t.Fatalf("expected sibling dir %q not to be within %q", docs, root)
	}
	rep, err := RunAll(Config{Root: root, DocsRoot: docs})
	if err != nil {
		t.Fatal(err)
	}
	if !hasCode(rep, "GOV_10_DOC_LINE_CAP") {
		t.Fatalf("expected GOV_10_DOC_LINE_CAP for sibling docsRoot, got %+v", rep.Diagnostics)
	}
}

func TestRepoSelfCheck(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	docs := filepath.Join(root, "docs", "architecture")
	rep, err := RunAll(Config{Root: root, DocsRoot: docs})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Diagnostics) > 0 {
		t.Fatalf("marrow-core failed self-check (%d diagnostics): %+v", len(rep.Diagnostics), rep.Diagnostics)
	}
}
