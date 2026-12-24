# ADR-0004: Agentic Safety Surface & Context-Lean Introspection

## Title: Progressive-Disclosure MCP with Hard Branch Isolation, Unified CEL Gates, and Conflict-Checked Revert

## Status: Accepted

## Context & Problem Statement
- `IF` an autonomous AI agent Principal attempts a direct write to `main` (`intended` plane), `THEN THE SYSTEM SHALL` reject the request unconditionally at the transaction layer (`FR-15`).
- `WHEN` an AI agent inspects a `100,000+`-Entity graph, `THE SYSTEM SHALL` return bounded, paginated, progressive-disclosure results.
  Responses enforce strict hop, row, field, and byte budgets without silent truncation (`FR-16`, `QT-4`).
- `WHEN` an AI agent submits a Mutation Proposal, `THE SYSTEM SHALL` check Schema Bundle pinning, Constraints, policy expressions, and blast-radius limits before merge.
  It attaches an immutable Provenance Record and supports deterministic single-operation rollback (`FR-17`, `FR-18`, `QT-5`).

## Considered Alternatives
1. **Progressive-Disclosure MCP + Declarative Batch Patch-on-Branch (Selected):** Fixed 13-method surface (~1.8k–2.5k tokens at any Schema Pack count).
   Pairs 4-stage pre-merge gates, default `untrusted_observed` framing, and conflict-checked inverse-branch revert.
2. **Direct SQL / GraphQL / REST Exposure:** High expressiveness, but catastrophic hallucination blast radius, context-window blowup, prompt-injection escalation, and brittle manual rollback.
3. **Static Per-Kind CRUD MCP Tools:** Simple mapping, but 200+ Schema Kinds generate tens of thousands of tool-definition tokens, exhausting context before work begins.
4. **In-Kernel Sandboxed Code-Mode VM (JS/Python/Wasm):** Compresses multi-step loops, but introduces JIT/memory/CVE risk inside the core binary (contradicting `VETO-10`). Code-Mode remains strictly an external optional sidecar compiling to this same RPC contract.

## Trade-off Matrix

| Alternative | Consistency | Query Latency | Schema Evolution Cost | Operational Complexity |
| :--- | :--- | :--- | :--- | :--- |
| **Progressive-Disclosure MCP + Branch Gates** | Strict ACID + 4-stage gate + immutable Provenance | 2–4 RPC round-trips per mutation; bounded reads | Low (fixed 13 methods; dynamic `schema.describe`) | **Low (zero vector DB, LLM proxy, or VM)** |
| **Raw SQL / GraphQL** | Vulnerable to bad bulk writes / timeouts | 1 round-trip | Low | Low (high incident cost) |
| **Static Per-Kind CRUD Tools** | Moderate | High startup token tax | High (tool churn per pack upgrade) | Moderate |
| **In-Kernel Code-Mode VM** | Strict if gated | Low multi-step latency | Low | High (VM/JIT CVE & DoS surface) |

## Decision & Hard Boundaries
Adopt **Progressive-Disclosure MCP + Declarative Batch Patch-on-Branch**:
- **Introspection Ceilings:** `max_hops <= 4` (`max_hops == 1` uses keyset cursors; `max_hops >= 2` is single-shot returning `frontier_truncated_ids` and `paginatable: false`).
  Caps: `max_entities <= 200`, `max_relations <= 500`, `max_bytes <= 65536`, `max_field_bytes <= 1024`.
  `allow_bounded_scan` returns `truncated: true` and `max_scan_rows` even at `0` matches.
- **Default-Untrusted Containment:** ALL `observed` string attributes (including `serial_number`) default to `trust: "untrusted_observed"` (`strip_and_mark`), and `rationale_ref` is stripped by default on agent reads.
- **Load Shedding (`CONV-01`):** Process-wide `dry_run` semaphore default **`8`** concurrent dry-runs (configurable up to `16`), `500ms` statement timeout, `100ms` lock timeout → `DRY_RUN_BUSY`.
- **Retry & Hot-Pin Guards:** `rebase_attempts_max = 3`, `validation_failures_max = 5`, and a 16-entry `DUPLICATE_FAILED_STATE` hash ring over `(branch_delta_canonical, target_schema_bundle_id, policy_eval_digest)`.
  `hot_pin_ttl_seconds = 4h` transitions expired branches to `cold_rebase_required`.
- **Split-Watermark Approvals:** Disjoint `observed`-only advances **never** trigger `STALE_SNAPSHOT` or invalidate `PENDING_HUMAN_APPROVAL`.
- **Revert RBAC Guard:** `proposal.revert` builds an inverse Branch checked with cell-level 3-way conflict detection (`REVERT_CONFLICT`). **`force_pre_image` is hard-rejected (`FIELD_OWNER_VIOLATION`) for `principal_type = "agent"`.**

- **Strictly IN Core:** Fixed 13-method MCP / JSON-RPC seam, `DIRECT_MAIN_WRITE_FORBIDDEN`, 4-stage gate pipeline, bounded witnesses (`max_witnesses = 5`), `provenance_records`, and conflict-checked `proposal.revert`.
- **Strictly OUT of Core:** LLM hosting, prompt orchestration, agent memory stores, autonomous execution loops, vector databases/embeddings/RAG (`RES-05`), in-kernel Code-Mode VMs.

## Consequences
- **Positive:** Constant tool footprint at any schema scale; deterministic blast-radius containment independent of prompt compliance; weekend approvals do not bloat hot GiST indexes.
- **Negative:** No built-in semantic/fuzzy search (`RES-05`); multi-hop cyclic BFS cannot paginate transparently across pages.
- **Neutral:** External Code-Mode harnesses, OPA policy adapters, and embedding/RAG indexers attach cleanly via existing seams.

### What This Makes Harder / Slower
- Mandatory `open → patch → validate → submit` adds 2–4 RPC round-trips and 2–5x validation CPU per agent mutation.
- Broad unknown-schema exploration takes 1–3 extra turns (`schema.digest` → `schema.describe` → `max_hops: 1` drill-down).
- Residual indirect prompt injection (`RES-04`): under `read:untrusted_text`, injected text can still induce schema-valid harmful intent.
  Core bounds blast radius and guarantees revertability, not semantic intent.
- Under high concurrent `intended` churn, `proposal.revert` halts with `REVERT_CONFLICT` requiring human resolution rather than blind rollback during incidents.
