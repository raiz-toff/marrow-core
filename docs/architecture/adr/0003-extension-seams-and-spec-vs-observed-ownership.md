# ADR-0003: Extension Seams, Field Ownership & Spec-vs-Observed Protocol

## Title: Two-Tier Extension Seam (Tier 0 + Unified CEL + External Reconcilers) with Deferred Wasm and Synchronous Drift

## Status: Accepted

## Context & Problem Statement
- `THE SYSTEM SHALL` allow third-party Schema Packs, pure deterministic validators, and external I/O-bound Reconcilers to attach without forking kernel code (`FR-10`).
- `THE SYSTEM SHALL` enforce Field Owner tags and evaluate Capability `entity_filter` predicates inside the commit lock.
  It emits synchronous Drift without wall-clock `min_dwell_ms` timers and delivers ordered events without external brokers (`FR-12`, `FR-13`, `FR-14`, `NG-6`).
- `IF` a custom validator runs inside the kernel host process, `THEN THE SYSTEM SHALL` execute it with zero ambient authority and bounded CPU/memory limits (`FR-11`).

## Considered Alternatives
1. **Tier 0 + Unified Embedded CEL (Tier 1a) + External Reconcilers (Tier 2), Wasm Deferred (Selected):** Zero Turing-complete VM/JIT in v1.
   Uses gRPC/HTTP2 Snapshot & Dual-Plane API plus outbox polling (`LISTEN/NOTIFY` wakeup and `250 ms` jittered poll).
2. **Embedded Wasm Component Model / WIT in v1:** Strong sandbox, but contradicts the no-VM/JIT security posture (`VETO-10`).
   Pulls in Wasmtime/Wazero CVE surface and `componentize-py` (5–15 MB) or TinyGo friction before CEL hits real gaps.
3. **In-Process Dynamic Libraries / Resident `go-plugin` Subprocess Supervisor:** Native ecosystem ergonomics, but `dlopen` has zero isolation and resident subprocess supervision bloats monolith crash/security handling.
4. **Mandatory External Broker (Kafka / Debezium CDC):** Scales event fan-out at high volume, but violates Day-1 Operational Ceiling (`FR-05`, `NG-6`) and introduces PG logical-replication-slot WAL-pinning risk.

## Trade-off Matrix

| Alternative | Consistency | Query Latency | Schema Evolution Cost | Operational Complexity |
| :--- | :--- | :--- | :--- | :--- |
| **CEL + External Reconcilers + Outbox** | Atomic outbox + lock-time ownership check | Low (compiled CEL AST; `250 ms` max event poll fallback) | Low (manifest + Migration Bundle) | **Low (zero broker, zero VM/JIT)** |
| **Embedded Wasm in v1** | Atomic (pure guest) | Low (in-process) | Moderate (WIT versioning) | High (runtime, fuel/epoch, multi-lang SDKs) |
| **Resident Subprocess / `dlopen`** | Poor (crash/side-effect risk) | Variable (IPC or direct) | High (ABI coupling) | High (supervisor / memory safety) |
| **Kafka / Debezium CDC** | Eventual (dual-pipeline skew) | Low streaming latency | Moderate | High (multi-daemon tax) |

## Decision & Hard Boundaries
Adopt **Tier 0 + Tier 1a (Unified Embedded CEL) + Tier 2 (Out-of-Process External Reconcilers)** with narrow `ValidatorSeam` / `TransformSeam` reserved for post-v1 Wasm (`DEFER-01`):
- **Shared CEL Engine:** Identical AST estimator with `max_cost_units <= 10000` and bounded helpers (`ref <= 8`, `incoming`/`outgoing <= 500`, `sum <= 500`).
  Declares mandatory `reverse_dependencies[]` invalidation (`max_affected_rows: 256`), shared between Schema Pack and AI policy gates.
- **Trace B Ownership & `207 Partial Accepted`:** Sparse fixed-width `managed_fields` tuple table (zero `etcd`-style JSON bloat).
  `per_plane_partial` (`207`) splits strictly on authorization rejection (`FIELD_OWNER_VIOLATION`, `retryable: false`).
  Any schema or constraint error rolls back the entire accepted plane atomically.
- **Synchronous Drift:** Kernel records `drift_records` (`drf_<uuidv7>`, `branch_id`, flat `intended_value`/`observed_value`) synchronously inside the committing transaction with `first_diverged_at`. **Zero `min_dwell_ms` in kernel**; `alert_policy_hint.debounce_ms` passes verbatim to external alerting consumers.
- **Outbox & Idempotency:** PG 18-valid partitioned `outbox_events` (`14-day` retention) + `idempotency_keys` (`7-day` TTL, `<= 16 KiB` receipt, `409 IDEMPOTENCY_KEY_REUSED` on digest mismatch).

- **Strictly IN Core:** Schema Pack & Migration Bundle Ed25519 verification, unified CEL evaluator, `OwnershipGate`, `managed_fields`, synchronous `drift_records`, `outbox_events`, `idempotency_keys`, Capability verifier, reserved `ValidatorSeam` / `TransformSeam` / `OutboxSinkAdapter`.
- **Strictly OUT of Core:** Embedded Wasm/JS/Python VMs in v1, `go-plugin` supervisors, `dlopen`, SNMP/SSH/NETCONF/REST pollers, alerting debounce timers, workflow/CI engines (`NG-3`), mandatory external brokers (`NG-6`).

## Consequences
- **Positive:** One security posture across backend and AI runtime (zero in-kernel VM/JIT); zero Kafka/WAL-pinning risk; deterministic order-independent Trace B handling.
- **Negative:** Complex pure transforms unexpressible in CEL must run out-of-process in Tier 2 Reconcilers during v1.
- **Neutral:** External brokers (Kafka/NATS) and post-v1 Wasm attach cleanly behind reserved seams.

### What This Makes Harder / Slower
- `207 Partial Accepted` requires Reconciler SDKs to inspect `rejected_fields` (`retryable: false`) rather than treating HTTP 2xx as total success.
- Reverse-dependency CEL checks add extra indexed lookups when shrinking parent fields (e.g., `Rack.u_height`) and fail above `max_affected_rows: 256`.
- Sparse `managed_fields` adds 1 index write per modified cell (~40–80 bytes/cell), and `idempotency_keys` requires scheduled 7-day TTL pruning.
- Event consumers polling beyond the 14-day partition window hit `CURSOR_EXPIRED` and must execute a full Snapshot resync.
