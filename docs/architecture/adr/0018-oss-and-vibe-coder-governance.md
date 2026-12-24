# ADR-0018: Open-Source Ecosystem and AI-Agent Contributor Architecture

## Title: Locked Core, Federated Extensions, and Mechanical Anti-Bloat Gates

## Status: Accepted

## Context & Problem Statement
- `THE SYSTEM SHALL` stop community PRs and AI agents from adding bloated abstractions, mystery code, raw SQL, or unapproved packages to `marrow` core.
- `WHEN` a contributor authors a Schema Pack, Reconciler, or UI Extension, `THE SYSTEM SHALL` run fast local CLI checks with JSON fix hints.
- `WHEN` a fixture test runs, `THE SYSTEM SHALL` verify constraints against real PostgreSQL 18.
- `WHEN` a federated extension upgrades, `THE SYSTEM SHALL` pin `sha256` digests and fail closed on widened capabilities or JS escalation.
- `WHILE` AI agents edit core, `THE SYSTEM SHALL` enforce provenance, anti-bloat AST gates, import DAG rules, and ASD-STE100 in CI.

## Considered Alternatives
1. **Monolithic Core PRs:** All packs and vendor integrations land in one repo. High AI PR volume crushes maintainers and couples vendor changes to kernel releases.
2. **Uncurated Marketplace:** Fast publishing with prose guidelines only. Ships broken Profile 2 plugins, silent `clamp_range` upgrades, and sprawling wrapper layers.
3. **Locked Core, Federated Extensions, and Mechanical Gates (Selected):** Isolates third-party extensions under `org/pack-name`, gives agents deterministic CLI loops, and enforces `GOV-01`–`GOV-11` in CI.

## Trade-off Matrix

| Alternative | Maintainer Load | Core and Supply-Chain Safety | Agent Feedback Speed | Governance Cost |
| :--- | :--- | :--- | :--- | :--- |
| **Locked Core + Federated + CI Gates** | Low (CI filters slop) | High (digest + capability diff) | High (local JSON loop) | Moderate (verifier CLIs) |
| **Monolithic Core PRs** | Very high | Moderate (review fatigue) | Low (slow merge queues) | High |
| **Uncurated Marketplace** | Low for core | Low (no upgrade gate) | High at first | Low |

## Decision & Hard Boundaries
Adopt the governance contract in [contributor-governance.md](../contracts/contributor-governance.md).
- Split core (`marrow`) from federated `org/pack-name` extension repos (`marrow-packs`).
- Pin `sha256` digests and fail closed on capability widening, `clamp_range` migrations, or declarative-to-JS escalation.
- Run offline static `marrow pack lint` and `marrow plugin verify` in `< 200 ms`.
- Run live `marrow pack test` against real ephemeral PostgreSQL 18 (no fake SQLite simulator).
- Ship `< 150`-line executable `AGENTS.md` files and 6-field portable `SKILL.md` starter templates.
- Enforce `GOV-01`–`GOV-05` in `marrow repo check`: provenance lock, single-implementation interface ban, junk-drawer ban, speculative-hook ban, and one-way import DAG.
- Enforce `GOV-06`–`GOV-10`: pre-code symbol search, raw SQL/`SELECT *` ban, lockfile freeze, `ADR-0012` PG 18 gate, and doc line caps.
- Enforce **`GOV-11` (ASD-STE100 Anti-Priming Law)** on docs, comments, and exported identifiers.
- Require 1:1 `CONTEXT.md` terms, `<= 20` / `<= 25` word sentences, active voice, and `<= 3` consecutive nouns.
- Ban grandiose labels: `*Manager`, `*Orchestrator`, `*Substrate`, `*Fabric`, `*Facade`, `*Broker`, `*Coordinator`, `holistic`, `polymorphic`, `seamless`, and `synergistic`.

- **Strictly IN Core:** Verifier CLIs, `marrow repo check`, JSON diagnostic schema, capability-diff upgrade gate, `AGENTS.md`/`ARCHITECTURE.md` contracts, and starter `SKILL.md` templates.
- **Strictly OUT of Core:** Hosted billing marketplace, central curation of vendor packs inside `marrow`, fake SQLite simulators, and prose-only style policing.

## Consequences
- **Positive:** CI blocks AI bloat, mystery code, and hallucinated dependencies before human review.
- **Positive:** ASD-STE100 specs and concrete names prevent agents from inventing enterprise wrapper chains.
- **Negative:** Core PRs take more setup than ad-hoc edits.
- **Neutral:** Private organizations can mirror `org/pack-name` catalogs using the same digest and capability rules.

### What This Makes Harder / Slower
- Every core PR needs a linked `FR-*`/`ADR-*` task packet, file allowlist, and pre-code symbol citation.
- `marrow pack test` requires Docker, Podman, or a PostgreSQL 18 DSN instead of zero-dependency SQLite.
- `GOV-02` rejects preemptive interfaces and factories until two real adapters exist or `contracts/` ratifies a seam.
- `GOV-11` requires extra editing passes to split long sentences and replace grandiose type names with concrete nouns.
- Fail-closed capability diffs pause unattended upgrades whenever a pack widens permissions or adds JS code.
