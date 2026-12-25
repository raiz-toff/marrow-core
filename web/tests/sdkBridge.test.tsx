import axe from "axe-core";
import React, { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type {
  BootstrapPlugin,
  CommitMutationResponse,
  DriftListPage,
  EntityListPage,
  EntityRecord,
  NeighborhoodPage,
  PluginSlot,
} from "../src/api/types";
import {
  MutationProposalSheet,
  type ProposalBranchSnapshotLike,
} from "../src/extensions/MutationProposalSheet";
import {
  DECLARATIVE_PRIMITIVE_KINDS,
  MAX_AST_DEPTH,
  MAX_AST_NODES,
  MAX_BADGE_AST_NODES,
  clampFrameHeightPx,
  constantTimeNonceEquals,
  generateHandshakeNonce,
  validateDeclarativeAst,
  type ActiveBranchContextWire,
  type DeclarativeNode,
  type JsonSubgraphChunk,
  type TypedArraysSubgraphChunk,
} from "../src/extensions/protocol";
import {
  HostSdkBridge,
  type HostBridgeRuntimeContext,
  type PendingMutationProposal,
  type RpcPortLike,
} from "../src/extensions/rpcBridge";
import {
  formatExtensionStoppedBanner,
  resolveTierASlotMounts,
  resolveTierBSlotMounts,
} from "../src/extensions/slotPrecedence";
import { TokenSyncService } from "../src/extensions/tokenSync";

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
      expect(fg, `Unparseable foreground on <${parent.tagName}>`).not.toBeNull();
      if (fg) {
        const ratio = contrastRatio(fg, bg);
        expect(
          ratio,
          `WCAG AA contrast failure (${ratio.toFixed(2)}:1 < 4.5:1) in ${theme} theme for "${text}"`,
        ).toBeGreaterThanOrEqual(4.5);
        checkedCount += 1;
      }
    }
    current = walker.nextNode();
  }
  expect(checkedCount).toBeGreaterThan(8);
}

interface PairedMockPorts {
  hostPort: RpcPortLike & { closed: boolean };
  extPort: {
    messages: Array<{ data: unknown; transfer?: Transferable[] }>;
    send(payload: unknown): void;
    waitForId(id: string | number): Promise<Record<string, unknown>>;
  };
}

function createPairedMockPorts(): PairedMockPorts {
  const hostListeners = new Set<(event: MessageEvent<unknown>) => void>();
  const extMessages: Array<{ data: unknown; transfer?: Transferable[] }> = [];
  const waiters = new Map<
    string,
    (envelope: Record<string, unknown>) => void
  >();

  const hostPort: RpcPortLike & { closed: boolean } = {
    closed: false,
    postMessage(message: unknown, transfer?: Transferable[]) {
      if (hostPort.closed) {
        return;
      }
      extMessages.push({ data: message, transfer });
      if (
        typeof message === "object" &&
        message !== null &&
        "id" in message
      ) {
        const key = String((message as { id: unknown }).id);
        const resolver = waiters.get(key);
        if (resolver !== undefined) {
          waiters.delete(key);
          resolver(message as Record<string, unknown>);
        }
      }
    },
    addEventListener(_type, listener) {
      hostListeners.add(listener);
    },
    removeEventListener(_type, listener) {
      hostListeners.delete(listener);
    },
    start() {
      return undefined;
    },
    close() {
      hostPort.closed = true;
      hostListeners.clear();
    },
  };

  return {
    hostPort,
    extPort: {
      messages: extMessages,
      send(payload: unknown) {
        if (hostPort.closed) {
          return;
        }
        const ev = { data: payload } as MessageEvent<unknown>;
        for (const fn of Array.from(hostListeners)) {
          fn(ev);
        }
      },
      waitForId(id: string | number): Promise<Record<string, unknown>> {
        const key = String(id);
        for (const item of extMessages) {
          if (
            typeof item.data === "object" &&
            item.data !== null &&
            "id" in item.data &&
            String((item.data as { id: unknown }).id) === key
          ) {
            return Promise.resolve(item.data as Record<string, unknown>);
          }
        }
        return new Promise((resolve) => {
          waiters.set(key, resolve);
        });
      },
    },
  };
}

function makeBranchWire(
  overrides: Partial<ActiveBranchContextWire> = {},
): ActiveBranchContextWire {
  return {
    branch_id: 42,
    branch_name: "b/rack-plan",
    snapshot_id: "42@7",
    snapshot_seq: 7,
    mode: "branch_write",
    can_mutate_main: false,
    ...overrides,
  };
}

function makePlugin(overrides: Partial<BootstrapPlugin> = {}): BootstrapPlugin {
  return {
    id: "net.core.rack-elevation",
    version: "1.4.0",
    sdk_protocol_range: "^1.0",
    tier: "webview_iframe",
    profile: "profile_2",
    source: "workspace",
    base_url: "/ext/iframe/net.core.rack-elevation/",
    entry_url: "/ext/iframe/net.core.rack-elevation/index.html",
    index: "index.html",
    bundle_digest:
      "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    slots: [
      {
        slot_id: "entity.tab",
        target_kinds: ["net.core.Rack"],
        label: "Rack Elevation",
        layout: { min_height_px: 300, max_height_px: 1000, resizable: true },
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
      schema_kinds: ["net.core.Rack", "net.core.Device"],
      planes: ["intended", "observed"],
      clipboard_write: false,
    },
    granted_capabilities: [
      "read_entities",
      "read_relations",
      "read_drift",
      "propose_mutation",
    ],
    asset_digests: {},
    ...overrides,
  };
}

async function sha256Prefixed(bytes: Uint8Array): Promise<string> {
  const buf = bytes.buffer.slice(
    bytes.byteOffset,
    bytes.byteOffset + bytes.byteLength,
  ) as ArrayBuffer;
  const hash = await globalThis.crypto.subtle.digest("SHA-256", buf);
  const view = new Uint8Array(hash);
  let hex = "";
  for (let i = 0; i < view.length; i += 1) {
    hex += (view[i] ?? 0).toString(16).padStart(2, "0");
  }
  return `sha256:${hex}`;
}

beforeAll(async () => {
  (
    globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;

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
  const cssFiles = [
    "../src/styles/tokens.css",
    "../src/styles/primitives.css",
    "../src/styles/shell.css",
    "../src/styles/views.css",
    "../src/styles/extensions.css",
  ];
  const combinedCss = cssFiles
    .map((rel) => fs.readFileSync(resolveFromTests(rel), "utf8"))
    .join("\n");

  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-sdk-test-styles", "true");
  styleEl.textContent = combinedCss;
  document.head.appendChild(styleEl);
});

afterEach(() => {
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.removeAttribute("data-density");
});

describe("Slice 5C Protocol, Safeguards, TokenSyncService, HostSdkBridge, and MutationProposalSheet", () => {
  describe("Safeguard #1: validateDeclarativeAst closed 15-primitive AST validator", () => {
    it("accepts all 15 closed declarative primitives in a valid tree", () => {
      expect(DECLARATIVE_PRIMITIVE_KINDS).toHaveLength(15);

      const fullAst: DeclarativeNode = {
        kind: "stack",
        gap: "md",
        bordered: true,
        padded: true,
        children: [
          {
            kind: "row",
            gap: 8,
            wrap: true,
            align: "center",
            justify: "between",
            children: [
              { kind: "text", text: "Rack R-101 Summary", variant: "heading" },
              { kind: "mono", text: "42@7", code: true },
              { kind: "badge", label: "Active", tone: "ok", mono: true },
            ],
          },
          {
            kind: "grid",
            columns: 3,
            gap: "sm",
            children: [
              { kind: "status_dot", status: "ok", label: "In sync" },
              { kind: "plane_chip", plane: "intended" },
              {
                kind: "secret_pill",
                label: "BMC",
                value: "vault://kv/dc1/bmc_root#a1b2c3",
              },
              { kind: "owner_lock", principal_id: "netbox-importer" },
              {
                kind: "button",
                label: "Inspect Units",
                action_id: "inspect-units",
                variant: "secondary",
                compact: true,
              },
            ],
          },
          { kind: "divider" },
          {
            kind: "kv_list",
            label: "Telemetry",
            children: [
              { kind: "kv_item", label: "Occupied U", value: "34 / 42", mono: true },
            ],
          },
          {
            kind: "table",
            caption: "Mounted Devices",
            columns: [
              { key: "slot", header: "RU", mono: true },
              { key: "hostname", header: "Device", mono: true },
            ],
            rows: [
              { slot: "U42", hostname: "tor-leaf-01" },
              { slot: "U41", hostname: "tor-leaf-02" },
            ],
            empty_message: "No Devices occupy this Rack.",
          },
        ],
      };

      const res = validateDeclarativeAst(fullAst);
      expect(res.ok).toBe(true);
      if (res.ok) {
        expect(res.nodeCount).toBe(15);
        expect(res.maxDepthReached).toBe(3);
      }
    });

    it("rejects unknown primitive kinds, inline style, dangerouslySetInnerHTML, __proto__, and raw HTML tags", () => {
      const unknownRes = validateDeclarativeAst({
        kind: "custom_iframe",
        src: "https://evil.example",
      });
      expect(unknownRes.ok).toBe(false);

      const styleRes = validateDeclarativeAst({
        kind: "text",
        text: "Styled attempt",
        style: { color: "red" },
      });
      expect(styleRes.ok).toBe(false);

      const htmlPropRes = validateDeclarativeAst({
        kind: "text",
        text: "XSS attempt",
        dangerouslySetInnerHTML: { __html: "<img src=x onerror=alert(1)>" },
      });
      expect(htmlPropRes.ok).toBe(false);

      const protoPayload = JSON.parse(
        '{"kind":"text","text":"proto","__proto__":{"polluted":true}}',
      ) as unknown;
      const protoRes = validateDeclarativeAst(protoPayload);
      expect(protoRes.ok).toBe(false);

      const rawMarkupRes = validateDeclarativeAst({
        kind: "text",
        text: "Hello <script>alert(1)</script>",
      });
      expect(rawMarkupRes.ok).toBe(false);
    });

    it("accepts depth 8 and rejects depth > 8", () => {
      const buildChain = (targetDepth: number): unknown => {
        let node: Record<string, unknown> = { kind: "text", text: "leaf" };
        for (let d = targetDepth - 1; d >= 1; d -= 1) {
          node = { kind: "stack", children: [node] };
        }
        return node;
      };

      const depth8 = validateDeclarativeAst(buildChain(MAX_AST_DEPTH));
      expect(depth8.ok).toBe(true);
      if (depth8.ok) {
        expect(depth8.maxDepthReached).toBe(8);
      }

      const depth9 = validateDeclarativeAst(buildChain(MAX_AST_DEPTH + 1));
      expect(depth9.ok).toBe(false);
      if (!depth9.ok) {
        expect(depth9.reason).toContain("exceeds maximum depth 8");
      }
    });

    it("accepts 250 total nodes and rejects > 250 total nodes (and enforces badge cap 8)", () => {
      const valid250 = {
        kind: "stack",
        children: Array.from({ length: MAX_AST_NODES - 1 }, (_, idx) => ({
          kind: "text",
          text: `item-${idx}`,
        })),
      };
      const res250 = validateDeclarativeAst(valid250);
      expect(res250.ok).toBe(true);
      if (res250.ok) {
        expect(res250.nodeCount).toBe(250);
      }

      const invalid251 = {
        kind: "stack",
        children: Array.from({ length: MAX_AST_NODES }, (_, idx) => ({
          kind: "text",
          text: `item-${idx}`,
        })),
      };
      const res251 = validateDeclarativeAst(invalid251);
      expect(res251.ok).toBe(false);
      if (!res251.ok) {
        expect(res251.reason).toContain("exceeds maximum 250 nodes");
      }

      const badgeTooLarge = {
        kind: "row",
        children: Array.from({ length: MAX_BADGE_AST_NODES }, (_, idx) => ({
          kind: "badge",
          label: `B${idx}`,
        })),
      };
      const badgeRes = validateDeclarativeAst(badgeTooLarge, {
        maxNodes: MAX_BADGE_AST_NODES,
      });
      expect(badgeRes.ok).toBe(false);
    });
  });

  describe("Safeguard #2: clampFrameHeightPx and CSPRNG handshake nonce helpers", () => {
    it("rejects non-finite and non-numeric frame heights and clamps to [120, 2400] and slot layout", () => {
      expect(clampFrameHeightPx(Number.NaN)).toBeNull();
      expect(clampFrameHeightPx(Number.POSITIVE_INFINITY)).toBeNull();
      expect(clampFrameHeightPx(Number.NEGATIVE_INFINITY)).toBeNull();
      expect(clampFrameHeightPx("420px")).toBeNull();
      expect(clampFrameHeightPx(null)).toBeNull();

      expect(clampFrameHeightPx(20)).toBe(120);
      expect(clampFrameHeightPx(480.4)).toBe(480);
      expect(clampFrameHeightPx(99999)).toBe(2400);

      expect(
        clampFrameHeightPx(180, {
          min_height_px: 320,
          max_height_px: 900,
          resizable: true,
        }),
      ).toBe(320);
      expect(
        clampFrameHeightPx(1400, {
          min_height_px: 320,
          max_height_px: 900,
          resizable: true,
        }),
      ).toBe(900);
      expect(
        clampFrameHeightPx(700, {
          min_height_px: 360,
          max_height_px: 900,
          resizable: false,
        }),
      ).toBe(360);
    });

    it("generates 32-char lowercase hex nonces and compares in constant time", () => {
      const nonceA = generateHandshakeNonce();
      const nonceB = generateHandshakeNonce();
      expect(nonceA).toMatch(/^[0-9a-f]{32}$/);
      expect(nonceB).toMatch(/^[0-9a-f]{32}$/);
      expect(nonceA).not.toBe(nonceB);

      expect(constantTimeNonceEquals(nonceA, nonceA)).toBe(true);
      expect(constantTimeNonceEquals(nonceA, nonceB)).toBe(false);
      expect(constantTimeNonceEquals(nonceA, nonceA.toUpperCase())).toBe(false);
      expect(constantTimeNonceEquals(nonceA, "short")).toBe(false);
      expect(constantTimeNonceEquals(nonceA, 12345)).toBe(false);
    });
  });

  describe("Safeguard #3: TokenSyncService initial snapshot and live MessagePort sync", () => {
    it("merges all 13 canonical --marrow-* tokens and pushes theme.sync + context.themeChanged on updates", () => {
      const rootEl = document.createElement("div");
      const service = new TokenSyncService(
        {
          color_scheme: "light",
          density: "default",
          tokens: { "--marrow-accent": "#2563eb" },
        },
        rootEl,
      );

      const initial = service.getSnapshot();
      expect(initial.color_scheme).toBe("light");
      expect(initial.density).toBe("default");
      expect(Object.keys(initial.design_tokens)).toHaveLength(13);
      expect(initial.design_tokens["--marrow-accent"]).toBe("#2563eb");
      expect(initial.design_tokens["--marrow-bg-surface"]).toBe("#ffffff");
      expect(rootEl.dataset.theme).toBe("light");
      expect(rootEl.dataset.density).toBe("default");

      const portAMessages: unknown[] = [];
      const portBMessages: unknown[] = [];
      const unregisterA = service.registerPort("inst-a", {
        postMessage: (msg) => portAMessages.push(msg),
      });
      service.registerPort("inst-b", {
        postMessage: (msg) => portBMessages.push(msg),
      });

      expect(portAMessages).toHaveLength(1);
      expect(portAMessages[0]).toEqual({
        jsonrpc: "2.0",
        method: "theme.sync",
        params: initial,
      });

      const updated = service.applyAndBroadcast({
        color_scheme: "dark",
        density: "compact",
        tokens: { "--marrow-accent": "#38bdf8" },
      });

      expect(updated.color_scheme).toBe("dark");
      expect(updated.density).toBe("compact");
      expect(updated.design_tokens["--marrow-bg-surface"]).toBe("#18181b");
      expect(updated.design_tokens["--marrow-accent"]).toBe("#38bdf8");
      expect(rootEl.dataset.theme).toBe("dark");
      expect(rootEl.dataset.density).toBe("compact");

      expect(portAMessages).toHaveLength(3);
      expect(portAMessages[1]).toEqual({
        jsonrpc: "2.0",
        method: "theme.sync",
        params: updated,
      });
      expect(portAMessages[2]).toEqual({
        jsonrpc: "2.0",
        method: "events.notify",
        params: {
          topic: "context.themeChanged",
          data: updated,
        },
      });
      expect(portBMessages).toHaveLength(3);

      unregisterA();
      service.applyAndBroadcast({
        color_scheme: "dark",
        density: "default",
      });
      expect(portAMessages).toHaveLength(3);
      expect(portBMessages).toHaveLength(5);
    });
  });

  describe("Slot precedence rules (host-shell-ui.md §6)", () => {
    it("caps badges/actions at <= 3, resolves single winner for field/cell, and keeps Tier B additive", () => {
      const workerPlugins: BootstrapPlugin[] = ["p4", "p2", "p1", "p3"].map(
        (id) =>
          makePlugin({
            id,
            tier: "declarative_worker",
            slots: [
              { slot_id: "entity.badge", target_kinds: ["net.core.Rack"] },
              { slot_id: "field.renderer", target_kinds: ["net.core.Rack"] },
            ],
          }),
      );

      const badges = resolveTierASlotMounts(
        workerPlugins,
        "entity.badge",
        "net.core.Rack",
      );
      expect(badges.map((m) => m.plugin.id)).toEqual(["p1", "p2", "p3"]);

      const cellDefault = resolveTierASlotMounts(
        workerPlugins,
        "field.renderer",
        "net.core.Rack",
        "p3",
      );
      expect(cellDefault).toHaveLength(1);
      expect(cellDefault[0]?.plugin.id).toBe("p3");
      expect(cellDefault[0]?.isDefaultSelected).toBe(true);

      const cellLexical = resolveTierASlotMounts(
        workerPlugins,
        "field.renderer",
        "net.core.Rack",
      );
      expect(cellLexical).toHaveLength(1);
      expect(cellLexical[0]?.plugin.id).toBe("p1");

      const tierBPlugins: BootstrapPlugin[] = [
        makePlugin({ id: "z.rack.view" }),
        makePlugin({ id: "a.rack.elev" }),
      ];
      const tabs = resolveTierBSlotMounts(
        tierBPlugins,
        "entity.tab",
        "net.core.Rack",
        "z.rack.view",
      );
      expect(tabs.map((t) => [t.plugin.id, t.isDefaultSelected])).toEqual([
        ["a.rack.elev", false],
        ["z.rack.view", true],
      ]);

      expect(formatExtensionStoppedBanner("net.core.rack-elevation")).toBe(
        "UI Extension net.core.rack-elevation stopped after repeated errors. The host view stays active.",
      );
    });
  });

  describe("HostSdkBridge capabilities, flood cutoff, SHA-256 assets.read, and subgraph encodings", () => {
    it("denies mutation.propose when omitted from granted_capabilities and blocks branch 0 writes", async () => {
      const readOnlyPlugin = makePlugin({
        granted_capabilities: ["read_entities"],
      });
      const slot: PluginSlot = readOnlyPlugin.slots[0]!;
      const { hostPort, extPort } = createPairedMockPorts();
      const onConfirm = vi.fn();

      const bridge = new HostSdkBridge({
        plugin: readOnlyPlugin,
        slot,
        port: hostPort,
        context: {
          contextEpoch: 1,
          branch: makeBranchWire(),
        },
        onRequestMutationConfirm: onConfirm,
      });

      extPort.send({
        jsonrpc: "2.0",
        id: 1,
        method: "mutation.propose",
        params: {
          expected_context_epoch: 1,
          expected_branch_id: 42,
          idempotency_key: "idem-1",
          ops: [
            {
              op: "update",
              kind_id: "net.core.Rack",
              entity_id: "rack-1",
              fields: { height_u: 48 },
            },
          ],
        },
      });

      const denied = await extPort.waitForId(1);
      expect(onConfirm).not.toHaveBeenCalled();
      expect(
        (denied.error as { data?: { code?: string } })?.data?.code,
      ).toBe("CAPABILITY_DENIED");
      bridge.dispose();

      // Main branch (branch_id === 0) rejection even when propose_mutation is granted.
      const writablePlugin = makePlugin();
      const pair2 = createPairedMockPorts();
      const bridge2 = new HostSdkBridge({
        plugin: writablePlugin,
        slot,
        port: pair2.hostPort,
        context: {
          contextEpoch: 2,
          branch: makeBranchWire({
            branch_id: 0,
            branch_name: "main",
            snapshot_id: "0@5",
            mode: "read_only",
          }),
        },
        onRequestMutationConfirm: onConfirm,
      });

      pair2.extPort.send({
        jsonrpc: "2.0",
        id: 2,
        method: "mutation.propose",
        params: {
          expected_context_epoch: 2,
          expected_branch_id: 0,
          idempotency_key: "idem-main",
          ops: [
            {
              op: "update",
              kind_id: "net.core.Rack",
              entity_id: "rack-1",
              fields: { height_u: 48 },
            },
          ],
        },
      });

      const mainErr = await pair2.extPort.waitForId(2);
      expect(
        (mainErr.error as { data?: { code?: string } })?.data?.code,
      ).toBe("DIRECT_MAIN_WRITE_FORBIDDEN");
      bridge2.dispose();
    });

    it("cuts off port and fires onRateLimitBreach on > 4 concurrent in-flight RPCs and on > 120 burst flood", () => {
      const plugin = makePlugin();
      const slot = plugin.slots[0]!;

      // Test 1: > 4 concurrent in-flight RPCs.
      const pairConcurrency = createPairedMockPorts();
      const breachConcurrency = vi.fn();
      const neverResolvingList = () => new Promise<EntityListPage>(() => undefined);

      new HostSdkBridge({
        plugin,
        slot,
        port: pairConcurrency.hostPort,
        context: { contextEpoch: 1, branch: makeBranchWire() },
        apiClient: {
          listEntities: neverResolvingList as never,
        },
        onRateLimitBreach: breachConcurrency,
      });

      for (let i = 1; i <= 4; i += 1) {
        pairConcurrency.extPort.send({
          jsonrpc: "2.0",
          id: i,
          method: "data.queryEntities",
          params: { kind: "net.core.Rack" },
        });
      }
      expect(breachConcurrency).not.toHaveBeenCalled();
      expect(pairConcurrency.hostPort.closed).toBe(false);

      pairConcurrency.extPort.send({
        jsonrpc: "2.0",
        id: 5,
        method: "data.queryEntities",
        params: { kind: "net.core.Rack" },
      });
      expect(breachConcurrency).toHaveBeenCalledTimes(1);
      expect(pairConcurrency.hostPort.closed).toBe(true);

      // Test 2: Token-bucket 120 burst cutoff at fixed timestamp.
      const pairBurst = createPairedMockPorts();
      const breachBurst = vi.fn();
      new HostSdkBridge({
        plugin,
        slot,
        port: pairBurst.hostPort,
        nowMs: () => 1_000_000,
        context: { contextEpoch: 1, branch: makeBranchWire() },
        onRateLimitBreach: breachBurst,
      });

      // Use synchronous context.getActiveBranch sequentially? Note microtasks decrement inFlightInbound,
      // so let's send in batches of 4 across microtask ticks at fixed clock time 1_000_000!
      return (async () => {
        for (let batch = 0; batch < 30; batch += 1) {
          const ids: number[] = [];
          for (let j = 0; j < 4; j += 1) {
            const id = batch * 4 + j + 1;
            ids.push(id);
            pairBurst.extPort.send({
              jsonrpc: "2.0",
              id,
              method: "context.getActiveBranch",
            });
          }
          await Promise.all(ids.map((id) => pairBurst.extPort.waitForId(id)));
          await Promise.resolve();
        }
        expect(breachBurst).not.toHaveBeenCalled();

        // 121st request at identical timestamp exhausts 120 burst bucket!
        pairBurst.extPort.send({
          jsonrpc: "2.0",
          id: 121,
          method: "context.getActiveBranch",
        });
        expect(breachBurst).toHaveBeenCalledTimes(1);
        expect(String(breachBurst.mock.calls[0]?.[0])).toContain(
          "RATE_LIMIT_EXCEEDED",
        );
        expect(pairBurst.hostPort.closed).toBe(true);
      })();
    });

    it("verifies SHA-256 digest on assets.read before transferring ArrayBuffer and rejects tampered bytes", async () => {
      const wasmBytes = new Uint8Array([0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00]);
      const validDigest = await sha256Prefixed(wasmBytes);
      const wrongDigest =
        "sha256:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff";

      const plugin = makePlugin({
        asset_digests: {
          "wasm/layout.wasm": validDigest,
          "wasm/tampered.wasm": wrongDigest,
        },
      });
      const { hostPort, extPort } = createPairedMockPorts();

      const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        if (url.endsWith("wasm/layout.wasm") || url.endsWith("wasm/tampered.wasm")) {
          const copy = new Uint8Array(wasmBytes);
          return new Response(copy, { status: 200 });
        }
        return new Response("not found", { status: 404 });
      });

      const bridge = new HostSdkBridge({
        plugin,
        slot: plugin.slots[0]!,
        port: hostPort,
        fetchImpl: fetchMock as unknown as typeof fetch,
        context: { contextEpoch: 1, branch: makeBranchWire() },
      });

      extPort.send({
        jsonrpc: "2.0",
        id: "asset-ok",
        method: "assets.read",
        params: { path: "wasm/layout.wasm" },
      });
      const okEnvelope = await extPort.waitForId("asset-ok");
      expect(okEnvelope.error).toBeUndefined();
      expect(okEnvelope.result).toBeInstanceOf(ArrayBuffer);
      expect(new Uint8Array(okEnvelope.result as ArrayBuffer)).toEqual(wasmBytes);

      const sentRecord = extPort.messages.find(
        (m) =>
          typeof m.data === "object" &&
          m.data !== null &&
          (m.data as { id?: unknown }).id === "asset-ok",
      );
      expect(sentRecord?.transfer).toHaveLength(1);
      expect(sentRecord?.transfer?.[0]).toBe(okEnvelope.result);

      // Tampered digest rejection
      extPort.send({
        jsonrpc: "2.0",
        id: "asset-bad",
        method: "assets.read",
        params: { path: "wasm/tampered.wasm" },
      });
      const badEnvelope = await extPort.waitForId("asset-bad");
      expect(
        (badEnvelope.error as { data?: { code?: string } })?.data?.code,
      ).toBe("ASSET_DIGEST_MISMATCH");

      // Traversal path rejection
      extPort.send({
        jsonrpc: "2.0",
        id: "asset-traversal",
        method: "assets.read",
        params: { path: "../plugin.yaml" },
      });
      const travEnvelope = await extPort.waitForId("asset-traversal");
      expect(
        (travEnvelope.error as { data?: { code?: string } })?.data?.code,
      ).toBe("INVALID_PARAMS");

      bridge.dispose();
    });

    it("supports data.querySubgraph in both json-v1 and transferable typed-arrays-v1 encodings", async () => {
      const plugin = makePlugin();
      const { hostPort, extPort } = createPairedMockPorts();

      const rackEntity: EntityRecord = {
        branch_id: 42,
        snapshot_id: "42@7",
        kind_id: "net.core.Rack",
        entity_id: "rack-01",
        intended: { code: "R01" },
        observed: { code: "R01" },
        untrusted_observed: false,
        untrusted_redacted: false,
      };
      const devEntity: EntityRecord = {
        branch_id: 42,
        snapshot_id: "42@7",
        kind_id: "net.core.Device",
        entity_id: "dev-01",
        intended: { hostname: "leaf-01", bmc_secret: "vault://kv/prod/bmc" },
        observed: { hostname: "leaf-02" },
        untrusted_observed: true,
        untrusted_redacted: false,
      };

      const neighborhoodMock = vi.fn(
        async (): Promise<NeighborhoodPage> => ({
          branch_id: 42,
          root_kind: "net.core.Rack",
          root_id: "rack-01",
          entities: [rackEntity, devEntity],
          relations: [
            {
              from_kind: "net.core.Device",
              from_id: "dev-01",
              rel_type: "mounted_in",
              to_kind: "net.core.Rack",
              to_id: "rack-01",
              plane: "intended",
            },
          ],
          truncated: false,
          frontier_truncated_ids: [],
        }),
      );

      const listDriftMock = vi.fn(
        async (): Promise<DriftListPage> => ({
          branch_id: 42,
          truncated: false,
          items: [
            {
              drift_id: "drf-1",
              branch_id: 42,
              entity_id: "dev-01",
              kind_id: "net.core.Device",
              field_name: "hostname",
              intended_value: "leaf-01",
              observed_value: "leaf-02",
              intended_snapshot_id: "42@7",
              observed_snapshot_id: "42@7",
              status: "open",
              severity: "warn",
              detected_snap_seq: 7,
              untrusted_observed: true,
              untrusted_redacted: false,
            },
          ],
        }),
      );

      const bridge = new HostSdkBridge({
        plugin,
        slot: plugin.slots[0]!,
        port: hostPort,
        context: {
          contextEpoch: 3,
          branch: makeBranchWire(),
          targetEntity: {
            entity_id: "rack-01",
            slug: "R01",
            schema_kind: "net.core.Rack",
          },
        },
        apiClient: {
          queryNeighborhood: neighborhoodMock as never,
          listDrift: listDriftMock as never,
        },
      });

      extPort.send({
        jsonrpc: "2.0",
        id: "sub-json",
        method: "data.querySubgraph",
        params: { max_hops: 2, max_nodes: 100, encoding: "json-v1" },
      });
      const jsonEnv = await extPort.waitForId("sub-json");
      const jsonChunk = jsonEnv.result as JsonSubgraphChunk;
      expect(jsonChunk.encoding).toBe("json-v1");
      expect(jsonChunk.nodes).toHaveLength(2);
      expect(jsonChunk.edges).toHaveLength(1);
      expect(
        jsonChunk.nodes.find((n) => n.entity_id === "dev-01")?.has_open_drift,
      ).toBe(true);
      expect(JSON.stringify(jsonChunk)).toContain("vault://…/bmc");

      extPort.send({
        jsonrpc: "2.0",
        id: "sub-typed",
        method: "data.querySubgraph",
        params: { max_hops: 2, max_nodes: 100, encoding: "typed-arrays-v1" },
      });
      const typedEnv = await extPort.waitForId("sub-typed");
      const typedChunk = typedEnv.result as TypedArraysSubgraphChunk;
      expect(typedChunk.encoding).toBe("typed-arrays-v1");
      expect(typedChunk.nodeIds).toEqual(["rack-01", "dev-01"]);
      expect(Array.from(typedChunk.nodeDriftFlag)).toEqual([0, 1]);
      expect(Array.from(typedChunk.edgeSrcIdx)).toEqual([1]);
      expect(Array.from(typedChunk.edgeDstIdx)).toEqual([0]);
      expect(
        typedChunk.kindTable[typedChunk.edgeKindIdx[0] ?? 0],
      ).toBe("mounted_in");

      const typedMsg = extPort.messages.find(
        (m) =>
          typeof m.data === "object" &&
          m.data !== null &&
          (m.data as { id?: unknown }).id === "sub-typed",
      );
      expect(typedMsg?.transfer).toHaveLength(5);

      bridge.dispose();
    });

    it("enforces ui.resize clamping, ui.navigate route allowlist, CONTEXT_CHANGED drop on queryEntities, and outbound sendRequest", async () => {
      const plugin = makePlugin();
      const { hostPort, extPort } = createPairedMockPorts();
      const resizedHeights: number[] = [];
      const navTargets: unknown[] = [];

      let runtimeCtx: HostBridgeRuntimeContext = {
        contextEpoch: 10,
        branch: makeBranchWire(),
      };

      let resolveEntities!: (page: EntityListPage) => void;
      const slowEntities = vi.fn(
        () =>
          new Promise<EntityListPage>((res) => {
            resolveEntities = res;
          }),
      );

      const bridge = new HostSdkBridge({
        plugin,
        slot: plugin.slots[0]!,
        port: hostPort,
        getContext: () => runtimeCtx,
        apiClient: {
          listEntities: slowEntities as never,
        },
        onResize: (px) => resizedHeights.push(px),
        onNavigate: (target) => navTargets.push(target),
      });

      // ui.resize valid + clamp + NaN reject
      extPort.send({
        jsonrpc: "2.0",
        id: "rsz-1",
        method: "ui.resize",
        params: { height: 5000 },
      });
      const rszOk = await extPort.waitForId("rsz-1");
      expect(rszOk.result).toEqual({ height_px: 1000 });
      expect(resizedHeights).toEqual([1000]);

      extPort.send({
        jsonrpc: "2.0",
        id: "rsz-bad",
        method: "ui.resize",
        params: { height: "800px" },
      });
      const rszBad = await extPort.waitForId("rsz-bad");
      expect(
        (rszBad.error as { data?: { code?: string } })?.data?.code,
      ).toBe("INVALID_PARAMS");

      // ui.navigate allowlist vs XSS rejection
      extPort.send({
        jsonrpc: "2.0",
        id: "nav-ok",
        method: "ui.navigate",
        params: "entity/net.core.Rack/rack-01",
      });
      const navOk = await extPort.waitForId("nav-ok");
      expect(navOk.error).toBeUndefined();
      expect(navTargets).toEqual([
        { route: "entity", kindId: "net.core.Rack", id: "rack-01" },
      ]);

      extPort.send({
        jsonrpc: "2.0",
        id: "nav-xss",
        method: "ui.navigate",
        params: "javascript:alert(1)",
      });
      const navXss = await extPort.waitForId("nav-xss");
      expect(
        (navXss.error as { data?: { code?: string } })?.data?.code,
      ).toBe("INVALID_PARAMS");

      // Mid-flight contextEpoch move drops stale data.queryEntities response with CONTEXT_CHANGED
      extPort.send({
        jsonrpc: "2.0",
        id: "q-stale",
        method: "data.queryEntities",
        params: { kind: "net.core.Rack", limit: 10 },
      });
      runtimeCtx = {
        contextEpoch: 11,
        branch: makeBranchWire({ branch_id: 99, snapshot_id: "99@1" }),
      };
      resolveEntities({
        snapshot_id: "42@7",
        snapshot_seq: 7,
        items: [],
        next_cursor: null,
        truncated: false,
        scanned_rows: 0,
      });
      const staleEnv = await extPort.waitForId("q-stale");
      expect(
        (staleEnv.error as { data?: { code?: string } })?.data?.code,
      ).toBe("CONTEXT_CHANGED");

      // Outbound host -> worker sendRequest ("slot.render")
      const outboundPromise = bridge.sendRequest<DeclarativeNode>(
        "slot.render",
        { slot_id: "entity.badge" },
        50,
      );
      const lastSent = extPort.messages[extPort.messages.length - 1]?.data as {
        id: string;
        method: string;
      };
      expect(lastSent.method).toBe("slot.render");
      extPort.send({
        jsonrpc: "2.0",
        id: lastSent.id,
        result: { kind: "badge", label: "Synced", tone: "ok" },
      });
      const astResult = await outboundPromise;
      expect(astResult).toEqual({ kind: "badge", label: "Synced", tone: "ok" });

      bridge.dispose();
    });

    it("implements MCP Apps 2026-01-26 ui/initialize with --marrow-* tokens by default and --wb-* aliases for profile mcp-app", async () => {
      const rootEl = document.createElement("div");
      const tokenSync = new TokenSyncService(
        {
          color_scheme: "dark",
          density: "compact",
          tokens: { "--marrow-accent": "#38bdf8" },
        },
        rootEl,
      );
      const plugin = makePlugin();
      const { hostPort, extPort } = createPairedMockPorts();

      const bridge = new HostSdkBridge({
        plugin,
        slot: plugin.slots[0]!,
        port: hostPort,
        tokenSync,
        context: {
          contextEpoch: 4,
          branch: makeBranchWire(),
          targetEntity: {
            entity_id: "rack-01",
            slug: "R01",
            schema_kind: "net.core.Rack",
          },
        },
      });

      // Default profile: canonical --marrow-* tokens only, no --wb-* aliases.
      extPort.send({
        jsonrpc: "2.0",
        id: "init-default",
        method: "ui/initialize",
        params: {},
      });
      const defaultEnv = await extPort.waitForId("init-default");
      expect(defaultEnv.error).toBeUndefined();
      const defaultRes = defaultEnv.result as Record<string, unknown>;
      expect(defaultRes.protocolVersion).toBe("2026-01-26");
      expect(defaultRes.hostInfo).toEqual({
        name: "marrow-workbench",
        version: "1.0.0",
      });
      expect(defaultRes.context_epoch).toBe(4);
      expect(defaultRes.color_scheme).toBe("dark");
      expect(defaultRes.density).toBe("compact");
      expect(
        (defaultRes.design_tokens as Record<string, string>)["--marrow-accent"],
      ).toBe("#38bdf8");
      expect(defaultRes.wb_token_aliases).toBeUndefined();
      expect(String(defaultRes.host_tokens_css)).toContain(
        "--marrow-accent: #38bdf8;",
      );
      expect(String(defaultRes.host_tokens_css)).not.toContain("--wb-");

      // MCP Apps profile: includes wb_token_aliases and --wb-* CSS declarations.
      extPort.send({
        jsonrpc: "2.0",
        id: "init-mcp",
        method: "ui/initialize",
        params: { profile: "mcp-app" },
      });
      const mcpEnv = await extPort.waitForId("init-mcp");
      expect(mcpEnv.error).toBeUndefined();
      const mcpRes = mcpEnv.result as Record<string, unknown>;
      expect(mcpRes.protocolVersion).toBe("2026-01-26");
      const wbAliases = mcpRes.wb_token_aliases as Record<string, string>;
      expect(wbAliases).toBeDefined();
      expect(wbAliases["--wb-accent"]).toBe("#38bdf8");
      expect(wbAliases["--wb-bg-surface"]).toBe("#18181b");
      expect(String(mcpRes.host_tokens_css)).toContain(
        "--marrow-accent: #38bdf8;",
      );
      expect(String(mcpRes.host_tokens_css)).toContain("--wb-accent: #38bdf8;");

      // mimeType trigger also enables --wb-* aliases.
      extPort.send({
        jsonrpc: "2.0",
        id: "init-mime",
        method: "ui/initialize",
        params: { mimeType: "text/html;profile=mcp-app" },
      });
      const mimeEnv = await extPort.waitForId("init-mime");
      expect(
        (mimeEnv.result as Record<string, unknown>).wb_token_aliases,
      ).toBeDefined();

      bridge.dispose();
      tokenSync.dispose();
    });

    it("enforces <= 4 KiB UTF-8 payload cap and secret_ref masking on ui/update-model-context", async () => {
      const plugin = makePlugin();
      const { hostPort, extPort } = createPairedMockPorts();
      const modelUpdates: Array<{
        pluginId: string;
        context: Record<string, unknown>;
      }> = [];

      const bridge = new HostSdkBridge({
        plugin,
        slot: plugin.slots[0]!,
        port: hostPort,
        context: { contextEpoch: 1, branch: makeBranchWire() },
        onUpdateModelContext: (pluginId, context) => {
          modelUpdates.push({ pluginId, context });
        },
      });

      // Wrapped { context: { ... } } with secret_ref URI is accepted and masked.
      extPort.send({
        jsonrpc: "2.0",
        id: "ctx-wrapped",
        method: "ui/update-model-context",
        params: {
          context: {
            selected_ru: 42,
            bmc_secret: "vault://kv/prod/dc1/bmc_admin#k1",
          },
        },
      });
      const wrappedEnv = await extPort.waitForId("ctx-wrapped");
      expect(wrappedEnv.result).toEqual({ ok: true });
      expect(modelUpdates).toHaveLength(1);
      expect(modelUpdates[0]?.pluginId).toBe("net.core.rack-elevation");
      expect(modelUpdates[0]?.context).toEqual({
        selected_ru: 42,
        bmc_secret: "vault://…/bmc_admin",
      });
      expect(JSON.stringify(modelUpdates[0]?.context)).not.toContain(
        "kv/prod/dc1",
      );

      // Flat plain record is also accepted and masked.
      extPort.send({
        jsonrpc: "2.0",
        id: "ctx-flat",
        method: "ui/update-model-context",
        params: {
          active_tab: "power",
          pdu_secret: "vault://kv/prod/pdu_key",
        },
      });
      const flatEnv = await extPort.waitForId("ctx-flat");
      expect(flatEnv.result).toEqual({ ok: true });
      expect(modelUpdates).toHaveLength(2);
      expect(modelUpdates[1]?.context).toEqual({
        active_tab: "power",
        pdu_secret: "vault://…/pdu_key",
      });

      // Payload > 4096 UTF-8 bytes is rejected with -32602 INVALID_PARAMS.
      extPort.send({
        jsonrpc: "2.0",
        id: "ctx-oversized",
        method: "ui/update-model-context",
        params: {
          context: {
            dump: "x".repeat(4097),
          },
        },
      });
      const oversizedEnv = await extPort.waitForId("ctx-oversized");
      expect((oversizedEnv.error as { code?: number })?.code).toBe(-32602);
      expect(
        (oversizedEnv.error as { data?: { code?: string } })?.data?.code,
      ).toBe("INVALID_PARAMS");
      expect(modelUpdates).toHaveLength(2);

      bridge.dispose();
    });

    it("dispatches marrow:forwarded-shortcut on allowlisted ui/forwardShortcut chords and rejects arbitrary keys with -32602", async () => {
      const plugin = makePlugin();
      const { hostPort, extPort } = createPairedMockPorts();
      const callbackChords: string[] = [];
      const windowEvents: string[] = [];

      const onWindowShortcut = (event: Event): void => {
        const detail = (event as CustomEvent<{ shortcut?: string }>).detail;
        if (detail?.shortcut) {
          windowEvents.push(detail.shortcut);
        }
      };
      window.addEventListener("marrow:forwarded-shortcut", onWindowShortcut);

      const bridge = new HostSdkBridge({
        plugin,
        slot: plugin.slots[0]!,
        port: hostPort,
        context: { contextEpoch: 1, branch: makeBranchWire() },
        onForwardShortcut: (shortcut) => callbackChords.push(shortcut),
      });

      try {
        extPort.send({
          jsonrpc: "2.0",
          id: "sc-1",
          method: "ui/forwardShortcut",
          params: { shortcut: "Mod+K" },
        });
        const ok1 = await extPort.waitForId("sc-1");
        expect(ok1.result).toEqual({ forwarded: true });

        extPort.send({
          jsonrpc: "2.0",
          id: "sc-2",
          method: "ui.forwardShortcut",
          params: { shortcut: "Mod+Shift+D" },
        });
        const ok2 = await extPort.waitForId("sc-2");
        expect(ok2.result).toEqual({ forwarded: true });

        expect(callbackChords).toEqual(["Mod+K", "Mod+Shift+D"]);
        expect(windowEvents).toEqual(["Mod+K", "Mod+Shift+D"]);

        for (const [idx, badShortcut] of ["Mod+W", "Ctrl+C", "a"].entries()) {
          const reqId = `sc-bad-${idx}`;
          extPort.send({
            jsonrpc: "2.0",
            id: reqId,
            method: "ui/forwardShortcut",
            params: { shortcut: badShortcut },
          });
          const badEnv = await extPort.waitForId(reqId);
          expect((badEnv.error as { code?: number })?.code).toBe(-32602);
          expect(
            (badEnv.error as { data?: { code?: string } })?.data?.code,
          ).toBe("INVALID_SHORTCUT");
        }

        expect(callbackChords).toEqual(["Mod+K", "Mod+Shift+D"]);
        expect(windowEvents).toEqual(["Mod+K", "Mod+Shift+D"]);
      } finally {
        window.removeEventListener(
          "marrow:forwarded-shortcut",
          onWindowShortcut,
        );
        bridge.dispose();
      }
    });

    it("delegates workbench/queryState to snapshot-pinned entities or drift queries and enforces workbench/proposeDiff main block + host MutationProposalSheet", async () => {
      const plugin = makePlugin();
      const slot = plugin.slots[0]!;

      const listEntitiesMock = vi.fn(
        async (): Promise<EntityListPage> => ({
          snapshot_id: "42@7",
          snapshot_seq: 7,
          items: [
            {
              branch_id: 42,
              snapshot_id: "42@7",
              kind_id: "net.core.Rack",
              entity_id: "rack-42",
              intended: {
                code: "R42",
                secret_token: "vault://kv/prod/rack42_secret",
              },
              observed: { code: "R42" },
              untrusted_observed: false,
              untrusted_redacted: false,
            },
          ],
          next_cursor: null,
          truncated: false,
          scanned_rows: 1,
        }),
      );

      const listDriftMock = vi.fn(
        async (): Promise<DriftListPage> => ({
          branch_id: 42,
          truncated: false,
          items: [
            {
              drift_id: "drf-42",
              branch_id: 42,
              entity_id: "rack-42",
              kind_id: "net.core.Rack",
              field_name: "code",
              intended_value: "R42",
              observed_value: "R42-OLD",
              intended_snapshot_id: "42@7",
              observed_snapshot_id: "42@7",
              status: "open",
              severity: "warn",
              detected_snap_seq: 7,
              untrusted_observed: true,
              untrusted_redacted: false,
            },
          ],
        }),
      );

      const getEntityMock = vi.fn(
        async (): Promise<EntityRecord> => ({
          branch_id: 42,
          snapshot_id: "42@7",
          kind_id: "net.core.Rack",
          entity_id: "rack-42",
          intended: { height_u: 42 },
          observed: { height_u: 42 },
          untrusted_observed: false,
          untrusted_redacted: false,
        }),
      );

      // 1. workbench/queryState (entities via kind_id + drift via resource: "drift")
      const pairOpen = createPairedMockPorts();
      let capturedProposal: PendingMutationProposal | null = null;
      const bridgeOpen = new HostSdkBridge({
        plugin,
        slot,
        port: pairOpen.hostPort,
        context: {
          contextEpoch: 5,
          branch: makeBranchWire(),
        },
        apiClient: {
          listEntities: listEntitiesMock as never,
          listDrift: listDriftMock as never,
          getEntity: getEntityMock as never,
        },
        onRequestMutationConfirm: (proposal) => {
          capturedProposal = proposal;
        },
      });

      pairOpen.extPort.send({
        jsonrpc: "2.0",
        id: "wb-q-ent",
        method: "workbench/queryState",
        params: { kind_id: "net.core.Rack", limit: 25 },
      });
      const entEnv = await pairOpen.extPort.waitForId("wb-q-ent");
      expect(entEnv.error).toBeUndefined();
      expect(listEntitiesMock).toHaveBeenCalledWith(
        42,
        expect.objectContaining({
          kind: "net.core.Rack",
          limit: 25,
          snapshotSeq: 7,
        }),
      );
      expect(JSON.stringify(entEnv.result)).toContain("vault://…/rack42_secret");
      expect(JSON.stringify(entEnv.result)).not.toContain("kv/prod");

      pairOpen.extPort.send({
        jsonrpc: "2.0",
        id: "wb-q-drift",
        method: "workbench/queryState",
        params: { resource: "drift", kind_id: "net.core.Rack", limit: 10 },
      });
      const driftEnv = await pairOpen.extPort.waitForId("wb-q-drift");
      expect(driftEnv.error).toBeUndefined();
      expect(listDriftMock).toHaveBeenCalledWith(42);
      expect(
        (driftEnv.result as { items: unknown[] }).items,
      ).toHaveLength(1);

      // 2. workbench/proposeDiff on main (branch_id === 0) rejects with DIRECT_MAIN_WRITE_FORBIDDEN
      const pairMain = createPairedMockPorts();
      const onMainConfirm = vi.fn();
      const bridgeMain = new HostSdkBridge({
        plugin,
        slot,
        port: pairMain.hostPort,
        context: {
          contextEpoch: 2,
          branch: makeBranchWire({
            branch_id: 0,
            branch_name: "main",
            snapshot_id: "0@5",
            mode: "read_only",
          }),
        },
        onRequestMutationConfirm: onMainConfirm,
      });

      pairMain.extPort.send({
        jsonrpc: "2.0",
        id: "wb-prop-main",
        method: "workbench/proposeDiff",
        params: {
          expected_context_epoch: 2,
          expected_branch_id: 0,
          idempotency_key: "idem-wb-main",
          ops: [
            {
              op: "update",
              kind_id: "net.core.Rack",
              entity_id: "rack-42",
              fields: { height_u: 48 },
            },
          ],
        },
      });
      const mainDiffEnv = await pairMain.extPort.waitForId("wb-prop-main");
      expect(onMainConfirm).not.toHaveBeenCalled();
      expect(
        (mainDiffEnv.error as { data?: { code?: string } })?.data?.code,
      ).toBe("DIRECT_MAIN_WRITE_FORBIDDEN");
      bridgeMain.dispose();

      // 3. workbench/proposeDiff on open branch 42 opens host MutationProposalSheet and commits on operator confirm
      pairOpen.extPort.send({
        jsonrpc: "2.0",
        id: "wb-prop-open",
        method: "workbench/proposeDiff",
        params: {
          expected_context_epoch: 5,
          expected_branch_id: 42,
          idempotency_key: "idem-wb-42",
          rationale: "Upgrade rack height to 48U",
          ops: [
            {
              op: "update",
              kind_id: "net.core.Rack",
              entity_id: "rack-42",
              fields: { height_u: 48 },
            },
          ],
        },
      });

      await new Promise<void>((resolve) => {
        setTimeout(resolve, 10);
      });
      expect(capturedProposal).not.toBeNull();

      const sheetHost = document.createElement("div");
      document.body.appendChild(sheetHost);
      const sheetRoot = createRoot(sheetHost);
      const receipt: CommitMutationResponse = {
        branch_id: 42,
        snapshot_seq: 8,
        snapshot_id: "42@8",
        provenance_id: "prov-wb-42",
      };
      const commitMock = vi.fn(async () => receipt);

      await act(async () => {
        sheetRoot.render(
          <MutationProposalSheet
            proposal={capturedProposal}
            currentBranch={{
              branch_id: 42,
              name: "b/rack-plan",
              snapshot_id: "42@7",
            }}
            currentContextEpoch={5}
            onClose={() => undefined}
            commitMutationsImpl={commitMock as never}
          />,
        );
      });

      expect(document.body.textContent).toContain(
        "Confirm UI Extension Mutation",
      );
      expect(document.body.textContent).toContain(
        "Requested by net.core.rack-elevation@1.4.0",
      );

      const confirmBtn = Array.from(
        document.body.querySelectorAll<HTMLButtonElement>("button"),
      ).find((b) => b.textContent?.includes("Confirm & Stage Mutation"));
      expect(confirmBtn?.disabled).toBe(false);

      await act(async () => {
        confirmBtn?.click();
      });

      const openDiffEnv = await pairOpen.extPort.waitForId("wb-prop-open");
      expect(openDiffEnv.error).toBeUndefined();
      expect(openDiffEnv.result).toEqual({
        committed: true,
        branch_id: 42,
        snapshot_seq: 8,
        snapshot_id: "42@8",
        provenance_id: "prov-wb-42",
        context_epoch: 5,
      });

      await act(async () => {
        sheetRoot.unmount();
      });
      bridgeOpen.dispose();
    });
  });

  describe("MutationProposalSheet double CONTEXT_CHANGED guard and WCAG 2.1 AA axe-core audit", () => {
    function buildSampleProposal(
      overrides: Partial<PendingMutationProposal> = {},
    ): PendingMutationProposal {
      return {
        proposalId: "extprop-1",
        extensionId: "net.core.rack-elevation",
        extensionVersion: "1.4.0",
        extensionInstanceId: "inst-1",
        slotId: "entity.tab",
        idempotencyKey: "idem-rack-u42",
        rationale: "Assign leaf switch to U42 in Rack R-101.",
        expectedContextEpoch: 5,
        expectedBranchId: 42,
        expectedBranchName: "b/rack-plan",
        expectedSnapshotId: "42@7",
        ops: [
          {
            op: "update",
            kind_id: "net.core.Rack",
            entity_id: "0195f3a0-0000-7000-8000-000000000042",
            plane: "intended",
            fields: {
              height_u: 48,
              bmc_secret_ref: "vault://kv/prod/rack/bmc_secret",
            },
          },
        ],
        fieldDiffs: [
          {
            key: "0:net.core.Rack:rack-42:height_u",
            kindId: "net.core.Rack",
            entityId: "0195f3a0-0000-7000-8000-000000000042",
            op: "update",
            fieldName: "height_u",
            beforeValue: 42,
            afterValue: 48,
            ownerPrincipalId: "dcim-sync",
            isSecretRef: false,
          },
          {
            key: "0:net.core.Rack:rack-42:bmc_secret_ref",
            kindId: "net.core.Rack",
            entityId: "0195f3a0-0000-7000-8000-000000000042",
            op: "update",
            fieldName: "bmc_secret_ref",
            beforeValue: "vault://…/old_bmc",
            afterValue: "vault://kv/prod/rack/bmc_secret",
            isSecretRef: true,
          },
        ],
        resolveConfirm: vi.fn(),
        rejectProposal: vi.fn(),
        ...overrides,
      };
    }

    it("commits cleanly when context matches and enforces double CONTEXT_CHANGED guard on render and click", async () => {
      const host = document.createElement("div");
      document.body.appendChild(host);
      const root = createRoot(host);

      const resolveConfirm = vi.fn();
      const rejectProposal = vi.fn();
      const onCommitted = vi.fn();
      const onClose = vi.fn();
      const receipt: CommitMutationResponse = {
        branch_id: 42,
        snapshot_seq: 8,
        snapshot_id: "42@8",
        provenance_id: "prov-01",
      };
      const commitMock = vi.fn(async () => receipt);

      const matchingBranch: ProposalBranchSnapshotLike = {
        branch_id: 42,
        name: "b/rack-plan",
        snapshot_id: "42@7",
      };

      const proposal1 = buildSampleProposal({
        resolveConfirm,
        rejectProposal,
      });

      await act(async () => {
        root.render(
          <MutationProposalSheet
            proposal={proposal1}
            currentBranch={matchingBranch}
            currentContextEpoch={5}
            onClose={onClose}
            onCommitted={onCommitted}
            commitMutationsImpl={commitMock as never}
          />,
        );
      });

      expect(host.textContent).toContain(
        "Requested by net.core.rack-elevation@1.4.0",
      );
      expect(host.textContent).toContain("Owner: dcim-sync");
      expect(host.textContent).toContain("vault://…/bmc_secret");
      expect(host.textContent).not.toContain("kv/prod/rack");

      const buttons = Array.from(host.querySelectorAll("button"));
      const confirmBtn = buttons.find((b) =>
        b.textContent?.includes("Confirm & Stage Mutation"),
      );
      expect(confirmBtn?.disabled).toBe(false);

      await act(async () => {
        confirmBtn?.click();
      });

      expect(commitMock).toHaveBeenCalledTimes(1);
      expect(resolveConfirm).toHaveBeenCalledWith(receipt);
      expect(onCommitted).toHaveBeenCalledWith(receipt);
      expect(rejectProposal).not.toHaveBeenCalled();

      // Now test CONTEXT_CHANGED mid-modal (both render lock and click handler guard + clean rejection)
      commitMock.mockClear();
      const rejectMoved = vi.fn();
      const proposal2 = buildSampleProposal({
        proposalId: "extprop-2",
        rejectProposal: rejectMoved,
      });

      await act(async () => {
        root.render(
          <MutationProposalSheet
            proposal={proposal2}
            currentBranch={{
              branch_id: 42,
              name: "b/rack-plan",
              snapshot_id: "42@8",
            }}
            currentContextEpoch={6}
            onClose={onClose}
            commitMutationsImpl={commitMock as never}
          />,
        );
      });

      expect(host.textContent).toContain(
        "CONTEXT_CHANGED: The Active Branch Context changed. Check the target Branch and retry.",
      );
      const lockedConfirmBtn = Array.from(host.querySelectorAll("button")).find(
        (b) => b.textContent?.includes("Confirm & Stage Mutation"),
      );
      expect(lockedConfirmBtn?.disabled).toBe(true);

      // Even if a synthetic click is forced after removing disabled attribute in DOM, click handler guard blocks commit!
      if (lockedConfirmBtn) {
        lockedConfirmBtn.disabled = false;
        await act(async () => {
          lockedConfirmBtn.click();
        });
      }
      expect(commitMock).not.toHaveBeenCalled();

      const rejectBtn = Array.from(host.querySelectorAll("button")).find((b) =>
        b.textContent?.includes("Reject Proposal"),
      );
      await act(async () => {
        rejectBtn?.click();
      });
      expect(rejectMoved).toHaveBeenCalledWith({
        code: "CONTEXT_CHANGED",
        message:
          "CONTEXT_CHANGED: The Active Branch Context changed. Check the target Branch and retry.",
      });

      await act(async () => {
        root.unmount();
      });
    });

    async function auditProposalSheetTheme(
      theme: "light" | "dark",
      withContextChanged: boolean,
    ): Promise<void> {
      document.documentElement.setAttribute("data-theme", theme);
      document.documentElement.setAttribute("data-density", "default");

      const host = document.createElement("div");
      document.body.appendChild(host);
      const root = createRoot(host);
      const proposal = buildSampleProposal();

      await act(async () => {
        root.render(
          <MutationProposalSheet
            proposal={proposal}
            currentBranch={{
              branch_id: 42,
              name: "b/rack-plan",
              snapshot_id: withContextChanged ? "42@9" : "42@7",
            }}
            currentContextEpoch={withContextChanged ? 6 : 5}
            onClose={() => undefined}
          />,
        );
      });

      const results = await axe.run(host);
      const summary = results.violations.map(
        (v) =>
          `${v.id} (${v.impact ?? "unknown"}): ${v.help} -> ${v.nodes
            .map((n) => n.html)
            .join(" | ")}`,
      );
      expect(summary, `axe violations in ${theme} theme`).toEqual([]);
      assertRenderedContrast(host, theme);

      await act(async () => {
        root.unmount();
      });
    }

    it("passes axe-core with 0 violations and >= 4.5:1 contrast in light theme (normal + CONTEXT_CHANGED)", async () => {
      await auditProposalSheetTheme("light", false);
      await auditProposalSheetTheme("light", true);
    });

    it("passes axe-core with 0 violations and >= 4.5:1 contrast in dark theme (normal + CONTEXT_CHANGED)", async () => {
      await auditProposalSheetTheme("dark", false);
      await auditProposalSheetTheme("dark", true);
    });
  });
});
