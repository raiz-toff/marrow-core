# Marrow Design System and Interaction Contract (`DESIGN.md`)

**Status:** Accepted Baseline
**Line Cap:** `<= 180` lines.
**Scope:** The Core Host Shell ([ADR-0017](./adr/0017-core-host-shell-and-schema-ui.md)) and all UI Extensions ([ui-extensibility.md](./contracts/ui-extensibility.md)).

---

## 1. Visual Hierarchy and Surface Rules

- Use a neutral zinc blueprint and terminal layout.
- Order stylesheets with `@layer reset, tokens, primitives, shell, views, extensions, overrides`.
- Do not write unlayered top-level CSS rules in host stylesheets.
- Set `container-type: inline-size` on workbench panes and use `@container` size queries.
- Use `1px` hairline borders to separate surfaces and table cells.
- Use one internal primitive kit in the Core Host Shell. Do not mix third-party UI kits.
- Use flat `6px` or `8px` geometric dots and `1px` outlined chips for status.
- Do not use glowing shadows, neon halos, or decorative gradients.
- Move secondary detail into slide-over drawers. Keep primary views compact and scannable.
- Secondary detail includes Provenance Records, constraint witnesses, raw `observed` text, and check logs.
- Use `--marrow-font-sans` for labels and headings.
- Use `--marrow-font-mono` with `tabular-nums` for UUIDv7 IDs, `snapshot_id`, CIDRs, ranges, ports, and timestamps.

---

## 2. Canonical `--marrow-*` CSS Tokens (`TokenSyncService`)

The Host SDK sends these exact 13 tokens and `color_scheme` (`"light" | "dark"`) to every UI Extension:

| Token | Light Mode | Dark Mode | Use |
| :--- | :--- | :--- | :--- |
| `--marrow-bg-canvas` | `#ffffff` | `#09090b` | App backdrop |
| `--marrow-bg-surface` | `#ffffff` | `#18181b` | Tables, drawers, cards, forms |
| `--marrow-fg-primary` | `#09090b` | `#fafafa` | Values, titles, headings |
| `--marrow-fg-muted` | `#71717a` | `#a1a1aa` | Labels, timestamps, read-only locks |
| `--marrow-border-default` | `#e4e4e7` | `#27272a` | `1px` hairlines, grid cells, dividers |
| `--marrow-accent` | `#18181b` | `#fafafa` | Focus ring, primary button, active Branch pill |
| `--marrow-status-ok` | `#15803d` | `#4ade80` | Passing checks, synced state |
| `--marrow-status-drift` | `#b45309` | `#fbbf24` | Open Drift, stale check |
| `--marrow-status-error` | `#dc2626` | `#f87171` | Violations, failures, conflicts |
| `--marrow-font-sans` | `Geist, Inter, ui-sans-serif, system-ui` | `Geist, Inter, ui-sans-serif, system-ui` | Chrome and labels |
| `--marrow-font-mono` | `Geist Mono, JetBrains Mono, ui-monospace, monospace` | `Geist Mono, JetBrains Mono, ui-monospace, monospace` | IDs, CIDRs, ranges, snapshots |
| `--marrow-radius-sm` | `6px` | `6px` | Chips, inputs, badges |
| `--marrow-radius-md` | `10px` | `10px` | Cards, modals, drawers |

Components must reference `--marrow-*` tokens, not raw hex colors.
Body text contrast must stay `>= 4.5:1`. Border and focus contrast must stay `>= 3:1`.

- Resolve light and dark colors in CSS via `color-scheme: light dark` and `light-dark()`.
- Register geometry custom properties (`--ui-*`, `--marrow-radius-*`, `--ext-*`) with top-level `@property` descriptors.
- Canvas and WebGPU views read resolved hex colors from `ThemeTokenCache`, never per frame.
- Inject read-only `--wb-*` token aliases only inside MCP Apps (`text/html;profile=mcp-app`) frames.

---

## 3. Plane, Drift, and Port-LED Indicators

Always pair each indicator with text. Never signal state by color alone.

| State | Shape | Token | Required Text |
| :--- | :--- | :--- | :--- |
| Intended Plane | Solid `1px` square chip | `--marrow-fg-primary` | `Intended` |
| Observed Plane | Dashed `1px` square chip | `--marrow-fg-muted` | `Observed · untrusted` (for strings) |
| External Owner Lock | Lock icon with muted tint | `--marrow-fg-muted` | `Owner: <principal_id>` |
| `secret_ref` | Masked monospace pill | `--marrow-border-default` | `<scheme>://…/<leaf>` |
| Open Drift | Flat `6px` dot | `--marrow-status-drift` | `Drift` |
| Pass or Clean | Flat `6px` dot | `--marrow-status-ok` | `Pass` or `In sync` |
| Error or Fail | Flat `6px` diamond | `--marrow-status-error` | Canonical error code |

---

## 4. Keyboard Control and Accessibility

| Chord | Action |
| :--- | :--- |
| `Cmd/Ctrl + K` | Open command palette for Schema Kinds, Branches, and Drift |
| `g` then `d` / `b` / `l` | Go to Drift Inbox, Branches, or active list |
| `j` / `k`, `Enter` | Move row focus or open Entity detail drawer |
| `Escape` | Close top drawer or return focus to row |

- Place a host focus-exit button outside every Tier B `<iframe>` (WCAG 2.1.2).
- Keep tab order linear: Branch switcher, command bar, view, drawer.
- Limit transitions to `<= 120 ms` and obey `prefers-reduced-motion: reduce`.

---

## 5. ASD-STE100 UI Microcopy Rules

Apply ASD-STE100 to every UI label, empty state, banner, and error message:
- Write in active voice with an explicit subject.
- Put one instruction or fact in each sentence.
- Limit every sentence to `<= 20` words.
- Match every domain noun 1:1 with `CONTEXT.md` (no synonym drift).
- Omit marketing words and filler (`please`, `oops`, `something went wrong`).
- State the exact code, failing ID, and next action.

| Condition | Message Pattern |
| :--- | :--- |
| Empty list | `No <Kind> Entities exist on <snapshot_id>. Open a Branch to add one.` |
| Empty Drift Inbox | `No open Drift exists on <branch_name>. Intended and observed values match.` |
| `truncated: true` | `Showing <n> of >=<total> items (<reason>). Filter results or load next page.` |
| `CONSTRAINT_VIOLATION` | `CONSTRAINT_VIOLATION (<constraint_kind>): <field> conflicts with <entity_id>. Use a valid value: <hint>.` |
| `FIELD_OWNER_VIOLATION` | `FIELD_OWNER_VIOLATION: <principal_id> owns <field>. Request an ownership handoff to edit.` |
| `CONTEXT_CHANGED` | `CONTEXT_CHANGED: The Active Branch Context changed. Check the target Branch and retry.` |
| `DRY_RUN_BUSY` | `DRY_RUN_BUSY: The dry-run queue is full. Retry after 1 second.` |
| `SCHEMA_INCOMPATIBLE` | `SCHEMA_INCOMPATIBLE (<from> to <to>): Rebase the Branch to fix <count> errors.` |
| Stale external check | `Check <name> ran on <old_snap>. Run it again on <current_snap>.` |
| UI Extension failure | `UI Extension <id> stopped after repeated errors. The host view stays active.` |

---

## 6. Operator Theme Overrides and Anti-Derivative Bans

- Operators may override the 13 `--marrow-*` tokens and spacing density (`compact` or `default`) via theme config.
- `TokenSyncService` pushes active operator overrides to every Tier B `<iframe>` UI Extension.
- Never fork core or a Schema Pack only to change colors, density, or column order.
- Reject derivative layouts: 50-link sidebars, single-plane forms hiding Drift, KPI donut dashboards, and neon or mesh backgrounds.
