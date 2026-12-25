package main

import (
	"fmt"
	"os"

	"github.com/marrow-nsot/marrow/internal/api"
	"github.com/marrow-nsot/marrow/internal/cli"
	"github.com/marrow-nsot/marrow/internal/mcp"
)

func main() {
	args := os.Args[1:]
	if len(args) >= 1 && args[0] == "serve" {
		os.Exit(api.RunServeCLIWithActiveView(args[1:], os.Stdout, os.Stderr, mcp.NewHTTPHandlerWithActiveView))
	}
	if len(args) >= 1 && args[0] == "mcp" {
		os.Exit(mcp.RunMCPCLI(args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(args) >= 2 {
		switch args[0] + " " + args[1] {
		case "init pack":
			os.Exit(cli.RunInitPack(args[2:], os.Stdout, os.Stderr))
		case "init plugin":
			os.Exit(cli.RunInitPlugin(args[2:], os.Stdout, os.Stderr))
		case "pack lint":
			os.Exit(cli.RunPackLint(args[2:], os.Stdout, os.Stderr))
		case "pack test":
			os.Exit(cli.RunPackTest(args[2:], os.Stdout, os.Stderr))
		case "plugin verify":
			os.Exit(cli.RunPluginVerify(args[2:], os.Stdout, os.Stderr))
		case "repo check":
			os.Exit(cli.RunRepoCheck(args[2:], os.Stdout, os.Stderr))
		case "workspace sync":
			os.Exit(cli.RunWorkspaceSync(args[2:], os.Stdout, os.Stderr))
		case "ownership cutover":
			os.Exit(cli.RunOwnershipCutover(args[2:], os.Stdout, os.Stderr))
		}
	}
	fmt.Fprintln(os.Stderr, "usage:")
	fmt.Fprintln(os.Stderr, "  marrow init pack [--out <dir>] [--json] <id>")
	fmt.Fprintln(os.Stderr, "  marrow init plugin --tier=worker|webview [--out <dir>] [--json] <id>")
	fmt.Fprintln(os.Stderr, "  marrow pack lint [--json] [--pubkeys <file>] <path>")
	fmt.Fprintln(os.Stderr, "  marrow pack test (--dsn <url> | --ephemeral-pg18) [--pubkeys <file>] [--json] <dir>")
	fmt.Fprintln(os.Stderr, "  marrow plugin verify [--json] <path>")
	fmt.Fprintln(os.Stderr, "  marrow repo check [--root <dir>] [--docs-root <dir>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow workspace sync [--workspace <dir>] [--dsn <url>] [--pubkeys <file>] [--approve-capabilities] [--relock] [--check] [--lock-timeout 5s] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow ownership cutover [--dsn <url>] --kind <pack.Kind> --from <principal_id> [--to <principal_id> | --release] [--namespace <uuid>] [--entity-id <uuid>] [--eq <field=value>] [--fields <f1,f2>] [--principal <operator_id>] [--rationale <text>] [--idempotency-key <key>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow serve --dsn <url> --paseto-key <file> [--addr 127.0.0.1:8080] [--pubkeys <file>] [--cursor-keys <file>] [--workspace <dir>] [--ui-dir <dir>] [--sync-ddl] [--mcp-enable] [--outbox-enable] [--gc-interval 5m]")
	fmt.Fprintln(os.Stderr, "  marrow mcp --dsn <url> --paseto-key <file> [--token <paseto>] [--workspace <dir>] [--pubkeys <file>] [--cursor-keys <file>]")
	os.Exit(2)
}
