# Marrow Clean-Slate Core Primitives & Data Model

- **Status:** Ratified Baseline (Phase 3 — Closes `CONV-01`–`CONV-06`).
- **Date:** 2026-12-23.
- **Deliverable:** Storage DDL, Branch overlays, Constraint Slot Tables, `branch_slot_overrides`, `entity_index`, `pool_leases`, Drift, Provenance, and `outbox_events`.
- **Backing Store:** Single **PostgreSQL 18+** instance inside a modular-monolith binary (`constitution.md` Principles 2–3).

---

## 1. Canonical Identifier & Type Conventions (`CONV-02`, `CONV-03`, `CONV-04`)

| Identifier | SQL Column Type | Wire Format | Generation & Uniqueness |
| :--- | :--- | :--- | :--- |
| `entity_id` | `uuid` | Lowercase hyphenated UUIDv7 string | Immutable entity anchor (`slug` lives as a scoped-unique typed attribute) |
| `branch_id` | `bigint` | Integer (`0` = `main`) | Monotonic; paired with unique human `name` (`"main"`, `"b/agent-42"`) |
| `snapshot_seq` | `bigint` | Integer | Strictly gapless monotonic sequence **per `branch_id`** |
| `snapshot_id` | *(derived)* | `"<branch_id>@<snapshot_seq>"` | e.g., `"0@0"`, `"0@1"`, `"42@2"` (`S0`/`S1` used in prose only) |
| `schema_bundle_id` | `text` | `"bndl_<16-hex-sha256>"` | Content-addressed digest of pinned Schema Pack versions |
| `principal_id` | `text` | `"usr_<uuidv7>"`, `"agt_<uuidv7>"`, `"rcn_<name>"` | Opaque stable identity bound to Capabilities and Provenance |
| `actor_id` | `text` *(optional)* | `"agt_<uuidv7>"`, `"ext_<id>"` | Optional delegating agent or extension acting for `principal_id` |
| `drift_id` | `text` | `"drf_<uuidv7>"` | Surrogate ID per Drift episode (re-opening allocates a new ID) |
| `provenance_id` | `text` | `"prov_<uuidv7>"` | Immutable audit identifier for every committed Mutation / merge |
| `audit_id` | `text` | `"aud_<uuidv7>"` | Immutable control-plane Security Audit Record identifier |
| `proposal_id` | `text` | `"prop_<uuidv7>"` | Reviewable Mutation Proposal identifier |
| `event_id` | `uuid` | Lowercase hyphenated UUIDv7 string | Unique transactional outbox event identifier |

**Canonical Drift Field Names (`CONV-04`):** Flat `intended_value` and `observed_value` JSON properties paired with `intended_snapshot_id` and `observed_snapshot_id` everywhere on the wire and in `outbox_events`.

**Canonical Error Codes:**
`FIELD_OWNER_VIOLATION` | `STALE_SNAPSHOT` | `CONSTRAINT_VIOLATION` (with `constraint_kind`: `unique_tuple | range_non_overlap | prefix_containment_or_disjoint | dag_acyclic | required_field | domain_range | missing_entity_ref`) | `CONSTRAINT_BUDGET_EXCEEDED` | `SCHEMA_INCOMPATIBLE` | `CONTEXT_CHANGED` | `REVERT_CONFLICT` | `DUPLICATE_FAILED_STATE` | `DIRECT_MAIN_WRITE_FORBIDDEN` | `RETRY_LIMIT_EXCEEDED` | `CURSOR_INVALID` | `CURSOR_EXPIRED` | `DRY_RUN_BUSY` | `LEASE_PREEMPTED`.

---

## 2. Core Kernel Tables & Physical Layout

### 2.1 Typed Dual-Plane Entity & Relation Storage
- **PostgreSQL Extension Prerequisite:** `CREATE EXTENSION IF NOT EXISTS btree_gist;` (required for `bigint`, `bytea`, and `uuid` columns inside `USING gist` exclusion constraints).
- **No EAV, No Catch-All JSONB:** Every `Schema Kind` allocates a pair of strongly typed tables per `(kind_id, storage_epoch)`:
  - `kind_<kind_id>_e<epoch>_spec` (Intended Plane)
  - `kind_<kind_id>_e<epoch>_obs` (Observed Plane)
- **Columns:** `(branch_id bigint, entity_id uuid, sys_from bigint, sys_to bigint, <typed declared fields...>)`.
- **Additive vs. Type-Change Evolution:** Nullable or constant-default additive fields execute `ALTER TABLE ... ADD COLUMN` with `lock_timeout = '2s'`. Type changes allocate `(kind_id, storage_epoch + 1)` via online dual-write backfill (`schema_upgrades`). Branches never create per-branch physical tables.
- **`paired` Fields:** Stored independently in `..._spec` and `..._obs`. Tightening constraints (`required`, `[min, max]`) enforce strictly on `intended` by default (`observed_constraint: "warn_and_drift"`; `"enforce"` opt-in only).
- **JSONB Guardrail:** Permitted only for explicitly typed non-indexable `map<string, scalar>` fields.
- **Entity Anchor, Namespaces & Relations:** `entity_index (branch_id bigint, namespace_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000', entity_id uuid, kind_id text, sys_range int8range)` anchors existence for `FR-03` referential integrity and multi-tenant isolation (`ADR-0006`). Every Constraint slot `scope_key` is prefixed with the 16-byte `namespace_id`. One atomic Branch may span multiple namespaces when the caller's PASETO `v4.public` Capability grants write scopes for every touched `namespace_id`. `relations (branch_id bigint, relation_id uuid, relation_kind text, src_id uuid, dst_id uuid, sys_range int8range, <typed edge attrs>)` stores typed directed links.

### 2.2 Metadata, Branch Watermarks, Schema Upgrades & Ownership

```sql
-- Single-row kernel epochs persisted for crash/PITR safety (ADR-0007, ADR-0019).
CREATE TABLE IF NOT EXISTS kernel_meta (
    singleton       boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    ddl_epoch       bigint  NOT NULL DEFAULT 1,
    restore_epoch   uuid    NOT NULL,
    last_outbox_seq bigint  NOT NULL DEFAULT 0
);
ALTER TABLE kernel_meta ADD COLUMN IF NOT EXISTS last_outbox_seq bigint NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS branches (
    branch_id               bigint      PRIMARY KEY, -- 0 = 'main'
    name                    text        UNIQUE NOT NULL,
    parent_branch_id        bigint,
    base_snapshot_seq       bigint      NOT NULL DEFAULT 0,
    pinned_schema_bundle_id text        NOT NULL,    -- bndl_<hex16>
    status                  text        NOT NULL CHECK (status IN (
                              'open', 'pending_human_approval',
                              'conflict_requires_rebase', 'merged',
                              'aborted', 'expired_retry_limit'
                            )),
    pin_state               text        NOT NULL CHECK (pin_state IN (
                              'pinned', 'cold_rebase_required', 'released'
                            )),
    last_snapshot_seq       bigint      NOT NULL DEFAULT 0,
    last_intended_seq       bigint      NOT NULL DEFAULT 0,
    last_observed_seq       bigint      NOT NULL DEFAULT 0,
    hot_pin_expires_at      timestamptz,
    created_at              timestamptz NOT NULL DEFAULT now(),
    CHECK (branch_id = 0 OR pin_state <> 'pinned' OR hot_pin_expires_at IS NOT NULL)
);

CREATE TABLE snapshots (
    branch_id           bigint      NOT NULL,
    snapshot_seq        bigint      NOT NULL,
    parent_snapshot_seq bigint,
    schema_bundle_id    text        NOT NULL,
    commit_plane        text        NOT NULL, -- intended | observed | schema | mixed_merge
    provenance_id       text        NOT NULL,
    committed_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (branch_id, snapshot_seq)
);

CREATE TABLE schema_bundles (
    bundle_id             text        PRIMARY KEY, -- bndl_<hex16>
    pack_manifest_digests jsonb       NOT NULL,
    compatibility_class   text        NOT NULL,    -- additive_compatible | tightening_narrowing | breaking_incompatible
    created_at            timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS schema_kind_registry (
    kind_id          text        NOT NULL,
    pack_id          text        NOT NULL,
    kind_name        text        NOT NULL,
    storage_epoch    bigint      NOT NULL CHECK (storage_epoch >= 1),
    spec_table       text        NOT NULL,
    obs_table        text        NOT NULL,
    spec_columns     text[]      NOT NULL DEFAULT '{}',
    obs_columns      text[]      NOT NULL DEFAULT '{}',
    schema_bundle_id text        NOT NULL,
    field_rules_json jsonb       NOT NULL DEFAULT '[]'::jsonb,
    field_ids_json   jsonb       NOT NULL DEFAULT '{}'::jsonb,
    is_active        boolean     NOT NULL DEFAULT true,
    created_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (kind_id, storage_epoch),
    UNIQUE (spec_table),
    UNIQUE (obs_table)
);
ALTER TABLE schema_kind_registry ADD COLUMN IF NOT EXISTS field_rules_json jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE schema_kind_registry ADD COLUMN IF NOT EXISTS field_ids_json jsonb NOT NULL DEFAULT '{}'::jsonb;

CREATE TABLE schema_upgrades (
    upgrade_id                uuid        PRIMARY KEY,
    target_branch_id          bigint      NOT NULL,
    from_bundle_id            text        NOT NULL,
    to_bundle_id              text        NOT NULL,
    migration_bundle_id       text,
    status                    text        NOT NULL CHECK (status IN (
                                'dual_write_backfill', 'ready_to_cutover',
                                'committed', 'failed_violations', 'aborted'
                              )),
    cutover_start_snap        bigint      NOT NULL,
    backfill_cursor_entity_id uuid,
    pending_violations_count  bigint      NOT NULL DEFAULT 0,
    created_at                timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE upgrade_violations (
    upgrade_id        uuid   NOT NULL,
    entity_id         uuid   NOT NULL,
    binding_id        bigint NOT NULL,
    field_or_relation text   NOT NULL,
    error_code        text   NOT NULL,
    actual            jsonb,
    witness_path      jsonb,
    PRIMARY KEY (upgrade_id, entity_id, binding_id, field_or_relation)
);

CREATE TABLE branch_tombstones (
    branch_id      bigint NOT NULL,
    kind_id        text   NOT NULL,
    entity_id      uuid   NOT NULL,
    plane          text   NOT NULL,
    deleted_at_seq bigint NOT NULL,
    PRIMARY KEY (branch_id, kind_id, entity_id, plane)
);

-- Shadow registry for inherited main@S_base constraint slots (branch_id > 0 ONLY).
-- Multi-commit rule: first_override_seq is IMMUTABLE once written; subsequent edits
-- or deletes on branch B update last_override_kind only (zero overlapping range rows).
CREATE TABLE branch_slot_overrides (
    branch_id          bigint NOT NULL CHECK (branch_id > 0),
    binding_id         bigint NOT NULL,
    entity_id          uuid   NOT NULL,
    first_override_seq bigint NOT NULL,
    last_override_kind text   NOT NULL CHECK (last_override_kind IN ('modified', 'deleted')),
    PRIMARY KEY (branch_id, binding_id, entity_id)
);

CREATE TABLE managed_fields (
    entity_id    uuid        NOT NULL,
    plane        smallint    NOT NULL, -- 1 = intended, 2 = observed, 3 = shared-policy
    field_id     smallint    NOT NULL,
    principal_id text        NOT NULL,
    snapshot_seq bigint      NOT NULL,
    updated_at   timestamptz NOT NULL,
    PRIMARY KEY (entity_id, plane, field_id)
);
```

### 2.3 Synchronous Drift, Provenance, Outbox & Idempotency (`CONV-02`, `CONV-04`)

```sql
CREATE TABLE drift_records (
    drift_id             text        PRIMARY KEY, -- drf_<uuidv7>
    branch_id            bigint      NOT NULL,
    entity_id            uuid        NOT NULL,
    kind_id              text        NOT NULL,
    field_name           text        NOT NULL,
    intended_value       jsonb,
    observed_value       jsonb,
    intended_snapshot_id text,
    observed_snapshot_id text,
    status               text        NOT NULL CHECK (status IN ('open', 'resolved')),
    severity             text        NOT NULL CHECK (severity IN ('warning', 'critical')),
    detected_snap_seq    bigint      NOT NULL,
    resolved_snap_seq    bigint,
    first_diverged_at    timestamptz NOT NULL,
    last_observed_at     timestamptz NOT NULL,
    sys_range            int8range   NOT NULL CHECK (NOT isempty(sys_range))
);
CREATE UNIQUE INDEX idx_drift_one_open
    ON drift_records (branch_id, entity_id, field_name)
    WHERE status = 'open';
-- Zero min_dwell_ms in kernel: Drift commits synchronously inside Snapshot tx (FR-01, FR-13).

CREATE TABLE provenance_records (
    provenance_id         text        PRIMARY KEY, -- prov_<uuidv7>
    proposal_id           text,                    -- prop_<uuidv7>
    branch_id             bigint      NOT NULL,
    snapshot_seq          bigint      NOT NULL,
    parent_snapshot_seq   bigint,
    principal_id          text        NOT NULL,
    actor_id              text,                    -- optional agt_<uuidv7> | ext_<id>
    principal_type        text        NOT NULL,    -- human | agent | reconciler | system
    capability_id         text,
    schema_bundle_id      text        NOT NULL,
    causal_request_id     text        NOT NULL,
    diff_digest           bytea       NOT NULL,    -- SHA-256
    diff_summary          jsonb       NOT NULL,
    policy_eval_digest    bytea,
    rationale_ref         text,                    -- <= 512B; stripped by default on agent reads
    reverts_provenance_id text,
    prev_provenance_hash  bytea       NOT NULL,    -- SHA-256 link per branch_id
    entry_hash            bytea       NOT NULL,    -- SHA-256 of canonical row + prev_provenance_hash
    committed_at          timestamptz NOT NULL DEFAULT now()
);
-- Per-branch_id hash chain advances under branches(branch_id) FOR UPDATE.

-- Valid PG 18+ partitioned PK includes partition_date.
CREATE TABLE outbox_events (
    partition_date    date        NOT NULL,
    branch_id         bigint      NOT NULL, -- 0 = 'main'
    snapshot_seq      bigint      NOT NULL, -- gapless per branch
    event_idx         integer     NOT NULL,
    outbox_seq        bigint,               -- gapless strictly on main (branch_id = 0) ONLY
    event_id          uuid        NOT NULL, -- UUIDv7
    idempotency_key   text,
    event_type        text        NOT NULL,
    schema_bundle_id  text        NOT NULL,
    principal_id      text        NOT NULL,
    causal_request_id text        NOT NULL,
    changed_planes    text[]      NOT NULL,
    entity_refs       uuid[]      NOT NULL,
    payload_json      jsonb       NOT NULL, -- inline when <= 16 KiB
    payload_ref       text,                 -- pointer when > 16 KiB
    occurred_at       timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (partition_date, branch_id, snapshot_seq, event_idx)
) PARTITION BY RANGE (partition_date);

CREATE TABLE idempotency_keys (
    principal_id    text        NOT NULL,
    branch_id       bigint      NOT NULL,
    idempotency_key text        NOT NULL CHECK (length(idempotency_key) BETWEEN 1 AND 256),
    request_digest  bytea       NOT NULL, -- SHA-256 of canonical request
    http_status     smallint    NOT NULL, -- 200 | 207 | 422
    cached_receipt  jsonb       NOT NULL CHECK (pg_column_size(cached_receipt) <= 16384),
    snapshot_seq    bigint,               -- NULL if rejected before commit
    expires_at      timestamptz NOT NULL, -- default now() + interval '7 days'
    PRIMARY KEY (principal_id, branch_id, idempotency_key)
);

CREATE TABLE revoked_principals (
    principal_id  text        PRIMARY KEY,
    min_issued_at timestamptz NOT NULL
);

CREATE TABLE IF NOT EXISTS namespaces (
    namespace_id            uuid        PRIMARY KEY,
    name                    text        UNIQUE NOT NULL,
    description             text,
    enforce_4eyes_on_admins boolean     NOT NULL DEFAULT false,
    archived_at             timestamptz,
    created_at              timestamptz NOT NULL DEFAULT now()
);

-- GDPR PII directory: erasure nulls PII without breaking audit hash chains.
CREATE TABLE IF NOT EXISTS auth_principals (
    principal_id   text        PRIMARY KEY,
    principal_type text        NOT NULL,
    external_sub   text        UNIQUE,
    display_name   text,
    email          text,
    erased_at      timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS auth_credentials (
    credential_id      text        PRIMARY KEY,
    principal_id       text        NOT NULL REFERENCES auth_principals(principal_id),
    adapter_kind       text        NOT NULL,
    public_key_or_hash bytea       NOT NULL,
    metadata_json      jsonb       NOT NULL DEFAULT '{}'::jsonb,
    disabled_at        timestamptz,
    created_at         timestamptz NOT NULL DEFAULT now()
);

-- Independent short control-plane tx under pg_advisory_xact_lock(0, 1); zero branches lock contention.
CREATE TABLE IF NOT EXISTS security_audit_log (
    audit_seq    bigint      PRIMARY KEY,
    audit_id     text        UNIQUE NOT NULL, -- aud_<uuidv7>
    event_kind   text        NOT NULL,
    principal_id text        NOT NULL,
    actor_id     text,
    namespace_id uuid,
    outcome      text        NOT NULL,
    reason_code  text,
    detail_json  jsonb       NOT NULL DEFAULT '{}'::jsonb,
    prev_hash    bytea       NOT NULL,
    entry_hash   bytea       NOT NULL,
    occurred_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS principal_ui_prefs (
    principal_id text        PRIMARY KEY,
    prefs_json   jsonb       NOT NULL CHECK (pg_column_size(prefs_json) <= 16384),
    updated_at   timestamptz NOT NULL DEFAULT now()
);

-- Soft TTL-bounded pool leases for concurrent pool.allocate_next (ADR-0009).
-- Expired rows are evicted lazily inline under pg_advisory_xact_lock (no timer required).
CREATE TABLE pool_leases (
    lease_id       uuid        PRIMARY KEY,
    branch_id      bigint      NOT NULL CHECK (branch_id > 0),
    binding_id     bigint      NOT NULL,
    scope_key      bytea       NOT NULL, -- prefixed with 16-byte namespace_id
    leased_cidr    cidr,
    leased_range   int8range,
    expires_at     timestamptz NOT NULL,
    CHECK ((leased_cidr IS NULL) <> (leased_range IS NULL))
);
CREATE INDEX idx_pool_leases_cidr_gist
    ON pool_leases USING gist (binding_id, scope_key, leased_cidr pg_catalog.inet_ops)
    WHERE leased_cidr IS NOT NULL;
CREATE INDEX idx_pool_leases_range_gist
    ON pool_leases USING gist (binding_id, scope_key, leased_range)
    WHERE leased_range IS NOT NULL;

-- Proposal lifecycle, 16-slot retry ring, external checks, and revert deltas.
-- All four tables use CREATE TABLE IF NOT EXISTS in bootstrap.sql.
CREATE TABLE IF NOT EXISTS proposals (
    proposal_id             text        PRIMARY KEY,
    branch_id               bigint      NOT NULL UNIQUE REFERENCES branches(branch_id),
    status                  text        NOT NULL CHECK (status IN (
                              'open', 'validating', 'rejected_violation', 'rejected_policy',
                              'conflict_requires_rebase', 'pending_human_approval',
                              'merged', 'aborted', 'expired', 'expired_retry_limit'
                            )),
    base_snapshot_seq       bigint      NOT NULL,
    target_schema_bundle_id text        NOT NULL,
    principal_id            text        NOT NULL,
    principal_type          text        NOT NULL,
    rebase_attempts         int         NOT NULL DEFAULT 0 CHECK (rebase_attempts >= 0),
    validation_failures     int         NOT NULL DEFAULT 0 CHECK (validation_failures >= 0),
    ring_cursor             smallint    NOT NULL DEFAULT 0 CHECK (ring_cursor BETWEEN 0 AND 15),
    last_error_code         text,
    policy_eval_digest      bytea,
    rationale_ref           text        CHECK (rationale_ref IS NULL OR octet_length(rationale_ref) <= 512),
    created_at              timestamptz NOT NULL DEFAULT now(),
    updated_at              timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS retry_hash_ring (
    branch_id          bigint      NOT NULL,
    slot_idx           smallint    NOT NULL CHECK (slot_idx BETWEEN 0 AND 15),
    state_digest       bytea       NOT NULL CHECK (octet_length(state_digest) = 32),
    failure_code       text        NOT NULL,
    target_bundle_id   text        NOT NULL,
    policy_eval_digest bytea,
    created_at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (branch_id, slot_idx),
    UNIQUE (branch_id, state_digest)
);

CREATE TABLE IF NOT EXISTS external_checks (
    check_id           text        PRIMARY KEY,
    proposal_id        text        NOT NULL REFERENCES proposals(proposal_id),
    snapshot_id        text        NOT NULL,
    producer_principal text        NOT NULL,
    name               text        NOT NULL,
    status             text        NOT NULL CHECK (status IN ('pass', 'fail', 'pending', 'stale')),
    required_for_merge boolean     NOT NULL DEFAULT false,
    summary            text        NOT NULL CHECK (octet_length(summary) <= 256),
    artifact_uri       text,
    signed_digest      text,
    reported_at        timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS provenance_deltas (
    provenance_id  text  PRIMARY KEY REFERENCES provenance_records(provenance_id),
    pre_post_cells jsonb NOT NULL,
    pre_post_edges jsonb NOT NULL DEFAULT '[]'::jsonb
);
```

`provenance_deltas` stores unmasked `intended`-plane pre and post images solely for `PrepareRevert`. It never stores `observed` data. It never enters `diff_summary` or `outbox_events`.

### 2.4 Schema Evolution DDL vs. `storage_epoch` & Prepared-Statement Pool Safety (`SQLSTATE 0A000`)

| Schema Change | Entity-Table DDL | `storage_epoch` Bump? | Locking & Enforcement Mechanism |
| :--- | :--- | :--- | :--- |
| Add/tighten Constraint Primitive, add CEL gate, tighten `intended` `required`/range/enum, soft-deprecate field (`hidden_in_bundle`) | **None** | **No** | New immutable `binding_id` + Schema Compiler + signed Migration Bundle. **Ban PostgreSQL `CREATE TYPE ... AS ENUM` on entity columns** (store enums as `text` or `smallint`). |
| Add nullable or constant-default field (incl. adding missing plane column when promoting to `paired`) | `ALTER TABLE ... ADD COLUMN` (PG 11+ metadata-only) | **No** | `SET LOCAL lock_timeout = '2s'`, max 3 jittered retries. |
| Incompatible physical column type change (`int32 -> text`, `int4range -> int8range`, `text -> cidr`) or explicit physical column reclamation | New table pair `..._e<N+1>_{spec,obs}` | **Yes (`epoch + 1`)** | 5-step online dual-write backfill (`schema_upgrades`), `0 ms` `ACCESS EXCLUSIVE` cutover. |

**Prepared-Statement Pool Safety Contract (Eliminates `SQLSTATE 0A000`):**
1. **Ban `SELECT *`:** Every generated query projects explicit column lists derived from `(kind_id, storage_epoch, schema_bundle_id)`.
2. **Versioned Statement Keys + `ddl_epoch`:** Key prepared statements by `(stmt_kind, kind_id, storage_epoch, schema_bundle_id)`. Bump atomic `ddl_epoch` (plus `pg_notify('marrow_ddl_epoch', epoch::text)` for read replicas) on any `ADD COLUMN` or epoch cutover; pool checkout runs `DEALLOCATE ALL` when `conn.ddl_epoch < global_ddl_epoch`.
3. **Bounded Single Retry:** On `SQLSTATE 0A000` inside a millisecond cutover window, retry the transaction once after `DEALLOCATE` + re-prepare.

---

## 3. Four Kernel Constraint Slot Tables (Zero DCIM/IPAM Keywords, Zero O(N) Scans)

Every Schema Pack Constraint Primitive compiles to an immutable `binding_id`. Branch view resolution follows:

$$\text{View}(b) = (\text{Main}[S_{\text{base}}(b)] \setminus \text{Overrides}_b) \cup \Delta_b$$

| Primitive (`pack.yaml` name) | Kernel Slot Table(s) | Index / Exclusion Primitive | Branch Overlay Rule | Hard Bounds & Escape Hatch |
| :--- | :--- | :--- | :--- | :--- |
| **`unique_tuple`** | `constraint_unique_slots` | Partial B-tree `UNIQUE (binding_id, scope_key, key_hash, key_canonical) WHERE branch_id = 0 AND is_live AND NOT has_null` | Intra-branch partial `UNIQUE` + `(sys_from DESC)` base probe excluding `branch_slot_overrides` | `key_canonical <= 1024B` length-prefixed binary (`[u8 tag][u16 len][bytes]`); explicit `nulls_distinct` / `nulls_not_distinct` |
| **`range_non_overlap`** | `constraint_{int4,int8,tstz}range_slots` | `EXCLUDE USING gist (binding_id WITH =, scope_key WITH =, val_range WITH &&, sys_range WITH &&) WHERE (branch_id = 0)` (`CHECK NOT isempty`, `upper_inc(sys_range) = false`) | Matching `excl_*_branch` **with `sys_range WITH &&`** (`WHERE branch_id > 0`), two-phase close-before-insert commits, + GiST `val_range && $new AND sys_range @> $base_snap` excluding `branch_slot_overrides` (`first_override_seq <= $S_read`) | `fillfactor = 80`; non-HOT `2x` index write cost on updates |
| **`prefix_containment_or_disjoint`** | `constraint_cidr_slots` (`prefix_role IN ('container','leaf')`; **no `parent_entity_id`**) | `disjoint_flat`: core `inet_ops` GiST `EXCLUDE` (both `main` & `branch` with `sys_range &&`). Hierarchical (`hierarchy_disjoint_peers`, `hierarchy_allow_overlap`): non-exclusion GiST using core `pg_catalog.inet_ops` | Pure laminar CIDR trie checks over `(Main@S_base \ Overrides_B) ∪ Δ_B` (zero reparenting writes on intermediate `/16` insert!) | CEL filters materialize into static `prefix_role` at write time; **ban deprecated `btree_gist` `gist_inet_ops`/`gist_cidr_ops`** |
| **`dag_acyclic`** | `constraint_dag_edges` (`fillfactor = 80`; **no closure table!**) | **Pure `indexed_walk`:** `WITH RECURSIVE ... UNION` vertex-deduplicating reachability over partial live indexes `idx_dag_edges_live` & `idx_dag_edges_live_dst` (`WHERE upper_inf(sys_range)`) | Single unified CTE over `(G_base@S_base \ branch_slot_overrides) ∪ Δ_B` (handles additive edges, tombstones, and historical `@seq` reads identically) | `O(1)` 1-row edge delete; zero historical bloat; zero `2^63` `bigint` overflow; `LIMIT 10001` (`max_traversal_nodes = 10000`) → `CONSTRAINT_BUDGET_EXCEEDED` + `recommended_action` |

#### Exact Reference DDL & Two-Phase Branch Overlay Proof (`btree_gist` + Core `pg_catalog.inet_ops`)

```sql
CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE constraint_int4range_slots (
    branch_id  bigint    NOT NULL,
    binding_id bigint    NOT NULL,
    scope_key  bytea     NOT NULL,
    entity_id  uuid      NOT NULL,
    val_range  int4range NOT NULL CHECK (NOT isempty(val_range)),
    sys_range  int8range NOT NULL CHECK (NOT isempty(sys_range) AND upper_inc(sys_range) = false)
) WITH (fillfactor = 80);

ALTER TABLE constraint_int4range_slots
    ADD CONSTRAINT excl_int4range_main
    EXCLUDE USING gist (binding_id WITH =, scope_key WITH =, val_range WITH &&, sys_range WITH &&)
    WHERE (branch_id = 0);

-- sys_range WITH && is REQUIRED on branch exclusions so B@1 -> B@2 -> B@3 edits do not self-collide.
ALTER TABLE constraint_int4range_slots
    ADD CONSTRAINT excl_int4range_branch
    EXCLUDE USING gist (branch_id WITH =, binding_id WITH =, scope_key WITH =, val_range WITH &&, sys_range WITH &&)
    WHERE (branch_id > 0);

-- Laminar CIDR trie: NO parent_entity_id column (intermediate /16 inserts require 0 reparent writes).
CREATE TABLE constraint_cidr_slots (
    branch_id   bigint    NOT NULL,
    binding_id  bigint    NOT NULL,
    scope_key   bytea     NOT NULL,
    entity_id   uuid      NOT NULL,
    prefix_role text      NOT NULL CHECK (prefix_role IN ('container', 'leaf')),
    val_cidr    cidr      NOT NULL,
    sys_range   int8range NOT NULL CHECK (NOT isempty(sys_range) AND upper_inc(sys_range) = false)
) WITH (fillfactor = 80);

-- Uses core built-in pg_catalog.inet_ops (GiST). NEVER use deprecated btree_gist
-- gist_inet_ops / gist_cidr_ops (known silent missed-row bug & PG 19+ pg_upgrade blocker).
CREATE INDEX idx_cidr_slots_gist
    ON constraint_cidr_slots USING gist (
        branch_id, binding_id, scope_key, val_cidr pg_catalog.inet_ops, sys_range
    );

-- DAG acyclicity: pure indexed_walk (constraint_dag_closure REMOVED after PG 18.7 spike
-- measured 785.4x historical bloat, 27x slower writes, and exponential 2^depth path_count overflow).
CREATE TABLE constraint_dag_edges (
    branch_id  bigint    NOT NULL,
    binding_id bigint    NOT NULL,
    scope_key  bytea     NOT NULL,
    edge_id    uuid      NOT NULL,
    src_id     uuid      NOT NULL,
    dst_id     uuid      NOT NULL,
    sys_range  int8range NOT NULL CHECK (NOT isempty(sys_range) AND upper_inc(sys_range) = false),
    PRIMARY KEY (branch_id, binding_id, scope_key, edge_id, sys_range)
) WITH (fillfactor = 80);
CREATE UNIQUE INDEX idx_dag_edges_live
    ON constraint_dag_edges (branch_id, binding_id, scope_key, src_id, dst_id)
    WHERE upper_inf(sys_range);
CREATE INDEX idx_dag_edges_live_dst
    ON constraint_dag_edges (branch_id, binding_id, scope_key, dst_id, src_id)
    WHERE upper_inf(sys_range);

-- entity_index uniqueness guard (Defect #4): branch entity creation MUST reject any entity_id
-- already live in main@S_base (modifications MUST route through branch_slot_overrides).
CREATE UNIQUE INDEX idx_entity_index_live
    ON entity_index (branch_id, entity_id)
    WHERE upper_inf(sys_range);
```

- **Pure `indexed_walk` Reachability Probe (Live `main`):**
```sql
WITH RECURSIVE reach(node_id) AS (
    SELECT $v::uuid
    UNION
    SELECT e.dst_id
    FROM constraint_dag_edges e
    JOIN reach r ON e.src_id = r.node_id
    WHERE e.branch_id = 0 AND e.binding_id = $b AND e.scope_key = $s
      AND upper_inf(e.sys_range)
), bounded AS (
    SELECT node_id FROM reach LIMIT 10001
)
SELECT COALESCE(bool_or(node_id = $u::uuid), false) AS would_cycle, count(*) AS visited FROM bounded;
```

- **Two-Phase Commit Rule (Supports Atomic `E1 <-> E2` Swaps):** Run inside `branches($b) FOR UPDATE`.
  - **Phase A:** Close open rows (`upper_inf(sys_range)`) for every modified or deleted `entity_id` with `SET sys_range = int8range(lower(sys_range), $S_new, '[)')`.
    Upsert `branch_slot_overrides` (`ON CONFLICT DO UPDATE SET last_override_kind = EXCLUDED.last_override_kind`), preserving immutable `first_override_seq`.
  - **Phase B:** Insert all replacement `[S_new, ∞)` rows.
  - **Phase C:** Run the cross-overlay GiST probe against uncopied `main@S_base`:

```sql
SELECT s.entity_id, s.val_range
FROM constraint_int4range_slots s
WHERE s.branch_id = 0
  AND s.binding_id = $binding_id
  AND s.scope_key  = $scope_key
  AND s.val_range && $new_range
  AND s.sys_range @> $S_base::bigint
  AND NOT EXISTS (
      SELECT 1 FROM branch_slot_overrides o
      WHERE o.branch_id  = $b
        AND o.binding_id = $binding_id
        AND o.entity_id  = s.entity_id
        AND o.first_override_seq <= $S_read::bigint
  )
LIMIT 1;
```

---

## 4. Concurrency, Lock Hierarchy & Runtime Caps (`CONV-01`)

1. **Global Lock Acquisition Hierarchy (Prevents `40P01` Deadlocks):**
   1. `branches` rows (`FOR UPDATE`), sorted ascending by `branch_id` (`0` before `> 0`).
   2. `pg_advisory_xact_lock` keys, sorted ascending by `(binding_id, scope_key_hash_u64)`.
   3. Entity / slot rows, sorted ascending by `(table_oid, entity_id)`.
2. **Dry-Run Load-Shedding Cap (`CONV-01`):**
   - Process-wide semaphore default: **`max_inflight_dry_runs = 8`** (configurable up to `16` on dedicated hardware).
   - `SET LOCAL statement_timeout = '500ms'`, `SET LOCAL lock_timeout = '100ms'`.
   - Zero `branches FOR UPDATE` locks acquired; executes inside `READ ONLY` or rolled-back `SAVEPOINT`. Excess requests fail fast with `DRY_RUN_BUSY`.
3. **3-Way Merge Footprint Check:**
   - Verifies `expected_bundle == main.pinned_schema_bundle_id`.
   - Disjoint `observed`-only advances (`last_observed_seq` moving while `last_intended_seq` unchanged) **never** trigger `STALE_SNAPSHOT`.
   - Detects `value_vs_value`, `delete_vs_modify`, `delete_vs_reference` (lock-time `FR-03` endpoint check), and `schema_delta_violation`.
4. **Online Schema Upgrade (`schema_upgrades`):** 5-step dual-write hook + bounded backfill worker (`<= 500` rows/batch) + atomic `0 ms` `ACCESS EXCLUSIVE` cutover. Any `clamp_range` or default backfill executes strictly via an Ed25519-signed `migration.yaml` bundle (`CONV-05`).

---

## 5. Unified Retention & GC Policy Table (`CONV-06`)

| Store / Object | Default Hot Retention | Expiry / Archival Action | Rationale |
| :--- | :--- | :--- | :--- |
| **`outbox_events` partitions** | **14 days** (daily range partitions) | Detach partition; optional export via `OutboxSinkAdapter`. Expired cursors return `CURSOR_EXPIRED`. | Avoids `DELETE` dead-tuple bloat and eliminates WAL-pinning replication slots. |
| **`idempotency_keys`** | **7 days** TTL | Monolith GC task purges `expires_at < now()`. | Bounds retry-receipt table size from high-frequency Reconciler polling. |
| **Branch Hot Pin (`hot_pin_expires_at`)** | **4 hours** default (**6 hours** hard cap) | Transitions `pin_state` `'pinned' -> 'cold_rebase_required'`, releasing hot GiST `gc_watermark` even if `PENDING_HUMAN_APPROVAL`. | Prevents weekend approvals and orphan agent runs from bloating live GiST exclusion indexes. |
| **Closed `sys_range` slot rows** | Retained while `upper(sys_range) > gc_watermark` | Archived to cold history tables or purged per operator retention config; `REINDEX CONCURRENTLY` triggered above `40%` bloat. | Balances reproducible `base_snap` probes against `2x` non-HOT write amplification. |
| **`drift_records`** | Open rows: **indefinite**; Resolved rows: **90 days** hot | Resolved rows older than 90 days archived to cold storage partition (never silently overwritten). | Preserves audit history of flap/re-open episodes while keeping partial open index tiny. |
| **`provenance_records`** | **Indefinite** (operator-configurable archival) | Append-only; never mutated or deleted during rollbacks. | Guarantees 100% audit completeness (`QT-5`). |

---

## 6. Hard Boundary Matrix: Strictly IN Core vs. Strictly OUT of Core

| Strictly IN Core | Strictly OUT of Core |
| :--- | :--- |
| Single PostgreSQL 18+ `KernelStore` adapter & modular monolith binary | Kafka, RabbitMQ, Redis, Neo4j, Elasticsearch, Prefect, Debezium (`NG-6`) |
| Typed dual-plane Schema Kind tables + `Storage Epoch` upgrades | Hardcoded DCIM, IPAM, VLAN, BGP, K8s, or cloud tables (`NG-5`) |
| Four indexed Constraint Primitives (`unique_tuple`, `range_non_overlap`, `prefix_containment_or_disjoint`, `dag_acyclic`) | Untyped EAV tables or raw JSONB catch-all documents (`Principle 1`) |
| Snapshot-interval overlay branching (`O(1)` create), 3-way merge, revert | Custom WAL, B-tree/Prolly-tree, or dual-DB hybrid storage (`Principle 3`) |
| Synchronous `drift_records`, `managed_fields`, `provenance_records` | Alerting/flap-suppression timers (`min_dwell_ms`), workflow/CI runners (`NG-3`) |
| Transactional `outbox_events` & durable `idempotency_keys` | Raw time-series telemetry, packet traces, logs, blobs, secrets (`NG-1`, `NG-2`, `NG-4`) |
| Unified embedded CEL evaluator + narrow extension/UI host seams | Embedded Wasm/JS/Python VMs in v1 (`VETO-10`), LLM proxies, vector DBs/RAG |
