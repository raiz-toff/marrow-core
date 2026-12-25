import axe from "axe-core";
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";
import {
  clearBearerToken,
  normalizeBootstrapPayload,
  setBearerToken,
} from "../src/api/client";
import { resetThemeOverride } from "../src/api/themeGuard";
import type {
  BootstrapPlugin,
  BranchRecord,
  EntityRecord,
  KindDescriptor,
  UIBootstrapPayload,
} from "../src/api/types";
import {
  TokenSyncService,
  resetIframeLruForTesting,
  resetSharedWorkersForTesting,
} from "../src/extensions";
import { AppShell } from "../src/shell/AppShell";
import { BranchDiffView } from "../src/views/BranchDiffView";
import { EntityDetailView } from "../src/views/EntityDetailView";
import { ListView } from "../src/views/ListView";
import { RelationInspectorView } from "../src/views/RelationInspectorView";

interface NodeFs {
  readFileSync(filePath: string, encoding: "utf8"): string;
}

const NODE_FS_MODULE = "node:fs";

function resolveFromTests(relativePath: string): string {
  return decodeURIComponent(new URL(relativePath, import.meta.url).pathname);
}

type RgbTuple = readonly [number, number, number, number];

function parseComputedColor(raw: string): RgbTuple | null {
  const normalized = raw.trim().toLowerCase();
  if (!normalized || normalized === "transparent") {
    return [0, 0, 0, 0];
  }
  const rgbMatch =
    /^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)(?:\s*,\s*([0-9.]+))?\s*\)$/.exec(
      normalized,
    );
  if (rgbMatch) {
    return [
      Number(rgbMatch[1]),
      Number(rgbMatch[2]),
      Number(rgbMatch[3]),
      rgbMatch[4] !== undefined ? Number(rgbMatch[4]) : 1,
    ];
  }
  const hexMatch = /^#([0-9a-f]{6})$/i.exec(normalized);
  if (hexMatch && hexMatch[1]) {
    const num = parseInt(hexMatch[1], 16);
    return [(num >> 16) & 255, (num >> 8) & 255, num & 255, 1];
  }
  return null;
}

function relativeLuminance([r, g, b]: RgbTuple): number {
  const toLinear = (channel: number): number => {
    const c = channel / 255;
    return c <= 0.04045 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * toLinear(r) + 0.7152 * toLinear(g) + 0.0722 * toLinear(b);
}

function contrastRatio(fg: RgbTuple, bg: RgbTuple): number {
  const l1 = relativeLuminance(fg);
  const l2 = relativeLuminance(bg);
  const bright = Math.max(l1, l2);
  const dark = Math.min(l1, l2);
  return (bright + 0.05) / (dark + 0.05);
}

function resolveEffectiveBackground(el: Element): RgbTuple {
  let current: Element | null = el;
  while (current) {
    const parsed = parseComputedColor(
      window.getComputedStyle(current).backgroundColor,
    );
    if (parsed && parsed[3] > 0) {
      return parsed;
    }
    current = current.parentElement;
  }
  const bodyBg = parseComputedColor(
    window.getComputedStyle(document.body).backgroundColor,
  );
  return bodyBg && bodyBg[3] > 0 ? bodyBg : [255, 255, 255, 1];
}

function assertRenderedContrast(container: HTMLElement, theme: string): void {
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT);
  let checkedCount = 0;
  let current = walker.nextNode();
  while (current) {
    const text = current.nodeValue?.trim() ?? "";
    const parent = current.parentElement;
    if (text.length > 0 && parent && !parent.closest(".marrow-sr-only")) {
      const fg = parseComputedColor(window.getComputedStyle(parent).color);
      const bg = resolveEffectiveBackground(parent);
      expect(
        fg,
        `Unparseable foreground on <${parent.tagName}>`,
      ).not.toBeNull();
      if (fg) {
        const ratio = contrastRatio(fg, bg);
        expect(
          ratio,
          `WCAG AA contrast failure (${ratio.toFixed(2)}:1 < 4.5:1) in ${theme} theme for "${text}" on <${parent.tagName.toLowerCase()} class="${parent.className}">`,
        ).toBeGreaterThanOrEqual(4.5);
        checkedCount += 1;
      }
    }
    current = walker.nextNode();
  }
  expect(checkedCount).toBeGreaterThan(15);
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

async function flushAsync(turns = 6): Promise<void> {
  for (let i = 0; i < turns; i += 1) {
    await act(async () => {
      await new Promise<void>((resolve) => {
        setTimeout(resolve, 0);
      });
    });
  }
}

interface CapturedSlotRenderCall {
  slotId: string;
  payload: unknown;
  targetEntity: unknown;
}

class MockDeclarativeWorker {
  public static instances: MockDeclarativeWorker[] = [];
  public static capturedSlotRenders: CapturedSlotRenderCall[] = [];
  public readonly entryUrl: string;
  public terminated = false;
  private port: MessagePort | null = null;

  public constructor(entryUrl: string | URL) {
    this.entryUrl = String(entryUrl);
    MockDeclarativeWorker.instances.push(this);
  }

  public addEventListener(): void {
    // No-op in mock worker.
  }

  public removeEventListener(): void {
    // No-op in mock worker.
  }

  public postMessage(message: unknown, transfer?: Transferable[]): void {
    if (this.terminated) {
      return;
    }
    const maybePort = transfer?.[0];
    if (maybePort instanceof MessagePort) {
      this.port = maybePort;
      this.port.onmessage = (event: MessageEvent<unknown>) => {
        if (this.terminated || !this.port) {
          return;
        }
        const data = event.data as Record<string, unknown> | null;
        if (
          data &&
          data.jsonrpc === "2.0" &&
          data.method === "slot.render" &&
          data.id !== undefined
        ) {
          const params = (data.params ?? {}) as Record<string, unknown>;
          const slotId = String(params.slot_id ?? "");
          const payload = (params.payload ?? {}) as Record<string, unknown>;
          MockDeclarativeWorker.capturedSlotRenders.push({
            slotId,
            payload: params.payload,
            targetEntity: params.target_entity,
          });

          if (slotId === "entity.badge") {
            this.port.postMessage({
              jsonrpc: "2.0",
              id: data.id,
              result: {
                kind: "badge",
                label: "TierA Badge",
                tone: "ok",
              },
            });
            return;
          }

          if (slotId === "entity.header_action") {
            this.port.postMessage({
              jsonrpc: "2.0",
              id: data.id,
              result: {
                kind: "badge",
                label: "TierA Action",
                tone: "accent",
              },
            });
            return;
          }

          if (slotId === "entity.summary_card") {
            this.port.postMessage({
              jsonrpc: "2.0",
              id: data.id,
              result: {
                kind: "stack",
                gap: "xs",
                children: [
                  {
                    kind: "text",
                    text: "TierA Summary Card Active",
                    strong: true,
                  },
                ],
              },
            });
            return;
          }

          const fieldLabel = String(
            payload.field_name ?? payload.column ?? "cell",
          );
          const fieldVal = String(payload.value ?? "");
          this.port.postMessage({
            jsonrpc: "2.0",
            id: data.id,
            result: {
              kind: "mono",
              text: `ext:${fieldLabel}=${fieldVal}`,
            },
          });
        }
      };
      this.port.start?.();
    }
    void message;
  }

  public terminate(): void {
    this.terminated = true;
    try {
      this.port?.close();
    } catch {
      // Ignore port close errors.
    }
    this.port = null;
  }
}

function completeIframeHandshake(iframe: HTMLIFrameElement): {
  port2: MessagePort;
  initMessage: Record<string, unknown>;
  receivedOnPort2: Array<Record<string, unknown>>;
} {
  const src = iframe.getAttribute("src") ?? "";
  const hashIdx = src.indexOf("#nonce=");
  expect(hashIdx).toBeGreaterThanOrEqual(0);
  const nonce = src.slice(hashIdx + "#nonce=".length);
  expect(nonce.length).toBeGreaterThan(0);

  const win = iframe.contentWindow;
  expect(win).not.toBeNull();

  let capturedPort2: MessagePort | null = null;
  let capturedInit: Record<string, unknown> | null = null;
  const receivedOnPort2: Array<Record<string, unknown>> = [];

  const spy = vi
    .spyOn(win!, "postMessage")
    .mockImplementation(
      (
        msg: unknown,
        _targetOrigin: unknown,
        transfer?: Transferable[],
      ): void => {
        const rec = msg as Record<string, unknown>;
        if (rec && rec.type === "marrow:init") {
          capturedInit = rec;
          const candidatePort = transfer?.[0];
          if (candidatePort instanceof MessagePort) {
            capturedPort2 = candidatePort;
            capturedPort2.addEventListener(
              "message",
              (ev: MessageEvent<unknown>) => {
                if (ev.data && typeof ev.data === "object") {
                  receivedOnPort2.push(ev.data as Record<string, unknown>);
                }
              },
            );
            capturedPort2.start();
          }
        }
      },
    );

  const readyEvent = new MessageEvent("message", {
    data: { type: "marrow:ready", nonce },
    origin: "null",
    source: win,
  });
  act(() => {
    window.dispatchEvent(readyEvent);
  });
  spy.mockRestore();

  expect(capturedPort2).not.toBeNull();
  expect(capturedInit).not.toBeNull();
  return {
    port2: capturedPort2!,
    initMessage: capturedInit!,
    receivedOnPort2,
  };
}

const MAIN_BRANCH: BranchRecord = {
  branch_id: 0,
  name: "main",
  parent_branch_id: null,
  base_snapshot_seq: 0,
  head_snapshot_seq: 12,
  last_snapshot_seq: 12,
  last_intended_seq: 12,
  last_observed_seq: 12,
  pinned_schema_bundle_id: "bndl_core_v1",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "0@12",
};

const WORK_BRANCH_42: BranchRecord = {
  branch_id: 42,
  name: "chg-rack-elev",
  parent_branch_id: 0,
  base_snapshot_seq: 12,
  head_snapshot_seq: 15,
  last_snapshot_seq: 15,
  last_intended_seq: 15,
  last_observed_seq: 15,
  pinned_schema_bundle_id: "bndl_core_v1",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "42@15",
};

const WORK_BRANCH_99: BranchRecord = {
  branch_id: 99,
  name: "chg-other-work",
  parent_branch_id: 0,
  base_snapshot_seq: 12,
  head_snapshot_seq: 16,
  last_snapshot_seq: 16,
  last_intended_seq: 16,
  last_observed_seq: 16,
  pinned_schema_bundle_id: "bndl_core_v1",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "99@16",
};

const RACK_BGP_KIND: KindDescriptor = {
  kind_id: "net.core.BgpRackPeer",
  pack_id: "net.core",
  name: "BgpRackPeer",
  storage_epoch: 1,
  fields: [
    { name: "slug", type: "string", plane: "paired", required: true },
    {
      name: "remote_asn",
      type: "int",
      plane: "paired",
      required: true,
      field_owner: "ext_netbox_sync",
    },
    {
      name: "md5_key",
      type: "secret_ref",
      plane: "intended",
      required: true,
    },
  ],
  ui_hints: {
    display_field: "slug",
    list_columns: ["slug", "remote_asn", "md5_key"],
  },
};

const SAMPLE_PEER_ENTITY: EntityRecord = {
  branch_id: 42,
  snapshot_id: "42@15",
  kind_id: "net.core.BgpRackPeer",
  entity_id: "01940b12-0000-7000-8000-000000000101",
  intended: {
    slug: "leaf01-peer",
    remote_asn: 65101,
    md5_key: "vault://kv/prod/bgp/leaf01-peer#key1",
  },
  observed: {
    slug: "leaf01-peer",
    remote_asn: 65101,
  },
  untrusted_observed: true,
  untrusted_redacted: false,
  managed_fields: {
    remote_asn: "ext_netbox_sync",
  },
};

const TIER_A_CELL_PLUGIN: BootstrapPlugin = {
  id: "net.core.bgp-formatter",
  version: "1.2.0",
  sdk_protocol_range: "^1.0",
  tier: "declarative_worker",
  profile: "worker",
  source: "workspace",
  base_url: "/ext/worker/net-core-bgp-formatter/",
  entry_url: "/ext/worker/net-core-bgp-formatter/worker.js",
  index: "worker.js",
  bundle_digest:
    "sha256:1111111111111111111111111111111111111111111111111111111111111111",
  slots: [
    {
      slot_id: "table.column_cell",
      target_kinds: ["net.core.BgpRackPeer"],
      label: "BGP Cell Formatter",
    },
    {
      slot_id: "field.renderer",
      target_kinds: ["net.core.BgpRackPeer"],
      label: "BGP Field Formatter",
    },
    {
      slot_id: "entity.badge",
      target_kinds: ["net.core.BgpRackPeer"],
      label: "BGP Session Badge",
    },
    {
      slot_id: "entity.header_action",
      target_kinds: ["net.core.BgpRackPeer"],
      label: "BGP Header Action",
    },
    {
      slot_id: "entity.summary_card",
      target_kinds: ["net.core.BgpRackPeer"],
      label: "BGP Summary",
    },
    {
      slot_id: "command.palette_action",
      label: "Inspect BGP Diagnostics",
    },
  ],
  clipboard_write: false,
  connect_allowlist: [],
  granted_capabilities: ["read_entities", "read_drift"],
};

const TIER_B_RACK_PLUGIN: BootstrapPlugin = {
  id: "net.core.rack-elevation",
  version: "1.4.0",
  sdk_protocol_range: "^1.0",
  tier: "webview_iframe",
  profile: "profile2",
  source: "workspace",
  base_url: "/ext/webview/net-core-rack-elevation/",
  entry_url: "/ext/webview/net-core-rack-elevation/index.html",
  index: "index.html",
  bundle_digest:
    "sha256:2222222222222222222222222222222222222222222222222222222222222222",
  slots: [
    {
      slot_id: "entity.tab",
      target_kinds: ["net.core.BgpRackPeer"],
      label: "Rack Elevation",
      layout: { min_height_px: 360, max_height_px: 900, resizable: true },
    },
    {
      slot_id: "branch.diff_view",
      label: "Visual Rack Diff",
      layout: { min_height_px: 320, max_height_px: 800, resizable: true },
    },
    {
      slot_id: "topology.canvas",
      target_kinds: ["net.core.BgpRackPeer"],
      label: "Topology Canvas",
      layout: { min_height_px: 360, max_height_px: 960, resizable: true },
    },
    {
      slot_id: "app.full_page",
      label: "Rack Capacity Planner",
      layout: { min_height_px: 400, max_height_px: 1200, resizable: true },
    },
  ],
  clipboard_write: false,
  connect_allowlist: [],
  requested_capabilities: {
    operations: [
      "read_entities",
      "read_relations",
      "read_drift",
      "propose_mutation",
    ],
    schema_kinds: ["net.core.BgpRackPeer"],
    planes: ["intended", "observed"],
    clipboard_write: false,
  },
  granted_capabilities: [
    "read_entities",
    "read_relations",
    "read_drift",
    "propose_mutation",
  ],
  asset_digests: {
    "index.html":
      "sha256:2222222222222222222222222222222222222222222222222222222222222222",
  },
};

let originalWorker: unknown;

beforeAll(async () => {
  (
    globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;

  originalWorker = (globalThis as Record<string, unknown>).Worker;

  HTMLCanvasElement.prototype.getContext = (function (
    this: HTMLCanvasElement,
  ) {
    const canvas = this;
    return {
      canvas,
      fillStyle: "#000000",
      font: "",
      clearRect: () => undefined,
      fillRect: () => undefined,
      fillText: () => undefined,
      measureText: (txt: string) => ({ width: txt.length * 8 }),
      getImageData: (_x: number, _y: number, w: number, h: number) => ({
        data: new Uint8ClampedArray(w * h * 4),
        width: w,
        height: h,
      }),
    };
  }) as unknown as typeof HTMLCanvasElement.prototype.getContext;

  const fs = (await import(NODE_FS_MODULE)) as unknown as NodeFs;
  const stylePaths = [
    "../src/styles/tokens.css",
    "../src/styles/primitives.css",
    "../src/styles/shell.css",
    "../src/styles/views.css",
    "../src/styles/extensions.css",
  ];
  const combinedCss = stylePaths
    .map((rel) => fs.readFileSync(resolveFromTests(rel), "utf8"))
    .join("\n");
  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-ext-integration-styles", "true");
  styleEl.textContent = combinedCss;
  document.head.appendChild(styleEl);
});

describe("Slice 5C Host Shell & Views UI Extension Integration", () => {
  let hostEl: HTMLDivElement | null = null;
  let root: Root | null = null;

  beforeEach(() => {
    clearBearerToken();
    resetThemeOverride();
    resetSharedWorkersForTesting();
    resetIframeLruForTesting();
    MockDeclarativeWorker.instances = [];
    MockDeclarativeWorker.capturedSlotRenders = [];
    (globalThis as Record<string, unknown>).Worker = MockDeclarativeWorker;

    document.documentElement.dataset.theme = "light";
    document.documentElement.dataset.density = "default";

    hostEl = document.createElement("div");
    document.body.appendChild(hostEl);
    root = createRoot(hostEl);
  });

  afterEach(async () => {
    if (root) {
      await act(async () => {
        root?.unmount();
      });
      root = null;
    }
    if (hostEl && hostEl.parentNode) {
      hostEl.parentNode.removeChild(hostEl);
    }
    hostEl = null;
    resetSharedWorkersForTesting();
    resetIframeLruForTesting();
    clearBearerToken();
    resetThemeOverride();
    (globalThis as Record<string, unknown>).Worker = originalWorker;
    vi.restoreAllMocks();
  });

  it("normalizes slots[].layout, requested_capabilities, granted_capabilities, and asset_digests in normalizeBootstrapPayload", () => {
    const normalized = normalizeBootstrapPayload({
      layers: ["workspace", "embedded"],
      theme: { color_scheme: "dark", density: "compact", tokens: {} },
      views: {
        kinds: {
          "net.core.BgpRackPeer": {
            default_plugin: "net.core.rack-elevation",
          },
        },
      },
      plugins: [
        {
          ID: "net.core.rack-elevation",
          Version: "1.4.0",
          SDKProtocolRange: "^1.0",
          Tier: "webview_iframe",
          Profile: "profile2",
          Source: "workspace",
          BaseURL: "/ext/webview/rack/",
          EntryURL: "/ext/webview/rack/index.html",
          Index: "index.html",
          BundleDigest: "sha256:abcd",
          ClipboardWrite: false,
          ConnectAllowlist: [],
          Slots: [
            {
              SlotID: "entity.tab",
              TargetKinds: ["net.core.BgpRackPeer"],
              Label: "Rack Elevation",
              Layout: {
                MinHeightPX: 360,
                MaxHeightPX: 1200,
                Resizable: true,
              },
            },
          ],
          RequestedCapabilities: {
            Operations: ["read_entities", "propose_mutation"],
            SchemaKinds: ["net.core.BgpRackPeer"],
            Planes: ["intended", "observed"],
            ClipboardWrite: false,
          },
          GrantedCapabilities: ["read_entities"],
          AssetDigests: {
            "index.html":
              "sha256:2222222222222222222222222222222222222222222222222222222222222222",
          },
        },
        {
          id: "net.core.legacy-minimal",
          version: "1.0.0",
          sdk_protocol_range: "^1.0",
          tier: "declarative_worker",
          profile: "worker",
          source: "embedded",
          base_url: "/ext/worker/min/",
          entry_url: "/ext/worker/min/index.js",
          index: "index.js",
          bundle_digest: "sha256:0000",
          slots: [{ slot_id: "entity.badge" }],
          clipboard_write: false,
          connect_allowlist: [],
        },
      ],
      packs: [],
      disabled: [],
    });

    expect(normalized.plugins).toHaveLength(2);
    expect(normalized.plugins[0]?.slots[0]?.layout).toEqual({
      min_height_px: 360,
      max_height_px: 1200,
      resizable: true,
    });
    expect(normalized.plugins[0]?.requested_capabilities).toEqual({
      operations: ["read_entities", "propose_mutation"],
      schema_kinds: ["net.core.BgpRackPeer"],
      planes: ["intended", "observed"],
      clipboard_write: false,
    });
    expect(normalized.plugins[0]?.granted_capabilities).toEqual([
      "read_entities",
    ]);
    expect(normalized.plugins[0]?.asset_digests).toEqual({
      "index.html":
        "sha256:2222222222222222222222222222222222222222222222222222222222222222",
    });

    // Omitted Slice 5C fields stay backward-compatible undefined.
    expect(normalized.plugins[1]?.slots[0]?.layout).toBeUndefined();
    expect(normalized.plugins[1]?.requested_capabilities).toBeUndefined();
    expect(normalized.plugins[1]?.granted_capabilities).toBeUndefined();
    expect(normalized.plugins[1]?.asset_digests).toBeUndefined();
  });

  it("pre-selects views.yaml default_plugin on entity.tab and topology.canvas while keeping host tabs visible and clickable", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/neighborhood")) {
        return jsonResponse({
          branch_id: 42,
          root_kind: "net.core.BgpRackPeer",
          root_id: SAMPLE_PEER_ENTITY.entity_id,
          entities: [SAMPLE_PEER_ENTITY],
          relations: [],
          truncated: false,
          frontier_truncated_ids: [],
        });
      }
      if (url.includes("/diff")) {
        return jsonResponse({
          source_branch_id: 42,
          target_branch_id: 0,
          base_snapshot_seq: 12,
          source_snapshot_id: "42@15",
          target_snapshot_id: "0@12",
          mutations: [],
        });
      }
      if (url.includes("/validate-merge")) {
        return jsonResponse({
          mergeable: true,
          status: "clean",
          conflicts: [],
        });
      }
      if (url.includes("/proposal")) {
        return jsonResponse({}, 404);
      }
      return jsonResponse({ items: [] });
    });

    const tokenSync = new TokenSyncService({
      color_scheme: "light",
      density: "default",
    });

    await act(async () => {
      root?.render(
        <EntityDetailView
          branch={WORK_BRANCH_42}
          entity={SAMPLE_PEER_ENTITY}
          kind={RACK_BGP_KIND}
          allKinds={[RACK_BGP_KIND]}
          viewOverride={{ default_plugin: "net.core.rack-elevation" }}
          driftItems={[]}
          onBackToList={() => undefined}
          onEditEntity={() => undefined}
          onEditSidecarAspect={() => undefined}
          onAdoptDrift={() => undefined}
          onOpenRelations={() => undefined}
          onError={() => undefined}
          refreshTick={0}
          plugins={[TIER_B_RACK_PLUGIN]}
          contextEpoch={1}
          tokenSync={tokenSync}
          principalCanWrite
        />,
      );
    });
    await flushAsync(4);

    const tabs = Array.from(
      hostEl!.querySelectorAll<HTMLButtonElement>('[role="tab"]'),
    );
    expect(tabs).toHaveLength(2);
    const hostTab = tabs.find((btn) =>
      btn.textContent?.includes("Dual-Plane Detail"),
    );
    const rackTab = tabs.find((btn) =>
      btn.textContent?.includes("Rack Elevation"),
    );
    expect(hostTab).toBeDefined();
    expect(rackTab).toBeDefined();

    // default_plugin is pre-selected initially, while Dual-Plane Detail stays visible.
    expect(rackTab?.getAttribute("aria-selected")).toBe("true");
    expect(hostTab?.getAttribute("aria-selected")).toBe("false");

    const iframe = hostEl!.querySelector<HTMLIFrameElement>("iframe");
    expect(iframe).not.toBeNull();
    expect(iframe?.getAttribute("sandbox")).toBe("allow-scripts");
    expect(iframe?.getAttribute("sandbox")).not.toContain("allow-same-origin");
    expect(iframe?.getAttribute("sandbox")).not.toContain("allow-forms");
    expect(iframe?.getAttribute("referrerpolicy")).toBe("no-referrer");

    // Clicking Dual-Plane Detail switches freely back to the host dual-plane view.
    await act(async () => {
      hostTab?.click();
    });
    expect(hostTab?.getAttribute("aria-selected")).toBe("true");
    expect(rackTab?.getAttribute("aria-selected")).toBe("false");
    expect(hostEl!.querySelector('[aria-label="Intended Plane"]')).not.toBeNull();
    expect(hostEl!.querySelector('[aria-label="Observed Plane"]')).not.toBeNull();

    // Also verify additive sibling tabs in BranchDiffView and RelationInspectorView.
    await act(async () => {
      root?.render(
        <div>
          <BranchDiffView
            branch={WORK_BRANCH_42}
            branches={[MAIN_BRANCH, WORK_BRANCH_42]}
            onSelectBranch={() => undefined}
            onOpenProvenance={() => undefined}
            onMutated={() => undefined}
            onError={() => undefined}
            refreshTick={0}
            plugins={[TIER_B_RACK_PLUGIN]}
            contextEpoch={1}
            tokenSync={tokenSync}
            principalCanWrite
          />
          <RelationInspectorView
            branch={WORK_BRANCH_42}
            rootKindId="net.core.BgpRackPeer"
            rootEntityId={SAMPLE_PEER_ENTITY.entity_id}
            viewOverride={{ default_plugin: "net.core.rack-elevation" }}
            onSelectEntity={() => undefined}
            onBack={() => undefined}
            onError={() => undefined}
            refreshTick={0}
            plugins={[TIER_B_RACK_PLUGIN]}
            contextEpoch={1}
            tokenSync={tokenSync}
            principalCanWrite
          />
        </div>,
      );
    });
    await flushAsync(4);

    const allTabButtons = Array.from(
      hostEl!.querySelectorAll<HTMLButtonElement>('[role="tab"]'),
    );
    const branchHostTab = allTabButtons.find(
      (b) => b.textContent?.trim() === "Branch Diff",
    );
    const branchExtTab = allTabButtons.find((b) =>
      b.textContent?.includes("Visual Rack Diff"),
    );
    const relHostTab = allTabButtons.find(
      (b) => b.textContent?.trim() === "Relation Inspector",
    );
    const relExtTab = allTabButtons.find((b) =>
      b.textContent?.includes("Topology Canvas"),
    );
    expect(branchHostTab?.getAttribute("aria-selected")).toBe("true");
    expect(branchExtTab?.getAttribute("aria-selected")).toBe("false");
    expect(relHostTab?.getAttribute("aria-selected")).toBe("false");
    expect(relExtTab?.getAttribute("aria-selected")).toBe("true");
  });

  it("never sends or overrides SecretPill secret_ref fields in ListView table.column_cell or EntityDetailView field.renderer", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.includes("/entities")) {
        return jsonResponse({
          snapshot_id: "42@15",
          snapshot_seq: 15,
          items: [SAMPLE_PEER_ENTITY],
          next_cursor: null,
          truncated: false,
          scanned_rows: 1,
        });
      }
      return jsonResponse({ items: [] });
    });

    setBearerToken("v4.public.test_secret_guard_tok");
    const tokenSync = new TokenSyncService({
      color_scheme: "light",
      density: "default",
    });

    await act(async () => {
      root?.render(
        <div>
          <ListView
            branch={WORK_BRANCH_42}
            kind={RACK_BGP_KIND}
            fallbackKind={null}
            driftItems={[]}
            selectedRowIndex={0}
            onSelectRowIndex={() => undefined}
            onInspectEntity={() => undefined}
            onCreateEntity={() => undefined}
            onError={() => undefined}
            refreshTick={0}
            plugins={[TIER_A_CELL_PLUGIN]}
            contextEpoch={1}
            tokenSync={tokenSync}
            principalCanWrite
          />
          <EntityDetailView
            branch={WORK_BRANCH_42}
            entity={SAMPLE_PEER_ENTITY}
            kind={RACK_BGP_KIND}
            allKinds={[RACK_BGP_KIND]}
            driftItems={[]}
            onBackToList={() => undefined}
            onEditEntity={() => undefined}
            onEditSidecarAspect={() => undefined}
            onAdoptDrift={() => undefined}
            onOpenRelations={() => undefined}
            onError={() => undefined}
            refreshTick={0}
            plugins={[TIER_A_CELL_PLUGIN]}
            contextEpoch={1}
            tokenSync={tokenSync}
            principalCanWrite
          />
        </div>,
      );
    });
    await flushAsync(8);

    // 1 shared Worker instance for net.core.bgp-formatter across all mounted cells & slots.
    expect(MockDeclarativeWorker.instances).toHaveLength(1);
    expect(MockDeclarativeWorker.capturedSlotRenders.length).toBeGreaterThan(0);

    // Non-secret fields ARE rendered by Tier A slots, and OwnerLock stays visible.
    expect(hostEl!.textContent).toContain("ext:slug=leaf01-peer");
    expect(hostEl!.textContent).toContain("ext:remote_asn=65101");
    expect(hostEl!.textContent).toContain("TierA Badge");
    expect(hostEl!.textContent).toContain("TierA Action");
    expect(hostEl!.textContent).toContain("TierA Summary Card Active");
    expect(hostEl!.textContent).toContain("Owner: ext_netbox_sync");

    // Host SecretPill stays mounted in BOTH ListView and EntityDetailView.
    const secretPills = hostEl!.querySelectorAll(".marrow-secret-pill");
    expect(secretPills.length).toBeGreaterThanOrEqual(2);

    // Zero secret_ref field names or secret URIs were ever sent to any Tier A slot.render request!
    for (const captured of MockDeclarativeWorker.capturedSlotRenders) {
      const serialized = JSON.stringify(captured);
      expect(serialized).not.toContain("md5_key");
      expect(serialized).not.toContain("vault://");
      expect(serialized).not.toContain("key1");
    }
  });

  it("opens host-owned MutationProposalSheet inside AppShell, locks on mid-modal activeBranch switch with CONTEXT_CHANGED, and pushes live theme.sync", async () => {
    setBearerToken("v4.public.appshell_integration_tok");

    let currentBootstrapTheme: UIBootstrapPayload["theme"] = {
      color_scheme: "light",
      density: "default",
      tokens: {
        "--marrow-accent": "#1d4ed8",
      },
    };
    let commitCallCount = 0;

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = (init?.method ?? "GET").toUpperCase();

      if (url.endsWith("/v1/ui/bootstrap")) {
        const boot: UIBootstrapPayload = {
          layers: ["workspace", "embedded"],
          theme: currentBootstrapTheme,
          views: {
            kinds: {
              "net.core.BgpRackPeer": {
                default_plugin: "net.core.rack-elevation",
              },
            },
          },
          plugins: [TIER_A_CELL_PLUGIN, TIER_B_RACK_PLUGIN],
          packs: [{ id: "net.core", version: "1.0.0", source: "workspace" }],
          disabled: [],
          principal: {
            principal_id: "usr_netops",
            principal_type: "human",
            can_revert_force: false,
          },
          kinds: [RACK_BGP_KIND],
          relations: [],
        };
        return jsonResponse(boot);
      }

      if (url.endsWith("/v1/branches")) {
        return jsonResponse({
          branches: [MAIN_BRANCH, WORK_BRANCH_42, WORK_BRANCH_99],
        });
      }

      if (url.endsWith("/v1/kinds")) {
        return jsonResponse({
          kinds: [
            {
              kind_id: "net.core.BgpRackPeer",
              pack_id: "net.core",
              kind_name: "BgpRackPeer",
              schema_bundle_id: "bndl_core_v1",
              storage_epoch: 1,
              spec_table: "m_bgp_rack_peer_spec",
              obs_table: "m_bgp_rack_peer_obs",
              spec_columns: ["slug", "remote_asn", "md5_key"],
              obs_columns: ["slug", "remote_asn"],
            },
          ],
        });
      }

      if (url.includes("/drift")) {
        return jsonResponse({
          branch_id: 42,
          items: [],
          truncated: false,
        });
      }

      if (method === "POST" && url.includes("/mutations")) {
        commitCallCount += 1;
        return jsonResponse({
          branch_id: 42,
          snapshot_seq: 16,
          snapshot_id: "42@16",
          provenance_id: "prv_01",
        });
      }

      if (url.includes(`/${SAMPLE_PEER_ENTITY.entity_id}`)) {
        return jsonResponse(SAMPLE_PEER_ENTITY);
      }

      if (url.includes("/entities")) {
        return jsonResponse({
          snapshot_id: "42@15",
          snapshot_seq: 15,
          items: [SAMPLE_PEER_ENTITY],
          next_cursor: null,
          truncated: false,
          scanned_rows: 1,
        });
      }

      return jsonResponse({});
    });

    await act(async () => {
      root?.render(<AppShell />);
    });
    await flushAsync(8);

    // Left rail exposes Extensions section for app.full_page Tier B plugin.
    expect(hostEl!.textContent).toContain("Extensions");
    expect(hostEl!.textContent).toContain("Rack Capacity Planner");

    // CommandBar lists app.full_page and command.palette_action under Navigation with Extension meta.
    const openCmdBtn = hostEl!.querySelector<HTMLButtonElement>(
      'button[aria-label="Open Command Bar"]',
    );
    expect(openCmdBtn).not.toBeNull();
    await act(async () => {
      openCmdBtn?.click();
    });
    expect(document.body.textContent).toContain(
      "Extension · net.core.rack-elevation",
    );
    expect(document.body.textContent).toContain(
      "Extension · net.core.bgp-formatter",
    );
    await act(async () => {
      window.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
      );
    });

    // Switch host BranchSwitcher to open work Branch 42.
    const branchSelect = hostEl!.querySelector<HTMLSelectElement>(
      "select.marrow-branch-select",
    );
    expect(branchSelect).not.toBeNull();
    await act(async () => {
      branchSelect!.value = "42";
      branchSelect!.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flushAsync(6);

    // Open Entity Detail; default_plugin pre-selects Rack Elevation Tier B tab.
    const inspectBtn = Array.from(
      hostEl!.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Inspect");
    expect(inspectBtn).toBeDefined();
    await act(async () => {
      inspectBtn?.click();
    });
    await flushAsync(6);

    const iframe = hostEl!.querySelector<HTMLIFrameElement>(
      "iframe.marrow-ext-iframe",
    );
    expect(iframe).not.toBeNull();

    const { port2, initMessage, receivedOnPort2 } =
      completeIframeHandshake(iframe!);
    const initCtx = initMessage.context as {
      context_epoch: number;
      active_branch_context: { branch_id: number; snapshot_id: string };
      color_scheme: string;
    };
    expect(initCtx.active_branch_context.branch_id).toBe(42);
    expect(initCtx.color_scheme).toBe("light");

    // Verify axe.run 0 violations + WCAG AA contrast in LIGHT theme!
    const axeLight = await axe.run(hostEl!, { iframes: false });
    expect(axeLight.violations).toEqual([]);
    assertRenderedContrast(hostEl!, "light");

    // Trigger live theme & density update via Refresh -> pushes live theme.sync over active MessagePort!
    currentBootstrapTheme = {
      color_scheme: "dark",
      density: "compact",
      tokens: {
        "--marrow-accent": "#38bdf8",
      },
    };
    const refreshBtn = Array.from(
      hostEl!.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Refresh");
    expect(refreshBtn).toBeDefined();
    await act(async () => {
      refreshBtn?.click();
    });
    await flushAsync(8);

    const liveThemeSync = receivedOnPort2.find(
      (msg) =>
        msg.method === "theme.sync" &&
        (msg.params as { color_scheme?: string })?.color_scheme === "dark" &&
        (msg.params as { density?: string })?.density === "compact",
    );
    expect(liveThemeSync).toBeDefined();
    expect(
      (
        liveThemeSync?.params as {
          design_tokens?: Record<string, string>;
        }
      )?.design_tokens?.["--marrow-accent"],
    ).toBe("#38bdf8");
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(document.documentElement.dataset.density).toBe("compact");

    // Extension sends mutation.propose over port2 -> opens host-owned MutationProposalSheet!
    await act(async () => {
      port2.postMessage({
        jsonrpc: "2.0",
        id: "rpc-mut-1",
        method: "mutation.propose",
        params: {
          expected_context_epoch: initCtx.context_epoch,
          expected_branch_id: 42,
          idempotency_key: "idem-rack-elev-001",
          rationale: "Update peer slug from Rack Elevation",
          ops: [
            {
              op: "update",
              kind_id: "net.core.BgpRackPeer",
              entity_id: SAMPLE_PEER_ENTITY.entity_id,
              fields: {
                slug: "leaf01-peer-updated",
              },
            },
          ],
        },
      });
    });
    await flushAsync(8);

    expect(document.body.textContent).toContain(
      "Confirm UI Extension Mutation",
    );
    expect(document.body.textContent).toContain(
      "Requested by net.core.rack-elevation@1.4.0",
    );
    expect(document.body.textContent).toContain("leaf01-peer-updated");

    // Verify axe.run 0 violations + WCAG AA contrast in DARK theme with open MutationProposalSheet!
    const axeDark = await axe.run(hostEl!, { iframes: false });
    expect(axeDark.violations).toEqual([]);
    assertRenderedContrast(hostEl!, "dark");

    // Switch activeBranch mid-modal -> locks confirmation with CONTEXT_CHANGED!
    await act(async () => {
      branchSelect!.value = "99";
      branchSelect!.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await flushAsync(6);

    expect(document.body.textContent).toContain(
      "CONTEXT_CHANGED: The Active Branch Context changed. Check the target Branch and retry.",
    );

    const confirmBtn = Array.from(
      document.body.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.includes("Confirm & Stage Mutation"));
    expect(confirmBtn).toBeDefined();
    expect(confirmBtn?.disabled).toBe(true);
    expect(commitCallCount).toBe(0);

    // Rejecting sends CONTEXT_CHANGED JSON-RPC rejection back to extension port2.
    const rejectBtn = Array.from(
      document.body.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.includes("Reject Proposal"));
    expect(rejectBtn).toBeDefined();
    await act(async () => {
      rejectBtn?.click();
    });
    await flushAsync(4);

    const mutErrorReply = receivedOnPort2.find((msg) => msg.id === "rpc-mut-1");
    expect(mutErrorReply).toBeDefined();
    expect(JSON.stringify(mutErrorReply)).toContain("CONTEXT_CHANGED");
    expect(commitCallCount).toBe(0);
  });
});
