package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/marrow-nsot/marrow/internal/schema"
)

// RunPluginVerify executes "marrow plugin verify [--json] <path>".
// It returns 0 on pass, 1 on verification violations, and 2 on usage or I/O errors.
func RunPluginVerify(args []string, stdout, stderr io.Writer) int {
	asJSON := false
	var positional []string

	for _, arg := range args {
		switch {
		case arg == "--json":
			asJSON = true
		case strings.HasPrefix(arg, "-"):
			fmt.Fprintf(stderr, "unknown flag %q\n", arg)
			return 2
		default:
			positional = append(positional, arg)
		}
	}

	if len(positional) != 1 {
		fmt.Fprintln(stderr, "usage: marrow plugin verify [--json] <path>")
		return 2
	}

	report, err := schema.VerifyPluginPath(positional[0])
	if err != nil {
		fmt.Fprintf(stderr, "plugin verify error: %v\n", err)
		return 2
	}
	return writeReport(report, asJSON, stdout, stderr)
}
