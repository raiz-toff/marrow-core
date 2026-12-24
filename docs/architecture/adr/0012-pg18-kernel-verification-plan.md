# ADR-0012: Minimal Executable PostgreSQL 18 Kernel Verification Plan

## Title: Pre-Wave-2 PostgreSQL 18 Kernel Spike & Invariant Verification Suites

## Status: Accepted — Passed on PostgreSQL 18.7 (2026-12-23)

## Context & Problem Statement
- `BEFORE` authoring `ADR-0006`–`ADR-0011`, `THE SYSTEM SHALL` verify Wave 1's PostgreSQL 18 storage assumptions against a live instance (`data-model.md`, `ADR-0001`, `ADR-0002`).
- `IF` any DDL, opclass, lock rule, or pool assumption fails under load, `THEN THE SYSTEM SHALL` fix it before authoring higher-level ADRs.

## Considered Alternatives
1. **Six Targeted PostgreSQL 18 Spike Suites Ahead of Wave 2 (Selected):** Fast, disposable SQL and multi-worker harness.
   Tests only the 6 high-risk kernel invariants (zero AuthN/UI/MCP scaffolding).
2. **Finish All Wave 2 Prose ADRs First:** Defers real PG 18 validation until after hundreds of lines of downstream specs lock onto unverified DDL assumptions.
3. **Full Jepsen / Distributed Chaos Cluster Harness Day 1:** Excessive overhead before single-node PG 18 `EXCLUDE`, `pg_catalog.inet_ops`, and `0A000` behaviors are even verified.

## Trade-off Matrix

| Alternative | Risk Reduction Speed | Query / DDL Fidelity | Maintenance Cost | Operational Complexity |
| :--- | :--- | :--- | :--- | :--- |
| **Minimal PG 18 Spike (6 Suites)** | **Immediate (days)** | **High (real PG 18 planner & locks)** | Low (disposable harness) | **Low (1 PG 18 container)** |
| **Prose ADRs First** | Slow (late discovery) | None (paper-only) | High (rework cascade) | Low initially |
| **Full Jepsen Cluster Day 1** | Slow (harness bloat) | High | High | High |

## Decision & Hard Boundaries
Gate Wave 2 (`ADR-0006`–`ADR-0011`) on passing all 6 executable PostgreSQL 18 suites below inside a single throwaway PostgreSQL 18 instance (`CREATE EXTENSION IF NOT EXISTS btree_gist;`).

- **Strictly IN Core (of this Verification Spike):** Disposable DDL from `data-model.md`, SQL assertions, `EXPLAIN (ANALYZE, BUFFERS)` plan checks, `pg_opclass` catalog assertions, and a lightweight 32-worker concurrency driver.
- **Strictly OUT of Core:** AuthN/OIDC/PASETO, OpenTelemetry dashboards, React/UI browser tests, MCP server handlers, production migrations, or application packages.

---

## Core Prerequisite DDL Verification

```sql
-- Must succeed cleanly on stock PostgreSQL 18 with zero custom extensions
CREATE EXTENSION IF NOT EXISTS btree_gist;

-- Confirm core built-in GiST inet_ops exists and NEVER rely on deprecated btree_gist opclasses
SELECT n.nspname, o.opcname, am.amname
FROM pg_opclass o
JOIN pg_namespace n ON n.oid = o.opcnamespace
JOIN pg_am am ON am.oid = o.opcmethod
WHERE o.opcname IN ('inet_ops', 'gist_inet_ops', 'gist_cidr_ops')
  AND am.amname = 'gist';
-- Expected: pg_catalog.inet_ops present. All Marrow indexes MUST bind pg_catalog.inet_ops.
```

> **Zero-Sycophancy PG 18 Warning (`inet_ops` vs. `gist_inet_ops`):** `btree_gist`'s `gist_inet_ops` and `gist_cidr_ops` are **deprecated** in PostgreSQL 17/18.
> They carry a silent missed-row defect and trigger a PG 19+ `pg_upgrade` blocker (`check_for_gist_inet_ops`).
> Use built-in `pg_catalog.inet_ops` exclusively (`val_cidr pg_catalog.inet_ops`).

---

## The Six Executable Verification Suites

### Suite 1 — GiST `EXCLUDE` + `branch_slot_overrides` Multi-Commit & Atomic Swaps
**Target Tables:** `branches`, `branch_slot_overrides` (`first_override_seq` immutable), `constraint_int4range_slots` (`excl_int4range_main` + `excl_int4range_branch`, both containing `sys_range WITH &&`).

**Exact Test Sequence:**
1. Seed `main` (`0@0`) with `100,000` non-overlapping `int4range` rows across 2,000 `scope_key`s (including `E1 = [1, 5)`, `E2 = [5, 9)`).
2. Open Branch `B` (`branch_id = 42`, `base_snapshot_seq = 0`).
3. **`B@1` (Shadowed Edit):** Two-phase close (none on `B`) + upsert `branch_slot_overrides(42, b1, E1, first_override_seq=1, 'modified')` + insert `(42, b1, s, E1, [1, 6), [1, ∞))`.
   - Assert: `E1` succeeds (does NOT collide with `main`'s `[1, 5)`).
   - Assert: `E2` overlap `[5, 9)` IS caught by the cross-overlay GiST probe against uncopied `main@0`. Roll back failed sub-step.
4. **`B@2` (`first_override_seq` Revert Invariant):** Revert `E1` to `main@0` value `[1, 5)` by closing `B@1` to `[1, 2)` and inserting `[2, ∞)`.
   Upsert `branch_slot_overrides` keeping **`first_override_seq = 1`**.
   - Assert: `first_override_seq` stays `1`; `B@1` returns only `B@1`'s value (zero double-counting); `B@2` returns `[1, 5)`; `B@0` returns `main@0`'s `[1, 5)`.
5. **`B@3`–`B@5` (Multi-Commit, Delete + Reclaim, Atomic `E3 <-> E2` Swap & `entity_index` Guard):** Verify `B@3` has zero self-collision.
   In `B@4`, delete and reclaim with new `E3`.
   Assert `entity_index@S_base` rejects reusing an existing `main@0` `entity_id` without `branch_slot_overrides`.
   In `B@5`, verify atomic swap via Phase A → Phase B.
6. **Plan Check:** Run `EXPLAIN (ANALYZE, BUFFERS)` on the cross-overlay probe at `100,000` rows.
   - Pass Criteria: Uses `Index Scan using excl_int4range_main` (zero `Seq Scan`); probe p95 `< 2 ms`. *(Verified: `0.022 ms` exec, `6` hits / `0` reads, p50 `0.176 ms`, p95 `0.340 ms`.)*

### Suite 2 — Laminar CIDR Trie & `pg_catalog.inet_ops` Catalog Gate
**Target Table:** `constraint_cidr_slots` (zero `parent_entity_id` column, core `val_cidr pg_catalog.inet_ops` GiST index).

**Exact Test Sequence:**
1. Insert root container `10.0.0.0/8` plus `10,000` disjoint `/24` leaf prefixes in `main@0`.
2. **Zero-Reparent Intermediate Insert:** Insert container `10.1.0.0/16`.
   - Assert: **1 row inserted, 0 existing leaf rows updated or closed.**
   - Assert: `ORDER BY masklen(val_cidr) DESC LIMIT 1` covering-container lookup for `10.1.42.0/24` resolves to `10.1.0.0/16` in $O(\log N)$.
3. **Orphan-Delete Rejection:** Attempt deleting root `10.0.0.0/8` while `10.1.0.0/16` and `/24` children exist.
   - Assert: rejected deterministically with child witness ID.
4. **Leaf-vs-Container & Duplicate Rejection:** Attempt inserting `10.1.42.0/25` as leaf under leaf `10.1.42.0/24`, and duplicate `10.1.42.0/24`.
   - Assert: both rejected in both `main` and Branch `B`.
5. **Catalog Safety Gate:**
   ```sql
   SELECT i.relname, o.opcname
   FROM pg_index ind
   JOIN pg_class i ON i.oid = ind.indexrelid
   JOIN pg_opclass o ON o.oid = ANY(ind.indclass)
   WHERE o.opcname IN ('gist_inet_ops', 'gist_cidr_ops');
   -- Pass Criteria: 0 rows returned!
   ```
6. **Plan Check:** `EXPLAIN (ANALYZE, BUFFERS)` confirms `Index Scan using idx_cidr_slots_gist` (zero `Seq Scan`).

### Suite 3 — `storage_epoch` Churn, `ADD COLUMN` & `SQLSTATE 0A000` Pool Safety
**Setup:** 16 concurrent pooled worker connections executing prepared statements against `kind_endpoint_e1_spec` (explicit column lists, zero `SELECT *`, `ddl_epoch` cache tracking).

**Exact Test Sequence:**
1. While workers read/write continuously, run `ALTER TABLE kind_endpoint_e1_spec ADD COLUMN note text;` under `SET LOCAL lock_timeout = '2s'`.
2. Run a simulated `storage_epoch` transition (`e1 -> e2`) via the 5-step dual-write backfill hook + `branches(0) FOR UPDATE` cutover.
3. Verify `ddl_epoch` bump triggers `DEALLOCATE ALL` on checkout and single retry absorbs any in-flight `0A000`.
   - **Pass Criteria:** `0` escaped `SQLSTATE 0A000` errors to callers; `0` dropped writes; cutover lock hold `< 10 ms`.

### Suite 4 — End-to-End Traces A & B Under Concurrency
1. **Trace A (TOCTOU Backfill Test):** Open `b/agent-42` at `0@0` staging missing `mtu`, `intended.mtu = 9216`, and cyclic `uplink`.
   During online backfill (`cutover_start_snap = 0`), inject a live write committing `intended.mtu = 9500` on `main`.
   - Pass Criteria: Dual-write hook logs the write in `upgrade_violations` and blocks cutover (zero invalid rows on `main@1`).
     Then `b/agent-42` receives `SCHEMA_INCOMPATIBLE` with delta AST and `cycle_witness_path`, repairs, rebases, and merges into `0@2`.
2. **Trace B (Both Lock Orders):** Merge `b/maint-9` (`intended.mtu = 9000`, `admin_state = "maintenance"`) concurrently with `reconciler-lldp` (`per_plane_partial`).
   `reconciler-lldp` writes valid `observed.*` fields plus unauthorized `intended.admin_state = "active"`.
   Force Lock Order 1 (`b/maint-9` first) and Lock Order 2 (`reconciler-lldp` first).
   - Pass Criteria: Both lock orders produce identical state and open `drift_records` row (`drf_<uuidv7>`, `intended_value = 9000`, `observed_value = 1500`).
     `207` rejects only `intended.admin_state` (`FIELD_OWNER_VIOLATION`, `retryable: false`).
     Duplicate `idempotency_key` returns cached `207` with zero extra writes; `observed`-only commits never bump `last_intended_seq`.

### Suite 5 — Deadlock Freedom (`40P01`) & Pure `indexed_walk` DAG Acyclicity
**Setup:** `constraint_dag_edges` only (**`constraint_dag_closure` removed** after initial spike hit `785.4x` bloat, `367.6s` runtime, and `2^depth` `bigint` overflow). Uses partial live indexes (`idx_dag_edges_live`, `idx_dag_edges_live_dst`) and `WITH RECURSIVE ... UNION` (`LIMIT 10001`).
- **5A (32-Worker Stress):** 32 workers run `9,984` mixed inserts/deletes using global lock order (`branches FOR UPDATE` asc → `pg_advisory_xact_lock` asc).
  *(Verified: **`13.53s`** vs `367.63s` closure — **27.2x faster**, **`0` `40P01` deadlocks**, **`0` cycles**, **`0` closure rows**.)*
- **5B (50-Layer Diamond DAG — $2^{50}$ paths):** Assert cycle detection completes without `bigint` overflow. *(Verified: **`0.527 ms`**, `151` vertices visited, `bigint_overflow = false`.)*
- **5C (10,000-Node / 18,500-Edge DAG + Overlay):** Verify additive-only and tombstoned-edge branch overlays plus `EXPLAIN (ANALYZE, BUFFERS)`. *(Verified: **`Index Only Scan(idx_dag_edges_live)`**, **`0.048 ms` exec**, `97` hits / `0` reads, p50 `0.228 ms`, p95 `0.488 ms`.)*

### Suite 6 — Partitioned `outbox_events` DDL & Hot-Pin `gc_watermark` Release
1. Execute `outbox_events` partitioned DDL (`PRIMARY KEY (partition_date, branch_id, snapshot_seq, event_idx)`) with 3 daily partitions.
2. Run concurrent commits on `main` (`0`) and 8 open branches (`> 0`).
   - Pass Criteria: Gapless `outbox_seq` strictly on `branch_id = 0`; zero cross-branch blocking; detaching oldest partition succeeds with zero `DELETE` bloat.
3. Advance `hot_pin_expires_at` past `now()` on a `PENDING_HUMAN_APPROVAL` branch holding `base_snapshot_seq = 0`.
   - Pass Criteria: GC transitions `pin_state` to `'cold_rebase_required'`, advancing `gc_watermark` past `0` while keeping branch delta rows intact.

---

### Verified Run Summary (`PostgreSQL 18.7`, 2026-12-23)
All 6 suites **PASSED** (`spike/pg-kernel-verify/results.json`). Real execution uncovered and closed 5 defects:
1. Multiplicative `P(a,u) * P(v,d)` requirement for `path_count` (naive `+1/-1` admitted an 8-hop cycle).
2. `785.4x` historical closure bloat + `2^depth` `bigint` overflow → eliminated by dropping `constraint_dag_closure` in favor of pure `indexed_walk` (`367.6s → 13.5s`, `0` closure rows).
3. Missing partial live-row indexes (`idx_dag_edges_live`, `idx_dag_edges_live_dst`).
4. `entity_index@S_base` uniqueness guard preventing branch creation from shadowing an existing `main` `entity_id` without `branch_slot_overrides`.
5. `CHECK (branch_id = 0 OR pin_state <> 'pinned' OR hot_pin_expires_at IS NOT NULL)` preventing unexpiring branches from pinning `gc_watermark` forever.

## Consequences
- **Positive:** Eliminates the highest-severity storage unknowns against real PostgreSQL 18 before spending effort on Wave 2 ADRs.
- **Negative:** Delays authoring `ADR-0006`–`ADR-0011` until Suites 1–6 pass.
- **Neutral:** Disposable spike scripts live outside core production packages.

### What This Makes Harder / Slower
- Requires provisioning a local PostgreSQL 18 instance and seeding 100k+ synthetic range/CIDR rows (minutes of setup) before resuming Wave 2 documentation.
- Failing any `EXPLAIN (ANALYZE, BUFFERS)` plan check (such as `Seq Scan` over `excl_int4range_main` or `idx_cidr_slots_gist`) blocks Wave 2.
  Tune `random_page_cost`, statistics targets, or index column ordering first.
