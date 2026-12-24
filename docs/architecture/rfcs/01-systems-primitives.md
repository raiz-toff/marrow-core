# RFC-01: Kernel State Engine, Branching Model, and Indexed Constraint Primitives

## Title: Single-Store PostgreSQL 18+ Kernel with Snapshot-Interval Overlay Branching and Compiled Constraint Slot Tables

## Status: Proposed (Round 2 — Revised per `04-red-team-audit.md`)

**Author:** `systems-architect`
**Date:** 2026-12-23
**Constitution Alignment:** Principles 1–8 (`constitution.md` v1.0.0)
**Spec Coverage:** `FR-01`–`FR-09`, `FR-12`–`FR-15`, `FR-18`, `QT-1`–`QT-5`, Trace A, Trace B
**VETO Resolutions Addressed:** `VETO-01`, `VETO-02`, `VETO-03`, `VETO-04`, `VETO-05`, `VETO-06`, `VETO-07`, `VETO-11`

### Canonical Conventions (Shared with RFC-02 & RFC-03)
- **Entity ID:** `entity_id` = **UUIDv7** string (human-readable labels like `"node-leaf-07"` live in scoped-unique attributes such as `slug`).
- **Snapshot ID:** `snapshot_seq` = per-branch monotonic `bigint`; wire form `snapshot_id: "<branch_id>@<seq>"` (e.g., `"0@0"`, `"0@1"`, `"42@15"`).
- **Split Branch Watermarks:** `branches` tracks `last_snapshot_seq`, `last_intended_seq`, `last_observed_seq`, and `pinned_schema_bundle_id`.
- **Schema Delta Classes:** `additive_compatible` | `tightening_narrowing` (includes `optional -> required`, range narrowing, new Constraint Primitive) | `breaking_incompatible`.
- **Error Codes:** `FIELD_OWNER_VIOLATION`, `STALE_SNAPSHOT`, `CONSTRAINT_VIOLATION`, `CONSTRAINT_BUDGET_EXCEEDED`, `SCHEMA_INCOMPATIBLE`, `CONTEXT_CHANGED`, `REVERT_CONFLICT`, `DUPLICATE_FAILED_STATE`.

---

## Context & Problem Statement

Marrow must serve for 10 years as an open-source infrastructure and system source of truth storing typed Entities, Relations, Schema Packs, dual-plane (`spec` vs. `observed`) state, isolated Branches, immutable Snapshots, Drift records, Provenance Records, and transactional change events.

Expressed in verifiable EARS terms:

- **Day-1 Ceiling (`FR-05`, `QT-1`):** `THE SYSTEM SHALL` boot as a single modular-monolith binary backed by at most one mandatory stateful backing store, with zero mandatory message brokers, graph daemons, workflow engines, or vector databases.
- **No Invented Engine (`Principle 3`):** `THE SYSTEM SHALL` compose battle-tested primitives of a single existing storage engine rather than implementing a custom WAL, B-tree/LSM-tree, consensus layer, or dual-database write path.
- **Snapshot & Branch Determinism (`FR-01`, `FR-02`, `FR-03`, `QT-3`):** `WHEN` a caller opens a Branch from a `1,000,000`-Entity Snapshot, `THE SYSTEM SHALL` complete branch creation in $O(1)$ metadata time, enforce referential integrity within the Branch's resolved view, and identify every committed state with a monotonically ordered immutable Snapshot identifier.
- **Three-Way Merge Safety (`FR-04`):** `WHEN` merging a source Branch into a target Branch that has advanced since the source Branch's base Snapshot, `THE SYSTEM SHALL` detect concurrent mutations on the same Entity plane/attribute, Relation, or Schema Kind definition and commit atomically or reject completely.
- **Schema Integrity Without Inner-Platform Drift (`FR-06`, `FR-08`, `FR-09`):** `WHEN` a Schema Pack binds typed fields and Constraint Primitives, `THE SYSTEM SHALL` validate types statically without embedding DCIM/IPAM keywords in the kernel and without degrading into unvalidated EAV rows or raw JSON blobs.
- **Indexed Set-Math Constraints (`FR-07`, `QT-2`):** `WHERE` a Schema Pack binds (a) scoped uniqueness, (b) non-overlapping numeric/temporal ranges, (c) hierarchical CIDR/prefix containment and non-overlap, or (d) directed graph DAG acyclicity, `THE SYSTEM SHALL` enforce those invariants deterministically during transactional writes and merges using index-assisted sub-linear complexity up to `1,000,000` Entities per kind—never via $O(N)$ plugin scans.
- **Dual-Plane Isolation & Outbox Atomicity (`FR-12`, `FR-13`, `FR-14`):** `WHEN` an Observed Plane update commits concurrently with an Intended Plane Branch merge, `THE SYSTEM SHALL` preserve both planes independently, record Drift deterministically, enforce Field Owner permissions, and emit a durable ordered change event in the same atomic transaction.

### Core Architectural Tension

The hard problem is not storing JSON rows or querying a graph. It is reconciling **four mutually hostile requirements** inside a single backing store:

1. **O(1) Copy-on-Write Branching** over a `1,000,000`-Entity canonical state.
2. **Global Index-Assisted Exclusion Constraints** (`UNIQUE`, range `&&`, CIDR `&&` / `<<=` / `>>=`, DAG acyclicity) evaluated against a Branch's *merged* view (base Snapshot minus tombstones/overrides plus branch deltas)—even after `main` has advanced past that base Snapshot.
3. **Mid-Branch Schema Evolution (Trace A)** where `main` tightens constraints while an open Branch continues staging writes under an older Schema Pack version without triggering `ACCESS EXCLUSIVE` lock storms.
4. **Zero-Broker Monotonic Events & Concurrent Dual-Plane Writes (Trace B)** without split-brain flicker or silent last-write-wins overwrites.

---

## Considered Alternatives

### Alternative A (Recommended): Single-Store PostgreSQL 18+ with Snapshot-Interval Overlay Branching & Compiled Constraint Slot Tables

Run one PostgreSQL 18+ instance as the sole mandatory stateful backing store inside the modular monolith's storage module.

- **Entity Storage:** Typed, versioned per-`Schema Kind` attribute storage paired with strict plane separation (`spec` vs. `observed`) and immutable Schema Pack descriptors. No untyped EAV; no unvalidated JSONB dump.
- **Branching Model:** Logical **Snapshot-Interval MVCC Overlay** inside PostgreSQL. `main` (`branch_id = 0`) carries rows annotated with immutable half-open snapshot intervals `sys_range int8range` (`[created_snap, superseded_snap)`). Non-`main` branches store only deltas and tombstones keyed by `branch_id`, pinned to `base_snapshot_seq`. Creating a branch inserts **one** row into `branches` ($O(1)$).
- **Constraint Enforcement:** Schema Pack bindings compile into kernel-owned **Constraint Slot Tables** (`unique`, `range`, `cidr`, `dag_edge` + optional `dag_closure`). `main` enforces live invariants natively via partial B-tree `UNIQUE`, GiST `EXCLUDE USING gist (... WITH &&, sys_range WITH &&)`, `inet_ops` GiST, and `pg_advisory_xact_lock`. Branches enforce intra-branch invariants via native branch-scoped indexes plus indexed `sys_range @> base_snap` probes against `main`'s slot tables.
- **Events & Provenance:** Transactional outbox table (`outbox_events`) and immutable `provenance_records` committed inside the same PostgreSQL transaction using a serialized per-branch commit sequence row.

**Verified Properties:** PostgreSQL 18 adds native temporal `WITHOUT OVERLAPS` constraints backed by GiST indexes (rejecting empty ranges automatically) and `PERIOD` foreign keys, alongside mature `btree_gist`, `inet_ops` (`&&`, `<<`, `<<=`, `>>`, `>>=`), multiranges, `CREATE INDEX CONCURRENTLY`, and `NOT VALID` constraint validation.

**Primary Failure Modes:** Manual MVCC interval lifecycle (requires active GC watermarking and branch TTLs); single-writer commit serialization per target branch; GiST write amplification and index bloat under heavy churn; closure-table blowup on dense DAGs.

### Alternative B: Dolt / Doltgres (Prolly-Tree Content-Addressed SQL)

Use Doltgres (PostgreSQL-wire-compatible frontend over Dolt's probabilistic Merkle B-tree storage engine) as the sole stateful backing store.

- **How It Works:** Every row and table is content-defined chunked via rolling hashes (Prolly Trees). Structural sharing enables native Git-style `O(1)` branches, commit hashes, and 3-way row-level diff/merge proportional to change size.
- **Why Rejected (Hard Gate Failures):**
  1. **Fails `FR-07` / Veto Trigger #3 (Domain Constraint Set-Math):** As of 2025–2026, Doltgres does **not** support PostgreSQL `inet`/`cidr` types, range types (`int4range`, `tstzrange`), GiST indexes, PostgreSQL extensions (`btree_gist`), or `EXCLUDE USING gist` exclusion constraints. Enforcing rack U-slot overlap or CIDR prefix containment/non-overlap would fall back to application-level scans or fragile lock-based serialization outside the storage index.
  2. **Query/Ecosystem Maturity Risk for a 10-Year Core:** Doltgres translates PostgreSQL syntax onto a `go-mysql-server` execution engine rather than PostgreSQL's planner, leaving advanced SQL features, partial indexes, advisory locks, and extension compatibility incomplete.
  3. **Write Overhead:** Rolling cryptographic chunk hashing and garbage collection add CPU overhead on frequent Observed Plane updates.

*Note on Re-evaluation:* If Doltgres reaches full native parity on `cidr`/`inet`, range types, GiST exclusion constraints, and partial indexes, the kernel's `KernelStore` Seam allows evaluating it as a future Storage Adapter without altering Schema Packs.

### Alternative C: Native Property Graph (Neo4j) + Application-Level Temporal/Branch Overlay

Use a single property graph database (Neo4j) as the sole stateful store, modeling Entities as nodes, Relations as typed edges, and Branches/Snapshots as property filters (`branch_id`, `valid_from`, `valid_to`).

- **How It Works:** Native index-free adjacency excels at multi-hop dependency and path traversals via Cypher.
- **Why Rejected (Hard Gate Failures):**
  1. **Fails `FR-07` / Veto Trigger #3 (Range & CIDR Exclusion):** Neo4j has no native interval/range data type, no `cidr`/`inet` type, and **no exclusion constraints** (`EXCLUDE USING gist`). It supports basic property uniqueness and existence constraints only. Preventing overlapping U-slots or overlapping subnets concurrently requires application-level read-then-write checks vulnerable to TOCTOU races or coarse global locks.
  2. **No Native Multi-Branch Storage:** Simulating branches via node/edge properties explodes node/edge counts and breaks Cypher cost-based optimization across multi-dimensional `(branch, snapshot)` filters.
  3. **Community Edition Ceiling:** Single-JVM instance, older Slotted Cypher runtime (without Enterprise Pipelined/Parallel runtimes), and weaker RBAC/schema guardrails conflict with a 10-year open-source self-hosted baseline.

### Alternative D: Append-Only Bitemporal Columnar Log (XTDB 2.x / Database-as-a-Value)

Use XTDB 2.x (Arrow-based columnar HTAP engine with native bitemporal `_system_from`/`_system_to` and `_valid_from`/`_valid_to` coordinates, SQL + XTQL).

- **How It Works:** Immutable history is baked into the storage format. Schema evolution is schema-on-read (no disruptive migrations). Point-in-time queries across valid and system time are first-class.
- **Why Rejected (Hard Gate Failures):**
  1. **Fails `FR-05` (Day-1 Operational Ceiling) in Distributed Mode:** Production XTDB 2.x decouples compute from an object store and relies on a globally ordered external transaction log (Kafka) plus heavy local node-level caches; cold misses incur remote object-store latency.
  2. **Fails `FR-01` / Branching Model:** XTDB's database-as-a-value model excels at *linear time-travel*, not concurrent divergent mutable Git-style branches merging back into `main`.
  3. **Fails `FR-06` & `FR-07` (Strict Schema + Exclusion Constraints):** Schema-on-read contradicts strict write-time schema integrity (`Principle 1`), and XTDB lacks PostgreSQL-style GiST exclusion indexes over `cidr`/`int4range` and transactional multi-row constraint enforcement.

### Brief Rejection Notes: SQLite & FoundationDB

- **SQLite (Single-File Embedded):** Strong Day-1 footprint, but single-writer lock contention, absence of native `inet`/`cidr` types, absence of range types, and lack of GiST exclusion constraints (`EXCLUDE USING gist`) fail `FR-07` under concurrent Observed Plane writes and overlapping branch validations. Viable only as a future read-only CLI/export artifact format, not the server kernel.
- **FoundationDB (Ordered KV):** Exceptional distributed ACID transactions, but requires building typed schemas, secondary indexes, GiST/interval trees, CIDR prefix indices, and a query planner from scratch—violating `Principle 3` (No Invented Database Engine) and `FR-05` (multi-process cluster tax).

---

## Trade-off Matrix

Ratings reflect verified characteristics at 100k–1M Entities in single-node self-hosted mode.

| Dimension | Alt A: PostgreSQL 18+ (Snapshot-Interval Overlay) | Alt B: Dolt / Doltgres (Prolly Trees) | Alt C: Neo4j (Property Graph + Overlay) | Alt D: XTDB 2.x (Bitemporal Log/Arrow) |
| :--- | :--- | :--- | :--- | :--- |
| **Consistency & ACID** | Strict ACID; row locks + advisory xact locks + SSI | Strict ACID per branch | ACID single-node; weaker multi-row exclusion | Serialized log ACID; bitemporal |
| **OLTP Read/Write Latency** | Low (<2–5 ms point/range indexed; commit seq lock on merge) | Moderate (Prolly hash/chunk overhead) | Low for local traversals; poor for range/CIDR checks | Moderate; dependent on local cache hit rate |
| **Branch Creation Cost** | $O(1)$ (1 row in `branches`) | $O(1)$ (commit hash pointer) | $O(|subgraph|)$ or heavy property filter overhead | Not native (time-travel only, not forked branches) |
| **3-Way Merge Cost** | $O(|\Delta_{src}| + |\Delta_{dst}|)$ diff + constraint probes | $O(|\Delta|)$ structural diff (native strength) | $O(|V| + |E|)$ custom app code | Custom app replay only |
| **Graph Traversal (DAG / Multi-hop)** | Moderate (closure table $O(\log N)$ or bounded recursive CTE) | Weak (basic recursive CTE; slower planner) | Strongest (index-free adjacency) | Moderate (Datalog/XTQL joins; no index-free adjacency) |
| **Set-Math Constraints (`FR-07`)** | Native B-tree `UNIQUE`, GiST `int4range`/`tstzrange`, `inet_ops` `cidr`, PG 18 `WITHOUT OVERLAPS` | **Missing** GiST, `cidr`/`inet`, ranges, `EXCLUDE` | **Missing** ranges, `cidr`, `EXCLUDE` | **Missing** GiST `EXCLUDE`, strict write-time schema |
| **Schema Evolution Cost** | Low–Moderate (epoch/binding IDs avoid lock storms) | Low (chunked table diffs) | Low (schemaless) — fails strictness | Very Low (schema-on-read) — fails strictness |
| **Operational Footprint** | **1 binary + 1 PostgreSQL process** (passes `FR-05`) | 1 binary + 1 Doltgres server | 1 binary + 1 JVM Neo4j server | 1 binary + local/remote log + object store (Kafka tax in cluster) |

---

## Decision & Hard Boundaries

**Decision:** Adopt **Alternative A — Single-Store PostgreSQL 18+ with Snapshot-Interval Overlay Branching, Dual-Plane Versioned Tables, and Compiled Constraint Slot Tables** as Marrow's foundational kernel storage architecture.

PostgreSQL is the only mature single-process backing store that natively enforces scoped uniqueness, numeric/temporal interval non-overlap (GiST + PG 18 `WITHOUT OVERLAPS`), and hierarchical CIDR/prefix containment and non-overlap (`inet_ops` GiST) transactionally without invented storage engines or dual-database split-brain. Branching, 3-way merging, dual-plane isolation, and DAG acyclicity are built cleanly as deep kernel **Modules** over PostgreSQL's battle-tested primitives.

### Strictly IN Core (Kernel Storage Module)

- Single PostgreSQL 18+ backing store adapter implementing the `KernelStore` Seam.
- Immutable `branches`, `snapshots`, `schema_bundles`, `schema_packs`, and `schema_pack_versions` catalog tables.
- Strongly typed dual-plane entity storage separating `intended` (`spec`) and `observed` planes with explicit per-field `field_owner` attribution.
- Typed `relations` and `relation_versions` with branch-scoped referential integrity checks (`FR-03`).
- Four kernel-indexed **Constraint Primitives** (`unique_scoped`, `range_non_overlap`, `prefix_cidr`, `dag_acyclic`) materialized into versioned Constraint Slot Tables (`constraint_*_slots`) with zero DCIM/IPAM keywords.
- Snapshot-interval MVCC (`sys_range int8range`) for `main` history and delta/tombstone overlay tables for open Branches (`O(1)` branch creation).
- Per-branch monotonic commit sequencer, atomic 3-way plane/field merge checker, and single-operation revert builder.
- First-class `drift_records` updated atomically inside commit transactions.
- Immutable `provenance_records` and transactional `outbox_events` with gapless monotonic replay cursors.
- Background garbage-collection watermarker and branch pinning TTL enforcer (runs as an internal goroutine/task inside the monolith binary—zero external daemon).

### Strictly OUT of Core

- Hardcoded DCIM, IPAM, cloud, or Kubernetes tables (`racks`, `vlans`, `subnets`, `pods`, `bgp_peers`).
- Untyped EAV attribute tables or raw unvalidated JSONB document dumps substituting for declared Schema Pack types.
- High-frequency time-series metrics, counters, packet captures, or raw CLI transcripts (`NG-1`, `NG-4`).
- Plaintext secrets, passwords, private keys, or API tokens (`NG-2`).
- Built-in Kafka, Redis, Neo4j, RabbitMQ, Elasticsearch, vector database, or external workflow orchestrator (`NG-3`, `NG-6`).
- External I/O-bound reconcilers, polling loops, or LLM orchestration/memory stores.
- Distributed multi-region consensus or custom storage-page engines (`Principle 3`).

---

## Core Kernel Storage Mechanics

### 1. Physical Schema Architecture (Refusing Both EAV and Per-Branch DDL Storms)

A naive design either (a) stuffs all fields into an unvalidated `attributes jsonb` column (violating `Principle 1`), or (b) runs `CREATE TABLE` per Branch (causing catalog bloat and lock contention when 10,000 agent branches exist).

Marrow uses a **two-layer physical design**:

1. **Typed Per-Kind Plane Storage (`kind_<kind_id>_e<epoch>_spec` / `kind_<kind_id>_e<epoch>_obs`):**
   - When a Schema Pack version registers (`FR-06`), the Schema Compiler validates all attribute types, plane assignments (`intended`, `observed`, `shared-policy`, or `paired`), `field_owner` tags, and Constraint Primitive bindings statically.
   - Physical tables are allocated **one pair per `(kind_id, storage_epoch)`**—**never** per Branch and **never** per `bundle_hash` across unaffected kinds!
   - Each Schema Kind's `main` and delta rows store **typed columns** matching the declared Schema Kind (`INTEGER`, `BIGINT`, `TEXT`, `BOOLEAN`, `TIMESTAMPTZ`, `INT4RANGE`, `INT8RANGE`, `TSTZRANGE`, `CIDR`, `INET`, `NUMERIC`, `UUID`).
   - Non-indexed additive fields (nullable or PG 11+ metadata-only constant default) use `ALTER TABLE ... ADD COLUMN` guarded by `SET lock_timeout = '2s'`.
   - Column type changes allocate a new `(kind_id, storage_epoch + 1)` table pair; narrowing constraints allocate a new `binding_id` slot partition. Neither triggers `AccessExclusiveLock` rewrites on live 1M-row tables serving `main` reads.
   - Both `intended` (`spec`) and `observed` planes live in separate physical tables (`..._spec` and `..._obs`) keyed by `(branch_id, entity_id, sys_from, sys_to)` so writes to `observed` never touch row locks, dead tuples, or MVCC headers of `spec` (and vice versa).
   - **`paired` Field Validation Rule (`VETO-01`):** Tightening constraints (`required`, `[min, max]`, domain rules) on a `paired` field enforce strictly on **`intended`** by default (`observed_constraint: "warn_and_drift"` default; `"enforce"` opt-in only). Real-world `observed` values (e.g., `observed.mtu = 9216` or `null`) validate scalar type only so discovery never fails ingestion or conceals Drift.
   - *Strict Guardrail:* `JSONB` is permitted **only** for opaque typed `map<string, scalar>` fields explicitly marked non-indexable in a Schema Pack, never as a catch-all entity bag.

2. **Immutable Metadata, Outbox, Idempotency & Drift Tables:**
   - `branches (branch_id bigint PK, name text UNIQUE, parent_branch_id bigint, base_snapshot_seq bigint, pinned_schema_bundle_id uuid NOT NULL, status text, pin_state text CHECK (pin_state IN ('pinned', 'cold_rebase_required', 'released')), last_snapshot_seq bigint NOT NULL DEFAULT 0, last_intended_seq bigint NOT NULL DEFAULT 0, last_observed_seq bigint NOT NULL DEFAULT 0, hot_pin_expires_at timestamptz, created_at timestamptz)` — `branch_id = 0` is reserved for `main`.
   - `snapshots (branch_id bigint, snapshot_seq bigint, parent_snapshot_seq bigint, schema_bundle_id uuid, commit_plane text, commit_kind text, provenance_id uuid, committed_at timestamptz, PK(branch_id, snapshot_seq))`.
   - `schema_bundles (bundle_id uuid PK, pack_manifest_digests jsonb, compatibility_class text, created_at timestamptz)`.
   - `schema_upgrades (upgrade_id uuid PK, target_branch_id bigint, from_bundle_id uuid, to_bundle_id uuid, migration_bundle_id uuid, status text CHECK (status IN ('dual_write_backfill', 'ready_to_cutover', 'committed', 'failed_violations', 'aborted')), cutover_start_snap bigint, backfill_cursor_entity_id uuid, pending_violations_count bigint, created_at timestamptz)`.
   - `upgrade_violations (upgrade_id uuid, entity_id uuid, binding_id bigint, field_or_relation text, error_code text, actual jsonb, witness_path jsonb, PK(upgrade_id, entity_id, binding_id, field_or_relation))`.
   - `branch_tombstones (branch_id bigint, kind_id text, entity_id uuid, plane text, deleted_at_seq bigint, PK(branch_id, kind_id, entity_id, plane))`.
   - `provenance_records (provenance_id uuid PK, branch_id bigint, snapshot_seq bigint, parent_snapshot_seq bigint, principal_id uuid, causal_request_id text, diff_digest bytea, diff_summary jsonb, rationale_ref text, reverts_provenance_id uuid, committed_at timestamptz)`.
   - **`drift_records` (surrogate ID, branch-scoped, append-only history — `VETO-04`, `VETO-05`):**
     ```sql
     CREATE TABLE drift_records (
         drift_id          uuid        PRIMARY KEY, -- UUIDv7
         branch_id         bigint      NOT NULL,
         entity_id         uuid        NOT NULL,
         kind_id           text        NOT NULL,
         field_name        text        NOT NULL,
         intended_val_ref  jsonb,                 -- canonical typed scalar snapshot
         observed_val_ref  jsonb,                 -- canonical typed scalar snapshot
         status            text        NOT NULL CHECK (status IN ('open', 'resolved')),
         detected_snap_seq bigint      NOT NULL,
         resolved_snap_seq bigint,
         first_diverged_at timestamptz NOT NULL,
         last_observed_at  timestamptz NOT NULL,
         sys_range         int8range   NOT NULL CHECK (NOT isempty(sys_range))
     );
     CREATE UNIQUE INDEX idx_drift_one_open
         ON drift_records (branch_id, entity_id, field_name)
         WHERE status = 'open';
     ```
     Re-opening a resolved drift allocates a **new `drift_id`**; prior open/resolved intervals are preserved without overwriting history. No `min_dwell_ms` executes in the kernel: Drift is written synchronously inside commit transactions (`FR-01`, `FR-13`).
   - **`outbox_events` (PG-valid partitioned PK, per-branch cursor + optional `main` `outbox_seq` — `VETO-02`):**
     ```sql
     CREATE TABLE outbox_events (
         partition_date date        NOT NULL,
         branch_id      bigint      NOT NULL,
         snapshot_seq   bigint      NOT NULL,
         event_idx      integer     NOT NULL,
         outbox_seq     bigint,               -- gapless seq on main (branch_id = 0) ONLY
         event_type     text        NOT NULL,
         entity_refs    uuid[]      NOT NULL,
         payload_ref    jsonb       NOT NULL,
         occurred_at    timestamptz NOT NULL,
         PRIMARY KEY (partition_date, branch_id, snapshot_seq, event_idx)
     ) PARTITION BY RANGE (partition_date);
     ```
     Including `partition_date` satisfies PostgreSQL 18 partitioned-table `PRIMARY KEY` rules. Every branch orders events strictly by `(branch_id, snapshot_seq, event_idx)` with **zero global lock across staging branches**. External Reconcilers consuming `main` read gapless `outbox_seq` (assigned strictly under `branches WHERE branch_id = 0 FOR UPDATE`—zero contention with non-`main` branches).
   - **`idempotency_keys` (durable atomic retry safety — `VETO-02`):**
     ```sql
     CREATE TABLE idempotency_keys (
         principal_id    uuid        NOT NULL,
         branch_id       bigint      NOT NULL,
         idempotency_key text        NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 256),
         request_digest  bytea       NOT NULL, -- SHA-256 of canonical request
         snapshot_id     text        NOT NULL, -- "<branch_id>@<seq>"
         cached_receipt  jsonb       NOT NULL CHECK (pg_column_size(cached_receipt) <= 16384),
         expires_at      timestamptz NOT NULL, -- default now() + interval '7 days'
         PRIMARY KEY (principal_id, branch_id, idempotency_key)
     );
     ```
     Inserted atomically inside the committing transaction. Re-submitting the same `(principal_id, branch_id, idempotency_key)` with identical `request_digest` returns `cached_receipt` without re-mutating state; mismatched `request_digest` returns an error without side effects. Expired rows are purged by the monolith GC task.

> **Why `entity_id` is stable across `spec` and `observed`:** A minimal `entity_index (branch_id, entity_id, kind_id, sys_range)` table anchors entity existence for `FR-03` referential integrity across Relations, while `spec` and `observed` versions evolve independently.

---

### 2. The Branch + Set-Math Index Problem (Exact Solution)

The hardest failure mode in PostgreSQL-based branching is enforcing `UNIQUE`, `EXCLUDE USING gist`, CIDR containment, and DAG acyclicity across a Branch whose view is:

$$\text{View}(b) = \left(\text{Main}[S_{\text{base}}(b)] \setminus \text{Overrides}_b\right) \cup \Delta_b$$

If `main` has moved from `S0` to `S10`, checking branch `b`'s insert against `main`'s *current* GiST index produces false positives (rows inserted at `S1..S10`) and false negatives (rows deleted at `S1..S10`).

**Solution: Snapshot-Interval `sys_range` Inside `main`'s Constraint Slot Tables.**

Every Constraint Primitive binding in a Schema Pack compiles to an immutable `binding_id` pointing to one of four kernel-owned slot tables. **Crucially, `main` rows are never overwritten in place on `UPDATE`/`DELETE`—their `sys_range` is closed to `[old_snap, new_snap)` and any replacement inserts `[new_snap, ∞)`.**

#### Primitive (a): Scoped Uniqueness (`unique_scoped`)
- **Physical Table:** `constraint_unique_slots (branch_id bigint, binding_id bigint, scope_key bytea NOT NULL, key_hash bytea NOT NULL, key_canonical bytea NOT NULL CHECK (octet_length(key_canonical) <= 1024), has_null boolean NOT NULL, entity_id uuid NOT NULL, is_live boolean NOT NULL, sys_from bigint NOT NULL, sys_to bigint)`
  - *Canonical Encoding (`VETO-04`):* Both `scope_key` and `key_canonical` use deterministic **length-prefixed binary encoding** per tuple element: `[u8 type_tag][u16 big_endian_len][raw_bytes]`, eliminating delimiter-ambiguity collisions. SQL `NULL` encodes with `type_tag = 0x00` and `len = 0`.
  - *`null_semantics`:* Bindings declare `'nulls_not_distinct'` (sets `has_null = false` so `NULL` tuples collide) or `'nulls_distinct'` (sets `has_null = true` when any key element is `NULL`, excluded from the partial `UNIQUE` index).
  - *`key_hash`:* SHA-256 of `key_canonical` (fast fixed-width distribution). Keys exceeding `1024` bytes reject at validation with `CONSTRAINT_VIOLATION` (`reason: "key_too_long"`).
- **Enforcement on `main` (`branch_id = 0`):**
  - **Collision-proof** partial B-tree `UNIQUE` index: `UNIQUE (binding_id, scope_key, key_hash, key_canonical) WHERE branch_id = 0 AND is_live = true AND NOT has_null`.
  - Complexity: **$O(\log N)$ B-tree seek**, tiny hot index (only live non-excluded rows).
- **Enforcement on Branch `b` (`branch_id > 0` at `base_snap = S0`):**
  1. Intra-branch uniqueness via partial B-tree `UNIQUE (branch_id, binding_id, scope_key, key_hash, key_canonical) WHERE branch_id > 0 AND NOT has_null`. Complexity: $O(\log |\Delta_b|)$.
  2. Base-snapshot collision probe using B-tree index `(binding_id, scope_key, key_hash, key_canonical, sys_from DESC) WHERE branch_id = 0 AND NOT has_null`:
     ```sql
     SELECT entity_id FROM constraint_unique_slots s
     WHERE s.branch_id = 0
       AND s.binding_id = $1 AND s.scope_key = $2
       AND s.key_hash = $3 AND s.key_canonical = $4
       AND NOT s.has_null
       AND s.sys_from <= $base_snap
       AND (s.sys_to IS NULL OR s.sys_to > $base_snap)
       AND NOT EXISTS (
           SELECT 1 FROM branch_slot_overrides o
           WHERE o.branch_id = $b AND o.binding_id = $1 AND o.entity_id = s.entity_id
       )
     LIMIT 1;
     ```
  - Complexity: **$O(\log N)$ single index seek** (collision-proof via `key_canonical`, no `sys_range` GiST overhead needed for equality keys).

#### Primitive (b): Non-Overlapping Numeric / Temporal Interval (`range_non_overlap`)
Covers rack U-slots (`int4range`), port/VLAN/numeric blocks (`int8range`), and maintenance/lease reservations (`tstzrange`). Separate typed slot tables (`constraint_int4range_slots`, `constraint_int8range_slots`, `constraint_tstzrange_slots`) avoid polymorphic casts.

- **Physical Table (e.g., `int4range`):**
  ```sql
  CREATE TABLE constraint_int4range_slots (
      branch_id   bigint    NOT NULL,
      binding_id  bigint    NOT NULL,
      scope_key   bytea     NOT NULL,
      entity_id   uuid      NOT NULL,
      val_range   int4range NOT NULL CHECK (NOT isempty(val_range)),
      sys_range   int8range NOT NULL CHECK (NOT isempty(sys_range)),
      CHECK (branch_id <> 0 OR upper_inc(sys_range) = false)
  );
  -- Native exclusion constraint on main across BOTH value overlap AND snapshot-time overlap:
  ALTER TABLE constraint_int4range_slots
      ADD CONSTRAINT excl_int4range_main
      EXCLUDE USING gist (
          binding_id WITH =,
          scope_key  WITH =,
          val_range  WITH &&,
          sys_range  WITH &&
      ) WHERE (branch_id = 0);

  -- Native intra-branch exclusion constraint:
  ALTER TABLE constraint_int4range_slots
      ADD CONSTRAINT excl_int4range_branch
      EXCLUDE USING gist (
          branch_id  WITH =,
          binding_id WITH =,
          scope_key  WITH =,
          val_range  WITH &&
      ) WHERE (branch_id > 0);
  ```
- **Why This Works Mathematically:**
  - Updating an entity on `main` at `S5` changes its old row's `sys_range` from `[S0, )` to `[S0, S5)` and inserts `[S5, )`. Because PostgreSQL half-open ranges satisfy `[S0, S5) && [S5, ) = false`, the historical row and new row never collide.
  - Two concurrent live rows on `main` both carry `[S5, )` and `[S6, )`, whose intersection is non-empty, so `EXCLUDE USING gist` rejects overlapping `val_range` atomically with SQLSTATE `23P01` (`exclusion_violation`).
  - Note: Empty ranges (`'empty' && 'empty' = false`) are explicitly banned via `CHECK (NOT isempty(val_range))`, matching PostgreSQL 18 `WITHOUT OVERLAPS` semantics.
- **Enforcement on Branch `b` (at `base_snap = S0`):**
  1. Intra-branch collisions rejected automatically by `excl_int4range_branch` ($O(\log |\Delta_b|)$).
  2. Base-snapshot overlap probe via the existing GiST index:
     ```sql
     SELECT entity_id, val_range FROM constraint_int4range_slots s
     WHERE s.branch_id = 0
       AND s.binding_id = $1 AND s.scope_key = $2
       AND s.val_range && $new_range
       AND s.sys_range @> $base_snap::bigint
       AND NOT EXISTS (
           SELECT 1 FROM branch_slot_overrides o
           WHERE o.branch_id = $b AND o.binding_id = $1 AND o.entity_id = s.entity_id
       )
     LIMIT 1;
     ```
  - Complexity: **$O(\log N + k)$** where $k$ is the count of overlapping candidate rows (typically 0 or 1). Returns the exact conflicting `entity_id` and `val_range` for diagnostic feedback.
- **Note on PG 18 `WITHOUT OVERLAPS`:** For live-only unique temporal tables without snapshot-interval history, PG 18 `UNIQUE (scope_key, val_range WITHOUT OVERLAPS)` applies directly. Here, `EXCLUDE USING gist` is retained because `sys_range` adds the fourth exclusion predicate (`val_range &&` *and* `sys_range &&`).

#### Primitive (c): Hierarchical CIDR / Prefix Containment & Non-Overlap (`prefix_cidr`)
Uses PostgreSQL's built-in `cidr` type and core **`inet_ops`** GiST operator class (`&&` overlap, `<<` strictly contained, `<<=` contained or equal, `>>` strictly contains, `>>=` contains or equal).

- **Physical Table:** `constraint_cidr_slots (branch_id bigint, binding_id bigint, scope_key bytea, entity_id uuid, parent_entity_id uuid, prefix_role text NOT NULL CHECK (prefix_role IN ('container', 'leaf')), val_cidr cidr NOT NULL, sys_range int8range NOT NULL)`
  - *Unified Mode Names & Filter Materialization (`VETO-04`):* Matches RFC-02 exactly: `disjoint_flat | hierarchy_disjoint_peers | hierarchy_allow_overlap`. Schema Pack `container_filter` / `leaf_filter` CEL predicates evaluate **once at write time** and materialize into `prefix_role` (zero CEL execution inside GiST indexes).
  - *`disjoint_flat` mode:* `EXCLUDE USING gist (binding_id WITH =, scope_key WITH =, val_cidr inet_ops WITH &&, sys_range WITH &&) WHERE (branch_id = 0)` + matching intra-branch `EXCLUDE`. Blocks exact duplicates, overlapping subnets, and supernet/subnet collisions atomically in $O(\log N)$.
  - *`hierarchy_disjoint_peers` & `hierarchy_allow_overlap` modes:* Non-exclusion GiST index on `(binding_id, scope_key, val_cidr inet_ops, sys_range)`.
    - **On insert/expand of `child_cidr`:** Finds immediate covering container via `prefix_role = 'container' AND val_cidr >>= $child_cidr AND entity_id <> $self AND sys_range @> $snap ORDER BY masklen(val_cidr) DESC LIMIT 1` (unless declared a root container in scope). Complexity: **$O(\log N)$**.
    - **On delete/shrink of `parent_cidr`:** Checks `val_cidr <<= $old_cidr AND entity_id <> $self AND sys_range @> $snap LIMIT 1`. Rejects orphans with witness `child_entity_id`. Complexity: **$O(\log N)$**.
    - **Sibling overlap check (`hierarchy_disjoint_peers`):** Probes `val_cidr && $new_cidr AND parent_entity_id IS NOT DISTINCT FROM $parent_id AND sys_range @> $snap`.
    - **Atomic Intermediate-Prefix Reparenting (`VETO-04`):** When inserting a new `container` prefix (e.g., `/16`) between an existing covering parent (`/8`) and direct children (`/24`), the kernel queries `val_cidr << $new_cidr AND parent_entity_id IS NOT DISTINCT FROM $covering_parent_id AND sys_range @> $snap`, caps affected children at `max_reparent_children` (default `5,000`; rejects with `CONSTRAINT_BUDGET_EXCEEDED` if exceeded), closes their old `sys_range` intervals, and inserts replacement rows with `parent_entity_id = $new_id` inside the same transaction.
    - **Write-Skew Guard:** Hierarchical parent-existence, reparenting, and peer-overlap checks serialize on `pg_advisory_xact_lock` following the global lock hierarchy below.

#### Primitive (d): Directed Graph DAG Acyclicity (`dag_acyclic`)
Unlike range/CIDR overlap, general graph reachability cannot be expressed as a single GiST bounding predicate. Marrow exposes **two explicit indexed modes** per DAG `Relation Kind` binding, declared statically in the Schema Pack:

1. **`enforcement_mode = 'closure'` (Default for trees and bounded-depth/sparse DAGs):**
   - Kernel maintains `constraint_dag_closure (branch_id bigint, binding_id bigint, scope_key bytea, ancestor_id uuid, descendant_id uuid, path_count bigint, sys_range int8range)` (`fillfactor = 80`) with B-tree indexes on `(branch_id, binding_id, scope_key, ancestor_id, descendant_id)` and reverse `(descendant_id)`.
   - **On `main` (`branch_id = 0`):** Adding edge `(u -> v)` checks self-loop (`u = v`), then probes `SELECT 1 FROM constraint_dag_closure WHERE branch_id = 0 AND binding_id = $b AND scope_key = $s AND ancestor_id = $v AND descendant_id = $u AND sys_range @> $snap LIMIT 1` (**$O(\log |C|)$**). Increments `path_count` (closing old `sys_range` and inserting `[new_snap, )`) across `(Anc(u) ∪ {u}) × (Desc(v) ∪ {v})`, rejecting with `CONSTRAINT_BUDGET_EXCEEDED` if delta exceeds `max_closure_delta` (default `50,000`). Edge deletion decrements `path_count`, closing rows reaching `0`.
   - **Branch-Overlay Cycle Algorithm (`O(1)` branch creation, zero table copy — `VETO-03`):**
     - Partition branch `b`'s edge deltas for `binding_id` into `Δ+` (added) and `Δ-` (tombstoned from `main@S_base`).
     - *Case 1 (`Δ- = ∅`, additive-only branch):* Never copy `main`'s closure table! Any cycle created by adding `(u -> v)` decomposes into alternating segments of `G_base@S_base` (answered in $O(\log |C|)$ via `C_base@S_base`) and `Δ+`. Run a BFS over the **delta-endpoint super-graph** starting at `frontier = {v}`: for each popped node `x`, if `x = u` OR `(x, u) ∈ C_base@S_base`, **CYCLE FOUND**. Otherwise enqueue every `t` for `(s -> t) ∈ Δ+` where `x = s` OR `(x, s) ∈ C_base@S_base`. Cost: **$O(|\Delta_b|^2 \log |C|)$**, bounded by `max_branch_delta_edges` (default `2,000`).
     - *Case 2 (`Δ- ≠ ∅`, branch deleted inherited edge(s)):* Never rely on `C_base`, which may include paths traversing deleted edges! Fall back automatically to `indexed_walk` reverse-BFS over `(G_base@S_base \ Δ-) ∪ Δ+` capped by `max_traversal_nodes` (default `10,000`).
   - **Witness Path on Failure (Cold Path Only):** When a cycle check fails, a bounded recursive CTE from `v` to `u` runs *only on the error path* to return the exact interleaved cycle witness path for Trace A and agent self-correction.
2. **`enforcement_mode = 'indexed_walk'` (For wide/dense DAGs where closure tables blow up):**
   - Stores only adjacency edges `(branch_id, binding_id, scope_key, src_id, dst_id, sys_range)` indexed on `(src_id)` and `(dst_id)`.
   - On insert `(u -> v)`, runs an indexed reverse recursive CTE using PG's `CYCLE` clause from `v` targeting `u`, strictly capped by `max_traversal_nodes` (default `10,000`) and `max_depth` (default `64`).
   - **Budget Escape Hatch (`VETO-03`):** Exceeding the cap never silently skips validation or hangs; it returns `CONSTRAINT_BUDGET_EXCEEDED` with `{ actual_nodes_visited, cap, recommended_action: "partition_by_scope_key | raise_binding_budget | switch_to_closure | promote_to_pre_merge_gate" }`.

#### Zero Lock-Storm Schema Pack Upgrades & Online Backfill Cutover (`VETO-01`)
To eliminate the `S0..S1` TOCTOU window during mid-branch tightening upgrades (e.g., `net.core@1.0.0 -> 2.0.0`):
1. **`PREPARE`:** Allocate new `binding_id`s (and `storage_epoch + 1` table only if a column type changed) while keeping `B0` intact for open branches. Insert row into `schema_upgrades (status = 'dual_write_backfill', cutover_start_snap = S_cur)`.
2. **Dual-Write Hook (No Missed Writes):** For every commit to `main` touching affected kinds after `cutover_start_snap`, write `B0` live slots AND mirror the row into `B1` staging slots inside the same transaction (recording any `B1` staging error in `upgrade_violations` without breaking `B0` while in staging).
3. **Bounded Backfill Worker:** Scan `entity_index@cutover_start_snap` in keyset batches (`<= 500` rows, `ROW EXCLUSIVE`, skipping entities already written at `snap >= cutover_start_snap`), applying any optional signed **Migration Bundle** transforms (`migration_bundle_id`, deterministic entity-PK order, idempotent field defaults/remaps) and populating `B1` slots.
4. **Pre-Existing Violation Gate:** If `upgrade_violations > 0`, halt with `status = 'failed_violations'`, leave `main` untouched on `B0`, and return `SCHEMA_INCOMPATIBLE` with failing `entity_id`s and witnesses (operator resolves via data-fix branch or verified Migration Bundle).
5. **Atomic Cutover (`S1`):** Under `branches WHERE branch_id = 0 FOR UPDATE`, verify `backfill_complete = true` and `upgrade_violations = 0`; flip `main.pinned_schema_bundle_id = B1`, bump `last_snapshot_seq` and `last_intended_seq`, emit `provenance_records` and `outbox_events`, and `COMMIT`. Total `ACCESS EXCLUSIVE` duration: **0 ms**. Open branches pinned to `B0` continue staging writes undisturbed.

---

### 3. Lock Hierarchy, Commit Ordering, Split-Watermark Merge & Transactional Outbox

- **Strict Global Lock Acquisition Hierarchy (Eliminates `40P01` Deadlocks — `VETO-03`):**
  Every mutating transaction acquires locks in one strict total order:
  1. **`branches` row locks (`FOR UPDATE`)**, sorted ascending by `branch_id` (`0` before `> 0`).
  2. **`pg_advisory_xact_lock` keys**, sorted ascending by `(binding_id, scope_key_hash_u64)`.
  3. **Entity / slot row locks**, sorted ascending by `(table_oid, entity_id)`.
  - *Dry-Run Isolation (`VETO-11`):* `validate_merge` and `dry_run: true` staging acquire **zero** `branches FOR UPDATE` locks, run under a `READ ONLY` or `SAVEPOINT`-rolled-back tx gated by a process-wide semaphore (default max `16` concurrent dry-runs) and `SET LOCAL statement_timeout = '500ms'`.
- **Per-Branch Commit Sequencer & Split Watermarks (`VETO-02`, `VETO-06`):**
  - Incrementing `last_snapshot_seq` inside the `branches` row lock eliminates per-branch sequence gaps (`0@1, 0@2, 0@3...`). Commits touching `intended`/`shared-policy`/`schema` also bump `last_intended_seq`; commits touching `observed` also bump `last_observed_seq`.
  - On `main` (`branch_id = 0`), `outbox_events.outbox_seq` assigns a gapless cursor under the same lock—zero contention with non-`main` branches.
  - **Capability `entity_filter` Re-Check (`VETO-05`):** Dynamic Capability filters (e.g., `intended.site_id in [...]`) evaluate against `main@S_head` **inside** the `branches FOR UPDATE` lock to prevent cross-site move TOCTOU bypasses.
- **3-Way Conflict Detection & Footprint-Scoped CAS (`FR-04`, `VETO-04`, `VETO-06`):** When merging Branch `b` (base `S0`, bundle `B_src`) into `main` (head `S_head`, bundle `B_dst`):
  1. **Schema Check:** Verify `expected_schema_bundle_id == main.pinned_schema_bundle_id`. If `B_src != B_dst`, invoke the Trace A schema-revalidation gate and emit `SCHEMA_INCOMPATIBLE`.
  2. **Disjoint `observed` Immunity (`VETO-06`):** Do **NOT** fail with `STALE_SNAPSHOT` merely because `main.last_snapshot_seq > S0` due to unrelated `observed` polling! Check conflicts specifically against `intended`/`shared-policy` deltas in `[S0..S_head]` intersecting `b`'s read/write footprint.
  3. **Attribute / Relation Delta Checks:** Detect **`value_vs_value`** (both modified same `(entity_id, plane, field_name)` to different values) and **`delete_vs_modify`** (one deleted while other modified). Disjoint `intended` vs. `observed` edits produce **zero conflict**.
  4. **`FR-03` Delete-vs-Reference Re-Check (`VETO-04`):** Inside the lock, verify (a) every Relation inserted/updated by `b` has both `src_id` and `dst_id` live in `entity_index@S_head` (minus `b` deletes), and (b) every Entity deleted by `b` has zero live referencing Relations in `relations@S_head` (plus `b` inserts) unless `cascade_delete = 'cascade'`. Failures emit **`delete_vs_reference`** conflicts.
  5. **Fresh Constraint & Drift Evaluation:** Re-run all active `main` Constraint Slot checks over `b`'s merged delta against `S_head`, close superseded `sys_range` intervals, insert `[S_new, )` rows, upsert/resolve `drift_records` synchronously for any paired field touched on either plane, insert `provenance_records`, `idempotency_keys`, and `outbox_events`, bump watermarks, and `COMMIT`.
- **Single-Operation Deterministic Rollback (`FR-18`):** Reverting Snapshot `S_k` synthesizes an inverse Mutation Proposal derived strictly from `provenance_records` + closed/opened `sys_range` deltas of `S_k`, then runs it through the exact same 3-way conflict checker against `S_head` (returning `REVERT_CONFLICT` on overlap). Non-overlapping subsequent commits and `observed` plane writes stay intact.

### 4. MVCC History GC & Hot-Pin Decoupling (`VETO-11`)

Retaining closed `sys_range` rows in hot GiST indexes supports reproducible `base_snap` probes, but abandoned agent runs or 3-day-weekend `PENDING_HUMAN_APPROVAL` branches must **never** bloat hot indexes:
- Ephemeral agent branches carry a mandatory `hot_pin_ttl_seconds` (default `14400` = 4h; hard cap `21600` = 6h).
- When `now() > hot_pin_expires_at`, the background GC task transitions `pin_state` from `'pinned'` to **`'cold_rebase_required'`**, releasing the branch's hold on `gc_watermark`—even if `status = 'PENDING_HUMAN_APPROVAL'`!
- Branch delta rows (`branch_*` tables) remain preserved intact. When a human later approves a `'cold_rebase_required'` branch, the kernel runs a clean rebase-and-revalidate against `main@S_head` before permitting merge.
- Compute `gc_watermark = MIN(min_pinned_active_branch_base_snap, active_reader_snap, head_snap - retention_window)` and archive rows with `upper(sys_range) <= gc_watermark` out of hot GiST/closure indexes into cold history storage (or purge past audit retention).

---

## Preliminary Design: Trace A & Trace B

*(Full joint step-by-step wire/state tables live in RFC-03 for Trace A and RFC-02 for Trace B, using the canonical IDs, error codes, and watermarks locked in this section.)*

### Trace A: Schema Evolution Mid-Branch (`net.core@1.0.0 -> 2.0.0`)

1. **Initial State (`0@0`):** `main` (`branch_id = 0`, `last_snapshot_seq = 0`, `last_intended_seq = 0`) binds Schema Bundle `B0` (`net.core@1.0.0`: `Endpoint.mtu` optional `integer` `paired`, `Endpoint.uplink` unbounded Relation).
2. **Branch Fork & Staging:** `agent-planner` opens `b/agent-42` (`base_snapshot_seq = 0`, `pinned_schema_bundle_id = B0`, `pin_state = 'pinned'`, `hot_pin_expires_at = now() + 4h`) in $O(1)$. Stages 15 Mutations: some omit `mtu`, some set `intended.mtu = 9216`, one adds an `uplink` edge closing a loop. All pass `B0` locally.
3. **Concurrent Upgrade on `main` (`0@1`):**
   - `ops-lead` registers `net.core@2.0.0` (Bundle `B1`). Static delta classifier emits **`tightening_narrowing`** for `mtu` (`optional -> required [1500, 9000]` on `intended`; `observed_constraint: "warn_and_drift"` on `observed`) and `uplink` (`unbounded -> dag_acyclic`).
   - Online dual-write backfill runs (`PREPARE` -> dual-write hook -> bounded backfill worker verifying 0 violations on `main@0@0` + any concurrent writes -> atomic cutover at `0@1` flipping `pinned_schema_bundle_id = B1`, `last_intended_seq = 1`). Total `ACCESS EXCLUSIVE` duration: **0 ms**.
   - `b/agent-42` stays pinned to `0@0`/`B0` undisturbed.
4. **`propose_merge` / `rebase` Against `main@0@1`:**
   - Agent calls `validate_merge(b/agent-42 -> main, expected_schema_bundle_id = B0)`.
   - Kernel detects `B0 != B1` inside a bounded `SAVEPOINT` dry-run (semaphore-capped, `statement_timeout = '500ms'`), validates all 15 deltas against `B1` (`intended` rules + `dag_acyclic` branch-overlay super-graph check), extracts cycle witness path on failure, rolls back `SAVEPOINT`, and returns canonical `MergeConflictReport` (`error_code: "SCHEMA_INCOMPATIBLE"`, `schema_delta.classification: "tightening_narrowing"`, violations with `CONSTRAINT_VIOLATION` + `witness_path`).
5. **Repair or Abort:**
   - `agent-planner` patches failing rows on `b/agent-42`, calls `rebase_branch(b/agent-42, target_snap = "0@1", target_bundle = B1)`, verifies 0 violations, then merges atomically into `0@2` (`last_intended_seq = 2`). Aborting transitions `status = 'aborted'` and `pin_state = 'released'`.

### Trace B: Spec vs. Observed Ownership Clash (`node-leaf-07`, UUIDv7)

1. **Initial State (`0@0`):** `node-leaf-07` (`entity_id = 0194...`) has:
   - `kind_node_e1_spec`: `admin_state = "active"` (owner=`intended`), `mtu = 1500` (`paired` spec half).
   - `kind_node_e1_obs`: `mtu = 1500` (`paired` observed half), `oper_status = "up"` (owner=`observed`), `serial_number = "SN-0001"` (owner=`observed`).
2. **Concurrent Writes:**
   - Operator opens `b/maint-9` (`base_snapshot_seq = 0`) staging `intended.admin_state = "maintenance"`, `intended.mtu = 9000`.
   - `reconciler-lldp` submits batch targeting `main`: `observed.mtu = 1500`, `observed.oper_status = "up"`, `observed.serial_number = "SN-9921"`, AND misconfigured `intended.admin_state = "active"`.
3. **Field Owner & Lock-Time Filter Gate (`VETO-05`):**
   - `reconciler-lldp` lacks `write:intended` on `admin_state` -> rejected as **`FIELD_OWNER_VIOLATION`**.
   - Capability `entity_filter` evaluates against `main@S_head` **inside** the `branches FOR UPDATE` lock.
   - Under `atomicity = "per_plane_partial"` (`207 Partial Accepted`), **only** authorization separation splits planes: the entire valid `observed` plane commits atomically as one Snapshot, while the unauthorized `intended` write rejects atomically. Any schema/type/constraint error inside the accepted `observed` plane rolls back the entire `observed` plane transaction.
4. **Atomic Serialization & Order Independence (`VETO-05`, `VETO-06`):**
   - Both `b/maint-9` merge and `reconciler-lldp`'s observed commit acquire `branches WHERE branch_id = 0 FOR UPDATE`.
   - **Case 1 (`b/maint-9` gets `0@1`, `reconciler-lldp` gets `0@2`):** `0@1` writes `spec` (`last_intended_seq = 1`, `outbox_seq = 1`). `0@2` writes `obs` (`last_observed_seq = 2`, `outbox_seq = 2`), compares paired `mtu` (`9000 != 1500`), synchronously inserts `drift_records(drift_id=UUIDv7, branch_id=0, entity_id, "mtu", intended=9000, observed=1500, status="open", detected_snap_seq=2, first_diverged_at=now())`.
   - **Case 2 (`reconciler-lldp` gets `0@1`, `b/maint-9` gets `0@2`):** `0@1` writes `obs` (`last_observed_seq = 1`, `last_intended_seq = 0`, `outbox_seq = 1`). `b/maint-9` merge checks `last_intended_seq` + footprint -> **disjoint `observed` commit triggers zero `STALE_SNAPSHOT` conflict!** `0@2` writes `spec` (`last_intended_seq = 2`, `outbox_seq = 2`) and synchronously inserts the identical open Drift state (`detected_snap_seq = 2`).
   - Downstream consumers see gapless `outbox_seq = 1, 2` with zero split-brain flicker. Alert flap suppression (`dwell_ms`) runs solely outside the kernel in alerting consumers.

---

## Deep-Module Interface Draft (`KernelStore` Seam)

**Deletion Test:** Deleting `KernelStore` forces every API handler, Schema Pack installer, Reconciler endpoint, Merge service, and Agent MCP adapter to independently manage PostgreSQL `sys_range` half-open intervals, branch tombstone exclusions, advisory lock ordering, paired-field Drift diffs, Constraint Slot lookups, and atomic outbox writes—duplicating high-severity concurrency bugs across every caller. `KernelStore` provides high **Depth** behind a narrow **Interface**.

- **Module:** `kernel::store` (internal package inside the modular monolith).
- **Seam:** `KernelStore` trait/interface separating core domain orchestration (auth, MCP, extension host, HTTP/gRPC) from physical storage.
- **Adapter:** `PostgresKernelStore` (only required Day-1 adapter; optional read-replica router attaches behind the same Seam for read-only Snapshot queries).

```rust
// Conceptual pseudo-signatures (language-agnostic interface contract; not implementation code).

pub trait KernelStore {
    // O(1) metadata operation. Pre: base_snap <= head(parent) and >= gc_watermark.
    // Cost: 1 row insert; O(1).
    fn create_branch(
        &self,
        parent: BranchId,
        base_snap: SnapshotSeq,
        name: BranchName,
        ttl: Duration,
        actor: PrincipalRef,
    ) -> Result<BranchHandle, StoreError>;

    // Snapshot-pinned read. Returns identical bytes for the same (branch, snap).
    // Enforces hard row, hop, and byte limits (QT-4); never silently truncates.
    // Cost: O(log N + result_rows) via typed tables + branch overlay anti-join.
    fn query_snapshot(
        &self,
        branch: BranchId,
        snap: SnapshotSeq,
        query: BoundedQuery, // kind, field projection, cursor, max_rows, max_bytes
    ) -> Result<PagedResult, StoreError>;

    // Submits typed mutations strictly scoped to a non-main branch OR observed plane on main.
    // Pre: actor Capability authorizes target (branch, plane, kind, fields).
    // Invariant: Enforces static type checks, FR-03 RI, and all active Constraint Primitives
    // deterministically inside ONE PostgreSQL transaction.
    // Cost: O(log N) per unique/range/CIDR/closure-DAG check; bounded walk fallback for dense DAGs.
    fn apply_mutations(
        &self,
        target: BranchId,
        expected_head: SnapshotId,  // "<branch_id>@<seq>"; ignored for disjoint observed writes
        idempotency_key: IdempotencyKey,
        batch: MutationBatch,       // plane-tagged ops + atomicity: StrictAtomic | PerPlanePartial
        provenance: ProvenanceInput,
    ) -> Result<CommitReceipt, MutationError>; // includes rejected_plane[] in PerPlanePartial mode

    // Pure dry-run + 3-way conflict + schema-delta validation. Zero writes to target branch.
    // Runs under SAVEPOINT rollback (semaphore-capped, statement_timeout = 500ms).
    fn validate_merge(
        &self,
        source: BranchId,
        target: BranchId,
        expected_bundle: SchemaBundleId,
    ) -> Result<MergePlan, MergeConflictReport>;

    // Atomic merge into target branch under global lock hierarchy.
    // Checks expected_schema_bundle_id + footprint-scoped intended conflicts (NOT raw
    // last_snapshot_seq), so disjoint observed writes never trigger STALE_SNAPSHOT.
    fn commit_merge(
        &self,
        source: BranchId,
        target: BranchId,
        expected_bundle: SchemaBundleId,
        idempotency_key: IdempotencyKey,
        provenance: ProvenanceInput,
    ) -> Result<CommitReceipt, MergeConflictReport>;

    // Re-targets open branch to target's schema bundle + snapshot via explicit patch/re-check.
    fn rebase_branch(
        &self,
        source: BranchId,
        target_snap: SnapshotId, // "<branch_id>@<seq>"
        target_bundle: SchemaBundleId,
    ) -> Result<BranchHandle, MergeConflictReport>;

    // Synthesizes inverse delta for a committed snapshot and merges via 3-way conflict check.
    // Pre: principal_type == "agent" is forbidden from force_pre_image resolution.
    fn revert_snapshot(
        &self,
        target: BranchId,
        revert_snap: SnapshotId,
        expected_bundle: SchemaBundleId,
        idempotency_key: IdempotencyKey,
        provenance: ProvenanceInput,
    ) -> Result<CommitReceipt, MergeConflictReport>;

    // Starts online TOCTOU-free dual-write backfill upgrade returning upgrade_id & class.
    fn register_schema_bundle(
        &self,
        pack_delta: CompiledSchemaDelta,
        migration_bundle: Option<MigrationBundleRef>,
    ) -> Result<SchemaUpgradeHandle, SchemaError>;

    // Per-branch cursor read (branch_id, after_snap_seq, after_event_idx) or main gapless outbox_seq.
    fn read_outbox(
        &self,
        branch: BranchId,
        after_cursor: OutboxCursor,
        limit: u32,
    ) -> Result<Vec<OutboxEvent>, StoreError>;
}

// Canonical MergeConflictReport (shared across RFC-01, RFC-02, RFC-03 — VETO-07)
pub struct MergeConflictReport {
    pub error_code: ErrorCode, // SCHEMA_INCOMPATIBLE | STALE_SNAPSHOT | CONSTRAINT_VIOLATION | REVERT_CONFLICT
    pub source_branch: BranchId,
    pub target_snapshot_id: SnapshotId, // "<branch_id>@<seq>"
    pub schema_delta: Option<SchemaDeltaSummary>, // { pack, from, to, classification }
    pub conflicts: Vec<ConflictEntry>,
}

pub enum ConflictEntry {
    ValueVsValue { entity_id: UuidV7, plane: Plane, field: String, base: Value, source: Value, target: Value },
    DeleteVsModify { entity_id: UuidV7, plane: Plane, deleted_by: Side, modified_fields: Vec<String> },
    DeleteVsReference { entity_id: UuidV7, relation_id: UuidV7, relation_kind: String, side: Side },
    SchemaViolation { entity_id: UuidV7, binding_id: u64, field_or_relation: String, code: ErrorCode, actual: Option<Value>, witness_path: Option<Vec<String>> },
}
```

### Key Interface Error Modes (Canonical)
- `FIELD_OWNER_VIOLATION`: Unauthorized plane write (or agent attempted direct `intended` write to `main`, `FR-15`).
- `STALE_SNAPSHOT`: `expected_head` mismatch on `intended`/schema footprint (never raised by disjoint `observed` churn on merge).
- `SCHEMA_INCOMPATIBLE`: Branch `pinned_schema_bundle_id != main.pinned_schema_bundle_id` with unresolved deltas, or pre-existing `main` rows failed upgrade validation.
- `CONSTRAINT_VIOLATION`: Deterministic index-backed rejection (`unique_scoped`, `range_non_overlap`, `prefix_cidr`, `dag_acyclic`) with machine-readable witness / `witness_path`.
- `CONSTRAINT_BUDGET_EXCEEDED`: `indexed_walk`, `closure` delta, branch delta edge count, or `reparent_children` cap hit (returns `recommended_action`).
- `REVERT_CONFLICT`: Subsequent overlapping mutation blocks single-operation revert.
- `CONTEXT_CHANGED` / `DUPLICATE_FAILED_STATE`: Delegated UI/agent guard errors sharing the unified error envelope.

---

## Consequences

### Positive
- **True Day-1 Simplicity:** Boots as one binary + one PostgreSQL 18+ process with zero external brokers, graph DBs, or workflow daemons.
- **Native Set-Math Enforcement:** Scoped uniqueness, numeric/temporal interval non-overlap, and CIDR prefix overlap/containment execute inside battle-tested B-tree and GiST/`inet_ops` indexes under real ACID transactions.
- **No Dual-Database Split-Brain:** State, constraint slots, Drift, Provenance Records, and Outbox Events commit in one atomic PostgreSQL transaction.
- **Independent Dual-Plane Evolution:** Separate physical `spec` and `observed` tables eliminate false merge conflicts and lock contention between discovery Reconcilers and operator Branches.

### Negative
- **Complex Internal Kernel Store:** Snapshot-interval `sys_range` overlay branching is *not* built into PostgreSQL; Marrow owns and must formally test the overlay logic, anti-join exclusion, GC watermarker, and 3-way conflict engine.
- **No Native Multi-Hop Graph Engine:** Arbitrary path-finding, centrality, and unbounded subgraph analytics are substantially slower than Neo4j.
- **Non-Trivial Schema-Bundle Lifecycle:** Avoiding lock storms requires managing `storage_epoch` tables and multiple coexisting `binding_id`s during Trace A upgrades.

### Neutral
- Operators running existing PostgreSQL backups, PITR, monitoring, and HA failover (Patroni/streaming replication) reuse existing tooling without learning a niche database engine.

### What This Makes Harder / Slower

1. **Commit Throughput Ceiling on `main`:** Because every commit to `main` serializes on the single `branches` row lock (`FOR UPDATE`) to assign gapless `snapshot_seq` IDs and validate 3-way deltas, peak single-node write commit rate is bounded (roughly hundreds to low thousands of *commits*/sec depending on fsync latency and slot-index count). High-churn Reconcilers *must* batch Observed Plane updates rather than issuing one commit per attribute change.
2. **GiST & Closure Non-HOT Write Amplification / Index Bloat (`VETO-03`):** Because `sys_range` sits inside exclusion GiST and `constraint_dag_closure` indexes, closing `sys_range` on `UPDATE` disables PostgreSQL HOT updates and emits **2x index writes** per range/CIDR/closure update. High-churn slot tables require `fillfactor = 80`, aggressive `gc_watermark` archiving, and scheduled `REINDEX CONCURRENTLY` when bloat exceeds 40%.
3. **History Retention vs. Branch Lifetime Tension (`VETO-11`):** Retaining closed `sys_range` rows in hot GiST indexes supports reproducible `base_snap` probes. Unpinning stale and weekend `PENDING_HUMAN_APPROVAL` branches at `hot_pin_ttl_seconds` (4h–6h) keeps hot GiST indexes healthy, at the cost of forcing `cold_rebase_required` re-validation before late approvals merge.
4. **Closure-Table Write Explosions & Global Scope Locks for DAGs:** In `closure` mode, adding one edge bridging two deep/wide subgraphs triggers $O(|Anc(u)| \cdot |Desc(v)|)$ row writes and can hit `max_closure_delta`. In both `closure` and `indexed_walk` modes, `pg_advisory_xact_lock` on `(branch_id, binding_id, scope_key)` serializes concurrent DAG edge mutations across that scope.
5. **Overlay Read Overhead on Long-Lived Branches:** Reads against an open Branch with a large delta set (`|\Delta_b|`) execute union + tombstone anti-join plans across `main@S_base` and `branch_deltas`, incurring higher planner/CPU latency than flat unbranched `SELECT`s—requiring periodic `rebase` when deltas grow large.
6. **Three-Way Schema Revalidation Cost on Merge:** Unlike Dolt's structural chunk diff, re-checking a large AI branch against a newly tightened `main` Schema Bundle requires re-evaluating every delta row (and potentially its neighboring slots/DAG subgraph) under the new `binding_id`s inside a savepoint transaction.
