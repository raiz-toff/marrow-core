# Authoring Schema Packs, UI Extensions, and Workspace Overlays

Marrow Core separates domain models and UI views from the Go kernel binary. Operators extend Marrow by placing declarative `marrow.pack/v1` Schema Packs, sandboxed `marrow.ui.sdk/v1` UI Extensions, and `ui/{theme,views}.yaml` files inside `--workspace` (or `/etc/marrow`).

---

## 1. Schema Packs (`marrow.pack/v1`)

Scaffold and lint a Schema Pack:

```bash
marrow init pack net.edge --out workspace/packs/net-edge
marrow pack lint --json workspace/packs/net-edge
```

### Key Rules
- **Explicit Plane Assignment:** Every field declares `plane: intended`, `plane: observed`, or `plane: paired`.
- **Zero Plaintext Secrets:** Secrets use `type: secret_ref` with allowed URI schemes (`vault`, `env`, `sops`, `k8s-secret`) matching `^(vault|env|sops|k8s-secret)://[A-Za-z0-9._:/@=-]+$` (`<= 512` bytes). Plaintext values fail at write time with `CONSTRAINT_VIOLATION`.
- **Write-Time Constraint Primitives:** Bind fields to Tier 0 PostgreSQL 18 exclusion/uniqueness slots (`unique_tuple`, `range_non_overlapping`, `cidr_non_overlapping`, `cidr_containment`, `dag_acyclic`).
- **Cost-Bounded CEL Policy Gates:** Declare `cel_gates` with `verdict: ALLOW | REQUIRE_HUMAN | DENY` evaluated on `/mcp` `proposal.submit`.
- **Closed 6-Key `ui_hints`:** Only `display_field`, `list_columns` (`<= 8`), `field_sections`, `status_mapping`, `unit_suffix`, and `default_sort` are allowed. Editing `ui_hints` never increments `storage_epoch`.

### Live Fixture Testing Against PostgreSQL 18
`fixtures/*.yaml` declare `valid_entities` and `invalid_entities` (with `expected_error_code`). Run them inside an isolated ephemeral PostgreSQL 18 schema that drops automatically on exit:

```bash
marrow pack test --dsn "postgres://marrow:pw@127.0.0.1:5432/marrow?sslmode=disable" --json workspace/packs/net-edge
# Or launch an ephemeral Podman/Docker postgres:18 container automatically:
marrow pack test --ephemeral-pg18 --json workspace/packs/net-edge
```

### Signed Destructive Migrations
When a pack includes `migrations/*.yaml` with breaking/Tier 3 operations, verify Ed25519 signatures offline and at server boot with `--pubkeys`:

```bash
marrow pack lint --pubkeys ./pack-pubkeys.json --json workspace/packs/net-edge
```

---

## 2. Automatic 1:1 Sidecar Aspects (Zero Table Forking)

To extend an upstream Kind (such as `net.core.Device`) with domain-specific fields (such as BGP or PoE) without modifying or forking the upstream pack, define a **1:1 Sidecar Aspect Kind**:

1. Add an `entity_ref` field (`plane: intended` or `paired`) targeting the upstream Kind (`target_kind: net.core.Device`).
2. Add an **unscoped single-column** `unique_tuple` constraint (`scope: []`, `fields: [<join_field>]`).

```yaml
api_version: marrow.pack/v1
id: net.bgp
version: 0.1.0
kernel_api_range: ">=1.0.0 <2.0.0"
schema_kinds:
  - name: PeerAspect
    fields:
      device_id: { type: entity_ref, target_kind: net.core.Device, plane: intended, required: true }
      local_asn: { type: int64, plane: paired, required: true }
      md5_ref:   { type: secret_ref, schemes: [vault], plane: intended }
    constraints:
      - { id: one_bgp_per_device, primitive: unique_tuple, enforcement: write_time_invariant, scope: [], fields: [device_id] }
```

`GET /v1/ui/bootstrap` automatically discovers `net.bgp.PeerAspect` (filtering by the caller's PASETO `SchemaScopes` and excluding `1:N` scoped tuples), and the Host Shell renders its **Intended** and **Observed · untrusted** planes inline inside `net.core.Device` Entity Detail.

---

## 3. UI Extensions (`marrow.ui.sdk/v1`)

Runtime Module Federation, shared `window.React`, and `allow-same-origin` same-host iframes are forbidden. Extensions run in one of two isolated sandboxes:

| Tier | CLI Flag | Allowed Slots | Isolation Model |
| :--- | :--- | :--- | :--- |
| **Tier A: Declarative Worker** | `--tier=worker` | `entity.badge` (`<= 3`), `entity.header_action` (`<= 3`), `entity.summary_card`, `field.renderer`, `table.column_cell`, `command.palette_action` | Shared Dedicated Web Worker (`connect-src 'none'`); `50 ms` hard timeout; closed 15-primitive AST (`depth <= 8`, `nodes <= 250`); `3`-error/`60 s` circuit breaker |
| **Tier B: Profile 2 Webview** | `--tier=webview` | `entity.tab`, `branch.diff_view`, `topology.canvas`, `app.full_page` | Opaque null-origin `<iframe sandbox="allow-scripts allow-forms">` with per-response 128-bit CSPRNG script nonce, `MessageChannel` port transfer, LRU=3 cap, and external WCAG 2.1.2 focus-exit + **Suspend Frame** toolbar |

Scaffold and verify both tiers:

```bash
marrow init plugin org/bgp-badge --tier=worker --out workspace/plugins/bgp-badge
marrow plugin verify --json workspace/plugins/bgp-badge

marrow init plugin org/rack-view --tier=webview --out workspace/plugins/rack-view
marrow plugin verify --json workspace/plugins/rack-view
```

- **Zero Silent Writes:** Calling `mutation.propose` from any extension never commits directly; the Host Shell opens the native `MutationProposalSheet` showing attribution, target Branch, and `before -> after` field diff, and rejects stale submissions with `CONTEXT_CHANGED`.
- **`secret_ref` Protection:** `SecretPill` fields are never delegated to Tier A `field.renderer` or `table.column_cell` plugins.

---

## 4. Workspace Directory Layering (`--workspace` & `/etc/marrow`)

`marrow serve` resolves layers in precedence order: **`--workspace` -> `/etc/marrow` -> embedded defaults**. Higher layers never silently fall back to lower layers when a manifest or theme file is invalid (fail-closed no-downgrade rule).

```text
workspace/
├── packs/          # Pack directories or .tar / .tar.gz bundles (disabled: true shadows lower layers)
├── plugins/        # Verified Tier A / Tier B plugin directories (disabled: true shadows lower layers)
└── ui/
    ├── theme.yaml  # 13 --marrow-* CSS tokens + color_scheme (light|dark) + density (default|compact)
    └── views.yaml  # Per-Kind list_columns, field_sections, default_sort, and default_plugin
```

`theme.yaml` enforces WCAG 2.1 AA (`>= 4.5:1`) contrast across foreground, muted, accent, and status tokens against canvas and surface backgrounds (`THEME_CONTRAST_VIOLATION` on failure), and `TokenSyncService` pushes live token and density updates to every mounted UI Extension.
