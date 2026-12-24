# RFC 02b: Frontend, React & Web UI Extensibility Architecture

## Title: Two-Tier Isolated UI Extension Seam (Shared Extension Worker Slots + Sandboxed Opaque/Distinct-Origin Webviews)

## Status: Proposed (Round 2 — Revised for VETO-08 & VETO-09)

**Author:** `extensibility-architect`  
**Date:** 2026-12-23  
**Constitution Alignment:** Principles 1, 6, 7, 8, 9  
**Spec Alignment:** FR-19, FR-20, FR-21, FR-22, QT-4  
**Parent RFC:** [02-extensibility-protocol.md](./02-extensibility-protocol.md)  
**Cross-RFC Alignment:** [04-red-team-audit.md](./04-red-team-audit.md)

---

## Context & Problem Statement

Marrow ships an interactive web interface for exploring Entities, Relations, Schema Packs, Drift records, topology canvases, and Mutation Proposals. Third-party developers and internal platform teams must ship custom React and standard Web API views—custom Entity tabs, interactive topology/canvas apps, full application pages, and compact inline widgets—without rebuilding or forking Marrow's core frontend.

Expressed as verifiable EARS requirements:

- **WHEN** a user installs a versioned UI Extension declaring target Extension Slots, **THE SYSTEM SHALL** mount and render that extension at runtime without rebuilding, re-bundling, or forking Marrow's core frontend (FR-19).
- **WHILE** a user inspects a non-`main` Branch or dry-run session, **THE SYSTEM SHALL** propagate the Active Branch Context to every UI Extension read and enforce client-asserted `{ expected_context_epoch, expected_branch_id, idempotency_key }` on every Mutation Proposal, rejecting mismatches with `CONTEXT_CHANGED` (FR-20).
- **WHEN** Marrow upgrades its host UI framework major version (e.g., React 18 → 19 → 20), bundler, or internal CSS pipeline, **THE SYSTEM SHALL** continue executing existing UI Extensions built against supported Host SDK protocol versions without plugin recompilation (FR-21).
- **THE SYSTEM SHALL** isolate third-party UI Extensions (both Tier A Workers and Tier B Webviews) so extension scripts cannot read host cookies, `localStorage`/`sessionStorage`, or privileged `window` objects, cannot issue ambient authenticated `fetch()` calls, and cannot inject CSS into host layout or sibling Extension Slots (FR-22).
- **IF** a UI Extension crashes, leaks memory, floods the Host SDK bridge, hangs keyboard focus, or renders untrusted `observed` text containing HTML/script payloads, **THEN THE SYSTEM SHALL** contain the fault, XSS impact, and focus trap without compromising host credentials or silently submitting mutations.

---

## Considered Alternatives

### Alternative 1: Runtime Module Federation / Dynamic ESM React Remotes
Host loads third-party JavaScript bundles directly into the main host `window` and DOM via Vite/Webpack Module Federation or dynamic `import()`, declaring `react` and `react-dom` as shared singletons.

- **Strengths:** Near-zero serialization latency; shared React Context and router; unified DOM for modals and drag-and-drop.
- **Fatal Flaws (Hard Veto Trigger #5):**
  - **React & Bundler Upgrade Fragility:** Singleton `react` negotiation breaks third-party plugins across major upgrades (fiber/hook dispatcher mismatches).
  - **Zero Credential Isolation:** Remote code runs in host origin with full access to `document.cookie`, `localStorage`, `window`, and authenticated `fetch()`.
  - **CSS Bleed:** Unscoped global CSS resets and class collisions corrupt host layout and sibling tabs.

### Alternative 2: Universal Sandboxed `<iframe>` Webviews (All Slots in Iframes)
Every UI Extension—including 24px inline status badges and full-page canvases—renders inside a sandboxed `<iframe>` over `postMessage`.

- **Strengths:** Hard browser-enforced origin, JS heap, cookie, and CSS isolation; absolute React/bundler independence.
- **Fatal Flaws (When Used for Inline Slots):**
  - **Heavy Per-Slot Overhead:** A 50-row table with inline badges spawns 50 separate browser documents and JS contexts.
  - **Iframe Resize Jitter (CLS)** and clipped popovers/tooltips inside tiny frame rectangles.

### Alternative 3: Declarative Host-Rendered UI Primitives Only (Shopify Remote-UI / Raycast Model)
Third-party code runs headless inside a Web Worker with zero DOM access, emitting JSON-serializable primitive trees rendered by Marrow's host React shell.

- **Strengths:** Zero CSS bleed; native accessibility, modals, and theme coherence; tiny memory overhead; zero React version coupling.
- **Fatal Flaws (When Used Alone):**
  - Interactive topology graphs, rack-elevation drag-and-drop canvases, WebGL/SVG/Canvas2D editors, and existing libraries (`reactflow`, `cytoscape`, `echarts`, `d3`) cannot operate through a narrow declarative primitive vocabulary.

### Alternative 4: Deliberate Two-Tier UI Extension Seam (Selected)
Match the isolation runtime strictly to the **Extension Slot's layout physics and expressiveness**:

- **Tier A — Inline Slots (Declarative Remote-UI in 1 Shared Sandboxed Worker per Extension ID):**
  Used for `entity.badge`, `entity.header_action`, `entity.summary_card`, `field.renderer`, `table.column_cell`, and `command.palette_action`. **Cardinality (`VETO-09`):** Exactly **one shared Web Worker instance per installed `extension_id`** (never one Worker per table row!). Calls multiplex by `call_id` with a `16 ms` soft budget and `50 ms` hard timeout; if an extension hangs or trips the circuit breaker, only that extension's slots degrade to a host fallback pill while the table renders normally. Workers emit typed UI primitive descriptors (~15 closed primitives) rendered natively by Marrow's host shell (`textContent`-only).
- **Tier B — Rich App & Canvas Slots (Isolated Sandboxed `<iframe>` Webviews):**
  Used for `entity.tab`, `branch.diff_view`, `topology.canvas`, and `app.full_page`. Extension ships static HTML/JS/CSS assets (built with any React version, bundler, or standard Web APIs) isolated inside a sandboxed `<iframe>` using one of two explicitly documented deployment profiles (`VETO-08`), communicating exclusively through the versioned **`MessageChannel` Host SDK** (`marrow.ui.sdk/v1`).

---

## Trade-off Matrix

| Criterion | Alt 1: Module Federation / ESM Remotes | Alt 2: Iframe-Only Everywhere | Alt 3: Declarative Remote-UI Only | Alt 4: Two-Tier (Shared Worker Primitives + Iframe Webviews) |
| :--- | :--- | :--- | :--- | :--- |
| **React / Bundler Upgrade Survival** | Fails (singleton lock-in / fiber crash) | High (independent bundles) | High (no host React exposed) | **High:** Tier A emits protocol nodes; Tier B bundles own runtime |
| **Ambient Credential & CSS Isolation** | None (full `window`/cookie/CSS bleed) | High (browser origin + frame wall) | High (CSP-locked Worker, no DOM) | **High:** CSP-locked Tier A Worker + distinct eTLD+1 or opaque-origin Tier B |
| **Inline List Performance (50+ rows)** | Fast (shared DOM) | Poor (50+ document contexts, CLS) | Fast (1 Worker per extension, batch) | **Fast:** 1 Worker serves all 50 rows with zero iframe overhead |
| **Interactive Canvas / Rich React Apps** | Native (unsafe) | High (full WebGL/SVG/Canvas/React) | Poor (blocked by primitive ceiling) | **High:** Tier B supports full React/Canvas/WebGL ecosystems |
| **Protocol & Maintainer Complexity** | Low (until upgrade breaks ecosystem) | Moderate (single iframe SDK) | Moderate (primitive schema versioning) | **Moderate-High:** two slot runtimes sharing one Host SDK contract |

---

## Decision & Hard Boundaries

### Deep-Module Boundaries

| Module | Interface Contract | Hidden Implementation | Depth Justification (Deletion Test) |
| :--- | :--- | :--- | :--- |
| `ExtensionSlotHost` | Mount/unmount declared Extension Slots bound to `ActiveBranchContext` | Manifest validator, Worker pool (`1/ext_id`), LRU hot-iframe cap (`3`), error boundary, host-side focus-exit sentinel | Deleting it duplicates sandboxing, branch scoping, and crash recovery across every page view |
| `HostSdkBridge` | Versioned JSON-RPC 2.0 handler over `MessagePort` | Nonce-verified handshake, `expected_context_epoch` validation (`CONTEXT_CHANGED`), downgraded Capability checks, host-chrome mutation confirmation sheet, token-bucket rate limiter | Deleting it lets every UI frame re-implement RPC validation, auth scoping, and flood protection |
| `TokenSyncService` | Push initial CSS custom-property map and live theme delta events | Light/dark/high-contrast derivation, host design token allowlist sanitization | Deleting it forces every UI Extension to hardcode colors or drift visually from host |
| `DeclarativeRenderer` | `render(slotId, primitiveTree, onAction)` | Closed schema validator (~15 primitives), XSS-safe React node mapping (`textContent` only) | Deleting it exposes raw HTML injection into host DOM |

### Strictly IN Core
- Manifest parser & validator for `ui_extensions` slot declarations inside Schema Packs or standalone UI Extension bundles.
- Static asset server enforcing strict CSP headers on **both** Tier A Worker scripts and Tier B Webview assets.
- `HostSdkBridge` enforcing `expected_context_epoch` / `expected_branch_id`, downgraded Capability checking, mandatory host-chrome confirmation before submitting UI-originated `mutation.propose`, rate limiting, and bounded payloads (QT-4).
- `DeclarativeRenderer` (Tier A) and `1`-Worker-per-extension multiplexer.
- `ExtensionSlotHost` sandboxed `<iframe>` container (Tier B) with two deployment profiles, resize bounds, attributed `ui.openHostModal`, and host-rendered WCAG 2.1.2 focus-exit landmark outside the iframe.
- `TokenSyncService` pushing `--marrow-*` CSS custom properties and `color-scheme`.

### Strictly OUT of Core
- Runtime Module Federation, shared host `window.React` exports, or arbitrary JS injection into host document.
- Bundling third-party React visualization libraries inside core's build.
- Storing 2D canvas layout `positions` coordinates inside Marrow's kernel entity schema (layout belongs solely to plugin-local computation or optional plugin cache).
- Plugin marketplace hosting, billing, or runtime remote CDN code fetching.
- Server-side rendering (SSR) of third-party UI Extension code inside the kernel binary.

---

## Exact Contracts, Isolation Controls & Wire Protocol

### 1. Manifest Extension Slot Declaration

```yaml
ui_extensions:
  - id: net.core.rack-elevation
    version: 1.4.0
    sdk_protocol_range: "^1.0"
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
      clipboard_write: false            # explicit opt-in + transient user gesture required
    network_policy:
      connect_allowlist: []             # empty default -> CSP connect-src 'none'

  - id: net.core.drift-pill
    version: 1.4.0
    sdk_protocol_range: "^1.0"
    entrypoint:
      tier: declarative_worker
      script: "ui/drift-pill/worker.js"
      bundle_digest: "sha256:88f10a..."
    slots:
      - slot_id: "entity.badge"
        target_kinds: ["net.core.Endpoint"]
        layout: { max_height_px: 28, max_primitives: 8 }
    requested_capabilities:
      operations: ["read_drift"]
      schema_kinds: ["net.core.Endpoint"]
      planes: ["intended", "observed"]
```

### 2. Tier A Web Worker CSP & Zero-Cookie Isolation (`VETO-08`)

Web Workers spawned from the host origin inherit host credentials **unless restricted by HTTP CSP**. Every Tier A Worker script MUST be served with:
```http
Content-Security-Policy: default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'
X-Content-Type-Options: nosniff
```
- `connect-src 'none'` blocks `fetch()`, `XMLHttpRequest`, and `WebSocket` inside the Worker (so it cannot call host `/api/*` endpoints with session cookies or exfiltrate Entity data).
- Host strips `indexedDB`/`caches` access expectations from the Worker contract and never passes raw session tokens to the Worker; all data arrives strictly over `MessagePort` via `HostSdkBridge`.
- **Cardinality & Limits:** Exactly `1` Worker per installed `extension_id`. Per-call timeout `16 ms` soft / `50 ms` hard termination (on timeout, host terminates & respawns Worker with exponential backoff; max `3` crashes/min disables extension until manual reload). Output capped at `max_primitives` (`<= 64` for cards, `<= 8` for badges).

### 3. Tier B `<iframe>` Deployment Profiles, CSP & Nonce Handshake (`VETO-08`)

Chromium-only `credentialless` is **NOT** relied upon as a primary security boundary (optional defense-in-depth hint only). Marrow defines two explicit cross-browser deployment profiles:

| Profile | Origin & Domain Topology | `sandbox` Attribute | Trade-off |
| :--- | :--- | :--- | :--- |
| **Profile 1: Recommended Production** | **Distinct registrable eTLD+1** domain (e.g., host at `marrow.corp.internal`, extensions at `ext-<digest12>.marrow-sandbox.net`). Host cookies MUST omit `Domain=` so zero cookies leak across subdomains or domains. | `sandbox="allow-scripts allow-forms allow-same-origin"` *(safe ONLY because extension eTLD+1 != host eTLD+1; host DOM, cookies, and storage remain completely unreachable)* | Full ES modules, relative WASM/asset loads, isolated `IndexedDB`/`localStorage`, true cross-origin OOPIF isolation across Chrome/Firefox/Safari. Requires configuring one extra sandbox hostname on the reverse proxy. |
| **Profile 2: Zero-Config Single-IP / Localhost Fallback** | Same hostname (no extra DNS), **no** `allow-same-origin` -> browser assigns opaque `null` origin. Extension assets bundled as single-file HTML/inline JS or `blob:` URLs loaded via `srcdoc`. | `sandbox="allow-scripts allow-forms"` *(NEVER combine `allow-same-origin` with host origin!)* | Zero extra DNS/TLS setup for Day-1 local Docker/binary installs. **Sacrifice:** `localStorage`, `sessionStorage`, `IndexedDB`, Cache API throw `SecurityError`, and relative external script imports fail (must ship single-file bundle). |

- **Mandatory Tier B HTTP Response Headers:**
  ```http
  Content-Security-Policy: default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'none'; frame-ancestors https://marrow.corp.internal; base-uri 'none'; form-action 'none'
  X-Content-Type-Options: nosniff
  Cross-Origin-Resource-Policy: cross-origin
  ```
- **`clipboard-write` Gating:** Disabled by default. Only added when manifest declares `clipboard_write: true` AND granted through `sdk.clipboard.writeText(text)` (which checks `navigator.userActivation.isActive` in host chrome rather than granting unconditional iframe `allow="clipboard-write"`).
- **Nonce-Guarded `MessageChannel` Handshake:** Especially critical in Profile 2 (opaque `null` origin where `targetOrigin` must be `"*"`):
  1. Host generates a CSPRNG 128-bit one-time `handshake_nonce`, embeds it in the iframe URL fragment / `srcdoc` bootstrap config, and listens for `{ type: "marrow:ready", nonce }`.
  2. Host verifies **both** `event.source === iframe.contentWindow` **and** constant-time equality of `event.data.nonce === handshake_nonce`, marks nonce consumed (rejecting replays!), then sends `{ type: "marrow:init", protocol: "1.0", nonce }` with transferred `port2`.
  3. All subsequent RPC traffic flows strictly over `port1`/`port2`.

### 4. Host SDK Wire Protocol (`marrow.ui.sdk/v1`) & `CONTEXT_CHANGED` Guard (`VETO-09`)

```ts
interface HostInitContext {
  protocol_version: "1.0";
  extension_instance_id: string;
  slot_id: string;
  context_epoch: number;             // monotonic per mount/branch switch
  active_branch_context: {
    branch_id: string;               // e.g., "main" or "b/agent-42"
    snapshot_id: string;             // e.g., "main@2" or "b/agent-42@3"
    mode: "read_only" | "branch_write" | "dry_run";
    can_mutate_main: false;
  };
  target_entity?: { entity_id: string; slug: string; schema_kind: string };
  granted_capabilities: string[];    // user_role ∩ active_branch_mode ∩ manifest
  design_tokens: Record<string, string>;
  color_scheme: "light" | "dark";
}
```

**Core Host SDK Methods (Extension -> Host):**

| Method | Branch Scoping & Safety Invariant | Hard Payload / Rate Bound |
| :--- | :--- | :--- |
| `data.queryEntities(params)` | Host scopes strictly to `ActiveBranchContext.snapshot_id` (`context_epoch` mismatch cancels/ignores stale *read* response only). | `limit <= 200` rows/page; cursor pagination; `max_bytes <= 2 MiB` |
| `data.querySubgraph(params)` | Pinned to `ActiveBranchContext.snapshot_id`. Supports progressive viewport chunks (`encoding: "json-v1" \| "columnar-bin-v1"`). | `max_hops <= 4`; `max_nodes <= 5000` **per chunk** (progressive fetches up to session cap `50_000` nodes, setting `truncated: true` above cap) |
| `data.getDrift(params)` | Scoped to `ActiveBranchContext.branch_id` + `snapshot_id`. | `limit <= 200` Drift records/page |
| `mutation.propose(req)` | **MUST carry `{ expected_context_epoch, expected_branch_id, idempotency_key, ops[] }`.** Host **NEVER** rewrites `expected_branch_id`! If epoch/branch mismatches current selection, returns `CONTEXT_CHANGED` immediately. Committed mutation acks are **ALWAYS delivered** tagged with their original `{ context_epoch, branch_id, idempotency_key }` (never silently dropped!). **XSS Defense (`VETO-08`):** Before forwarding to the kernel, host chrome displays a **mandatory native confirmation sheet** showing `extension_id`, target Branch, and exact field diff; untrusted code hijacking `port2` cannot silently submit mutations! | Checked by `OwnershipGate`, Capability token, and Tier 0 constraints; returns canonical RFC-02 error codes |
| `clipboard.writeText(text)` | Requires manifest `clipboard_write: true` + active user gesture. | `<= 64 KiB` plain text |
| `ui.resize(height_px)` | Host clamps to slot `[min_height_px, max_height_px]`. | Debounced `<= 10 req/s` |
| `ui.navigate(route)` | Allowlisted relative Marrow routes (`entity/:id`, `branch/:id`, `drift/:id`). | Rejects `javascript:` / external URLs |
| `ui.openHostModal(desc)` | Opens native host modal rendered with closed Tier A declarative primitives + **mandatory attribution banner** (`"Requested by <extension_id>@<version>"`). No password/secret inputs allowed. | Rate limit: `<= 1` per `2s`, max `1` open modal/extension. Returns `{ outcome: "confirmed" \| "cancelled" \| "dismissed", values?: Record<string, PrimitiveValue> }` |
| `events.subscribe(kind)` | Pushes `context.branchChanged`, `context.themeChanged`, `data.snapshotAdvanced`. | Max `10` active subscriptions/instance |

#### Exact `columnar-bin-v1` Little-Endian Byte Layout (`VETO-09`)
Used as an optional transferable `ArrayBuffer` fast path inside `data.querySubgraph` chunks (`<= 5,000` nodes/chunk; `50,000` total across snapshot-pinned progressive chunks):
- **Header (32 bytes, little-endian, 8-byte aligned):**
  - `[0..4]` magic ASCII `"MBG1"` (`0x3147424d`)
  - `[4..6]` `version: u16` (`1`)
  - `[6..8]` `flags: u16` (bit 0 = `truncated`)
  - `[8..12]` `node_count: u32` (`<= 5000`)
  - `[12..16]` `edge_count: u32` (`<= 20000`)
  - `[16..20]` `string_arena_offset: u32`
  - `[20..24]` `string_arena_len: u32`
  - `[24..32]` `reserved: u64` (`0`)
- **Columns (each padded to 4-byte alignment):**
  - `node_id_str_ref[node_count]`: `(offset: u32, len: u32)` pointing into UTF-8 string arena
  - `node_kind_idx[node_count]`: `u16` index into `kind_table` JSON header metadata
  - `node_drift_flag[node_count]`: `u8` (`0 = clean`, `1 = open drift`)
  - `edge_src_idx[edge_count]`: `u32` (index into `node_*` arrays)
  - `edge_dst_idx[edge_count]`: `u32`
  - `edge_kind_idx[edge_count]`: `u16`
- **No `positions` Field:** Marrow's kernel stores logical topology, NOT 2D canvas coordinates. Plugins compute layout inside the iframe/worker (e.g., ELK/d3-force/dagre) or cache layout hints in their own isolated storage under Profile 1.

### 5. Design-Token Sync Contract

Host pushes `--marrow-*` CSS custom properties (`--marrow-bg-canvas`, `--marrow-bg-surface`, `--marrow-fg-primary`, `--marrow-fg-muted`, `--marrow-border-default`, `--marrow-accent`, `--marrow-status-ok`, `--marrow-status-drift`, `--marrow-status-error`, `--marrow-font-sans`, `--marrow-font-mono`, `--marrow-radius-sm`, `--marrow-radius-md`) plus `color_scheme: "light" | "dark"` during handshake and `events.themeChanged`. `@marrow/ui-sdk` (~4 KiB, zero dependencies) applies them to `:root` inside Tier B frames.

---

## Failure Modes & Mitigations

| Failure Mode | Trigger | Blast Radius | Mitigation |
| :--- | :--- | :--- | :--- |
| **Tier B XSS Hijacking `port2` (`VETO-08`)** | Buggy plugin renders unsanitized SNMP `sysDescr` `<img onerror=...>` | Single plugin DOM | Opaque/distinct-eTLD+1 origin blocks host cookies/API; `connect-src 'none'` blocks exfiltration; **mandatory host-chrome confirmation sheet** on `mutation.propose` blocks silent mutations; `clipboard-write` gated by user gesture. |
| **Branch Switch TOCTOU on Mutation (`VETO-09`)** | User switches `b/agent-42 -> b/maint-9` while `mutation.propose` is in flight | None | Client-asserted `{ expected_context_epoch, expected_branch_id, idempotency_key }` rejects mismatches with `CONTEXT_CHANGED`; committed acks are always delivered with original context metadata. |
| **WCAG 2.1.2 Keyboard Trap (`VETO-09`)** | Hung Tier B iframe swallows `Escape` / `Tab` / `Cmd+K` | Single tab focus | Host renders an external **focus-exit toolbar sentinel / skip-link** outside the iframe document (always reachable via host overlay chord or pointer) plus a `Suspend Frame` control — zero reliance on iframe cooperation. |
| **Tier A Shared Worker Hang** | Buggy `table.column_cell` loops forever | Single extension's column | `50 ms` hard timeout terminates/respawns that extension's sole Worker; other columns and table rows keep rendering normally. |
| **`postMessage` Flooding** | Extension loops 100k RPCs/sec | Host bridge saturation | Token bucket (`60 req/s` sustained, `120` burst, `<= 4` concurrent in-flight); breach terminates Worker / drops `MessagePort` and shows crash card. |
| **Large Topology Canvas Jank** | Rendering 50k nodes via JSON | UI main-thread freeze | Progressive snapshot-pinned chunks (`<= 5000` nodes/chunk, `50k` session cap) using zero-copy `columnar-bin-v1` transferable `ArrayBuffer`. |
| **Modal Phishing Spam** | Malicious extension calls `ui.openHostModal` in a loop | User annoyance / phishing | Rate limit `<= 1` per `2s`, max `1` open modal/extension, mandatory host attribution banner, closed primitive schema (no secret inputs). |

---

## Consequences

### Positive
- Marrow upgrades React major versions, bundlers, or internal CSS without breaking compiled community UI Extensions.
- Both Tier A Workers and Tier B Webviews block cookie theft, ambient host API calls, and CSS bleed across all major browsers.
- `1` shared Worker per extension keeps 50-row tables fast without iframe proliferation.
- Mandatory host-chrome confirmation on `mutation.propose` neutralizes silent XSS-driven branch edits.

### Negative
- Two deployment profiles exist for Tier B: full browser storage APIs require configuring a second eTLD+1 sandbox hostname.
- Host-chrome confirmation sheets add one extra click whenever a UI Extension submits a Mutation Proposal.

### Neutral
- `@marrow/ui-sdk` remains a tiny zero-dependency wrapper around the open JSON-RPC 2.0 `MessageChannel` protocol.

### What This Makes Harder / Slower
1. **Cross-Boundary Latency & Serialization:** Every data read/mutation crosses `MessageChannel` IPC (~0.1–2 ms for JSON; reduced via `columnar-bin-v1` transferable buffers for graphs).
2. **Self-Hosted Multi-Origin Setup:** Profile 1 (recommended for `IndexedDB`/`localStorage`/ES modules/WASM) requires operators to configure a second distinct registrable hostname (eTLD+1) on their reverse proxy; Profile 2 (single-IP fallback) forces plugins to ship single-file bundles and breaks Web Storage APIs.
3. **One Extra Confirmation Click per UI-Initiated Mutation:** Defending against XSS hijacking `port2` prevents instant one-click auto-commit directly from inside a Tier B iframe without passing through the host-chrome diff sheet.
4. **Harder Cross-Frame UX Primitives:** Drag-and-drop from host sidebars into an iframe canvas, shared undo/redo stacks, and overlapping context menus require explicit host-mediated RPC contracts.
5. **No Shared-Extension Row Isolation Inside One Worker:** Because Tier A uses `1` shared Worker per extension ID (for memory efficiency), a crash in row 1's formatter briefly resets row 2..50 badges from that *same* extension until respawn (unrelated extensions remain unaffected).
6. **Memory Footprint for Concurrent Webviews:** Even with an LRU hot-frame cap of `3`, three active React + Canvas Webviews consume ~100–300 MB more browser heap than a single shared React bundle.
