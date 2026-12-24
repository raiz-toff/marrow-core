# ADR-0005: Frontend, React & Web UI Extensibility

## Title: Two-Tier Isolated UI Extension Seam (Shared Extension Worker Slots + Sandboxed Webviews)

## Status: Accepted

## Context & Problem Statement
- `WHEN` a user installs a UI Extension (tabs, topology views, pages, or widgets), `THE SYSTEM SHALL` mount it without rebuilding or forking Marrow's frontend (`FR-19`).
- `WHILE` viewing a non-`main` Branch or dry-run session, `THE SYSTEM SHALL` scope reads to the Active Branch Context.
  Mutation mismatches return `CONTEXT_CHANGED` (`FR-20`).
- `WHEN` Marrow upgrades its host React major version, bundler, or internal CSS pipeline, `THE SYSTEM SHALL` preserve compatibility for existing UI Extensions without plugin recompilation (`FR-21`).
- `THE SYSTEM SHALL` block third-party UI Extensions from reading host cookies, `localStorage`, `sessionStorage`, or `window` globals.
  Extensions MUST NOT issue ambient authenticated `fetch()` calls or inject host CSS (`FR-22`).

## Considered Alternatives
1. **Two-Tier Seam: Shared Declarative Worker (Tier A) + Sandboxed `<iframe>` Webviews (Tier B) Sharing `marrow.ui.sdk/v1` (Selected):** Matches runtime isolation strictly to slot layout physics.
2. **Runtime Module Federation / Dynamic ESM React Remotes:** Near-zero latency, but fails Principle 9 completely (shared singleton `react` major-version breakage, ambient cookie/DOM access, CSS bleed).
3. **Universal Sandboxed `<iframe>` Webviews Everywhere:** Strong isolation, but spawning 50+ browser documents for a 50-row table causes severe memory bloat, CLS jitter, and clipped popovers.
4. **Declarative Host-Rendered UI Primitives Only (Remote-UI / Raycast):** Safe and fast inline, but blocks interactive topology canvases, WebGL/SVG/Canvas2D editors, and React visualization ecosystems (`reactflow`, `cytoscape`, `echarts`).

## Trade-off Matrix

| Alternative | Consistency / Isolation | Query / Render Latency | Schema / Host Upgrade Cost | Operational Complexity |
| :--- | :--- | :--- | :--- | :--- |
| **Two-Tier (Worker + Iframe)** | Hard CSP + origin/frame isolation; host-confirmed mutations | Fast inline (1 Worker/ext); 0.1–2 ms IPC + transferable `typed-arrays-v1` canvas path | **Low (zero React coupling)** | Moderate–High (2 slot runtimes, 1 SDK; optional dual-origin proxy) |
| **Module Federation / ESM** | None (full cookie/CSS/DOM bleed) | Native (unsafe) | **Catastrophic (ecosystem freeze)** | Low initially, breaks every React major |
| **Universal Iframes** | High | Poor on inline lists (50+ docs/table) | Low | Moderate |
| **Declarative Primitives Only** | High | Fast inline; cannot run canvases | Low | Moderate |

## Decision & Hard Boundaries
Adopt the **Two-Tier UI Extension Seam** sharing JSON-RPC 2.0 `marrow.ui.sdk/v1` over `MessageChannel`:
- **Tier A (Inline Slots):** `1` shared Web Worker per `extension_id` with HTTP CSP `default-src 'none'; script-src 'self'; connect-src 'none'; worker-src 'none'`.
  Enforces `16 ms` soft / `50 ms` hard kill and ~15 host-rendered primitives (`textContent`-only).
- **Tier B (Tabs / Canvases / Full Pages):** Sandboxed `<iframe>` Webviews with **two cross-browser profiles** (Chromium-only `credentialless` demoted to non-primary hint):
  - **Profile 1 (Production):** Distinct registrable eTLD+1 sandbox domain (host omits `Domain=` cookies) with `allow-scripts allow-forms allow-same-origin`.
  - **Profile 2 (Zero-Config Single-IP):** Opaque `null` origin with `sandbox="allow-scripts allow-forms"` and host-injected `<meta>` CSP.
    Single-file bundle is default.
    Multi-chunk WASM and fonts use `assets.read(path)` returning `ArrayBuffer` for `WebAssembly.instantiate(buffer)` and `new FontFace(family, buffer)`.
    Never call `fetch(blobUrl)` (blocked by `connect-src 'none'`).
    Reserve `URL.createObjectURL(blob)` strictly for `import(blobUrl)`, `<img src>`, and `new Worker(blobUrl)`. Web Storage throws `SecurityError`.
- **Security & TOCTOU Controls:** Nonce-guarded `MessageChannel` handshake (`event.source` + 128-bit CSPRNG nonce).
  Client-asserted `{ expected_context_epoch, expected_branch_id, idempotency_key }` returns `CONTEXT_CHANGED` on mismatch without rewriting Branches.
  Host-chrome diff confirmation sheet on `mutation.propose` blocks silent XSS over `port2`.
  Enforces user-gesture `clipboard.writeText`, rate-limited `ui.openHostModal`, and WCAG 2.1.2 focus-exit sentinel.
- **Canvas Transfer Path (v1):** `encoding: "json-v1"` (default) + optional zero-copy transferable JS TypedArrays (`typed-arrays-v1`, `<= 5,000` nodes/chunk, `50,000` cap, zero kernel `positions`). Custom `"MBG1"` (`columnar-bin-v1`) binary framing deferred to Wave 3 (`DEFER-01`).

- **Strictly IN Core:** Extension manifest validator, strict CSP asset server, `ExtensionSlotHost` (Worker pool + LRU hot-iframe cap `3`), `HostSdkBridge`, `DeclarativeRenderer`, `TokenSyncService` (`--marrow-*`).
- **Strictly OUT of Core:** Module Federation, `window.React` exports, and third-party visualization libraries.
  Also excluded: 2D canvas `positions` in core entities, extension SSR, and marketplace hosting.

## Consequences
- **Positive:** Survives React/bundler major upgrades and eliminates cookie theft and CSS bleed across browsers.
  Keeps 50-row tables fast while enabling full React/WebGL canvases.
- **Negative:** Profile 1 requires an extra eTLD+1 sandbox hostname on reverse proxies; host-chrome mutation sheet adds one confirmation click.
- **Neutral:** `@marrow/ui-sdk` (~4 KiB) wraps the open `MessageChannel` protocol with zero dependencies.

### What This Makes Harder / Slower
- Cross-boundary `MessageChannel` IPC adds ~0.1–2 ms per JSON call (mitigated via transferable `typed-arrays-v1` buffers for canvases).
- Self-hosted single-IP installs (Profile 2) lose `localStorage`/`IndexedDB` inside plugins and require single-file extension bundles.
- One shared Worker per Tier A extension means a crash in row 1 briefly resets rows 2..50 of that *same* extension until respawn.
- Three concurrent hot Tier B React + Canvas Webviews consume ~100–300 MB extra browser heap (`RES-06`).
- Cross-frame drag-and-drop, shared undo/redo, and floating menus require explicit host-mediated RPC contracts.
