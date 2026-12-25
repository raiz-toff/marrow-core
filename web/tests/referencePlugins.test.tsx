// @vitest-environment jsdom
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import {
  afterEach,
  beforeAll,
  describe,
  expect,
  it,
  vi,
} from "vitest";
import { MarrowApiError } from "../src/api/errors";
import type {
  BootstrapPlugin,
  BranchRecord,
  DriftListPage,
  EntityListPage,
  EntityRecord,
  NeighborhoodPage,
  PluginSlot,
} from "../src/api/types";
import { DeclarativeRenderer } from "../src/extensions/DeclarativeRenderer";
import {
  MAX_AST_NODES,
  MAX_BADGE_AST_NODES,
  constantTimeNonceEquals,
  generateHandshakeNonce,
  validateDeclarativeAst,
  type ActiveBranchContextWire,
  type HostInitContext,
  type TargetEntityWire,
} from "../src/extensions/protocol";
import {
  HostSdkBridge,
  type HostBridgeApiAdapter,
  type HostModalDescriptor,
  type HostModalResult,
  type PendingMutationProposal,
} from "../src/extensions/rpcBridge";
import { TokenSyncService } from "../src/extensions/tokenSync";
import type { AllowedForwardedShortcut } from "../src/shell/KeyboardRouter";
import { WorkbenchStore } from "../src/shell/workbenchStore";

interface NodeFs {
  existsSync(filePath: string): boolean;
  readFileSync(filePath: string, encoding: "utf8"): string;
}

interface NodePath {
  dirname(filePath: string): string;
  resolve(...segments: string[]): string;
}

const NODE_FS_MODULE = "node:fs";
const NODE_PATH_MODULE = "node:path";

let nodeFs: NodeFs;
let nodePath: NodePath;
let testsDirPath = "";

const canvasTextDraws: string[] = [];

function resolveReferencePluginFile(relativeFromTests: string): string {
  return nodePath.resolve(testsDirPath, relativeFromTests);
}

const SAMPLE_WORK_BRANCH_RECORD: BranchRecord = {
  branch_id: 42,
  name: "b/ref-plugin-verify",
  parent_branch_id: 0,
  base_snapshot_seq: 6,
  head_snapshot_seq: 9,
  last_snapshot_seq: 9,
  last_intended_seq: 9,
  last_observed_seq: 9,
  pinned_schema_bundle_id: "bndl_8f172b206a64a661",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "42@9",
};

const SAMPLE_BRANCH_WIRE: ActiveBranchContextWire = {
  branch_id: 42,
  branch_name: "b/ref-plugin-verify",
  snapshot_id: "42@9",
  snapshot_seq: 9,
  mode: "branch_write",
  can_mutate_main: false,
};

interface MockWorkerGlobalScope {
  onmessage: ((event: MessageEvent<unknown>) => void) | null;
}

interface ExtractedWebviewBundle {
  cspContent: string;
  headStyles: HTMLStyleElement[];
  bodyHtml: string;
  scriptCode: string;
  rootTheme?: string;
  rootDensity?: string;
}

function parseProfile2WebviewHtml(rawHtml: string): ExtractedWebviewBundle {
  // Assert zero hardcoded #RGB or #RRGGBB hex colors in the HTML bundle.
  expect(rawHtml).not.toMatch(/#[0-9a-fA-F]{6}\b/);
  expect(rawHtml).not.toMatch(/#[0-9a-fA-F]{3}\b/);
  expect(rawHtml).toContain('<meta http-equiv="Content-Security-Policy"');

  const parsed = new DOMParser().parseFromString(rawHtml, "text/html");
  const cspMeta = parsed.querySelector(
    'meta[http-equiv="Content-Security-Policy"]',
  );
  expect(cspMeta).not.toBeNull();
  const cspContent = cspMeta?.getAttribute("content") ?? "";
  expect(cspContent).toContain("default-src 'none'");
  expect(cspContent).toContain("connect-src 'none'");

  const scriptEl = parsed.querySelector(
    'script[nonce="__MARROW_CSP_NONCE__"]',
  );
  expect(scriptEl).not.toBeNull();
  const scriptCode = scriptEl?.textContent ?? "";
  expect(scriptCode.trim().length).toBeGreaterThan(0);

  for (const s of Array.from(parsed.querySelectorAll("script"))) {
    s.remove();
  }

  const headStyles = Array.from(parsed.head.querySelectorAll("style"));
  return {
    cspContent,
    headStyles,
    bodyHtml: parsed.body.innerHTML,
    scriptCode,
    rootTheme: parsed.documentElement.getAttribute("data-theme") ?? undefined,
    rootDensity:
      parsed.documentElement.getAttribute("data-density") ?? undefined,
  };
}

interface MountedWebviewHarness {
  container: HTMLDivElement;
  bridge: HostSdkBridge;
  tokenSync: TokenSyncService;
  workbenchStore: WorkbenchStore;
  readyPayloads: Array<{ type?: unknown; nonce?: unknown }>;
  forwardedShortcuts: AllowedForwardedShortcut[];
  proposals: PendingMutationProposal[];
  modals: Array<HostModalDescriptor & { attribution: string }>;
  cleanup: () => void;
}

function mountReferenceWebviewHarness(options: {
  rawHtml: string;
  plugin: BootstrapPlugin;
  slot: PluginSlot;
  contextEpoch?: number;
  branch?: ActiveBranchContextWire;
  targetEntity?: TargetEntityWire;
  apiClient: Partial<HostBridgeApiAdapter>;
}): MountedWebviewHarness {
  const extracted = parseProfile2WebviewHtml(options.rawHtml);
  const nonce = generateHandshakeNonce();
  const contextEpoch = options.contextEpoch ?? 3;
  const branch = options.branch ?? SAMPLE_BRANCH_WIRE;
  const instanceId = `webview-${options.plugin.id}-1`;

  const injectedHeadNodes: HTMLElement[] = [];
  for (const styleNode of extracted.headStyles) {
    const clone = document.createElement("style");
    if (styleNode.id) {
      clone.id = styleNode.id;
    }
    clone.setAttribute("data-ref-plugin-head", "true");
    clone.textContent = styleNode.textContent;
    document.head.appendChild(clone);
    injectedHeadNodes.push(clone);
  }

  if (extracted.rootTheme) {
    document.documentElement.dataset.theme = extracted.rootTheme;
  }
  if (extracted.rootDensity) {
    document.documentElement.dataset.density = extracted.rootDensity;
  }

  const container = document.createElement("div");
  container.setAttribute("data-ref-plugin-container", options.plugin.id);
  container.innerHTML = extracted.bodyHtml;
  document.body.appendChild(container);

  const tokenSync = new TokenSyncService({
    color_scheme: "light",
    density: "default",
  });
  const workbenchStore = new WorkbenchStore({
    initialBranchId: branch.branch_id,
    initialBranches: [SAMPLE_WORK_BRANCH_RECORD],
    syncHistory: false,
  });

  const channel = new MessageChannel();
  const readyPayloads: Array<{ type?: unknown; nonce?: unknown }> = [];
  const forwardedShortcuts: AllowedForwardedShortcut[] = [];
  const proposals: PendingMutationProposal[] = [];
  const modals: Array<HostModalDescriptor & { attribution: string }> = [];

  const bridge = new HostSdkBridge({
    plugin: options.plugin,
    slot: options.slot,
    instanceId,
    port: channel.port1,
    tokenSync,
    apiClient: options.apiClient,
    context: {
      contextEpoch,
      branch,
      targetEntity: options.targetEntity,
      principalCanWrite: true,
    },
    onUpdateModelContext: (pluginId, modelContext) => {
      workbenchStore.setPluginModelContext(pluginId, modelContext);
    },
    onForwardShortcut: (shortcut) => {
      forwardedShortcuts.push(shortcut);
    },
    onProposeMutation: (proposal) => {
      proposals.push(proposal);
    },
    onOpenHostModal: async (descriptor): Promise<HostModalResult> => {
      modals.push(descriptor);
      return { outcome: "confirmed" };
    },
  });

  const messageTarget = new EventTarget();
  const trackedWindowListeners: Array<{
    type: string;
    listener: EventListenerOrEventListenerObject;
    options?: boolean | AddEventListenerOptions;
  }> = [];

  let unregisterTokenPort: (() => void) | null = null;

  const parentTarget = {
    postMessage: (msg: unknown) => {
      const rec =
        typeof msg === "object" && msg !== null
          ? (msg as { type?: unknown; nonce?: unknown })
          : {};
      readyPayloads.push(rec);

      if (
        rec.type !== "marrow:ready" ||
        !constantTimeNonceEquals(nonce, rec.nonce)
      ) {
        return;
      }

      unregisterTokenPort = tokenSync.registerPort(instanceId, channel.port1);
      channel.port1.start();

      const snap = tokenSync.getSnapshot();
      const initContext: HostInitContext = {
        protocol_version: "1.0",
        extension_id: options.plugin.id,
        extension_version: options.plugin.version,
        extension_instance_id: instanceId,
        slot_id: options.slot.slot_id,
        context_epoch: contextEpoch,
        active_branch_context: branch,
        target_entity: options.targetEntity,
        granted_capabilities: [...(options.plugin.granted_capabilities ?? [])],
        design_tokens: snap.design_tokens,
        color_scheme: snap.color_scheme,
        density: snap.density,
      };

      const initEvent = new MessageEvent("message", {
        data: {
          type: "marrow:init",
          protocol: "1.0",
          nonce,
          context: initContext,
        },
      });
      Object.defineProperty(initEvent, "ports", {
        configurable: true,
        value: [channel.port2],
      });
      queueMicrotask(() => {
        messageTarget.dispatchEvent(initEvent);
      });
    },
  };

  const sandboxLocation = {
    hash: `#nonce=${nonce}`,
    href: `about:srcdoc#nonce=${nonce}`,
    origin: "null",
  };

  const sandboxWindow = new Proxy(window, {
    get(target, prop) {
      if (prop === "location") {
        return sandboxLocation;
      }
      if (prop === "parent") {
        return parentTarget;
      }
      if (prop === "devicePixelRatio") {
        return 1;
      }
      if (prop === "addEventListener") {
        return (
          type: string,
          listener: EventListenerOrEventListenerObject,
          opts?: boolean | AddEventListenerOptions,
        ) => {
          if (type === "message") {
            messageTarget.addEventListener(type, listener, opts);
          } else {
            target.addEventListener(type, listener, opts);
            trackedWindowListeners.push({ type, listener, options: opts });
          }
        };
      }
      if (prop === "removeEventListener") {
        return (
          type: string,
          listener: EventListenerOrEventListenerObject,
          opts?: boolean | AddEventListenerOptions,
        ) => {
          if (type === "message") {
            messageTarget.removeEventListener(type, listener, opts);
          } else {
            target.removeEventListener(type, listener, opts);
          }
        };
      }
      if (prop === "getComputedStyle") {
        return target.getComputedStyle.bind(target);
      }
      const value = Reflect.get(target, prop);
      return typeof value === "function" ? value.bind(target) : value;
    },
  });

  const runner = new Function("window", "document", extracted.scriptCode) as (
    win: Window,
    doc: Document,
  ) => void;
  runner(sandboxWindow, document);

  const cleanup = (): void => {
    for (const item of trackedWindowListeners.splice(0)) {
      window.removeEventListener(item.type, item.listener, item.options);
    }
    unregisterTokenPort?.();
    unregisterTokenPort = null;
    bridge.dispose();
    tokenSync.dispose();
    workbenchStore.dispose();
    try {
      channel.port1.close();
    } catch {
      // Ignore closed MessagePort errors.
    }
    try {
      channel.port2.close();
    } catch {
      // Ignore closed MessagePort errors.
    }
    for (const el of injectedHeadNodes.splice(0)) {
      el.remove();
    }
    container.remove();
  };

  return {
    container,
    bridge,
    tokenSync,
    workbenchStore,
    readyPayloads,
    forwardedShortcuts,
    proposals,
    modals,
    cleanup,
  };
}

const mountedReactRoots: Array<{ root: Root; host: HTMLElement }> = [];
const activeCleanups: Array<() => void> = [];

beforeAll(async () => {
  (
    globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;

  nodeFs = (await import(NODE_FS_MODULE)) as unknown as NodeFs;
  nodePath = (await import(NODE_PATH_MODULE)) as unknown as NodePath;
  testsDirPath = nodePath.dirname(
    decodeURIComponent(new URL(import.meta.url).pathname),
  );

  HTMLCanvasElement.prototype.getContext = (function (
    this: HTMLCanvasElement,
  ) {
    const canvas = this;
    return {
      canvas,
      fillStyle: "",
      strokeStyle: "",
      lineWidth: 1,
      globalAlpha: 1,
      font: "",
      textBaseline: "alphabetic",
      save: () => undefined,
      restore: () => undefined,
      setTransform: () => undefined,
      translate: () => undefined,
      scale: () => undefined,
      clearRect: () => undefined,
      fillRect: () => undefined,
      setLineDash: () => undefined,
      beginPath: () => undefined,
      closePath: () => undefined,
      moveTo: () => undefined,
      lineTo: () => undefined,
      quadraticCurveTo: () => undefined,
      bezierCurveTo: () => undefined,
      arc: () => undefined,
      stroke: () => undefined,
      fill: () => undefined,
      fillText: (text: string) => {
        canvasTextDraws.push(String(text));
      },
      measureText: (txt: string) => ({ width: txt.length * 8 }),
      getImageData: (_x: number, _y: number, w: number, h: number) => ({
        data: new Uint8ClampedArray(w * h * 4),
        width: w,
        height: h,
      }),
    };
  }) as unknown as typeof HTMLCanvasElement.prototype.getContext;

  const cssPaths = [
    "../src/styles/tokens.css",
    "../src/styles/primitives.css",
    "../src/styles/shell.css",
    "../src/styles/views.css",
    "../src/styles/extensions.css",
  ];
  const combinedCss = cssPaths
    .map((rel) =>
      nodeFs.readFileSync(resolveReferencePluginFile(rel), "utf8"),
    )
    .join("\n");

  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-ref-plugins-host-css", "true");
  styleEl.textContent = combinedCss;
  document.head.appendChild(styleEl);
});

afterEach(async () => {
  for (const cleanup of activeCleanups.splice(0)) {
    cleanup();
  }
  for (const mounted of mountedReactRoots.splice(0)) {
    await act(async () => {
      mounted.root.unmount();
    });
    mounted.host.remove();
  }
  canvasTextDraws.length = 0;
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.removeAttribute("data-density");
  vi.restoreAllMocks();
});

describe("First-Party Reference Plugins Integration (M6-C5)", () => {
  it("executes ipam-prefix-inspector Worker bundle against HostSdkBridge, validateDeclarativeAst, and DeclarativeRenderer", async () => {
    const workerFilePath = resolveReferencePluginFile(
      "../../examples/reference/plugins/ipam-prefix-inspector/ui/index.js",
    );
    expect(nodeFs.existsSync(workerFilePath)).toBe(true);
    const workerCode = nodeFs.readFileSync(workerFilePath, "utf8");

    const workerSelf: MockWorkerGlobalScope = { onmessage: null };
    const compileWorker = new Function("self", workerCode) as (
      scope: MockWorkerGlobalScope,
    ) => void;
    compileWorker(workerSelf);
    expect(typeof workerSelf.onmessage).toBe("function");

    const ipv4Entity: TargetEntityWire = {
      entity_id: "01950000-0000-7000-8000-000000001001",
      slug: "10.10.1.0/24",
      schema_kind: "net.ipam.Prefix",
    };
    const ipv6Entity: TargetEntityWire = {
      entity_id: "01950000-0000-7000-8000-000000001002",
      slug: "2001:db8:1::/64",
      schema_kind: "net.ipam.Prefix",
    };

    const plugin: BootstrapPlugin = {
      id: "marrow/ipam-prefix-inspector",
      version: "1.0.0",
      sdk_protocol_range: "^1.0",
      tier: "declarative_worker",
      profile: "worker",
      source: "workspace",
      base_url: "/ext/worker/marrow-ipam-prefix-inspector/",
      entry_url: "/ext/worker/marrow-ipam-prefix-inspector/index.js",
      index: "index.js",
      bundle_digest:
        "sha256:c1e9f29cc1c1b6ec9b02fb137afeb6ce054607bc08a9a06c3dcd73b640c92396",
      slots: [
        {
          slot_id: "entity.summary_card",
          target_kinds: ["net.ipam.Prefix"],
          label: "CIDR Capacity & Hierarchy",
        },
        {
          slot_id: "entity.badge",
          target_kinds: ["net.ipam.Prefix"],
          label: "Prefix Family",
        },
        {
          slot_id: "table.column_cell",
          target_kinds: ["net.ipam.Prefix"],
          label: "CIDR Cell",
        },
      ],
      clipboard_write: false,
      connect_allowlist: [],
      requested_capabilities: {
        operations: ["read_entities", "propose_mutation"],
        schema_kinds: ["net.ipam.Prefix", "net.ipam.IPAddress"],
        planes: ["intended", "observed"],
        clipboard_write: false,
      },
      granted_capabilities: ["read_entities", "propose_mutation"],
    };

    const summarySlot: PluginSlot = plugin.slots[0]!;
    const channel = new MessageChannel();
    const tokenSync = new TokenSyncService({
      color_scheme: "light",
      density: "default",
    });

    const receivedModals: Array<HostModalDescriptor & { attribution: string }> =
      [];
    const receivedProposals: PendingMutationProposal[] = [];

    const bridge = new HostSdkBridge({
      plugin,
      slot: summarySlot,
      instanceId: "worker-ipam-1",
      port: channel.port1,
      tokenSync,
      context: {
        contextEpoch: 3,
        branch: SAMPLE_BRANCH_WIRE,
        targetEntity: ipv4Entity,
        principalCanWrite: true,
      },
      apiClient: {
        getEntity: async (_branchId, kindId, entityId): Promise<EntityRecord> => ({
          branch_id: SAMPLE_BRANCH_WIRE.branch_id,
          snapshot_id: SAMPLE_BRANCH_WIRE.snapshot_id,
          kind_id: kindId,
          entity_id: entityId,
          intended: {
            vrf_id: "01950000-0000-7000-8000-000000001000",
            cidr: "10.10.1.0/24",
            role: "leaf",
            status: "active",
          },
          observed: null,
          untrusted_observed: false,
          untrusted_redacted: false,
        }),
      },
      onOpenHostModal: async (descriptor): Promise<HostModalResult> => {
        receivedModals.push(descriptor);
        return { outcome: "confirmed" };
      },
      onProposeMutation: (proposal) => {
        receivedProposals.push(proposal);
      },
    });

    const unregisterPort = tokenSync.registerPort("worker-ipam-1", channel.port1);
    channel.port1.start();

    activeCleanups.push(() => {
      unregisterPort();
      bridge.dispose();
      tokenSync.dispose();
      channel.port1.close();
      channel.port2.close();
    });

    const nonce = generateHandshakeNonce();
    const snap = tokenSync.getSnapshot();
    const initEvent = new MessageEvent("message", {
      data: {
        type: "marrow:init",
        protocol: "1.0",
        nonce,
        context: {
          protocol_version: "1.0",
          extension_id: plugin.id,
          extension_version: plugin.version,
          extension_instance_id: "worker-ipam-1",
          slot_id: summarySlot.slot_id,
          context_epoch: 3,
          active_branch_context: SAMPLE_BRANCH_WIRE,
          target_entity: ipv4Entity,
          granted_capabilities: ["read_entities", "propose_mutation"],
          design_tokens: snap.design_tokens,
          color_scheme: snap.color_scheme,
          density: snap.density,
        } satisfies HostInitContext,
      },
    });
    Object.defineProperty(initEvent, "ports", {
      configurable: true,
      value: [channel.port2],
    });
    workerSelf.onmessage!(initEvent);

    // (a) entity.badge on IPv4 10.10.1.0/24 and IPv6 2001:db8:1::/64 (<= 8 nodes).
    const ipv4BadgeAst = await bridge.sendRequest(
      "slot.render",
      {
        slot_id: "entity.badge",
        context_epoch: 3,
        active_branch_context: SAMPLE_BRANCH_WIRE,
        target_entity: ipv4Entity,
        payload: {
          intended: {
            cidr: "10.10.1.0/24",
            role: "leaf",
            status: "active",
          },
        },
      },
      50,
    );
    const ipv4BadgeCheck = validateDeclarativeAst(ipv4BadgeAst, {
      maxNodes: MAX_BADGE_AST_NODES,
    });
    expect(ipv4BadgeCheck.ok).toBe(true);
    if (ipv4BadgeCheck.ok) {
      expect(ipv4BadgeCheck.nodeCount).toBeLessThanOrEqual(8);
      expect(ipv4BadgeCheck.node.kind).toBe("badge");
      if (ipv4BadgeCheck.node.kind === "badge") {
        expect(ipv4BadgeCheck.node.label).toContain("IPv4 /24");
        expect(ipv4BadgeCheck.node.label).toContain("254 hosts");
      }
    }

    const ipv6BadgeAst = await bridge.sendRequest(
      "slot.render",
      {
        slot_id: "entity.badge",
        context_epoch: 3,
        active_branch_context: SAMPLE_BRANCH_WIRE,
        target_entity: ipv6Entity,
        payload: {
          intended: {
            cidr: "2001:db8:1::/64",
            role: "container",
            status: "active",
          },
        },
      },
      50,
    );
    const ipv6BadgeCheck = validateDeclarativeAst(ipv6BadgeAst, {
      maxNodes: MAX_BADGE_AST_NODES,
    });
    expect(ipv6BadgeCheck.ok).toBe(true);
    if (ipv6BadgeCheck.ok) {
      expect(ipv6BadgeCheck.nodeCount).toBeLessThanOrEqual(8);
      expect(ipv6BadgeCheck.node.kind).toBe("badge");
      if (ipv6BadgeCheck.node.kind === "badge") {
        expect(ipv6BadgeCheck.node.label).toContain("IPv6 /64");
        expect(ipv6BadgeCheck.node.label).toContain("1 /64");
      }
    }

    // (b) table.column_cell on field_name: "cidr".
    const cellAst = await bridge.sendRequest(
      "slot.render",
      {
        slot_id: "table.column_cell",
        context_epoch: 3,
        active_branch_context: SAMPLE_BRANCH_WIRE,
        target_entity: ipv4Entity,
        payload: {
          field_name: "cidr",
          value: "10.10.1.0/24",
          intended: {
            cidr: "10.10.1.0/24",
            role: "leaf",
            status: "active",
          },
        },
      },
      50,
    );
    const cellCheck = validateDeclarativeAst(cellAst, {
      maxNodes: MAX_AST_NODES,
    });
    expect(cellCheck.ok).toBe(true);

    // (c) entity.summary_card validated and rendered via <DeclarativeRenderer>.
    const summaryAst = await bridge.sendRequest(
      "slot.render",
      {
        slot_id: "entity.summary_card",
        context_epoch: 3,
        active_branch_context: SAMPLE_BRANCH_WIRE,
        target_entity: ipv4Entity,
        payload: {
          intended: {
            cidr: "10.10.1.0/24",
            role: "leaf",
            status: "active",
          },
        },
      },
      50,
    );
    const summaryCheck = validateDeclarativeAst(summaryAst, {
      maxNodes: MAX_AST_NODES,
    });
    expect(summaryCheck.ok).toBe(true);

    const renderedHost = document.createElement("div");
    document.body.appendChild(renderedHost);
    const reactRoot = createRoot(renderedHost);
    mountedReactRoots.push({ root: reactRoot, host: renderedHost });

    const validationFailures: string[] = [];
    const triggeredActions: string[] = [];
    await act(async () => {
      reactRoot.render(
        <DeclarativeRenderer
          ast={summaryAst}
          onAction={(actionId) => triggeredActions.push(actionId)}
          onValidationFailure={(reason) => validationFailures.push(reason)}
        />,
      );
    });

    expect(validationFailures).toEqual([]);
    expect(renderedHost.querySelector("[style]")).toBeNull();
    expect(renderedHost.textContent).toContain("10.10.1.0/24");
    expect(renderedHost.textContent).toContain("RFC1918 Private");
    expect(renderedHost.textContent).toContain("254");
    expect(renderedHost.textContent).toContain("Inspect Subnet Breakdown");
    expect(renderedHost.textContent).toContain("Propose Reserve Prefix");

    // slot.action: inspect_capacity -> replies { ok: true } within 50 ms & opens Host modal.
    const t0Modal = performance.now();
    const inspectAck = await bridge.sendRequest<{ ok: boolean }>(
      "slot.action",
      {
        slot_id: "entity.summary_card",
        action_id: "inspect_capacity",
        context_epoch: 3,
        active_branch_context: SAMPLE_BRANCH_WIRE,
        target_entity: ipv4Entity,
      },
      50,
    );
    const modalAckElapsedMs = performance.now() - t0Modal;
    expect(inspectAck).toEqual({ ok: true });
    expect(modalAckElapsedMs).toBeLessThanOrEqual(50);

    await vi.waitFor(() => {
      expect(receivedModals).toHaveLength(1);
    });
    expect(receivedModals[0]?.title).toBe("CIDR Subnet Breakdown");
    expect(receivedModals[0]?.attribution).toContain(
      "marrow/ipam-prefix-inspector@1.0.0",
    );
    expect(validateDeclarativeAst(receivedModals[0]?.body).ok).toBe(true);

    // slot.action: toggle_prefix_status -> replies { ok: true } within 50 ms & stages status diff.
    const t0Propose = performance.now();
    const proposeAck = await bridge.sendRequest<{ ok: boolean }>(
      "slot.action",
      {
        slot_id: "entity.summary_card",
        action_id: "toggle_prefix_status",
        context_epoch: 3,
        active_branch_context: SAMPLE_BRANCH_WIRE,
        target_entity: ipv4Entity,
      },
      50,
    );
    const proposeAckElapsedMs = performance.now() - t0Propose;
    expect(proposeAck).toEqual({ ok: true });
    expect(proposeAckElapsedMs).toBeLessThanOrEqual(50);

    await vi.waitFor(() => {
      expect(receivedProposals).toHaveLength(1);
    });
    const proposal = receivedProposals[0]!;
    expect(proposal.extensionId).toBe("marrow/ipam-prefix-inspector");
    expect(proposal.expectedBranchId).toBe(42);
    expect(proposal.ops).toEqual([
      {
        op: "update",
        kind_id: "net.ipam.Prefix",
        entity_id: ipv4Entity.entity_id,
        plane: "intended",
        fields: { status: "reserved" },
      },
    ]);
    expect(proposal.fieldDiffs).toEqual([
      expect.objectContaining({
        kindId: "net.ipam.Prefix",
        entityId: ipv4Entity.entity_id,
        op: "update",
        fieldName: "status",
        beforeValue: "active",
        afterValue: "reserved",
      }),
    ]);
    proposal.resolveConfirm({
      branch_id: 42,
      snapshot_seq: 10,
      snapshot_id: "42@10",
      provenance_id: "prov-ipam-1",
    });
  });

  it("mounts dcim-rack-elevation MCP Apps webview, injects --marrow-* + --wb-* tokens, renders < 400 SVG nodes, syncs selection & shortcuts, and stages 1U allocations", async () => {
    const htmlPath = resolveReferencePluginFile(
      "../../examples/reference/plugins/dcim-rack-elevation/ui/index.html",
    );
    expect(nodeFs.existsSync(htmlPath)).toBe(true);
    const rawHtml = nodeFs.readFileSync(htmlPath, "utf8");

    const rackId = "01950000-0000-7000-8000-000000002001";
    const siteId = "01950000-0000-7000-8000-000000002000";
    const leaf01Id = "01950000-0000-7000-8000-000000002010";
    const allocId = "01950000-0000-7000-8000-000000002020";

    const rackRecord: EntityRecord = {
      branch_id: 42,
      snapshot_id: "42@9",
      kind_id: "net.dcim.Rack",
      entity_id: rackId,
      intended: {
        site_id: siteId,
        name: "R01",
        u_height: 42,
        power_budget_watts: 12000,
      },
      observed: {
        measured_watts: 610,
      },
      untrusted_observed: false,
      untrusted_redacted: false,
    };

    const leafDeviceRecord: EntityRecord = {
      branch_id: 42,
      snapshot_id: "42@9",
      kind_id: "net.dcim.Device",
      entity_id: leaf01Id,
      intended: {
        rack_id: rackId,
        hostname: "leaf-01",
        role: "leaf",
        admin_state: "active",
        allocated_watts: 550,
      },
      observed: {
        oper_status: "up",
      },
      untrusted_observed: false,
      untrusted_redacted: false,
    };

    const allocationRecord: EntityRecord = {
      branch_id: 42,
      snapshot_id: "42@9",
      kind_id: "net.dcim.RackUnitAllocation",
      entity_id: allocId,
      intended: {
        rack_id: rackId,
        device_id: leaf01Id,
        face: "front",
        u_span: "[10,12)",
      },
      observed: null,
      untrusted_observed: false,
      untrusted_redacted: false,
    };

    const rackSlot: PluginSlot = {
      slot_id: "entity.tab",
      target_kinds: ["net.dcim.Rack"],
      label: "Rack Elevation",
      layout: {
        min_height_px: 420,
        max_height_px: 960,
        resizable: true,
      },
    };

    const rackPlugin: BootstrapPlugin = {
      id: "marrow/dcim-rack-elevation",
      version: "1.0.0",
      sdk_protocol_range: "^1.0",
      tier: "webview_iframe",
      profile: "profile_2",
      source: "workspace",
      base_url: "/ext/webview/marrow-dcim-rack-elevation/",
      entry_url: "/ext/webview/marrow-dcim-rack-elevation/index.html",
      index: "index.html",
      bundle_digest:
        "sha256:a70f17e2bfaff8cefcc07d42552ad92ba6a61005b0bc38729ad1ab99a0883074",
      slots: [rackSlot],
      clipboard_write: false,
      connect_allowlist: [],
      requested_capabilities: {
        operations: ["read_entities", "read_drift", "propose_mutation"],
        schema_kinds: [
          "net.dcim.Rack",
          "net.dcim.RackUnitAllocation",
          "net.dcim.Device",
        ],
        planes: ["intended", "observed"],
        clipboard_write: false,
      },
      granted_capabilities: [
        "read_entities",
        "read_drift",
        "propose_mutation",
      ],
    };

    const entitiesByKey = new Map<string, EntityRecord>([
      [`net.dcim.Rack:${rackId}`, rackRecord],
      [`net.dcim.Device:${leaf01Id}`, leafDeviceRecord],
      [`net.dcim.RackUnitAllocation:${allocId}`, allocationRecord],
    ]);

    const harness = mountReferenceWebviewHarness({
      rawHtml,
      plugin: rackPlugin,
      slot: rackSlot,
      targetEntity: {
        entity_id: rackId,
        slug: "R01",
        schema_kind: "net.dcim.Rack",
      },
      apiClient: {
        listEntities: async (_branchId, params): Promise<EntityListPage> => {
          const items =
            params.kind === "net.dcim.Rack"
              ? [rackRecord]
              : params.kind === "net.dcim.RackUnitAllocation"
                ? [allocationRecord]
                : params.kind === "net.dcim.Device"
                  ? [leafDeviceRecord]
                  : [];
          return {
            snapshot_id: SAMPLE_BRANCH_WIRE.snapshot_id,
            snapshot_seq: SAMPLE_BRANCH_WIRE.snapshot_seq,
            items,
            next_cursor: null,
            truncated: false,
            scanned_rows: items.length,
          };
        },
        listDrift: async (branchId): Promise<DriftListPage> => ({
          branch_id: branchId,
          items: [],
          truncated: false,
        }),
        getEntity: async (_branchId, kindId, entityId): Promise<EntityRecord> => {
          const match = entitiesByKey.get(`${kindId}:${entityId}`);
          if (!match) {
            throw new MarrowApiError(404, {
              code: "NOT_FOUND",
              message: "Entity not found",
            });
          }
          return match;
        },
      },
    });
    activeCleanups.push(harness.cleanup);

    expect(harness.readyPayloads).toHaveLength(1);
    expect(harness.readyPayloads[0]?.type).toBe("marrow:ready");

    await vi.waitFor(() => {
      const statusText =
        document.getElementById("status-line")?.textContent ?? "";
      expect(statusText).toContain("Loaded R01 (42U, 1 RU allocations)");
    });

    // Verify ui/initialize (profile: "mcp-app") injected <style id="__host_tokens"> with --marrow-* and --wb-*.
    const hostTokensStyle = document.getElementById("__host_tokens");
    expect(hostTokensStyle).not.toBeNull();
    expect(hostTokensStyle?.textContent).toContain("--marrow-bg-canvas");
    expect(hostTokensStyle?.textContent).toContain("--wb-bg-canvas");

    // Verify live TokenSyncService dark theme broadcast updates --marrow-bg-canvas and --wb-bg-canvas.
    harness.tokenSync.applyAndBroadcast({
      color_scheme: "dark",
      density: "compact",
    });
    await vi.waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe("dark");
      expect(hostTokensStyle?.textContent).toContain("#09090b");
    });

    // Verify <svg> renders < 400 elements with [role="graphics-symbol"].
    const svgEl = document.getElementById("rack-svg");
    expect(svgEl).not.toBeNull();
    const totalSvgElements = 1 + (svgEl?.querySelectorAll("*").length ?? 0);
    expect(totalSvgElements).toBeLessThan(400);

    const symbols = svgEl?.querySelectorAll('[role="graphics-symbol"]') ?? [];
    expect(symbols.length).toBeGreaterThan(80);

    const occupiedLeafSlot = svgEl?.querySelector(
      'g.ru-slot.is-occupied[data-face="front"][data-ru="10"][data-end-ru="11"]',
    );
    expect(occupiedLeafSlot).not.toBeNull();
    expect(occupiedLeafSlot?.getAttribute("aria-label")).toContain(
      "U10-U11 leaf-01",
    );

    // Selecting an RU updates WorkbenchStore via ui/update-model-context.
    occupiedLeafSlot!.dispatchEvent(
      new MouseEvent("click", { bubbles: true }),
    );
    await vi.waitFor(() => {
      const ctx =
        harness.workbenchStore.getSnapshot().pluginModelContext[
          "marrow/dcim-rack-elevation"
        ];
      expect(ctx).toMatchObject({
        view: "rack-elevation",
        rack_id: rackId,
        face: "front",
        selected_ru: 10,
        u_span: "[10,12)",
        device_id: leaf01Id,
        hostname: "leaf-01",
      });
    });

    // Pressing Mod+K and Escape forwards ui/forwardShortcut to Host Shell.
    const modKEvent = new KeyboardEvent("keydown", {
      key: "k",
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
    });
    window.dispatchEvent(modKEvent);
    expect(modKEvent.defaultPrevented).toBe(true);

    const escapeEvent = new KeyboardEvent("keydown", {
      key: "Escape",
      bubbles: true,
      cancelable: true,
    });
    window.dispatchEvent(escapeEvent);
    expect(escapeEvent.defaultPrevented).toBe(true);

    await vi.waitFor(() => {
      expect(harness.forwardedShortcuts).toEqual(["Mod+K", "Escape"]);
    });

    // Select free RU 15 and stage a 1U allocation via workbench/proposeDiff.
    const freeRu15 = svgEl?.querySelector(
      'g.ru-slot.is-free[data-face="front"][data-ru="15"]',
    );
    expect(freeRu15).not.toBeNull();
    freeRu15!.dispatchEvent(new MouseEvent("click", { bubbles: true }));

    await vi.waitFor(() => {
      const ctx =
        harness.workbenchStore.getSnapshot().pluginModelContext[
          "marrow/dcim-rack-elevation"
        ];
      expect(ctx).toMatchObject({
        selected_ru: 15,
        u_span: "[15,16)",
        free: true,
      });
    });

    const stageBtn = document.getElementById(
      "btn-stage-alloc",
    ) as HTMLButtonElement | null;
    expect(stageBtn).not.toBeNull();
    expect(stageBtn?.hidden).toBe(false);
    expect(stageBtn?.disabled).toBe(false);

    stageBtn!.click();

    await vi.waitFor(() => {
      expect(harness.proposals).toHaveLength(1);
    });
    const stagedProposal = harness.proposals[0]!;
    expect(stagedProposal.extensionId).toBe("marrow/dcim-rack-elevation");
    expect(stagedProposal.expectedBranchId).toBe(42);
    expect(stagedProposal.ops).toEqual([
      expect.objectContaining({
        kind_id: "net.dcim.RackUnitAllocation",
        plane: "intended",
        fields: expect.objectContaining({
          rack_id: rackId,
          device_id: leaf01Id,
          face: "front",
          u_span: "[15,16)",
        }),
      }),
    ]);

    stagedProposal.resolveConfirm({
      branch_id: 42,
      snapshot_seq: 10,
      snapshot_id: "42@10",
      provenance_id: "prov-rack-alloc-1",
    });

    await vi.waitFor(() => {
      expect(document.getElementById("status-line")?.textContent).toContain(
        "Loaded R01",
      );
    });
  });

  it("mounts topology-canvas-lens MCP Apps webview, renders <canvas> + ARIA [role='listbox'] nodes, updates model context, and proposes drain/activate", async () => {
    const htmlPath = resolveReferencePluginFile(
      "../../examples/reference/plugins/topology-canvas-lens/ui/index.html",
    );
    expect(nodeFs.existsSync(htmlPath)).toBe(true);
    const rawHtml = nodeFs.readFileSync(htmlPath, "utf8");

    const core01Id = "01950000-0000-7000-8000-000000003204";
    const spine01Id = "01950000-0000-7000-8000-000000003203";
    const leaf01Id = "01950000-0000-7000-8000-000000003202";

    const coreEndpoint: EntityRecord = {
      branch_id: 42,
      snapshot_id: "42@9",
      kind_id: "net.topology.Endpoint",
      entity_id: core01Id,
      intended: {
        interface_id: "01950000-0000-7000-8000-000000003104",
        name: "core-01",
        tier: "core",
        admin_state: "active",
      },
      observed: {
        oper_status: "up",
        lldp_remote_hint: "wan-edge-01:et-0/0/0",
      },
      untrusted_observed: false,
      untrusted_redacted: false,
    };

    const spineEndpoint: EntityRecord = {
      branch_id: 42,
      snapshot_id: "42@9",
      kind_id: "net.topology.Endpoint",
      entity_id: spine01Id,
      intended: {
        interface_id: "01950000-0000-7000-8000-000000003103",
        name: "spine-01",
        tier: "spine",
        admin_state: "active",
      },
      observed: {
        oper_status: "up",
        lldp_remote_hint: "core-01:et-0/0/4",
      },
      untrusted_observed: false,
      untrusted_redacted: false,
    };

    const leafEndpoint: EntityRecord = {
      branch_id: 42,
      snapshot_id: "42@9",
      kind_id: "net.topology.Endpoint",
      entity_id: leaf01Id,
      intended: {
        interface_id: "01950000-0000-7000-8000-000000003102",
        name: "leaf-01",
        tier: "leaf",
        admin_state: "active",
      },
      observed: {
        oper_status: "up",
        lldp_remote_hint: "spine-01:et-0/0/3",
      },
      untrusted_observed: false,
      untrusted_redacted: false,
    };

    const topologyNodes = [coreEndpoint, spineEndpoint, leafEndpoint];
    const topologyById = new Map<string, EntityRecord>(
      topologyNodes.map((item) => [item.entity_id, item]),
    );

    const topoSlot: PluginSlot = {
      slot_id: "topology.canvas",
      target_kinds: ["net.topology.Endpoint"],
      label: "Canvas Topology",
      layout: {
        min_height_px: 460,
        max_height_px: 1000,
        resizable: true,
      },
    };

    const topoPlugin: BootstrapPlugin = {
      id: "marrow/topology-canvas-lens",
      version: "1.0.0",
      sdk_protocol_range: "^1.0",
      tier: "webview_iframe",
      profile: "profile_2",
      source: "workspace",
      base_url: "/ext/webview/marrow-topology-canvas-lens/",
      entry_url: "/ext/webview/marrow-topology-canvas-lens/index.html",
      index: "index.html",
      bundle_digest:
        "sha256:0000000000000000000000000000000000000000000000000000000000000000",
      slots: [topoSlot],
      clipboard_write: false,
      connect_allowlist: [],
      requested_capabilities: {
        operations: [
          "read_entities",
          "read_relations",
          "read_drift",
          "propose_mutation",
        ],
        schema_kinds: [
          "net.topology.Endpoint",
          "net.dcim.Interface",
          "net.dcim.Device",
        ],
        planes: ["intended", "observed"],
        clipboard_write: false,
      },
      granted_capabilities: [
        "read_entities",
        "read_relations",
        "read_drift",
        "propose_mutation",
      ],
    };

    let queryNeighborhoodCalls = 0;

    const harness = mountReferenceWebviewHarness({
      rawHtml,
      plugin: topoPlugin,
      slot: topoSlot,
      targetEntity: {
        entity_id: leaf01Id,
        slug: "leaf-01",
        schema_kind: "net.topology.Endpoint",
      },
      apiClient: {
        queryNeighborhood: async (
          branchId,
          params,
        ): Promise<NeighborhoodPage> => {
          queryNeighborhoodCalls += 1;
          return {
            branch_id: branchId,
            root_kind: params.kind,
            root_id: params.entityId,
            entities: topologyNodes,
            relations: [
              {
                from_kind: "net.topology.Endpoint",
                from_id: leaf01Id,
                rel_type: "uplink",
                to_kind: "net.topology.Endpoint",
                to_id: spine01Id,
                plane: "intended",
              },
              {
                from_kind: "net.topology.Endpoint",
                from_id: spine01Id,
                rel_type: "uplink",
                to_kind: "net.topology.Endpoint",
                to_id: core01Id,
                plane: "intended",
              },
            ],
            truncated: false,
            frontier_truncated_ids: [],
          };
        },
        listDrift: async (branchId): Promise<DriftListPage> => ({
          branch_id: branchId,
          items: [],
          truncated: false,
        }),
        getEntity: async (_branchId, _kindId, entityId): Promise<EntityRecord> => {
          const found = topologyById.get(entityId);
          if (!found) {
            throw new MarrowApiError(404, {
              code: "NOT_FOUND",
              message: "Endpoint not found",
            });
          }
          return found;
        },
      },
    });
    activeCleanups.push(harness.cleanup);

    expect(harness.readyPayloads).toHaveLength(1);
    expect(harness.readyPayloads[0]?.type).toBe("marrow:ready");

    await vi.waitFor(() => {
      expect(document.getElementById("graph-stats")?.textContent).toBe(
        "3 nodes · 2 uplinks",
      );
    });
    expect(queryNeighborhoodCalls).toBeGreaterThan(0);

    // Verify ui/initialize (profile: "mcp-app") populated <style id="__host_tokens"> with --marrow-* and --wb-*.
    const hostTokensStyle = document.getElementById("__host_tokens");
    expect(hostTokensStyle).not.toBeNull();
    expect(hostTokensStyle?.textContent).toContain("--marrow-bg-canvas");
    expect(hostTokensStyle?.textContent).toContain("--wb-bg-canvas");

    // Verify <canvas> rendered and ARIA [role="listbox"] populated keyboard-accessible options.
    const canvasEl = document.getElementById(
      "topo-canvas",
    ) as HTMLCanvasElement | null;
    expect(canvasEl).not.toBeNull();
    expect(canvasEl?.width).toBeGreaterThan(0);
    expect(canvasEl?.height).toBeGreaterThan(0);
    expect(canvasTextDraws).toContain("core-01");
    expect(canvasTextDraws).toContain("spine-01");
    expect(canvasTextDraws).toContain("leaf-01");

    const listboxEl = harness.container.querySelector('[role="listbox"]');
    expect(listboxEl).not.toBeNull();
    const optionEls = Array.from(
      listboxEl!.querySelectorAll<HTMLLIElement>('[role="option"]'),
    );
    expect(optionEls).toHaveLength(3);
    expect(optionEls.map((el) => el.textContent)).toEqual([
      expect.stringContaining("core-01"),
      expect.stringContaining("spine-01"),
      expect.stringContaining("leaf-01"),
    ]);

    // Select spine-01 via keyboard ArrowUp on ARIA [role="listbox"] and verify ui/update-model-context.
    listboxEl!.dispatchEvent(
      new KeyboardEvent("keydown", {
        key: "ArrowUp",
        bubbles: true,
        cancelable: true,
      }),
    );

    await vi.waitFor(() => {
      const ctx =
        harness.workbenchStore.getSnapshot().pluginModelContext[
          "marrow/topology-canvas-lens"
        ];
      expect(ctx).toMatchObject({
        view: "topology-canvas",
        selected_endpoint_id: spine01Id,
        name: "spine-01",
        tier: "spine",
        admin_state: "active",
      });
    });

    const spineOption = listboxEl!.querySelector(
      `[role="option"][data-entity-id="${spine01Id}"]`,
    );
    expect(spineOption?.getAttribute("aria-selected")).toBe("true");

    // Click Propose Drain / Activate button -> triggers onProposeMutation via workbench/proposeDiff.
    const drainBtn = document.getElementById(
      "btn-propose-drain",
    ) as HTMLButtonElement | null;
    expect(drainBtn).not.toBeNull();
    expect(drainBtn?.disabled).toBe(false);
    drainBtn!.click();

    await vi.waitFor(() => {
      expect(harness.proposals).toHaveLength(1);
    });
    const drainProposal = harness.proposals[0]!;
    expect(drainProposal.extensionId).toBe("marrow/topology-canvas-lens");
    expect(drainProposal.expectedBranchId).toBe(42);
    expect(drainProposal.ops).toEqual([
      {
        op: "update",
        kind_id: "net.topology.Endpoint",
        entity_id: spine01Id,
        plane: "intended",
        fields: { admin_state: "drained" },
      },
    ]);
    expect(drainProposal.fieldDiffs).toEqual([
      expect.objectContaining({
        kindId: "net.topology.Endpoint",
        entityId: spine01Id,
        op: "update",
        fieldName: "admin_state",
        beforeValue: "active",
        afterValue: "drained",
      }),
    ]);

    drainProposal.resolveConfirm({
      branch_id: 42,
      snapshot_seq: 10,
      snapshot_id: "42@10",
      provenance_id: "prov-topo-drain-1",
    });

    await vi.waitFor(() => {
      expect(document.getElementById("status-text")?.textContent).toContain(
        " nodes",
      );
    });
  });
});
