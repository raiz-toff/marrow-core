---
name: net-topology
description: Author and verify the net.topology Schema Pack for switching network endpoints and acyclic uplink graphs.
license: Apache-2.0
compatibility: Requires marrow CLI; live fixture verification requires PostgreSQL 18 and the sibling net.dcim pack.
metadata:
  marrow_pack_api: "marrow.pack/v1"
  marrow_pack_id: "net.topology"
  marrow_pack_version: "1.0.0"
allowed-tools: Read Write Edit Bash
---

# `net.topology` Schema Pack Rules

This Schema Pack models switching network endpoints and directed uplink edges without domain code in the kernel.
Each `Endpoint` attaches to one `net.dcim.Interface` as an automatic 1:1 Sidecar Aspect via `endpoint_interface_unique`.

## Authoring Rules

1. Keep `interface_id`, `name`, `tier`, and `admin_state` in the `intended` plane.
2. Keep `oper_status` and `lldp_remote_hint` in the `observed` plane for LLDP telemetry reconcilers.
3. Preserve `endpoint_interface_unique` with `scope: []` and `fields: [interface_id]` to keep 1:1 Sidecar Aspect discovery active.
4. Enforce `dag_acyclic` on `uplink` with `mode: indexed_walk`, `max_traversal_nodes: 10000`, and `max_witness_hops: 64`.
5. Limit `ui_hints` strictly to the six ratified keys in `marrow.pack/v1`.
6. Include positive diamond DAG edges and negative cycle or self-loop cases in `fixtures/`.
7. Run `marrow pack lint` and `marrow pack test` until both exit with code `0`.
