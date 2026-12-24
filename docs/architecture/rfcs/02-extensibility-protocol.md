# RFC 02: Extensibility Protocol, Schema Packs & Dual-Plane Ownership

## Title: Two-Tier Extension Seam (v1: Tier 0 + Unified CEL + External Reconcilers) with Transactional Outbox and Dual-Plane Ownership

## Status: Proposed (Round 2 — Revised for VETO-01..VETO-10)

**Author:** `extensibility-architect`  
**Date:** 2026-12-23  
**Constitution Alignment:** Principles 1, 2, 3, 4, 5, 6, 7, 8  
**Spec Alignment:** FR-06 through FR-14, NG-3, NG-5, NG-6, QT-1, QT-2, QT-5  
**Companion ADR:** [02b-ui-extensibility.md](./02b-ui-extensibility.md) (Principle 9, FR-19–FR-22)  
**Cross-RFC Alignment:** [01-systems-primitives.md](./01-systems-primitives.md), [03-ai-agentic-runtime.md](./03-ai-agentic-runtime.md), [04-red-team-audit.md](./04-red-team-audit.md)

---

## Context & Problem Statement

Marrow operates as a 10-year open-source infrastructure and system source of truth. Operators and third-party developers must extend Marrow with domain schemas (DCIM, IPAM, cloud, Kubernetes), deterministic validation/policy logic, and external discovery/actuation integrations (SNMP, SSH, REST, NetBox, Kubernetes) without forking the kernel binary or running extra infrastructure daemons on Day 1.

Expressed as verifiable EARS requirements:

- **WHEN** a third-party Schema Pack is installed or upgraded, **THE SYSTEM SHALL** statically validate its Schema Kinds, Relation Kinds, attribute types, and Constraint Primitive bindings and compile them onto kernel-indexed primitives without embedding domain keywords inside the kernel binary (FR-06, FR-07, FR-09).
- **WHEN** a Schema Pack version changes, **THE SYSTEM SHALL** classify every structural and invariant delta deterministically (`additive_compatible`, `tightening_narrowing`, or `breaking_incompatible`) and pin the active `pinned_schema_bundle_id` to every Branch and Snapshot (FR-08).
- **IF** custom deterministic validator or policy code executes inside the kernel host process in v1, **THEN THE SYSTEM SHALL** execute it inside the non-Turing-complete CEL evaluator with zero ambient authority (no filesystem, network, clock, randomness, or environment access) and static cost/timeout caps (FR-11).
- **WHEN** an external Reconciler writes Observed Plane updates concurrently with a Branch merging Intended Plane changes, **THE SYSTEM SHALL** enforce explicit Field Owner attribution (`intended`, `observed`, `shared-policy`), reject unauthorized cross-plane writes deterministically (`FIELD_OWNER_VIOLATION`), preserve both values on paired fields, and persist a deterministic first-class Drift record synchronously at commit (FR-12, FR-13).
- **WHEN** any Snapshot commits on a Branch, **THE SYSTEM SHALL** atomically persist a durable event envelope inside the single backing store so external Reconcilers and actuation consumers replay idempotently from any cursor without requiring Kafka, RabbitMQ, Redis, or an external workflow daemon (FR-05, FR-14).
- **WHILE** a custom extension crashes, stalls, emits poison payloads, or falls behind in Schema Pack version, **THE SYSTEM SHALL** isolate the failure from kernel write availability and preserve transactional invariants on `main`.

---

## Considered Alternatives

### Alternative 1: In-Process Dynamic Scripts & Shared Libraries (`dlopen`, Go `plugin`, Embedded Lua/Starlark)
Third-party extensions load directly into the kernel OS process via native shared libraries (`.so`/`.dylib`) or embedded scripting runtimes with access to internal Go/Rust structs and database handles.

- **Strengths:** Near-zero call latency (tens of nanoseconds for native calls), no serialization overhead, simple single-binary packaging for scripting languages.
- **Fatal Flaws:**
  - Native shared libraries break ABI across compiler minor versions and share raw process memory: a nil-pointer panic, CGo segfault, or malicious syscall terminates or compromises the entire kernel (violates FR-11).
  - Embedded scripting languages require capability stripping and fuel metering; giving scripts direct database handles bypasses kernel Constraint Primitives and creates unindexed O(N) callback scans (violates Principle 4 and FR-07).
  - Ecosystem friction: Go's stdlib `plugin` package lacks Windows support and requires identical build tags across host and plugin.

### Alternative 2: Universal Out-of-Process gRPC / Unix-Socket Plugins (`go-plugin` / Envoy `ext_proc` Model)
Every extension—pure field validators, policy checks, and SNMP/SSH Reconcilers alike—runs as a separate OS subprocess supervised by Marrow over gRPC/Unix domain sockets.

- **Strengths:** OS-process crash isolation; arbitrary language support via Protocol Buffers; battle-tested in Terraform, Vault, and Nomad.
- **Fatal Flaws:**
  - **Call Latency Tax:** IPC serialization + kernel socket copy adds ~30–50 µs per RPC. Calling a remote validator per mutated Entity inside a 10,000-Entity merge adds 300–500 ms before jitter.
  - **Day-1 Operational & Packaging Tax:** Multi-architecture native binaries (`linux_amd64`, `linux_arm64`, `darwin_arm64`) plus an in-kernel subprocess supervisor complicate self-hosted packaging and require non-portable OS cgroups/namespaces for sandboxing.
  - **Determinism Loss:** Subprocesses retain ambient OS access unless externally sandboxed; dry-run replay against historical Snapshots can diverge if a subprocess reads local disk or wall-clock time.

### Alternative 3: Wasm-Only Universal Sandbox (All Extensions Compiled to WASI Preview 2 Components)
Both pure deterministic transforms *and* I/O-bound legacy adapters compile to WebAssembly components under WASI Preview 2.

- **Strengths:** Single portable `.wasm` binary across OS/CPU architectures; memory-safe intra-process sandboxing; capability-based resource handles.
- **Fatal Flaws:**
  - **Sandbox Evasion via I/O Grants:** Granting `wasi:sockets` to legacy SSH/SNMP adapters punches wide holes through the host network boundary, breaking zero-ambient-authority isolation inside the kernel.
  - **Toolchain Friction & CVE Surface:** Reconcilers rely on mature native SDKs (`netmiko`, `pysnmp`, `client-go`). `componentize-py` bundles a 5–15 MB CPython interpreter and breaks on native C extensions; TinyGo restricts reflection/maps. Embedding a JIT bytecode VM inside the kernel adds memory overhead, escape surface, and CVE patch cadence.

### Alternative 4: Two-Tier Extension Seam — v1 Ships Tier 0 + Unified CEL + Tier 2 Outbox/Reconcilers (Selected)
Separate extensions strictly by **side-effect purity and lifecycle**, keeping v1 lean by sharing **one CEL engine** across RFC-02 and RFC-03 and **deferring embedded Wasm (Tier 1b) to v2** behind narrow seams (`VETO-10`):

- **Tier 0 — Declarative Schema Pack & Kernel Constraint Primitives (Zero Custom Code):** Schema Packs declare typed Schema Kinds, Relation Kinds, and algebraic Constraint Primitive bindings compiled into indexed storage invariants. Enforced sub-linearly inside write transactions.
- **Tier 1a — Unified In-Process CEL Evaluator (v1):** One shared non-Turing-complete Common Expression Language (CEL) AST cache and static cost-cap engine powers **both** RFC-02 schema validation/pre-merge gates **and** RFC-03 AI agent policy gates. Nanosecond–microsecond latency, guaranteed termination, zero binary toolchain friction, zero Turing-complete VM/JIT CVE surface inside the v1 kernel.
- **Tier 1b — `ValidatorSeam` / `TransformSeam` (Wasm Deferred to v2):** Narrow interfaces remain defined in core so an embedded zero-ambient-authority Wasm Component Model runtime can plug in post-v1 *only* if real production workloads hit an unsolvable gap that neither CEL nor Tier 2 Reconcilers satisfy.
- **Tier 2 — External Reconciler & Outbox Protocol (Out-of-Process, No Kernel Supervision):** All I/O-bound integrations (SNMP, SSH, REST, NetBox, Kubernetes, GitOps, alerting, actuation workers) run *outside* the kernel binary. They speak two narrow contracts:
  1. **Snapshot & Dual-Plane Mutation API** (gRPC / Connect-HTTP2 with Capability tokens and `idempotency_keys`).
  2. **Transactional Outbox Event Stream** (cursor-based pull over the single backing store with optional `LISTEN/NOTIFY` wakeup hint; optional external broker Adapter such as Kafka/NATS attaches here later without modifying core).

**Security Posture Alignment with RFC-03 (`VETO-10`):** Zero Turing-complete bytecode VM, JS isolate, or Wasm JIT runtime ships inside the v1 kernel binary. Both RFC-02 and RFC-03 converge on CEL as the sole in-process custom expression engine in v1.

---

## Trade-off Matrix

| Criterion | Alt 1: In-Process Dynamic / Native | Alt 2: Universal gRPC Subprocesses | Alt 3: Wasm-Only (WASI Preview 2) | Alt 4: Two-Tier v1 (Tier 0 + Unified CEL + External Reconcilers) |
| :--- | :--- | :--- | :--- | :--- |
| **Consistency & Invariant Safety** | Poor (memory/DB handle bypass) | Moderate (IPC timeout/partial failure) | High for pure logic; weak once sockets opened | **High:** Tier 0 transactional set-math; Tier 1a pure/total CEL; Tier 2 plane-scoped atomic API |
| **Per-Call Validation Latency** | ~10–100 ns (native) / ~1–10 µs (Lua) | ~30–50 µs+ per RPC (IPC + protobuf) | ~100 ns–5 µs (marshaling dependent) | **~50 ns–2 µs (CEL)**; Tier 2 off write path |
| **Schema Evolution Cost** | Low (breaks ABI on native upgrades) | Low (protobuf wire compatibility) | High for non-Rust WIT bindings | **Low:** declarative packs + strict semver delta engine + signed migrations |
| **Crash & Security Isolation** | None (host process crash/takeover) | OS-process isolation | High for pure Wasm; weakened by `wasi:sockets` | **High:** non-Turing-complete CEL cannot loop/syscall; external Reconcilers cannot crash kernel |
| **Day-1 Operational Complexity** | Low (single binary, unstable) | High (multi-arch binaries + supervisor) | Moderate (heavy cross-compile toolchain) | **Low:** single binary + 1 store; zero embedded VM/JIT CVE burden |
| **Legacy Infra SDK Compatibility** | High (native libraries) | High (Python/Go/Rust native) | Poor (C-ext Python / TinyGo gaps) | **High:** Tier 2 uses native SDKs unchanged |

---

## Canonical Shared Wire & Error Contract (v1.0 — Cross-RFC Source of Truth)

To eliminate cross-RFC drift (`VETO-07`), RFC-01, RFC-02, RFC-02b, and RFC-03 bind to these exact identifiers, enums, and error codes:

### Canonical Identifiers & Watermarks
| Field | Type / Format | Example | Notes |
| :--- | :--- | :--- | :--- |
| `entity_id` | UUIDv7 string | `"01940b12-7c00-7000-8000-000000000007"` | Immutable internal PK. APIs accept optional scoped `slug` (e.g., `"node-leaf-07"`) resolved deterministically inside Snapshot. |
| `branch_id` | `int64` (`0` = `main`) + unique `branch_name` (`"main"`, `"b/agent-42"`, `"b/maint-9"`) | `0` (`"main"`), `42` (`"b/agent-42"`) | Numeric PK used in partitioned indexes and locks. |
| `snapshot_seq` | per-branch monotonic `bigint` | `0`, `1`, `2` | Strictly gapless *per branch* (RFC-01). |
| `snapshot_id` | `"<branch_id>@<snapshot_seq>"` | `"0@0"`, `"0@1"`, `"42@3"` | Shorthand in prose: `S0` = `0@0` (`main@0`), `S1` = `0@1` (`main@1`), `S2` = `0@2` (`main@2`). |
| `schema_bundle_id` | SHA-256 prefix `"bnd_<16-hex>"` | `"bnd_100a4c9e2f018b73"` | Content-addressed digest of resolved pack versions active on a Branch. |
| `drift_id` | UUIDv7 string `"drf_<uuidv7>"` | `"drf_01940b12-7d10-7000-8000-000000000001"` | Unique per Drift open/close lifecycle epoch (`branch_id`, `entity_id`, `field_name`, `sys_range`). |

**Split Branch Watermarks (Resolves `VETO-06`):** Every row in `branches` tracks four independent monotonic values:
- `last_snapshot_seq`: increments on *every* commit (any plane or schema upgrade).
- `last_intended_seq`: increments *only* on commits touching `intended` or `shared-policy` planes (or schema upgrades).
- `last_observed_seq`: increments *only* on commits touching `observed` plane.
- `pinned_schema_bundle_id`: current active Schema Pack bundle hash.

Merge CAS and human approvals pin `(last_intended_seq, pinned_schema_bundle_id)` plus conflict-footprint hashes—so unrelated `observed` churn never triggers spurious `STALE_SNAPSHOT` errors or invalidates approvals.

### Canonical Schema Delta Classifications
- `additive_compatible`: optional field added, range widened, constraint removed, or `observed`-only optional field added.
- `tightening_narrowing`: `optional -> required`, range narrowed, enum subset shrunk, or new Constraint Primitive / blocking `pre_merge_gate` added.
- `breaking_incompatible`: field deleted/renamed without alias, incompatible scalar type change, Field Owner plane change (`intended <-> observed`), or retired field reuse without `reserved` fence.

### Canonical Error Codes
| Code | Trigger | Key Structured Payload Fields |
| :--- | :--- | :--- |
| `FIELD_OWNER_VIOLATION` | Unauthorized plane/field write or missing `override_field_owner` capability | `entity_id`, `slug`, `plane`, `field_name`, `required_plane`, `principal_planes`, `current_manager` |
| `STALE_SNAPSHOT` | Merge/write conflicts with newer `last_intended_seq`, `pinned_schema_bundle_id`, or footprint | `expected_intended_seq`, `actual_intended_seq`, `expected_bundle_id`, `actual_bundle_id`, `conflict_report` |
| `CONSTRAINT_VIOLATION` | Tier 0 invariant or Tier 1a CEL check failed | `constraint_kind` (`unique_tuple` \| `range_non_overlap` \| `prefix_containment_or_disjoint` \| `dag_acyclic` \| `required_field` \| `domain_range` \| `missing_entity_ref` \| `cel_predicate`), `constraint_id`, `delta_id?`, `entity_id`, `slug`, `field_name?`, `witness_cycle?`, `free_gaps_hint?` |
| `CONSTRAINT_BUDGET_EXCEEDED` | Bounded DAG walk, CEL cost cap, fan-in cap, or reparent cap hit | `constraint_id`, `budget_kind`, `limit`, `observed`, `recommended_action` |
| `SCHEMA_INCOMPATIBLE` | Upgrade/migration rejected (e.g., `main@S0` violates `V_new` with no migration bundle, or skewed Reconciler payload) | `from_version`, `to_version`, `classification`, `delta_id`, `violations[]`, `migration_required: bool` |
| `CONTEXT_CHANGED` | UI Extension `mutation.propose` epoch/branch mismatch (`02b`) | `expected_context_epoch`, `current_context_epoch`, `expected_branch_id`, `current_branch_id` |
| `REVERT_CONFLICT` | Inverse revert branch collides with subsequent `intended` commits | `reverts_provenance_id`, `conflicts[]` |
| `DUPLICATE_FAILED_STATE` | Agent retries identical `(branch_delta_canonical, target_schema_bundle_id, policy_eval_digest)` | `state_hash`, `prior_attempt_seq`, `retry_suppressed: true` |
| `DIRECT_MAIN_WRITE_FORBIDDEN` | Agent Principal attempts direct write to `main` | `principal_id`, `branch_id: 0` |
| `RETRY_LIMIT_EXCEEDED` | Agent exceeds bounded retry/rebase budget | `attempt_count`, `max_attempts` |
| `CURSOR_INVALID` / `CURSOR_EXPIRED` | Malformed cursor or cursor older than partition retention | `earliest_available_cursor?` |
| `DRY_RUN_BUSY` | Dry-run concurrency semaphore (max `16`) saturated | `retry_after_ms` |

### Canonical Drift Record Shape
```json
{
  "drift_id": "drf_01940b12-7d10-7000-8000-000000000001",
  "branch_id": "main",
  "entity_id": "01940b12-7c00-7000-8000-000000000007",
  "slug": "node-leaf-07",
  "field_name": "mtu",
  "status": "open",
  "severity": "warning",
  "intended_value": 9000,
  "observed_value": 1500,
  "first_diverged_at": "2026-12-23T00:42:11.204Z",
  "resolved_at": null,
  "source_snapshot_id": "main@2",
  "alert_policy_hint": { "debounce_ms": 5000 }
}
```
Kernel ALWAYS creates and closes Drift records **synchronously inside the committing transaction** (`FR-01`, `FR-13`). `alert_policy_hint.debounce_ms` is strictly metadata read by *external* alerting/actuation adapters—it NEVER delays Drift creation, Snapshot visibility, or outbox emission (`VETO-05`).

### Canonical `MergeConflictReport` Kinds
All RFCs share one `MergeConflictReport` structure (DDL/storage contract in RFC-01) enumerating four exact conflict classes:
1. `value_conflict` (concurrent modification of same `(entity_id, plane, field_name)` or `(relation_id, field_name)`).
2. `delete_vs_modify` (one side deleted Entity/Relation while the other modified it).
3. `delete_vs_reference` (`FR-03`: target deleted Entity `v` while source inserted Relation `u -> v`, or `cascade_delete: restrict` violated).
4. `schema_delta_violation` (Trace A: source Branch staged mutations invalid under target `pinned_schema_bundle_id`).

---

## Decision & Hard Boundaries

### Deep-Module Boundaries

| Module | Interface Contract | Hidden Implementation | Depth Justification (Deletion Test) |
| :--- | :--- | :--- | :--- |
| `SchemaPackRegistry` | Register, verify signature, classify semver delta, validate migration bundles, compile pack onto kernel primitives | Canonical AST normalization, Constraint Primitive binding compiler, transitive delta matrix, reverse-dependency CEL map, version pinning per Snapshot | Deleting it forces every write, merge, CLI, and agent API to re-implement pack validation and delta classification |
| `CelEvaluator` | `eval(expr_id, ctx, cost_budget) -> Result<Value, EvalError>` | Compiled CEL AST cache, static cost estimator, bounded `ref()`/`incoming()`/`sum()` Snapshot helpers | Deleting it duplicates policy/validation evaluation and DoS cost guards across RFC-02 and RFC-03 |
| `ValidatorSeam` / `TransformSeam` | Narrow v1 internal interfaces (implemented solely by Tier 0 + CEL in v1; Wasm deferred to v2) | Hook dispatch registry, strict output re-validation invariant | Preserves clean swap seam without paying v1 VM/JIT complexity tax |
| `OwnershipGate` | `check_and_stamp(principal, cap, branch, tx, mutations[]) -> (accepted[], rejected[], drift_records[])` | Lock-time `entity_filter` check, plane rule evaluator, sparse `managed_fields` update, synchronous paired-field Drift engine | Deleting it scatters Field Owner checks and Drift emission across REST, gRPC, branch merge, and Reconciler endpoints |
| `OutboxRelay` | `append_in_tx(tx, branch_id, snapshot_seq, envelope)` and `poll(branch_id, cursor, limit) -> (events[], next_cursor)` | Valid partitioned DDL, `LISTEN/NOTIFY` wakeup multiplexer, cursor retention pruning, payload-ref offloading | Deleting it forces every mutation path and external Adapter to handle atomic event persistence, replay, and backpressure |

### Strictly IN Core
- Schema Pack manifest & signed Migration Bundle (`migration.yaml`) verification (Ed25519 digest pinning).
- Static semver delta classifier (`additive_compatible`, `tightening_narrowing`, `breaking_incompatible`).
- Declarative binding compiler mapping Schema Pack Constraint Primitives to kernel-indexed invariants.
- **Unified embedded CEL evaluator** with static cost estimation, bounded host helpers, and reverse-dependency invalidation (Tier 1a; shared with RFC-03).
- Narrow `ValidatorSeam` / `TransformSeam` interfaces (reserved for post-v1 Wasm).
- Field Owner enforcement (`intended`, `observed`, `shared-policy`, `paired`), sparse `managed_fields` tracking, lock-time `entity_filter` evaluation, and synchronous Drift persistence.
- Capability token verifier (signature, expiry, plane, branch, kind, field mask, mutation budget).
- Durable `idempotency_keys` table integration and transactional `outbox_events` (per-branch `snapshot_seq`, PG-valid partitioned PK), cursor polling API, optional `LISTEN/NOTIFY` wakeup hint, and `OutboxSinkAdapter` seam.
- Reconciler Snapshot/Mutation gRPC & HTTP/2 API.

### Strictly OUT of Core
- Embedded Turing-complete bytecode VM / Wasm runtime / JIT in v1 (`VETO-10`; deferred to v2 behind `ValidatorSeam` / `TransformSeam`).
- Resident host-managed subprocess supervisor (`go-plugin` style) or native dynamic library loaders (`dlopen`, Go `plugin`).
- Domain-specific Schema Packs (DCIM, IPAM, BGP, VLAN, Kubernetes, AWS/GCP/Azure) and vendor parsers.
- SNMP pollers, SSH/NETCONF clients, REST scrapers, NetBox importers, alerting/flap-suppression engines, Terraform/Ansible runners, or workflow DAG engines (NG-3).
- External message brokers or coordinators as boot prerequisites (Kafka, RabbitMQ, Redis, NATS, Debezium/CDC daemons) (NG-6).
- Plaintext secret storage or vault engines (NG-2); extension configs carry external vault URI references only.
- High-frequency telemetry ingestion (NG-1) and large artifact blob stores (NG-4).

---

## Exact Wire Protocols, Schema Contracts & Capability Grants

### 1. Schema Pack Manifest & Declarative Constraint Binding Contract

A Schema Pack is an immutable, signed bundle containing `pack.yaml`, optional `cel/*.cel`, optional `migrations/*.yaml`, optional `ui/` manifests (see [02b-ui-extensibility.md](./02b-ui-extensibility.md)), and `pack.sig`. Schema Packs **never** execute arbitrary DDL or create private tables.

```yaml
# pack.yaml — Schema Pack Manifest Contract (api_version: marrow.pack/v1)
api_version: marrow.pack/v1
id: net.core
version: 2.0.0                        # strict SemVer 2.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
signature:
  alg: ed25519
  key_id: "org:neteng/signing-key-2026"
  digest: "sha256:9f86d081884c7d659a2feaa0c55ad015..."

dependencies:
  - id: base.identity
    version_range: "^1.2.0"

schema_kinds:
  - name: Rack
    fields:
      site_id:   { type: entity_ref, target_kind: "base.identity.Site", plane: intended, required: true }
      label:     { type: string, max_len: 64, plane: intended, required: true }
      u_height:  { type: int32, range: [1, 60], plane: intended, required: true }
    constraints:
      # (a) Scoped uniqueness — matches RFC-01 constraint_unique_slots
      - id: rack_label_per_site
        primitive: unique_tuple
        enforcement: write_time_invariant
        scope: [site_id]
        fields: [label]
        encoding: length_prefixed_v1    # [len_u32][tag_u8][bytes]... (no delimiter ambiguity)
        null_semantics: nulls_not_distinct

  - name: RackUnitAllocation
    fields:
      rack_id:   { type: entity_ref, target_kind: "net.core.Rack", plane: intended, required: true }
      face:      { type: enum, values: [front, rear], plane: intended, required: true }
      u_span:    { type: int4range, bounds: "[)", plane: intended, required: true }
      device_id: { type: entity_ref, target_kind: "net.core.Device", plane: intended, required: true }
    constraints:
      # (b) Non-overlapping numeric/temporal interval (DCIM rack-unit collision, zero DCIM code in kernel)
      - id: rack_u_no_overlap
        primitive: range_non_overlap
        enforcement: write_time_invariant
        scope: [rack_id, face]
        field: u_span
        operator: "&&"

  - name: Prefix
    fields:
      vrf_id:    { type: entity_ref, target_kind: "net.core.VRF", plane: intended, required: true }
      cidr:      { type: cidr, family: any, plane: intended, required: true }
      role:      { type: enum, values: [aggregate, container, leaf], plane: intended, required: true }
    constraints:
      # (c) Hierarchical CIDR containment & non-overlap (canonical kind prefix_containment_or_disjoint -> RFC-01 prefix_cidr slot table, VETO-04)
      - id: prefix_disjoint_leaves
        primitive: prefix_containment_or_disjoint
        enforcement: write_time_invariant
        scope: [vrf_id]
        field: cidr
        mode: hierarchy_disjoint_peers  # disjoint_flat | hierarchy_disjoint_peers | hierarchy_allow_overlap
        role_field: role                # materialized static enum discriminator (O(1) indexed, NO arbitrary CEL filter)
        container_roles: [aggregate, container]
        leaf_roles: [leaf]
        max_reparent_children: 5000     # matches RFC-01 cap on intermediate /16 insertion reparenting

  - name: Endpoint
    fields:
      name:        { type: string, max_len: 128, plane: intended, required: true }
      admin_state: { type: enum, values: [active, maintenance, drained], plane: intended, field_owner: intended, required: true }
      mtu:
        type: int32
        plane: paired                   # independent intended.mtu & observed.mtu columns
        owners:
          intended: intended
          observed: observed
        intended_constraints:
          required: true
          range: [1500, 9000]
        # VETO-01 fix: observed NEVER rejects real misconfigured hardware (e.g., 9216 or null)
        observed_constraint: warn_and_drift   # default; "enforce" is explicit opt-in
        drift_policy:
          mode: exact_equality
          severity: warning
          # VETO-05 fix: NOT used by kernel; passed verbatim as external consumer hint
          alert_policy_hint:
            debounce_ms: 5000
      oper_status:   { type: enum, values: [up, down, testing], plane: observed, field_owner: observed }
      serial_number: { type: string, max_len: 64, plane: observed, field_owner: observed }

relation_kinds:
  - name: uplink
    from_kinds: ["net.core.Endpoint"]
    to_kinds:   ["net.core.Endpoint"]
    cardinality: many_to_many
    cascade_delete: restrict
    plane: intended
    constraints:
      # (d) Directed graph acyclicity (DAG)
      - id: uplink_dag_acyclic
        primitive: dag_acyclic
        enforcement: write_time_invariant
        scope: []
        mode: closure                   # closure | indexed_walk (RFC-01)
        max_witness_hops: 64

extensions:
  # Tier 1a: Unified CEL Engine (shared AST & cost-cap pool with RFC-03 policy gates)
  cel_gates:
    - id: u_span_within_rack_height
      enforcement: pre_merge_gate
      applies_to_kinds: ["net.core.RackUnitAllocation"]
      # VETO-04 fix: static reverse-dependency edge triggers re-check if Rack.u_height shrinks!
      reverse_dependencies:
        - kind: "net.core.Rack"
          field: "u_height"
          join_via: "field:rack_id"
          max_affected_rows: 256
      max_cost_units: 2000
      expression: "self.intended.u_span.lower >= 1 && self.intended.u_span.upper <= ref(self.intended.rack_id).intended.u_height + 1"

    - id: rack_power_budget
      enforcement: pre_merge_gate
      applies_to_kinds: ["net.core.Rack"]
      max_cost_units: 10000
      max_fan_in: 500
      expression: "sum(incoming(self, 'mounted_in', 500).map(r, r.source.intended.power_watts)) <= self.intended.pdu_watts"
```

#### Formal CEL Host Helper Signatures & Bounds (`VETO-04`)
| Helper Signature | Semantics | Hard Limit & Cost | Exceeding Action |
| :--- | :--- | :--- | :--- |
| `ref(entity_id: string) -> EntityView` | Point lookup of referenced Entity inside pinned Snapshot | Max `8` distinct `ref()` calls per gate; `50` cost units/call | `CONSTRAINT_BUDGET_EXCEEDED` |
| `incoming(target: EntityView, rel_kind: string, cap: int) -> list<EdgeView>` | Indexed edge lookup returning incoming Relations + source `EntityView` | `cap <= 500` (hard ceiling); `10` cost units/row | `CONSTRAINT_BUDGET_EXCEEDED` |
| `outgoing(src: EntityView, rel_kind: string, cap: int) -> list<EdgeView>` | Indexed edge lookup returning outgoing Relations + target `EntityView` | `cap <= 500` (hard ceiling); `10` cost units/row | `CONSTRAINT_BUDGET_EXCEEDED` |
| `sum(vals: list<int \| float>) -> int \| float` | Bounded numeric reduction over in-memory list | Input list bounded by `max_fan_in` (`<= 500`); `1` cost unit/item | `CONSTRAINT_BUDGET_EXCEEDED` |

**Bidirectional Invalidation Rule:** Every `pre_merge_gate` referencing `ref(other_id)` or `incoming()` must declare `reverse_dependencies[]` (statically verified by `SchemaPackRegistry`). When `Rack.u_height` shrinks from `48` to `42`, the kernel loads referencing `RackUnitAllocation`s via the `rack_id` index (capped at `max_affected_rows`) and re-evaluates `u_span_within_rack_height` inside the merge transaction. Exceeding `max_affected_rows` returns `CONSTRAINT_BUDGET_EXCEEDED` rather than silently skipping rows or running an unbounded scan.

#### Strict Boundary: Write-Time Invariant vs. Pre-Merge Gate
- **Tier 0 (`write_time_invariant`):** `unique_tuple`, `range_non_overlap`, `prefix_containment_or_disjoint` (RFC-01 `prefix_cidr` slot table), and `dag_acyclic` execute deterministically via indexed kernel primitives (zero arbitrary CEL filters inside `write_time_invariant` index predicates).
- **Tier 1a (`pre_merge_gate`):** Single-entity or bounded `ref()`/`incoming()`/`sum()` CEL predicates.
- **Tier 2 (`async_advisory_gate`):** External I/O checks (live ping/BGP verification) run out-of-band in Reconcilers and attach signed attestations to Mutation Proposals.

---

### 2. Schema Pack Migration Bundle & Online Upgrade Protocol (`VETO-01`)

When upgrading `main` from `pinned_schema_bundle_id = B0` (`net.core@1.0.0`) to `B1` (`net.core@2.0.0`):
1. **Static Dry-Run Validation:** `SchemaPackRegistry` computes the semver delta AST and scans `main@S_head` for rows violating `B1`.
2. **Hard Reject Without Migration:** If any pre-existing Entity or Relation on `main@S_head` violates `B1` and no signed `migration.yaml` is attached, the upgrade fails atomically with `SCHEMA_INCOMPATIBLE` (`migration_required: true`) plus bounded violation witnesses.
3. **Signed Migration Bundle (`migration.yaml`):**
```yaml
# migrations/1.0.0-to-2.0.0.yaml (api_version: marrow.migration/v1)
api_version: marrow.migration/v1
pack_id: net.core
from_version: "1.0.0"
to_version: "2.0.0"
signature:
  alg: ed25519
  digest: "sha256:7d12e9..."
rules:
  - target: "Endpoint.mtu"
    plane: intended                     # NEVER mutates observed.mtu!
    op: set_default_if_null
    value: 1500
  - target: "Endpoint.mtu"
    plane: intended
    op: clamp_range
    min: 1500
    max: 9000
  - target: "RelationKind.uplink"
    op: reject_on_cycle                 # operator must fix cycles explicitly; no silent edge deletion
```
4. **Online Dual-Write / Catch-Up Protocol (Zero TOCTOU Gap):**
   - Step A: Allocate new `(kind_id, storage_epoch + 1)` staging slots (only for kinds whose physical column types changed; unaffected kinds reuse existing epoch tables) and register `B1` staging constraint slots.
   - Step B: Turn on transactional **dual-write hook** on `main`: every concurrent commit `main@S0.1 .. S0.k` applies its mutation under `B0` *and* mirrors the transformed row into `B1` staging slots (recording `catchup_seq`).
   - Step C: Background backfill worker reads `main@S0` in bounded batches, applies `migration.yaml` rules, writes rows not already written after `S0` into `B1` staging slots.
   - Step D: Acquire short `branches WHERE branch_id = 0 FOR UPDATE` lock on `main`, replay any final delta after last backfill batch, confirm `0` remaining `B1` violations (if any cycle/violation appeared during `S0..S1`, abort cleanly without flipping `B0`!), atomically flip `pinned_schema_bundle_id: B0 -> B1`, advance `last_snapshot_seq` and `last_intended_seq` to `S1`, emit `schema.pack_upgraded` outbox event, and drop `B0` staging dual-write hook.

---

### 3. Semver Delta Classification Matrix (Trace A)

| Change Category | Exact Example | Canonical Classification | Required SemVer Bump | Open Branch Behavior |
| :--- | :--- | :--- | :--- | :--- |
| Add optional field | Add `description: string?` | `additive_compatible` | MINOR | Auto-rebases cleanly |
| Widen range / drop constraint | `mtu.range: [1500, 9000] -> [576, 9216]` | `additive_compatible` | MINOR | Auto-rebases cleanly |
| Add optional `observed` field | Add `cpu_temp_c: float?` | `additive_compatible` | MINOR | Auto-rebases cleanly |
| Optional field -> `required: true` | `Endpoint.mtu`: optional -> required | `tightening_narrowing` | MAJOR | Blocks merge if `intended.mtu` null; `observed.mtu` governed by `observed_constraint` |
| Narrow range or enum set | `mtu.range`: unbounded -> `[1500, 9000]` | `tightening_narrowing` | MAJOR | Blocks merge with `CONSTRAINT_VIOLATION` (`range_bound_violation`) |
| Add Tier 0 primitive / blocking CEL gate | Add `dag_acyclic` on `uplink` | `tightening_narrowing` | MAJOR | Validates merged view; emits `witness_cycle` on cycle |
| Rename/remove field without alias | Rename `mtu -> frame_mtu` | `breaking_incompatible` | MAJOR | Hard reject without migration bundle |
| Incompatible scalar type change | `mtu: int32 -> string` | `breaking_incompatible` | MAJOR | Hard reject; requires `storage_epoch + 1` expand/contract |
| Change Field Owner plane | `mtu`: `paired` -> `observed` | `breaking_incompatible` | MAJOR | Hard reject without migration & Reconciler drain |

---

### 4. Transactional Outbox & `idempotency_keys` Contract (`VETO-02`)

Aligned strictly with RFC-01's per-branch commit sequencer (`branches WHERE branch_id = $target FOR UPDATE`)—**no global cross-branch lock**:

```sql
-- Valid PostgreSQL 18+ partitioned table DDL (includes partition key partition_date in PK!)
CREATE TABLE outbox_events (
  partition_date      date        NOT NULL,
  branch_id           bigint      NOT NULL,  -- 0 = 'main'
  snapshot_seq        bigint      NOT NULL,  -- gapless per-branch sequence
  event_idx           integer     NOT NULL,  -- 0..N parts within same commit
  outbox_seq          bigint,                -- strictly populated & gapless on main (branch_id = 0) ONLY
  event_id            uuid        NOT NULL,  -- UUIDv7
  idempotency_key     text,
  event_type          text        NOT NULL,
  schema_bundle_id    text        NOT NULL,
  principal_id        text        NOT NULL,
  causal_request_id   text        NOT NULL,
  changed_planes      text[]      NOT NULL,
  payload_json        jsonb       NOT NULL,  -- truncated with payload_ref if > 64 KiB
  payload_ref         text,
  PRIMARY KEY (partition_date, branch_id, snapshot_seq, event_idx)
) PARTITION BY RANGE (partition_date);

CREATE TABLE idempotency_keys (
  principal_id        text        NOT NULL,
  branch_id           bigint      NOT NULL,
  idempotency_key     text        NOT NULL,
  request_digest      bytea       NOT NULL,  -- SHA-256 of canonical request
  http_status         smallint    NOT NULL,  -- 200 | 207 | 422
  cached_receipt      jsonb       NOT NULL,  -- <= 16 KiB exact cached receipt replayed on retry
  snapshot_seq        bigint,                -- NULL if rejected before commit
  expires_at          timestamptz NOT NULL,  -- default 7-day TTL (matches RFC-01)
  PRIMARY KEY (principal_id, branch_id, idempotency_key)
);
```

- **Replay Cursor Token:** Opaque base64 encoding `{ partition_date, branch_id, snapshot_seq, event_idx }`. Consumers subscribe to a target branch (typically `branch_id = 0` / `"main"`), where `snapshot_seq` (and `outbox_seq`, populated strictly on `main`) are **strictly gapless and ordered** by `main`'s `branches FOR UPDATE` sequencer. Query prunes daily partitions cleanly via `partition_date >= $last_date AND (branch_id, snapshot_seq, event_idx) > ($b, $s, $i)`.
- **Idempotency Replay Semantics:** Re-sending the same `(principal_id, branch_id, idempotency_key)` with an identical `request_digest` returns the cached `cached_receipt` (`200` or `207`, `<= 16 KiB`) without re-applying mutations or advancing `snapshot_seq`. Reusing the same key with a *different* `request_digest` returns `409 Conflict` (`IDEMPOTENCY_KEY_REUSED`).
- **Low-Latency Wakeup + Polling Fallback:** `pg_notify('marrow_outbox', branch_id::text)` hints waiting gRPC/HTTP2 streams; a `250 ms` jittered poll guarantees zero missed events (no fragile logical replication slot WAL-pinning!).
- **Partition Retention:** Daily partitions older than `outbox_retention_days` (default `14 days`) detach cleanly without `DELETE` dead-tuple bloat. Expired cursors return `CURSOR_EXPIRED { earliest_available_cursor }` triggering a Snapshot resync.

---

### 5. Capability Token Scopes & Dual-Plane Ownership (`VETO-05`)

Every non-human Principal authenticates via a short-lived signed Capability token (PASETO v4 / Ed25519 JWT):
```json
{
  "cap_version": "1.0",
  "token_id": "cap_01940b12...",
  "principal_id": "reconciler-lldp",
  "principal_class": "reconciler",
  "expires_at": "2026-12-23T01:00:00Z",
  "allowed_branches": ["main"],
  "allowed_planes": ["observed"],
  "allowed_operations": ["read_snapshot", "read_outbox", "write_observed"],
  "schema_scopes": [
    {
      "pack_id": "net.core",
      "kind": "Endpoint",
      "field_mask": ["mtu", "oper_status", "serial_number"],
      "entity_filter": "intended.site_id in ['site-nyc-01', 'site-nyc-02']"
    }
  ],
  "mutation_budget": { "max_entities_per_batch": 500, "max_mutations_per_minute": 2000 },
  "delegation_depth": 0
}
```
- **Lock-Time `entity_filter` Verification (`VETO-05`):** `OwnershipGate` evaluates `entity_filter` against `main@S_head` **inside** the `branches FOR UPDATE` lock—preventing a concurrent branch moving `node-leaf-07` to `site-lax-01` from allowing a stale cross-site write.
- **Sparse `managed_fields` Attribution:** Stored in a compact fixed-width tuple table `(entity_id UUID, plane SMALLINT, field_id SMALLINT, manager_id UUID, snapshot_seq BIGINT, updated_at TIMESTAMPTZ)` — zero `etcd`-style JSON bloat inside entity rows, zero unguarded imperative bypass.
- **`207 Partial Accepted` Scope (`VETO-05`):** `batch_mode: per_plane_partial` (default for discovery Reconcilers) applies **strictly to authorization-level per-plane separation**:
  - Unauthorized plane writes (e.g., `observed`-only Reconciler writing `intended.admin_state`) reject with `FIELD_OWNER_VIOLATION`.
  - Valid authorized `observed.*` writes commit **atomically** as a single Snapshot (`FR-02` satisfied per plane).
  - **Any schema-type or constraint error inside the accepted `observed` plane rolls back the entire `observed` plane** (`422 CONSTRAINT_VIOLATION`, zero partial writes within the plane!).
  - Reconcilers MUST treat `FIELD_OWNER_VIOLATION` inside `207.rejected_fields` as **non-retryable configuration bugs** (alert + dead-letter locally, never blind-retry loops).
  - `batch_mode: strict_atomic` aborts *both* planes on any single violation.

---

## Canonical Trace B: Step-by-Step Wire & State Table (`VETO-05`, `VETO-07`)

**Initial State `S0 = main@0`:** `node-leaf-07` (`entity_id: "01940b12-7c00-7000-8000-000000000007"`, `pinned_schema_bundle_id: "bnd_200b"`):
- `intended.admin_state = "active"` (owner: `ops`), `intended.mtu = 1500` (owner: `ops`)
- `observed.mtu = 1500`, `observed.oper_status = "down"`, `observed.serial_number = null` (owner: `reconciler-lldp`)
- `branches(main)`: `{ last_snapshot_seq: 0, last_intended_seq: 0, last_observed_seq: 0, pinned_schema_bundle_id: "bnd_200b" }`
- `drift_records`: empty.

*(Canonical lock acquisition order matching RFC-01 `VETO-03`: (1) `branches FOR UPDATE`, (2) sorted `pg_advisory_xact_lock` keys ascending, (3) target rows ascending.)*

| Step | Actor & RPC | Lock / Watermark Check | Table Mutations Committed | Resulting `branches(main)` Watermarks | `drift_records` State | Wire Response |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **1** | `ops` opens `b/maint-9` from `main@0` | Insert `branches('b/maint-9')` (`O(1)`); no lock on `main` | 1 `branches` row (`base_snap: 0`, `bnd_200b`) | `main`: `(0, 0, 0, bnd_200b)` | empty | `201 { branch_id: "b/maint-9", snapshot_id: "b/maint-9@0" }` |
| **2** | `ops` stages `intended.mtu = 9000`, `intended.admin_state = "maintenance"` on `b/maint-9` | Lock `b/maint-9` row | Delta rows in `Endpoint` spec (`sys_range: [1,∞)`); Tier 0 range `[1500,9000]` passes | `main`: `(0, 0, 0, bnd_200b)` | empty on `main` | `200 { snapshot_id: "b/maint-9@1" }` |
| **3** | `ops` calls `commit_merge("b/maint-9", "main", expected_intended_seq: 0, expected_bundle_id: "bnd_200b")` **concurrently** with Step 4 (wins lock first) | Lock `branches(0) FOR UPDATE`; checks `last_intended_seq==0`, `bundle==bnd_200b`; updates `intended` plane | `Endpoint` spec closed `[0,1)` / inserted `[1,∞)` (`mtu=9000, admin_state="maintenance"`); `managed_fields` stamped (`ops`, `seq=1`); `provenance_records`; `outbox_events(day, 0, 1, 0, outbox_seq=1)`; `idempotency_keys` | **`(1, 1, 0, bnd_200b)`** | **Synchronous Drift opened:** `drf_...1` (`branch_id: 0, field: mtu, status: open, intended: 9000, observed: 1500, source: 0@1`) | `200 { snapshot_id: "0@1", branch_name: "main", outbox_seq: 1, drift_emitted: ["drf_...1"] }` |
| **4** | `reconciler-lldp` submits `write_observed` (`idempotency_key: "lldp:leaf-07:seq:442"`, `batch_mode: "per_plane_partial"`) with `observed.{mtu:1500, oper_status:"up", serial_number:"SN-9921"}` + **unauthorized** `intended.admin_state:"active"` | Waits on `branches(0) FOR UPDATE`; verifies `entity_filter` against `0@1` inside lock; `OwnershipGate` splits auth: accepts `observed.*`, rejects `intended.admin_state` | `Endpoint` obs closed `[0,2)` / inserted `[2,∞)` (`mtu=1500, oper_status="up", serial_number="SN-9921"`); `managed_fields` stamped (`reconciler-lldp`, `seq=2`); `provenance_records`; `outbox_events(day, 0, 2, 0, outbox_seq=2)`; `idempotency_keys` cached `207` receipt (`<=16 KiB`) | **`(2, 1, 2, bnd_200b)`** *(note `last_intended_seq` stays `1`!)* | `drf_...1` **remains `open`** (`intended: 9000, observed: 1500`, `first_diverged_at` preserved; zero flicker!) | **`207 Partial Accepted`** (exact payload below) |
| **5** | `reconciler-lldp` retries identical `idempotency_key` after network drop | PK lookup in `idempotency_keys`; `request_digest` matches | **NONE** | `(2, 1, 2, bnd_200b)` | unchanged | Replays cached `207` (`snapshot_id: "0@2"`) |
| **6** | Reverse commit order proof: if Step 4 won lock *first* as `0@1` and Step 3 committed second as `0@2` | Same locks & disjoint planes | `observed` commits at `0@1` (Drift empty because `1500==1500`); `intended` commits at `0@2` | `(2, 2, 1, bnd_200b)` | Drift `drf_...` opens synchronously at `0@2` (`intended: 9000, observed: 1500`) | **Identical final state** (`intended.mtu=9000, intended.admin_state="maintenance", observed.mtu=1500, observed.oper_status="up", observed.serial_number="SN-9921"`) |

**Exact Step 4 `207 Partial Accepted` Response:**
```json
{
  "snapshot_id": "0@2",
  "branch_name": "main",
  "outbox_seq": 2,
  "idempotency_key": "lldp:leaf-07:seq:442",
  "accepted_fields": [
    { "entity_id": "01940b12-7c00-7000-8000-000000000007", "plane": "observed", "field_name": "mtu" },
    { "entity_id": "01940b12-7c00-7000-8000-000000000007", "plane": "observed", "field_name": "oper_status" },
    { "entity_id": "01940b12-7c00-7000-8000-000000000007", "plane": "observed", "field_name": "serial_number" }
  ],
  "rejected_fields": [
    {
      "entity_id": "01940b12-7c00-7000-8000-000000000007",
      "slug": "node-leaf-07",
      "plane": "intended",
      "field_name": "admin_state",
      "error_code": "FIELD_OWNER_VIOLATION",
      "required_plane": "intended",
      "principal_planes": ["observed"],
      "current_manager": "ops",
      "retryable": false
    }
  ],
  "active_drifts": [
    {
      "drift_id": "drf_01940b12-7d10-7000-8000-000000000001",
      "entity_id": "01940b12-7c00-7000-8000-000000000007",
      "field_name": "mtu",
      "status": "open",
      "intended_value": 9000,
      "observed_value": 1500,
      "source_snapshot_id": "0@1",
      "alert_policy_hint": { "debounce_ms": 5000 }
    }
  ]
}
```
Notice how `last_intended_seq` remains `1` after Step 4: an operator or AI agent branch approved against `last_intended_seq = 1` does **not** suffer `STALE_SNAPSHOT` from `reconciler-lldp`'s `observed` updates (`VETO-06`).

---

## Deferred Post-v1 Seam Spec (Tier 1b: Wasm Component Model — `DEFER-01` / `VETO-10`)

Embedded Wasm is **NOT shipped in v1**. It attaches cleanly post-v1 behind `ValidatorSeam` / `TransformSeam` using the reserved `marrow:extension@1.0.0` WIT contract (zero `wasi:*` imports, `Store::limiter` `16 MiB` cap, deterministic fuel + `25 ms` epoch interruption) only if real production Schema Packs demonstrate pure deterministic validation or normalization logic unexpressible in CEL and unsuitable for external Tier 2 Reconcilers.

---

## Failure Modes & Mitigations

| Failure Mode | Trigger | Blast Radius | Mitigation |
| :--- | :--- | :--- | :--- |
| **CEL Cost / Fan-In Exhaustion** | Adversarial `incoming()` gate over a 5,000-edge hub node | Single proposal/merge | Hard `max_fan_in: 500` + `max_cost_units` returns `CONSTRAINT_BUDGET_EXCEEDED`; never scans unbounded rows. |
| **Schema Pack / Reconciler Version Skew** | `main` upgrades `1.0.0 -> 2.0.0` while `reconciler-lldp` still emits `1.0.0` | Skewed Reconciler writes only | `additive_compatible` skew accepted with `X-Marrow-Schema-Skew: deprecated`. `tightening_narrowing`/`breaking_incompatible` skew rejected with `SCHEMA_INCOMPATIBLE` + delta payload; `main` stays uncorrupted. |
| **Poison Outbox Event / Bad Consumer** | Consumer crashes on unexpected event shape | Single consumer cursor | Per-consumer cursors isolate stalls; consumer adapter quarantines event locally after `N` retries without mutating kernel outbox. |
| **Outbox Partition Retention Expiry** | Offline consumer exceeds `14 days` | Consumer misses deltas | Expired cursor returns `CURSOR_EXPIRED { earliest_available_cursor }` forcing full Snapshot resync. Zero WAL-pinning risk. |
| **Reconciler `207` Retry Loop** | Naive client retries rejected `FIELD_OWNER_VIOLATION` | Wasted RPCs | Explicit `retryable: false` flag + `idempotency_keys` cached receipt + operator alert metric on persistent `207` rate. |
| **Partial Reconciler Credential Leak** | Compromised SNMP collector attempts Intended Plane wipe | Scoped `observed.*` fields on allowed `site_id`s | Capability `allowed_planes: ["observed"]`, lock-time `entity_filter`, and `mutation_budget` cap blast radius. |

---

## Consequences

### Positive
- Single binary + one database on Day 1 with zero Kafka/RabbitMQ/Redis/Debezium tax and zero embedded VM/JIT CVE surface in v1.
- One shared CEL engine serves both Schema Pack gates (RFC-02) and AI policy gates (RFC-03).
- Per-branch gapless `snapshot_seq` outbox aligns cleanly with RFC-01 without a global cross-branch lock.
- Valid PG18 partitioned DDL and durable `idempotency_keys` remove hidden production crash/retry bugs.
- Separating `observed_constraint: "warn_and_drift"` from `intended_constraints` guarantees real-world hardware misconfigurations always surface as Drift.

### Negative
- Complex pure transforms that cannot fit in CEL (e.g., proprietary binary frame parsers) must run in external Tier 2 Reconcilers in v1 until Tier 1b Wasm lands post-v1.
- External Reconcilers run as separate containers/processes rather than in-kernel scripts.

### Neutral
- External message brokers attach cleanly via the `OutboxSinkAdapter` seam when organizations already operate Kafka or NATS.

### What This Makes Harder / Slower
1. **Per-Branch Sequencer Caps `main` Commit Throughput:** Gapless `(branch_id = 0, snapshot_seq)` outbox ordering relies on `main`'s `branches FOR UPDATE` commit lock (hundreds to low thousands of commits/sec; Reconcilers must batch writes).
2. **`207 Partial Accepted` Requires Aware Reconciler Clients:** Even restricted to auth-level separation, Reconciler SDKs must inspect `rejected_fields` (`retryable: false`) rather than treating HTTP 2xx as total success.
3. **Cross-Entity Reverse-Dependency Checks Add Merge Latency:** Declaring `reverse_dependencies` on `cel_gates` triggers extra indexed lookups and CEL evaluations whenever a parent field shrinks (`Rack.u_height`), and hard-fails above `max_affected_rows: 256` requiring batch splitting.
4. **Online Schema Upgrade Dual-Write Tax:** Eliminating the `S0..S1` TOCTOU window requires temporarily writing live commits to *both* `B0` and `B1` staging slots during online backfill, doubling write I/O for affected kinds during migration windows.
5. **Sparse `managed_fields` Storage Amplification:** Tracking `(entity_id, plane, field_id, manager_id, snapshot_seq)` adds 1 index write per modified field (~40–80 bytes/cell) vs. a single-row JSON blob.
6. **7-Day `idempotency_keys` Table Maintenance:** High-frequency Reconciler polling appends one receipt row (`<= 16 KiB`) per batch commit, requiring scheduled TTL pruning (or partitioning) to avoid table bloat.
