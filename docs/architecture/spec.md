# Marrow Clean-Slate Foundational Architecture Specification

**Status:** Draft Baseline (Phase 0 — Pre-Swarm)
**Date:** 2026-12-23
**Method:** Spec-Driven Development (SDD) adapted for foundational systems architecture. Requirements use EARS syntax (`WHEN`, `WHILE`, `IF ... THEN`, `WHERE`, and ubiquitous `THE SYSTEM SHALL`).

---

## 1. Scope & Explicit Non-Goals (Strictly OUT of Core)

Marrow's kernel exists solely to store, version, branch, validate, relate, and expose typed infrastructure and system state.

**Explicit Non-Goals (Refused in Core):**
- **NG-1 (No Raw Time-Series Telemetry):** Marrow MUST NOT store high-frequency metrics, counters, or packet traces. Only low-frequency Observed Plane state snapshots and pointers belong in Marrow.
- **NG-2 (No Plaintext Secrets Vault):** Marrow MUST NOT store raw passwords, private keys, or API tokens. Fields hold external vault references only.
- **NG-3 (No Workflow/CI Execution Engine):** Marrow emits versioned events and hosts bounded validation gates.
  It MUST NOT run DAG orchestrators, Terraform/Ansible runners, or SSH/SNMP polling loops in core.
- **NG-4 (No Unstructured Blob/Log Lake):** Large artifacts, PCAPs, raw CLI transcripts, and images live outside core behind content-addressed URI references.
- **NG-5 (No Hardcoded Domain Models):** Core MUST NOT hardcode DCIM, IPAM, cloud, or Kubernetes entity tables. All domain models ship as Schema Packs.
- **NG-6 (No Built-In Multi-Daemon Bus):** Core MUST NOT require Kafka, Neo4j, RabbitMQ, Redis, or Prefect to boot.

---

## 2. Core Functional & Invariant Requirements (EARS)

### 2.1 Kernel State, Branching & Referential Integrity
- **FR-01 (Snapshot Determinism):** `THE SYSTEM SHALL` identify every committed Branch state with a monotonic or content-addressed Snapshot ID.
  Repeated reads against the same Snapshot MUST return identical results.
- **FR-02 (Atomic Commit & Merge):** `WHEN` a Mutation or Proposal merges into a target Branch, `THE SYSTEM SHALL` apply all changes atomically or commit zero partial state.
  `WHERE` a Reconciler selects `per_plane_partial` mode, partial rejection applies strictly to authorization errors (`FIELD_OWNER_VIOLATION`).
  Every accepted plane MUST still commit or roll back atomically as one unit.
- **FR-03 (Referential Integrity on Branch):** `WHILE` a Branch is open, `THE SYSTEM SHALL` reject Relations whose source or target Entity is missing from that Branch view.
- **FR-04 (Three-Way Conflict Detection):** `WHEN` a target Branch advances past a source Branch base Snapshot, `THE SYSTEM SHALL` detect concurrent mutations.
  Checks cover attributes, Relations, and Schema Kinds.
  Merge MUST reject silent last-write-wins overwrites.
- **FR-05 (Operational Ceiling):** `THE SYSTEM SHALL` boot as one modular-monolith binary backed by at most one mandatory stateful store.

### 2.2 Extensible Schema & Deterministic Set-Math Constraints
- **FR-06 (Typed Schema Packs):** `WHEN` a Schema Pack registers or upgrades, `THE SYSTEM SHALL` validate Schema Kinds, Relation Kinds, types, and Constraint bindings statically.
  Untyped EAV tables or unvalidated JSON blobs MUST NOT replace typed fields.
- **FR-07 (Indexed Set-Math Primitives):** `WHERE` a Schema Pack binds a Constraint Primitive, `THE SYSTEM SHALL` enforce it deterministically on every write and merge without O(N) plugin scans.
  Required primitives: (a) scoped uniqueness, (b) non-overlapping ranges, (c) hierarchical prefix/CIDR containment, and (d) directed graph acyclicity (DAG).
- **FR-08 (Schema Compatibility Classification):** `WHEN` a Schema Pack changes version, `THE SYSTEM SHALL` classify deltas as `additive_compatible`, `tightening_narrowing`, or `breaking_incompatible` and bind a Schema Bundle per Branch.
  The kernel MUST reject narrowing or breaking upgrades violating `main` rows without a signed Migration Bundle.
  Tightening rules on `paired` fields enforce on `intended` by default (`observed_constraint: "warn_and_drift"`).
- **FR-09 (Core Domain Agnosticism):** `THE SYSTEM SHALL` express rack-unit collisions, prefix hierarchies, and dependency DAGs exclusively via Schema Packs binding Constraint Primitives.
  Kernel storage logic MUST contain zero DCIM or IPAM keywords.

### 2.3 Extension Seams, Ownership & External Integration
- **FR-10 (Zero-Fork Extensibility):** `THE SYSTEM SHALL` attach third-party Schema Packs, deterministic validators, and external Reconcilers through versioned Extension Seams.
  Extensions MUST NOT fork kernel code.
- **FR-11 (Least-Privilege Sandboxing):** `IF` a custom validator or transform runs in-process, `THEN THE SYSTEM SHALL` run it with zero ambient authority and bounded CPU/memory limits.
  It gets no arbitrary filesystem, network, or environment access.
- **FR-12 (Dual-Plane Field Ownership):** `THE SYSTEM SHALL` enforce Field Owner tags (`intended`, `observed`, or `shared-policy`) per attribute and Relation.
  `WHEN` a Reconciler submits an Observed Plane update, `THE SYSTEM SHALL` reject Intended Plane edits without an explicit Intended Capability.
- **FR-13 (First-Class Drift Representation):** `WHEN` an Observed Plane write differs from a paired Intended Plane value, `THE SYSTEM SHALL` store both values independently.
  It emits a deterministic Drift record inside the committing Snapshot without overwriting either plane.
  Kernel transactions use zero wall-clock timers; alert flap suppression belongs exclusively to external consumers.
- **FR-14 (Reliable Event Emission):** `WHEN` a Snapshot commits on a Branch, `THE SYSTEM SHALL` persist a durable change event atomically with the state commit.
  Downstream adapters consume events idempotently with cursor replay and zero dual-write loss.

### 2.4 AI & Agentic Safety Surface
- **FR-15 (No Direct Agent Writes to `main`):** `IF` an autonomous AI agent attempts a direct write to `main`, `THEN THE SYSTEM SHALL` reject it.
  Agent writes MUST route through an isolated Branch and approved Mutation Proposal gate.
- **FR-16 (Context-Lean Introspection):** `WHEN` an AI agent inspects a 100,000+-Entity graph, `THE SYSTEM SHALL` return bounded, paginated, progressive-disclosure summaries.
  Responses enforce kind catalogs, depth caps, field projections, cursors, and caller byte budgets.
- **FR-17 (Dry-Run & Pre-Merge Policy Gates):** `WHEN` an AI agent submits a Mutation Proposal, `THE SYSTEM SHALL` run Constraint validation, diffing, blast-radius counts, and policy checks.
  Merge into `main` is blocked until every gate passes.
- **FR-18 (Deterministic Provenance & Rollback):** `WHEN` a Mutation Proposal merges into `main`, `THE SYSTEM SHALL` attach an immutable Provenance Record linking Principal, Branch, Snapshot, diff, and causal trace.
  `THE SYSTEM SHALL` support single-operation rollback subject to conflict checks on newer mutations.

### 2.5 Frontend / Web UI Extensibility
- **FR-19 (Zero-Rebuild UI Extension Mounting):** `WHEN` a user installs a UI Extension declaring Extension Slots (tabs, canvases, pages, or widgets), `THE SYSTEM SHALL` mount it at runtime.
  Core frontend rebuilds, re-bundling, or forks MUST NOT be required.
- **FR-20 (Branch-Context Awareness):** `WHILE` viewing a non-`main` Branch or dry-run session, `THE SYSTEM SHALL` scope UI Extension reads to the Active Branch Context via the Host SDK.
  Mutations MUST include `{ expected_context_epoch, expected_branch_id, idempotency_key }`; mismatches return `CONTEXT_CHANGED` without rewriting Branches.
  Core rejects mutations outside the extension's Capability and Active Branch Context.
- **FR-21 (Upgrade Survival):** `WHEN` Marrow upgrades React, its bundler, or CSS internals, `THE SYSTEM SHALL` keep existing UI Extensions compatible on supported Host SDK versions.
  Plugin recompilation MUST NOT be required.
- **FR-22 (Zero Ambient Auth & Style Isolation):** `THE SYSTEM SHALL` prevent third-party UI Extensions from reading host cookies, `localStorage`, `sessionStorage`, or privileged `window` globals.
  Extension styles MUST NOT mutate host layout or sibling Extension Slots.

---

## 3. Mandatory Cross-Layer Stress-Test Acceptance Criteria

Phase 2 cannot sign off until both traces below are specified down to exact state transitions, conflict payloads, lock/concurrency semantics, and recovery steps.

### Trace A: Schema Evolution Mid-Branch
- **Scenario:**
  1. At Snapshot `S0`, Schema Pack `net.core@1.0.0` defines `Endpoint` with optional `mtu` (`integer`) and `uplink` (`Relation`, unbounded).
  2. AI agent `agent-planner` opens Branch `b/agent-42` from `S0` and stages 15 `Endpoint` Mutations.
     Some omit `mtu`, some set `mtu = 9216`, and one introduces a cycle or invariant error.
  3. While `b/agent-42` is open, operator `ops-lead` upgrades `net.core` to `2.0.0` on `main` (`S1`).
     It requires `mtu` in `[1500, 9000]` and adds a `DAG` acyclicity Constraint Primitive on `uplink`.
  4. `agent-planner` calls `propose_merge` / `rebase` on `b/agent-42` against `main` (`S1`).
- **Required Outcomes:**
  - `main` MUST remain strictly valid under `2.0.0`.
  - No silent coercion, silent drop of `mtu`, or partial merge may occur.
  - System returns a structured, machine-readable conflict/violation report naming the exact Schema Pack delta (`1.0.0 -> 2.0.0`), failing Entity IDs, violating fields, and violated Constraint Primitives.
  - Exact semantics for how `agent-planner` inspects the delta, repairs `b/agent-42`, re-validates, and merges—or deterministically aborts—must be defined.

### Trace B: Spec vs. Observed Ownership Clash
- **Scenario:**
  1. At Snapshot `0@0` (`main`), Entity `node-leaf-07` (UUIDv7) has `intended.admin_state = "active"` (owner=`ops`), `intended.mtu = 1500` (`paired`), `observed.mtu = 1500` (`paired`), `observed.oper_status = "down"` (owner=`reconciler-lldp`), and `observed.serial_number = null` (owner=`reconciler-lldp`).
  2. Operator opens Branch `b/maint-9` from `S0` setting `intended.mtu = 9000` and `intended.admin_state = "maintenance"`.
  3. Concurrently, `reconciler-lldp` observes real hardware state (`observed.mtu = 1500`, `observed.oper_status = "up"`, `observed.serial_number = "SN-9921"`) AND attempts a misconfigured write to `intended.admin_state = "active"`.
  4. `b/maint-9` merges into `main` at the same instant `reconciler-lldp` commits its observed batch.
- **Required Outcomes:**
  - `reconciler-lldp`'s attempt to overwrite `intended.admin_state` MUST fail deterministically without aborting unrelated valid observed writes (or define explicit atomic vs. per-plane batch semantics).
  - Neither `intended.mtu = 9000` nor `observed.mtu = 1500` overwrites the other.
  - Exact Snapshot ordering / concurrency control guarantees that `main` ends with `intended.mtu = 9000`, `observed.mtu = 1500`, and an explicit queryable Drift record (`mtu`: intended `9000` vs. observed `1500`).
  - Downstream actuation consumer sees deterministic monotonic event sequence without split-brain flicker.

---

## 4. Measurable Architectural Quality Targets
- **QT-1 (Boot Footprint):** Base single-binary + single-store deployment boots to healthy readiness with `<= 1` external database process and zero message brokers.
- **QT-2 (Constraint Complexity):** Range, CIDR, and uniqueness checks run in index-assisted sub-linear time up to `1,000,000` Entities per kind.
  No full-table scan occurs per write.
- **QT-3 (Branch Overhead):** Creating a new isolated Branch from a `1,000,000`-Entity Snapshot completes in O(1) metadata time (no full dataset copy).
- **QT-4 (Introspection Safety):** Every agent read interface enforces deterministic upper bounds on rows, graph hop depth, and serialized payload size.
- **QT-5 (Audit Completeness):** 100% of mutations merged to `main` carry a verifiable Provenance Record with actor identity, causal request ID, and schema version.
