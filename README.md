# Marrow Core

Marrow Core is a branch-first Network and Infrastructure Source of Truth (NSoT) kernel written in Go over PostgreSQL 18.
It separates Intended and Observed state, enforces write-time domain invariants and cost-bounded CEL gates, and embeds a zero-plugin React Host Shell.

## Requirements

- Go `>= 1.26` (`cmd/marrow` embeds prebuilt static UI assets; Node is not required to compile Go)
- PostgreSQL `18` (required for `marrow serve`, `marrow pack test`, and live integration tests)
- Node.js `>= 24` and `npm` (required only when modifying `web/`)

## Build and Verify

```bash
# Build the standalone binary
go build -o marrow ./cmd/marrow

# Run offline unit tests and architectural governance checks
go test -count=1 ./...
./marrow repo check --root . --docs-root docs/architecture --json

# Run full race-enabled suite against live PostgreSQL 18
MARROW_TEST_PG_DSN="postgres://user:pass@127.0.0.1:5432/marrow?sslmode=disable" \
  go test -race -count=1 ./...
```

Rebuild the embedded Host Shell after editing `web/`:

```bash
cd web
npm ci
npm run lint:css && npm run typecheck && npm test && npm run build
```

## CLI Surface

| Command | Purpose |
| :--- | :--- |
| `marrow serve --dsn <url> --paseto-key <keyring.json> [--workspace <dir>] [--mcp-enable]` | Start HTTP API, embedded Host Shell, optional `/mcp` endpoint, and background GC |
| `marrow pack lint [--pubkeys <file>] [--json] <dir\|archive>` | Validate a `marrow.pack/v1` Schema Pack and signed migrations offline |
| `marrow pack test --dsn <url> [--pubkeys <file>] [--json] <dir>` | Execute Schema Pack fixtures inside an isolated ephemeral PostgreSQL 18 schema |
| `marrow plugin verify [--json] <dir\|plugin.yaml>` | Verify a Tier A Worker or Tier B Profile 2 UI Extension bundle offline |
| `marrow init pack <id>` / `marrow init plugin --tier=<worker\|webview> <id>` | Scaffold a lint-clean Schema Pack or UI Extension starter |
| `marrow repo check [--root <dir>] [--docs-root <dir>] [--json]` | Enforce import DAG, symbol caps, SQL boundaries, and prose governance (`GOV-01`–`GOV-11`) |

## Repository Layout

- `cmd/marrow/` — Single-binary CLI entrypoint.
- `internal/kernel/` — PostgreSQL 18 branching overlay, constraint slots, 3-way merge, drift, proposals, and outbox.
- `internal/schema/` & `internal/cel/` — `marrow.pack/v1` DDL compiler, cost-bounded CEL evaluator, and plugin verifier.
- `internal/auth/` & `internal/ownership/` — PASETO `v4.public` capability verification and field-owner gates.
- `internal/api/` & `internal/mcp/` — HTTP transport, workspace overlay, CSP asset server, and 13-tool MCP safety surface.
- `web/` — CAD-blueprint React Host Shell, 6 schema-driven views, and `marrow.ui.sdk/v1` sandbox hosts.
- `docs/architecture/` — Ratified [Constitution](docs/architecture/constitution.md), [Architecture](docs/architecture/ARCHITECTURE.md), [Design System](docs/architecture/DESIGN.md), [Data Model](docs/architecture/data-model.md), ADRs, and contracts.

## Documentation

- [Quickstart](docs/quickstart.md) — Boot PostgreSQL 18, mint a PASETO `v4.public` token, run `marrow serve`, and merge a Branch.
- [Schema Packs, UI Extensions & Overlays](docs/guides/packs-and-plugins.md) — Author `marrow.pack/v1` packs, 1:1 Sidecar Aspects, Tier A/B plugins, and `ui/{theme,views}.yaml`.
- [CLI, HTTP API & MCP Reference](docs/reference/cli-and-api.md) — Complete CLI flags, `/v1/*` endpoints, redaction rules, and the 13-tool `/mcp` surface.
- [Milestones & Roadmap](docs/milestones.md) — Verified `M0`–`M5` engineering slices and `M6`–`M8` path to `v1.0` GA.
- [Architecture & ADRs](docs/architecture/ARCHITECTURE.md) — Modular monolith DAG, [Constitution](docs/architecture/constitution.md), [Design System](docs/architecture/DESIGN.md), and [Data Model](docs/architecture/data-model.md).

## License

Licensed under the [Apache License, Version 2.0](LICENSE).
