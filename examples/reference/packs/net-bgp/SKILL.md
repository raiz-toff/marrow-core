---
name: net-bgp
description: Author and verify the net.bgp 1:1 Sidecar Aspect Schema Pack for Marrow devices.
license: Apache-2.0
compatibility: Requires marrow CLI; live fixture verification requires PostgreSQL 18 plus net.dcim and net.ipam packs.
metadata:
  marrow_pack_api: "marrow.pack/v1"
  marrow_pack_id: "net.bgp"
allowed-tools: Read Write Edit Bash
---

# net.bgp Schema Pack Rules

`net.bgp` attaches `RouterAspect` as a cross-pack 1:1 Sidecar Aspect on `net.dcim.Device` without modifying `net.dcim`.

## Authoring Rules

1. Keep `bgp_router_per_device` unscoped (`scope: []`) with `fields: [device_ref]` for 1:1 Sidecar Aspect discovery.
2. Assign `device_ref`, `vrf_id`, `local_asn`, `router_id`, `admin_state`, and `md5_secret_ref` to the `intended` plane.
3. Assign `established_peers` and `oper_state` to the `observed` plane under `field_owner: observed`.
4. Store BGP MD5 keys as `secret_ref` URIs (`vault://`, `env://`, `sops://`, or `k8s-secret://`), never plaintext.
5. Keep `local_asn` within `[1, 4294967294]` under `intended_constraints`.
6. Limit `ui_hints` to the six ratified keys in `marrow.pack/v1`.
7. Run `marrow pack lint --json examples/reference/packs/net-bgp` until exit code `0`.
