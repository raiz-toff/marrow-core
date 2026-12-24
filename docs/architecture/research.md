# Key Architectural Clashes & Adversarial Resolution Log

**Status:** Converged (Phase 3 — Post-Red-Team Sign-Off)
**Date:** 2026-12-23
**Deliverable:** Deliverable 1 — Summary of debates, rejected options, tightened constraints, and verified Traces A & B.
**Sources:** `rfcs/01-systems-primitives.md`, `rfcs/02-extensibility-protocol.md`, `rfcs/02b-ui-extensibility.md`, `rfcs/03-ai-agentic-runtime.md`, `rfcs/04-red-team-audit.md`.

---

## 1. How the Five Tightening Constraints Shaped Convergence

Every major design fork was resolved by enforcing the five hard gates in `constitution.md` and `system-architecture-critic/SKILL.md`:

| Gate | Constraint | What It Eliminated Immediately |
| :--- | :--- | :--- |
| **Gate 1** | Day-1 Operational Ceiling (1 binary + `<= 1` stateful backing store) | XTDB 2.x distributed mode (Kafka + object store), Infrahub-style Neo4j + Postgres + Redis + RabbitMQ + Prefect stacks, mandatory Kafka/Debezium event buses, embedded vector DBs/RAG indices. |
| **Gate 2** | No Invented DB Engines / Anti-Hybrid-Soup Rule | FoundationDB + custom planner/indexes, custom WAL/Prolly-tree engine from scratch, dual-writing Neo4j + PostgreSQL. |
| **Gate 3** | Deterministic Set-Math Without Hardcoded DCIM/IPAM or O(N) Plugin Scans | Untyped EAV / catch-all JSONB bags, Dolt/Doltgres (missing GiST/`cidr`/ranges/`EXCLUDE`), Neo4j (missing ranges/`cidr`/`EXCLUDE`), SQLite (single-writer lock + missing range/`cidr`/GiST), callback-based full-table plugin validation. |
| **Gate 4** | Mandatory Cross-Layer Stress Traces (A & B) | Hand-waved online schema backfills, wall-clock `min_dwell_ms` Drift suppression inside kernel, single-watermark CAS invalidated by `observed` polling, inconsistent cross-RFC wire codes. |
| **Gate 5** | UI Plugin Isolation & Upgrade Survival | Module Federation / dynamic ESM React remotes (singleton React breakage + cookie/CSS bleed), Chromium-only `credentialless` as primary isolation, iframe-only inline table cells, unguarded `context_epoch` mutation rewriting. |

---

## 2. Major Architectural Clashes & Rejected Options

### Clash 1: Branchable Prolly-Trees vs. Native Graph vs. Single-Store PostgreSQL 18+ Overlay
- **Contenders:** PostgreSQL 18+ snapshot-interval overlay (`Alt A`) vs. Dolt/Doltgres (`Alt B`) vs. Neo4j + property overlay (`Alt C`) vs. XTDB 2.x (`Alt D`) vs. SQLite/FoundationDB.
- **Why `Alt A` Won:** Doltgres lacks `inet`/`cidr`, range types, GiST, `btree_gist`, and `EXCLUDE USING gist`. Neo4j lacks ranges, `cidr`, and exclusion constraints while penalizing multi-branch filtering. XTDB 2.x solves linear time-travel rather than divergent writable branches and lacks strict write-time exclusion constraints. SQLite cannot sustain concurrent Dual-Plane writes or GiST exclusions. FoundationDB violates the "no invented database engine" rule. PostgreSQL 18+ natively provides B-tree partial `UNIQUE`, `int4range`/`int8range`/`tstzrange`, `inet_ops` GiST, and `EXCLUDE USING gist` (plus PG 18 `WITHOUT OVERLAPS`).
- **What Was Conceded:** Marrow **owns and tests** the snapshot-interval `sys_range` overlay, branch anti-join queries, 3-way conflict engine, and GC watermarker. Unbounded multi-hop graph analytics are slower than Neo4j (`RES-02`), and `main` commit serialization caps single-node TPS (`RES-01`).

### Clash 2: Embedded Wasm Component Model in v1 (`VETO-10`)
- **The Clash:** `extensibility-architect` originally proposed embedding Wasmtime/Wazero (Tier 1b Wasm Component Model / WIT) in v1 alongside CEL (Tier 1a) and external Reconcilers (Tier 2). `ai-runtime-architect` simultaneously rejected embedding a Wasm/JS/Python Code-Mode VM inside the kernel binary citing JIT/memory/CVE risk.
- **Red-Team Ruling:** Direct cross-RFC security contradiction and second-system bloat. `componentize-py` emits 5–15 MB bundles and TinyGo restricts reflection/stdlib, leaving Rust as the only low-friction target—unjustified for normalizers like BGP community formatting.
- **Resolution:** Retain narrow `ValidatorSeam` / `TransformSeam` interfaces in v1. Ship **Tier 0 (declarative Constraint Primitives) + unified embedded CEL (`max_cost_units <= 10000`) + Tier 2 (external Reconcilers)**. Defer Wasm (`DEFER-01`) until a real production Schema Pack hits a gap neither CEL nor Tier 2 can solve.

### Clash 3: Global Gapless `stream_cursor` vs. Per-Branch `snapshot_seq` (`VETO-02`)
- **The Clash:** `systems-architect` serialized commits *per-branch* via `branches FOR UPDATE`, while `extensibility-architect` specified a *global* gapless `stream_cursor` on a daily-partitioned `outbox_events` table whose `PRIMARY KEY (stream_cursor)` was invalid PostgreSQL DDL (omitting the partition key `partition_date`).
- **Resolution:** Per-branch monotonic `snapshot_seq` is primary everywhere; `outbox_events` uses valid PG 18 partitioned `PRIMARY KEY (partition_date, branch_id, snapshot_seq, event_idx)`. A gapless `outbox_seq` is assigned **strictly on `main` (`branch_id = 0`)** under `main`'s row lock—zero global lock across staging/AI branches. Durable `idempotency_keys` (`7-day` TTL, `<= 16 KiB` cached receipt) guarantees safe network retries.

### Clash 4: Single-Watermark CAS vs. High-Frequency `observed` Polling (`VETO-06`)
- **The Clash:** `systems-architect` originally rejected merges when `main.last_snapshot_seq > base_snap`, and `ai-runtime-architect` invalidated `PENDING_HUMAN_APPROVAL` whenever `main` advanced.
- **Red-Team Attack:** With LLDP Reconcilers committing `observed` updates every 5 seconds, `main` advances 60 times during a 5-minute human review window—permanently starving operator merges and AI approvals!
- **Resolution:** Split `branches` watermarks into `(last_snapshot_seq, last_intended_seq, last_observed_seq, pinned_schema_bundle_id)`. Disjoint `observed`-only advances **never** trigger `STALE_SNAPSHOT` or invalidate approvals. Approvals invalidate only when `pinned_schema_bundle_id` changes, `intended` conflicts intersect the proposal's read/write footprint, or a CEL gate input shifts.

### Clash 5: `min_dwell_ms` & `207 Partial Accepted` vs. `FR-01`/`FR-02`/`FR-13` (`VETO-05`)
- **The Clash:** `extensibility-architect` put `min_dwell_ms: 5000` inside kernel `drift_policy` and defaulted Reconcilers to `207 Partial Accepted`.
- **Red-Team Attack:** Holding a `branches FOR UPDATE` lock for 5 seconds kills throughput; emitting Drift via a wall-clock timer makes reading Snapshot `0@2` non-deterministic (`FR-01` violation!).
- **Resolution:** Removed `min_dwell_ms` from kernel completely. Drift records are created **synchronously and deterministically** inside the committing transaction with `first_diverged_at` (`alert_policy_hint.debounce_ms` passes verbatim to external alerting consumers). `207 Partial Accepted` applies **strictly to authorization-level per-plane separation**; any schema or constraint error inside an accepted plane rolls back that entire plane atomically.

### Clash 6: `closure` DAG Branch Overlay, Deadlocks & Hot GiST Bloat (`VETO-03`, `VETO-11`)
- **The Clash:** Copying `main`'s closure table on branch creation breaks `QT-3` (`O(1)` branch creation); uncoordinated advisory + row locks deadlock (`40P01`); 24–72h weekend `PENDING_HUMAN_APPROVAL` branches pin `gc_watermark` and trap dead `sys_range` tuples in hot GiST exclusion indexes.
- **Resolution:**
  - Additive-only branches (`Δ- = ∅`) run delta-endpoint super-graph BFS over `C_base@S_base` in $O(|\Delta_b|^2 \log |C|)$ without copying `main`'s closure table; branches deleting inherited edges (`Δ- ≠ ∅`) fall back to bounded `indexed_walk`.
  - One global lock acquisition hierarchy across all transactions: `branches FOR UPDATE` asc → `pg_advisory_xact_lock` asc → row locks asc.
  - Ephemeral agent branches carry `hot_pin_ttl_seconds = 4h` (6h cap). Upon expiry, even `PENDING_HUMAN_APPROVAL` branches transition `pin_state: 'pinned' -> 'cold_rebase_required'`, releasing hot GiST `gc_watermark` pins while retaining branch delta rows intact.

### Clash 7: Cross-RFC Wire/Schema Drift & Incomplete Constraint Specs (`VETO-01`, `VETO-04`, `VETO-07`)
- **The Clash:** The three Phase 1 RFCs independently invented conflicting names for delta classes, error codes, snapshot IDs, witness fields, and `drift_records`, and left gaps around `S0..S1` backfill TOCTOU, `paired` `observed` tightening, `unique_scoped` `key_canonical`, `prefix_cidr` intermediate `/16` reparenting, `FR-03` delete-vs-reference races, and CEL `Rack.u_height` shrink blind spots.
- **Resolution:** Unified canonical IDs (`entity_id` UUIDv7, `snapshot_id: "<branch_id>@<seq>"`, `drf_<uuidv7>`, `bndl_<hex16>`), error codes, 4-variant `MergeConflictReport`, TOCTOU-free 5-step dual-write backfill + signed `migration.yaml` (`CONV-05`: `clamp_range` runs strictly inside signed Migration Bundles, never silent coercion), `observed_constraint: "warn_and_drift"` default on `paired` fields, length-prefixed `key_canonical`, atomic `prefix_cidr` reparenting (`max_reparent_children = 5000`), lock-time `FR-03` checks, and mandatory `reverse_dependencies[]` on CEL gates.

### Clash 8: React Module Federation vs. Universal Iframes vs. Two-Tier UI Seam (`VETO-08`, `VETO-09`)
- **The Clash:** Module Federation failed Principle 9 immediately (React major-version breakage, ambient cookie theft, CSS bleed). Universal iframes spawn 50+ browser documents on 50-row tables. Pure Remote-UI blocks topology canvases and React/WebGL libraries. Round 1 of `02b` still had critical browser-security gaps: missing Tier A Worker CSP, Chromium-only `credentialless`, subdomain `Domain=` cookie leakage, `connect-src 'none'` failing to stop XSS from hijacking `port2`, `context_epoch` silently rewriting in-flight `mutation.propose` targets, undefined `columnar-bin-v1`, and cooperative-only keyboard-trap escape.
- **Resolution:** Two-Tier UI Extension Seam sharing `marrow.ui.sdk/v1` (`1` CSP-locked shared Web Worker per extension ID for Tier A inline slots; distinct eTLD+1 Profile 1 or opaque-origin Profile 2 sandboxed `<iframe>` Webviews for Tier B tabs/canvases/pages). Added nonce-guarded `MessageChannel` handshake, mandatory host-chrome diff confirmation sheet on `mutation.propose`, client-asserted `{ expected_context_epoch, expected_branch_id, idempotency_key }` → `CONTEXT_CHANGED`, 32-byte little-endian `"MBG1"` `columnar-bin-v1` byte layout (zero kernel `positions`), and host-rendered WCAG 2.1.2 focus-exit sentinel outside iframes.

### Clash 9: AI Agent Interface Model & Prompt-Injection Containment (`VETO-11`)
- **Contenders:** Raw SQL/GraphQL exposure vs. static per-Kind CRUD MCP tools vs. progressive-disclosure MCP + declarative batch patch-on-branch (`Alt C`) vs. in-kernel Code-Mode sandbox (`Alt D`).
- **Resolution:** `Alt C` (fixed 13-method Progressive-Disclosure MCP surface, ~1.8k–2.5k tokens regardless of Schema Pack count) with Code-Mode kept strictly as an optional external sidecar. Fixed cyclic BFS cursors (`max_hops == 1` stateless keyset; `max_hops >= 2` single-shot with `frontier_truncated_ids`), `allow_bounded_scan` `max_scan_rows` truncation, 16-entry `DUPLICATE_FAILED_STATE` hash ring including `target_schema_bundle_id`, default `untrusted_observed` framing for ALL `observed` strings (including `serial_number`) + stripped `rationale_ref`, `dry_run` semaphore (`8` default, `CONV-01`), and hard RBAC blocking `agent` Principals from `force_pre_image` on `REVERT_CONFLICT`.

---

## 3. Verified End-to-End Cross-Layer Stress Traces

*(All IDs, column formats, and watermarks normalized per `CONV-01`–`CONV-06`.)*

### Trace A: Schema Evolution Mid-Branch (`net.core@1.0.0 -> 2.0.0`, `agent-planner` on `b/agent-42`)

| Step | Actor & Operation | Locks / TX | `main` (`0`) Watermarks (`snap / int / obs / bundle`) | `b/agent-42` (`42`) State | Key Effect & Wire Result |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **A0** | Initial state | — | `0 / 0 / 0 / bndl_b0a0000000000100` | — | `Endpoint.mtu` optional `int32` (`paired`); `uplink` unbounded. |
| **A1** | `agent-planner`: `branch.open("0@0", "b/agent-42")` | `INSERT branches` (`O(1)`) | `0 / 0 / 0 / bndl_b0a0000000000100` | `OPEN`, `base=0@0`, `hot_pin_ttl=4h` | `201` `{ branch_id: 42, snapshot_id: "42@0" }`. |
| **A2** | `agent-planner`: `branch.patch(42, 15 mutations)` | `branches(42)` → advisory → rows | `0 / 0 / 0 / bndl_b0a0000000000100` | `OPEN`, `42@1` | Missing `mtu`, `mtu=9216`, and 1 cyclic `uplink` staged locally under `1.0.0`. |
| **A3** | `ops-lead`: register `net.core@2.0.0` + online dual-write backfill | Dual-write hook + bounded batches (0 ms `ACCESS EXCLUSIVE`) | `0 / 0 / 0 / bndl_b0a0000000000100` (staging `B1`) | Untouched (`B0`) | Classified `tightening_narrowing`; `observed_constraint: "warn_and_drift"`; `migration.yaml` required if `0@0` has violations. |
| **A4** | `ops-lead`: atomic cutover on `main` | `branches(0) FOR UPDATE` | **`1 / 1 / 0 / bndl_b1b0000000000200`** | Untouched (`B0`) | `main` strictly valid under `2.0.0`; `outbox_seq = 1`. |
| **A5** | `agent-planner`: `proposal.submit(42, "0@1")` | Read `branches(0)` → `SAVEPOINT` dry-run (`<= 500ms`) | `1 / 1 / 0 / bndl_b1b0000000000200` | `CONFLICT_REQUIRES_REBASE` (`1/3` rebase, `1/5` val) | **`SCHEMA_INCOMPATIBLE`**: exact delta AST (`d-001`..`d-003`), `CONSTRAINT_VIOLATION` (`required_field`, `domain_range`, `dag_acyclic` + `cycle_witness_path`). Zero `main` mutation. |
| **A6** | `agent-planner`: `branch.patch` fixes + `rebase_branch(42, "0@1", B1)` | `branches(42)` → advisory → rows | `1 / 1 / 0 / bndl_b1b0000000000200` | `OPEN`, `base=0@1`, `bundle=B1`, `42@2` | Missing `mtu` set, `9216 -> 9000`, cyclic edge dropped; hash ring checked. |
| **A7a** | `agent-planner`: `proposal.submit(42)` *(repair path)* | `branches(0)` → advisory → Stages 1–4 → commit | **`2 / 2 / 0 / bndl_b1b0000000000200`** | `MERGED` (or `PENDING_HUMAN_APPROVAL` → `cold_rebase_required` after `4h`) | Atomic commit + `provenance_records` + `outbox_seq = 2`. |
| **A7b** | `agent-planner`: `branch.abort(42)` *(abort path)* | `branches(42) FOR UPDATE` | `1 / 1 / 0 / bndl_b1b0000000000200` | `ABORTED` | Immediately releases `0@0` Hot Pin; zero `main` impact. |

### Trace B: Spec vs. Observed Ownership Clash (`node-leaf-07`, UUIDv7 `01940b12-7c00-7000-8000-000000000007`)

Initial `0@0`: `intended.admin_state = "active"`, `intended.mtu = 1500`, `observed.mtu = 1500`, `observed.oper_status = "down"`, `observed.serial_number = null`. `drift_records` empty.

| Step | Actor & Operation | Lock / Watermark Check | `main` (`0`) Watermarks (`snap / int / obs`) | `drift_records` State | Wire Result |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **1** | `ops` opens `b/maint-9` from `0@0` | `INSERT branches` (`O(1)`) | `0 / 0 / 0` | empty | `201` `"b/maint-9@0"` |
| **2** | `ops` stages `intended.mtu=9000`, `intended.admin_state="maintenance"` | `branches(maint-9)` | `0 / 0 / 0` | empty | `200` `"b/maint-9@1"` |
| **3** | `ops` merges `b/maint-9 -> main` (wins lock first) | `branches(0) FOR UPDATE`; checks `last_intended_seq == 0` | **`1 / 1 / 0`** | Opens `drf_01940b12-7d10-...` (`branch_id: 0`, `mtu`, `intended_value: 9000`, `observed_value: 1500`, `status: "open"`) | `200` `{ snapshot_id: "0@1", outbox_seq: 1 }` |
| **4** | `reconciler-lldp` submits `write_observed` (`idempotency_key: "lldp:leaf-07:seq:442"`, `per_plane_partial`): `observed.{mtu:1500, oper_status:"up", serial_number:"SN-9921"}` + unauthorized `intended.admin_state:"active"` | Waits on `branches(0) FOR UPDATE`; verifies `entity_filter` inside lock; `OwnershipGate` splits auth only | **`2 / 1 / 2`** *(`last_intended_seq` stays `1`!)* | `drf_01940b12-7d10-...` remains `open` (`first_diverged_at` preserved; zero flicker) | **`207 Partial Accepted`**: `observed.*` committed atomically; `intended.admin_state` rejected as `FIELD_OWNER_VIOLATION` (`retryable: false`); cached in `idempotency_keys` |
| **5** | `reconciler-lldp` retries same `idempotency_key` | PK lookup in `idempotency_keys` | `2 / 1 / 2` | unchanged | Replays cached `207` (`snapshot_id: "0@2"`) |
| **6** | **Reverse-order proof:** if Step 4 won lock as `0@1` and Step 3 merged second as `0@2` | Disjoint `observed` commit does **not** raise `STALE_SNAPSHOT` on Step 3 | `(2, 2, 1)` | Drift opens synchronously at `0@2` (`intended_value: 9000`, `observed_value: 1500`) | **Identical final Entity & Drift state** |

---

## 4. Accepted Residual Risks & Deferred Items

- **`RES-01`:** Single-node `main` commit throughput ceiling (hundreds to low thousands of commits/sec). Reconcilers must batch writes.
- **`RES-02`:** No native Neo4j-style unbounded multi-hop graph analytics inside core.
- **`RES-03`:** No kernel-supervised `go-plugin` subprocess host; Tier 2 Reconcilers run as external processes.
- **`RES-04`:** Residual indirect prompt injection when an operator grants `read:untrusted_text` and an agent submits schema-valid, CEL-allowed bad intent.
- **`RES-05`:** No built-in embeddings, vector DB, or fuzzy semantic search in core.
- **`RES-06`:** ~100–300 MB browser heap overhead for up to 3 hot Tier B iframe Webviews and extra click for host-chrome confirmation sheet.
- **`DEFER-01`:** Post-v1 adapters behind defined seams: Tier 1b Wasm (`ValidatorSeam` / `TransformSeam`), external `OutboxSinkAdapter`s (Kafka/NATS), external OPA `PolicyEvaluatorSeam`, and optional Code-Mode MCP sidecar.
