---
name: topology-canvas-lens
description: Author and verify the marrow/topology-canvas-lens Profile 2 MCP Apps 2D canvas plugin for switching network uplink graphs.
license: Apache-2.0
compatibility: Requires marrow CLI for offline bundle verification and Marrow Host Shell supporting MCP Apps 2026-01-26 over MessageChannel.
metadata:
  marrow_plugin_api: "marrow.plugin/v1"
  marrow_plugin_id: "marrow/topology-canvas-lens"
  marrow_plugin_version: "1.0.0"
  mcp_apps_protocol: "2026-01-26"
allowed-tools: Read Write Edit Bash
---

# `marrow/topology-canvas-lens` Plugin Rules

This Profile 2 iframe extension renders directed `net.topology.uplink` graphs onto a 2D `<canvas>` inside an opaque-origin sandbox.
It pairs spatial bounding-box hit-testing with a synchronized ARIA keyboard listbox and staged `workbench/proposeDiff` drain mutations.

## Authoring Rules

1. Keep `entrypoint.tier: webview_iframe`, `entrypoint.profile: profile_2`, and `entrypoint.sandbox: "allow-scripts"` for opaque-origin isolation.
2. Preserve the nonce-gated `<meta http-equiv="Content-Security-Policy">` tag with `default-src 'none'` and `connect-src 'none'`.
3. Read colors exclusively from cached `--marrow-*` and `--wb-*` tokens refreshed on `ui/initialize` and `theme.sync`.
4. Avoid hardcoded hex colors, inline event attributes, browser storage APIs, cookies, and direct network requests.
5. Index node cards in `SpatialBoxIndex` for pointer hit-testing and synchronize `aria-node-list` for roving keyboard selection.
6. Stage `admin_state` drain or activate updates exclusively through `workbench/proposeDiff` on active non-Main branches.
7. Recompute `entrypoint.bundle_digest` after editing `ui/index.html` and run `marrow plugin verify` until exit code `0`.
