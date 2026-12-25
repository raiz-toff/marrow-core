---
name: dcim-poe
description: Author and verify the dcim.poe 1:1 Sidecar Aspect Schema Pack for Power over Ethernet interfaces.
license: Apache-2.0
compatibility: Requires marrow CLI; live fixture verification requires PostgreSQL 18 and the net.dcim pack.
metadata:
  marrow_pack_api: "marrow.pack/v1"
  marrow_pack_id: "dcim.poe"
  marrow_pack_version: "1.0.0"
allowed-tools: Read Write Edit Bash
---

# dcim.poe Schema Pack Rules

This Schema Pack attaches `PortAspect` as a 1:1 Sidecar Aspect on `net.dcim.Interface` without editing `net.dcim`.

## Authoring Rules

1. Keep `poe_aspect_per_interface` unscoped (`scope: []`) with `fields: [interface_ref]` for 1:1 Sidecar Aspect discovery.
2. Assign `interface_ref`, `poe_class`, `max_milliwatts`, and `priority` to the `intended` plane.
3. Assign `draw_milliwatts` and `fault_code` to the `observed` plane with `field_owner: observed`.
4. Keep `max_milliwatts` within `[0, 90000]` under `intended_constraints`.
5. Limit `ui_hints` to the six ratified keys in `marrow.pack/v1`.
6. Test duplicate `interface_ref`, range bounds, enum values, and missing references in `fixtures/`.
7. Run `marrow pack lint --json examples/reference/packs/dcim-poe` until exit code `0`.
