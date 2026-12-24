# RFC-04: Red-Team Adversarial Audit (Phase 2 — Round 1)

## Title: Phase 2 Round 1 Adversarial Audit of RFC-01, RFC-02, RFC-02b, and RFC-03

## Status: Accepted — Phase 2 Sign-Off Granted (Round 2 Verified)

**Author:** `red-team-skeptic`  
**Date:** 2026-12-23  
**Audited Documents:** `01-systems-primitives.md`, `02-extensibility-protocol.md`, `02b-ui-extensibility.md`, `03-ai-agentic-runtime.md`  
**Governing Standards:** `constitution.md` (v1.0.0), `spec.md`, `CONTEXT.md`, `system-architecture-critic/SKILL.md`  
**Round 1 Verdict:** Blocking Veto Issued (`VETO-01`–`VETO-11`).  
**Round 2 Verdict:** **PHASE 2 SIGN-OFF GRANTED.** All 11 blocking VETOs (`VETO-01`–`VETO-11`) are verified closed with zero surviving P0 defects. 6 minor editorial/numeric convergence items (`CONV-01`–`CONV-06`) are tracked for Phase 3 (`data-model.md` and `contracts/*`). See Section 6.

---

## 1. Mandatory Veto Trigger Scorecard

| Hard Gate | RFC-01 | RFC-02 | RFC-02b | RFC-03 | Overall Status |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Veto #1: Day-1 Operational Ceiling** (`<= 1` binary + `<= 1` backing store) | PASS | PASS | PASS (caveat: optional dual-origin reverse-proxy UX) | PASS | **PASS** |
| **Veto #2: No Invented DB / Anti-Hybrid-Soup** | PASS (caveat: custom `sys_range` overlay MVCC complexity) | PASS | PASS | PASS | **PASS** |
| **Veto #3: Domain Constraint Set-Math Gate** (no DCIM/IPAM in core, no O(N) plugin scans) | **FAIL** (`VETO-03`, `VETO-04`) | **FAIL** (`VETO-04`) | N/A | PASS (inherits RFC-01/02) | **BLOCKED** |
| **Veto #4: Cross-Layer Stress Traces (Trace A & B)** | **FAIL** (`VETO-01`, `VETO-02`, `VETO-05`, `VETO-06`, `VETO-07`) | **FAIL** (`VETO-01`, `VETO-02`, `VETO-05`, `VETO-07`) | N/A | **FAIL** (`VETO-06`, `VETO-07`, `VETO-11`) | **BLOCKED** |
| **Veto #5: UI Plugin Isolation & Survival** | N/A | N/A | **FAIL** (`VETO-08`, `VETO-09`) | N/A | **BLOCKED** |
| **Slop & Formatting Hygiene** | PASS | PASS | PASS | PASS | **PASS** (see Section 2) |

---

## 2. Forbidden Slop Patterns & Document Hygiene Audit

Automated grep across all four RFCs for banned vocabulary (*seamless, robust, leverage, comprehensive, dive into, navigate, tapestry, testament, critical to remember, unlock*) returned:
- **Zero prose hits.** The sole match is the literal RPC method name `ui.navigate(route)` in `02b-ui-extensibility.md:216`.
- **ADR Structure Check:** All four RFCs include Nygard headings, EARS context statements, `>= 4` considered alternatives, Trade-off Matrix, **Strictly IN Core** / **Strictly OUT of Core** lists, deep-module boundaries, and explicit **What This Makes Harder / Slower** sections.
- **Unacceptable Hand-Waving / Missing Wire Details Found (Rolled into VETOs below):**
  1. **RFC-01:** Missing `key_canonical` column & `null_semantics` in `constraint_unique_slots`; missing `idempotency_keys` table; ambiguous physical table evolution (`kind_spec_<bundle_hash>` vs. `storage_epoch` vs. `ADD COLUMN`); missing canonical `MergeConflictReport` schema; unspecified lock ordering.
  2. **RFC-02:** Missing migration bundle contract for Trace A; undefined CEL host helpers (`incoming()`, `ref()`, `sum()`) and fan-in cost bounds; missing Wasm-vs-CEL justification reconciling RFC-03's sandbox rejection.
  3. **RFC-02b:** Zero wire/byte layout for `columnar-bin-v1`; unspecified Tier A Web Worker cardinality (1 shared Worker vs. N Workers for 50 table rows); missing `ui.openHostModal` response/rate-limit/attribution contract; missing Tier A Worker CSP headers.
  4. **RFC-03:** Missing `DUPLICATE_FAILED_STATE` ring-buffer cap & `schema_bundle_id` hashing rule; missing BFS frontier/visited-set cursor contract; unspecified `allow_bounded_scan` truncation semantics.

---

## 3. BLOCKING VETO Items (`VETO-01` – `VETO-11`)

### `VETO-01` [BLOCKING] — Trace A: `main` Backfill TOCTOU, Unspecified Migration Bundles & `paired` Observed-Field Rejection
- **Owners:** `@systems-architect`, `@extensibility-architect`
- **Where:** `01-systems-primitives.md` (Physical Schema Architecture, Zero Lock-Storm Upgrades, Trace A); `02-extensibility-protocol.md` (Semver Delta Classification, `pack.yaml` `Endpoint.mtu`).
- **Defect:**
  1. **TOCTOU Race During Online Backfill:** RFC-01 claims the validation worker backfills `B1` constraint slots against `main@S0` in bounded batches *without* holding `branches FOR UPDATE`, then swaps `pinned_schema_bundle_id` from `B0` to `B1` at `S1`. Concurrent commits (`S0.1, S0.2...`) arriving between batch start and swap are **absent from `B1`'s backfilled slot table** (including newly inserted `Endpoint`s with missing `mtu`, `mtu = 9216`, or cyclic `uplink`s). Flipping `B0 -> B1` silently admits invalid rows onto `main`!
  2. **Magic "Existing `main` Entities Pass" Assumption:** RFC-01 assumes 0 violations on `main@S0`. RFC-02 hand-waves "runs atomically alongside a verified migration bundle" without defining ANY migration bundle schema, replay order, idempotency, failure rollback, or `B0 -> B1` atomicity boundary.
  3. **Ambiguous Physical Table Evolution:** RFC-01 describes `kind_spec_<bundle_hash>` (implying full 1M-row table copies per bundle hash) in one sentence, and `storage_epoch` + metadata-only `ALTER TABLE ... ADD COLUMN` in the next. It does not explain how `Endpoint.mtu` tightening (`optional -> required [1500, 9000]`) migrates 1M rows without blocking live readers/writers or breaking `b/agent-42`'s pinned `B0` reads.
  4. **Tightening a `paired` Field Breaks Observed Reality:** In `02-extensibility-protocol.md`, `Endpoint.mtu` is `plane: paired` with global `required: true` and `range: [1500, 9000]`. If a physical switch actually reports `observed.mtu = 9216` (misconfigured jumbo frame) or `observed.mtu = null` (port down), enforcing the *intended* range/required rule on `observed.mtu` **rejects ground-truth telemetry and conceals the exact misconfiguration Drift exists to surface**.
- **Required Fix:**
  - Specify the exact **online dual-write / catch-up protocol** (e.g., transactional write hook writing both `B0` and `B1` staging slots while backfilling, OR explicit delta-replay cursor catch-up under short `FOR UPDATE` cutover) that eliminates the `S0..S1` TOCTOU window.
  - Define the **exact physical storage mapping** (one table per `(kind_id, storage_epoch)` + copy-on-type-change rules, NOT per `bundle_hash` across unaffected kinds).
  - Specify the **exact Schema Pack migration rule** when `main@S0` contains pre-existing rows violating `2.0.0` (either atomic dry-run + explicit operator backfill batch committing at `S1`, or hard-reject upgrade with violation witnesses).
  - Separate `intended` constraint bindings from `observed` validity on `paired` fields (e.g., `observed` enforces scalar type only, never `intended` domain bounds/requiredness, unless the pack explicitly opts into `enforce_on_observed: true`).

---

### `VETO-02` [BLOCKING] — Global vs. Per-Branch `stream_cursor` Serialization, Partitioned-PK SQL Bug & Missing `idempotency_keys`
- **Owners:** `@systems-architect`, `@extensibility-architect`
- **Where:** `01-systems-primitives.md` (Metadata Tables, Commit Sequencer); `02-extensibility-protocol.md` (Transactional Outbox Event Envelope, Failure Modes).
- **Defect:**
  1. **Cross-RFC Serialization Contradiction:** RFC-01 claims commits serialize *per-branch* via `branches WHERE branch_id = $target FOR UPDATE` with per-branch `snapshot_seq`. RFC-02 defines a **global** monotonic `stream_cursor` queried as `WHERE stream_cursor > $1 AND ($2 IS NULL OR branch_id = $2)`. If `stream_cursor` is gapless globally, **every commit across every open AI branch acquires a single global lock**—destroying per-branch concurrency. If `stream_cursor` uses a lock-free sequence (`BIGSERIAL`), slow TX-A (`cursor=100`) commits after fast TX-B (`cursor=101`) and consumers permanently skip event `100`.
  2. **Invalid PostgreSQL Partitioned Primary Key:** RFC-02 mandates daily range partitioning on `outbox_events` with `stream_cursor` as `PRIMARY KEY`. **PostgreSQL rejects any `PRIMARY KEY` or `UNIQUE` constraint on a partitioned table that omits the partition key column (`occurred_at` / `created_at`).**
  3. **Missing Durable `idempotency_keys` Storage & Lifecycle:** RFC-02 relies on `idempotency_key` (`"lldp:leaf-07:seq:442"`) to make Reconciler retries safe across timeouts and `207` responses. Neither RFC-01 nor RFC-02 defines the `idempotency_keys` table schema, uniqueness scope (`(principal_id, branch_id, idempotency_key)`), atomic commit coupling, response replay payload, or TTL eviction!
- **Required Fix:**
  - Commit to **one exact cursor design**: either (a) `stream_cursor` is strictly **per-branch** (`(branch_id, snapshot_seq)` matching RFC-01, eliminating any global lock), OR (b) global `stream_cursor` applies strictly to `main` (`branch_id = 0`) while non-`main` staging branches omit global outbox rows until merge (or use separate staging logs). Reconcile SQL query & PK `(partition_bucket, branch_id, snapshot_seq, event_idx)` to be valid PostgreSQL 18 DDL.
  - Add the exact `idempotency_keys` table, scope, atomic write rule, cached-receipt replay semantics, and retention TTL to RFC-01 and wire contract to RFC-02.

---

### `VETO-03` [BLOCKING] — `constraint_dag_closure` Branch-Overlay Failure, Deadlock Risk & Dense-DAG Availability Trap
- **Owners:** `@systems-architect`
- **Where:** `01-systems-primitives.md` (Primitive (d) `dag_acyclic`, Commit Ordering, Concurrency Guard).
- **Defect:**
  1. **No Branch-Overlay Algorithm for `closure` Mode:** RFC-01 solves branch overlays for `unique_scoped`, `range_non_overlap`, and `prefix_cidr` via `sys_range` probes + `branch_slot_overrides`. It **omits branch-overlay semantics for `constraint_dag_closure`**. A branch `b` cannot run a single `O(log |C|)` lookup against `constraint_dag_closure` for `main@S0` + `branch_deltas` because adding edges `C -> A` and `B -> C` on `b` while `main@S0` holds `A -> B` forms a cross-overlay cycle (`A -> B -> C -> A`) invisible to either table alone. Copying `main`'s closure table into `branch_id = b` violates **`QT-3` (`O(1)` branch creation)**.
  2. **Lock-Ordering Deadlock (`40P01`):** RFC-01 acquires `pg_advisory_xact_lock(branch_id, binding_id, scope_key)` inside DAG and CIDR mutations, and acquires `SELECT ... FROM branches WHERE branch_id = $target FOR UPDATE` at commit. If Path A acquires `advisory_lock -> branches FOR UPDATE` and Path B acquires `branches FOR UPDATE -> advisory_lock`, **concurrent writes deadlock deterministically**. No canonical lock order is specified.
  3. **Non-HOT Double-Write Amplification on `sys_range` GiST & Closure Rows:** Closing `sys_range` on `UPDATE` mutates an indexed column, disabling PostgreSQL HOT updates. Every update to a range/CIDR entity writes **2 GiST index entries**; every edge addition/removal in `closure` mode closes and re-inserts `2 * |Anc(u)| * |Desc(v)|` rows (plus `path_count` history bloat!).
  4. **False Rejections in `indexed_walk` Mode:** Capping `indexed_walk` at `max_traversal_nodes = 10,000` returns `Err(ConstraintBudgetExceeded)` on *valid acyclic* edges inside large dense graphs—creating a hard availability ceiling with no documented escape hatch or fallback.
- **Required Fix:**
  - Specify the **exact branch-overlay DAG cycle algorithm** (proving `O(1)` branch creation without copying `main`'s closure table; e.g., bounded BFS over `delta` endpoints consulting `main@S_base` closure in $O(|\Delta_b|^2 \log |C|)$ or explicit `indexed_walk` semantics on branch deltas + tombstone handling when `b` deletes a `main` edge!).
  - Define a **strict global lock acquisition hierarchy** (e.g., always `branches FOR UPDATE` first -> sorted `pg_advisory_xact_lock` keys ascending -> row locks).
  - Acknowledge and bound `closure` `sys_range` non-HOT churn (or explain why `closure` stores only live state on `main` vs. history reconstruction; remember branches pinned to `S0` *only* need historical reachability if querying `S0`).
  - Document the operational mitigation/escalation when `indexed_walk` hits `max_traversal_nodes`.

---

### `VETO-04` [BLOCKING] — Constraint Slot Schema Bugs, `FR-03` Dangling-Edge Race, `drift_records` Bug & Unbounded CEL Helpers
- **Owners:** `@systems-architect`, `@extensibility-architect`
- **Where:** `01-systems-primitives.md` (Primitives (a)–(c), Metadata Tables, 3-Way Merge); `02-extensibility-protocol.md` (`pack.yaml`, `cel_gates`).
- **Defect:**
  1. **`unique_scoped` Hash-Collision & `null_semantics` Bug:** RFC-01's `constraint_unique_slots` text promises a `key_canonical` equality check on hash match, but **the table schema has no `key_canonical` column** and places the partial `UNIQUE` constraint directly on `key_hash` (so a hash collision hard-fails inside PostgreSQL). It also omits `null_semantics: nulls_not_distinct` declared by RFC-02 and lacks canonical length-prefixed encoding rules for composite keys (vulnerable to delimiter-ambiguity collisions).
  2. **`prefix_cidr` Contract Mismatch & Stale `parent_entity_id` Bug:** RFC-02 declares `mode: hierarchy_disjoint_peers` with `container_filter` and `leaf_filter` CEL predicates; RFC-01 implements only `mode: no_overlap | require_parent_container` with **no filter predicates**. Worse, RFC-01 stores `parent_entity_id` statically on each slot row without specifying **reparenting** when an intermediate `/16` container is inserted between existing `/8` and `/24` rows—silently corrupting immediate-parent sibling overlap checks!
  3. **`FR-03` Referential Integrity Hole on Concurrent Merge:** Branch `b` creates Relation `r: u -> v` (touching `relation_id = r`), while `main@S1` deletes Entity `v` (touching `entity_id = v`). RFC-01's 3-way conflict check compares modified `(entity_id, plane, field_name)` and `(relation_id, field_name)`—it **misses the delete-vs-reference conflict** unless `commit_merge` explicitly re-verifies all new Relation endpoints exist in `entity_index@S_head` inside the lock!
  4. **`drift_records` Schema Missing `branch_id` & History:** RFC-01 defines `drift_records(..., PK(entity_id, field_name))` with no `branch_id` (cannot distinguish `main` vs. dry-run/branch preview) and overwrites rows in place (erasing open/resolved history and colliding on `drift_id` when drift re-opens).
  5. **Unbounded CEL Helpers in `pre_merge_gate` & Shrink Blind Spot:** RFC-02 `pack.yaml` uses `incoming(self, 'mounted_in')`, `ref(self.rack_id)`, and `sum(...)` without specifying their formal host-function signatures, batching semantics, or fan-in cap (5,000 incoming relations blows past `max_cost_units` silently or causes O(N) reads). Worse, placing `u_span_within_rack_height` on `RackUnitAllocation` as a `pre_merge_gate` misses the case where `Rack.u_height` shrinks from `48` to `42` while `[45, 48)` already exists on `main`!
- **Required Fix:**
  - Fix `constraint_unique_slots` (length-prefixed canonical key encoding, `key_canonical` bytea or collision-proof composite representation, explicit `null_semantics` handling).
  - Align `prefix_cidr` modes between RFC-01 and RFC-02 and specify atomic intermediate-prefix reparenting (using GiST `<<` query under the scope advisory lock + explicit `max_reparent_children` ceiling).
  - Mandate `FR-03` endpoint existence re-verification inside `commit_merge` for every inserted Relation (plus `cascade_delete: restrict` re-check for every deleted Entity referenced by a concurrently added Relation!).
  - Give `drift_records` a surrogate `drift_id` (UUID/ULID), `branch_id`, and `sys_range` (or append-only open/close epochs) so re-opened drifts never collide or lose history.
  - Formally specify CEL host helper signatures, hard fan-in caps, and bidirectional dependency invalidation (e.g., shrinking `Rack.u_height` must re-check referencing `RackUnitAllocation`s, or declare it as a kernel primitive).

---

### `VETO-05` [BLOCKING] — Trace B: `min_dwell_ms` Violates `FR-13`/`FR-01` Determinism & `207 Partial Accepted` vs. `FR-02` Atomicity
- **Owners:** `@systems-architect`, `@extensibility-architect`, `@ai-runtime-architect`
- **Where:** `01-systems-primitives.md` (Trace B); `02-extensibility-protocol.md` (`drift_policy.min_dwell_ms`, `per_plane_partial` `207 Partial Accepted`, Trace B); `spec.md` (`FR-01`, `FR-02`, `FR-13`).
- **Defect:**
  1. **`min_dwell_ms: 5000` Contradicts `FR-01` and `FR-13`:** RFC-02 puts `min_dwell_ms: 5000` inside `drift_policy` ("suppresses transient flap before Drift emission"). You **cannot** hold a `branches FOR UPDATE` lock for 5 seconds, and emitting Drift asynchronously via a wall-clock timer makes reading Snapshot `S2` return *no Drift* at `t=0` and *Drift* at `t=6s`—**breaking `FR-01` Snapshot Determinism** and contradicting RFC-01 (which emits Drift synchronously inside `S2`!). It also breaks RFC-02's own `207` response returning `drift_emitted` immediately.
  2. **`207 Partial Accepted` Ambiguity vs. `FR-02` Atomicity & Error Taxonomy:** RFC-02 defaults Reconcilers to `per_plane_partial`, yet `spec.md` `FR-02` requires atomic commit or zero partial state on merge/mutation. Worse, RFC-02 fails to separate:
     - *Plane/Field-Owner authorization rejection* (Trace B's `intended.admin_state = "active"`),
     - *Schema type error / Constraint violation* (e.g., invalid `observed.port_speed`),
     - *Correlated field tearing* (accepting `observed.mtu` while dropping a paired status field in the same batch),
     - *Naive retry loop amplification* when a Reconciler treats HTTP `207` as a retryable partial failure.
  3. **Trace B `S0` State Contradiction:** RFC-02 states `node-leaf-07` at `S0` already has `intended.admin_state = "maintenance"`, contradicting `spec.md` Trace B and RFC-01 (where `b/maint-9` transitions `intended.admin_state` to `"maintenance"`).
  4. **Capability `entity_filter` TOCTOU:** RFC-02's Capability token scopes Reconciler writes via `entity_filter: "intended.site_id in ['site-nyc-01', 'site-nyc-02']"`. If a concurrent branch moves `node-leaf-07` to `site-lax-01`, evaluating `entity_filter` outside the `branches FOR UPDATE` lock permits an unauthorized cross-site write.
- **Required Fix:**
  - **Separate factual Drift from alerting debounce:** Kernel ALWAYS computes and persists Drift **synchronously and deterministically inside commit `S2`** (`FR-13`, `FR-01`), recording `first_diverged_at`. Move `min_dwell_ms` **strictly out of kernel Drift creation** into downstream alerting/actuation consumers (or expose it as a pure query-time filter / `confirmation_after` hint field on the Drift record—never delaying record creation or outbox emission!).
  - Explicitly scope `per_plane_partial` (`207`) to **authorization-level per-plane separation only** (valid `observed` plane commits atomically as one Snapshot; unauthorized `intended` writes reject cleanly—any schema/type/constraint failure *within* the accepted plane rolls back that entire plane transaction!). Document `strict_atomic` vs. `per_plane_partial` clearly against `FR-02` (or propose a narrow `spec.md` clarification for Reconciler ingest).
  - Mandate evaluating `entity_filter` against `main@S_head` **inside** the commit lock.
  - Fix the `S0` initial value of `intended.admin_state` across all RFCs.

---

### `VETO-06` [BLOCKING] — Disjoint `observed` Writes Trigger `StaleSnapshot` & Approval-Invalidation Storms
- **Owners:** `@systems-architect`, `@ai-runtime-architect`
- **Where:** `01-systems-primitives.md` (`commit_merge` CAS on `expected_target_snap == target.last_snapshot_seq`); `03-ai-agentic-runtime.md` (Stage 4: "if `main` advances before approval, the approval invalidates and requires rebase").
- **Defect:**
  - On a real network with Reconcilers polling every 5 seconds, `main` commits `observed` updates continuously (`S1 -> S2 -> S3 -> ... -> S60` in 5 minutes).
  - Under RFC-01's single `last_snapshot_seq` CAS and RFC-03's blanket "if `main` advances, invalidate human approval":
    1. Every operator branch (`b/maint-9`) calling `commit_merge(..., expected_target_snap = S0)` gets hit with `StaleSnapshot` whenever an unrelated LLDP update landed milliseconds earlier.
    2. **NO human-approved AI Mutation Proposal can ever survive a 5-minute review window**—every `observed` commit invalidates the approval and forces a fresh rebase + human re-approval forever!
- **Required Fix:**
  - Split `main`'s freshness/CAS watermarks inside `branches` metadata into **at least three monotonic counters**: `last_snapshot_seq` (total commits), `last_intended_seq` (commits touching `intended` or `shared-policy` planes), and `pinned_schema_bundle_id` (plus per-entity/footprint conflict hash on merge).
  - Allow `commit_merge` and Stage 4 human approvals to remain **valid across disjoint `observed`-only advances** (still running Stage 2 constraint checks and recomputing Drift atomically against `S_head` inside the lock!). Invalidate approvals **only** when `pinned_schema_bundle_id` changes, `intended` conflicts intersect the proposal's read/write footprint, or a CEL gate input changes.

---

### `VETO-07` [BLOCKING] — Cross-RFC Contradictions on Wire Contracts, Error Codes, IDs & Missing Joint Trace A/B Tables
- **Owners:** `@systems-architect`, `@extensibility-architect`, `@ai-runtime-architect` (Joint)
- **Where:** All three RFCs (`01`, `02`, `03`).
- **Defect:** The three RFCs invented incompatible vocabularies for the **exact same kernel payloads**:

| Concept | RFC-01 | RFC-02 | RFC-03 |
| :--- | :--- | :--- | :--- |
| **Trace A classification** | `"tightening"` | `"tightening_narrowing"` | `"breaking_and_tightening"` |
| **`optional -> required` class** | tightening | `tightening_narrowing` | **`breaking`** |
| **Trace A violation codes** | `missing_required`, `domain_range_violation`, `dag_cycle` | (not enumerated) | `REQUIRED_FIELD_MISSING`, `RANGE_BOUND_VIOLATION`, `DAG_CYCLE_VIOLATION` |
| **Cycle witness field** | `witness_path` (`constraint_binding_id`) | `cycle_witness_path` (`constraint_id`) | `witness_cycle` (interleaved node/edge IDs) |
| **Trace B owner error code** | `FieldOwnershipViolation` | `ERR_PLANE_OWNERSHIP_DENIED` | `FIELD_OWNER_VIOLATION` |
| **Drift status / ID / severity** | `status="open"`, no `drift_id` | `status="opened"`, `drf_node-leaf-07_mtu`, `severity="warning"` | `drf_01JFZA22Q9`, `severity="diverged"` |
| **Snapshot ID format** | `int8` (`0, 1, 2` / `S0`) | `"S104"` + global `stream_cursor` | ULID `"snap_01JFZ8..."` (and `"snap_S0"`) |
| **Entity ID format** | `uuid` in DDL, `"node-leaf-07"` in prose | `"node-leaf-07"` | `"ent_leaf_07"` and `"node-leaf-07"` |
| **3-way value/delete conflict** | Prose only (`MergeConflictReport`) | Missing | Only `REVERT_CONFLICT` |
| **Trace A rebase handoff** | `rebase_branch(src, target_snap, target_bundle)` | (none) | `branch.patch(..., schema_version_pin: "2.0.0")` (bypasses `bundle_id`!) |

- **Required Fix:**
  - Create **one canonical shared contract** (e.g., inside `02` or a joint Trace A/B section referenced by all RFCs) locking down exact enum values, error codes, ID types (e.g., internal `entity_id` UUID + human-readable unique `slug`/key), `SnapshotId` format, `MergeConflictReport` (covering **value-vs-value**, **delete-vs-modify**, **delete-vs-reference**, and **schema-delta** conflicts), and `rebase_branch` RPC mapping.
  - Attach **joint step-by-step Trace A and Trace B state/wire tables** showing `(step, actor, lock/tx, table mutations, snapshot/cursor, Drift state, exact RPC response)` agreed identically across `@systems-architect`, `@extensibility-architect`, and `@ai-runtime-architect`.

---

### `VETO-08` [BLOCKING] — UI Plugin Security & Browser-Isolation Holes (`02b-ui-extensibility.md`)
- **Owner:** `@extensibility-architect`
- **Where:** `02b-ui-extensibility.md` (Sandboxed `<iframe>` Attributes & CSP, Tier A Workers, Failure Modes).
- **Defect:**
  1. **Missing CSP & Auth Isolation for Tier A Web Workers:** RFC-02b specifies CSP headers (`connect-src 'none'`) only for Tier B `<iframe>` assets. **Web Workers spawned from the host origin inherit host origin privileges and can call `fetch('/api/...')` carrying session cookies** (and access `indexedDB`) unless served with explicit Worker HTTP `Content-Security-Policy: default-src 'none'; script-src 'self'; connect-src 'none'`!
  2. **`credentialless` Is Chromium-Only:** Relying on `<iframe credentialless>` provides zero guarantee on Safari/WebKit and incomplete coverage across Firefox releases.
  3. **Opaque `null` Origin vs. Broken Assets & Handshake Vulnerability:**
     - `sandbox="allow-scripts allow-forms"` without `allow-same-origin` creates an opaque `null` origin where `localStorage`, `sessionStorage`, `IndexedDB`, and Cache API throw `SecurityError`, and relative `<script src="app.js">` / ES-module imports / WASM fetches fail under `srcdoc` + `base-uri 'none'` + `script-src 'self'`.
     - `postMessage(..., targetOrigin, [port2])` must pass `targetOrigin = "*"` for opaque `null` origins; without a **one-time cryptographic handshake nonce** verified by host + `event.source === iframe.contentWindow`, a frame navigation race can deliver `port2` to the wrong document.
  4. **Subdomain Cookie Leakage Trap:** RFC-02b suggests `ext-<hash>.marrow-sandbox.local` for production deployments without mandating a **distinct registrable eTLD+1 domain** (or forbidding `Domain=` parent cookies on the Marrow host). A host cookie set with `Domain=.example.internal` leaks directly to `ext-<hash>.example.internal`!
  5. **XSS Inside Tier B Exploits `mutation.propose` (Covert Bypass of `connect-src 'none'`):** RFC-02b argues `connect-src 'none'` neutralizes an XSS bug in a Tier B plugin displaying untrusted SNMP `sysDescr`. **FALSE.** An injected script executing inside the Tier B iframe already holds the open `MessagePort` (`port2`) and can silently call `mutation.propose(...)` on the user's Active Branch (or overwrite the operator's clipboard via unconditional `allow="clipboard-write"`!).
  6. **Unattributed & Unthrottled `ui.openHostModal` Phishing Surface:** Missing rate limit, missing mandatory host-chrome attribution banner ("Modal requested by third-party extension `<id>`"), and missing user-cancel/confirm return contract. A malicious extension can spam modals mimicking a Marrow auth or merge-approval prompt.
- **Required Fix:**
  - Mandate HTTP CSP `default-src 'none'; connect-src 'none'` on **Tier A Web Worker scripts** (and verify zero cookie access).
  - Remove reliance on Chromium-only `credentialless` as a primary security boundary; explicitly document the **two supported deployment profiles**: (a) **Recommended:** distinct eTLD+1 sandbox origin (forbidding parent `Domain=` cookies; document exact `allow-same-origin` boundary!), and (b) **Zero-config single-IP fallback:** opaque `null` origin using single-file/data/blob asset bundling or verified CORS + nonce-guarded `MessageChannel` handshake, explicitly noting broken Web Storage APIs.
  - Gate `clipboard-write` behind manifest capability + transient user gesture; require **human confirmation in host chrome** (showing exact diff + extension ID!) before any `mutation.propose` originating from a UI Extension commits/submits, defending against Tier B XSS hijacking `port2`.
  - Add rate limiting, closed input schema, attribution header, and return RPC shape to `ui.openHostModal`.

---

### `VETO-09` [BLOCKING] — UI `context_epoch` TOCTOU Mutation Race & Missing Tier A/B Runtime Specifications (`02b-ui-extensibility.md`)
- **Owner:** `@extensibility-architect`
- **Where:** `02b-ui-extensibility.md` (Core Host SDK Methods, Binary Canvas Fast Path, Active Branch Switching, Failure Modes).
- **Defect:**
  1. **`context_epoch` TOCTOU Bug on `mutation.propose`:** RFC-02b instructs `HostSdkBridge` to overwrite `branch_id` with `ActiveBranchContext` and drop responses whose `context_epoch` lags current selection. That is safe for *reads*, **catastrophic for *mutations***:
     - Switching from `b/agent-42` to `b/maint-9` while a `mutation.propose` RPC is in flight silently redirects a mutation meant for `b/agent-42` onto **`b/maint-9`**!
     - Silently dropping a *committed* mutation's ack tricks the plugin into retrying, causing duplicate proposals.
  2. **Unspecified Tier A Web Worker Cardinality:** A table of 50 Entities using `table.column_cell` either spawns **50 Web Workers** (memory blowup worse than iframes!) or multiplexes **1 shared Worker per extension** (meaning one slow row or infinite loop kills all 50 cells simultaneously). RFC-02b never specifies which.
  3. **Undefined `columnar-bin-v1` & 5k vs. 50k Contradiction:** Line 212 caps `data.querySubgraph` at `max_nodes <= 5000`; line 222 pitches `columnar-bin-v1` for "10,000–50,000 nodes/edges" with **zero binary header/alignment/endianness/version layout**, zero explanation of who computes `positions` (Marrow's backend stores topology, not 2D layout coordinates!), and zero snapshot-pinning rule across chunked fetches!
  4. **Cooperation-Dependent Keyboard Trap Escape:** Forwarding `Escape` and `Cmd/Ctrl+K` via `ui.keyChord` fails completely when a Tier B iframe hangs or ignores `@marrow/ui-sdk`, creating a **WCAG 2.1.2 keyboard trap**.
- **Required Fix:**
  - Require `mutation.propose` to carry client-asserted `{ expected_context_epoch, expected_branch_id, idempotency_key }`. On epoch/branch mismatch, **reject loudly with `ERR_CONTEXT_CHANGED`** (never rewrite target branch!). Never silently drop committed mutation acknowledgements—deliver them tagged with their original `context_epoch` and `branch_id`.
  - Explicitly define Tier A Worker cardinality (**1 sandboxed Worker per extension ID** with per-batch `call_id` timeout + circuit breaker) and memory cap.
  - Specify `columnar-bin-v1` exact schema (or defer it to v1.1 behind `querySubgraph` JSON/CBOR paging), drop `positions` unless explicitly client-computed or annotated as optional plugin cache, reconcile the `5,000` chunk cap with snapshot-pinned progressive viewport fetching, and mandate a **host-rendered focus-exit landmark/tab-stop outside the iframe**.

---

### `VETO-10` [BLOCKING] — Second-System Bloat & Cross-RFC Security Contradiction: Defer Tier 1b Wasm Component Model from v1
- **Owners:** `@extensibility-architect`, `@ai-runtime-architect`
- **Where:** `02-extensibility-protocol.md` (Tier 1b Wasm Component Model / WIT, Known Weakness #1); `03-ai-agentic-runtime.md` (Alternative D rejection).
- **Defect:**
  - **Direct Security Posture Contradiction:** RFC-03 explicitly refuses embedding a Wasm/JS/Python Code-Mode sandbox inside the kernel binary citing *"memory overhead, JIT escape surface, CPU/memory DoS tuning, and CVE patch cadence"*—yet RFC-02 embeds **Wasmtime/Wazero Component Model** inside the exact same kernel binary for v1!
  - **Premature Complexity / Poor Ecosystem Fit:** RFC-02 admits `componentize-py` emits 5–15 MB CPython bundles (broken on C extensions) and TinyGo restricts reflection/stdlib, leaving Rust as the only low-friction target. Its own example (`bgp_community_normalizer`) does not justify embedding a full Wasm Component Model runtime, fuel/epoch ticker, pooled CoW instances, and WIT versioning stack in v1 before **Tier 0 + Tier 1a (CEL) + Tier 2 (External Reconciler)** hit a real, unsolvable production gap.
- **Required Fix:**
  - Retain the **narrow `TransformSeam` / `ValidatorSeam` interface** in v1 (so Wasm can drop in cleanly later without breaking Schema Packs).
  - Ship **Tier 0 (Declarative Constraint Primitives) + Tier 1a (CEL) + Tier 2 (External Reconcilers)** in v1. **Defer Tier 1b (Wasm Component Model)** to post-v1 pending a concrete production use case that neither CEL nor Tier 2 can satisfy.
  - Reconcile RFC-02 and RFC-03's wording on in-kernel sandbox CVE surface so the architecture tells one coherent story.

---

### `VETO-11` [BLOCKING] — AI Runtime Correctness, Prompt-Injection Gaps & Orphan-Branch GiST Watermark Pinning
- **Owners:** `@ai-runtime-architect`, `@systems-architect`
- **Where:** `03-ai-agentic-runtime.md` (`graph.neighborhood`, `entity.query`, `untrusted_text_policy`, `rationale_ref`, `DUPLICATE_FAILED_STATE`, `proposal.revert`, Branch TTL); `01-systems-primitives.md` (GC Watermark & Branch TTL).
- **Defect:**
  1. **Unsound BFS Pagination Cursor:** `graph.neighborhood` signs `(snapshot_id, canonical_query_digest, hop, last_entity_id, last_relation_id)` with zero visited-set or frontier queue state. On cyclic/diamond graphs, page 2 cannot deterministically resume multi-hop BFS without either duplicating already-emitted nodes or skipping paths.
  2. **`allow_bounded_scan` Silent-Empty Trap:** Scanning 5,000 rows out of 100,000 and finding 0 matches must explicitly return `truncated: true`, `truncation_reasons: ["max_scan_rows"]`, and a keyset resume cursor—never look like "0 entities match."
  3. **`DUPLICATE_FAILED_STATE` Missing Schema Hash & Cap:** Ring buffer size is unspecified, and hashing only `branch_delta_canonical` (omitting `target_schema_bundle_id`) falsely blocks a valid retry after `main` relaxes a schema constraint (`2.0.0 -> 2.1.0`).
  4. **Unmarked Untrusted Fields & `rationale_ref` Laundering:** Trace B's `serial_number` (and typical `name`, `label`, `port_description`, BGP peer descriptions) carry external attacker-controlled strings **without** `x-marrow-untrusted-text: true`, bypassing `strip_and_mark`! Additionally, `rationale_ref` (512 bytes) lets a compromised agent inject instructions into future audit-reading agents.
  5. **`dry_run: true` Pool Starvation:** Skipping branch creation avoids DB metadata bloat, but zero concurrency/timeout ceiling is defined for `dry_run: true` `SAVEPOINT` validations hitting the DB pool and `pg_advisory_xact_lock`.
  6. **`REVERT_CONFLICT` RBAC Gap:** RFC-03 lists `"force_pre_image"` in `resolution_options` without forbidding `principal_type = "agent"` from exercising `force_pre_image` over a human operator's post-incident fix!
  7. **Orphan Branches & Weekend Approvals Pinning GiST Watermarks:** With `max_open_branches = 10` per Principal and `branch_ttl_seconds = 86400` (24h), crashed agent runs—plus `PENDING_HUMAN_APPROVAL` branches sitting over a 3-day weekend—pin RFC-01's `gc_watermark` at `S0`, trapping 24–72 hours of dead `sys_range` tuples inside hot GiST exclusion indexes!
- **Required Fix:**
  - Fix `graph.neighborhood` cursor semantics (either limit cursor pagination to single-hop keyset edge scans, or explicitly permit duplicate node omission via compact bounded bloom/visited ID list—never claim cycle-free resumable BFS from `(hop, last_id)` alone!).
  - Mandate `truncated: true` + `max_scan_rows` + resume cursor on `entity.query` bounded scans.
  - Bound `DUPLICATE_FAILED_STATE` ring buffer (e.g., last `16` entries) and hash `(branch_delta_canonical, target_schema_bundle_id, policy_eval_digest)`.
  - Default **ALL** `observed`-plane string attributes to `untrusted_observed` framing (allowlist *trusted* kernel enums, don't denylist `x-marrow-untrusted-text`), and strip/summarize `rationale_ref` by default on agent reads.
  - Add hard concurrency semaphore + statement timeout (`<= 500 ms`) for `dry_run: true` checks, forbid `agent` Principals from `force_pre_image` on `REVERT_CONFLICT`, and **decouple `PENDING_HUMAN_APPROVAL` branches from hot GiST retention** (compact/expire hot `sys_range` pins aggressively, e.g., `<= 4h–6h` default ephemeral agent TTL, transitioning older branches to `rebase_required` against cold history/head rather than bloating hot indexes for 72h!).

---

## 4. Accepted Residual Risks & Deferred Items (Non-Blocking)

| ID | Owner | Item | Justification |
| :--- | :--- | :--- | :--- |
| **`RES-01`** | `@systems-architect` | Single-node `main` commit throughput ceiling (hundreds–low thousands of commits/sec) | Inherent to single-store ACID ordering; batched Reconciler writes stay well inside self-hosted Day-1 needs. |
| **`RES-02`** | `@systems-architect` | No native Neo4j-style unbounded multi-hop graph analytics in core | Accepted trade-off to uphold Veto #1, #2, and #3 without dual-DB hybrid soup. |
| **`RES-03`** | `@extensibility-architect` | No kernel-supervised `go-plugin` subprocess host; Tier 2 Reconcilers run externally | Cleaner crash/security isolation and zero subprocess-supervisor bloat inside the monolith. |
| **`RES-04`** | `@ai-runtime-architect` | Residual prompt injection when `include_untrusted_text: true` yields *policy-allowed, schema-valid* bad intent | Deterministic kernel gates bound blast radius, prevent `main` bypass, and preserve revertability; semantic intent remains an external harness/human problem. |
| **`RES-05`** | `@ai-runtime-architect` | No built-in embeddings, vector DB, or fuzzy semantic search in core | Upholds Day-1 operational ceiling and exact snapshot-pinned answers; optional external adapter reads `OutboxRelay`. |
| **`RES-06`** | `@extensibility-architect` | Cross-frame UX friction & ~100–300 MB memory overhead for up to 3 hot Tier B Webviews | Acceptable cost of React/bundler upgrade survival (Constitution Principle 9). |
| **`DEFER-01`** | `@extensibility-architect` / `@ai-runtime-architect` | External `OutboxSinkAdapter`s (Kafka/NATS/webhooks), optional OPA `PolicyEvaluatorSeam`, optional Code-Mode MCP sidecar, and Tier 1b Wasm (per `VETO-10`) | Explicitly deferred post-v1 behind defined seams. |

---

## 5. Exit Criteria for Phase 2 Sign-Off

`red-team-skeptic` lifts its veto **only when**:
1. `@systems-architect`, `@extensibility-architect`, and `@ai-runtime-architect` land targeted edits resolving `VETO-01` through `VETO-11` in their respective RFCs (`01`, `02`, `02b`, `03`).
2. All three architects ratify **one unified canonical contract** (IDs, error codes, classification enums, `MergeConflictReport`, `outbox_events` cursor DDL, `idempotency_keys`, dual-watermark CAS).
3. Joint, step-by-step **Trace A** and **Trace B** state-transition + wire-payload tables (covering exact lock order, snapshot/intended/observed seq numbers, table writes, Drift row state, `207` vs. atomic boundaries, and failure recovery) are appended and cross-verified with zero contradictions.

---

## 6. Round 2 Verification Matrix & Phase 2 Sign-Off

Automated cross-RFC scan + manual review confirmed zero banned prose vocabulary hits (`02b:213` contains only literal RPC method `ui.navigate`), zero surviving `ERR_*` names, zero `PRIMARY KEY (stream_cursor)`, zero `S104` snapshot placeholders, and zero v1 embedded Wasm claims.

| VETO ID | Owner(s) | Status | Verification Evidence |
| :--- | :--- | :--- | :--- |
| **`VETO-01`** | `@systems-architect`, `@extensibility-architect` | **PASS** | `01` locks storage to `(kind_id, storage_epoch)` + 5-step dual-write/catch-up backfill (`schema_upgrades` + `upgrade_violations`, 0 ms `ACCESS EXCLUSIVE`). `02` defines signed `migration.yaml` (`marrow.migration/v1`) and hard-rejects unmigrated violations with `SCHEMA_INCOMPATIBLE`. Both default `paired` `observed` fields to `observed_constraint: "warn_and_drift"`. |
| **`VETO-02`** | `@systems-architect`, `@extensibility-architect` | **PASS** | Both `01` and `02` adopt valid PG 18 partitioned `PRIMARY KEY (partition_date, branch_id, snapshot_seq, event_idx)`, per-branch gapless `snapshot_seq` (`outbox_seq` strictly on `branch_id = 0`), and durable `idempotency_keys` (`request_digest`, `<= 16 KiB` `cached_receipt`, 7-day TTL). |
| **`VETO-03`** | `@systems-architect` | **PASS** | `01` defines O(1)-branch-creation `closure` overlay (additive-only delta-endpoint super-graph BFS `O(\|\Delta_b\|^2 \log \|C\|)`, automatic `indexed_walk` fallback when `Δ- ≠ ∅`), strict global lock order (`branches FOR UPDATE` asc → `pg_advisory_xact_lock` asc → row locks asc), `fillfactor = 80` non-HOT mitigation, and `CONSTRAINT_BUDGET_EXCEEDED` `recommended_action`. |
| **`VETO-04`** | `@systems-architect`, `@extensibility-architect` | **PASS** | `01` adds `key_canonical <= 1024B`, length-prefixed binary encoding, and explicit `null_semantics`. Both unify `prefix_cidr` modes (`disjoint_flat \| hierarchy_disjoint_peers \| hierarchy_allow_overlap`) + `max_reparent_children = 5000`. `01` adds lock-time `FR-03` delete-vs-reference checks and append-only `drift_records` (UUIDv7 `drift_id`, `branch_id`, `sys_range`, partial unique open index). `02` bounds `ref()`/`incoming()`/`outgoing()`/`sum()` (`max_fan_in: 500`) + `reverse_dependencies[]` (catches `Rack.u_height` shrink). |
| **`VETO-05`** | All 3 architects | **PASS** | Kernel `min_dwell_ms` removed everywhere (only explicit negations remain; external `alert_policy_hint.debounce_ms` only). Drift writes synchronously & deterministically inside commit. `207 Partial Accepted` strictly scoped to per-plane auth rejection (`retryable: false`, plane-internal constraint errors roll back that plane). `entity_filter` checked inside `branches FOR UPDATE`. `S0` `intended.admin_state = "active"` aligned across all RFCs. |
| **`VETO-06`** | `@systems-architect`, `@ai-runtime-architect` | **PASS** | `branches` splits watermarks: `(last_snapshot_seq, last_intended_seq, last_observed_seq, pinned_schema_bundle_id)`. `01` and `03` exempt disjoint `observed`-only advances from triggering `STALE_SNAPSHOT` or invalidating `PENDING_HUMAN_APPROVAL`. |
| **`VETO-07`** | All 3 architects | **PASS** | Canonical IDs (`entity_id` UUIDv7, `snapshot_id: "<branch_id>@<seq>"`), delta classes (`additive_compatible \| tightening_narrowing \| breaking_incompatible`), unified error codes (matching Coordinator #10/#13), 4-variant `MergeConflictReport`, `rebase_branch(branch, target_snap, target_bundle)` wiring, **Canonical Trace A Table** (`03` A0–A7b + JSON payload), and **Canonical Trace B Table** (`02` Steps 1–6 + reverse order proof + `207` payload) all verified. |
| **`VETO-08`** | `@extensibility-architect` | **PASS** | `02b` adds mandatory Tier A Web Worker HTTP CSP (`connect-src 'none'; worker-src 'none'`), demotes Chromium-only `credentialless` to non-primary hint, separates Profile 1 (distinct eTLD+1, no parent `Domain=` cookies) vs Profile 2 (single-IP opaque `null` origin + nonce-guarded `MessageChannel` handshake), gates `clipboard.writeText` by user gesture, attributes/rate-limits `ui.openHostModal`, and mandates host-chrome diff confirmation sheet on `mutation.propose` (neutralizing silent XSS over `port2`). |
| **`VETO-09`** | `@extensibility-architect` | **PASS** | `02b` requires client-asserted `{ expected_context_epoch, expected_branch_id, idempotency_key }` returning `CONTEXT_CHANGED` (never rewrites target branch, never drops committed mutation acks), sets Tier A Worker cardinality to `1` shared Worker per `extension_id` (`16ms`/`50ms`), specifies 32-byte little-endian `"MBG1"` `columnar-bin-v1` layout + `5000`/chunk (`50k` cap) with zero kernel `positions`, and adds host-side WCAG 2.1.2 focus-exit sentinel outside iframes. |
| **`VETO-10`** | `@extensibility-architect`, `@ai-runtime-architect` | **PASS** | Tier 1b Wasm deferred post-v1 behind `ValidatorSeam` / `TransformSeam`. v1 ships Tier 0 + unified embedded **CEL** (`max_cost_units <= 10000`) + Tier 2 External Reconcilers. Cross-RFC security posture (zero in-kernel VM/JIT) is now coherent. |
| **`VETO-11`** | `@ai-runtime-architect`, `@systems-architect` | **PASS** | `03` restricts stateless keyset cursors to `max_hops == 1` (`max_hops >= 2` returns `frontier_truncated_ids` + `paginatable: false`), mandates `truncated: true` + `max_scan_rows` even at 0 matches, bounds `DUPLICATE_FAILED_STATE` ring buffer (`16`) hashing `(branch_delta_canonical, target_schema_bundle_id, policy_eval_digest)`, defaults ALL `observed` strings (incl. `serial_number`) to `untrusted_observed` + strips `rationale_ref` on agent reads, caps `dry_run` semaphore (`DRY_RUN_BUSY`), forbids agent `force_pre_image` on `REVERT_CONFLICT`, and decouples `PENDING_HUMAN_APPROVAL` from hot GiST `gc_watermark` via `hot_pin_ttl_seconds = 4h` → `cold_rebase_required` (matching `01`). |

### Minor Phase 3 Convergence Items (Non-Blocking — Resolve in `data-model.md` & `contracts/*`)

| ID | Target Artifact | Reconciliation Needed |
| :--- | :--- | :--- |
| **`CONV-01`** | `data-model.md` | Reconcile `dry_run` semaphore default: `01`/`02` specify `16` concurrent dry-runs while `03` specifies `8`. Pick one single default (`8` conservative or `16` configurable) in the canonical config contract. |
| **`CONV-02`** | `data-model.md` | Unify exact SQL column types across `01` and `02`: `schema_bundle_id` (`uuid` vs `text` `"bndl_..."`), `principal_id` (`uuid` vs `text`), `outbox_events` (`payload_json jsonb` + `payload_ref text` vs `payload_ref jsonb`), and `idempotency_keys.http_status` (`smallint`). |
| **`CONV-03`** | `contracts/` | Standardize example `drift_id` and `schema_bundle_id` literal strings (`drf_<uuidv7>` everywhere, not `drf_01JFZA22Q9` ULID shorthand in `03`; one bundle prefix `bndl_` across `02` and `03`). |
| **`CONV-04`** | `contracts/` | Normalize `observed` vs `intended` Trace B `outbox_events` JSON property names (`intended_value`/`observed_value` in `02` vs nested `intended.value`/`observed.value` in `03`). |
| **`CONV-05`** | `adrs/` (Schema Evolution) | Explicitly codify that `marrow.migration/v1` `clamp_range` operations execute **only** inside an Ed25519-signed operator Migration Bundle—never as automatic silent kernel coercion—and require dry-run preview before cutover. |
| **`CONV-06`** | `data-model.md` | Harmonize `outbox_events` retention (`14 days` in `02`) vs `idempotency_keys` TTL (`7 days` in `01`/`02`) and cold `drift_records` archival watermark into one retention policy table. |

### Final Gate Decision

> **PHASE 2 SIGN-OFF: GRANTED**  
> Signed: `red-team-skeptic` (2026-12-23)  
> Condition: Phase 3 (`data-model.md`, `contracts/*`, and Nygard ADR sequence) must close `CONV-01`–`CONV-06` and preserve all invariants verified in `VETO-01`–`VETO-11`. Any future proposal re-introducing embedded Wasm in v1, kernel `min_dwell_ms`, unguarded `allow-same-origin` on host origin, or single-watermark `observed`-triggered CAS invalidation automatically re-triggers a binding veto.
