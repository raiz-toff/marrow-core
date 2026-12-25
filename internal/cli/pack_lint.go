package cli

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/marrow-nsot/marrow/internal/schema"
)

// RunPackLint executes "marrow pack lint [--json] [--pubkeys <file>] <path>".
// It returns 0 on pass, 1 on lint violations, and 2 on usage or I/O errors.
func RunPackLint(args []string, stdout, stderr io.Writer) int {
	asJSON := false
	pubKeysPath := ""
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			asJSON = true
		case arg == "--pubkeys":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "missing file path for --pubkeys")
				return 2
			}
			i++
			pubKeysPath = args[i]
		case strings.HasPrefix(arg, "--pubkeys="):
			pubKeysPath = strings.TrimPrefix(arg, "--pubkeys=")
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "unknown flag %q\n", arg)
			return 2
		default:
			positional = append(positional, arg)
		}
	}

	if len(positional) != 1 {
		fmt.Fprintln(stderr, "usage: marrow pack lint [--json] [--pubkeys <file>] <path>")
		return 2
	}

	opts := schema.LintOptions{}
	if pubKeysPath != "" {
		keys, err := loadPubKeys(pubKeysPath)
		if err != nil {
			fmt.Fprintf(stderr, "failed to load --pubkeys: %v\n", err)
			return 2
		}
		opts.PubKeys = keys
		opts.RequirePubKeys = true
	}

	report, err := schema.LintPath(positional[0], opts)
	if err != nil {
		fmt.Fprintf(stderr, "lint error: %v\n", err)
		return 2
	}

	return writeReport(report, asJSON, stdout, stderr)
}

func writeReport(report schema.LintReport, asJSON bool, stdout, stderr io.Writer) int {
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(stderr, "failed to encode JSON output: %v\n", err)
			return 2
		}
	} else {
		for _, d := range report.Diagnostics {
			fmt.Fprintf(stdout, "[%s] %s: %s (hint: %s)\n", d.Code, d.Path, d.Message, d.FixHint)
		}
		if report.Status == "pass" {
			fmt.Fprintf(stdout, "PASS (0 errors, %d ms)\n", report.ElapsedMs)
		} else {
			fmt.Fprintf(stdout, "FAIL (%d errors, %d ms)\n", len(report.Diagnostics), report.ElapsedMs)
		}
	}

	if report.Status != "pass" {
		return 1
	}
	return 0
}

func loadPubKeys(path string) (map[string]ed25519.PublicKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return nil, err
	}
	return schema.ParseEd25519Keyring(data)
}
