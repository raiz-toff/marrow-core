# Marrow Clean-Slate Architecture Constitution

- **Status:** Ratified Baseline (v1.0.0).
- **Ratification Date:** 2026-12-23.
- **Scope:** Clean-slate foundational architecture for Marrow as a 10-year open-source source of truth.
  Prior repository code, schemas, and decisions are excluded from scope.

## Core Principles

### Principle 1: Anti-Abstraction Guardrail (Refuse the Inner-Platform)
- Marrow's kernel locks down a small, strongly typed, invariant-enforcing core.
  It MUST refuse to become an untyped EAV table or raw JSONB document dump.
- Any proposal claiming "universal adaptability" MUST declare **Strictly IN Core** and **Strictly OUT of Core** lists.
- Marrow MUST NOT embed domain-specific business logic (racks, VLANs, BGP ASNs, Pods) in the kernel binary.
  Domain semantics live exclusively in versioned **Schema Packs**.

**Rationale:** Untyped "everything databases" collapse into slow, distrusted CMDBs. Hardcoded domain models repeat NetBox's upgrade rigidity. Typed algebraic primitives plus externalized Schema Packs keep the kernel small while enforcing strict data integrity.

### Principle 2: Day-1 Operational Ceiling
- The base self-hosted Marrow deployment MUST boot as a single modular-monolith binary backed by **at most ONE mandatory stateful backing store**.
- Core MUST NOT require external brokers, graph databases, queues, or coordinators (Kafka, Neo4j, RabbitMQ, Redis, Prefect, Elasticsearch) to boot or serve requests.
- Scale-out or enterprise integrations (external brokers, read replicas, object stores, remote workers) MUST attach exclusively as optional **Adapters** behind internal **Seams**.

**Rationale:** Open-source infrastructure projects lose adoption when self-hosting demands a multi-daemon Kubernetes stack before recording the first entity.

### Principle 3: No Invented Database Engines (Anti-Hybrid-Soup Rule)
- Marrow MUST NOT design, implement, or maintain a novel database storage engine, custom WAL, custom B-tree/LSM-tree, or custom consensus protocol from scratch.
- Marrow MUST NOT glue conflicting primary stateful engines together (such as dual-writing a property graph and a relational database).
- Storage, indexing, transactions, and concurrency MUST compose battle-tested primitives of the single chosen backing store inside deep internal **Modules**.

**Rationale:** Novel storage engines consume a decade of engineering before achieving crash safety; dual-database hybrids guarantee split-brain bugs and double the operational tax.

### Principle 4: Deterministic Domain Set-Math Without O(N) Plugin Scans
- **Schema Packs** MUST declare structural invariants using kernel **Constraint Primitives**.
  Supported rules include range non-overlap, CIDR containment, DAG acyclicity, slot collision, and scoped uniqueness.
- Kernel enforcement MUST run deterministically on write paths with indexed lookup complexity.
  Never invoke external plugins for O(N) full-table scans.
- Domain validation that cannot be expressed via algebraic Constraint Primitives executes asynchronously or via bounded pre-merge gates, never silently disabling transactional invariants.

**Rationale:** Extensible schemas fail if enforcing rack-unit or subnet uniqueness requires custom kernel code or full-table scans per write.

### Principle 5: Dual-Plane State Ownership (Intended vs. Observed)
- Marrow separates **Intended Plane (`spec`)** from **Observed Plane (`observed`)** at the schema and storage levels.
  It enforces explicit **Field Owner** attribution and first-class **Drift**.
- External discovery reconcilers MUST NOT overwrite Intended Plane state.
  Branch merges mutating intended state MUST NOT silently clobber fresher observed state.

**Rationale:** Infrastructure sources of truth rot when automated discovery fights operator intent via last-write-wins overwrites.

### Principle 6: Mandatory Agent Blast-Radius Containment
- Autonomous AI agents MUST NOT mutate the canonical `main` branch directly.
- Every agent write MUST run inside an isolated **Branch** or dry-run transaction validated by Constraint Primitives and policy gates.
  It requires bounded mutation budgets, immutable provenance, and single-operation rollback.
- Introspection surfaces for AI agents MUST support bounded, context-lean queries so inspecting a 100,000+ entity graph never overflows context windows or scans unbounded tables.

**Rationale:** Probabilistic writers interacting with production infrastructure state require deterministic containment enforced by the kernel, not prompt instructions.

### Principle 7: Deep Modules & Exact Terminology
- Architecture documents MUST use canonical glossary terms from `CONTEXT.md` and deep-module terms (`Module`, `Interface`, `Implementation`, `Depth`, `Seam`, `Adapter`).
- Fuzzy labels ("AI Layer", "Plugin Engine", "Universal Adapter") are prohibited unless paired with exact wire protocol, schema contract, state ownership, and failure mode.
- Every module design MUST survive the **Deletion Test**: removing it must duplicate real complexity across multiple callers, not merely erase a pass-through wrapper.

### Principle 8: Zero-Sycophancy & Explicit Trade-Offs
- Every RFC and ADR MUST evaluate at least three fundamentally different alternatives and include an explicit **What This Makes Harder / Slower** section.
- Zero-cost claims are invalid. Every accepted design decision records what latency, storage overhead, expressiveness, or maintainer burden it sacrifices.

### Principle 9: Isolated, Branch-Scoped Web & UI Extensibility
- Third-party UI extensions (tabs, topology views, full pages, widgets) MUST attach without rebuilding or forking Marrow's core frontend.
- Every UI extension MUST scope reads and mutations to the user's **Active Branch Context** via the **Host SDK**.
  It MUST NOT bypass kernel invariants or write directly to `main`.
- Host frontend upgrades (React major version, bundler, or design-system internals) MUST NOT brick existing community UI extensions.
- Third-party UI extensions MUST run with zero ambient host credentials (`document.cookie`, host `window` globals, raw tokens).
  Strict style isolation MUST prevent CSS bleed into host layout.

**Rationale:** Shared-runtime plugin loaders couple the ecosystem to one React version and leak session credentials.
That turns UI extensibility into a security risk and upgrade freeze.

### Principle 10: Product Thesis and Anti-Derivative Guardrail
- Marrow follows one product thesis: **Linux-kernel modularity underneath; curated, cohesive instrument-grade UX on top; AI-guided extensibility at every seam.**
- Marrow is a Branch-native, dual-plane (`Intended` vs. `Observed`) state and constraint engine.
- Marrow is not a rigid CRUD clone and not a hardcoded DCIM application.
- Design reviews MUST reject derivative defaults: 50-link sidebars, single-plane forms hiding Drift, and KPI donut dashboards.
  Reject sci-fi or cyberpunk gimmicks (neon glows, mesh backgrounds, fake terminal theatrics).
- **Analogy Quarantine:** Prior-art product names belong only in `research.md`, ADR *Considered Alternatives*, and `ADR-0011`'s brownfield reconciler. Keep `ARCHITECTURE.md`, `DESIGN.md`, and `contracts/*` free of prior-art product names.

## Governance
- **Authority:** This constitution overrides individual RFC preferences during Phase 1–3 architecture review.
- **Veto Power:** The `red-team-skeptic` enforces Principles 1–8 and the `system-architecture-critic` skill with binding veto authority until resolved.
- **Amendment Rule:** Relaxing Principles 1–6 requires an explicit user decision recorded as a MAJOR version bump to this constitution and a superseding ADR.
- **Versioning:** Semantic versioning (`MAJOR.MINOR.PATCH`). Current version: `1.0.0`.
- **Implementation Gate:** Zero application implementation code may be authored until the foundational ADR sequence defined in `adr-roadmap.md` reaches `Accepted` status.
