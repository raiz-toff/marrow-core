# Contract: Backend Extension Seam, Schema Packs & External Reconcilers

- **Status:** Ratified Baseline (Phase 3).
- **Date:** 2026-12-23.
- **Deliverable:** Wire contracts for Schema Packs, Migration Bundles, CEL, deferred Wasm seam, Capabilities, ownership, and outbox.
- **Related:** [data-model.md](../data-model.md), [ui-extensibility.md](./ui-extensibility.md), [agent-safety-surface.md](./agent-safety-surface.md).

---

## 1. Two-Tier Runtime Model (Plus Tier 0 Declarative Kernel)

| Tier | Execution Location | Runtime & Authority | Allowed Operations | v1 Status |
| :--- | :--- | :--- | :--- | :--- |
| **Tier 0** | Kernel storage tx | Indexed PostgreSQL Constraint Slot Tables | `unique_tuple`, `range_non_overlap`, `prefix_containment_or_disjoint`, `dag_acyclic` | **Shipped in v1** |
| **Tier 1a** | In-process (modular monolith) | Embedded non-Turing-complete **CEL** engine (shared across Schema Pack gates and AI policy gates) | Pure deterministic `pre_merge_gate` predicates (`max_cost_units <= 10000`) | **Shipped in v1** |
| **Tier 1b** | In-process sandbox | Wasm Component Model / WIT (`marrow:extension@1.0.0`, zero `wasi:*` imports) | Reserved behind `ValidatorSeam` / `TransformSeam` | **Deferred post-v1 (`VETO-10` / `DEFER-01`)** |
| **Tier 2** | Out-of-process external container/daemon | OpenAPI 3.1 HTTP/JSON + SSE over TLS with short-lived Capability tokens (gRPC deferred post-v1) | Legacy I/O (SNMP, SSH, NETCONF, REST, external inventory/orchestrator APIs), async advisory checks, outbox consumers | **Shipped in v1** |

*No resident `go-plugin` subprocess supervisor, no `dlopen`, and no embedded Turing-complete VM/JIT exist inside the v1 kernel binary.*

---

## 2. Schema Pack Manifest Contract (`api_version: marrow.pack/v1`)

An immutable, Ed25519-signed bundle containing `pack.yaml`, optional `cel/*.cel`, optional `migrations/*.yaml`, optional `ui/` manifests, and `pack.sig`. Schema Packs **never** emit arbitrary SQL DDL or create private tables.

```yaml
api_version: marrow.pack/v1
id: net.core
version: 2.0.0                       # strict SemVer 2.0.0
kernel_api_range: ">=1.0.0 <2.0.0"
signature:
  alg: ed25519
  key_id: "org:neteng/signing-key-2026"
  digest: "sha256:9f86d081884c7d659a2feaa0c55ad015..."
dependencies:
  - id: base.identity
    version_range: "^1.2.0"

schema_kinds:
  - name: RackUnitAllocation
    fields:
      rack_id: { type: entity_ref, target_kind: "net.core.Rack", plane: intended, required: true }
      face:    { type: enum, values: [front, rear], plane: intended, required: true }
      u_span:  { type: int4range, bounds: "[)", plane: intended, required: true }
    constraints:
      - id: rack_u_no_overlap
        primitive: range_non_overlap
        enforcement: write_time_invariant
        scope: [rack_id, face]
        field: u_span
        operator: "&&"

  - name: Prefix
    fields:
      vrf_id: { type: entity_ref, target_kind: "net.core.VRF", plane: intended, required: true }
      cidr:   { type: cidr, family: any, plane: intended, required: true }
      role:   { type: enum, values: [aggregate, container, leaf], plane: intended, required: true }
    constraints:
      - id: prefix_disjoint_leaves
        primitive: prefix_containment_or_disjoint
        enforcement: write_time_invariant
        scope: [vrf_id]
        field: cidr
        mode: hierarchy_disjoint_peers # disjoint_flat | hierarchy_disjoint_peers | hierarchy_allow_overlap
        role_field: role               # materialized static enum discriminator
        container_roles: [aggregate, container]
        leaf_roles: [leaf]

  - name: Endpoint
    fields:
      admin_state: { type: enum, values: [active, maintenance, drained], plane: intended, field_owner: intended, required: true }
      mtu:
        type: int32
        plane: paired
        owners: { intended: intended, observed: observed }
        intended_constraints: { required: true, range: [1500, 9000] }
        observed_constraint: warn_and_drift # default; "enforce" opt-in only
        drift_policy:
          mode: exact_equality
          severity: warning
          alert_policy_hint: { debounce_ms: 5000 } # external consumer hint ONLY; ignored by kernel
      oper_status:   { type: enum, values: [up, down, testing], plane: observed, field_owner: observed }
      serial_number: { type: string, max_len: 64, plane: observed, field_owner: observed, sensitivity: internal }
      bgp_auth_ref:  { type: secret_ref, schemes: [vault, env, sops, k8s-secret], plane: intended, field_owner: intended, sensitivity: confidential }
    # Optional closed 6-key non-executable UI hints (ALWAYS additive_compatible; zero storage_epoch bump)
    ui_hints:
      display_field: name
      list_columns: [name, admin_state, mtu, oper_status]
      field_sections:
        - { label: "Intended", fields: [name, admin_state, mtu, bgp_auth_ref] }
        - { label: "Observed", fields: [oper_status, serial_number] }
      status_mapping: { up: ok, testing: warn, down: error, active: ok, maintenance: warn, drained: muted }
      unit_suffix: { mtu: "B" }
      default_sort: { field: name, dir: asc }

relation_kinds:
  - name: uplink
    from_kinds: ["net.core.Endpoint"]
    to_kinds:   ["net.core.Endpoint"]
    cardinality: many_to_many
    cascade_delete: restrict
    plane: intended
    constraints:
      - id: uplink_dag_acyclic
        primitive: dag_acyclic
        enforcement: write_time_invariant
        scope: []
        mode: indexed_walk             # pure WITH RECURSIVE ... UNION (no closure table)
        max_traversal_nodes: 10000
        max_witness_hops: 64

extensions:
  cel_gates:
    - id: u_span_within_rack_height
      enforcement: pre_merge_gate
      applies_to_kinds: ["net.core.RackUnitAllocation"]
      reverse_dependencies:            # mandatory when referencing ref()/incoming()
        - { kind: "net.core.Rack", field: "u_height", join_via: "field:rack_id", max_affected_rows: 256 }
      max_cost_units: 2000
      expression: "self.intended.u_span.lower >= 1 && self.intended.u_span.upper <= ref(self.intended.rack_id).intended.u_height + 1"
```

### Bounded CEL Host Helper Contract
| Signature | Bound | Cost | Overflow Behavior |
| :--- | :--- | :--- | :--- |
| `ref(entity_id: string) -> EntityView` | Max `8` calls/gate | `50` units/call | `CONSTRAINT_BUDGET_EXCEEDED` |
| `incoming(target, rel_kind, cap) -> list<EdgeView>` | `cap <= 500` | `10` units/row | `CONSTRAINT_BUDGET_EXCEEDED` |
| `outgoing(src, rel_kind, cap) -> list<EdgeView>` | `cap <= 500` | `10` units/row | `CONSTRAINT_BUDGET_EXCEEDED` |
| `sum(vals: list<num>) -> num` | Bounded by `max_fan_in <= 500` | `1` unit/item | `CONSTRAINT_BUDGET_EXCEEDED` |

Every `pre_merge_gate` referencing external Entities **must** declare `reverse_dependencies[]` so shrinking `Rack.u_height` re-checks referencing `RackUnitAllocation` rows inside the merge transaction (capped at `max_affected_rows: 256`).

### Field Sensitivity Classification (`marrow.pack/v1`)
- Schema Kind fields accept an optional `sensitivity` attribute: `public`, `internal`, `confidential`, or `pii`.
- Omitted `sensitivity` defaults to `public`.
- The kernel redacts `confidential` field values unless the Capability grants `read:confidential`.
- The kernel redacts `pii` field values unless the Capability grants `read:pii`.
- Redacted fields return a redaction marker across HTTP/JSON, SSE, MCP, and export responses.

---

## 3. Migration Bundle & Schema Compatibility Contract (`api_version: marrow.migration/v1`)

Semver delta classes: `additive_compatible` | `tightening_narrowing` (`optional -> required`, range narrowing, new Constraint Primitive) | `breaking_incompatible` (removals, type changes, plane changes).

If upgrading `main` violates any pre-existing row, upgrade fails atomically with `SCHEMA_INCOMPATIBLE` (`migration_required: true`) unless accompanied by an Ed25519-signed `migration.yaml` (`CONV-05`):

```yaml
api_version: marrow.migration/v1
pack_id: net.core
from_version: "1.0.0"
to_version: "2.0.0"
signature: { alg: ed25519, digest: "sha256:7d12e9..." }
rules:
  - { target: "Endpoint.mtu", plane: intended, op: set_default_if_null, value: 1500 }
  - { target: "Endpoint.mtu", plane: intended, op: clamp_range, min: 1500, max: 9000 }
  - { target: "RelationKind.uplink", op: reject_on_cycle }
```

*Hard Rule (`CONV-05`):* `clamp_range` and `set_default_if_null` run **exclusively** inside an operator-signed `migration.yaml` backfill cutover.
Never apply them as silent runtime coercion or mutate `observed.*`.

---

## 4. Capability Token, Field Ownership & `207 Partial Accepted` Contract

Signed short-lived PASETO v4 / Ed25519 JWT token:
```json
{
  "cap_version": "1.0",
  "token_id": "cap_01940b12-7c00-7000-8000-000000000010",
  "principal_id": "rcn_reconciler-lldp",
  "principal_type": "reconciler",
  "actor_id": "agt_01940b12-7c00-7000-8000-000000000099",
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
- **Delegation Claim (`actor_id`):** Optional `actor_id` identifies the acting agent or extension delegated by `principal_id`.
- **Sensitivity Scopes:** Capabilities must list `read:confidential` or `read:pii` in `allowed_operations` to read those classified fields.
- **Lock-Time Verification:** `entity_filter` evaluates against `main@S_head` **inside** `branches(0) FOR UPDATE`.
- **`batch_mode: "per_plane_partial"` (`207 Partial Accepted`):** Strictly scoped to authorization-level per-plane separation. Unauthorized plane fields reject with `FIELD_OWNER_VIOLATION` (`retryable: false`); valid authorized plane writes commit atomically as one Snapshot. Any schema-type or constraint error *inside* the accepted plane rolls back that entire plane (`422 CONSTRAINT_VIOLATION`).
- **`batch_mode: "strict_atomic"`:** Aborts all planes on any single violation.
- **Canonical Drift Payload (`CONV-03`, `CONV-04`):**
```json
{
  "drift_id": "drf_01940b12-7d10-7000-8000-000000000001",
  "branch_id": 0,
  "entity_id": "01940b12-7c00-7000-8000-000000000007",
  "field_name": "mtu",
  "status": "open",
  "severity": "warning",
  "intended_value": 9000,
  "observed_value": 1500,
  "intended_snapshot_id": "0@1",
  "observed_snapshot_id": "0@0",
  "first_diverged_at": "2026-12-23T01:10:02Z",
  "alert_policy_hint": { "debounce_ms": 5000 }
}
```

---

## 5. Transactional Outbox Polling & Idempotency Contract

- **Cursor Format:** Opaque base64 encoding `{ partition_date, branch_id, snapshot_seq, event_idx }`. Consumers of `main` (`branch_id = 0`) observe strictly gapless `outbox_seq` with zero cross-branch lock contention.
- **Wakeup & Backpressure:** `pg_notify('marrow_outbox', branch_id::text)` hints active OpenAPI 3.1 HTTP/JSON + SSE streams (gRPC deferred post-v1).
  `250 ms` jittered polling (`SELECT ... WHERE partition_date >= $d AND (branch_id, snapshot_seq, event_idx) > ($b, $s, $i)`) guarantees zero missed events without logical replication slots.
- **Retention:** 14-day daily partitions; expired cursors return `CURSOR_EXPIRED { earliest_available_cursor }` prompting full Snapshot resync.
- **Idempotency Replay:** Duplicate `(principal_id, branch_id, idempotency_key)` with matching SHA-256 `request_digest` replays `cached_receipt` (`200` or `207`, `<= 16 KiB`, 7-day TTL). Mismatched `request_digest` returns `409 Conflict` (`IDEMPOTENCY_KEY_REUSED`).
- **Reserved Outbox Seam:** Optional external event sinks (message brokers, webhooks) attach exclusively behind `OutboxSinkAdapter` reading this polling contract.
