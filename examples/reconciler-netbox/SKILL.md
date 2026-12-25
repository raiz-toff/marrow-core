---
name: reconciler-netbox
description: Run and cut over the standalone Tier 2 NetBox v4 brownfield shadow-sync and HMAC-SHA512 webhook daemon.
license: Apache-2.0
compatibility: Requires Go 1.23.4, a running Marrow HTTP server with net.dcim and net.ipam packs, and NetBox v4 REST or webhook access.
metadata:
  marrow_tier: "tier-2-external-reconciler"
  marrow_principal: "rcn_netbox"
allowed-tools: Read Write Edit Bash
---

# NetBox Brownfield Reconciler (`reconciler-netbox`)

`reconciler-netbox` synchronizes NetBox v4 DCIM and IPAM inventory into Marrow over `/v1/ingest` and `/v1/outbox`.
It imports only `pkg/reconciler` and the Go standard library (`ADR-0011`, `GOV-05`).

## Entity Mapping and Deterministic Identity

`DeterministicEntityID` hashes `"marrow.netbox/v1\x00<model>:<id>"` with SHA-256 into an RFC 9562 v5 UUID.
Repeated polls and webhook deliveries always target the same Marrow `entity_id`.

| NetBox v4 Model | Marrow Schema Kind | Plane Split |
| :--- | :--- | :--- |
| `dcim.site` | `net.dcim.Site` | Intended (`slug`, `region`, `facility_code`, `status`) |
| `dcim.rack` | `net.dcim.Rack` | Intended (`site_id`, `name`, `u_height`, `power_budget_watts`) + Observed (`measured_watts`) |
| `dcim.device` | `net.dcim.Device` + `net.dcim.RackUnitAllocation` | Intended placement + Observed (`oper_status`, `serial_number`) |
| `dcim.interface` | `net.dcim.Interface` | Intended (`speed_mbps`, `mtu`, `admin_enabled`) + Observed (`mtu`, `oper_up`) |
| `ipam.vrf` | `net.ipam.VRF` | Intended (`name`, `rd`, `enforce_unique`, `description`) |
| `ipam.prefix` | `net.ipam.Prefix` | Intended (`vrf_id`, `site_id`, `cidr`, `role`, `status`, `description`) |
| `ipam.ipaddress` | `net.ipam.IPAddress` | Intended (`vrf_id`, `interface_id`, `address`, `status`) + Observed (`arp_mac`) |

## Operating Procedure

1. Mint a short-lived PASETO `v4.public` reconciler token for principal `rcn_netbox`.
2. Export `NETBOX_API_TOKEN` and `NETBOX_WEBHOOK_SECRET` in the daemon environment.
3. Start `reconciler-netbox` with `--marrow-url`, `--token-file`, `--netbox-url`, and `--webhook-addr`.
4. Point NetBox v4 webhooks at `POST /webhook` with HMAC-SHA512 signing enabled.
5. Run `POST /v1/ownership/cutover` as a human operator to transfer ready sites or entities to `@marrow`.

## Ownership Cutover and `207 Multi-Status` Behavior

`NetBoxShadowSyncer` submits batches with `batch_mode: "per_plane_partial"` and `update_managed_fields: true`.
Before cutover, Marrow stamps `managed_fields` to `rcn_netbox` and blocks conflicting branch edits with `403 FIELD_OWNER_VIOLATION`.
After cutover to `@marrow`, Marrow rejects stale NetBox Intended writes with `207 Multi-Status` while committing Observed telemetry.
The daemon dead-letters each non-retryable `FIELD_OWNER_VIOLATION` field and omits it on future sync passes.
