---
name: marrow-scrutiny-loop
description: Run the five-stage adversarial scrutiny loop before planning or shipping any Marrow Core implementation slice.
license: Apache-2.0
compatibility: Requires Go 1.23.4, tools/repocheck, and Podman or Docker with PostgreSQL 18 for live kernel verification.
metadata:
  marrow_governance: "GOV-01..GOV-11"
  marrow_store: "postgresql-18"
allowed-tools: Read Write Edit Bash
---

# Marrow Scrutiny Loop

Run all five stages in order for every core slice after Slice 2A.
Do not skip any stage.

## Stage 1 — Scope Clamp

1. Cap each slice at `1,300` non-test Go lines.
2. Cap each slice at `18` new exported Go symbols.
3. Split oversized milestones into `A` and `B` sub-slices before planning.
4. Keep every file path inside a strict slice allowlist.

## Stage 2 — Live API and `go doc` Pre-Flight

1. Check `proxy.golang.org` to confirm Go `1.23.4` module compatibility.
2. Do not add dependencies without explicit approval (`GOV-08`).
3. Run `go doc` to verify exact struct fields and method signatures.
4. Never guess hook names or error types from memory.

## Stage 3 — Four-Lens Adversarial Audit in Plan Mode

Attack the draft plan across four isolated critic lenses before user review.
Fix every defect found inside the draft plan.

### Lens 1 — PostgreSQL 18 Concurrency and SQL Red-Team

1. Verify global lock order: `branches FOR UPDATE`, advisory locks, then rows.
2. Check `SQLSTATE 0A000` invalidation and `25P02` aborted-transaction rollback traps.
3. Check the 63-byte `NAMEDATALEN` identifier cap and cross-pack collisions.
4. Pass every dynamic SQL identifier through `pgx.Identifier.Sanitize()`.
5. Check semantic cross-checks, partition bounds, and off-by-one limits.

### Lens 2 — Anti-Slop and Minimalist (`GOV-01`–`GOV-11`)

1. Reject unapproved 1:1 interfaces and Factory wrappers (`GOV-02`).
2. Reject `utils/`, `helpers/`, `common/`, and `misc/` folders (`GOV-03`).
3. Enforce the one-way import DAG in `ARCHITECTURE.md` (`GOV-05`).
4. Keep raw SQL inside `internal/kernel/` and ban `SELECT *` (`GOV-07`).
5. Reject banned identifiers and grandiose prose terms (`GOV-11`).

### Lens 3 — Anti-Derivative Identity Guardian

1. Reject legacy CRUD clones and 50-link flat sidebars.
2. Reject single-plane forms that hide open Drift.
3. Reject KPI donut dashboards and sci-fi network clichés.
4. Enforce zinc-neutral blueprint tokens from `DESIGN.md`.
5. Enforce ASD-STE100 microcopy with active voice and exact error codes.

### Lens 4 — Day-2 Operational Skeptic

1. Check 3:00 AM break-glass clarity and bounded rollback paths.
2. Confirm zero plaintext leakage for `secret_ref` fields.
3. Enforce `managed_fields` locks on brownfield updates.
4. Return actionable witness IDs, cycle paths, and fix hints.
5. Verify against real PostgreSQL 18, never SQLite or mock databases.

## Stage 4 — Plan Mode Presentation

1. Output only the `GOV-01` Task Packet and top three to five closed traps.
2. State the exact file allowlist, line budget, and symbol budget.
3. Cite existing reused symbols (`GOV-06`).
4. Record the rejected cliché and Marrow fit check.
5. Stop and wait for explicit human approval before editing code.

## Stage 5 — Hard Exit Verification and Auto-Queue

1. Run `go test -race -count=1 ./...` against ephemeral Podman PostgreSQL 18.
2. Tear down the PostgreSQL 18 container with a shell trap.
3. Run offline `go test -count=1 ./...` without a database DSN.
4. Run `go run ./tools/repocheck --root . --docs-root docs/architecture --json`.
5. Confirm zero diagnostics, then enter Plan Mode for the next sub-slice.
