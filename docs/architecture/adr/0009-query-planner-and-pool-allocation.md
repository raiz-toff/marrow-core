# ADR-0009: Query Planner, Cost Guards, and Concurrent Pool Allocation

## Title: Bounded Overlay Plans and Lazy-Evicted `pool_leases` for `pool.allocate_next`

## Status: Accepted

## Context & Problem Statement
- `WHEN` a caller queries `(Main@S_base \ Overrides_B) ∪ Δ_B`, `THE SYSTEM SHALL` return keyset-paginated pages within strict row, byte, and timeout limits.
- `WHEN` parallel Branches call `pool.allocate_next` on one pool, `THE SYSTEM SHALL` avoid merge collisions without locking `main`.
- `IF` a direct `main` merge claims a soft-leased range first, `THEN THE SYSTEM SHALL` return a deterministic preemption error (`LEASE_PREEMPTED`).

## Considered Alternatives
1. **Naive Lowest-Free Scan:** Both open Branches pick the exact same lowest free `/30`. Every concurrent merge collides deterministically.
2. **Hash-Strided Candidate Pick:** Reduces collisions on sparse pools. Still collides on tight pools and fragments CIDR supernets badly.
3. **Soft TTL-Bounded `pool_leases` with Inline Eviction (Selected):** Records short-lived Branch leases under `pg_advisory_xact_lock`, skips leased candidates during allocation, and evicts expired leases inline.

## Trade-off Matrix

| Alternative | Collision Rate | Fragmentation | Background Jobs | Merge Safety |
| :--- | :--- | :--- | :--- | :--- |
| **Soft `pool_leases` + Inline Eviction** | Near zero | Minimal (lowest-free) | None (lazy eviction) | Hard (`LEASE_PREEMPTED` check) |
| **Naive Lowest-Free** | 100% on parallel calls | Minimal | None | Fails every merge |
| **Hash-Strided Pick** | Moderate on tight pools | High | None | Collides late |

## Decision & Hard Boundaries
- **Keyset Cursor Security:** Sign opaque cursors with HMAC-SHA256 (`{ snapshot_id, query_digest, last_sort_key, kid }`). Rotate signing keys with a `24h` overlap. Reject tampered tokens with `CURSOR_INVALID`.
- **Overlay Query Plans:** Reject `OFFSET` pagination above `0`. Force explicit column lists (`data-model.md` §2.4). Apply `SET LOCAL statement_timeout = '500ms'` on interactive reads (`2s` for export streams).
- **Bounded Scans:** Reject unindexed filters unless `allow_bounded_scan: true`. Return `truncated: true`, `max_scan_rows`, and a resume cursor even at `0` matches.
- **Soft `pool_leases` Contract (`pool.allocate_next`):**
  1. Acquire `pg_advisory_xact_lock` on `(pool_binding_id, pool_scope_key)`.
  2. **Lazy Inline Eviction:** Delete rows where `expires_at <= now()` inside the same transaction. Zero background timer is required.
  3. Find the lowest free CIDR prefix (`cidr_ops` gap scan) or integer range (`int4range`/`int8range` gap scan) excluding `main@S_base`, live Branch slots, and active `pool_leases`.
  4. Insert a `pool_leases` row bound to `branch_id` with `expires_at = LEAST(now() + interval '4 hours', branches.hot_pin_expires_at)`.
  5. Stage the allocated Entity Mutation on the caller's Branch.
- **Merge & Preemption:** Merging converts the lease into a real Constraint slot and deletes the lease atomically. Aborting releases it immediately.
  Direct `main` merges ignore soft leases and win atomically. When the leased Branch later merges, it receives `LEASE_PREEMPTED` with `{ preempting_snapshot_id, allocated_entity_id }`.

- **Strictly IN Core:** Keyset query builder, HMAC cursor signer, `allow_bounded_scan` guard, `pool_leases` DDL, and `pool.allocate_next` helper.
- **Strictly OUT of Core:** Arbitrary raw SQL endpoints, full-text search engines, vector similarity indexes (`RES-05`), and hard global IP reservation locks blocking `main`.

## Consequences
- **Positive:** Concurrent agent and operator Branches receive distinct `/30` prefixes and VLAN ranges without waiting for merges.
- **Positive:** Inline eviction removes one background worker dependency.
- **Negative:** A direct `main` merge can preempt an unmerged Branch lease.
- **Neutral:** Aborted Branches free pool space automatically after `hot_pin_expires_at`.

### What This Makes Harder / Slower
- `pool.allocate_next` serializes concurrent allocations inside one pool on `pg_advisory_xact_lock`.
- Callers must retry `pool.allocate_next` once when a direct `main` merge triggers `LEASE_PREEMPTED`.
- Banning deep `OFFSET` pagination prevents arbitrary "jump to page 400" UI buttons.
