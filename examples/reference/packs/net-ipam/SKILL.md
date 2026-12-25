---
name: net-ipam
description: Author and verify the net.ipam VRF, laminar Prefix, and IPAddress Schema Pack for Marrow.
license: Apache-2.0
compatibility: Requires marrow CLI; live fixture verification requires PostgreSQL 18 plus the net.dcim pack.
metadata:
  marrow_pack_api: "marrow.pack/v1"
  marrow_pack_id: "net.ipam"
allowed-tools: Read Write Edit Bash
---

# net.ipam Schema Pack Rules

`net.ipam` models `VRF`, laminar `Prefix` hierarchies, and per-VRF `IPAddress` allocations on `marrow.pack/v1`.

## Authoring Rules

1. Keep `VRF` constraints `vrf_name_unique` and `vrf_rd_unique` unscoped (`scope: []`) for namespace-wide uniqueness.
2. Scope `prefix_laminar_hierarchy` and `ip_unique_per_vrf` by `[vrf_id]` so overlapping prefixes remain isolated across VRFs.
3. Use `hierarchy_disjoint_peers` on `Prefix.cidr` with `container_roles: [aggregate, container]` and `leaf_roles: [leaf]`.
4. Assign `IPAddress.arp_mac` to the `observed` plane under `field_owner: observed`.
5. Assign all `VRF` and `Prefix` attributes, plus `IPAddress` addressing fields, to the `intended` plane.
6. Limit `ui_hints` on every Schema Kind to the six ratified `marrow.pack/v1` keys.
7. Run `marrow pack lint --json examples/reference/packs/net-ipam` until exit code `0`.
