# Marrow Core Architecture Codemap (`ARCHITECTURE.md`)

**Status:** Accepted Baseline (`ADR-0019`)
**Line Cap:** `<= 250` lines (`GOV-10`).
**Enforcement:** CI verifies this one-way import DAG via Go `internal/` visibility and `depguard` (`GOV-05`).
**Product Thesis:** Modular kernel underneath; curated, instrument-grade UX on top; AI-guided extensibility at every seam.

---

## 1. Repository Directory Ownership

No `utils/`, `helpers/`, `common/`, or `misc/` directories are permitted anywhere in `marrow` (`GOV-03`).
Each function lives inside the domain package that owns its invariant.

| Path | Owning Module | Invariant / Responsibility |
| :--- | :--- | :--- |
| `cmd/marrow/` | Entrypoint | Wires flags, config, signal shutdown, HTTP/gRPC listeners, and CLI subcommands. |
| `internal/kernel/` | `KernelStore` | PostgreSQL 18 `pgx/v5` pool (`PrepareConn` `ddl_epoch` sync), Branch overlay SQL, 4 Constraint Slot Tables, `pool_leases`, Drift, Provenance, `security_audit_log`, `auth_principals`, `auth_credentials`, `principal_ui_prefs`, `namespaces`, `outbox_events`, `idempotency_keys`, bounded GC. |
| `internal/schema/` | `SchemaPackRegistry` | `marrow.pack/v1`, `marrow.theme/v1`, and `marrow.catalog/v1` parsers, Ed25519 signature verifier, `.tar.gz`/OCI bundle checks, `sensitivity` tags, semver delta classifier, `ui_hints` / `blueprints` / `secret_ref` validator, Migration Bundle runner. |
| `internal/cel/` | `CelEvaluator` | `cel-go` compiler, `checker.CostEstimator` (`<= 10000`), bounded `ref()`/`incoming()`/`outgoing()`/`sum()` host bindings. |
| `internal/auth/` | `AuthGate` | Pluggable Auth Adapters, `marrow.acl/v1` policy loader, PASETO `v4.public` verifier, `revoked_principals`, `actor_id` delegation, Capability scope checks, `namespace_id` authorization. |
| `internal/ownership/` | `OwnershipGate` | Plane ownership checks (`intended`, `observed`, `paired`), `managed_fields` attribution, `207` per-plane auth split, lock-time `entity_filter`. |
| `internal/mcp/` | Agent Control Surface | Fixed 13-method progressive-disclosure MCP/JSON-RPC handler, token/byte budgets, default `untrusted_observed` stripping, retry-loop hash ring. |
| `internal/api/` | HTTP / SSE Transport | OpenAPI 3.1 HTTP/JSON + SSE v1 baseline, OIDC/IAP/mTLS edge auth, Reconciler ingest, outbox polling + `pg_notify`, `GET /v1/extensions/catalog`, auth/namespaces/preferences/upgrades/reload routes, Profile 1/2 sandbox serving, `embed.FS` Host Shell. |
| `internal/cli/` | Contributor CLIs | `init pack`, `init plugin`, `pack lint`, `plugin verify`, `pack test`, `auth`, `audit verify`, `data`, `extension`, `workspace upgrade`, and `repo check`. |
| `web/` | Core Host Shell | Single-primitive zinc-neutral React shell (`DESIGN.md`), 6 zero-plugin views, `HostSdkBridge`, `DeclarativeRenderer`, `TokenSyncService`. Built into `internal/api/static/` for `embed.FS`. |
| `internal/repocheck/` | `repocheck` | Stdlib-only `go/types` + `go/ast` checks enforcing `GOV-01`–`GOV-11` (single-impl interfaces, junk folders, raw SQL/`SELECT *`, ASD-STE100). |
| `tools/repocheck/` | CI Wrapper | Thin CLI wrapper invoking `internal/repocheck` for standalone CI runs. |

---

## 2. Strict One-Way Package Import DAG (`GOV-05`)

Arrows mean **"may import"**. Cycles and upward imports fail CI immediately.

```mermaid
flowchart TD
  CMD["cmd/marrow"] --> API["internal/api"]
  CMD --> MCP["internal/mcp"]
  CMD --> CLI["internal/cli"]

  API --> AUTH["internal/auth"]
  API --> OWN["internal/ownership"]
  API --> SCHEMA["internal/schema"]
  API --> KERNEL["internal/kernel"]

  MCP --> AUTH
  MCP --> OWN
  MCP --> SCHEMA
  MCP --> KERNEL
  MCP --> CEL["internal/cel"]

  CLI --> SCHEMA
  CLI --> KERNEL
  CLI --> CEL
  CLI --> REPOCHECK["internal/repocheck"]
  TOOL["tools/repocheck"] --> REPOCHECK

  OWN --> AUTH
  OWN --> KERNEL
  SCHEMA --> CEL
  SCHEMA --> KERNEL
  AUTH --> KERNEL
```

### Hard Layer Rules
- `internal/kernel` imports **zero** other `internal/*` packages. It depends only on Go stdlib and `pgx/v5`.
- `internal/cel` imports **zero** database, HTTP, MCP, or UI packages.
- `internal/repocheck` imports **zero** other `internal/*` packages. It depends only on the Go standard library.
- `tools/repocheck` imports only `internal/repocheck` and the Go standard library.
- `internal/schema` never imports `internal/auth`, `internal/api`, or `internal/mcp`.
- `internal/api` and `internal/mcp` never bypass `internal/kernel` to run direct SQL queries.
- `web/` communicates with the Go binary strictly through typed HTTP/JSON APIs generated from one OpenAPI contract.

### Trade-Offs (Principle 8)
- Embedding `go/types` and `go/ast` adds ~3 MB to the static binary. That stays within `ADR-0019`'s 25–40 MB budget.
- In exchange, `marrow repo check` runs offline without shelling out to `go run`.

---

## 3. Ratified Seams (`GOV-02` Allowlist)

Only these seams justify interfaces in v1. Do not add 1:1 wrapper interfaces elsewhere:

| Seam Name | Package | Contract Source | Purpose |
| :--- | :--- | :--- | :--- |
| `KernelStore` | `internal/kernel` | `ADR-0001`, `data-model.md` | Isolates PostgreSQL 18 storage from API/MCP/CLI callers (also enables optional read-replica router). |
| `ValidatorSeam` / `TransformSeam` | `internal/schema` | `ADR-0003`, `extension-seam.md` | Reserved v1 seam for CEL now and optional post-v1 Wasm (`ADR-0013`). |
| `OutboxSinkAdapter` | `internal/api` | `ADR-0003`, `extension-seam.md` | Optional post-v1 external event sink (`ADR-0014`). |
| `PolicyEvaluatorSeam` | `internal/mcp` | `ADR-0004`, `agent-safety-surface.md` | Defaults to `internal/cel`; optional post-v1 external policy engine (`ADR-0015`). |
| `marrow.ui.sdk/v1` | `web/` | `ADR-0005`, `ui-extensibility.md` | Browser `MessageChannel` seam separating the Host Shell from Tier A/B UI Extensions. |

---

## 4. CLI Subcommand Surface

| Command | Mode | Purpose |
| :--- | :--- | :--- |
| `marrow serve` | Runtime | Boots the single binary serving API, MCP, outbox polling, GC loop, and embedded Host Shell. |
| `marrow init pack <id>` | Scaffold | Generates minimal `pack.yaml`, `ui_hints`, fixture tests, and 6-field `SKILL.md`. |
| `marrow init plugin --tier=worker\|webview <id>` | Scaffold | Generates typed `@marrow/ui-sdk` stub, CSP-compliant build config, and 6-field `SKILL.md`. |
| `marrow pack lint <dir> [--json]` | Offline (`< 200 ms`) | Validates manifest, planes, `secret_ref`, `ui_hints`, `blueprints`, and static CEL cost. |
| `marrow plugin verify <dir> [--json]` | Offline (`< 200 ms`) | Validates slot manifest, digest/size caps, CSP, and Profile 2 `ArrayBuffer` rules. |
| `marrow pack test <dir> [--dsn \| --ephemeral-pg18]` | Live PG 18 | Compiles and tests fixtures and Migration Bundles inside a rolled-back Branch. |
| `marrow auth` | Control Plane | Manages auth adapters, credentials, policy reloads, and OS-local break-glass tokens. |
| `marrow audit verify` | Audit Gate | Verifies SHA-256 hash chains across `provenance_records` and `security_audit_log`. |
| `marrow data import\|export` | Branch Data | Stages bulk imports onto Branches and exports scoped Branch snapshots. |
| `marrow db maintenance\|rotate-restore-epoch` | Live PG 18 | Runs slot bloat reindexing, 90-day Drift GC, and `restore_epoch` PITR rotation. |
| `marrow extension` | Extensions | Installs, verifies, enables, disables, or reloads signed UI Extensions and Theme Packs. |
| `marrow extension search` | Catalog Seam | Queries configured `marrow.catalog/v1` registries for signed packs, plugins, and themes. |
| `marrow workspace upgrade` | Live PG 18 | Executes signed Migration Bundles and reports cutover progress or violations. |
| `marrow repo check` | CI Gate | Executes `GOV-01`–`GOV-11` anti-bloat, import-DAG, SQL, and ASD-STE100 checks. |

---

## 5. Single-Binary Runtime Topology

```text
+-------------------------------------------------------------------+
|                        marrow (Go binary)                         |
|  HTTP/gRPC API + MCP (13 methods) + embed.FS React Host Shell     |
|  cel-go evaluator + PASETO v4.public auth + bounded GC goroutine  |
+-----------------------------+-------------------------------------+
                              | pgx/v5 (PrepareConn ddl_epoch sync)
                              v
+-------------------------------------------------------------------+
|              PostgreSQL 18 (single stateful store)                |
|  btree_gist + pg_catalog.inet_ops + pure indexed_walk + outbox    |
+-------------------------------------------------------------------+
```

No external event queue, graph database, vector index, cache daemon, or secret vault runs inside the base deployment (`FR-05`).
