# Marrow Clean-Slate Domain Glossary

This file contains canonical domain terminology only. Implementation details, libraries, wire formats, and storage choices are explicitly excluded.

## Terms

**Entity**
A uniquely identified, typed infrastructure or system record belonging to exactly one Schema Kind, carrying typed attributes split between Intended Plane and Observed Plane.

**Schema Kind**
A named, versioned type definition inside a Schema Pack that declares an Entity's attributes, mutability plane, uniqueness keys, allowed Relations, and Constraint Primitives.

**Schema Pack**
A versioned, signed bundle of Schema Kinds, Relation Kinds, and Constraint Primitive bindings.
It adds domain semantics without modifying Marrow's kernel.

**Relation**
A typed, directed link from a source Entity to a target Entity.
It carries optional typed attributes governed by its Relation Kind.

**Relation Kind**
A named, versioned edge definition inside a Schema Pack.
It specifies allowed source and target kinds, cardinality, cascade behavior, and structural invariants (like acyclicity).

**Constraint Primitive**
A kernel-defined algebraic invariant rule (such as uniqueness, range non-overlap, prefix containment, or DAG acyclicity).
A Schema Pack binds it for deterministic write-time enforcement.

**Branch**
An isolated, copy-on-write or logically versioned state line derived from a parent Snapshot where Mutations accumulate without altering `main` until merged.

**Snapshot**
An immutable, content- or sequence-identified point-in-time state of a Branch, readable reproducibly by humans, external reconcilers, and AI agents.

**Mutation**
An atomic, attributed state change proposing creation, update, or deletion of Entities, Relations, or Schema Pack bindings on a target Branch.

**Mutation Proposal**
A reviewable bundle of Mutations on a non-`main` Branch awaiting invariant validation, policy checks, conflict resolution, and atomic merge into a target Branch.

**Intended Plane (`spec`)**
The subset of an Entity's or Relation's attributes representing desired state authored by operators, automation pipelines, or approved AI agent Mutation Proposals.

**Observed Plane (`observed`)**
The subset of an Entity's or Relation's attributes representing reality reported by external discovery systems, telemetry collectors, or Reconcilers.

**Field Owner**
The explicitly declared authority (`intended`, `observed`, or `shared-policy`) governing which plane or external principal may write a specific attribute or Relation.

**Drift**
A first-class, deterministically computed divergence record.
The kernel emits Drift when a paired field's Observed Plane value differs from its Intended Plane value.

**Reconciler**
An external process that reads external system state and submits Observed Plane updates under Field Owner credentials.
It may read Intended Plane Snapshots for actuation.

**Extension Seam**
A stable, versioned interface contract for external code, services, or Schema Packs.
Extensions attach without modifying kernel source or violating kernel invariants.

**Capability**
An explicit, least-privilege permission token scoping which Schema Kinds, Branches, Field Owner planes, operations, and mutation budgets a principal or extension may exercise.

**Principal**
An authenticated human user, service account, Reconciler, or AI agent identity to which Capabilities and audit provenance are bound.

**Provenance Record**
An immutable audit entry binding every accepted Mutation to its Principal, source Branch, parent Snapshot, causal request identifier, rationale metadata, and timestamp.

**UI Extension**
A versioned third-party visual package contributing custom views (tabs, topology views, pages, or widgets).
It extends Marrow's web interface without rebuilding the core frontend.

**Extension Slot**
A named, bounded host-rendered mount point inside Marrow's web interface declaring allowed presentation modes, layout constraints, and data-scoping contracts for attached UI Extensions.

**Host SDK**
The versioned, typed contract between Marrow's web host and a UI Extension.
It provides Branch-scoped reads, Mutation Proposals, navigation, theme tokens, and capability-checked events.

**Active Branch Context**
The currently selected Branch, Snapshot, or dry-run session in a user's workspace.
The host automatically scopes every UI Extension read and Mutation to it.

**Storage Epoch**
A monotonic physical storage generation allocated for a Schema Kind.
The kernel increments it only when column type changes require side-by-side table replacement.

**Schema Bundle**
An immutable, content-hashed snapshot of the active set of Schema Pack versions pinned to a Branch or Snapshot.

**Migration Bundle**
An explicitly signed, deterministic data-transformation specification supplied by an operator when upgrading `main` across a narrowing or breaking Schema Pack version change.

**Split Watermarks**
Separate monotonic commit counters on a Branch (`last_snapshot_seq`, `last_intended_seq`, `last_observed_seq`) alongside `pinned_schema_bundle_id`.
They let disjoint Observed Plane churn proceed without invalidating Intended Plane approvals.

**Hot Pin**
A time-bounded retention hold preventing background history compaction from removing closed Snapshot intervals referenced by an active Branch.

**Cold Rebase**
The state an open Branch enters after its Hot Pin expires.
Delta rows stay intact, hot retention releases, and merging requires re-validation against head.

**Theme Pack**
A signed, non-executable bundle of named light and dark design token palettes extending Marrow's visual appearance without raw CSS.

**Security Audit Record**
An immutable, hash-chained control-plane audit entry recording authentication, revocation, policy reload, data export, and break-glass events.
