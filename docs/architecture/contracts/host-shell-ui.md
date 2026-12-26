# Contract: Core Host Shell and Schema-Driven Default UI

**Status:** Accepted Baseline
**Date:** 2026-12-23
**Governing ADR:** [ADR-0017](../adr/0017-core-host-shell-and-schema-ui.md)
**Visual Contract:** [DESIGN.md](../DESIGN.md)
**Related:** [extension-seam.md](./extension-seam.md), [ui-extensibility.md](./ui-extensibility.md), [data-model.md](../data-model.md)

---

## 1. Six Zero-Plugin Default Views

The host shell generates six views from `marrow.pack/v1` metadata.
No Tier A or Tier B UI Extension is required for these views.
The host shell binds every read and Mutation to the Active Branch Context.

| View | Source Data | Behavior and Limits |
| :--- | :--- | :--- |
| **List View** | `query_snapshot` | Uses `ui_hints.list_columns` and `default_sort`. Limits each page to `<= 200` rows with keyset cursors. Shows a `truncated: true` banner when capped. |
| **Entity Detail** | `entity_index`, `..._spec`, `..._obs`, `managed_fields`, `drift_records` | Splits Intended Plane and Observed Plane side by side. Shows Field Owner chips and an inline Drift banner. Includes **Adopt Observed into Branch**. |
| **Typed Form** | Schema Kind fields and validators | Renders native controls for scalars, `enum`, ranges, `cidr`, `entity_ref`, and `secret_ref`. Shows inline Constraint Primitive witnesses (`free_gaps_hint`, `cycle_witness_path`, colliding `entity_id`). |
| **Branch Diff** | `validate_merge`, `MergeConflictReport`, external checks | Shows `value_vs_value`, `delete_vs_modify`, `delete_vs_reference`, and Trace A schema deltas. Shows Mutation blast radius, revert action, and external check status. |
| **Drift Inbox** | `drift_records` (`status = 'open'`) | Filters by Schema Kind, severity, field, and Branch. Shows `intended_value`, `observed_value`, and `first_diverged_at`. Supports batch **Adopt Observed into Branch**. |
| **Relation Inspector** | `graph.neighborhood` | Renders a read-only adjacency tree or grouped relation card. Caps reads at `max_hops <= 2`, `max_entities <= 50`, and `max_relations <= 100`. Includes no physics or pan-zoom engine. |

---

## 2. Adopt Observed into Branch

Operators use this workflow from the Entity Detail banner or the Drift Inbox.

1. Select one or more open Drift records.
2. Click **Adopt Observed into Branch**.
3. The host shell opens a slide-over drawer to select the target Branch.
4. If the user views `main`, the host shell creates a new Branch from `snapshot_id`.
5. The host shell stages `intended.<field> = observed_value` Mutations without manual re-typing.
6. The kernel validates Field Owner rights and all Constraint Primitives on the staged values.
7. The kernel rejects invalid values (for example, `9216` outside `[1500, 9000]`) with inline witnesses.
8. The kernel leaves the Observed Plane unchanged. Merging the Branch marks Drift `resolved`.

---

## 3. External Proposal Check and Artifact Status

The Branch Diff view renders a read-only table of checks from external Tier 2 Reconcilers or CI tools.
The kernel does not run these external checks (`NG-3`).

```json
{
  "check_id": "chk_01940b12-9100-7000-8000-000000000001",
  "proposal_id": "prop_01940b12-89ff-7000-8000-000000000042",
  "snapshot_id": "42@2",
  "producer_principal": "rcn_cfg-generator",
  "name": "arista-eos-syntax-check",
  "status": "pass",
  "required_for_merge": true,
  "summary": "Rendered 14 leaf configs; 0 lint errors.",
  "artifact_uri": "s3://artifacts.internal/marrow/42@2/eos-diff.txt",
  "signed_digest": "sha256:4a7c12...9b10",
  "reported_at": "2026-12-23T20:15:02Z"
}
```

- Each check binds to one exact `snapshot_id`.
- A new commit on the Branch marks prior checks `stale`.
- The host shell renders `summary` as plain `textContent` (`<= 256` bytes).

---

## 4. Form Security and Authority Rules

### 4.1 `secret_ref` URI Enforcement (`NG-2`)
- The form and kernel accept only `vault://`, `env://`, `sops://`, and `k8s-secret://` URIs.
- Regex rule: `^(vault|env|sops|k8s-secret)://[A-Za-z0-9._:/@=-]+$`, max `512` bytes.
- The kernel rejects plaintext secrets with `CONSTRAINT_VIOLATION` (`constraint_kind: "domain_range"`).
- The host shell renders masked chips (`vault://…/bgp-md5`).
- Secret payloads never appear in Branch diffs, `outbox_events`, or MCP prompts.

### 4.2 Brownfield External Authority Locks
- If `managed_fields` names an external Principal on an Intended Plane field, lock the input read-only.
- Render a flat owner badge: `Owner: <principal_id>`.
- Direct edits return `FIELD_OWNER_VIOLATION`.
- Operators must run an explicit ownership handoff before editing locked fields.

---

## 5. Closed 6-Key `ui_hints` Schema (`marrow.pack/v1`)

`ui_hints` holds flat, non-executable display metadata only.
Any edit to `ui_hints` classifies as `additive_compatible` with zero Storage Epoch change.
`marrow pack lint` rejects unknown keys inside `ui_hints`.

| Key | Type | Fallback When Omitted |
| :--- | :--- | :--- |
| `display_field` | `string` | `slug`, else `name`, else short `entity_id` |
| `list_columns` | `string[]` (`<= 8`) | `display_field`, status field, first 4 required fields |
| `field_sections` | `Array<{ label: string, fields: string[] }>` | Two sections: `Intended` and `Observed` |
| `status_mapping` | `Record<enumValue, "ok" \| "warn" \| "error" \| "muted">` | `muted` dot for all values |
| `unit_suffix` | `Record<fieldName, string>` (`<= 8` chars) | Bare scalar value |
| `default_sort` | `{ field: string, dir: "asc" \| "desc" }` | `entity_id asc` |

---

## 6. Host Shell and UI Extension Precedence

| Extension Slot | Host Default | Tier A Worker | Tier B `<iframe>` | Precedence Rule |
| :--- | :--- | :--- | :--- | :--- |
| Branch switcher | Host toolbar | Forbidden | Forbidden | Host chrome always owns this control |
| Mutation diff sheet | Host modal | Forbidden | Forbidden | Host chrome always confirms `mutation.propose` |
| `entity.badge` / `header_action` | Status dot | Adds max 3 items | Forbidden | Additive; host shows fallback pill on crash |
| `table.column_cell` / `field.renderer` | Typed formatter | Replaces 1 field | Forbidden | User picks winner on ties |
| `entity.tab` / `branch.diff_view` | Host Detail / Diff | Forbidden | Adds sibling tab | Host tabs stay visible |
| `topology.canvas` / `app.full_page` | Relation Inspector | Forbidden | Adds sibling page | Host inspector stays visible |

---

## 7. 3-Layer UI Cascade and Declarative View Overrides

Operators customize views without forking core or any `marrow.pack/v1` Schema Pack.
Overrides are non-executable JSON or YAML config rows with zero Storage Epoch change.

| Layer | Source | Authority and Rule |
| :--- | :--- | :--- |
| **Layer 1** | `pack.yaml` `ui_hints` | Baseline 6-key defaults shipped inside each Schema Pack. |
| **Layer 2** | `workspace/ui/theme.yaml`, `views.yaml` | Operator overrides for tokens, density, columns, and sections. Optional `locked: true` enforces a team SOP lock. |
| **Layer 3** | `/v1/me/preferences` + `IndexedDB` | Per-user preferences capped at `16 KiB`. Blocked for any key or Kind locked by Layer 2. |

- **Theme and Density:** Override any of the 13 `--marrow-*` tokens and set `density: "compact" | "default"`.
  `TokenSyncService` sends the merged tokens to every Tier B UI Extension.
- **Per-Kind View Overrides:** Reorder or hide `list_columns` and `field_sections` per Schema Kind and Principal role.
- **Toolbar Action Buttons:** Bind custom toolbar buttons to static Proposal templates or registered Tier A actions.
  Buttons never execute raw scripts and always submit through the Active Branch Context.
- **1-Click Export:** Operators export Layer 3 personal adjustments as a `views.yaml` snippet for promotion into Layer 2.

---

## 8. Bounded 5-Region Spatial Workbench Grid

The host shell renders inside a `100dvh` by `100dvw` CSS Grid with `overflow: hidden`.
All shell layout rules live inside `@layer shell` and read `--ui-*` geometry variables.
Pointer-capture sash drags update `--ui-*` variables through `requestAnimationFrame` with zero React renders.
The shell persists clamped pane dimensions to IndexedDB on `pointerup`.

| Region | Landmark and Selector | Track Size and Collapse Rule |
| :--- | :--- | :--- |
| **Topbar** | `<header>` (`.marrow-topbar`) | `auto` row (`min-height: 36px`). Hosts Branch switcher, Namespace Switcher, Bulk Import/Export trigger, and global actions. |
| **Activity Rail** | `<nav>` (`[data-workbench-region="rail"]`) | Fixed `48px` column. Switches domains and toggles collapsible panes. |
| **Primary Nav** | `<aside>` (`[data-workbench-region="nav"]`) | `var(--ui-nav-eff-w, 240px)` (`160px..480px`). Collapses via `Ctrl+B` to `0px`. |
| **Center Stage** | `<main>` (`[data-workbench-region="stage"]`) | `minmax(480px, 1fr)`. Hosts active views and `1x2` compare splits. |
| **Right Inspector** | `<aside>` (`[data-workbench-region="inspector"]`) | Default `400px` (`280px..640px`), clamped to preserve the `480px` stage floor. |
| **Bottom Drawer** | `<section>` (`[data-workbench-region="drawer"]`) | `var(--ui-drawer-eff-h, 0px)` (`160px..480px`). Collapses by default (`Ctrl+J`). |
| **Status Bar** | `<footer>` (`.marrow-statusbar`) | Fixed `24px` mono row showing Branch, Drift count, epoch, and `CSP: air-gap`. |

- **Topbar Namespace Switcher:** Selecting a Namespace scopes all Entity reads and creates to that `namespace_id`.
- Switching Namespaces resets transient cursors while preserving the Active Branch Context.

---

## 9. Canonical `/@{branch}/{domain}` URL Deep-Link Contract

The host shell synchronizes Active Branch Context and stage location with `/@{branch}/{domain}` URLs.

| Route Pattern | Target View | History Rule |
| :--- | :--- | :--- |
| `/@{branch}/entities` | Schema Kind list view | `pushState` on domain switch |
| `/@{branch}/entities/{kindId}` | Filtered Entity list for `kindId` | `pushState` on Kind selection |
| `/@{branch}/entities/{kindId}/{entityId}` | Entity Detail (`?lens=relations` opens Relation Inspector) | `pushState` on Entity open |
| `/@{branch}/drift` | Drift Inbox for `branch` | `pushState` on domain switch |
| `/@{branch}/branches` | Branch Diff and merge readiness | `pushState` on domain switch |
| `/@{branch}/system` | System and Extensions Control View | `pushState` on domain switch |
| `/@{branch}/ext/{pluginKey}` | Tier B `app.full_page` UI Extension | `pushState` on page open |

- Transient filters (`q`, `cursor`) debounce `replaceState` updates and never push duplicate history entries.
- Query keys `drawer`, `inspect`, and `compare` bind provenance drawers and `1x2` stage comparisons.
- URL encoders strip `secret_ref` URIs and bearer tokens before writing browser history.

---

## 10. Focus Cycling, Inert Panes, and Top-Layer Modals

- `F6` and `Shift+F6` cycle keyboard focus across visible `[data-workbench-region]` landmarks in DOM order.
- Collapsed panes (`0px`) set `inert` and `data-collapsed="true"` so `Tab` and `F6` skip them.
- `j` and `k` move real DOM focus across interactive `.marrow-main` table rows.
- `CommandBar`, slide-over `Drawer` sheets, and `MutationProposalSheet` mount native `<dialog>` elements via `showModal()`.
- Native top-layer `<dialog>` modals trap focus, block background interaction, and close cleanly on `Escape`.

---

## 11. Branch-Staged Bulk Import and Export Drawer

- The Topbar and List View open a native slide-over `<dialog>` drawer for bulk operations.
- The drawer supports `YAML`, `NDJSON`, and `CSV` formats for Entity export and import.
- Bulk import never writes directly to `main`.
- If the user views `main`, the host opens a new Branch before staging imported rows.
- The kernel checks each imported row against Schema Kind rules, `namespace_id`, Field Owners, and Constraint Primitives.
- Export obeys `sensitivity` redaction rules and writes a `Security Audit Record`.

---

## 12. System and Extensions Control View (`/@{branch}/system`)

- Displays active Schema Packs, UI Plugins, and `marrow.theme/v1` Theme Packs with version and Ed25519 signature status.
- Lists `disabled[]` entries with exact reasons such as signature failure, contrast failure, crash threshold, or policy block.
- Shows pending Schema Upgrades and compatibility classes (`additive_compatible`, `tightening_narrowing`, `breaking_incompatible`).
- Renders the caller's Effective ACLs, including allowed Namespaces, Branches, planes, operations, and redaction scopes.
- Provides a **Reload Extensions** control calling `POST /v1/admin/extensions/reload` (disabled under `--immutable-extensions`).
