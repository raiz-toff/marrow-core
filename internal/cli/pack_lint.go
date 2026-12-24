package cli

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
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
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw map[string]string
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	keys := make(map[string]ed25519.PublicKey, len(raw))
	for id, encoded := range raw {
		b, ok := decodePubKey(encoded)
		if !ok {
			return nil, fmt.Errorf("key %q is not a valid 32-byte Ed25519 public key", id)
		}
		keys[id] = ed25519.PublicKey(b)
	}
	return keys, nil
}

func decodePubKey(encoded string) ([]byte, bool) {
	s := strings.TrimSpace(encoded)
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
		return b, true
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil && len(b) == ed25519.PublicKeySize {
			return b, true
		}
	}
	return nil, false
}
