# ADR-0002: Extensible Schema & Indexed Domain Constraint Engine

## Title: Typed Dual-Plane Storage with Compiled Constraint Slot Tables and Online Dual-Write Upgrades

## Status: Accepted

## Context & Problem Statement
- `WHEN` a Schema Pack registers or upgrades, `THE SYSTEM SHALL` validate Schema Kinds, Relation Kinds, ownership, and Constraint bindings statically.
  Untyped EAV tables or catch-all JSONB blobs MUST NOT replace typed fields (`FR-06`).
- `WHERE` a Schema Pack binds uniqueness, ranges, CIDR containment, or DAG acyclicity, `THE SYSTEM SHALL` enforce it with sub-linear indexed lookups up to `1,000,000` Entities.
  Core contains zero DCIM/IPAM keywords and zero O(N) plugin callbacks (`FR-07`, `FR-09`, `QT-2`).
- `WHEN` a Schema Pack upgrades on `main` during open Branches (`Trace A`), `THE SYSTEM SHALL` prevent TOCTOU misses and `ACCESS EXCLUSIVE` lock storms.
  It rejects unmigrated violations and never coerces data silently (`FR-08`, `CONV-05`).

## Considered Alternatives
1. **Typed Per-`(kind_id, storage_epoch)` Tables + Compiled Constraint Slot Tables (Selected):** Dual physical tables (`..._spec` / `..._obs`) per `(kind_id, storage_epoch)`.
   Adds 4 immutable `binding_id` slot tables (`unique`, `int4/int8/tstzrange`, `cidr`, `dag_edges` using pure `indexed_walk`).
2. **Untyped EAV / Catch-All JSONB Bag:** Flexible ingestion, but destroys typed constraints, creates severe planner mis-estimates, prevents native exclusion indexes, and reproduces the CMDB Inner-Platform anti-pattern.
3. **Per-Branch Physical Schema Tables + Runtime Plugin Callback Scans:** Isolated DDL, but explodes `pg_class` catalogs under agent branches.
   Forces O(N) plugin full-table scans on writes.

## Trade-off Matrix

| Alternative | Consistency | Query Latency | Schema Evolution Cost | Operational Complexity |
| :--- | :--- | :--- | :--- | :--- |
| **Typed Epoch + Slot Tables** | Deterministic ACID (`EXCLUDE` + B-tree + advisory locks) | $O(\log N)$ unique/range/CIDR; `0.048 ms` `Index Only Scan` DAG walk (10k nodes) | Low–Moderate (5-step dual-write backfill, 0 ms cutover) | Moderate (slot tables + GC) |
| **EAV / JSONB Bag** | Weak (app-level only; TOCTOU-prone) | Poor (GIN bloat, join explosions) | Trivial at write; catastrophic at read/upgrade | Low at Day 1; unmaintainable long-term |
| **Per-Branch Tables + Plugin Scans** | Weak across concurrent branches | $O(N)$ per write (unusable at 100k+) | High (`pg_class` lock storms) | High |

## Decision & Hard Boundaries
Adopt **Typed Per-`(kind_id, storage_epoch)` Dual-Plane Tables + Compiled Constraint Slot Tables**:
- **`unique_tuple`:** Collision-proof length-prefixed `key_canonical` (`<= 1024B`) + `key_hash` + explicit `null_semantics` in partial B-tree `UNIQUE`.
- **`range_non_overlap`:** Typed `int4range`/`int8range`/`tstzrange` (`btree_gist` extension) with `CHECK (NOT isempty)` and `EXCLUDE USING gist (... WITH &&, sys_range WITH &&)` on **both** `main` and `branch_id > 0` partial exclusions, two-phase close-before-insert commits, and immutable-`first_override_seq` `branch_slot_overrides`.
- **`prefix_containment_or_disjoint`:** Use core built-in `pg_catalog.inet_ops` GiST.
  Ban deprecated `btree_gist` `gist_inet_ops`/`gist_cidr_ops` due to silent missed-row defects and PG 19+ upgrade blockers.
  Modes: `disjoint_flat | hierarchy_disjoint_peers | hierarchy_allow_overlap` with materialized `prefix_role` and laminar trie checks (**no `parent_entity_id`, zero reparenting writes**).
- **`dag_acyclic`:** Use pure **`indexed_walk`** over `constraint_dag_edges` with partial live indexes (`idx_dag_edges_live`, `idx_dag_edges_live_dst`) and `WITH RECURSIVE ... UNION` (`LIMIT 10001` → `CONSTRAINT_BUDGET_EXCEEDED`).
  **`constraint_dag_closure` was eliminated** after PG 18.7 benchmarks hit `785.4x` bloat, `27.2x` slower writes (`367.6s` vs `13.5s`), and `2^depth` `bigint` overflow.
  Pure `indexed_walk` resolved a 50-layer diamond (`2^50` paths) in `0.527 ms` visiting `151` nodes.
- **Branch Entity Creation Guard (`entity_index`):** Creating an Entity on Branch `B` MUST check `entity_index@S_base`.
  Reject reusing an `entity_id` already live on `main@S_base`; route edits through `branch_slot_overrides`.
- **`paired` Field Rule:** Tightening constraints enforce strictly on `intended` by default (`observed_constraint: "warn_and_drift"`).
- **Trace A Online Upgrade & `CONV-05`:** Use 3-tier DDL classification.
  Tier 0 uses zero DDL for constraint, enum, or `intended` tightening (never PG `CREATE TYPE ... AS ENUM`).
  Tier 1 uses metadata-only `ADD COLUMN` (`lock_timeout = '2s'`); Tier 2 bumps `storage_epoch` only for incompatible type changes.
  Keep prepared statements pool-safe (no `SELECT *`, `ddl_epoch` + `DEALLOCATE ALL`, single `SQLSTATE 0A000` retry).
  Use 5-step dual-write backfill (`<= 500` rows/batch), zero-violation gate, and `0 ms` cutover.
  **`clamp_range` and `set_default_if_null` run only in signed `migration.yaml` bundles with dry-run preview—never silently.**

- **Strictly IN Core:** Static Schema Pack compiler, delta classifier (`additive_compatible`, `tightening_narrowing`, `breaking_incompatible`), 4 Constraint Slot Tables, `schema_upgrades` / `upgrade_violations` tables.
- **Strictly OUT of Core:** DCIM/IPAM/BGP/K8s/cloud business models, arbitrary SQL DDL inside Schema Packs, silent coercion on upgrade, arbitrary CEL inside write-time GiST predicates.

## Consequences
- **Positive:** Expresses rack-unit collision, IPAM prefix hierarchy, and service dependency DAGs strictly in Schema Packs with index-backed ACID invariants and zero lock storms.
- **Negative:** Adds slot-table maintenance, `storage_epoch` lifecycle code, and dual-write I/O during online schema migrations.
- **Neutral:** New algebraic Constraint Primitives can be added in future kernel majors without altering existing Schema Packs.

### What This Makes Harder / Slower
- Dense DAG edge mutations serialize on scoped `pg_advisory_xact_lock` and reject traversals visiting `> 10,000` reachable vertices (`CONSTRAINT_BUDGET_EXCEEDED`).
- Online upgrades temporarily double write I/O for affected kinds during the dual-write backfill window.
- Range/CIDR slot updates incur `2x` non-HOT GiST index writes.
