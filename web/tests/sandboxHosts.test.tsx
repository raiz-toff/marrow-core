import axe from "axe-core";
import React, { act } from "react";
import { createRoot } from "react-dom/client";
import type { Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { BootstrapPlugin, PluginSlot } from "../src/api/types";
import {
  DeclarativeRenderer,
  DeclarativeWorkerHost,
  IframeSandboxHost,
  MutationProposalSheet,
  TokenSyncService,
  resetIframeLruForTesting,
  resetSharedWorkersForTesting,
} from "../src/extensions";
import type {
  ActiveBranchContextWire,
  DeclarativeNode,
  PendingMutationProposal,
  TargetEntityWire,
  WorkerLike,
} from "../src/extensions";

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
          `WCAG AA contrast failure (${ratio.toFixed(2)}:1 < 4.5:1) in ${theme} theme for "${text}" on <${parent.tagName.toLowerCase()} class="${parent.className}">`,
        ).toBeGreaterThanOrEqual(4.5);
        checkedCount += 1;
      }
    }
    current = walker.nextNode();
  }
  expect(checkedCount).toBeGreaterThan(10);
}

function waitMs(ms: number): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, ms);
  });
}

const SAMPLE_BRANCH: ActiveBranchContextWire = {
  branch_id: 42,
  branch_name: "b/net-rack-plan",
  snapshot_id: "42@7",
  snapshot_seq: 7,
  mode: "branch_write",
  can_mutate_main: false,
};

const SAMPLE_ENTITY: TargetEntityWire = {
  entity_id: "0195f3a0-0000-7000-8000-000000000001",
  slug: "rack-dc1-row4",
  schema_kind: "net.core.Rack",
};

function makeTierAPlugin(id = "net.core.port-summary"): BootstrapPlugin {
  return {
    id,
    version: "1.2.0",
    sdk_protocol_range: "^1.0",
    tier: "declarative_worker",
    profile: "worker",
    source: "project",
    base_url: `/ui/plugins/${id}/`,
    entry_url: `/ui/plugins/${id}/worker.js`,
    index: "worker.js",
    bundle_digest: "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    slots: [
      {
        slot_id: "entity.summary_card",
        target_kinds: ["net.core.Rack"],
        label: "Port Summary",
      },
    ],
    clipboard_write: false,
    connect_allowlist: [],
    granted_capabilities: ["read_entities", "read_drift"],
  };
}

function makeTierBPlugin(
  id = "net.core.rack-elevation",
  layout?: PluginSlot["layout"],
): { plugin: BootstrapPlugin; slot: PluginSlot } {
  const slot: PluginSlot = {
    slot_id: "entity.tab",
    target_kinds: ["net.core.Rack"],
    label: "Rack Elevation",
    layout: layout ?? {
      min_height_px: 320,
      max_height_px: 900,
      resizable: true,
    },
  };
  const plugin: BootstrapPlugin = {
    id,
    version: "1.4.0",
    sdk_protocol_range: "^1.0",
    tier: "webview_iframe",
    profile: "profile2_null_origin",
    source: "project",
    base_url: `/ui/plugins/${id}/`,
    entry_url: `/ui/plugins/${id}/index.html`,
    index: "index.html",
    bundle_digest: "sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
    slots: [slot],
    clipboard_write: false,
    connect_allowlist: [],
    granted_capabilities: ["read_entities", "propose_mutation"],
  };
  return { plugin, slot };
}

function buildAll15PrimitivesAst(): DeclarativeNode {
  return {
    kind: "stack",
    gap: "md",
    bordered: true,
    padded: true,
    children: [
      {
        kind: "row",
        gap: "sm",
        justify: "between",
        children: [
          {
            kind: "text",
            text: "Rack Telemetry Summary",
            variant: "heading",
          },
          { kind: "badge", label: "42U Active", tone: "ok" },
        ],
      },
      {
        kind: "grid",
        columns: 2,
        children: [
          { kind: "status_dot", status: "ok", label: "Power Feed A" },
          { kind: "plane_chip", plane: "intended" },
          {
            kind: "secret_pill",
            label: "SNMP Auth",
            value: "vault://kv/prod/dc1/snmp_v3_auth#a1b2c3",
          },
          {
            kind: "owner_lock",
            principal_id: "rcn_rack-inventory",
          },
        ],
      },
      { kind: "divider" },
      {
        kind: "kv_list",
        label: "Rack parameters",
        children: [
          {
            kind: "kv_item",
            label: "rack_serial",
            children: [{ kind: "mono", text: "RCK-DC1-0042" }],
          },
          {
            kind: "kv_item",
            label: "power_draw_watts",
            value: "4820 W",
          },
        ],
      },
      {
        kind: "table",
        caption: "Allocated Rack Units",
        columns: [
          { key: "unit", header: "RU", mono: true },
          { key: "device", header: "Device" },
        ],
        rows: [
          { unit: "U42", device: "tor-leaf-01" },
          { unit: "U41", device: "tor-leaf-02" },
        ],
        empty_message: "No Rack units allocated on snapshot 42@7.",
      },
      {
        kind: "row",
        gap: "sm",
        children: [
          {
            kind: "button",
            label: "Verify Allocation",
            action_id: "verify_ru",
            variant: "secondary",
          },
        ],
      },
    ],
  };
}

function dispatchWindowMessageFromSource(
  source: unknown,
  origin: string,
  data: unknown,
): void {
  const evt = new MessageEvent("message", {
    origin,
    data,
  });
  Object.defineProperty(evt, "source", {
    value: source,
    configurable: true,
  });
  window.dispatchEvent(evt);
}

function extractNonceFromSrc(src: string): string {
  const idx = src.indexOf("#nonce=");
  return idx === -1 ? "" : src.slice(idx + "#nonce=".length);
}

let mountedRoots: Array<{ root: Root; host: HTMLElement }> = [];

async function renderIntoDom(element: React.ReactElement): Promise<{
  host: HTMLElement;
  rerender: (next: React.ReactElement) => Promise<void>;
}> {
  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  mountedRoots.push({ root, host });
  await act(async () => {
    root.render(element);
  });
  return {
    host,
    rerender: async (next: React.ReactElement) => {
      await act(async () => {
        root.render(next);
      });
    },
  };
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
      measureText: (txt) => ({ width: txt.length * 8 }),
      getImageData: (_x: number, _y: number, w: number, h: number) => ({
        data: new Uint8ClampedArray(w * h * 4),
        width: w,
        height: h,
      }),
    };
  }) as unknown as typeof HTMLCanvasElement.prototype.getContext;

  const fs = (await import(NODE_FS_MODULE)) as unknown as NodeFs;
  const tokensCss = fs.readFileSync(
    resolveFromTests("../src/styles/tokens.css"),
    "utf8",
  );
  const primitivesCss = fs.readFileSync(
    resolveFromTests("../src/styles/primitives.css"),
    "utf8",
  );
  const shellCss = fs.readFileSync(
    resolveFromTests("../src/styles/shell.css"),
    "utf8",
  );
  const viewsCss = fs.readFileSync(
    resolveFromTests("../src/styles/views.css"),
    "utf8",
  );
  const extensionsCss = fs.readFileSync(
    resolveFromTests("../src/styles/extensions.css"),
    "utf8",
  );

  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-sandbox-test-styles", "true");
  styleEl.textContent = `${tokensCss}\n${primitivesCss}\n${shellCss}\n${viewsCss}\n${extensionsCss}`;
  document.head.appendChild(styleEl);
});

beforeEach(() => {
  resetSharedWorkersForTesting();
  resetIframeLruForTesting();
});

afterEach(async () => {
  for (const item of mountedRoots.splice(0, mountedRoots.length)) {
    await act(async () => {
      item.root.unmount();
    });
  }
  resetSharedWorkersForTesting();
  resetIframeLruForTesting();
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.removeAttribute("data-density");
});

describe("DeclarativeRenderer (Safeguard #1)", () => {
  it("renders all 15 closed primitives via textContent, masks secret_ref, and dispatches button actions", async () => {
    const actions: string[] = [];
    const failures: string[] = [];
    const { host } = await renderIntoDom(
      <DeclarativeRenderer
        ast={buildAll15PrimitivesAst()}
        onAction={(id) => actions.push(id)}
        onValidationFailure={(reason) => failures.push(reason)}
      />,
    );

    expect(failures).toEqual([]);
    expect(host.textContent).toContain("Rack Telemetry Summary");
    expect(host.textContent).toContain("42U Active");
    expect(host.textContent).toContain("Power Feed A");
    expect(host.textContent).toContain("Intended");
    expect(host.textContent).toContain("vault://…/snmp_v3_auth#a1b2c3");
    expect(host.textContent).not.toContain("kv/prod/dc1");
    expect(host.textContent).toContain("Owner: rcn_rack-inventory");
    expect(host.textContent).toContain("RCK-DC1-0042");
    expect(host.textContent).toContain("4820 W");
    expect(host.textContent).toContain("tor-leaf-01");
    expect(host.querySelector("hr.marrow-ext-divider")).not.toBeNull();
    expect(host.querySelector("dl.marrow-ext-kv-list")).not.toBeNull();
    expect(host.querySelector("table.marrow-table")).not.toBeNull();
    expect(host.querySelector("[style]")).toBeNull();

    const btn = Array.from(host.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Verify Allocation"),
    );
    expect(btn).toBeDefined();
    await act(async () => {
      btn?.click();
    });
    expect(actions).toEqual(["verify_ru"]);
  });

  it("rejects AST depth > 8, node count > 250, and unknown primitives without crashing React", async () => {
    let deepAst: Record<string, unknown> = { kind: "text", text: "leaf" };
    for (let depth = 0; depth < 9; depth += 1) {
      deepAst = { kind: "stack", children: [deepAst] };
    }

    const depthFailures: string[] = [];
    const { host: deepHost } = await renderIntoDom(
      <DeclarativeRenderer
        ast={deepAst}
        onValidationFailure={(reason) => depthFailures.push(reason)}
      />,
    );
    expect(deepHost.innerHTML).toBe("");
    expect(depthFailures.length).toBe(1);

    const wideChildren = Array.from({ length: 251 }, (_, idx) => ({
      kind: "text",
      text: `item-${idx}`,
    }));
    const nodeCountFailures: string[] = [];
    const { host: wideHost } = await renderIntoDom(
      <DeclarativeRenderer
        ast={{ kind: "stack", children: wideChildren }}
        onValidationFailure={(reason) => nodeCountFailures.push(reason)}
      />,
    );
    expect(wideHost.innerHTML).toBe("");
    expect(nodeCountFailures.length).toBe(1);

    const unknownFailures: string[] = [];
    const { host: unknownHost } = await renderIntoDom(
      <DeclarativeRenderer
        ast={{ kind: "raw_script_tag", src: "https://evil.example/x.js" }}
        onValidationFailure={(reason) => unknownFailures.push(reason)}
      />,
    );
    expect(unknownHost.innerHTML).toBe("");
    expect(unknownFailures.length).toBe(1);
  });
});

describe("DeclarativeWorkerHost (Shared Worker, 50ms Timeout & Circuit Breaker)", () => {
  it("reuses 1 shared Worker across multiple mounted slots for the same plugin.id and terminates on unmount", async () => {
    const plugin = makeTierAPlugin("net.core.shared-badge");
    const slot: PluginSlot = {
      slot_id: "entity.badge",
      target_kinds: ["net.core.Rack"],
    };

    let createdCount = 0;
    let terminatedCount = 0;

    const workerFactory = (): WorkerLike => {
      createdCount += 1;
      let port2: MessagePort | null = null;
      return {
        postMessage(_msg: unknown, transfer?: Transferable[]) {
          const transferred = transfer?.[0];
          if (transferred && "postMessage" in transferred) {
            port2 = transferred as MessagePort;
            port2.onmessage = (ev: MessageEvent) => {
              const req = ev.data as {
                id?: string | number;
                method?: string;
                params?: { payload?: { label?: string } };
              };
              if (req && req.method === "slot.render" && req.id !== undefined) {
                const label = req.params?.payload?.label ?? "Synced";
                port2?.postMessage({
                  jsonrpc: "2.0",
                  id: req.id,
                  result: { kind: "badge", label, tone: "ok" },
                });
              }
            };
            port2.start?.();
          }
        },
        terminate() {
          terminatedCount += 1;
          port2?.close();
        },
      };
    };

    const { host, rerender } = await renderIntoDom(
      <div>
        <DeclarativeWorkerHost
          plugin={plugin}
          slot={slot}
          contextEpoch={1}
          branch={SAMPLE_BRANCH}
          renderPayload={{ label: "Slot A" }}
          workerFactory={workerFactory}
          compact
        />
        <DeclarativeWorkerHost
          plugin={plugin}
          slot={slot}
          contextEpoch={1}
          branch={SAMPLE_BRANCH}
          renderPayload={{ label: "Slot B" }}
          workerFactory={workerFactory}
          compact
        />
      </div>,
    );

    await act(async () => {
      await waitMs(25);
    });

    expect(createdCount).toBe(1);
    expect(terminatedCount).toBe(0);
    expect(host.textContent).toContain("Slot A");
    expect(host.textContent).toContain("Slot B");

    await rerender(<div />);
    expect(terminatedCount).toBe(1);
  });

  it("enforces hard 50ms hang termination and trips 3-error/60s circuit breaker with host fallback preservation", async () => {
    const plugin = makeTierAPlugin("net.core.hanging-cell");
    const slot: PluginSlot = {
      slot_id: "table.column_cell",
      target_kinds: ["net.core.Rack"],
    };

    let terminatedCount = 0;
    const hangingWorkerFactory = (): WorkerLike => ({
      postMessage() {
        // Simulates hung infinite loop exceeding 50ms hard deadline.
      },
      terminate() {
        terminatedCount += 1;
      },
    });

    const { host, rerender } = await renderIntoDom(
      <DeclarativeWorkerHost
        plugin={plugin}
        slot={slot}
        contextEpoch={1}
        branch={SAMPLE_BRANCH}
        fallback={<span data-host-fallback="true">10.42.0.0/24</span>}
        workerFactory={hangingWorkerFactory}
      />,
    );

    await act(async () => {
      await waitMs(75);
    });
    expect(terminatedCount).toBe(1);
    expect(host.textContent).toContain("10.42.0.0/24");

    await rerender(
      <DeclarativeWorkerHost
        plugin={plugin}
        slot={slot}
        contextEpoch={2}
        branch={SAMPLE_BRANCH}
        fallback={<span data-host-fallback="true">10.42.0.0/24</span>}
        workerFactory={hangingWorkerFactory}
      />,
    );
    await act(async () => {
      await waitMs(75);
    });
    expect(terminatedCount).toBe(2);

    await rerender(
      <DeclarativeWorkerHost
        plugin={plugin}
        slot={slot}
        contextEpoch={3}
        branch={SAMPLE_BRANCH}
        fallback={<span data-host-fallback="true">10.42.0.0/24</span>}
        workerFactory={hangingWorkerFactory}
      />,
    );
    await act(async () => {
      await waitMs(75);
    });
    expect(terminatedCount).toBe(3);
    expect(host.textContent).toContain("10.42.0.0/24");
    expect(host.textContent).toContain(
      "UI Extension net.core.hanging-cell stopped",
    );

    const { host: bannerHost } = await renderIntoDom(
      <DeclarativeWorkerHost
        plugin={plugin}
        slot={{ slot_id: "entity.summary_card" }}
        contextEpoch={4}
        branch={SAMPLE_BRANCH}
        workerFactory={hangingWorkerFactory}
      />,
    );
    expect(bannerHost.textContent).toContain(
      "UI Extension net.core.hanging-cell stopped after repeated errors. The host view stays active.",
    );
  });

  it("counts oversized AST responses (> 8 nodes on entity.badge) toward the 3-error circuit breaker", async () => {
    const plugin = makeTierAPlugin("net.core.noisy-badge");
    const badgeSlot: PluginSlot = {
      slot_id: "entity.badge",
      target_kinds: ["net.core.Rack"],
    };

    const oversizedBadgeAst = {
      kind: "row",
      children: Array.from({ length: 10 }, (_, idx) => ({
        kind: "badge",
        label: `B${idx}`,
      })),
    };

    const noisyFactory = (): WorkerLike => {
      let port2: MessagePort | null = null;
      return {
        postMessage(_msg: unknown, transfer?: Transferable[]) {
          const transferred = transfer?.[0];
          if (transferred && "postMessage" in transferred) {
            port2 = transferred as MessagePort;
            port2.onmessage = (ev: MessageEvent) => {
              const req = ev.data as { id?: number | string; method?: string };
              if (req && req.method === "slot.render" && req.id !== undefined) {
                port2?.postMessage({
                  jsonrpc: "2.0",
                  id: req.id,
                  result: oversizedBadgeAst,
                });
              }
            };
            port2.start?.();
          }
        },
        terminate() {
          port2?.close();
        },
      };
    };

    const { host, rerender } = await renderIntoDom(
      <DeclarativeWorkerHost
        plugin={plugin}
        slot={badgeSlot}
        contextEpoch={1}
        branch={SAMPLE_BRANCH}
        workerFactory={noisyFactory}
      />,
    );
    await act(async () => {
      await waitMs(20);
    });
    expect(host.textContent).not.toContain("B0");

    await rerender(
      <DeclarativeWorkerHost
        plugin={plugin}
        slot={badgeSlot}
        contextEpoch={2}
        branch={SAMPLE_BRANCH}
        workerFactory={noisyFactory}
      />,
    );
    await act(async () => {
      await waitMs(20);
    });

    await rerender(
      <DeclarativeWorkerHost
        plugin={plugin}
        slot={badgeSlot}
        contextEpoch={3}
        branch={SAMPLE_BRANCH}
        workerFactory={noisyFactory}
      />,
    );
    await act(async () => {
      await waitMs(20);
    });

    expect(host.textContent).toContain(
      "UI Extension net.core.noisy-badge stopped after repeated errors. The host view stays active.",
    );
  });
});

describe("IframeSandboxHost (Safeguard #2, Nonce Handshake, LRU=3 & WCAG 2.1.2)", () => {
  it("mounts strict sandbox without allow-same-origin, rejects cross-frame/wrong-origin/wrong-nonce spoofing within <= 5 strikes", async () => {
    const { plugin, slot } = makeTierBPlugin("net.core.spoof-target");
    const { host } = await renderIntoDom(
      <IframeSandboxHost
        plugin={plugin}
        slot={slot}
        contextEpoch={1}
        branch={SAMPLE_BRANCH}
        targetEntity={SAMPLE_ENTITY}
      />,
    );

    const iframe = host.querySelector("iframe.marrow-ext-iframe") as HTMLIFrameElement;
    expect(iframe).not.toBeNull();
    expect(iframe.getAttribute("sandbox")).toBe("allow-scripts");
    expect(iframe.getAttribute("sandbox")).not.toContain("allow-same-origin");
    expect(iframe.getAttribute("sandbox")).not.toContain("allow-forms");
    expect(iframe.getAttribute("referrerpolicy")).toBe("no-referrer");

    const realNonce = extractNonceFromSrc(iframe.getAttribute("src") ?? "");
    expect(realNonce.length).toBeGreaterThanOrEqual(16);

    const postSpy = vi.spyOn(iframe.contentWindow!, "postMessage");

    // Cross-frame spoof (wrong event.source) is ignored without consuming strikes.
    await act(async () => {
      dispatchWindowMessageFromSource(
        { fakeWindow: true },
        "null",
        { type: "marrow:ready", nonce: realNonce },
      );
    });
    expect(postSpy).not.toHaveBeenCalled();

    // 2 wrong-origin strikes + 3 wrong-nonce strikes from iframe.contentWindow => 5 strikes total -> cut off!
    await act(async () => {
      dispatchWindowMessageFromSource(
        iframe.contentWindow,
        "https://evil.example",
        { type: "marrow:ready", nonce: realNonce },
      );
      dispatchWindowMessageFromSource(
        iframe.contentWindow,
        "https://evil.example",
        { type: "marrow:ready", nonce: realNonce },
      );
      dispatchWindowMessageFromSource(
        iframe.contentWindow,
        "null",
        { type: "marrow:ready", nonce: "00000000000000000000000000000000" },
      );
      dispatchWindowMessageFromSource(
        iframe.contentWindow,
        "null",
        { type: "marrow:ready", nonce: "11111111111111111111111111111111" },
      );
      dispatchWindowMessageFromSource(
        iframe.contentWindow,
        "null",
        { type: "marrow:ready", nonce: "22222222222222222222222222222222" },
      );
    });

    expect(postSpy).not.toHaveBeenCalled();
    expect(host.querySelector("iframe.marrow-ext-iframe")).toBeNull();
    expect(host.textContent).toContain("Handshake rejected");
  });

  it("completes marrow:ready -> marrow:init MessagePort transfer and clamps ui.resize strictly to numeric bounds", async () => {
    const { plugin, slot } = makeTierBPlugin("net.core.rack-elevation", {
      min_height_px: 280,
      max_height_px: 900,
      resizable: true,
    });
    const tokenSync = new TokenSyncService();

    const { host } = await renderIntoDom(
      <IframeSandboxHost
        plugin={plugin}
        slot={slot}
        contextEpoch={5}
        branch={SAMPLE_BRANCH}
        targetEntity={SAMPLE_ENTITY}
        tokenSync={tokenSync}
      />,
    );

    const viewport = host.querySelector(
      '[data-ext-frame-viewport="true"]',
    ) as HTMLElement;
    const iframe = host.querySelector(
      "iframe.marrow-ext-iframe",
    ) as HTMLIFrameElement;
    expect(viewport.style.getPropertyValue("--ext-frame-height")).toBe("280px");

    const nonce = extractNonceFromSrc(iframe.getAttribute("src") ?? "");
    let capturedInit: unknown = null;
    let pluginPort: MessagePort | null = null;

    vi.spyOn(iframe.contentWindow!, "postMessage").mockImplementation(
      (message: unknown, _targetOrigin: string, transfer?: Transferable[]) => {
        capturedInit = message;
        pluginPort = (transfer?.[0] as MessagePort | undefined) ?? null;
      },
    );

    await act(async () => {
      dispatchWindowMessageFromSource(iframe.contentWindow, "null", {
        type: "marrow:ready",
        nonce,
      });
    });

    expect(capturedInit).toMatchObject({
      type: "marrow:init",
      protocol: "1.0",
      nonce,
    });
    expect(pluginPort).not.toBeNull();
    expect(host.textContent).toContain("Connected");

    const activePort = pluginPort!;
    activePort.start?.();

    // Invalid string / NaN resize attempts must be rejected and leave height at 280px.
    await act(async () => {
      activePort.postMessage({
        jsonrpc: "2.0",
        id: 1,
        method: "ui.resize",
        params: { height: "9999px; position: fixed" },
      });
      activePort.postMessage({
        jsonrpc: "2.0",
        id: 2,
        method: "ui.resize",
        params: { height: Number.NaN },
      });
      await waitMs(20);
    });
    expect(viewport.style.getPropertyValue("--ext-frame-height")).toBe("280px");

    // 99999 clamps to slot max_height_px (900px); without slot max_height_px it clamps to 2400px.
    await act(async () => {
      activePort.postMessage({
        jsonrpc: "2.0",
        id: 3,
        method: "ui.resize",
        params: { height: 99999 },
      });
      await waitMs(20);
    });
    expect(viewport.style.getPropertyValue("--ext-frame-height")).toBe("900px");

    // Test global 2400px cap when slot omits max_height_px.
    const { plugin: unboundedPlugin, slot: unboundedSlot } = makeTierBPlugin(
      "net.core.full-canvas",
      { resizable: true },
    );
    const { host: host2 } = await renderIntoDom(
      <IframeSandboxHost
        plugin={unboundedPlugin}
        slot={unboundedSlot}
        contextEpoch={1}
        branch={SAMPLE_BRANCH}
      />,
    );
    const viewport2 = host2.querySelector(
      '[data-ext-frame-viewport="true"]',
    ) as HTMLElement;
    const iframe2 = host2.querySelector(
      "iframe.marrow-ext-iframe",
    ) as HTMLIFrameElement;
    const nonce2 = extractNonceFromSrc(iframe2.getAttribute("src") ?? "");
    let port2: MessagePort | null = null;
    vi.spyOn(iframe2.contentWindow!, "postMessage").mockImplementation(
      (_msg: unknown, _origin: string, transfer?: Transferable[]) => {
        port2 = (transfer?.[0] as MessagePort | undefined) ?? null;
      },
    );
    await act(async () => {
      dispatchWindowMessageFromSource(iframe2.contentWindow, "null", {
        type: "marrow:ready",
        nonce: nonce2,
      });
    });
    port2!.start?.();
    await act(async () => {
      port2!.postMessage({
        jsonrpc: "2.0",
        id: 10,
        method: "ui.resize",
        params: { height: 99999 },
      });
      await waitMs(20);
    });
    expect(viewport2.style.getPropertyValue("--ext-frame-height")).toBe(
      "2400px",
    );
  });

  it("enforces LRU=3 active iframes with Resume Frame eviction, Suspend Frame kill switch, and WCAG 2.1.2 Exit Frame Focus", async () => {
    const f1 = makeTierBPlugin("net.core.frame-1");
    const f2 = makeTierBPlugin("net.core.frame-2");
    const f3 = makeTierBPlugin("net.core.frame-3");
    const f4 = makeTierBPlugin("net.core.frame-4");

    let exitFocusCount = 0;

    const { host } = await renderIntoDom(
      <div>
        <IframeSandboxHost
          plugin={f1.plugin}
          slot={f1.slot}
          contextEpoch={1}
          branch={SAMPLE_BRANCH}
          onExitFocus={() => {
            exitFocusCount += 1;
          }}
        />
        <IframeSandboxHost
          plugin={f2.plugin}
          slot={f2.slot}
          contextEpoch={1}
          branch={SAMPLE_BRANCH}
        />
        <IframeSandboxHost
          plugin={f3.plugin}
          slot={f3.slot}
          contextEpoch={1}
          branch={SAMPLE_BRANCH}
        />
        <IframeSandboxHost
          plugin={f4.plugin}
          slot={f4.slot}
          contextEpoch={1}
          branch={SAMPLE_BRANCH}
        />
      </div>,
    );

    expect(host.querySelectorAll("iframe.marrow-ext-iframe")).toHaveLength(3);
    const frame1Section = host.querySelector(
      '[data-extension-id="net.core.frame-1"]',
    ) as HTMLElement;
    const frame2Section = host.querySelector(
      '[data-extension-id="net.core.frame-2"]',
    ) as HTMLElement;
    const frame3Section = host.querySelector(
      '[data-extension-id="net.core.frame-3"]',
    ) as HTMLElement;

    expect(frame1Section.querySelector("iframe")).toBeNull();
    expect(frame1Section.textContent).toContain("Suspended (LRU cap 3)");

    // Resuming frame-1 mounts frame-1 and evicts frame-2 (new LRU).
    const resumeBtn1 = frame1Section.querySelector(
      '[data-ext-suspend-toggle="resume"]',
    ) as HTMLButtonElement;
    await act(async () => {
      resumeBtn1.click();
    });

    expect(host.querySelectorAll("iframe.marrow-ext-iframe")).toHaveLength(3);
    expect(frame1Section.querySelector("iframe")).not.toBeNull();
    expect(frame2Section.querySelector("iframe")).toBeNull();
    expect(frame2Section.textContent).toContain("Suspended (LRU cap 3)");

    // Manual Suspend Frame kill switch on frame-3 immediately unmounts its iframe.
    const suspendBtn3 = frame3Section.querySelector(
      '[data-ext-suspend-toggle="suspend"]',
    ) as HTMLButtonElement;
    await act(async () => {
      suspendBtn3.click();
    });
    expect(frame3Section.querySelector("iframe")).toBeNull();
    expect(frame3Section.textContent).toContain("Suspended");

    // WCAG 2.1.2 Exit Frame Focus moves focus to external host sentinel and fires onExitFocus.
    const exitFocusBtn1 = frame1Section.querySelector(
      '[data-ext-exit-focus="true"]',
    ) as HTMLButtonElement;
    const sentinelBtn1 = frame1Section.querySelector(
      '[data-ext-focus-sentinel="true"]',
    ) as HTMLButtonElement;

    await act(async () => {
      exitFocusBtn1.click();
    });
    expect(document.activeElement).toBe(sentinelBtn1);
    expect(exitFocusCount).toBe(1);

    // Escape key inside frame shell restores focus to external Exit Frame Focus button.
    await act(async () => {
      const esc = new KeyboardEvent("keydown", {
        key: "Escape",
        bubbles: true,
      });
      frame1Section.dispatchEvent(esc);
    });
    expect(document.activeElement).toBe(exitFocusBtn1);
    expect(exitFocusCount).toBe(2);
  });

  it("renders native <dialog> HostExtensionModal for ui.openHostModal from both IframeSandboxHost and DeclarativeWorkerHost and resolves confirmed", async () => {
    // 1. IframeSandboxHost ui.openHostModal -> HostExtensionModal (<dialog>) -> Confirm
    const { plugin: iframePlugin, slot: iframeSlot } = makeTierBPlugin(
      "net.core.rack-elevation",
    );
    const { host: iframeHost } = await renderIntoDom(
      <IframeSandboxHost
        plugin={iframePlugin}
        slot={iframeSlot}
        contextEpoch={1}
        branch={SAMPLE_BRANCH}
        targetEntity={SAMPLE_ENTITY}
      />,
    );

    const iframe = iframeHost.querySelector(
      "iframe.marrow-ext-iframe",
    ) as HTMLIFrameElement;
    const nonce = extractNonceFromSrc(iframe.getAttribute("src") ?? "");
    let iframePort: MessagePort | null = null;
    const iframeReplies: Array<Record<string, unknown>> = [];

    vi.spyOn(iframe.contentWindow!, "postMessage").mockImplementation(
      (_message: unknown, _targetOrigin: string, transfer?: Transferable[]) => {
        const transferred = (transfer?.[0] as MessagePort | undefined) ?? null;
        if (transferred) {
          iframePort = transferred;
          iframePort.onmessage = (ev: MessageEvent) => {
            if (ev.data && typeof ev.data === "object") {
              iframeReplies.push(ev.data as Record<string, unknown>);
            }
          };
          iframePort.start?.();
        }
      },
    );

    await act(async () => {
      dispatchWindowMessageFromSource(iframe.contentWindow, "null", {
        type: "marrow:ready",
        nonce,
      });
    });
    expect(iframePort).not.toBeNull();

    await act(async () => {
      iframePort!.postMessage({
        jsonrpc: "2.0",
        id: "iframe-modal-1",
        method: "ui.openHostModal",
        params: {
          title: "Inspect Rack Power Feed",
          confirm_label: "Confirm Feed Check",
          cancel_label: "Cancel",
          body: {
            kind: "stack",
            gap: "sm",
            children: [
              {
                kind: "text",
                text: "Check redundant power feed A/B telemetry.",
              },
              {
                kind: "secret_pill",
                label: "PDU Auth",
                value: "vault://kv/prod/dc1/pdu_secret#v1",
              },
            ],
          },
        },
      });
      await waitMs(25);
    });

    const iframeDialog = document.body.querySelector("dialog");
    expect(iframeDialog).not.toBeNull();
    expect(
      document.body.querySelector('[data-testid="host-extension-modal"]'),
    ).not.toBeNull();
    expect(document.body.textContent).toContain(
      "Requested by net.core.rack-elevation@1.4.0",
    );
    expect(document.body.textContent).toContain("Inspect Rack Power Feed");
    expect(document.body.textContent).toContain(
      "Check redundant power feed A/B telemetry.",
    );
    expect(document.body.textContent).toContain("vault://…/pdu_secret");
    expect(document.body.textContent).not.toContain("kv/prod/dc1");
    expect(iframeDialog?.querySelector("[style]")).toBeNull();

    const iframeConfirmBtn = Array.from(
      document.body.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.includes("Confirm Feed Check"));
    expect(iframeConfirmBtn).toBeDefined();

    await act(async () => {
      iframeConfirmBtn?.click();
      await waitMs(25);
    });

    expect(
      document.body.querySelector('[data-testid="host-extension-modal"]'),
    ).toBeNull();
    const iframeModalReply = iframeReplies.find(
      (msg) => msg.id === "iframe-modal-1",
    );
    expect(iframeModalReply?.result).toEqual({ outcome: "confirmed" });

    // 2. DeclarativeWorkerHost ui.openHostModal -> HostExtensionModal (<dialog>) -> Confirm
    const workerPlugin = makeTierAPlugin("net.core.port-inspector");
    const workerReplies: Array<Record<string, unknown>> = [];

    const modalWorkerFactory = (): WorkerLike => {
      let port2: MessagePort | null = null;
      return {
        postMessage(_msg: unknown, transfer?: Transferable[]) {
          const transferred = transfer?.[0];
          if (transferred && "postMessage" in transferred) {
            port2 = transferred as MessagePort;
            port2.onmessage = (ev: MessageEvent) => {
              const envelope = ev.data as Record<string, unknown> | null;
              if (!envelope) {
                return;
              }
              if (
                !("method" in envelope) &&
                ("result" in envelope || "error" in envelope)
              ) {
                workerReplies.push(envelope);
                return;
              }
              if (
                envelope.method === "slot.render" &&
                envelope.id !== undefined
              ) {
                port2?.postMessage({
                  jsonrpc: "2.0",
                  id: envelope.id,
                  result: {
                    kind: "button",
                    label: "Open Port Diagnostics",
                    action_id: "open_port_diag",
                    variant: "secondary",
                  },
                });
                return;
              }
              if (
                envelope.method === "slot.action" &&
                envelope.id !== undefined
              ) {
                port2?.postMessage({
                  jsonrpc: "2.0",
                  id: envelope.id,
                  result: { ok: true },
                });
                port2?.postMessage({
                  jsonrpc: "2.0",
                  id: "worker-modal-1",
                  method: "ui.openHostModal",
                  params: {
                    title: "Port Optic Diagnostics",
                    confirm_label: "Confirm",
                    body: {
                      kind: "kv_list",
                      label: "Optic lanes",
                      children: [
                        {
                          kind: "kv_item",
                          label: "rx_power_dbm",
                          value: "-1.8 dBm",
                          mono: true,
                        },
                      ],
                    },
                  },
                });
              }
            };
            port2.start?.();
          }
        },
        terminate() {
          port2?.close();
        },
      };
    };

    const { host: workerHost } = await renderIntoDom(
      <DeclarativeWorkerHost
        plugin={workerPlugin}
        slot={workerPlugin.slots[0]!}
        contextEpoch={1}
        branch={SAMPLE_BRANCH}
        targetEntity={SAMPLE_ENTITY}
        workerFactory={modalWorkerFactory}
      />,
    );

    await act(async () => {
      await waitMs(25);
    });

    const openModalTriggerBtn = Array.from(
      workerHost.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.includes("Open Port Diagnostics"));
    expect(openModalTriggerBtn).toBeDefined();

    await act(async () => {
      openModalTriggerBtn?.click();
      await waitMs(25);
    });

    const workerDialog = document.body.querySelector("dialog");
    expect(workerDialog).not.toBeNull();
    expect(
      document.body.querySelector('[data-testid="host-extension-modal"]'),
    ).not.toBeNull();
    expect(document.body.textContent).toContain(
      "Requested by net.core.port-inspector@1.2.0",
    );
    expect(document.body.textContent).toContain("Port Optic Diagnostics");
    expect(document.body.textContent).toContain("-1.8 dBm");
    expect(workerDialog?.querySelector("[style]")).toBeNull();

    const workerConfirmBtn = Array.from(
      workerDialog!.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent?.trim() === "Confirm");
    expect(workerConfirmBtn).toBeDefined();

    await act(async () => {
      workerConfirmBtn?.click();
      await waitMs(25);
    });

    expect(
      document.body.querySelector('[data-testid="host-extension-modal"]'),
    ).toBeNull();
    const workerModalReply = workerReplies.find(
      (msg) => msg.id === "worker-modal-1",
    );
    expect(workerModalReply?.result).toEqual({ outcome: "confirmed" });
  });
});

describe("Slice 5C Sandbox Hosts & Proposal Sheet WCAG 2.1 AA axe-core Audit", () => {
  async function auditTheme(theme: "light" | "dark"): Promise<void> {
    document.documentElement.setAttribute("data-theme", theme);
    document.documentElement.setAttribute("data-density", "default");

    const tierAOk = makeTierAPlugin("net.core.a11y-ok");
    const tierAStopped = makeTierAPlugin("net.core.a11y-stopped");
    const { plugin: tierBPlugin, slot: tierBSlot } = makeTierBPlugin(
      "net.core.a11y-frame",
    );

    const okFactory = (): WorkerLike => {
      let port2: MessagePort | null = null;
      return {
        postMessage(_msg: unknown, transfer?: Transferable[]) {
          const transferred = transfer?.[0];
          if (transferred && "postMessage" in transferred) {
            port2 = transferred as MessagePort;
            port2.onmessage = (ev: MessageEvent) => {
              const req = ev.data as { id?: number | string; method?: string };
              if (req && req.method === "slot.render" && req.id !== undefined) {
                port2?.postMessage({
                  jsonrpc: "2.0",
                  id: req.id,
                  result: {
                    kind: "row",
                    gap: "sm",
                    children: [
                      { kind: "status_dot", status: "ok", label: "BGP Est." },
                      { kind: "badge", label: "AS65001", tone: "neutral" },
                    ],
                  },
                });
              }
            };
            port2.start?.();
          }
        },
        terminate() {
          port2?.close();
        },
      };
    };

    const failingFactory = (): WorkerLike => ({
      postMessage() {
        throw new Error("Simulated worker boot error");
      },
      terminate() {
        // No-op
      },
    });

    const sampleProposal: PendingMutationProposal = {
      proposalId: "ext-prop-1",
      extensionId: tierBPlugin.id,
      extensionVersion: tierBPlugin.version,
      extensionInstanceId: "iframe-net.core.a11y-frame-1",
      slotId: "entity.tab",
      expectedContextEpoch: 1,
      expectedBranchId: SAMPLE_BRANCH.branch_id,
      expectedBranchName: SAMPLE_BRANCH.branch_name,
      expectedSnapshotId: SAMPLE_BRANCH.snapshot_id,
      idempotencyKey: "idem-rack-42",
      rationale: "Assign U42 power budget",
      ops: [
        {
          op: "update",
          kind_id: "net.core.Rack",
          entity_id: SAMPLE_ENTITY.entity_id,
          plane: "intended",
          fields: { max_watts: 5000 },
        },
      ],
      fieldDiffs: [
        {
          key: "net.core.Rack:0195f3a0:max_watts",
          op: "update",
          kindId: "net.core.Rack",
          entityId: SAMPLE_ENTITY.entity_id,
          fieldName: "max_watts",
          beforeValue: 4500,
          afterValue: 5000,
          isSecretRef: false,
        },
      ],
      resolveConfirm: () => undefined,
      rejectProposal: () => undefined,
    };

    // Pre-trip 3 failures on tierAStopped so stopped banner is rendered during audit.
    const { rerender: tripRerender } = await renderIntoDom(
      <DeclarativeWorkerHost
        plugin={tierAStopped}
        slot={{ slot_id: "entity.summary_card" }}
        contextEpoch={1}
        branch={SAMPLE_BRANCH}
        workerFactory={failingFactory}
      />,
    );
    await tripRerender(
      <DeclarativeWorkerHost
        plugin={tierAStopped}
        slot={{ slot_id: "entity.summary_card" }}
        contextEpoch={2}
        branch={SAMPLE_BRANCH}
        workerFactory={failingFactory}
      />,
    );
    await tripRerender(
      <DeclarativeWorkerHost
        plugin={tierAStopped}
        slot={{ slot_id: "entity.summary_card" }}
        contextEpoch={3}
        branch={SAMPLE_BRANCH}
        workerFactory={failingFactory}
      />,
    );

    const { host } = await renderIntoDom(
      <main aria-label="Extension hosts accessibility fixture">
        <h1>UI Extension Hosts Audit</h1>
        <DeclarativeRenderer ast={buildAll15PrimitivesAst()} />
        <DeclarativeWorkerHost
          plugin={tierAOk}
          slot={{ slot_id: "entity.summary_card" }}
          contextEpoch={1}
          branch={SAMPLE_BRANCH}
          workerFactory={okFactory}
        />
        <DeclarativeWorkerHost
          plugin={tierAStopped}
          slot={{ slot_id: "entity.summary_card" }}
          contextEpoch={4}
          branch={SAMPLE_BRANCH}
          workerFactory={failingFactory}
        />
        <DeclarativeWorkerHost
          plugin={tierAStopped}
          slot={{ slot_id: "table.column_cell" }}
          contextEpoch={4}
          branch={SAMPLE_BRANCH}
          fallback={<span>10.0.0.0/24</span>}
          workerFactory={failingFactory}
          compact
        />
        <IframeSandboxHost
          plugin={tierBPlugin}
          slot={tierBSlot}
          contextEpoch={1}
          branch={SAMPLE_BRANCH}
          targetEntity={SAMPLE_ENTITY}
        />
        <MutationProposalSheet
          proposal={sampleProposal}
          currentContextEpoch={1}
          currentBranch={SAMPLE_BRANCH}
          onClose={() => undefined}
          onCommitted={() => undefined}
        />
      </main>,
    );

    await act(async () => {
      await waitMs(25);
    });

    const results = await axe.run(host, { iframes: false });
    const violations = results.violations.map(
      (v) =>
        `${v.id} (${v.impact ?? "unknown"}): ${v.help} -> ${v.nodes
          .map((n) => `${n.html} [${n.failureSummary ?? ""}]`)
          .join(" | ")}`,
    );
    expect(violations, `axe violations in ${theme} theme`).toEqual([]);
    assertRenderedContrast(host, theme);
  }

  it("passes axe.run with 0 violations and >= 4.5:1 contrast in light theme", async () => {
    await auditTheme("light");
  });

  it("passes axe.run with 0 violations and >= 4.5:1 contrast in dark theme", async () => {
    await auditTheme("dark");
  });
});
