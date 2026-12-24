# ADR-0007: Storage Lifecycle, Bounded GC, and Crash-Consistent Recovery

## Title: Bounded History Compaction, Bloat Thresholds, and PITR Verification

## Status: Accepted *(Merges planned `ADR-0007` and `ADR-0008`)*

## Context & Problem Statement
- `WHILE` Marrow stores closed `sys_range` intervals, outbox partitions, and `idempotency_keys`, `THE SYSTEM SHALL` bound disk growth without starving OLTP writers.
- `WHEN` a PostgreSQL 18 crash or point-in-time restore occurs, `THE SYSTEM SHALL` keep `ddl_epoch`, `outbox_seq`, and `idempotency_keys` consistent with committed Snapshots.
- `IF` a point-in-time restore rewinds `main` past a consumer cursor, `THEN THE SYSTEM SHALL` force full Snapshot resync instead of silently skipping deltas.
- *(Baseline `gc_watermark`, `hot_pin_ttl`, and partition detach rules live in [data-model.md](../data-model.md) §5 and passed `ADR-0012` Suite 6.)*

## Considered Alternatives
1. **Unbounded Live History:** Never purges closed `sys_range` rows. Eventually exhausts disk and degrades GiST index latency.
2. **Manual Vacuum and Full Dumps:** Simple Day 1. Leaves `40%+` GiST bloat unchecked and lacks fast point-in-time recovery.
3. **Bounded Batch GC, Bloat Thresholds, and PITR Drills (Selected):** Enforces small delete batches, automated `REINDEX CONCURRENTLY` triggers, and restore-epoch fencing.

## Trade-off Matrix

| Alternative | Write Impact | Index Health | Recovery Fidelity | Ops Complexity |
| :--- | :--- | :--- | :--- | :--- |
| **Bounded GC + Bloat Trigger + PITR** | Low (capped batches) | High (`<= 40%` bloat) | Exact tx boundary | Low (1 database) |
| **Unbounded History** | High over time | Degrades monotonically | Exact | Low initially |
| **Manual Maintenance** | Spiky (large deletes) | Unpredictable | Coarse dump window | High manual burden |

## Decision & Hard Boundaries
- **Bounded GC Batches:** Delete expired `idempotency_keys` and archived `sys_range` rows in batches of `<= 5,000` rows. Sleep `50 ms` between batches. Set `lock_timeout = '500ms'`.
- **GiST Bloat Trigger:** Measure GiST and B-tree slot bloat daily using `pgstatindex` or `pgstattuple_approx`. Schedule `REINDEX INDEX CONCURRENTLY` when estimated bloat exceeds `40%`.
- **Single-Transaction Crash Consistency:** Commit entity rows, Constraint slots, `drift_records`, `provenance_records`, `idempotency_keys`, and `outbox_events` in one PostgreSQL transaction. Never split writes across stores.
- **`ddl_epoch` Recovery:** Persist `ddl_epoch` inside a single-row `kernel_meta` table (not memory-only). On startup or PITR, load `ddl_epoch` before opening the `pgxpool` listener.
- **Restore Epoch Fencing:** Store `restore_epoch uuid` in `kernel_meta`. Rotate `restore_epoch` after every PITR. Embed `restore_epoch` in outbox cursors; mismatches return `CURSOR_EXPIRED` immediately.
- **Verification Drill:** Require an automated monthly restore drill booting a scratch PostgreSQL 18 container to verify `snapshots`, `outbox_seq` continuity, and `idempotency_keys` integrity.

- **Strictly IN Core:** Bounded GC loop inside monolith, `kernel_meta (ddl_epoch, restore_epoch)`, cursor epoch checks, and bloat metrics endpoint.
- **Strictly OUT of Core:** Generic PostgreSQL backup tutorials, external backup daemons, multi-region active-active replication, and cold object-store servers.

## Consequences
- **Positive:** Single-store ACID keeps Snapshots, `outbox_seq`, and `idempotency_keys` aligned across crashes.
- **Positive:** `restore_epoch` prevents silent event loss after a database rewind.
- **Negative:** Reconcilers must handle `CURSOR_EXPIRED` with full Snapshot resync after any PITR event.
- **Neutral:** Operators run standard PostgreSQL WAL archiving outside the Marrow binary.

### What This Makes Harder / Slower
- `REINDEX INDEX CONCURRENTLY` consumes extra disk equal to the target index size plus temporary I/O bandwidth.
- Bounding GC batches to `5,000` rows delays reclaiming disk space after a sudden mass deletion burst.
- Rotating `restore_epoch` forces every downstream consumer to perform one full Snapshot resync post-restore.
