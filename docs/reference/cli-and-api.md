# CLI, HTTP API, and MCP Reference

## 1. CLI Commands and Exit Codes

All CLI commands exit `0` on pass, `1` on schema/plugin/governance violations, and `2` on invalid flags or I/O errors. Pass `--json` on verification commands for deterministic machine-readable diagnostics (`"diagnostics": []` on pass).

| Command | Flags | Description |
| :--- | :--- | :--- |
| `marrow init pack <id>` | `[--out <dir>] [--json]` | Scaffold a lint-clean `marrow.pack/v1` pack (`<id>` dotted lowercase, e.g. `net.core`). |
| `marrow init plugin <id>` | `--tier=worker\|webview [--out <dir>] [--json]` | Scaffold a verified Tier A Worker or Tier B Profile 2 Webview starter (`<id>` supports `org/name` or dotted IDs). |
| `marrow pack lint <path>` | `[--pubkeys <file>] [--json]` | Validate a pack directory or `.tar(.gz)` archive and verify Ed25519 migration signatures when `--pubkeys` is set. |
| `marrow pack test <dir>` | `(--dsn <url> \| --ephemeral-pg18) [--pubkeys <file>] [--json]` | Compile pack DDL into an isolated temporary PostgreSQL 18 schema and run `fixtures/*.yaml`. |
| `marrow plugin verify <path>` | `[--json]` | Verify manifest capabilities, bundle SHA-256 digests, size caps (`8 MiB` file / `32 MiB` total), CSP, and forbidden globals. |
| `marrow repo check` | `[--root <dir>] [--docs-root <dir>] [--json]` | Enforce `GOV-01`–`GOV-11` architecture invariants (`ARCHITECTURE.md` import DAG, symbol caps, SQL boundary, doc caps, ASD-STE100). |
| `marrow serve` | `--dsn <url> --paseto-key <file> [--addr 127.0.0.1:8080] [--pubkeys <file>] [--cursor-keys <file>] [--workspace <dir>] [--mcp-enable] [--outbox-enable] [--gc-interval 5m]` | Run HTTP API, embedded Host Shell, `/ext/*` CSP asset server, optional `/mcp` JSON-RPC 2.0 endpoint, and background slot/outbox GC. |

### Keyring File Formats
- **`--paseto-key` / `--pubkeys` (`<= 1 MiB` JSON, 32-byte Ed25519 public keys only; private keys rejected):**
  `[{"kid": "k1", "public_key": "<64-hex or base64>"}]` (also accepts `{"keys": [...]}` or `{"k1": "<hex|base64>"}`).
- **`--cursor-keys` (`<= 1 MiB` JSON, `>= 32`-byte HMAC-SHA256 secrets; optional — `marrow serve` mints a shared startup key when omitted):**
  `[{"kid": "c1", "secret_hex": "<64+ hex>", "not_before": "...", "not_after": "..."}]` (or `secret_base64`).

---

## 2. HTTP Endpoints

All `/v1/*` routes require `Authorization: Bearer <PASETO v4.public token>` and emit `Cache-Control: no-store` and `X-Content-Type-Options: nosniff`.

### Static, Health, and Sandbox Routes (Outside `/v1/` Bearer Middleware)

| Method & Path | Auth | Purpose |
| :--- | :--- | :--- |
| `GET /readyz`, `HEAD /readyz` | None | Liveness/readiness JSON probe (`200 {"status":"ok"}`). |
| `GET /`, `GET /assets/*` | None | Embedded React Host Shell (`script-src 'self'; worker-src 'self'; style-src 'self'`). |
| `GET /ext/worker/{slug}/*` | None | Verified Tier A Worker bundle (`connect-src 'none'; worker-src 'none'`). |
| `GET /ext/iframe/{slug}/*` | None | Verified Tier B Profile 2 bundle (`sandbox allow-scripts allow-forms` + per-response 128-bit CSPRNG script nonce on HTML). |
| `POST /mcp` | Per-call PASETO | Optional MCP JSON-RPC 2.0 endpoint (mounted when `--mcp-enable` is passed). |

### `/v1/*` Kernel API Routes

| Method & Path | Required Operation(s) | Purpose |
| :--- | :--- | :--- |
| `GET /v1/ui/bootstrap` | `read` or `ui.bootstrap` | Caller-filtered Kind catalog, 1:1 `sidecar_aspects`, theme/view overrides, and verified plugins with `granted_capabilities`. |
| `GET /v1/kinds` | `read` | Active `schema_kind_registry` table descriptors filtered by `AllowsReadScope`. |
| `GET /v1/branches` | `read` | List visible Branches (`0` = `main` + overlay branches). |
| `POST /v1/branches` | `branch.open`, `write`, or `commit` | Fork a new overlay Branch (`{"name": "b/change-1", "parent_branch_id": 0}`). |
| `GET /v1/branches/{id}` | `read` | Fetch Branch snapshot watermarks and status. |
| `POST /v1/branches/{id}/abort` | `branch.abort`, `write`, or `commit` | Abort an open Branch (`id > 0`) and release active pool leases. |
| `GET /v1/branches/{id}/entities` | `read` or `entity.query` | Keyset-paginated overlay read (`?kind=<id>&limit=50&cursor=<tok>&eq.<field>=<val>`). Rejects `eq.` on `secret_ref` fields. |
| `GET /v1/branches/{id}/entities/{kind}/{entity_id}` | `read` or `entity.query` | Single-entity Intended + Observed overlay read with `managed_fields` locks. |
| `POST /v1/branches/{id}/mutations` | `branch.patch`, `write`, or `commit` | Stage Intended-plane `create`/`update`/`delete` mutations on `id > 0` (`id == 0` rejected with `DIRECT_MAIN_WRITE_FORBIDDEN`). |
| `GET /v1/branches/{id}/neighborhood` | `read` or `graph.neighborhood` | Bounded overlay traversal (`max_hops <= 2` default / `<= 4` ceiling, `max_entities <= 200`, `max_relations <= 500`). |
| `GET /v1/branches/{id}/diff` | `read` or `branch.diff` | Redacted 3-way field and relation delta (`?target=0`). |
| `POST /v1/branches/{id}/validate-merge` | `read`, `branch.diff`, or `merge` | Lock-safe `DryRunMerge` returning conflicts and Trace A schema deltas. |
| `POST /v1/branches/{id}/rebase` | `rebase`, `rebase_branch`, `write`, or `commit` | Rebase an open Branch onto the current target head. |
| `POST /v1/branches/{id}/merge` | `merge`, `branch.merge`, `write`, or `commit` | Atomic 3-way merge (`agent` principals targeting `0` rejected with `403 DIRECT_MAIN_WRITE_FORBIDDEN`). |
| `GET /v1/branches/{id}/drift` | `read` or `drift.list` | Open Intended-vs-Observed Drift records filtered by `SchemaScopes` and `FieldMask`. |
| `POST /v1/branches/{id}/drift/adopt` | `drift.adopt`, `branch.patch`, `write`, or `commit` | Copy selected `observed_value` fields into `intended` on a staging Branch while preserving active constraint slots. |
| `GET /v1/branches/{id}/proposal` | `read`, `proposal.get`, or `proposal.submit` | Fetch active Proposal and `external_checks` for Branch `{id}`. |
| `POST /v1/branches/{id}/proposal` | `propose`, `proposal.submit`, `write`, or `commit` | Create or update a Proposal targeting `target_branch_id`. |
| `GET /v1/proposals/{id}` | `read` or `proposal.get` | Fetch Proposal `{id}` after verifying Branch authorization. |
| `GET /v1/proposals/{id}/checks` | `read`, `proposal.get`, or `check.list` | List External Checks with `stale: true` flagged when `snapshot_id` predates Branch head. |
| `POST /v1/proposals/{id}/checks` | `check.report`, `write`, or `commit` | Record an External Check (`summary <= 256` bytes, `required_for_merge`). |
| `GET /v1/branches/{id}/provenance` | `read` or `provenance.list` | List recent `provenance_records` (`limit <= 50`) for Branch `{id}`. |
| `GET /v1/provenance/{id}` | `read` | Read a single `provenance_records` entry. |
| `POST /v1/provenance/{id}/revert` | `revert`, `branch.patch`, `write`, or `commit` | Stage an Intended-plane inverse revert onto a Branch (`force: true` requires `human` with `revert:force`; returns `409 REVERT_CONFLICT` witnesses on newer overwrites). |
| `POST /v1/pools/allocate` | `pool.allocate_next`, `write`, or `commit` | Allocate next free CIDR or integer range lease against live `main@head` + Branch slots + active leases. |
| `DELETE /v1/branches/{id}/leases/{lease_id}` | `write` or `commit` | Release an active pool lease on Branch `{id}`. |
| `POST /v1/ingest` | `ingest`, `write`, or `commit` | Reconciler Observed-plane telemetry ingestion and automatic Drift detection. |

### Redaction Guarantees
- **`secret_ref` Always Masked:** Every read, diff, drift, provenance, error witness, and `slog` entry masks `secret_ref` values to `<scheme>://…/<leaf>#<6hex>` for **all** callers (`human`, `agent`, `reconciler`).
- **Agent Prompt-Injection Guard:** When `principal_type == "agent"` (without break-glass `read:untrusted_text`), `untrusted_observed` free-text fields and `rationale_ref` are scrubbed (`strip_and_mark`), whereas authenticated `human` Host Shell sessions receive inert JSON strings marked `untrusted_observed: true`.

---

## 3. 13-Tool MCP Safety Surface (`/mcp` & `ServeStdio`)

Single JSON-RPC 2.0 frames (`<= 256 KiB`; JSON batch arrays `[...]` rejected). Pass the PASETO token via `Authorization: Bearer <tok>` over HTTP or `params._meta.capability_token` over stdio/HTTP.

| Tool | Category | Safety Invariant |
| :--- | :--- | :--- |
| `schema.digest` | Read | Compact active Kind and constraint counts. |
| `schema.describe` | Read | Describe `1..5` active Kinds with rules and constraints. |
| `entity.query` | Read | Keyset-paginated overlay read bounded by `SchemaScopes`, `FieldMask`, and `max_bytes`. |
| `graph.neighborhood` | Read | Bounded overlay neighborhood traversal (`max_hops <= 4`, `max_entities <= 200`). |
| `drift.list` | Read | Open paired-plane Drift records with agent `untrusted_observed` scrubbing. |
| `branch.open` | Write | Fork an overlay Branch (and optional Proposal) from `main`. |
| `branch.patch` | Write | Stage entity mutations, relations, and pool allocations on `branch_id > 0` (`branch_id == 0` -> `DIRECT_MAIN_WRITE_FORBIDDEN`). |
| `branch.diff` | Read/Preview | Redacted 3-way delta and conflicts between source and target Branches. |
| `branch.rebase_preview` | Read/Preview | Lock-free merge/rebase conflict preview. |
| `rebase_branch` | Write | Rebase `branch_id > 0` onto the current target head. |
| `branch.abort` | Write | Abort `branch_id > 0` and release pool leases. |
| `proposal.submit` | Gate/Merge | Evaluates 16-slot `retry_hash_ring` (`DUPLICATE_FAILED_STATE`), required `external_checks`, and pack `cel_gates` (`ALLOW` merges, `REQUIRE_HUMAN` queues, `DENY` / empty policy fails closed with `POLICY_DENIED`). |
| `proposal.revert` | Write | Stages an Intended-plane compensating revert Branch from `main` provenance. |
