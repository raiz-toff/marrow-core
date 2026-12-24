package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/marrow-nsot/marrow/internal/repocheck"
)

func main() {
	rootFlag := flag.String("root", ".", "Go module root directory containing go.mod")
	docsFlag := flag.String("docs-root", "docs/architecture", "Architecture docs directory (relative to --root or absolute)")
	jsonFlag := flag.Bool("json", false, "Emit structured JSON diagnostics")
	flag.Parse()

	rootAbs, err := filepath.Abs(*rootFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid --root path: %v\n", err)
		os.Exit(2)
	}
	docsAbs := *docsFlag
	if !filepath.IsAbs(docsAbs) {
		docsAbs = filepath.Join(rootAbs, docsAbs)
	}
	docsAbs = filepath.Clean(docsAbs)

	info, err := os.Stat(rootAbs)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(os.Stderr, "root directory not readable: %s\n", rootAbs)
		os.Exit(2)
	}

	start := time.Now()
	report, err := repocheck.RunAll(repocheck.Config{
		Root:     rootAbs,
		DocsRoot: docsAbs,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "repocheck execution failed: %v\n", err)
		os.Exit(2)
	}
	report.ElapsedMs = time.Since(start).Milliseconds()

	if *jsonFlag {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(os.Stderr, "failed to encode JSON output: %v\n", err)
			os.Exit(2)
		}
	} else {
		for _, d := range report.Diagnostics {
			fmt.Printf("[%s] %s: %s (hint: %s)\n", d.ConstraintKind, d.Path, d.Message, d.FixHint)
		}
		if report.Status == "pass" {
			fmt.Printf("PASS (0 errors, %d ms)\n", report.ElapsedMs)
		} else {
			fmt.Printf("FAIL (%d errors, %d ms)\n", len(report.Diagnostics), report.ElapsedMs)
		}
	}

	if report.Status != "pass" {
		os.Exit(1)
	}
}
