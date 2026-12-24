# ADR-0019: Core Implementation Stack and Embedded CEL Runtime

## Title: Go Modular Monolith with `cel-go`, `pgx/v5`, and Embedded React Host Shell

## Status: Accepted

## Context & Problem Statement
- `THE SYSTEM SHALL` ship as one single-binary modular monolith backed only by PostgreSQL 18 (`FR-05`, `QT-1`).
- `THE SYSTEM SHALL` enforce compile-time static CEL cost estimation (`max_cost_units <= 10000`) to stop DoS expressions before execution (`ADR-0003`, `ADR-0004`).
- `THE SYSTEM SHALL` control PostgreSQL 18 prepared-statement caches explicitly across `ADD COLUMN` and `storage_epoch` cutovers (`data-model.md` §2.4).
- `THE SYSTEM SHALL` enforce `GOV-01`–`GOV-11` AST, import-DAG, and identifier checks mechanically in CI (`ADR-0018`).

## Considered Alternatives
1. **Go (`cel-go` + `pgx/v5` + `embed.FS` React Host Shell) (Selected):** Native static CEL cost estimation, exact pool hooks, static binaries, and simple AST linting.
2. **Rust (`cel-interpreter` / `cel-cxx` + `tokio-postgres` / `sqlx`):** Zero GC pauses and compact binary. Pure Rust CEL lacks built-in `checker.CostEstimator` parity; `cel-cxx` adds C++ FFI build complexity and CVE exposure.
3. **TypeScript / Node (`cel-js` + `pg`):** Shares one language with the React Host Shell. Lacks native static CEL cost estimation, adds V8 memory overhead, and ships weaker single-binary packaging.

## Trade-off Matrix

| Dimension | Go (`cel-go` + `pgx/v5`) | Rust (`cel-interpreter` / `cel-cxx`) | TypeScript / Node (`cel-js` + `pg`) |
| :--- | :--- | :--- | :--- |
| **CEL Static Cost Parity** | First-class (`checker.CostEstimator`) | Manual AST visitor or C++ FFI | Absent (timeout only) |
| **PG 18 Pool / `0A000` Control** | Exact (`PrepareConn` + `DeallocateAll`) | Good (`tokio-postgres`) | Coarse (`pg` lacks deep cache hooks) |
| **Single-Binary Packaging** | Native static binary + `embed.FS` | Native static binary | Weak (runtime bundle) |
| **`GOV-01`–`GOV-11` AST Gates** | Simple (`go/ast`, `go/analysis`, `internal/`) | Good (`syn` / `clippy`) | Moderate (ESLint rules) |
| **OSS Contributor Velocity** | High (familiar in infra tools) | Moderate (borrow-checker curve) | High for UI, lower for PG kernel |

## Decision & Hard Boundaries
Adopt **Go** for the Marrow core binary with **React** built separately and embedded via `embed.FS`:
- **CEL Engine:** Use `cel-go` with `checker.CostEstimator` rejecting any Schema Pack or policy expression above `max_cost_units = 10000` at compile time.
- **PostgreSQL 18 Driver & `0A000` Cache Sync:** Use `pgx/v5` with binary codecs for `int4range`, `int8range`, `tstzrange`, `netip.Prefix` (`cidr`), and `uuid`.
  Attach a `pgxpool.Config.PrepareConn` hook tracking `conn.ddl_epoch`:
  - Read `global_ddl_epoch` atomically (updated on DDL and `pg_notify('marrow_ddl_epoch')`).
  - If `conn.ddl_epoch < global_ddl_epoch`, execute `conn.DeallocateAll(ctx)`, clear `pgx`'s client-side statement cache (`StatementCache().Clear()` or rebuild cache), and update `conn.ddl_epoch`.
  - Keep `SELECT *` banned (`GOV-07`) and retry once after `DeallocateAll` if `SQLSTATE 0A000` occurs inside a cutover race.
- **Module Enforcement:** Enforce the import DAG in [ARCHITECTURE.md](../ARCHITECTURE.md) with Go `internal/` packages, `depguard`, and `go/analysis` checks.
- **Frontend Build:** Build the React Host Shell into static assets and embed them into the single Go binary via `//go:embed`. Serve Tier A/B UI Extension assets under strict CSP (`ADR-0005`).

- **Strictly IN Core:** Go HTTP/gRPC/MCP/CLI binary, `cel-go`, `pgx/v5`, `embed.FS` Host Shell assets, and Go static analyzers for `GOV-01`–`GOV-11`.
- **Strictly OUT of Core:** Default CGO dependencies (`cel-cxx`, Wasm JIT in v1), Node.js server runtimes, and ORM generators hiding SQL plans.

## Consequences
- **Positive:** Reference CEL static cost estimation works out of the box with zero C++ FFI.
- **Positive:** One static binary serves API, MCP, CLI verifiers, and the Host Shell (`FR-05`).
- **Positive:** `pgxpool.Config.PrepareConn` makes `ddl_epoch` cache invalidation deterministic.
- **Negative:** Go lacks native discriminated unions and incurs brief GC pauses.
- **Neutral:** Community UI Extensions stay language-agnostic over `marrow.ui.sdk/v1`.

### What This Makes Harder / Slower
- Modeling `MergeConflictReport` and error variants without native sum types requires tagged structs plus CI exhaustiveness checks.
- Go's garbage collector adds roughly `1–3 ms` tail pause variance compared with Rust's zero-GC runtime.
- Static Go binaries with embedded UI assets weigh roughly `25–40 MB` (larger than a stripped Rust binary).
- Sharing typed API schemas between Go and the TypeScript Host Shell requires one OpenAPI or JSON Schema generation step in CI.
