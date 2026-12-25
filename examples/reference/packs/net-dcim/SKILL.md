---
name: net-dcim
description: Author, extend, and verify the net.dcim physical data center inventory Schema Pack.
license: Apache-2.0
compatibility: Requires marrow CLI for offline linting and PostgreSQL 18 for live pack tests.
metadata:
  marrow_pack_api: "marrow.pack/v1"
  marrow_pack_id: "net.dcim"
  marrow_pack_version: "1.0.0"
allowed-tools: Read Write Edit Bash
---

# `net.dcim` Reference Schema Pack

`net.dcim` models physical sites, racks, devices, network interfaces, and rack-unit reservations for a leaf-spine topology.
Downstream routing, addressing, security, and change packs reference `net.dcim` Kinds through typed `entity_ref` fields.

## Owned Schema Kinds

- `Site`: Facility location identified by a globally unique `slug`.
- `Rack`: Physical cabinet scoped to a `Site` with `u_height`, `power_budget_watts`, and observed `measured_watts`.
- `Device`: Rack-mounted switch or server with unique `hostname`, `allocated_watts`, observed telemetry, and `bmc_secret_ref`.
- `Interface`: Device port with paired-plane `mtu` drift detection and per-device `name` uniqueness.
- `RackUnitAllocation`: Half-open `[)` `int4range` slot reservation enforcing `range_non_overlap` per `(rack_id, face)`.

## Authoring Rules

1. Keep every Kind and field name stable across minor versions.
2. Assign each field explicitly to `intended`, `observed`, or `paired`.
3. Store BMC credentials as `secret_ref` URIs (`vault://`, `env://`, `sops://`, or `k8s-secret://`).
4. Express rack-unit bounds as half-open `[lower, upper)` `int4range` values.
5. Keep blueprint fanout at or below 256 emitted entities per expansion.
6. Declare `reverse_dependencies` with `max_affected_rows <= 256` on every cross-entity CEL gate.
7. Run `marrow pack lint --json` until exit code `0`.
8. Run `marrow pack test --dsn <pg18-url> --json` before merging schema edits.
