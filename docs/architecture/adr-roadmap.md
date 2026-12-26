# Foundational ADR & Specification Roadmap

- **Status:** Pre-Implementation Gate Roadmap (Phase 3).
- **Date:** 2026-12-23.
- **Deliverable:** Dependency-ordered ADR sequence to ratify before authoring any application code (`constitution.md`).

---

## Gate Rule
Zero production code may be written until **Wave 0** and **Wave 1** ADRs are `Accepted`.
**Wave 2** ADRs gate v1.0 GA readiness.
**Wave 3** ADRs remain deferred behind reserved seams (`DEFER-01`) until production evidence justifies them.

---

## Dependency Graph

```mermaid
flowchart TD
  W0["Wave 0: Baseline Ratified<br/>constitution.md, CONTEXT.md, spec.md"] --> ADR1["ADR-0001: Kernel State & Branching (Accepted)"]
  ADR1 --> ADR2["ADR-0002: Extensible Schema & Set-Math Constraints (Accepted)"]
  ADR1 --> ADR3["ADR-0003: Extension Seams, Ownership & Drift (Accepted)"]
  ADR2 --> ADR3
  ADR2 --> ADR4["ADR-0004: Agentic Safety Surface & Introspection (Accepted)"]
  ADR3 --> ADR4
  ADR3 --> ADR5["ADR-0005: Frontend & Web UI Extensibility (Accepted)"]
  ADR4 --> ADR5

  ADR1 --> ADR12["ADR-0012: PG 18 Kernel Verification Spike (Passed 6/6)"]
  ADR2 --> ADR12
  ADR5 --> ADR17["ADR-0017: Core Host Shell, Schema UI & DESIGN.md (Accepted)"]
  ADR12 --> ADR18["ADR-0018: OSS, Verifier CLI & Anti-Bloat Gates (Accepted)"]
  ADR17 --> ADR18

  ADR12 --> ADR6["ADR-0006: AuthN, Capabilities & Namespaces (Accepted)"]
  ADR18 --> ADR6
  ADR12 --> ADR7["ADR-0007: Storage Lifecycle, GC & DR (Merged 0007+0008, Accepted)"]
  ADR12 --> ADR9["ADR-0009: Query Planner & Pool Allocation (Accepted)"]

  ADR6 --> ADR10["ADR-0010: Threat Model & Supply Chain (Accepted)"]
  ADR17 --> ADR10
  ADR18 --> ADR11["ADR-0011: Reference Packs, Blueprints & NetBox (Accepted)"]
  ADR12 --> ADR19["ADR-0019: Go + cel-go + pgx/v5 Stack & ARCHITECTURE.md (Accepted)"]
  ADR17 --> ADR19
  ADR18 --> ADR19

  ADR3 -.-> ADR13["ADR-0013..0016 (Deferred): Wasm / Outbox Sinks / Code-Mode / MBG1"]
```

---

## Complete Ordered Specification & ADR Sequence

### Wave 0 — Governance & Baseline Spec (Complete)
| Order | Artifact | Purpose | Status |
| :--- | :--- | :--- | :--- |
| 0.1 | [constitution.md](./constitution.md) | 9 non-negotiable principles, Day-1 operational ceiling, anti-hybrid-soup rule, UI survival rule | **Ratified (v1.0.0)** |
| 0.2 | [CONTEXT.md](./CONTEXT.md) | Canonical domain glossary (zero implementation leakage) | **Ratified** |
| 0.3 | [spec.md](./spec.md) | EARS requirements `FR-01`–`FR-22`, non-goals `NG-1`–`NG-6`, quality targets `QT-1`–`QT-5`, Traces A & B | **Ratified Baseline** |
| 0.4 | [research.md](./research.md) & [data-model.md](./data-model.md) | Clashes, rejected options, locked PG 18 DDL, lock order, retention policy (`CONV-01`–`CONV-06`) | **Ratified Baseline** |

### Wave 1 — Foundational Architecture Decisions (Complete — Phase 3)
| Order | ADR | Decisions Locked | Status |
| :--- | :--- | :--- | :--- |
| 1.1 | [ADR-0001](./adr/0001-kernel-state-and-branching-engine.md) | Single-store PG 18+ snapshot-interval overlay, split watermarks, lock hierarchy, `outbox_events`, `idempotency_keys` | **Accepted** |
| 1.2 | [ADR-0002](./adr/0002-extensible-schema-and-domain-constraint-engine.md) | Typed `(kind_id, storage_epoch)` tables, 4 indexed Constraint Slot Tables, `observed_constraint: warn_and_drift`, signed `migration.yaml` (`CONV-05`) | **Accepted** |
| 1.3 | [ADR-0003](./adr/0003-extension-seams-and-spec-vs-observed-ownership.md) | Tier 0 + unified CEL + Tier 2 Reconcilers, `207` auth-only plane split, synchronous Drift, zero kernel `min_dwell_ms`, deferred Wasm | **Accepted** |
| 1.4 | [ADR-0004](./adr/0004-agentic-safety-surface-and-introspection.md) | Fixed 13-method MCP, hard budgets, default `untrusted_observed`, `dry_run` semaphore (`8`), RBAC-guarded `proposal.revert` | **Accepted** |
| 1.5 | [ADR-0005](./adr/0005-frontend-and-web-ui-extensibility.md) | Two-tier UI seam (shared Worker + Profile 1/2 sandboxed iframes + `<meta>` CSP / `assets.read` `ArrayBuffer`), nonce handshake, `CONTEXT_CHANGED`, host-confirmed `mutation.propose`, `typed-arrays-v1` canvas | **Accepted** |

### Pre-Wave-2 Foundations & Verification Gate (Complete — Hold `ADR-0006`–`ADR-0011`)
| Order | ADR | Decisions & Verified Scope | Status |
| :--- | :--- | :--- | :--- |
| 1.6 | [ADR-0012](./adr/0012-pg18-kernel-verification-plan.md) | Real PostgreSQL 18.7 kernel verification spike (6/6 **PASSED**: `btree_gist` + `branch_slot_overrides`, laminar CIDR `pg_catalog.inet_ops`, `0A000` pool safety, Traces A & B, pure `indexed_walk` 26.8x speedup + zero closure bloat, partitioned outbox + `hot_pin_ttl` GC) | **Accepted (Passed PG 18.7)** |
| 1.7 | [ADR-0017](./adr/0017-core-host-shell-and-schema-ui.md) | Core Host Shell & Schema-Driven Default UI ([host-shell-ui.md](./contracts/host-shell-ui.md), [DESIGN.md](./DESIGN.md)): 6 zero-plugin views, closed 6-key `ui_hints`, Adopt Observed into Branch, External Proposal Checks, `secret_ref` URIs, brownfield locks, bounded 1–2 hop inspector | **Accepted** |
| 1.8 | [ADR-0018](./adr/0018-oss-and-vibe-coder-governance.md) | Open-Source & AI-Agent Contributor Architecture ([contributor-governance.md](./contracts/contributor-governance.md)): locked core vs. federated `org/pack-name`, fail-closed capability diffs, offline `< 200 ms` + live PG 18 CLI verifiers, `< 150`-line `AGENTS.md` + 6-field `SKILL.md`, `GOV-01`–`GOV-11` anti-bloat & ASD-STE100 anti-priming CI gates | **Accepted** |

### Wave 2 — Pre-Code Operational, Security, Stack & Reference Specs (Complete)
| Order | ADR | Decisions & Locked Scope | Depends On | Status |
| :--- | :--- | :--- | :--- | :--- |
| 2.1 | [ADR-0006](./adr/0006-authn-capabilities-and-namespaces.md) | OIDC/mTLS auth, PASETO `v4.public` Capabilities (`<= 15m`), `revoked_principals`, immutable `namespace_id` + slot prefix, atomic cross-namespace Branches | `0001`, `0003`, `0012` | **Accepted** |
| 2.2 | [ADR-0007](./adr/0007-storage-lifecycle-gc-and-dr.md) | **Merges `ADR-0007` + `ADR-0008`:** bounded GC batches (`<= 5,000` rows), `40%` GiST bloat reindex trigger, `kernel_meta (ddl_epoch, restore_epoch)`, PITR verification drill | `0001`, `0002`, `0012` | **Accepted** |
| 2.3 | `ADR-0008` *(Merged)* | Merged into [ADR-0007](./adr/0007-storage-lifecycle-gc-and-dr.md) to avoid duplicated ops prose | `0007` | **Merged into `0007`** |
| 2.4 | [ADR-0009](./adr/0009-query-planner-and-pool-allocation.md) | Bounded overlay plans, HMAC keyset cursors, `allow_bounded_scan`, `pool.allocate_next` with soft `pool_leases`, lazy inline eviction, `LEASE_PREEMPTED` | `0002`, `0004`, `0012` | **Accepted** |
| 2.5 | [ADR-0010](./adr/0010-security-threat-model-and-supply-chain.md) | STRIDE matrix, Ed25519 trust roots, zero-dereference `secret_ref` kernel, Profile 1/2 isolation, indirect prompt-injection bounds | `0005`, `0006` | **Accepted** |
| 2.6 | [ADR-0011](./adr/0011-reference-packs-blueprints-and-netbox.md) | Zero-kernel DCIM/IPAM/topology packs, declarative expand-on-create `blueprints` (`<= 256` Entities), brownfield `reconciler-netbox` + `managed_fields` cutover | `0002`, `0003`, `0012` | **Accepted** |
| 2.7 | [ADR-0019](./adr/0019-core-stack-and-cel-runtime.md) | Go + `cel-go` (`checker.CostEstimator`) + `pgx/v5` (`PrepareConn` + `DeallocateAll` `ddl_epoch` sync) + `embed.FS` React Host Shell + [ARCHITECTURE.md](./ARCHITECTURE.md) | `0012`, `0017`, `0018` | **Accepted** |

### Wave 3 — Explicitly Deferred Post-v1 ADRs (`DEFER-01`)
| Order | Planned ADR | Trigger Condition Required Before Drafting | Status |
| :--- | :--- | :--- | :--- |
| 3.1 | `ADR-0013` Tier 1b Wasm Component Model (`ValidatorSeam` / `TransformSeam`) | Real production Schema Pack requires pure deterministic validation/transform unexpressible in CEL and unsuitable for Tier 2 Reconcilers. | **Deferred** |
| 3.2 | `ADR-0014` External `OutboxSinkAdapter` (Kafka / NATS / Webhooks) | Deployment scale outgrows direct PostgreSQL outbox polling. | **Deferred** |
| 3.3 | `ADR-0015` Optional External Adapters (OPA Policy, Code-Mode MCP, Vector/RAG Search) | Enterprise compliance or exploration workflows exceed embedded CEL / 13-method MCP. | **Deferred** |
| 3.4 | `ADR-0016` Custom `"MBG1"` (`columnar-bin-v1`) Binary Canvas Protocol | Profiling shows `json-v1` + transferable `typed-arrays-v1` exceeding 16 ms main-thread frame budget at `<= 5,000` nodes/chunk. | **Deferred** |

---

## Pre-Implementation Exit Checklist
- [x] Wave 0, Wave 1, `ADR-0012` (real PG 18.7 6/6 PASS), `ADR-0017`, `ADR-0018`, Wave 2 (`0006`, merged `0007`, `0009`–`0011`), `ADR-0019`, and `ARCHITECTURE.md` accepted.
- [x] Executable contract artifacts published in `docs/schemas/` (OpenAPI 3.1 plus JSON Schemas for `marrow.pack/v1`, `marrow.migration/v1`, `marrow.acl/v1`, `marrow.theme/v1`, `marrow.catalog/v1`, UI plugins, and lockfiles).
- [x] Reference `marrow-packs` fixtures proving `net.dcim`, `net.ipam`, and `net.topology` pass `marrow pack lint` and `marrow pack test`.
- [x] Bootstrap `marrow` Go repo with `tools/repocheck/` (`GOV-01`–`GOV-11`) active on commit 1.
