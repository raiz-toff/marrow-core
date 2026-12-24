# ADR-0001: Kernel State, Branching & Commit Engine

## Title: Single-Store PostgreSQL 18+ with Snapshot-Interval Overlay Branching

## Status: Accepted

## Context & Problem Statement
- `THE SYSTEM SHALL` boot in base self-hosted mode as a single modular-monolith binary backed by at most one mandatory stateful backing store (`FR-05`, `QT-1`).
- `THE SYSTEM SHALL` compose battle-tested storage primitives without inventing a custom database engine or dual-writing two primary stores (`constitution.md` Principle 3).
- `WHEN` a Principal branches a `1,000,000`-Entity Snapshot, `THE SYSTEM SHALL` finish in $O(1)$ metadata time.
  Every commit gets a gapless per-branch `snapshot_id` (`<branch_id>@<seq>`) (`FR-01`, `QT-3`).
- `WHEN` merging into an advanced target Branch, `THE SYSTEM SHALL` detect conflicts atomically and prevent `FR-03` dangling references.
  Disjoint Observed Plane polling MUST NOT cause `STALE_SNAPSHOT` storms (`FR-02`, `FR-04`).

## Considered Alternatives
1. **PostgreSQL 18+ with Snapshot-Interval Overlay Branching (Selected):** `main` stores half-open `sys_range int8range` intervals (`[created_snap, superseded_snap)`).
   Non-`main` branches store delta/tombstone overlays pinned to `base_snapshot_seq`.
2. **Dolt / Doltgres (Prolly-Tree Content-Addressed SQL):** Native Git-style commits and structural chunk diffs, but lacks PostgreSQL `inet`/`cidr`, range types, GiST indexes, `btree_gist`, and `EXCLUDE USING gist`.
3. **Neo4j Property Graph + Property-Based Temporal Overlay:** Strong native multi-hop traversal, but lacks range types, `cidr`, exclusion constraints, and native multi-branch storage.
   Adds a JVM runtime and weak OSS Community Edition ceilings.
4. **XTDB 2.x (Bitemporal Columnar Log):** Native valid/system time travel and schema-on-read, but needs external Kafka plus object storage in distributed mode.
   Lacks forked writable branches and strict write-time exclusion constraints.

## Trade-off Matrix

| Alternative | Consistency | Query Latency | Schema Evolution Cost | Operational Complexity |
| :--- | :--- | :--- | :--- | :--- |
| **PostgreSQL 18+ Overlay** | Strict ACID; global lock hierarchy (`40P01`-free) | <2–5 ms indexed OLTP; slower on long-lived branch anti-joins | Low–Moderate (`storage_epoch` + `binding_id` slots) | **Low (1 binary + 1 PG process)** |
| **Dolt / Doltgres** | Strict ACID per branch | Moderate (chunk hashing overhead) | Low (chunked table diffs) | Low (1 Doltgres process) |
| **Neo4j + Overlay** | ACID single-node; weak multi-row exclusion | Fast traversals; poor range/CIDR checks | Low (schemaless — fails strictness) | Moderate (JVM + RAM) |
| **XTDB 2.x** | Serialized log ACID | Cache-dependent | Very Low (schema-on-read — fails strictness) | High (distributed log + object store) |

## Decision & Hard Boundaries
Adopt **PostgreSQL 18+ with Snapshot-Interval Overlay Branching** (`CREATE EXTENSION IF NOT EXISTS btree_gist;`).
- Track Split Watermarks (`last_snapshot_seq`, `last_intended_seq`, `last_observed_seq`, `pinned_schema_bundle_id`).
- Enforce global lock order: `branches FOR UPDATE` asc → `pg_advisory_xact_lock` asc → row locks asc.
- Use two-phase close-before-insert commits (atomic `E1 <-> E2` swaps), immutable-`first_override_seq` `branch_slot_overrides`, and 7-day `idempotency_keys`.
- Partition `outbox_events` with `outbox_seq` strictly on `main`.
- Set `hot_pin_ttl_seconds` (`4h` default, `6h` cap) so expired branches enter `cold_rebase_required`.

- **Strictly IN Core:** `KernelStore` seam + `PostgresKernelStore` adapter; `branches`, `snapshots`, `entity_index`, `relations`, `branch_tombstones`, `branch_slot_overrides`, `provenance_records`, `outbox_events`, `idempotency_keys`, GC watermarker.
- **Strictly OUT of Core:** Custom storage engines, dual-DB hybrids, external message brokers (`NG-6`), hardcoded domain tables (`NG-5`), telemetry (`NG-1`), and secrets/blobs (`NG-2`, `NG-4`).

## Consequences
- **Positive:** Single-process Day-1 footprint; native PostgreSQL ACID, PITR, HA tooling, and GiST/`inet_ops` indexes; zero split-brain between state, Drift, Provenance, and outbox.
- **Negative:** Marrow owns and must rigorously test `sys_range` overlay logic, anti-join planning, GC watermarking, and 3-way conflict resolution.
- **Neutral:** Read replicas and `OutboxSinkAdapter` sinks attach cleanly behind existing seams later.

### What This Makes Harder / Slower
- Serializing `main` commits on `branches(0) FOR UPDATE` caps single-node commit rate to hundreds–low thousands of commits/sec (Reconcilers must batch writes).
- Closing `sys_range` disables PostgreSQL HOT updates, producing `2x` index writes on range/CIDR/closure tables (`fillfactor = 80` + `REINDEX CONCURRENTLY` above `40%` bloat).
- Unpinning `PENDING_HUMAN_APPROVAL` branches after 4h–6h protects hot GiST indexes at the cost of forcing `cold_rebase_required` re-validation before late merges.
- Long-lived open branches with large deltas incur union + tombstone anti-join read overhead until rebased.
