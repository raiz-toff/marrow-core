package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/marrow-nsot/marrow/internal/repocheck"
	"github.com/marrow-nsot/marrow/internal/schema"
)

const repoCheckUsage = "usage: marrow repo check [--root <dir>] [--docs-root <dir>] [--json]"

// RunRepoCheck executes "marrow repo check [--root <dir>] [--docs-root <dir>] [--json]".
// It returns 0 on pass, 1 on gate violations, and 2 on usage or infrastructure errors.
func RunRepoCheck(args []string, stdout, stderr io.Writer) int {
	root, docsRoot, asJSON := ".", "", false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		var err error
		switch {
		case arg == "--json":
			asJSON = true
		case arg == "--root" || strings.HasPrefix(arg, "--root="):
			root, err = parseFlagValue(args, &i, "--root")
		case arg == "--docs-root" || strings.HasPrefix(arg, "--docs-root="):
			docsRoot, err = parseFlagValue(args, &i, "--docs-root")
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "unknown flag %q\n", arg)
			return 2
		default:
			fmt.Fprintf(stderr, "unexpected argument %q\n%s\n", arg, repoCheckUsage)
			return 2
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	if strings.TrimSpace(root) == "" {
		fmt.Fprintln(stderr, "empty --root directory")
		return 2
	}
	if docsRoot == "" {
		docsRoot = filepath.Join(root, "docs", "architecture")
	}

	start := time.Now()
	rep, err := repocheck.RunAll(repocheck.Config{Root: root, DocsRoot: docsRoot})
	if err != nil {
		fmt.Fprintf(stderr, "repo check error: %v\n", err)
		return 2
	}
	elapsed := rep.ElapsedMs
	if elapsed == 0 {
		elapsed = time.Since(start).Milliseconds()
	}
	diags := make([]schema.Diagnostic, 0, len(rep.Diagnostics))
	for _, d := range rep.Diagnostics {
		diags = append(diags, schema.Diagnostic{
			Severity: d.Severity, Code: d.Code, Path: d.Path, ConstraintKind: d.ConstraintKind,
			Message: d.Message, Witness: d.Witness, FixHint: d.FixHint, Retryable: d.Retryable,
		})
	}
	return writeReport(schema.LintReport{Tool: rep.Tool, Status: rep.Status, ElapsedMs: elapsed, Diagnostics: diags}, asJSON, stdout, stderr)
}
