# Contract: Frontend, React & Web UI Extensibility (`marrow.ui.sdk/v1`)

- **Status:** Ratified Baseline (Phase 3).
- **Date:** 2026-12-23.
- **Deliverable:** Zero-rebuild UI Extension contract enforcing Branch-Context, upgrade survival, zero ambient auth, and style isolation.
- **Constitution / Spec:** Principle 9, `FR-19`–`FR-22`.

---

## 1. Two-Tier Slot Runtime Model

Runtime Module Federation / shared host `window.React` loaders are **banned** (upgrade fragility, cookie theft, CSS bleed).

| Tier | Target Extension Slots | Execution Runtime | Cardinality & Hard Bounds |
| :--- | :--- | :--- | :--- |
| **Tier A: Declarative Worker** | `entity.badge`, `entity.header_action`, `entity.summary_card`, `field.renderer`, `table.column_cell`, `command.palette_action` | Headless Web Worker emitting closed ~15-primitive descriptors rendered by host React (`textContent`-only) | **1 shared Worker per `extension_id`** (never 1/row); `16 ms` soft / `50 ms` hard kill; `max_primitives <= 64` (`<= 8` for badges); `3` crashes/min disables extension |
| **Tier B: Sandboxed `<iframe>` Webview** | `entity.tab`, `branch.diff_view`, `topology.canvas`, `app.full_page` | Independent static HTML/JS/CSS bundle (any React version, bundler, WebGL/SVG/Canvas2D) communicating over `MessageChannel` | LRU hot-frame cap `3`; `min_height_px`/`max_height_px` clamped; zero host CSS/DOM access |

---

## 2. Manifest Declaration Schema

```yaml
ui_extensions:
  - id: net.core.rack-elevation
    version: 1.4.0
    sdk_protocol_range: "^1.0"
    signature:
      alg: ed25519
      key_id: "org:neteng/signing-key-2026"
      digest: "sha256:4a7c12..."
      sig: "<base64-ed25519-signature>"
    entrypoint:
      tier: webview_iframe              # "declarative_worker" | "webview_iframe"
      asset_bundle: "ui/rack-elev/"
      bundle_digest: "sha256:4a7c12..."
      index: "index.html"
    slots:
      - slot_id: "entity.tab"
        target_kinds: ["net.core.Rack"]
        label: "Rack Elevation"
        layout: { min_height_px: 360, max_height_px: 1200, resizable: true }
    requested_capabilities:
      operations: ["read_entities", "read_relations", "read_drift", "propose_mutation"]
      schema_kinds: ["net.core.Rack", "net.core.RackUnitAllocation", "net.core.Device"]
      planes: ["intended", "observed"]
      clipboard_write: false            # opt-in + transient user gesture only
      wasm: false                       # opt-in -> adds 'wasm-unsafe-eval' to script-src
    network_policy:
      connect_allowlist: []             # empty default -> CSP connect-src 'none'
```

The kernel verifies the Ed25519 `signature` block (`alg`, `key_id`, `digest`, `sig`) over `plugin.yaml` and `bundle_digest` before mounting any UI Extension.

### 2.1 Theme Pack Manifest Schema (`marrow.theme/v1`)
Theme Packs supply signed, token-only palettes matching `docs/schemas/theme.v1.schema.json` with zero raw CSS and zero scripts.

```yaml
api_version: marrow.theme/v1
id: org.zinc-contrast
version: 1.0.0
signature:
  alg: ed25519
  key_id: "org:design/signing-key-2026"
  digest: "sha256:9f86d0..."
  sig: "<base64-ed25519-signature>"
themes:
  - name: high-contrast-dark
    color_scheme: dark
    density: compact
    tokens:
      --marrow-bg-canvas: "#09090b"
      --marrow-bg-surface: "#18181b"
      --marrow-fg-primary: "#f4f4f5"
      --marrow-fg-muted: "#a1a1aa"
      --marrow-border-default: "#3f3f46"
      --marrow-accent: "#60a5fa"
      --marrow-status-ok: "#4ade80"
      --marrow-status-drift: "#fbbf24"
      --marrow-status-error: "#f87171"
      --marrow-font-sans: "Inter, ui-sans-serif, system-ui"
      --marrow-font-mono: "JetBrains Mono, ui-monospace, monospace"
      --marrow-radius-sm: "3px"
      --marrow-radius-md: "6px"
```

- Every theme entry must define all 13 closed `--marrow-*` tokens, `color_scheme`, and `density` (`default` or `compact`).
- Unknown token keys and raw CSS declarations fail schema validation.
- Text tokens must pass WCAG `>= 4.5:1` contrast against canvas and surface colors.
- Border and focus tokens must pass WCAG `>= 3:1` contrast against canvas and surface colors.

---

## 3. Isolation Profiles, CSP & Nonce Handshake

### Tier A Web Worker HTTP Headers (Mandatory)
```http
Content-Security-Policy: default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'
X-Content-Type-Options: nosniff
```
Blocks `fetch()`/`XMLHttpRequest`/`WebSocket` carrying host session cookies. Zero tokens passed into Worker scope.

### Tier B `<iframe>` Deployment Profiles
*(Chromium-only `credentialless` is NOT relied upon as a primary security boundary.)*

| Profile | Origin Topology | `sandbox` Attribute | Capabilities & Trade-offs |
| :--- | :--- | :--- | :--- |
| **Profile 1 (Recommended Production)** | **Distinct registrable eTLD+1** (e.g., host `marrow.corp.internal`, extension `ext-<digest12>.marrow-sandbox.net`). Host cookies MUST omit `Domain=`. | `sandbox="allow-scripts allow-forms allow-same-origin"` *(safe ONLY when eTLD+1 differs from host)* | Full ES modules, relative WASM, isolated `localStorage`/`IndexedDB`, cross-browser OOPIF isolation. Requires 1 extra sandbox hostname. |
| **Profile 2 (Zero-Config Single-IP Fallback)** | Same hostname; opaque `null` origin. Single-file HTML/inline JS or `blob:` via `srcdoc`. | `sandbox="allow-scripts"` with `referrerpolicy="no-referrer"` *(NEVER combine `allow-same-origin` with host origin)* | Zero extra DNS/TLS for Day-1 local installs. `localStorage`/`IndexedDB`/Cache API throw `SecurityError`; relative module imports unavailable. |

### Tier B CSP Split: Profile 1 HTTP Header vs. Profile 2 `srcdoc` `<meta>` Policy

**Profile 1 (Distinct eTLD+1 Origin — Default `wasm: false` HTTP Response Headers):**
```http
Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data: blob:; worker-src 'self' blob:; child-src blob:; connect-src 'none'; frame-ancestors https://marrow.corp.internal; base-uri 'none'; form-action 'none'
X-Content-Type-Options: nosniff
Cross-Origin-Resource-Policy: cross-origin
```

**`--plugin-sandbox-origin` Profile 1 Activation Contract:**
- Passing `--plugin-sandbox-origin https://<sandbox-origin>` activates Profile 1 for Tier B `<iframe>` bundles.
- The sandbox origin must use a distinct registrable eTLD+1 from the host origin.
- Sandbox responses must include `frame-ancestors <host-origin>` and `Cross-Origin-Resource-Policy: cross-origin`.
- Omitting `--plugin-sandbox-origin` keeps Tier B bundles on Profile 2 (`srcdoc` opaque `null` origin).

**Profile 2 (Opaque `null` Origin `srcdoc` — Default `wasm: false` Host-Injected `<meta>` Policy):**
Under a `null` origin, `'self'` never matches inline scripts, `data:`, or `blob:` URLs.
Omitting `worker-src` falls back to `default-src 'none'`. The host injects:
```html
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'nonce-<CSPRNG>' blob:; style-src 'unsafe-inline' blob:; img-src data: blob:; font-src data: blob:; worker-src blob:; child-src blob:; connect-src 'none'; base-uri 'none'; form-action 'none'">
```

**Capability-Gated Plugin WASM CSP (`requested_capabilities.wasm`):**
- The host omits `'wasm-unsafe-eval'` from `script-src` by default when `requested_capabilities.wasm` is `false`.
- Setting `requested_capabilities.wasm: true` appends `'wasm-unsafe-eval'` to `script-src` and keeps `connect-src 'none'`.

**Profile 2 Dynamic `import()`, Assets, Fonts & Inner Web Workers:**
- **Option A (Default Single-File Bundle):** Inline JS chunks (`vite-plugin-singlefile` / `esbuild --bundle`), `data:` fonts/images, and Blob-inlined inner Workers (`new Worker(URL.createObjectURL(new Blob([src], { type: 'text/javascript' })))`, inheriting `null` origin + `connect-src 'none'`).
- **Option B (Multi-Chunk / Large WASM via `assets.read(path)`):** Host SDK returns a digest-verified transferable `ArrayBuffer` over `MessagePort` (capped per manifest; zero ambient HTTP `fetch()`, zero cookies). **Browser CSP caveat:** `connect-src 'none'` blocks `fetch(blobUrl)` and `WebAssembly.instantiateStreaming(fetch(blobUrl))` in browsers! Plugins **MUST** pass the returned `ArrayBuffer` directly to `WebAssembly.instantiate(buffer)` and `new FontFace(family, buffer)` (+ `document.fonts.add(face)`), reserving `URL.createObjectURL(blob)` strictly for `import(blobUrl)`, `<img src>`, and `new Worker(blobUrl)`.

### Nonce-Guarded `MessageChannel` Handshake
1. Host generates CSPRNG 128-bit one-time `handshake_nonce` and injects it into iframe bootstrap config.
2. Frame posts `{ type: "marrow:ready", nonce }`.
3. Host checks **both** `event.source === iframe.contentWindow` **and** constant-time nonce match, consumes nonce (rejects replays), and replies `{ type: "marrow:init", protocol: "1.0", nonce }` transferring `port2`.
4. All subsequent JSON-RPC 2.0 traffic runs exclusively over `port1`/`port2`.

---

## 4. Host SDK Wire Contract (`marrow.ui.sdk/v1`)

### Initial Context Payload
```ts
interface HostInitContext {
  protocol_version: "1.0";
  extension_instance_id: string;
  slot_id: string;
  context_epoch: number;             // monotonic per mount or branch switch
  active_branch_context: {
    branch_id: number;               // 0 = main
    branch_name: string;             // e.g., "main", "b/agent-42"
    snapshot_id: string;             // "<branch_id>@<seq>"
    mode: "read_only" | "branch_write" | "dry_run";
    can_mutate_main: false;
  };
  target_entity?: { entity_id: string; slug: string; schema_kind: string };
  granted_capabilities: string[];    // user_role ∩ branch_mode ∩ manifest
  design_tokens: Record<string, string>; // --marrow-* custom properties
  color_scheme: "light" | "dark";
}
```

### Method Table & Safety Invariants
| Method | Branch / Security Invariant | Hard Bound |
| :--- | :--- | :--- |
| `data.queryEntities(p)` | Pinned to `ActiveBranchContext.snapshot_id` (stale read responses dropped on `context_epoch` mismatch) | `limit <= 200`, `max_bytes <= 2 MiB` |
| `data.querySubgraph(p)` | Pinned to `ActiveBranchContext.snapshot_id`; `encoding: "json-v1" \| "typed-arrays-v1"` | `max_hops <= 4`, `<= 5000` nodes/chunk (`50,000` session cap, `truncated: true`) |
| `assets.read(path)` | Profile 2 allowlisted manifest asset loader; verifies SHA-256 digest before returning transferable `ArrayBuffer` | Per-asset cap (`<= 8 MiB`); session cap (`<= 32 MiB`) |
| `data.getDrift(p)` | Scoped to `ActiveBranchContext.branch_id` + `snapshot_id` | `limit <= 200` Drift records/page |
| `mutation.propose(req)` | **MUST pass `{ expected_context_epoch, expected_branch_id, idempotency_key, ops[] }`.** Host NEVER rewrites target branch; mismatch returns **`CONTEXT_CHANGED`**. Committed acks always delivered with original epoch/branch. **XSS Defense:** host chrome renders a **mandatory native diff confirmation sheet** showing `extension_id`, target Branch, and exact field diff before kernel submission. | Canonical error envelope; rate-limited |
| `clipboard.writeText(s)` | Requires manifest `clipboard_write: true` + host `navigator.userActivation.isActive` | `<= 64 KiB` plain text |
| `ui.resize(h)` | Clamped to slot `[min_height_px, max_height_px]` | `<= 10 req/s` |
| `ui.navigate(route)` | Allowlisted relative routes (`entity/:id`, `branch/:id`, `drift/:id`) | Rejects `javascript:` / external URLs |
| `ui.openHostModal(desc)` | Closed Tier A primitives + mandatory attribution header (`"Requested by <id>@<ver>"`); no secret/password inputs | `<= 1` per `2s`, max `1` open; returns `{ outcome: "confirmed" \| "cancelled" \| "dismissed", values? }` |
| `events.subscribe(k)` | `context.branchChanged`, `context.themeChanged`, `data.snapshotAdvanced` | Max `10` subscriptions/instance |

### Flood Control & Accessibility
- **Rate Limit:** Token bucket `60 req/s` sustained, `120` burst, `<= 4` in-flight RPCs; breach terminates Worker or drops `MessagePort`.
- **WCAG 2.1.2 Keyboard-Trap Exit:** Host renders an external focus-exit sentinel and `Suspend Frame` control **outside** the iframe document—zero reliance on iframe cooperation.

---

## 5. `typed-arrays-v1` Transferable Subgraph Payload (Zero Custom Binary Framing)

v1 ships `encoding: "json-v1"` (default, ~600 KB / ~2–4 ms parse for `5,000` nodes) and optional `encoding: "typed-arrays-v1"` using standard browser-native transferable TypedArrays over `MessagePort` transfer lists:

```ts
interface TypedArraysSubgraphChunk {
  encoding: "typed-arrays-v1";
  truncated: boolean;
  kindTable: string[];
  nodeIds: string[];
  nodeKindIdx: Uint16Array;    // transferable buffer
  nodeDriftFlag: Uint8Array;   // transferable buffer (0 = clean, 1 = open drift)
  edgeSrcIdx: Uint32Array;     // transferable buffer
  edgeDstIdx: Uint32Array;     // transferable buffer
  edgeKindIdx: Uint16Array;    // transferable buffer
}
```
- **Deferred Binary Protocol:** Custom 32-byte little-endian `"MBG1"` (`columnar-bin-v1`) framing is deferred to Wave 3 (`DEFER-01`) pending real >16 ms main-thread profiling evidence.
- **Zero Kernel `positions`:** 2D canvas coordinates are computed client-side or stored in isolated Profile 1 extension storage.

---

## 6. Design-Token Sync Contract
Host pushes `--marrow-bg-canvas`, `--marrow-bg-surface`, `--marrow-fg-primary`, `--marrow-fg-muted`, `--marrow-border-default`, `--marrow-accent`, `--marrow-status-ok`, `--marrow-status-drift`, `--marrow-status-error`, `--marrow-font-sans`, `--marrow-font-mono`, `--marrow-radius-sm`, `--marrow-radius-md`, and `color_scheme: "light" | "dark"` at handshake and on `events.themeChanged`. Zero-dependency `@marrow/ui-sdk` (~4 KiB) applies them to `:root`.

---

## 7. MCP Apps (`2026-01-26`) Compatibility Surface & `ViewportMount` Cliff

### MCP Apps (`2026-01-26`) Bridge Surface
`HostSdkBridge` exposes the MCP Apps (`2026-01-26`) JSON-RPC surface for `text/html;profile=mcp-app` guest bundles.
The host injects read-only `--wb-*` CSS aliases strictly inside `text/html;profile=mcp-app` frames.
Native Marrow views and `marrow.ui.sdk/v1` bundles use `--marrow-*` tokens directly.

| Method | `HostSdkBridge` Contract |
| :--- | :--- |
| `ui/initialize` | Returns protocol version, `ActiveBranchContext`, granted capabilities, and theme tokens. |
| `ui/update-model-context` | Publishes bounded guest model context for the active `context_epoch`. |
| `ui/forwardShortcut` | Forwards allowlisted keys (`Mod+K`, `Mod+P`, `Mod+Shift+D`, `F6`, `Shift+F6`, `Escape`) to `KeyboardRouter`. |
| `workbench/queryState` | Returns read-only active Branch, snapshot, and target Entity state. |
| `workbench/proposeDiff` | Submits Branch-scoped mutation ops to the mandatory native host diff confirmation sheet. |

### Imperative `ViewportMount` & `CanvasDataGrid` Cliff
- **DOM Table Limit (`<= 400` cells):** Host views render `<HairlineTable>` when `rowCount * colCount <= 400`.
- **Canvas Cliff (`> 400` cells):** `shouldUseCanvasDataGrid(rows, cols)` switches views to `<CanvasDataGrid>` via `ViewportMount<T>`.
- **ARIA Grid Pool:** `CanvasDataGrid` paints a DPR-scaled `<canvas>` and pools at most `30` synchronized `role="grid"` rows.
- **Topology Tiers:** `resolveTopologyRenderTier(nodes)` selects `svg` (`<= 400`), `canvas2d` (`401-4,000`), or `webgpu` (`> 4,000`).

---

## 8. Atomic Extension Hot-Reload

- Operators trigger reload via `SIGHUP` or `POST /v1/admin/extensions/reload`.
- The loader validates signatures, schemas, and WCAG contrast gates for all candidate packs, plugins, and themes in staging.
- On any verification error, the host keeps the last good registry and records the failure in `disabled[]`.
- When all candidates pass, the host swaps the active registry atomically and writes a `Security Audit Record`.
- Active Tier B frames receive `events.themeChanged` after a Theme Pack swap.
- Setting `--immutable-extensions` blocks `SIGHUP` and `POST /v1/admin/extensions/reload` and returns `403 Forbidden`.
