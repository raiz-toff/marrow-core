# ADR-0011: Reference Schema Packs, Blueprints, and NetBox Coexistence

## Title: Declarative Expand-on-Create Blueprints and Field-Owned NetBox Migration

## Status: Accepted

## Context & Problem Statement
- `THE SYSTEM SHALL` express DCIM, IPAM, and topology models strictly in `marrow.pack/v1` with zero kernel domain keywords (`FR-09`).
- `WHEN` an operator creates a composite device (such as a 48-port switch), `THE SYSTEM SHALL` emit all Entities atomically without plugin code.
- `WHILE` an organization migrates from NetBox, `THE SYSTEM SHALL` synchronize upstream-owned fields idempotently without silent overwrites by local users or AI agents.

## Considered Alternatives
1. **Live Profile Inheritance:** Child devices read port rows dynamically from a mutable parent profile. Editing one profile locks or mutates up to `50,000` devices at once.
2. **Imperative Plugin Scripts:** Scripts call CRUD APIs to create child ports. Breaks declarative pack verification and leaves partial devices on mid-script failures.
3. **Declarative Expand-on-Create `blueprints` (Selected):** `marrow.pack/v1` declares static parent and child templates. Creation expands them into one atomic `MutationBatch` on the target Branch with `template_origin_ref`.

## Trade-off Matrix

| Alternative | Lock Contention | Atomicity | Drift Visibility | Post-Create Flexibility |
| :--- | :--- | :--- | :--- | :--- |
| **Expand-on-Create `blueprints`** | None (per-device only) | Full (1 Branch tx) | Explicit per child | High (independent Entities) |
| **Live Profile Inheritance** | Severe (50k-row edits) | Complex cascades | Hidden | Low |
| **Imperative Scripts** | Low | Partial failures | Inconsistent | High |

## Decision & Hard Boundaries
- **Zero-Kernel Reference Packs (`marrow-packs`):**
  - `net.dcim`: `Site`, `Rack`, `Device`, `Interface`, `RackUnitAllocation` (`range_non_overlap` on `u_span`), `rack_power_budget` CEL gate.
  - `net.ipam`: `VRF`, `Prefix` (`prefix_containment_or_disjoint` laminar trie), `IPAddress` (`unique_tuple` per VRF).
  - `net.topology`: `Endpoint`, `uplink` (`dag_acyclic` pure `indexed_walk`).
- **Declarative `blueprints` Block (`marrow.pack/v1`):**
  ```yaml
  blueprints:
    - id: switch-48p-sfp28
      root_kind: net.dcim.Device
      params: { rack_id: entity_ref, hostname: string, u_span: int4range }
      emit:
        - { alias: dev, kind: net.dcim.Device, intended: { hostname: "$params.hostname" } }
        - { alias: u_alloc, kind: net.dcim.RackUnitAllocation, intended: { rack_id: "$params.rack_id", u_span: "$params.u_span", device_id: "$ref.dev" } }
        - { repeat: { var: i, from: 1, to: 48 }, kind: net.dcim.Interface, intended: { device_id: "$ref.dev", name: "et-0/0/$i" } }
  ```
  Hard cap: `max_blueprint_entities = 256` per call. Every emitted Entity stores `template_origin_ref: "<pack_id>@<ver>/<blueprint_id>"` for audit only (no live link).
- **Brownfield NetBox Coexistence (`reconciler-netbox` Tier 2):**
  - Runs out-of-process, reads NetBox REST/webhooks, and writes to Marrow via `idempotency_keys`.
  - Stamps `managed_fields` (`principal_id = "rcn_netbox"`) on every synced Intended Plane field.
  - Host Shell locks those fields read-only (`ADR-0017`); AI agent edits fail with `FIELD_OWNER_VIOLATION`.
  - Migration proceeds via explicit per-Kind or per-Site **Ownership Cutover** moving `managed_fields` authority from `rcn_netbox` to Marrow operators.

- **Strictly IN Core:** Static `blueprint` schema validator, atomic expander (`<= 256` Entities), and `template_origin_ref` attribute.
- **Strictly OUT of Core:** Bundled DCIM/IPAM tables, live profile inheritance, NetBox HTTP clients, and webhook listeners inside `marrow`.

## Consequences
- **Positive:** Proves all core Constraint Primitives work with zero domain code in the kernel.
- **Positive:** Phased NetBox migration avoids dual-write split-brain on shared fields.
- **Negative:** Updating a blueprint definition does not retroactively alter already-created devices.
- **Neutral:** Operators upgrade existing devices explicitly via a Branch Proposal filtered by `template_origin_ref`.

### What This Makes Harder / Slower
- Editing a hardware model (for example, adding 2 QSFP ports to 500 switches) requires an explicit Branch Proposal instead of one profile save.
- Capping blueprint expansion at `256` Entities forces large modular chassis (>256 sub-components) to split into per-line-card blueprints.
- Running `reconciler-netbox` adds one external container during the brownfield transition period.
