# ADR-0017: Core Host Shell, Schema-Driven Default UI, and Design Contract

## Title: Schema-Driven Core Host Shell with Closed 6-Key `ui_hints`

## Status: Accepted (Amended 2026-12-25)

## Context & Problem Statement
- `WHEN` a user installs a `marrow.pack/v1` Schema Pack without UI Extensions, `THE SYSTEM SHALL` render all baseline Entity views automatically.
- `WHEN` an operator inspects open Drift, `THE SYSTEM SHALL` let them adopt `observed_value` into a Branch Proposal without re-typing.
- `WHEN` an external Reconciler or CI job validates a Proposal, `THE SYSTEM SHALL` display its pass or fail status before merge.
- `WHERE` a Schema Kind uses `secret_ref`, `THE SYSTEM SHALL` reject plaintext secrets and render masked reference chips.
- `WHERE` an external Principal owns an Intended Plane field, `THE SYSTEM SHALL` lock the form input read-only.
- `WHILE` UI Extensions mount in Extension Slots (`ADR-0005`), `THE SYSTEM SHALL` keep the Branch switcher and diff sheet under host control.

## Considered Alternatives
1. **Hardcoded Domain UI:** Built-in forms exist for racks and prefixes, but break `NG-5` and block new Schema Packs behind core releases.
2. **Blank Plugin-Only Shell:** Keeps the core frontend tiny, but renders nothing when a declarative Schema Pack has zero UI Extensions.
3. **Schema-Driven Host Shell with 6-Key `ui_hints` (Selected):** Generates baseline views from `marrow.pack/v1`. Accepts flat `ui_hints` and optional Tier A or Tier B UI Extensions.

## Trade-off Matrix

| Alternative | Safety and Consistency | Day-1 Usability | Schema Evolution Cost | Maintainer Cost |
| :--- | :--- | :--- | :--- | :--- |
| **Schema-Driven Host Shell** | High (shared host gates) | High (zero plugins needed) | Low (`additive_compatible`) | Moderate (one renderer) |
| **Hardcoded Domain UI** | Moderate | High for DCIM/IPAM only | High (core PR per Kind) | High (domain views) |
| **Blank Plugin-Only Shell** | High | None without JS plugins | Low | High plugin tax |

## Decision & Hard Boundaries
Adopt the Core Host Shell in [host-shell-ui.md](../contracts/host-shell-ui.md) and [DESIGN.md](../DESIGN.md).
- Generate six default views from `marrow.pack/v1`: List View, Entity Detail, Typed Form, Branch Diff, Drift Inbox, and Relation Inspector.
- Cap the Relation Inspector at `max_hops <= 2`, `max_entities <= 50`, and `max_relations <= 100`.
- Restrict `ui_hints` to 6 flat, non-executable keys: `display_field`, `list_columns`, `field_sections`, `status_mapping`, `unit_suffix`, and `default_sort`.
- Classify every `ui_hints` edit as `additive_compatible` with zero Storage Epoch bump.
- Add **Adopt Observed into Branch** to Entity Detail and Drift Inbox.
- Add a read-only **External Proposal Check** table to Branch Diff.
- Enforce `secret_ref` URIs (`vault://`, `env://`, `sops://`, `k8s-secret://`) and brownfield `managed_fields` read-only locks in Typed Forms.
- Lock `DESIGN.md` to `<= 180` lines, one zinc-neutral primitive kit, flat port-LED indicators, slide-over drawers, and ASD-STE100 microcopy.

- **Strictly IN Core:** Six default views, 6-key `ui_hints` parser, Drift adoption drawer, and read-only check table. Includes `secret_ref` chips, owner badges, `--marrow-*` tokens, and host chrome.
- **Strictly OUT of Core:** Conditional UI DSLs, physics canvases, and plaintext secret inputs (`NG-2`). Excludes raw HTML in `ui_hints`, mixed UI kits, and domain pages (`NG-5`).

## Consequences
- **Positive:** Every declarative Schema Pack gets a complete, Branch-safe UI on Day 1.
- **Positive:** Operators adopt valid `observed_value` entries without re-typing.
- **Negative:** Interactive canvases and conditional wizards still require Tier B UI Extensions (`ADR-0005`).
- **Neutral:** The Host Shell and UI Extensions share the same 13 `--marrow-*` tokens.

### What This Makes Harder / Slower
- Packs cannot express conditional dropdowns in `ui_hints`; authors must build an isolated Tier A or Tier B UI Extension.
- The default Relation Inspector stops at 2 hops, 50 Entities, and 100 Relations; deep graphs need a Tier B canvas plugin.
- Read-only locks on externally owned Intended Plane fields stop quick edits until an ownership handoff runs.
- `secret_ref` rejection forces operators to store secrets in Vault, SOPS, or Kubernetes before saving Marrow Entities.

## Amendment (2026-12-25)

### Context
- `WHEN` teams customize views, `THE SYSTEM SHALL` preserve Schema Pack defaults and enforce operator SOP locks without code forks.
- `WHEN` operators apply a visual theme, `THE SYSTEM SHALL` accept token-only `marrow.theme/v1` Theme Packs with zero raw CSS.
- `WHEN` operators inspect runtime extensions or access policy, `THE SYSTEM SHALL` expose one control view at `/@{branch}/system`.

### Decision
- **3-Layer UI Cascade:** Resolve `pack.yaml` `ui_hints` first, then `workspace/ui/theme.yaml` and `views.yaml` (`locked: true` SOP lock). Apply `/v1/me/preferences` (`<= 16 KiB`) last with 1-click YAML export.
- **Token-Only Theme Packs:** Validate `marrow.theme/v1` against the 13 `--marrow-*` tokens and zero raw CSS. Enforce WCAG `>= 4.5:1` text and `>= 3:1` border contrast.
- **System & Extensions Control View:** Mount `/@{branch}/system` for active Packs, UI Plugins, Theme Packs, and `disabled[]` reasons. Show Schema Upgrades and Effective ACLs.
- **Strictly IN Core:** 3-Layer UI Cascade loader, `marrow.theme/v1` contrast gate, and `/@{branch}/system` view.
- **Strictly OUT of Core:** Raw CSS injection in Theme Packs and user preferences larger than `16 KiB`.
