# Marrow Core Milestones

Tracks verified engineering milestones from initial architectural ratification through `v1.0` GA. Every completed milestone passed `marrow repo check` (`GOV-01`–`GOV-11`), `staticcheck`, `govulncheck`, and race-enabled integration tests against real PostgreSQL 18.

---

## Completed Milestones (`M0`–`M8`)

| Milestone | Slices | Delivered Capabilities | Verification Status |
| :--- | :--- | :--- | :--- |
| **M0 — Architecture & Governance** | `Slice 0` | Ratified [Constitution](architecture/constitution.md), 14 ADRs, 5 contracts, [ARCHITECTURE.md](architecture/ARCHITECTURE.md) one-way import DAG, and stdlib-only `repocheck` enforcing `GOV-01`–`GOV-11`. | **Complete** (`0` diagnostics, `< 200 ms`) |
| **M1 — Schema Pack Linter & Static CEL** | `Slice 1` | `marrow.pack/v1` parser, Ed25519 migration signature verification, `cel-go` static `CostEstimator` (`<= 10,000`), and offline `marrow pack lint`. | **Complete** (`< 200 ms` offline lint) |
| **M2 — PostgreSQL 18 Kernel & Constraint Slots** | `Slices 2A–2B` | Single-store PG 18 `pgx/v5` pool (`PrepareConn` `ddl_epoch` sync + `0A000` retry), typed `(kind_id, storage_epoch)` Spec/Observed tables, snapshot-interval Branch overlay, and 4 Tier 0 Constraint Slot tables (`unique_tuple`, `range_non_overlapping`, `pg_catalog.inet_ops` CIDR containment/non-overlap, pure `indexed_walk` `dag_acyclic`). | **Complete** (16-worker concurrent DDL & `0A000` verified on PG 18.7) |
| **M3 — 3-Way Merge, Drift, Upgrades, Pools & CLIs** | `Slices 3A–3D` | Stateless PASETO `v4.public` capabilities, `managed_fields` ownership gate, synchronous Intended-vs-Observed Drift, atomic 3-way merge, Tier 2/3 online schema upgrades, `pool_leases` gap allocator, HMAC keyset cursors, `marrow pack test`, `marrow plugin verify`, `marrow init`, and `marrow repo check`. | **Complete** (isolated temp-schema PG 18 test runner) |
| **M4 — HTTP API, 13-Tool MCP, Outbox/GC & Hardening** | `Slices 4A–4F-2` | `/v1/*` HTTP transport, principal-aware `secret_ref` & `untrusted_observed` redaction, Proposals + 16-slot `retry_hash_ring` + External Checks + Intended-only `PrepareRevert`, 13-tool MCP safety surface + runtime CEL policy gate, partitioned `outbox_events` poller & bounded GC, `--workspace` overlay, rotating CSPRNG Profile 2 CSP nonces, `govulncheck` & `staticcheck` clean. | **Complete** (`0` CVEs, `0` `staticcheck` findings) |
| **M5 — Blueprint Host Shell, 6 Views & UI Extension SDK** | `Slices 5A–5C` | 13-token `--marrow-*` CAD-blueprint `@marrow/ui-primitives` kit (Stylelint Jail + `axe-core` light/dark WCAG AA), 6 zero-plugin schema-driven views + automatic **1:1 Sidecar Aspect** discovery, Tier A Dedicated Worker (`<= 50 ms`, closed 15-primitive AST) + Tier B Profile 2 null-origin `MessageChannel` sandbox host (`LRU=3`, WCAG 2.1.2 external focus-exit, live `TokenSyncService`, mandatory host-owned `MutationProposalSheet`). | **Complete** (`321/321` PG 18.7 `-race` PASS, `71/71` Vitest + `axe-core` PASS) |
| **M6 — Reference Schema Packs, Blueprints & Visual Extensions** | `Slices 6A–6C` | First-party `net.dcim`, `net.ipam`, and `net.topology` packs, cross-pack 1:1 Sidecar Aspects (`net.bgp`, `dcim.poe`), declarative `blueprints` (`switch-48p-sfp28`, `tor-leaf-8p`) with `POST /v1/branches/{id}/blueprints` and `template_origin_ref` audit tags, 3 visual plugins (`marrow/ipam-prefix-inspector` Tier A Worker, `marrow/dcim-rack-elevation` & `marrow/topology-canvas-lens` Tier B Profile 2), and locked `examples/reference` PG 18 end-to-end verification. | **Complete** (`examples/reference` lockfile, packs, plugins & PG 18 E2E PASS) |
| **M7 — Tier 2 Reconcilers & Brownfield Cutover** | `Slices 7A–7C` | External Reconciler Go client (`pkg/reconciler` SSE/poll outbox consumer, `/v1/ingest` Observed-plane batcher, `/v1/proposals/{id}/checks` reporter), `cmd/marrow-reconciler-netbox` brownfield shadow-sync + Proposal verifier, atomic `POST /v1/ownership/cutover` (`@marrow` local authority sentinel), and Host Shell `OwnershipCutoverDrawer`. | **Complete** (PG 18 `-race` + `18/18` Vitest & `axe-core` PASS) |
| **M8 — Production Lifecycle, DR Drills, Auth/Store Seams & `v1.0` Core GA** | `Slices S0–S8` | SOC 2 hash-chained audit (`security_audit_log`, `marrow audit verify`), GDPR PII separation (`auth_principals`), Pluggable Auth Adapters + OIDC/IAP/mTLS, `marrow.acl/v1` + 4-Eyes + rate limits, Namespaces + bulk import/export, 3-Layer UI Cascade + `marrow.theme/v1`, Ed25519 `.tar.gz`/OCI + hot-reload + zero-DB `extension dev`, 90-day Drift GC, `40%` slot bloat maintenance, `restore_epoch` PITR drill, and `marrow.catalog/v1` Store seam. | **Complete** (`S0`–`S8` shipped; [ADR-0006](architecture/adr/0006-authn-capabilities-and-namespaces.md), [ADR-0007](architecture/adr/0007-storage-lifecycle-gc-and-dr.md), [ADR-0010](architecture/adr/0010-security-threat-model-and-supply-chain.md)) |

---

## Core `v1.0` GA Status

All planned `v1.0` Core milestones (`M0`–`M8`) are complete behind ratified contracts and JSON Schemas in `docs/schemas/`.

---

## Explicitly Deferred Post-`v1.0` (`Wave 3` / `DEFER-01`)

Per [adr-roadmap.md](architecture/adr-roadmap.md), these capabilities remain behind ratified seams until production evidence triggers them:
- **`ADR-0013`:** Tier 1b Wasm Component Model (`ValidatorSeam` / `TransformSeam`).
- **`ADR-0014`:** External `OutboxSinkAdapter` connectors (Kafka / NATS / webhooks).
- **`ADR-0015`:** External `PolicyEvaluatorSeam` (OPA) and external vector/search adapters.
- **`ADR-0016`:** Custom `"MBG1"` (`columnar-bin-v1`) binary canvas wire framing (deferred unless transferable `typed-arrays-v1` exceeds `16 ms` frame budget at `<= 5,000` nodes/chunk).
