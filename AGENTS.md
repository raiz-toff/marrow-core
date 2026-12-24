# Marrow Core Agent Contract (`AGENTS.md`)

> **HARD ISOLATION RULE:** Agents working in `marrow-core/` MUST NEVER read, reference, copy, or import anything from the parent `../` legacy TypeScript workspace.

Keep this file under 150 lines (`GOV-10`). Follow ASD-STE100 in all docs, comments, and identifiers (`GOV-11`).

## 1. Executable Commands

Run commands from the `marrow-core/` directory:

```bash
go test ./...
go test -v ./tools/repocheck/...
go run ./tools/repocheck --root . --docs-root docs/architecture
go run ./tools/repocheck --root . --docs-root docs/architecture --json
```

If `go` is absent from `$PATH` on a local machine, prepend `/home/coder/go/bin` to `PATH`.
Set a separate `GOPATH` when `GOROOT` equals `/home/coder/go`.

## 2. Authoritative Docs

- [ARCHITECTURE.md](docs/architecture/ARCHITECTURE.md): package ownership, one-way import DAG (`GOV-05`), and ratified seams (`GOV-02`).
- [DESIGN.md](docs/architecture/DESIGN.md): zinc-neutral visual tokens, microcopy rules, and Host Shell layout invariants.
- [CONTEXT.md](docs/architecture/CONTEXT.md): canonical 1:1 glossary for all domain terms (`GOV-11`).
- [data-model.md](docs/architecture/data-model.md): PostgreSQL 18 schema, Branch overlay SQL, and Constraint Slot Tables.
- [contracts/](docs/architecture/contracts/): binding extension, UI, safety, Host Shell, and governance contracts.
- [marrow-scrutiny-loop](.agents/skills/marrow-scrutiny-loop/SKILL.md): mandatory 5-stage scope clamp, `go doc` check, and 4-lens adversarial audit per slice.
Run this scrutiny loop on every core slice before presenting a Task Packet for approval.

## 3. Directory Ownership

Never create `utils/`, `helpers/`, `common/`, or `misc/` directories (`GOV-03`).
Place each function inside the domain package that owns its invariant.

| Path | Owning Module |
| :--- | :--- |
| `cmd/marrow/` | Binary entrypoint, flags, signal handling, and server wiring. |
| `internal/kernel/` | PostgreSQL 18 `pgx/v5` pool, Branch overlays, Constraint Slots, Drift, and outbox. |
| `internal/cel/` | `cel-go` compiler, static cost checks, and bounded host bindings. |
| `internal/schema/` | `marrow.pack/v1` parser, Ed25519 checks, and Migration Bundle runner. |
| `internal/auth/` | Identity checks, PASETO `v4.public` verification, and `namespace_id` authorization. |
| `internal/ownership/` | Plane ownership checks, `managed_fields`, and `207` per-plane splits. |
| `internal/api/` | HTTP/gRPC transport, outbox polling, CSP asset serving, and `embed.FS` Host Shell. |
| `internal/mcp/` | Fixed 13-method MCP handler, token budgets, and untrusted-text guards. |
| `internal/cli/` | `init`, `pack lint`, `plugin verify`, `pack test`, and `repo check` commands. |
| `web/` | React Host Shell built into `internal/api/static/`. |
| `tools/repocheck/` | Pure-stdlib Go AST and doc checks enforcing `GOV-02` through `GOV-11`. |

## 4. Do-Not-Modify Boundaries

- Do not touch the parent `../` legacy workspace.
- Do not edit `docs/architecture/contracts/` or ratified `ADR-*` files without explicit approval.
- Do not edit `go.mod` or `go.sum` dependencies without a `dep-approved` label (`GOV-08`).
- Do not hand-edit generated files in `internal/api/static/` or `dist/`.
- Do not run `git commit` or `git push` without explicit user request.

## 5. Pre-Code Search (`GOV-06`)

Before adding an exported type or function, search this repository for existing reusable symbols.
Cite matching symbols in the Task Packet before writing new code.
Do not add 1:1 wrapper interfaces outside the ratified seams in `ARCHITECTURE.md` (`GOV-02`).
Use concrete types and functions until at least three call sites need a shared helper.

## 6. Task-Packet Header Template (`GOV-01`)

Include this header in every core implementation plan and PR description:

```text
Task ID: <short-id>
Linked Spec / ADR: <FR-* / ADR-*>
File-Touch Allowlist: <comma-separated relative paths>
Invariant Tested: <single verifiable statement>
LoC & Symbol Budget: <max added lines, max new exports>
Existing Symbols Reused: <cited existing types/functions or "none">
Derivative Cliché Check:
  1. Default cliché rejected: <what legacy or boilerplate pattern this avoids>
  2. Marrow fit: <how this reinforces Marrow's modular Branch-first design>
```

## 7. Governance Checklist

- Keep `AGENTS.md` under 150 lines, `DESIGN.md` at most 180 lines, and `ARCHITECTURE.md` at most 250 lines (`GOV-10`).
- Keep raw SQL inside `internal/kernel/` and never write `SELECT *` (`GOV-07`).
- Run `go test -v ./tools/repocheck/...` and `go run ./tools/repocheck` until exit code `0`.
- Keep all prose sentences at most 25 words and procedural rules at most 20 words (`GOV-11`).
