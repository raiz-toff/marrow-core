---
name: ipam-prefix-inspector
description: Author and verify the marrow/ipam-prefix-inspector Tier A Dedicated Worker UI Extension for net.ipam.Prefix slots.
license: Apache-2.0
compatibility: Requires marrow CLI for offline bundle verification and Marrow Host Shell SDK protocol ^1.0.
metadata:
  marrow_plugin_api: "marrow.plugin/v1"
  marrow_plugin_id: "marrow/ipam-prefix-inspector"
allowed-tools: Read Write Edit Bash
---

# marrow/ipam-prefix-inspector Plugin Rules

`marrow/ipam-prefix-inspector` renders deterministic IPv4 and IPv6 CIDR capacity summaries for `net.ipam.Prefix` entities inside a Tier A Dedicated Worker.

## Authoring Rules

1. Keep `entrypoint.tier` set to `declarative_worker` with `network_policy.connect_allowlist: []` and `wasm: false`.
2. Attach `port.onmessage` synchronously inside `self.onmessage` during the `marrow:init` handshake.
3. Return closed 15-primitive `DeclarativeNode` ASTs within `50 ms` for `entity.badge`, `table.column_cell`, and `entity.summary_card`.
4. Keep `entity.badge` responses at or below eight AST nodes.
5. Compute IPv4 and IPv6 masks, host counts, `/64` subnet counts, and RFC scopes with pure `BigInt` arithmetic.
6. Acknowledge `slot.action` before sending `ui.openHostModal` or `workbench/proposeDiff` requests over the `MessagePort`.
7. Disable status mutation proposals whenever `active_branch_context.branch_id` equals `0`.
8. Recompute `entrypoint.bundle_digest` after every edit to `ui/index.js` and run `marrow plugin verify --json`.
