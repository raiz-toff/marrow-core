package schema

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// LintPath validates a Schema Pack directory or a single pack/migration YAML file.
func LintPath(target string, opts LintOptions) (LintReport, error) {
	start := time.Now()
	report := LintReport{
		Tool:        "marrow pack lint",
		Status:      "pass",
		Diagnostics: []Diagnostic{},
	}

	info, err := os.Stat(target)
	if err != nil {
		return report, fmt.Errorf("stat %s: %w", target, err)
	}

	diags := []Diagnostic{}
	if info.IsDir() {
		packFile := filepath.Join(target, "pack.yaml")
		raw, err := os.ReadFile(packFile)
		if err != nil {
			return report, fmt.Errorf("read %s: %w", packFile, err)
		}
		diags = append(diags, lintPackBytes("pack.yaml", raw)...)

		migDir := filepath.Join(target, "migrations")
		if entries, err := os.ReadDir(migDir); err == nil {
			var names []string
			for _, e := range entries {
				ext := filepath.Ext(e.Name())
				if !e.IsDir() && (ext == ".yaml" || ext == ".yml") {
					names = append(names, e.Name())
				}
			}
			sort.Strings(names)
			for _, name := range names {
				rawMig, err := os.ReadFile(filepath.Join(migDir, name))
				if err != nil {
					return report, fmt.Errorf("read migration %s: %w", name, err)
				}
				diags = append(diags, lintMigrationBytes("migrations/"+name, rawMig, opts)...)
			}
		}
	} else {
		raw, err := os.ReadFile(target)
		if err != nil {
			return report, fmt.Errorf("read %s: %w", target, err)
		}
		label := filepath.Base(target)
		switch peekAPIVersion(raw) {
		case "marrow.migration/v1":
			diags = append(diags, lintMigrationBytes(label, raw, opts)...)
		default:
			diags = append(diags, lintPackBytes(label, raw)...)
		}
	}

	sort.Slice(diags, func(i, j int) bool {
		if diags[i].Path != diags[j].Path {
			return diags[i].Path < diags[j].Path
		}
		if diags[i].Code != diags[j].Code {
			return diags[i].Code < diags[j].Code
		}
		return diags[i].Message < diags[j].Message
	})

	if diags == nil {
		diags = []Diagnostic{}
	}
	report.Diagnostics = diags
	if len(diags) > 0 {
		report.Status = "fail"
	}
	report.ElapsedMs = time.Since(start).Milliseconds()
	return report, nil
}

func lintPackBytes(fileLabel string, raw []byte) []Diagnostic {
	var p packManifest
	diags := decodeYAMLStrict(fileLabel, raw, &p, true)
	if hasBlockingParseError(diags) {
		return diags
	}
	return append(diags, validatePack(fileLabel, &p)...)
}

func lintMigrationBytes(fileLabel string, raw []byte, opts LintOptions) []Diagnostic {
	var m migrationBundle
	diags := decodeYAMLStrict(fileLabel, raw, &m, false)
	if hasBlockingParseError(diags) {
		return diags
	}
	return append(diags, validateMigration(fileLabel, &m, opts)...)
}

func hasBlockingParseError(diags []Diagnostic) bool {
	for _, d := range diags {
		switch d.Code {
		case "YAML_SIZE_LIMIT_EXCEEDED", "YAML_SYNTAX_ERROR", "YAML_ALIAS_BOMB", "MANIFEST_UNKNOWN_FIELD":
			return true
		}
	}
	return false
}
