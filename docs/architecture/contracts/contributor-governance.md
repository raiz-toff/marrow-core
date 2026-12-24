# Contract: Open-Source Governance, CLI Verifiers, and Anti-Bloat Rules

**Status:** Accepted Baseline
**Date:** 2026-12-23
**Governing ADR:** [ADR-0018](../adr/0018-oss-and-vibe-coder-governance.md)
**Related:** [extension-seam.md](./extension-seam.md), [ui-extensibility.md](./ui-extensibility.md), [host-shell-ui.md](./host-shell-ui.md), [0012-pg18-kernel-verification-plan.md](../adr/0012-pg18-kernel-verification-plan.md)

---

## 1. Repository Split and Supply-Chain Gates

| Tier | Contents | Governance |
| :--- | :--- | :--- |
| **Core (`marrow`)** | Kernel storage, schema compiler, CEL evaluator, MCP runtime, Host Shell, CLI verifiers. | Locked CI gates (`GOV-01`–`GOV-11`). Every change links an `FR-*` or `ADR-*`. |
| **Federated (`org/pack-name`, `marrow-packs`)** | Declarative `marrow.pack/v1` Schema Packs, Tier 2 Reconcilers, Tier A/B UI Extensions. | Namespaced repos, Ed25519 signatures, and `sha256` digest pinning. Zero core PR needed. |

### Digest Pinning and Fail-Closed Upgrade Gate
Each installed extension locks `{ id, version, bundle_digest, declared_capabilities, execution_tier, migration_ops }`.
On upgrade, Marrow computes the diff and **fails closed** until operator approval if any rule matches:
1. New or widened `requested_capabilities` (planes, Schema Kinds, operations, `clipboard_write`, `read:untrusted_text`, `revert:force`).
2. Any `clamp_range` or destructive rule inside `marrow.migration/v1` (`CONV-05`).
3. Escalation from declarative-only (`marrow.pack/v1`) to executable Tier A or Tier B JS code.
4. `sha256` digest mismatch or invalid Ed25519 signature.

---

## 2. Agent-Loop CLI Verifier Contract

Do not ship a fake SQLite simulator. Split checks into offline static and live PostgreSQL 18 modes.

| Command | Mode and Budget | Checks Executed |
| :--- | :--- | :--- |
| `marrow init pack <id>` | Offline scaffold | Emits `pack.yaml`, `ui_hints`, fixture tests, and the 6-field `SKILL.md`. |
| `marrow init plugin --tier=worker\|webview <id>` | Offline scaffold | Emits typed `@marrow/ui-sdk` stub, CSP config, and the 6-field `SKILL.md`. |
| `marrow pack lint <dir> [--json]` | Offline static (`< 200 ms`) | Schema Pack schema, plane tags, `secret_ref` URIs, 6-key `ui_hints`, CEL cost (`<= 10000`), `reverse_dependencies[]`, semver delta class. |
| `marrow plugin verify <dir> [--json]` | Offline static (`< 200 ms`) | Extension Slot manifest, digest and size caps, Tier A CSP, Profile 2 AST check banning `fetch(blobUrl)`, `instantiateStreaming`, and `localStorage`. |
| `marrow pack test <dir> [--dsn URL \| --ephemeral-pg18] [--json]` | Live PostgreSQL 18 | Compiles the Schema Pack on real PostgreSQL 18 in a rolled-back Branch. Runs fixtures, Constraint witnesses, and Migration Bundle dry-runs. |

### Branch-Scoped Preview Loop
1. Run `marrow init pack` or `marrow init plugin` to generate a starter directory.
2. Edit files using the bundled 6-field `SKILL.md`.
3. Run `marrow pack lint . --json` or `marrow plugin verify . --json` (`< 200 ms`).
4. Run `marrow pack test . --ephemeral-pg18 --json` against an isolated Branch.
5. Preview changes inside the Host Shell on that Branch without editing `main` or Go core.

### Exit Codes and JSON Output Envelope
- Exit code `0`: pass with zero errors.
- Exit code `1`: deterministic validation or test failure.
- Exit code `2`: infrastructure failure (PostgreSQL 18 unreachable).

```json
{
  "tool": "marrow pack lint",
  "status": "fail",
  "elapsed_ms": 42,
  "diagnostics": [
    {
      "severity": "error",
      "code": "CONSTRAINT_BUDGET_EXCEEDED",
      "path": "pack.yaml:extensions.cel_gates[0]",
      "constraint_kind": "cel_static_cost",
      "message": "The CEL gate omits reverse_dependencies for ref(self.intended.rack_id).",
      "witness": { "referenced_kind": "net.core.Rack", "field": "u_height" },
      "fix_hint": "Add reverse_dependencies with kind, field, join_via, and max_affected_rows <= 256.",
      "retryable": true
    }
  ]
}
```

---

## 3. Executable Repo Context (`AGENTS.md` and `SKILL.md`)

### 3.1 `AGENTS.md` Contract (Hard Cap: `< 150` Lines)
Every root and package `AGENTS.md` must stay under `150` lines. CI enforces this cap.
Include only four executable sections:
1. Exact build, lint, test, `marrow pack lint`, `marrow plugin verify`, `marrow pack test`, and `marrow repo check` commands.
2. Directory ownership mapping each folder to its domain invariant.
3. Do-not-modify boundaries (generated outputs, lockfiles, ratified `contracts/`, inner kernel packages).
4. Mandatory pre-code symbol search citing reusable existing symbols before adding exports.

### 3.2 Portable `SKILL.md` Starter Template (6 Frontmatter Fields Only)
Starter templates restrict YAML frontmatter strictly to `name`, `description`, `license`, `compatibility`, `metadata`, and `allowed-tools`.

```markdown
---
name: marrow-extension-author
description: Author and verify Marrow Schema Packs, bounded CEL gates, and isolated UI Extensions with local CLI verifiers.
license: Apache-2.0
compatibility: Requires marrow CLI; live tests require Docker, Podman, or a PostgreSQL 18 DSN.
metadata:
  marrow_pack_api: "marrow.pack/v1"
  marrow_ui_sdk: "marrow.ui.sdk/v1"
allowed-tools: Read Write Edit Bash
---

# Marrow Extension Authoring Rules
1. Assign every field to `intended`, `observed`, or `paired` (`observed_constraint: warn_and_drift`).
2. Store secrets outside Marrow. Use `secret_ref` URIs (`vault://`, `env://`, `sops://`, `k8s-secret://`).
3. Limit `ui_hints` to `display_field`, `list_columns`, `field_sections`, `status_mapping`, `unit_suffix`, and `default_sort`.
4. Cap every CEL gate (`max_cost_units <= 10000`, `ref <= 8`, `incoming`/`outgoing <= 500`) and declare `reverse_dependencies[]`.
5. In Profile 2 UI Extensions, pass `ArrayBuffer` directly to `WebAssembly.instantiate` and `new FontFace`. Do not call `fetch(blobUrl)`.
6. Follow ASD-STE100 in docs, comments, and identifiers. Use `CONTEXT.md` terms 1:1.
7. Run until exit code `0`: `marrow pack lint . --json`, `marrow plugin verify . --json`, `marrow pack test . --json`.
```

---

## 4. Core PR CI Gates (`marrow repo check`)

Every PR touching `marrow` core must pass `GOV-01` through `GOV-11`:

| Gate | Rule | Enforcement |
| :--- | :--- | :--- |
| **`GOV-01`** | **Provenance Lock & Cliché Check** | Link a ratified `FR-*` or `ADR-*` with a file allowlist, invariant, and LoC budget. Add two lines: *(1) default cliché rejected; (2) how this fits Marrow's modular Branch-first design.* |
| **`GOV-02`** | **Single-Implementation Interface Ban** | Reject 1:1 interface wrappers, factories, and pass-through adapters unless ratified in `contracts/`. Enforce the Rule of Three (`>= 3` call sites). |
| **`GOV-03`** | **Junk-Drawer Folder Ban** | Reject `utils/`, `helpers/`, `common/`, and `misc/` directories. Place each function in its owning domain package. |
| **`GOV-04`** | **Speculative Hook Ban** | Reject unrequested flags, future-proofing hooks, and silent `catch -> fallback` blocks absent from `spec.md` or an ADR. |
| **`GOV-05`** | **One-Way Import DAG** | Enforce `ARCHITECTURE.md` (`<= 250` lines) via import linting. `kernel` and `schema-compiler` never import `mcp`, `http`, or `ui-host`. |
| **`GOV-06`** | **Pre-Code Search and Delta Gate** | Cite existing reusable symbols before adding exports. Refactor PRs fail if net LoC and cognitive complexity both rise. |
| **`GOV-07`** | **Raw SQL and `SELECT *` Ban** | Reject raw SQL strings and `SELECT *` outside the typed query generator (`data-model.md` §2.4). |
| **`GOV-08`** | **Lockfile Freeze** | Block dependency manifest or lockfile edits without a `dep-approved` maintainer label. |
| **`GOV-09`** | **Live PG 18 Kernel Gate** | Require all 6 `ADR-0012` PostgreSQL 18 suites green for `kernel`, `schema-compiler`, or `migrations/` edits. |
| **`GOV-10`** | **Doc Size Caps** | Enforce `< 150` lines on every `AGENTS.md` and `<= 250` lines on `ARCHITECTURE.md`. |
| **`GOV-11`** | **ASD-STE100 Anti-Priming Gate** | Enforce Section 5 glossary, sentence, noun-cluster, and banned-vocabulary checks on docs, comments, and exported identifiers. |

---

## 5. ASD-STE100 Anti-Priming Law (`GOV-11`)

Grandiose terms in specs and type names prime AI agents to write bloated wrappers.
Apply ASD-STE100 across specs, ADRs, `AGENTS.md`, `SKILL.md`, comments, and exported identifiers:

1. **1:1 Glossary Lock:** One word maps to one `CONTEXT.md` term.
   Do not replace `Branch` with `Workspace`, `Overlay`, or `Sandbox`.
2. **Sentence and Noun-Cluster Caps:**
   Keep procedural rules `<= 20` words and descriptive sentences `<= 25` words.
   Use active voice with an explicit subject (for example, `The kernel rejects...`, never `is dynamically reconciled`).
   Limit consecutive noun stacks to `<= 3` nouns.
3. **Banned Grandiose Names and Filler Terms:**
   The AST and doc linter rejects unapproved grandiose tokens in exported names, comments, and docs.
   - Banned identifiers: `*Manager`, `*Orchestrator`, `*Substrate`, `*Fabric`, `*Facade`, `*Broker`, `*Coordinator`.
   - Banned prose adjectives: `holistic`, `polymorphic`, `seamless`, `synergistic`.
   Name types and functions strictly for concrete data and actions (for example, `BranchStore`, `RangeSlotCheck`, `EmitDrift`).
