# RFC 03: AI & Agentic Runtime Architecture

## Title: Progressive-Disclosure MCP Interface with Branch-Gated Mutation Proposals, CEL Policy Gates, and Deterministic Provenance

## Status: Proposed (Phase 2 — Round 2 Revision addressing VETO-05, 06, 07, 10, 11)

**Author:** `ai-runtime-architect`
**Date:** 2026-12-23
**Constitution Alignment:** Principles 1, 2, 3, 4, 5, 6, 7, 8 (`v1.0.0`)
**Spec Requirements Covered:** `FR-15`, `FR-16`, `FR-17`, `FR-18`, `QT-3`, `QT-4`, `QT-5`, Trace A (agent workflow), Trace B (agent drift handling)

---

## Context & Problem Statement

Marrow stores canonical infrastructure state intended to be read and proposed against by human operators, deterministic Reconcilers, and probabilistic AI agents. Without kernel-enforced containment, AI agents fail in four predictable ways: context exhaustion on large graphs, unvalidated or hallucinated mutations directly on `main`, indirect prompt injection via untrusted telemetry strings, and unrecoverable partial changes.

Expressed in verifiable EARS terms:

- `WHERE` a Principal carries `principal_type = "agent"`, `THE SYSTEM SHALL` reject any direct mutation targeting the canonical `main` Branch inside the write transaction boundary, regardless of caller headers or prompt framing.
- `WHEN` an agent inspects schemas or subgraphs over a store containing 100,000+ Entities, `THE SYSTEM SHALL` enforce deterministic hop, row, and serialized byte ceilings and explicitly signal truncation whenever data is omitted.
- `WHEN` an agent submits a Mutation Proposal, `THE SYSTEM SHALL` execute static schema checks, Plane/Field Owner checks, indexed kernel Constraint Primitive validation, and deterministic policy evaluation against the candidate merged view before allowing merge or human-approval escalation.
- `IF` a Constraint Primitive rejects a Mutation Proposal (uniqueness collision, range overlap, CIDR containment violation, or DAG cycle), `THEN THE SYSTEM SHALL` return bounded, machine-readable conflict witnesses enabling deterministic repair within 1–2 turns.
- `WHEN` any Mutation Proposal merges into `main`, `THE SYSTEM SHALL` persist an immutable Provenance Record atomically with the state commit and support single-operation inverse rollback with three-way conflict detection against subsequent commits.
- `WHILE` booting in default self-hosted mode, `THE SYSTEM SHALL` operate with zero mandatory vector database, LLM proxy daemon, external message broker, or workflow engine.

---

## Considered Alternatives

Four fundamentally different interaction architectures were evaluated for exposing Marrow's typed, branched state store to AI agents.

### Alternative A: Direct SQL / GraphQL / REST Tool Exposure
Expose raw SQL (read-only or read-write), an unrestricted GraphQL schema, or auto-generated per-Kind REST CRUD endpoints directly as agent tools.
- **How it works:** Agents write arbitrary `SELECT`/`JOIN` queries or iterate over hundreds of generated OpenAPI/GraphQL endpoints (`GET /endpoints`, `POST /racks`, `PATCH /prefixes/{id}`).
- **Why rejected:**
  1. **Context bloat:** A 150-Kind Schema Pack generates 600–900 REST/tool schemas, consuming 60,000–120,000 tokens before the agent reads the task prompt.
  2. **Unbounded scans & crashes:** Free-form SQL/GraphQL invites accidental Cartesian joins, unbounded `OFFSET` scans, or nested graph expansions over 100,000+ Entities.
  3. **Direct-mutation exposure:** Exposing raw SQL write paths bypasses Branch isolation, Mutation Proposal blast-radius checks, and Field Owner boundaries unless rebuilt as a separate SQL AST proxy.
  4. **Weak feedback:** Database error strings (`SQLSTATE 23P01: exclusion constraint violated`) do not encode structured Schema Pack deltas, free-gap hints, or bounded cycle witness paths.

### Alternative B: Static MCP CRUD Tools + Branch-Gated Mutation Proposals
Publish a fixed Model Context Protocol (MCP) tool per Schema Kind and operation (`create_endpoint`, `update_rack`, `delete_prefix`, ...) backed by Branch-isolated writes.
- **How it works:** Every Schema Pack installation registers N new static MCP tool schemas. Agents invoke individual tool calls one mutation per round-trip.
- **Why rejected:**
  1. **Breaks with extensible Schema Packs:** Static tool lists do not scale past ~30–50 Kinds without choking agent tool-selection accuracy and prompt budgets.
  2. **Poor multi-step atomicity:** Staging 15 related Entity and Relation edits requires 15 sequential LLM round-trips with intermediate payloads bouncing through context, multiplying latency, token cost, and partial-failure exposure.
  3. **Schema skew:** Long-lived agent connections cache stale tool JSON schemas when `main` upgrades a Schema Pack mid-session (directly hurting Trace A).

### Alternative C: Progressive-Disclosure MCP + Declarative Batch Patch-on-Branch *(Selected Core Architecture)*
Expose a **fixed, compact set of 12 domain-agnostic tools** (~1,800–2,500 tokens total regardless of whether the deployment holds 5 or 500 Schema Kinds) over MCP (with an equivalent HTTP/JSON-RPC wire contract). Schema discovery happens lazily through compact digests; graph reads obey server-enforced byte/hop/row budgets; mutations execute as atomic declarative batch patches targeting an isolated Branch (or ephemeral `dry_run`).
- **Core tool surface (fixed arity):**
  - *Introspection (read-only):* `schema.digest`, `schema.describe`, `entity.query`, `graph.neighborhood`, `drift.list`
  - *Branch & Proposal lifecycle (write-scoped):* `branch.open`, `branch.patch`, `branch.diff`, `branch.rebase_preview`, `branch.rebase`, `branch.abort`, `proposal.submit`, `proposal.revert` *(13 RPC methods total, zero per-Kind tool inflation)*
- **Why selected:** Fixed token footprint independent of Schema Pack count; zero custom code-execution sandbox required inside the kernel binary at v1; atomic multi-Entity batches reduce round-trips by 5–15x; deterministic JSON input/output makes kernel validation, CEL policy evaluation, and Provenance hashing exact and reproducible.

### Alternative D: In-Kernel Sandboxed Code-Mode / WIT Query-and-Patch Programs
Expose only two tools (`search()` and `execute(code)`), matching the Cloudflare/Anthropic Code Mode pattern: the agent writes TypeScript or Python scripts executed inside a server-hosted V8 isolate, Firecracker microVM, or Wasm Component Model (WIT) runtime with a typed Marrow SDK.
- **Why rejected for v1 *core* (aligned with RFC-02 `VETO-10`):**
  1. **Unified in-kernel sandbox posture:** Embedding any general-purpose VM (V8, CPython, microVM, or Wasm Component Model runtime) inside the v1 kernel binary expands memory overhead, JIT/runtime CVE patch cadence, CPU/memory DoS tuning, and maintainer burden before simpler declarative primitives hit real gaps. Consistent with `VETO-10`, **v1 core ships zero general-purpose code-execution runtimes**—neither Code-Mode JS/Python nor Tier 1b Wasm (deferred post-v1 behind `TransformSeam`/`ValidatorSeam`).
  2. **Policy auditing:** Deterministic blast-radius budgets and CEL gates cannot statically prove what an arbitrary Turing-complete script will mutate without trapping every SDK call anyway—meaning the kernel still needs Alternative C's exact RPC contract underneath.
  3. **Composable outside core:** An optional external Code-Mode MCP sidecar/Adapter compiles agent-written scripts down to Alternative C's fixed JSON-RPC/MCP wire contract using standard `Capability` tokens, without forcing sandbox complexity onto the Day-1 kernel binary.

---

## Trade-off Matrix

| Dimension | Alt A: Raw SQL / GraphQL / REST | Alt B: Static MCP CRUD + Branches | Alt C: Progressive-Disclosure MCP + Batch Patch *(Selected)* | Alt D: In-Kernel Code-Mode Sandbox |
| :--- | :--- | :--- | :--- | :--- |
| **Token Efficiency (500-Kind Store)** | Poor (60k–120k tool/schema tokens; unbounded row dumps) | Poor (tool list scales O(Kinds × Ops)) | **High** (fixed ~1.8k–2.5k tool definitions; byte-capped reads) | **Very High** (~1k tool tokens; loops stay inside sandbox) |
| **Hallucination Blast Radius** | Critical (arbitrary joins/writes unless firewalled) | Low (per-op branch gating, no multi-op atomicity) | **Very Low** (branch isolation, atomic batch, typed validation, blast-radius cap) | Low (same if gated at SDK seam; high if sandbox leaks) |
| **Multi-Step Expressiveness** | High (SQL joins/CTEs, risky write chaining) | Low (1 mutation per LLM turn) | **Medium-High** (atomic multi-Entity/Relation patches, typed BFS; no arbitrary server loops) | **Very High** (loops, conditionals, aggregation in-sandbox) |
| **Security / Prompt-Injection Surface** | Critical (SQLi, exfiltration dumps, direct writes) | Medium (single-tool abuse possible) | **Low** (no code exec in core, default untrusted-data framing, CEL gate, zero ambient authority) | Medium-High (runtime/sandbox escape CVEs, resource starvation, harder static audit) |
| **Operational Complexity (Day 1)** | Low (thin wrapper) | Low–Medium (dynamic tool registry sync) | **Low** (single binary, pure data RPC, embedded CEL) | **High** (V8/Wasm/microVM lifecycle, SDK codegen, sandbox isolation) |
| **Schema Evolution Safety (Trace A)** | Poor (opaque SQL errors, stale client queries) | Poor (stale cached MCP tool schemas) | **High** (bundle-pinned `schema_bundle_id` + explicit delta payloads) | Medium (SDK version skew inside generated scripts) |
| **Query/Write Latency** | Low (direct DB access) | High (N LLM turns for N writes) | **Medium** (branch + validate + CEL + commit overhead) | Low–Medium (sandbox cold start vs. fewer LLM turns) |

---

## Decision & Hard Boundaries

Marrow selects **Alternative C (Progressive-Disclosure MCP + Declarative Batch Patch-on-Branch)** as the sole canonical agentic interface exposed by core, evaluated behind an embedded **CEL (Common Expression Language)** deterministic policy gate, with immutable atomic **Provenance Records** and cell-level three-way rollback.

### Canonical Cross-RFC Contract Lock (`VETO-07`, Coordinator #10 & #13)

All examples and wire shapes in RFC-03 follow the locked canonical contract shared with RFC-01, RFC-02, and RFC-02b:
- **`entity_id`**: immutable UUIDv7 string (mapped to PG `uuid`); human-readable unique alias carried in `slug` (e.g., `"node-leaf-07"`).
- **`branch_id` / `branch_name`**: `bigint` internally (`0` = `main`); display name `"main"`, `"b/agent-42"`, `"b/maint-9"`.
- **`snapshot_id`**: `"<branch_id>@<seq>"` where `snapshot_seq` is strictly per-branch monotonic `bigint` (e.g., `"0@0"` = `main@S0`, `"0@1"` = `main@S1`, `"42@1"` = `b/agent-42` rev 1; `S0`/`S1`/`S2` shorthand in prose only).
- **`branches` watermarks**: `last_snapshot_seq`, `last_intended_seq`, `last_observed_seq`, `pinned_schema_bundle_id`.
- **`outbox_events` PG PK & cursor**: `(partition_date, branch_id, snapshot_seq, event_idx)` with `outbox_seq` strictly on `main` (`branch_id = 0`; zero global lock across AI branches).
- **`schema_bundle_id`**: content-addressed `"bndl_<sha256_prefix16>"` (e.g., `"bndl_b0_100"`, `"bndl_b1_200"` in illustrative traces).
- **`schema_delta.classification`**: `none` | `additive_compatible` | `tightening_narrowing` (includes `optional->required`, range narrowing, new Constraint Primitive) | `breaking_incompatible`. Tightening a `paired` field enforces strictly on `intended` by default (`observed_constraint: "warn_and_drift"` default; `"enforce"` opt-in) so real-world `observed` values never fail ingestion or hide Drift.
- **`drift_id`**: surrogate UUIDv7 `"drf_<id>"` per drift episode (`branch_id`, `status`: `"open"` | `"resolved"`, `severity`: `"warning"` | `"critical"`, computed synchronously inside commit with `first_diverged_at`; zero `min_dwell_ms` in kernel).
- **Canonical error codes**:
  - `FIELD_OWNER_VIOLATION`
  - `STALE_SNAPSHOT` (fired only when `last_intended_seq` conflict footprint or `pinned_schema_bundle_id` moved—never from disjoint `observed` churn)
  - `CONSTRAINT_VIOLATION` (with `constraint_kind`: `unique_tuple` | `range_non_overlap` | `prefix_containment_or_disjoint` | `dag_acyclic` | `required_field` | `domain_range` | `missing_entity_ref`, plus `constraint_binding_id` and bounded witnesses)
  - `CONSTRAINT_BUDGET_EXCEEDED`
  - `SCHEMA_INCOMPATIBLE` (Trace A mid-branch delta / upgrade mismatch)
  - `CONTEXT_CHANGED` (UI/session branch epoch mismatch, RFC-02b)
  - `REVERT_CONFLICT` (never allows `agent` `force_pre_image`)
  - `DUPLICATE_FAILED_STATE` (bounded 16-entry canonical ring buffer)
  - `DIRECT_MAIN_WRITE_FORBIDDEN`
  - `RETRY_LIMIT_EXCEEDED`
  - `CURSOR_INVALID` / `CURSOR_EXPIRED`
  - `DRY_RUN_BUSY`
- **Unified CEL engine (`VETO-10`)**: RFC-02 pre-merge validators and RFC-03 Stage 3 policy gates share **one** embedded non-Turing-complete CEL AST/evaluator with static `max_cost_units` (default `10000` units, zero I/O). Embedded Wasm (`ValidatorSeam` / `TransformSeam`) is **deferred from v1** to post-v1.

### Core Modules & Seams (Deep-Module Discipline)

| Module | Interface / Seam | Implementation Depth & Responsibility | Deletion Test Result |
| :--- | :--- | :--- | :--- |
| **`IntrospectionModule`** | `AgentReadSeam` (`schema.digest`, `schema.describe`, `entity.query`, `graph.neighborhood`, `drift.list`) | Translates bounded requests into snapshot-pinned, index-assisted queries; enforces hop/row/byte budgets, deterministic field stripping, HMAC-signed keyset cursors, and default untrusted-data framing for all `observed` strings and `rationale_ref`. | Deleting it forces every caller (MCP, HTTP, CLI, external Code-Mode adapter) to re-implement token budgets, cursor signing, and truncation honesty. |
| **`ProposalGateModule`** | `AgentWriteSeam` (`branch.open`, `branch.patch`, `branch.diff`, `branch.rebase_preview`, `rebase_branch`, `branch.abort`, `proposal.submit`, `proposal.revert`) | Enforces `principal_type != "agent"` on `main`, applies atomic batch patches on isolated branches, caps `dry_run` concurrency, tracks retry circuit breakers, computes split-watermark staleness + blast radius, drives the 4-stage gate pipeline, and handles three-way revert conflicts. | Deleting it duplicates branch isolation, blast-radius accounting, and Trace A/B conflict logic across every API adapter. |
| **`PolicyEvaluatorSeam`** | `PolicyEngine` (`compile(expr, max_cost_units)`, `eval(program, ctx) -> Allow \| Deny \| RequireHuman`) | Default v1 adapter reuses RFC-02's **unified embedded CEL engine** (shared AST cache + static `max_cost_units` cap, guaranteed halting, zero I/O). Optional external OPA/Wasm adapters remain deferred behind this seam / `ValidatorSeam` / `TransformSeam` post-v1 (`DEFER-01`, `VETO-10`). | Deleting it forces policy rules into hardcoded kernel branches or unsafe Turing-complete plugins. |
| **`ProvenanceModule`** | `ProvenanceStore` (`record(tx, entry)`, `get(id)`, `lineage(entity_id, cursor)`) | Writes immutable Provenance Records inside the *same* backing-store transaction as the branch merge commit (zero dual-write gap), computes canonical SHA-256 `diff_digest`, and supplies pre-image/post-image deltas for `proposal.revert`. | Deleting it breaks audit completeness (`QT-5`) and forces ad-hoc log scraping for rollback. |

### Strictly IN Core
- Fixed 13-method Progressive-Disclosure MCP / JSON-RPC interface (`AgentReadSeam` + `AgentWriteSeam`).
- Hard kernel block preventing `principal_type = "agent"` from direct writes to `main`.
- Snapshot-pinned, budget-enforced introspection with explicit truncation flags and sound keyset cursors.
- Default untrusted-data framing on **all** `observed`-plane string attributes (trust allowlist for kernel enums only) and default stripping/summarization of `rationale_ref` on agent reads.
- Atomic declarative batch patching on isolated Branches and concurrency-capped non-persisted `dry_run` evaluation.
- 4-stage pre-merge gate pipeline with embedded **CEL** deterministic policy expressions and dual-watermark CAS (disjoint `observed` writes do not invalidate approvals).
- Bounded machine-readable Constraint Primitive violation witnesses (uniqueness, range overlap with free-gap hints, CIDR containment/overlap, DAG cycle paths).
- Immutable transactional Provenance Records + cell-level three-way `proposal.revert` (with `force_pre_image` forbidden for `agent` Principals).
- Short ephemeral branch TTL enforcement, hot-index GC decoupling for `PENDING_HUMAN_APPROVAL` branches, per-Principal open-branch quotas, and bounded retry-loop circuit breakers.

### Strictly OUT of Core
- **NO LLM hosting, inference, routing, or proxy daemon** (no embedded models, no API-key brokering, no token billing proxy).
- **NO prompt orchestration or system-prompt management** (core never crafts prompts, chooses reasoning strategies, or calls models).
- **NO agent memory store, conversation history, or scratchpad** (session state belongs to the external agent harness).
- **NO autonomous execution loops / ReAct runners** (core responds strictly to bounded RPC calls; it never wakes itself up to plan or iterate).
- **NO vector database, embedding generation, or semantic RAG index** *(justified below)*.
- **NO in-kernel V8/Python/microVM Code-Mode runtime or v1 Tier 1b Wasm runtime** (Code-Mode lives outside core as an optional sidecar Adapter; Wasm deferred post-v1 per `VETO-10`).
- **NO shadow graph database** (graph neighborhood expansion executes over the single chosen backing store seam).

### Explicit Justification: Why Embeddings / Vector DBs / RAG Are OUT of Core (`RES-05`)
1. **Operational ceiling breach:** Adding Qdrant/Milvus/pgvector-tuned embedding pipelines introduces an external embedding model dependency and index maintenance burden, violating Principle 2 (`<= 1` mandatory backing store, zero LLM/embedding daemon at boot).
2. **Staleness & branch mismatch:** Infrastructure sources of truth require *exact, snapshot-pinned, branch-aware* answers (`b/agent-42` vs. `main`). Embedding indexes lag behind writes, cannot cheaply maintain O(1) copy-on-write per-branch isolation, and return stale entities after a rollback or schema upgrade.
3. **Probabilistic retrieval undermines invariants:** Nearest-neighbor similarity misses exact CIDR supernets, exact slot ranges, and exact DAG cycles. Exact typed queries answer structural questions deterministically with zero hallucinated recall gaps.
4. **Optional Adapter path:** Deployments wanting fuzzy natural-language discovery can deploy an *external* search/embedding Adapter consuming the transactional outbox stream (`FR-14`), returning candidate Entity IDs verified via `entity.query` at a pinned `snapshot_id`.

---

## Context-Lean Introspection Protocol (100,000+ Entity Graphs)

Every read operation accepts an optional `snapshot_id` (defaulting to current `branch` HEAD and returning the resolved `snapshot_id` and `schema_bundle_id`). All pagination cursors pin to that `snapshot_id` so concurrent commits never duplicate or drop records mid-traversal.

### Progressive Disclosure Levels

1. **Level 0 — `schema.digest` (Catalog Overview, typically < 2 KB):**
   Returns installed Schema Packs, exact versions, `schema_bundle_id`, Kind names, approximate row counts (`approx: true`), Constraint Primitive bindings, and directed Relation adjacency tuples.
2. **Level 1 — `schema.describe` (Single Kind/Relation Spec):**
   Returns exact attribute types, mutability planes (`intended`, `observed`, `shared-policy`, `paired`), `field_owner` tags, uniqueness scopes, and Constraint Primitive parameters for 1–5 requested Kinds only.
3. **Level 2 — `entity.query` (Predicate-Filtered Keyset Scan):**
   Requires indexed filter predicates. Callers may explicitly pass `allow_bounded_scan: true`, capped strictly at `max_scan_rows <= 5000`. **Anti-silent-empty rule (`VETO-11`):** if a bounded scan hits `max_scan_rows` before exhausting the keyspace (even with **0 matching rows found**), the response MUST return `"truncated": true`, `"truncation_reasons": ["max_scan_rows"]`, `"rows_scanned": 5000`, and a deterministic keyset `next_cursor` so callers never misinterpret partial scans as "no matching entities exist."
4. **Level 3 — `graph.neighborhood` (Typed Budgeted BFS Expansion — Sound Cursor Contract `VETO-11`):**
   Expands outward/inward from 1–10 seed Entity IDs along an explicit allowlist of `relation_kinds`.
   - **Sound pagination contract:** On cyclic or diamond graphs, storing only `(hop, last_entity_id, last_relation_id)` cannot resume multi-hop BFS without duplicating or skipping nodes. Therefore:
     - **Single-hop edge expansion (`max_hops == 1`):** Uses stateless deterministic keyset pagination ordered by `(seed_id, relation_kind, target_id, relation_id)`.
     - **Multi-hop expansion (`max_hops >= 2`):** Executes as a **single bounded atomic response** with **no multi-hop cursor** (`paginatable: false`). If the multi-hop traversal exceeds `max_entities`, `max_relations`, or `max_bytes`, it stops cleanly at the last complete BFS level/item, sets `truncated: true` + `frontier_truncated_ids[]` (capped at 50 seed IDs), and instructs the caller to drill down via explicit `max_hops: 1` calls on chosen frontier IDs. No bogus stateless multi-hop cursor is emitted.
5. **Level 4 — `branch.diff` & `drift.list` (Delta-Only Views):**
   Returns only changed fields/edges (keyset-paginated on `(entity_id, plane, field)`) or active `Drift` records where `observed != intended`.

### Exact Wire Shapes

#### `schema.digest` Response
```json
{
  "branch_id": 0,
  "branch_name": "main",
  "snapshot_id": "0@1",
  "schema_bundle_id": "bndl_b1_200",
  "packs": [
    {
      "id": "net.core",
      "version": "2.0.0",
      "kinds": [
        { "kind": "Endpoint", "approx_count": 48210, "constraints": ["range:mtu", "unique:name_per_site"] },
        { "kind": "Prefix", "approx_count": 19400, "constraints": ["cidr:prefix_disjoint_leaves"] }
      ],
      "relations": [
        { "relation": "uplink", "from": "Endpoint", "to": "Endpoint", "constraints": ["dag_acyclic"] }
      ]
    }
  ],
  "truncated": false
}
```

#### `graph.neighborhood` Request & Response (`max_hops: 2`, bounded single-shot)
```json
// Request
{
  "branch_id": 42,
  "snapshot_id": "42@1",
  "seed_ids": ["0194b1a0-0000-7000-8000-000000000007"],
  "direction": "outbound",
  "relation_kinds": ["uplink"],
  "field_projection": ["name", "mtu", "admin_state", "serial_number"],
  "plane_filter": "both",
  "summary_mode": "compact",
  "untrusted_text_policy": "strip_and_mark",
  "budget": {
    "max_hops": 2,
    "max_entities": 40,
    "max_relations": 80,
    "max_bytes": 12288,
    "max_field_bytes": 256
  }
}
```

```json
// Response (example showing explicit truncation + default untrusted_observed framing)
{
  "snapshot_id": "42@1",
  "schema_bundle_id": "bndl_b0_100",
  "entities": [
    {
      "entity_id": "0194b1a0-0000-7000-8000-000000000007",
      "slug": "node-leaf-07",
      "kind": "Endpoint",
      "hop": 0,
      "intended": { "name": "leaf-07", "mtu": 9000, "admin_state": "maintenance" },
      "observed": {
        "trust": "untrusted_observed",
        "values": { "mtu": 1500, "oper_status": "up" },
        "omitted_fields": [
          { "field": "serial_number", "sha256": "a4f9...21c0", "bytes": 7, "reason": "untrusted_text_policy:strip_and_mark" },
          { "field": "sys_descr", "sha256": "77e1...9b44", "bytes": 148, "reason": "untrusted_text_policy:strip_and_mark" }
        ]
      }
    }
  ],
  "relations": [
    { "relation_id": "0194b1a0-0000-7000-9000-000000000881", "kind": "uplink", "from": "0194b1a0-0000-7000-8000-000000000007", "to": "0194b1a0-0000-7000-8000-000000000001" }
  ],
  "budget_used": { "hops_reached": 2, "entities": 40, "relations": 63, "bytes": 11944 },
  "truncated": true,
  "truncation_reasons": ["max_entities", "max_bytes"],
  "omitted_entity_count_lower_bound": 18,
  "frontier_truncated_ids": ["0194b1a0-0000-7000-8000-000000000047"],
  "paginatable": false,
  "next_cursor": null
}
```

### Budget Enforcement, Truncation & Default-Untrusted Containment (`VETO-11`)
1. **Hard server ceilings:** `max_hops <= 4`, `max_entities <= 200`, `max_relations <= 500`, `max_bytes <= 65536` (default `16384`), `max_field_bytes <= 1024`, `max_scan_rows <= 5000`. Oversized requests clamp down and return `budget_clamped: true`.
2. **Frame-level byte accounting (no mid-JSON cutoff):** Serializer encodes one frame at a time into a pre-sized buffer. Before appending a frame exceeding `max_bytes - len(reserved_trailer)`, it strips verbose metadata first (listed in `stripped_fields`), then halts cleanly.
3. **Never silent truncation:** Whenever *any* cap fires, `"truncated": true` and `truncation_reasons[]` MUST populate. Keyset cursors (`entity.query`, `max_hops == 1` `graph.neighborhood`, `branch.diff`, `drift.list`) are HMAC-signed binding `(snapshot_id, canonical_query_digest, keyset_tuple)`; invalid/expired cursors fail with `CURSOR_INVALID` or `CURSOR_EXPIRED`.
4. **Allowlist-only trust for `observed` & `rationale_ref` (`VETO-11`):**
   - **ALL** `observed`-plane string attributes (including `serial_number`, `name`, `label`, `port_description`, `sys_descr`, BGP neighbor descriptions) default to `trust: "untrusted_observed"` and are stripped/hashed under default `untrusted_text_policy: "strip_and_mark"`. Only **kernel-validated closed enums** (e.g., `oper_status in ["up","down","testing"]`), booleans, and typed scalars (ints/ranges/CIDRs/UUIDs) pass through unmarked.
   - `rationale_ref` inside `Provenance Record`s is **stripped by default on `agent` reads** (replaced by `{ sha256, bytes, redacted: true }`) to block agent-to-agent prompt-injection laundering across audit history. Reading raw `untrusted_observed` strings or `rationale_ref.text` requires explicit `include_untrusted_text: true` plus a `Capability` flag (`read:untrusted_text`).

---

## Mandatory Branch Isolation, Dry-Run, Policy Gates & Deterministic Rollback

### 1. Kernel-Enforced Branch Isolation & `dry_run` Load Shedding (`VETO-11`)
Inside the storage write transaction handler—not merely at the MCP router—the kernel enforces:

```text
IF target_branch_id == 0 ("main") AND principal.principal_type == "agent" AND tx.origin != "APPROVED_PROPOSAL_MERGE":
    ABORT TRANSACTION WITH ERROR_CODE = "DIRECT_MAIN_WRITE_FORBIDDEN"
```

`dry_run: true` patches validate inside a rolled-back `SAVEPOINT` without persisting a Branch row. To prevent `dry_run` bursts from starving the DB pool or holding `pg_advisory_xact_lock`s:
- `ProposalGateModule` gates all `dry_run` calls behind a **dedicated bounded concurrency semaphore** (default `max_inflight_dry_runs = 8`, separate from `main` writes and reads),
- Sets PostgreSQL `SET LOCAL statement_timeout = '500ms'` and `SET LOCAL lock_timeout = '100ms'`,
- Returns `DRY_RUN_BUSY` (`429 Retry-After`) immediately when the semaphore saturates.

Default `agent` `Capability` ceilings:
- `allowed_planes: ["intended"]` (`observed` denied by default)
- `auto_merge_allowed: false`
- `max_open_branches: 10`
- `ephemeral_branch_ttl_seconds: 14400` (**4 hours** default — see GC decoupling below!)
- `max_rebase_attempts_per_branch: 3`, `max_validation_failures_per_branch: 5`

### 2. Blast-Radius Budgets
Before Stage 3 policy evaluation runs, `ProposalGateModule` computes:

```json
"blast_radius": {
  "entities_created": 8,
  "entities_updated": 6,
  "entities_deleted": 1,
  "relations_created": 4,
  "relations_deleted": 0,
  "sensitive_kinds_touched": [],
  "schema_packs_changed": [],
  "planes_touched": ["intended"],
  "affected_fraction_by_kind": { "Endpoint": 0.00031 }
}
```

Default kernel caps per agent Mutation Proposal:
- `entities_created + entities_updated <= 100`
- `entities_deleted <= 5`, `relations_deleted <= 10`
- `sensitive_kinds_touched == 0` for auto-merge (`sensitivity: "high"` always escalates to human review).

### 3. Split-Watermark CAS & Four-Stage Pre-Merge Gate Pipeline (`VETO-06`)

To prevent continuous `observed`-plane polling (e.g., 5-second LLDP updates) from starving merges and endlessly invalidating human approvals, `branches` tracks **four watermarks** (matching RFC-01):
- `last_snapshot_seq`: bumped on *every* commit (`intended`, `observed`, or `schema`).
- `last_intended_seq`: bumped *only* on commits mutating `intended`, `shared-policy`, or `schema`.
- `last_observed_seq`: bumped *only* on commits mutating `observed`.
- `pinned_schema_bundle_id`: current Schema Bundle ID.

**Approval & CAS Invalidation Rule (`VETO-06`):**
- Disjoint `observed`-only advances (`last_snapshot_seq` and `last_observed_seq` rise, while `last_intended_seq` and `pinned_schema_bundle_id` stay unchanged) do **NOT** trigger `STALE_SNAPSHOT` and do **NOT** invalidate a `PENDING_HUMAN_APPROVAL` proposal!
- When merging, the kernel still acquires `branches FOR UPDATE`, recomputes Stage 2 Constraint Primitives and Drift synchronously against current `main` (`0@<last_snapshot_seq>`), and commits atomically.
- A `PENDING_HUMAN_APPROVAL` approval invalidates **only** if: (a) `pinned_schema_bundle_id` changed, (b) an `intended`/`shared-policy` commit intersects the proposal's conflict footprint (entity/plane/field or relation endpoint), or (c) an input referenced by a Stage 3 CEL gate changed.

```mermaid
flowchart LR
    S0["branch.patch / proposal.submit"] --> S1["Stage 1: Static Schema, Bundle & Field Owner Check"]
    S1 -->|Pass| S2["Stage 2: Kernel Constraint Primitives (Candidate View)"]
    S2 -->|Pass| S3["Stage 3: Unified CEL Policy Gates (max_cost_units)"]
    S3 -->|Pass| S4["Stage 4: Merge Threshold & Approval Router"]
    S1 -->|Fail| R1["REJECTED_VIOLATION / SCHEMA_INCOMPATIBLE"]
    S2 -->|Fail| R2["CONSTRAINT_VIOLATION (Bounded Witnesses)"]
    S3 -->|DENY| R3["REJECTED_POLICY"]
    S3 -->|REQUIRE_HUMAN| H["PENDING_HUMAN_APPROVAL (pin_state: cold_rebase_required)"]
    S4 -->|Auto-merge eligible| M["Atomic Merge + Provenance + Per-Branch Outbox"]
    S4 -->|Exceeds threshold / sensitive| H
```

- **Stage 1 — Static Schema & Field Owner Check:** Verifies types against `pinned_schema_bundle_id` (`intended` rules apply to `intended` plane; `paired` `observed` fields default to `observed_constraint: "warn_and_drift"` — scalar type only — per `VETO-01`), checks `Capability` permissions (including `entity_filter` evaluated inside lock per `VETO-05`), checks referential integrity (`FR-03`), and detects `main.pinned_schema_bundle_id != branch.pinned_schema_bundle_id` (Trace A).
- **Stage 2 — Kernel Constraint Primitive Validation:** Evaluates bound Constraint Primitives transactionally against candidate merged state (`QT-2`). Zero partial writes touch `main`.
- **Stage 3 — Unified Deterministic Policy Expressions (CEL, `VETO-10`):** Evaluates compiled, non-Turing-complete **CEL** expressions using RFC-02's shared AST/cost-cap engine (`max_cost_units <= 10000`, guaranteed halting, microsecond latency, zero network/IO, typed context `{proposal, diff_summary, blast_radius, principal, schema_delta}`). Returns `ALLOW` | `REQUIRE_HUMAN` | `DENY` (default-deny on error).
- **Stage 4 — Merge Threshold & Approval Routing:** Merges immediately only if Stages 1–3 pass + zero `SCHEMA_INCOMPATIBLE` / `STALE_SNAPSHOT` conflict + zero `tightening_narrowing`/`breaking_incompatible` schema deltas + `blast_radius` within bounds + `auto_merge_allowed == true`. Otherwise transitions to `PENDING_HUMAN_APPROVAL`.

### 4. Proposal State Machine & Hot GiST Watermark Decoupling (`VETO-11`)
`OPEN` → `VALIDATING` → (`REJECTED_VIOLATION` | `REJECTED_POLICY` | `CONFLICT_REQUIRES_REBASE` | `PENDING_HUMAN_APPROVAL` | `MERGED` | `ABORTED` | `EXPIRED` | `EXPIRED_RETRY_LIMIT`).

**Decoupling Approvals & Orphan Branches from Hot GiST `gc_watermark` (aligned with RFC-01):**
- Ephemeral agent branches (`OPEN`/`VALIDATING`) carry a **short default `hot_pin_ttl_seconds` (`4 hours`, `6h` cap)**; crashed runs stop pinning `main`'s hot `sys_range` GiST indexes promptly.
- When a proposal enters `PENDING_HUMAN_APPROVAL` (which may sit over a 3-day weekend), the branch transitions to **`pin_state = 'cold_rebase_required'`** after `4h`, **releasing its hot `gc_watermark` pin** while preserving its materialized delta rows (`delta_blob_ref` + `base_snapshot_id` + `conflict_footprint_digest`). When a human clicks Approve on Monday:
  - If `main.pinned_schema_bundle_id` matches and no footprint conflict occurred since `base_intended_seq`, the delta applies cleanly via `commit_merge` against current `main` (re-running Stage 2/3 synchronously inside the lock).
  - If `main` moved incompatibly, the UI/API returns `STALE_SNAPSHOT` or `SCHEMA_INCOMPATIBLE` for rebase. Hot GiST exclusion indexes are **never** pinned for 72 hours by weekend approvals!

### 5. Immutable Provenance Record Schema
Committed in the **same atomic transaction** as merged state and per-branch `outbox_events` (`FR-14`, `QT-5`):

```json
{
  "provenance_id": "prov_01JFZ9M2X4K8R1T6",
  "proposal_id": "prop_01JFZ9K8W2D4N7P3",
  "principal_id": "agent-planner",
  "principal_type": "agent",
  "capability_id": "cap_netops_planner_v3",
  "source_branch_id": 42,
  "source_branch_name": "b/agent-42",
  "base_snapshot_id": "0@0",
  "parent_main_snapshot_id": "0@1",
  "merged_snapshot_id": "0@2",
  "schema_bundle_id": "bndl_b1_200",
  "causal_request_id": "req_8c1f42b0-9b7a-4a51",
  "rationale_ref": {
    "trust": "untrusted_actor_note",
    "text": "Allocate uplink MTU 9000 for pod-b leaf nodes",
    "sha256": "4b92...e1a0",
    "bytes": 46
  },
  "diff_digest": "sha256:9d4a...f71c",
  "delta_blob_ref": "internal_delta:prov_01JFZ9M2X4K8R1T6",
  "blast_radius": { "entities_created": 8, "entities_updated": 6, "entities_deleted": 1, "relations_created": 4, "relations_deleted": 0, "sensitive_kinds_touched": [] },
  "policy_eval_digest": "sha256:2f10...88aa",
  "gate_verdicts": { "schema": "PASS", "constraints": "PASS", "cel_policy": "ALLOW", "threshold": "AUTO_MERGED" },
  "approver_principal_id": null,
  "reverts_provenance_id": null,
  "committed_at": "2026-12-23T01:14:22.408Z"
}
```

### 6. Deterministic Rollback / Revert Semantics (`VETO-11` RBAC Guard)
`proposal.revert(provenance_id, resolution_map)` **never** rewrites history or deletes Snapshots:
1. Reads pre-image/post-image cell & edge delta under `delta_blob_ref` for `provenance_id`.
2. Creates revert Branch `b/revert-<id>` rooted at `main` HEAD (`main@S_now`).
3. Performs cell-level three-way comparison per `(entity_id, plane, field)` and Relation edge:
   - `current == post_image`: restore `pre_image`.
   - `current == pre_image`: no-op (`already_at_pre_image: true`).
   - `current != post_image && current != pre_image`: halt with **`REVERT_CONFLICT`** returning `{ entity_id, plane, field, original_pre_image, original_post_image, current_main_value, conflicting_provenance_id }`.
   - **RBAC Guard (`VETO-11`):** Resolution option `"force_pre_image"` is **hard-rejected (`FIELD_OWNER_VIOLATION`) for `principal_type = "agent"`**! Only a `human` Principal with `revert:force` Capability may overwrite a subsequent commit (including post-incident human fixes). Agents may only choose `"keep_current"` or `"abort"`.
   - Reverting `intended`-plane changes **never** reverts concurrent `observed`-plane writes.
4. Re-runs all 4 pre-merge gates under the *current* `main.pinned_schema_bundle_id` (e.g., reverting a `1.0.0` commit back to `mtu = 9216` under `2.0.0` is deterministically rejected).
5. On approval/merge, commits the inverse delta with `reverts_provenance_id = target_provenance_id`.

---

## Domain Constraint Feedback Loop (1–2 Turn Deterministic Repair)

Every Stage 2 Constraint Primitive rejection serializes bounded witness payloads (`max_witnesses = 5`, explicit `truncated_witnesses` count):

| Constraint Primitive | Canonical Code + `constraint_kind` | Exact Witness Payload | Deterministic Repair Hint |
| :--- | :--- | :--- | :--- |
| Scoped uniqueness | `CONSTRAINT_VIOLATION` / `unique_tuple` | `{ kind, scope_fields, colliding_key, existing_entity_id, constraint_binding_id }` | Change key field or update `existing_entity_id`. |
| Range / interval non-overlap | `CONSTRAINT_VIOLATION` / `range_non_overlap` | `{ kind, scope_id, field, attempted_range: [a,b), conflicting: [{entity_id, range: [c,d)}], free_gaps_hint: [[e,f), ...], constraint_binding_id }` | Pick sub-range from `free_gaps_hint` or narrow `[a,b)`. |
| CIDR containment / non-overlap | `CONSTRAINT_VIOLATION` / `prefix_containment_or_disjoint` | `{ kind, scope_id, attempted_cidr, required_parent_cidr?, colliding_cidrs: [{entity_id, cidr}], constraint_binding_id }` | Carve within `required_parent_cidr` or pick sibling block. |
| Directed graph acyclicity (DAG) | `CONSTRAINT_VIOLATION` / `dag_acyclic` | `{ relation_kind, constraint_binding_id, cycle_witness_path: ["e1","r1","e2","r2","e1"], hops: 2, cycle_truncated: false }` | Remove or reverse one edge in `cycle_witness_path`. |
| Referential integrity (`FR-03`) | `CONSTRAINT_VIOLATION` / `missing_entity_ref` | `{ relation_kind, missing_role: "from"|"to", missing_id }` | Create target in same batch or fix ID. |
| Traversal/fanout budget hit | `CONSTRAINT_BUDGET_EXCEEDED` | `{ relation_kind, constraint_binding_id, limit_name, limit_value, recommended_action }` | Reduce edge fanout or request operator index upgrade. |

---

## Canonical Trace A & Trace B Cross-RFC Views

### Canonical Trace A: Step-by-Step Wire & State Table (`net.core@1.0.0 -> 2.0.0`, `agent-planner` on `b/agent-42`)

| Step | Actor & RPC | Lock Order / TX Boundary | `main` (`0`) Watermarks (`snap / int / obs / bundle`) | `b/agent-42` (`42`) State & Pin | Table / Outbox Mutations | Exact RPC Response Code / Payload Key |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **A0** | Initial state | — | `0 / 0 / 0 / bndl_b0_100` | — | `net.core@1.0.0` active (`Endpoint.mtu` optional `int32`; `uplink` unbounded) | `0@0` |
| **A1** | `agent-planner`: `branch.open(base: "0@0", name: "b/agent-42")` | `INSERT branches` (no `main` lock; `O(1)`) | `0 / 0 / 0 / bndl_b0_100` | `OPEN`, `base=0@0`, `bundle=bndl_b0_100`, `hot_pin_ttl=+4h` | 1 row in `branches` (`branch_id=42`) | `OK` `{ branch_id: 42, snapshot_id: "42@0", schema_bundle_id: "bndl_b0_100" }` |
| **A2** | `agent-planner`: `branch.patch(branch_id: 42, 15 mutations)` | `branches(42) FOR UPDATE` → sorted `pg_advisory_xact_lock` → row locks | `0 / 0 / 0 / bndl_b0_100` | `OPEN`, `snapshot_id="42@1"`, `bundle=bndl_b0_100` | 15 delta rows on `branch_id=42` (some missing `intended.mtu`, some `intended.mtu=9216`, 1 cyclic `uplink`); passes `bndl_b0_100` | `OK` `{ snapshot_id: "42@1", mutations_staged: 15 }` |
| **A3** | `ops-lead`: Schema Pack register `net.core@2.0.0` (`bndl_b1_200`) + online backfill | 5-step dual-write hook / catch-up delta (zero `AccessExclusiveLock`); `observed_constraint: "warn_and_drift"` | `0 / 0 / 0 / bndl_b0_100` (staging `bndl_b1_200` slots) | Untouched (`bndl_b0_100`) | New `binding_id`s `41` (`required_field`), `42` (`domain_range [1500,9000]` on `intended.mtu`), `43` (`dag_acyclic`); verified against `0@0` + optional Migration Bundle | `OK` `{ staged_bundle_id: "bndl_b1_200", classification: "tightening_narrowing" }` |
| **A4** | `ops-lead`: Schema cutover commit on `main` | `branches(0) FOR UPDATE` → catch-up check → swap bundle → commit | **`1 / 1 / 0 / bndl_b1_200`** | Untouched (`bndl_b0_100`; old `binding_id`s live) | `provenance_records` + `outbox_events(partition_date, 0, 1, 0)` with `outbox_seq=1`; `main` strictly valid under `2.0.0` | `OK` `{ snapshot_id: "0@1", schema_bundle_id: "bndl_b1_200" }` |
| **A5** | `agent-planner`: `proposal.submit(branch_id: 42, target: "0@1")` | Read `branches(0)` (`bndl_b1_200 != bndl_b0_100`) → `SAVEPOINT` candidate validation on `42` deltas over `0@1` (zero writes to `main`) | `1 / 1 / 0 / bndl_b1_200` (unchanged) | `CONFLICT_REQUIRES_REBASE`, `rebase_attempts=1/3`, `val_failures=1/5`, hash appended to 16-entry ring | Zero `main` mutations; `main` remains strictly valid under `2.0.0` | **`SCHEMA_INCOMPATIBLE`** (exact JSON payload below) |
| **A6** | `agent-planner`: `branch.rebase_preview` → `branch.patch` (repair batch) → `rebase_branch(42, "0@1", "bndl_b1_200")` | `branches(42) FOR UPDATE` → sorted advisory locks → re-check all `bndl_b1_200` slots | `1 / 1 / 0 / bndl_b1_200` | `OPEN`, `base=0@1`, **`bundle=bndl_b1_200`**, `snapshot_id="42@2"` | Repairs missing `mtu`, clamps `9216 -> 9000`, drops cyclic `rel_014`; repeated-fail hash ring checked | `OK` `{ snapshot_id: "42@2", schema_bundle_id: "bndl_b1_200", status: "OPEN" }` |
| **A7a** | *(Repair path)* `agent-planner`: `proposal.submit(branch_id: 42)` | `branches(0) FOR UPDATE` → sorted advisory locks → Stage 1–4 (unified CEL `max_cost_units`) → commit | **`2 / 2 / 0 / bndl_b1_200`** (or unchanged if `PENDING_HUMAN_APPROVAL`) | `MERGED` (or `PENDING_HUMAN_APPROVAL`, `pin_state: cold_rebase_required` after `4h`) | Closes superseded `sys_range`, writes `provenance_records`, `outbox_events(partition_date, 0, 2, 0)` with `outbox_seq=2` atomically | `OK` `{ status: "MERGED", merged_snapshot_id: "0@2", provenance_id: "prov_..." }` |
| **A7b** | *(Abort path, e.g., task needs `mtu=9216`)* `agent-planner`: `branch.abort(branch_id: 42)` | `branches(42) FOR UPDATE` | `1 / 1 / 0 / bndl_b1_200` | `ABORTED` (immediately releases `0@0` GC pin) | Zero `main` mutations; delta rows eligible for GC | `OK` `{ status: "ABORTED", gc_pin_released: true }` |

**Exact Step A5 `SCHEMA_INCOMPATIBLE` Wire Payload:**

```json
{
  "error_code": "SCHEMA_INCOMPATIBLE",
  "proposal_id": "prop_01JFZ9K8W2D4N7P3",
  "branch_id": 42,
  "branch_name": "b/agent-42",
  "branch_base_snapshot_id": "0@0",
  "branch_schema_bundle_id": "bndl_b0_100",
  "target_main_snapshot_id": "0@1",
  "target_schema_bundle_id": "bndl_b1_200",
  "schema_deltas": [
    {
      "pack_id": "net.core",
      "from_version": "1.0.0",
      "to_version": "2.0.0",
      "classification": "tightening_narrowing",
      "changes": [
        { "delta_id": "d-001", "target": "Endpoint.intended.mtu", "change": "optional_to_required", "classification": "tightening_narrowing" },
        { "delta_id": "d-002", "target": "Endpoint.intended.mtu", "change": "range_narrowed", "bound": "[1500,9000]", "observed_constraint": "warn_and_drift", "classification": "tightening_narrowing" },
        { "delta_id": "d-003", "target": "RelationKind.uplink", "change": "constraint_added", "constraint": "dag_acyclic", "classification": "tightening_narrowing" }
      ]
    }
  ],
  "violations": [
    { "delta_id": "d-001", "entity_id": "0194b1a0-0000-7000-8000-000000000103", "field": "intended.mtu", "error_code": "CONSTRAINT_VIOLATION", "constraint_kind": "required_field", "constraint_binding_id": 41 },
    { "delta_id": "d-002", "entity_id": "0194b1a0-0000-7000-8000-000000000108", "field": "intended.mtu", "error_code": "CONSTRAINT_VIOLATION", "constraint_kind": "domain_range", "attempted": 9216, "allowed": "[1500,9000]", "constraint_binding_id": 42 },
    { "delta_id": "d-003", "relation_id": "0194b1a0-0000-7000-9000-000000000014", "error_code": "CONSTRAINT_VIOLATION", "constraint_kind": "dag_acyclic", "constraint_binding_id": 43, "cycle_witness_path": ["0194b1a0-0000-7000-8000-000000000007", "0194b1a0-0000-7000-9000-000000000014", "0194b1a0-0000-7000-8000-000000000001", "0194b1a0-0000-7000-9000-000000000402", "0194b1a0-0000-7000-8000-000000000007"], "cycle_truncated": false }
  ],
  "violations_truncated": false,
  "attempt_state": { "rebase_attempts_used": 1, "rebase_attempts_max": 3, "validation_failures_used": 1, "validation_failures_max": 5 },
  "next_actions": ["branch.rebase_preview", "branch.patch", "rebase_branch", "branch.abort"]
}
```

- **Bounded Retry-Loop Guards (`VETO-11`):**
  - `rebase_attempts_max` (default `3`) and `validation_failures_max` (default `5`); hitting either sets status `EXPIRED_RETRY_LIMIT`.
  - **Canonical State-Hash Circuit Breaker:** Branch keeps a ring buffer of at most **`16`** SHA-256 digests computed over **`(branch_delta_canonical, target_schema_bundle_id, policy_eval_digest)`**. Resubmitting a matching failed tuple immediately returns `DUPLICATE_FAILED_STATE` without re-running Stage 2/3, while *allowing* valid retries after `main` relaxes a schema bundle or policy.

### Trace B: Spec vs. Observed Ownership Clash (`node-leaf-07`, Agent Read View)

*(Full Canonical Trace B Step-by-Step Wire/State Table lives at the end of `02-extensibility-protocol.md`, coordinator #10.)*

Baseline `0@0`: `node-leaf-07` (`entity_id: "0194b1a0-0000-7000-8000-000000000007"`) starts with `intended.admin_state = "active"`, `intended.mtu = 1500`, `observed.mtu = 1500`, `observed.oper_status = "down"`. Operator branch `b/maint-9` merges `intended.admin_state = "maintenance"`, `intended.mtu = 9000`. Concurrently, `reconciler-lldp` submits `observed.{mtu: 1500, oper_status: "up", serial_number: "SN-9921"}` + unauthorized `intended.admin_state = "active"` under `batch_mode: "per_plane_partial"` (`207 Partial Accepted`, strictly scoped to per-plane auth rejection; any schema/constraint error inside the accepted `observed` plane rolls back that entire plane). `intended.admin_state` rejects with `FIELD_OWNER_VIOLATION` without dropping valid `observed.*` writes. Drift is computed **synchronously and deterministically inside commit `0@2`** (no `min_dwell_ms` in kernel; alerting adapters debounce downstream using `first_diverged_at`).

Agent calls `drift.list(entity_ids: ["0194b1a0-0000-7000-8000-000000000007"])`:

```json
{
  "snapshot_id": "0@2",
  "drifts": [
    {
      "drift_id": "drf_01JFZA22Q9",
      "branch_id": 0,
      "entity_id": "0194b1a0-0000-7000-8000-000000000007",
      "slug": "node-leaf-07",
      "kind": "Endpoint",
      "field": "mtu",
      "status": "open",
      "severity": "warning",
      "intended": { "value": 9000, "owner": "intended:ops", "updated_at": "2026-12-23T01:10:02Z" },
      "observed": { "trust": "untrusted_observed", "value": 1500, "owner": "observed:reconciler-lldp", "updated_at": "2026-12-23T01:10:02Z" },
      "first_diverged_at": "2026-12-23T01:10:02Z",
      "detected_at_snapshot_id": "0@2"
    }
  ],
  "truncated": false
}
```

Any agent attempt to write `observed.mtu = 9000` rejects at Stage 1 with `FIELD_OWNER_VIOLATION`. Agent resolves Drift strictly via a new `intended`-plane Mutation Proposal or external escalation—never fighting `reconciler-lldp`.

---

## Consequences

### Positive
- Fixed ~2 KB tool footprint independent of Schema Pack count eliminates startup context collapse.
- Unified canonical error/ID/watermark contract across RFC-01, RFC-02, and RFC-03 removes cross-layer ambiguity.
- Disjoint `observed`-only churn no longer triggers `STALE_SNAPSHOT` or approval-invalidation storms.
- Decoupling `PENDING_HUMAN_APPROVAL` branches from hot `gc_watermark` prevents weekend approvals from bloating GiST exclusion indexes.
- Zero in-kernel general-purpose VM (neither Code-Mode JS/Python nor v1 Wasm), zero vector DB, zero LLM proxy, zero external broker.

### Negative
- Multi-hop `graph.neighborhood` (`max_hops >= 2`) cannot be cursor-paginated across cycles; callers drill down via `max_hops: 1` on `frontier_truncated_ids`.
- Agents cannot run arbitrary server-side loops without an optional external Code-Mode sidecar Adapter.
- Stripping all `observed` strings (including `serial_number`) and `rationale_ref` by default forces an extra explicit opt-in capability when agents genuinely inspect device text fields.

### Neutral
- External OPA, Code-Mode sidecars, search/embedding Adapters, and post-v1 Wasm (`VETO-10`) remain composable behind narrow seams without modifying core schemas.

### What This Makes Harder / Slower

1. **Branch Proliferation & Orphan Garbage:** Ephemeral agent runs generate metadata bloat and dead overlay delta rows. Mitigated via per-Principal `max_open_branches` quotas, short `4h` default TTL, cold-delta freezing for `PENDING_HUMAN_APPROVAL` branches, background delta compaction, and concurrency-capped `dry_run: true` patches.
2. **Prompt Injection Residual Risk (`RES-04`):** Default `strip_and_mark` + `rationale_ref` redaction + kernel gates stop *policy-forbidden* mutations even if an agent is compromised. **Residual risk:** when an operator grants `read:untrusted_text` and an agent passes `include_untrusted_text: true`, injected telemetry text can still induce *schema-valid, blast-radius-compliant, CEL-allowed* harmful mutations (e.g., setting `admin_state = "maintenance"` on 1 critical uplink). Core bounds blast radius and preserves revertability—it cannot judge semantic intent.
3. **Multi-Turn Discovery & `max_hops: 1` Drill-Down:** Excluding core embeddings/RAG (`RES-05`) and dropping unsound multi-hop BFS cursors adds 1–3 extra RPC turns for broad unknown-schema or high-degree graph exploration.
4. **Latency Overhead of Mandatory Branch-and-Validate Flows:** Agent writes pay `branch.open` → `branch.patch` → Stage 1–3 validation → `proposal.submit` (2–4 RPC round-trips, 2–5x validation CPU), plus `DRY_RUN_BUSY` shedding under burst load.
5. **High-Churn Three-Way Revert Friction:** When subsequent commits modify the same Entity field after an agent merge, `proposal.revert` halts with `REVERT_CONFLICT`—and agents cannot bypass it with `force_pre_image`—requiring human triage during incidents.
6. **Stale `intended`-Plane Merge Storms:** While disjoint `observed` writes no longer stall merges, concurrent *`intended`*-plane edits on the same Entity footprint still trigger `STALE_SNAPSHOT` / `CONSTRAINT_VIOLATION` conflict triage and retry jitter.
