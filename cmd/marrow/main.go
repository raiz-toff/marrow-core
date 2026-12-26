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
	if len(args) >= 3 && args[0] == "auth" && args[1] == "bot" && args[2] == "add" {
		os.Exit(cli.RunAuthBotAdd(args[3:], os.Stdout, os.Stderr))
	}
	if len(args) >= 2 && args[0] == "auth" {
		if args[1] == "revoke" {
			os.Exit(cli.RunAuthRevoke(args[2:], os.Stdout, os.Stderr))
		}
		os.Exit(api.RunAuthCLI(args[1:], os.Stdout, os.Stderr))
	}
	if len(args) >= 2 {
		switch args[0] + " " + args[1] {
		case "init pack":
			os.Exit(cli.RunInitPack(args[2:], os.Stdout, os.Stderr))
		case "init plugin":
			os.Exit(cli.RunInitPlugin(args[2:], os.Stdout, os.Stderr))
		case "init theme":
			os.Exit(cli.RunInitTheme(args[2:], os.Stdout, os.Stderr))
		case "extension build":
			os.Exit(cli.RunExtensionBuild(args[2:], os.Stdout, os.Stderr))
		case "extension sign":
			os.Exit(cli.RunExtensionSign(args[2:], os.Stdout, os.Stderr))
		case "extension dev":
			os.Exit(api.RunExtensionDevCLI(args[2:], os.Stdout, os.Stderr))
		case "extension add":
			os.Exit(cli.RunExtensionAdd(args[2:], os.Stdout, os.Stderr))
		case "extension remove":
			os.Exit(cli.RunExtensionRemove(args[2:], os.Stdout, os.Stderr))
		case "extension list":
			os.Exit(cli.RunExtensionList(args[2:], os.Stdout, os.Stderr))
		case "extension search":
			os.Exit(cli.RunExtensionSearch(args[2:], os.Stdout, os.Stderr))
		case "db maintenance":
			os.Exit(cli.RunDBMaintenance(args[2:], os.Stdout, os.Stderr))
		case "db rotate-restore-epoch":
			os.Exit(cli.RunDBRotateRestoreEpoch(args[2:], os.Stdout, os.Stderr))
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
		case "workspace upgrade":
			os.Exit(cli.RunWorkspaceUpgrade(args[2:], os.Stdout, os.Stderr))
		case "ownership cutover":
			os.Exit(cli.RunOwnershipCutover(args[2:], os.Stdout, os.Stderr))
		case "audit verify":
			os.Exit(cli.RunAuditVerify(args[2:], os.Stdout, os.Stderr))
		case "data import":
			os.Exit(cli.RunDataImport(args[2:], os.Stdout, os.Stderr))
		case "data export":
			os.Exit(cli.RunDataExport(args[2:], os.Stdout, os.Stderr))
		}
	}
	fmt.Fprintln(os.Stderr, "usage:")
	fmt.Fprintln(os.Stderr, "  marrow init pack [--out <dir>] [--json] <id>")
	fmt.Fprintln(os.Stderr, "  marrow init plugin --tier=worker|webview [--out <dir>] [--json] <id>")
	fmt.Fprintln(os.Stderr, "  marrow init theme [--out <dir>] [--json] <id>")
	fmt.Fprintln(os.Stderr, "  marrow extension build [--out <file.tar.gz>] [--json] <dir>")
	fmt.Fprintln(os.Stderr, "  marrow extension sign --key <file> --key-id <id> [--json] <path>")
	fmt.Fprintln(os.Stderr, "  marrow extension add <ref> [--workspace <dir>] [--pubkeys <file>] [--approve-capabilities] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow extension remove <id> [--workspace <dir>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow extension list [--workspace <dir>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow extension search [<query>] --catalog <path-or-https-url> [--kind pack|plugin|theme] [--pubkeys <file>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow db maintenance [--dsn <url>] [--bloat-threshold 40] [--dry-run] [--gc] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow db rotate-restore-epoch [--dsn <url>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow extension dev [--addr 127.0.0.1:8090] [--fixtures <file.yaml>] <dir>")
	fmt.Fprintln(os.Stderr, "  marrow pack lint [--json] [--pubkeys <file>] <path>")
	fmt.Fprintln(os.Stderr, "  marrow pack test (--dsn <url> | --ephemeral-pg18) [--pubkeys <file>] [--json] <dir>")
	fmt.Fprintln(os.Stderr, "  marrow plugin verify [--json] <path>")
	fmt.Fprintln(os.Stderr, "  marrow repo check [--root <dir>] [--docs-root <dir>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow workspace sync [--workspace <dir>] [--dsn <url>] [--pubkeys <file>] [--approve-capabilities] [--relock] [--check] [--with-starter-packs] [--lock-timeout 5s] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow workspace upgrade --dsn <url> --migration <file> [--workspace <dir>] [--pubkeys <file>] [--batch-size 500] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow data import --url <url> --branch <id> [--create-branch <name>] [--format yaml|ndjson|csv] [--kind <kind_id>] [--namespace <uuid>] --file <path>")
	fmt.Fprintln(os.Stderr, "  marrow data export --url <url> --branch <id> --kind <kind_id> [--format yaml|ndjson|csv] [--namespace <uuid>] [--out <path>]")
	fmt.Fprintln(os.Stderr, "  marrow ownership cutover [--dsn <url>] --kind <pack.Kind> --from <principal_id> [--to <principal_id> | --release] [--namespace <uuid>] [--entity-id <uuid>] [--eq <field=value>] [--fields <f1,f2>] [--principal <operator_id>] [--rationale <text>] [--idempotency-key <key>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow audit verify [--dsn <url>] [--branch <id>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow auth lint [--acl <file>] [--json]")
	fmt.Fprintln(os.Stderr, "  marrow auth login [--url <url>] [--dsn <url>] --principal <id> [--acl <file>] [--signing-key <file>]")
	fmt.Fprintln(os.Stderr, "  marrow auth grant --acl <file> --principal <id> --role <role>")
	fmt.Fprintln(os.Stderr, "  marrow auth bot add --dsn <url> --principal <rcn_*> --pubkey <file>")
	fmt.Fprintln(os.Stderr, "  marrow auth revoke --dsn <url> --principal <id>")
	fmt.Fprintln(os.Stderr, "  marrow auth mint-break-glass --dsn <url> --signing-key <file> --principal <id> --rationale <text> [--ttl 15m]")
	fmt.Fprintln(os.Stderr, "  marrow serve --dsn <url> [--paseto-key <file>] [--signing-key <file>] [--acl <file>] [--catalog <file>] [--immutable-extensions] [--plugin-sandbox-origin <origin>] [--oidc-issuer <url>] [--oidc-client-id <id>] [--oidc-auth-url <url>] [--oidc-token-url <url>] [--oidc-jwks-url <url>] [--oidc-redirect-url <url>] [--iap-header <hdr>] [--iap-issuer <iss>] [--iap-audience <aud>] [--iap-jwks-url <url>] [--tls-cert <file>] [--tls-key <file>] [--tls-client-ca <file>] [--addr 127.0.0.1:8080] [--pubkeys <file>] [--cursor-keys <file>] [--workspace <dir>] [--ui-dir <dir>] [--sync-ddl] [--mcp-enable] [--outbox-enable] [--gc-interval 5m] [--session-idle-timeout 30m]")
	fmt.Fprintln(os.Stderr, "  marrow mcp --dsn <url> --paseto-key <file> [--token <paseto>] [--workspace <dir>] [--pubkeys <file>] [--cursor-keys <file>]")
	os.Exit(2)
}
