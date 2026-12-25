---
name: dcim-rack-elevation
description: Author, inspect, and verify the marrow/dcim-rack-elevation Profile 2 MCP Apps rack elevation UI plugin.
license: Apache-2.0
compatibility: Requires marrow CLI for offline plugin verification and Marrow Host Shell for iframe mounting.
metadata:
  marrow_plugin_api: "marrow.plugin/v1"
  marrow_plugin_id: "marrow/dcim-rack-elevation"
  marrow_plugin_version: "1.0.0"
allowed-tools: Read Write Edit Bash
---

# `marrow/dcim-rack-elevation` Reference UI Plugin

`marrow/dcim-rack-elevation` renders a dual-face `Front` and `Rear` rack-unit schematic for `net.dcim.Rack` inside a Tier B Profile 2 `<iframe>`.
The plugin initializes via MCP Apps `2026-01-26`, consumes injected `--marrow-*` and `--wb-*` tokens, and stages mutations through `workbench/proposeDiff`.

## Mounted Slot and Capabilities

- `entity.tab` (`net.dcim.Rack`): Resizable elevation schematic (`420px` to `960px`) with power-budget comparison across `intended` and `observed` planes.
- `read_entities` and `read_drift`: Reads `net.dcim.Rack`, `net.dcim.RackUnitAllocation`, `net.dcim.Device`, and open device Drift records.
- `propose_mutation`: Stages `1U` `[ru, ru+1)` slot proposals on writable Branches for confirmation in the Host `MutationProposalSheet`.

## Authoring Rules

1. Keep `entrypoint.profile` set to `profile_2` with `sandbox: "allow-scripts"` and an empty `connect_allowlist`.
2. Preserve the `Content-Security-Policy` `<meta>` tag with `default-src 'none'`, `connect-src 'none'`, and `'nonce-__MARROW_CSP_NONCE__'`.
3. Style every HTML and SVG rule with `--marrow-*` or `--wb-*` custom properties without hardcoded hex colors.
4. Clamp `u_height` to `[1, 60]` and keep total `<svg>` element count strictly below `400`.
5. Forward `Mod+K`, `Mod+P`, `Mod+Shift+D`, `F6`, `Shift+F6`, and `Escape` shortcuts through `ui/forwardShortcut`.
6. Recompute `entrypoint.bundle_digest` after every edit to `ui/index.html`.
7. Run `marrow plugin verify --json examples/reference/plugins/dcim-rack-elevation` until exit code `0`.
