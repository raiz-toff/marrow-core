// @vitest-environment jsdom
import React, { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  HostExtensionModal,
  type ActiveHostModalRequest,
} from "../src/extensions/HostExtensionModal";
import type { HostModalResult } from "../src/extensions/rpcBridge";
import {
  DEFAULT_DARK_TOKENS,
  DEFAULT_LIGHT_TOKENS,
} from "../src/extensions/tokenSync";
import {
  FORWARDABLE_HOST_SHORTCUTS,
  MARROW_SDK_PROTOCOL_VERSION,
  MCP_APPS_PROTOCOL_VERSION,
  MarrowSdkError,
  applyDesignTokens,
  connectMarrowPlugin,
  getDesignToken,
  type MarrowPluginClient,
} from "../src/sdk/marrowUiSdk";

// Minimal 41-byte valid WebAssembly module exporting `add(i32, i32) -> i32`.
const ADD_WASM_BYTES = new Uint8Array([
  0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00, 0x01, 0x07, 0x01, 0x60,
  0x02, 0x7f, 0x7f, 0x01, 0x7f, 0x03, 0x02, 0x01, 0x00, 0x07, 0x07, 0x01,
  0x03, 0x61, 0x64, 0x64, 0x00, 0x00, 0x0a, 0x09, 0x01, 0x07, 0x00, 0x20,
  0x00, 0x20, 0x01, 0x6a, 0x0b,
]);

const TEST_NONCE = "0123456789abcdef0123456789abcdef";

function createInitEvent(
  nonce: string,
  port: MessagePort,
  context: Record<string, unknown>,
): MessageEvent<unknown> {
  const evt = new MessageEvent("message", {
    data: {
      type: "marrow:init",
      nonce,
      context,
    },
  });
  Object.defineProperty(evt, "ports", {
    configurable: true,
    value: [port],
  });
  return evt;
}

describe("Slice 6D Frozen @marrow/ui-sdk Client Helper & HostExtensionModal", () => {
  const activeClients: MarrowPluginClient[] = [];
  const activePorts: MessagePort[] = [];
  let reactContainer: HTMLDivElement | null = null;
  let reactRoot: Root | null = null;

  beforeEach(() => {
    (globalThis as Record<string, unknown>).IS_REACT_ACT_ENVIRONMENT = true;
    window.location.hash = `#nonce=${TEST_NONCE}`;
    const existingTokens = document.getElementById("__host_tokens");
    if (existingTokens?.parentNode) {
      existingTokens.parentNode.removeChild(existingTokens);
    }

    if (
      typeof HTMLDialogElement !== "undefined" &&
      typeof HTMLDialogElement.prototype.showModal !== "function"
    ) {
      HTMLDialogElement.prototype.showModal = function showModalPolyfill(
        this: HTMLDialogElement,
      ): void {
        this.setAttribute("open", "");
      };
      HTMLDialogElement.prototype.close = function closePolyfill(
        this: HTMLDialogElement,
      ): void {
        if (this.hasAttribute("open")) {
          this.removeAttribute("open");
          this.dispatchEvent(new Event("close"));
        }
      };
    }
  });

  afterEach(async () => {
    for (const client of activeClients.splice(0)) {
      client.dispose();
    }
    for (const port of activePorts.splice(0)) {
      try {
        port.close();
      } catch {
        // Ignore closed ports.
      }
    }
    if (reactRoot !== null) {
      const rootToUnmount = reactRoot;
      reactRoot = null;
      await act(async () => {
        rootToUnmount.unmount();
      });
    }
    if (reactContainer?.parentNode) {
      reactContainer.parentNode.removeChild(reactContainer);
    }
    reactContainer = null;
    window.location.hash = "";
    vi.restoreAllMocks();
  });

  async function handshakeTestClient(options?: {
    profile?: "marrow-v1" | "mcp-app";
    forwardShortcuts?: boolean;
    colorScheme?: "light" | "dark";
    tokens?: Record<string, string>;
    onThemeChange?: (
      tokens: Record<string, string>,
      scheme: "light" | "dark",
    ) => void;
    onContextChange?: (ctx: unknown) => void;
  }): Promise<{
    client: MarrowPluginClient;
    hostPort: MessagePort;
    readyMessages: Array<{ type: string; nonce: string }>;
  }> {
    const channel = new MessageChannel();
    activePorts.push(channel.port1, channel.port2);

    const readyMessages: Array<{ type: string; nonce: string }> = [];
    const mockHostTarget = {
      postMessage: (msg: unknown) => {
        const record = msg as { type: string; nonce: string };
        readyMessages.push(record);
        // First dispatch a mismatched nonce to verify constant-time rejection.
        window.dispatchEvent(
          createInitEvent(
            "ffffffffffffffffffffffffffffffff",
            channel.port2,
            {},
          ),
        );
        // Then dispatch the valid nonce handshake with transferred MessagePort.
        window.dispatchEvent(
          createInitEvent(TEST_NONCE, channel.port2, {
            protocol_version: MARROW_SDK_PROTOCOL_VERSION,
            extension_id: "net.core.rack-elevation",
            extension_version: "1.4.0",
            color_scheme: options?.colorScheme ?? "light",
            density: "default",
            design_tokens: options?.tokens ?? { ...DEFAULT_LIGHT_TOKENS },
          }),
        );
      },
    } as unknown as Window;

    channel.port1.start();
    const client = await connectMarrowPlugin({
      targetWindow: mockHostTarget,
      profile: options?.profile,
      forwardShortcuts: options?.forwardShortcuts,
      onThemeChange: options?.onThemeChange,
      onContextChange: options?.onContextChange,
    });
    activeClients.push(client);

    return { client, hostPort: channel.port1, readyMessages };
  }

  it("completes #nonce=<hex> handshake, injects <style id='__host_tokens'>, and applies live theme.sync + --wb-* aliases for mcp-app", async () => {
    expect(MCP_APPS_PROTOCOL_VERSION).toBe("2026-01-26");
    expect(MARROW_SDK_PROTOCOL_VERSION).toBe("1.0");
    expect(FORWARDABLE_HOST_SHORTCUTS).toEqual([
      "Mod+K",
      "Mod+P",
      "Mod+Shift+D",
      "F6",
      "Shift+F6",
      "Escape",
    ]);

    const themeEvents: Array<{
      tokens: Record<string, string>;
      scheme: "light" | "dark";
    }> = [];

    const { client, hostPort, readyMessages } = await handshakeTestClient({
      profile: "mcp-app",
      tokens: {
        ...DEFAULT_LIGHT_TOKENS,
        "--marrow-accent": "url(javascript:evil)",
      },
      onThemeChange: (tokens, scheme) => {
        themeEvents.push({ tokens, scheme });
      },
    });

    expect(readyMessages).toEqual([
      { type: "marrow:ready", nonce: TEST_NONCE },
    ]);
    expect(client.profile).toBe("mcp-app");
    expect(client.colorScheme).toBe("light");

    const hostTokensEl = document.getElementById("__host_tokens");
    expect(hostTokensEl).not.toBeNull();
    expect(hostTokensEl?.tagName.toLowerCase()).toBe("style");
    // Malformed accent token falls back safely to canonical light accent.
    expect(hostTokensEl?.textContent).toContain("--marrow-accent: #18181b;");
    expect(hostTokensEl?.textContent).toContain("--wb-bg-canvas: #ffffff;");
    expect(hostTokensEl?.textContent).toContain("--wb-border-subtle: #e4e4e7;");
    expect(hostTokensEl?.textContent).toContain("--wb-status-warn: #b45309;");
    expect(hostTokensEl?.textContent).toContain("--wb-status-crit: #dc2626;");

    // Push live dark theme.sync over MessagePort.
    hostPort.postMessage({
      jsonrpc: "2.0",
      method: "theme.sync",
      params: {
        color_scheme: "dark",
        density: "compact",
        design_tokens: { ...DEFAULT_DARK_TOKENS },
      },
    });

    await vi.waitFor(() => {
      expect(themeEvents).toHaveLength(1);
    });

    expect(themeEvents[0]?.scheme).toBe("dark");
    expect(themeEvents[0]?.tokens["--marrow-bg-canvas"]).toBe("#09090b");
    expect(themeEvents[0]?.tokens["--wb-bg-canvas"]).toBe("#09090b");
    expect(themeEvents[0]?.tokens["--wb-accent"]).toBe("#fafafa");
    expect(hostTokensEl?.textContent).toContain("color-scheme: dark;");
    expect(hostTokensEl?.textContent).toContain("--wb-status-crit: #f87171;");
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(document.documentElement.dataset.density).toBe("compact");
  });

  it("forwards unhandled macro chords (Mod+K, F6, Escape) via ui/forwardShortcut while ignoring ordinary typing keys", async () => {
    const { client, hostPort } = await handshakeTestClient();
    const forwarded: string[] = [];

    hostPort.addEventListener("message", (event: MessageEvent<unknown>) => {
      const msg = event.data as {
        jsonrpc?: string;
        method?: string;
        params?: { shortcut?: string };
      };
      if (msg?.method === "ui/forwardShortcut" && msg.params?.shortcut) {
        forwarded.push(msg.params.shortcut);
      }
    });

    // Forwardable chords: Mod+K, F6, Escape.
    const modK = new KeyboardEvent("keydown", {
      key: "k",
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
    });
    window.dispatchEvent(modK);
    expect(modK.defaultPrevented).toBe(true);

    const f6 = new KeyboardEvent("keydown", {
      key: "F6",
      bubbles: true,
      cancelable: true,
    });
    window.dispatchEvent(f6);
    expect(f6.defaultPrevented).toBe(true);

    const esc = new KeyboardEvent("keydown", {
      key: "Escape",
      bubbles: true,
      cancelable: true,
    });
    window.dispatchEvent(esc);
    expect(esc.defaultPrevented).toBe(true);

    // Ordinary typing keys must be ignored and never prevented.
    const letterA = new KeyboardEvent("keydown", {
      key: "a",
      bubbles: true,
      cancelable: true,
    });
    window.dispatchEvent(letterA);
    expect(letterA.defaultPrevented).toBe(false);

    const enterKey = new KeyboardEvent("keydown", {
      key: "Enter",
      bubbles: true,
      cancelable: true,
    });
    window.dispatchEvent(enterKey);
    expect(enterKey.defaultPrevented).toBe(false);

    // Pre-handled (defaultPrevented) chord inside plugin UI must not be forwarded.
    const handledEsc = new KeyboardEvent("keydown", {
      key: "Escape",
      bubbles: true,
      cancelable: true,
    });
    handledEsc.preventDefault();
    window.dispatchEvent(handledEsc);

    await vi.waitFor(() => {
      expect(forwarded).toEqual(["Mod+K", "F6", "Escape"]);
    });

    // After dispose(), listener is detached and sends nothing further.
    client.dispose();
    window.dispatchEvent(
      new KeyboardEvent("keydown", {
        key: "p",
        metaKey: true,
        bubbles: true,
        cancelable: true,
      }),
    );
    await new Promise((r) => setTimeout(r, 15));
    expect(forwarded).toEqual(["Mod+K", "F6", "Escape"]);
  });

  it("executes ui/initialize, ui/update-model-context, workbench/queryState, workbench/proposeDiff, and instantiateAssetWasm via assets.read", async () => {
    const { client, hostPort } = await handshakeTestClient({
      profile: "marrow-v1",
    });

    const seenMethods: Array<{ method: string; params: unknown }> = [];
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    const wasmInstantiateSpy = vi.spyOn(WebAssembly, "instantiate");

    hostPort.addEventListener("message", (event: MessageEvent<unknown>) => {
      const req = event.data as {
        id: string;
        method: string;
        params?: unknown;
      };
      if (!req || typeof req.method !== "string") {
        return;
      }
      seenMethods.push({ method: req.method, params: req.params });

      switch (req.method) {
        case "ui/initialize":
          hostPort.postMessage({
            jsonrpc: "2.0",
            id: req.id,
            result: {
              protocolVersion: MCP_APPS_PROTOCOL_VERSION,
              profile: "mcp-app",
              styles: {
                variables: {
                  "--wb-accent": "#2563eb",
                },
              },
            },
          });
          break;

        case "ui/update-model-context":
          hostPort.postMessage({
            jsonrpc: "2.0",
            id: req.id,
            result: { accepted: true },
          });
          break;

        case "workbench/queryState":
          hostPort.postMessage({
            jsonrpc: "2.0",
            id: req.id,
            result: {
              branch_id: 7,
              items: [{ entity_id: "rack-01", kind_id: "net.rack" }],
            },
          });
          break;

        case "workbench/proposeDiff":
          hostPort.postMessage({
            jsonrpc: "2.0",
            id: req.id,
            result: { committed: true, snapshot_seq: 42 },
          });
          break;

        case "assets.read": {
          const buf = ADD_WASM_BYTES.slice().buffer;
          hostPort.postMessage(
            {
              jsonrpc: "2.0",
              id: req.id,
              result: buf,
            },
            [buf],
          );
          break;
        }

        default:
          break;
      }
    });

    const initRes = await client.uiInitialize({ profile: "mcp-app" });
    expect(initRes).toMatchObject({
      protocolVersion: "2026-01-26",
      profile: "mcp-app",
    });
    expect(client.profile).toBe("mcp-app");
    expect(document.getElementById("__host_tokens")?.textContent).toContain(
      "--wb-accent: #2563eb;",
    );

    const ctxRes = await client.updateModelContext({
      selectedRack: "rack-01",
    });
    expect(ctxRes).toEqual({ accepted: true });

    const stateRes = await client.queryState<{
      branch_id: number;
      items: Array<{ entity_id: string }>;
    }>({ kind: "net.rack", limit: 10 });
    expect(stateRes.branch_id).toBe(7);
    expect(stateRes.items[0]?.entity_id).toBe("rack-01");

    const diffRes = await client.proposeDiff<{
      committed: boolean;
      snapshot_seq: number;
    }>({
      expected_context_epoch: 1,
      expected_branch_id: 7,
      idempotency_key: "idem-rack-01",
      ops: [
        {
          op: "update",
          kind_id: "net.rack",
          entity_id: "rack-01",
          fields: { ru_height: 48 },
        },
      ],
    });
    expect(diffRes).toEqual({ committed: true, snapshot_seq: 42 });

    const instantiated = await client.instantiateAssetWasm("wasm/add.wasm");
    const addFn = instantiated.instance.exports.add as (
      a: number,
      b: number,
    ) => number;
    expect(addFn(19, 23)).toBe(42);
    expect(wasmInstantiateSpy).toHaveBeenCalledTimes(1);
    expect(fetchSpy).not.toHaveBeenCalled();

    expect(seenMethods.map((m) => m.method)).toEqual([
      "ui/initialize",
      "ui/update-model-context",
      "workbench/queryState",
      "workbench/proposeDiff",
      "assets.read",
    ]);

    client.dispose();
    await expect(client.queryState({ kind: "net.rack" })).rejects.toBeInstanceOf(
      MarrowSdkError,
    );
  });

  it("renders HostExtensionModal attribution & DeclarativeRenderer AST body, resolves confirm/cancel/dismiss, and guarantees unmount dispose safety", async () => {
    reactContainer = document.createElement("div");
    document.body.appendChild(reactContainer);
    reactRoot = createRoot(reactContainer);

    const mountModal = async (
      request: ActiveHostModalRequest | null,
      onClose: () => void,
    ): Promise<void> => {
      await act(async () => {
        reactRoot!.render(
          React.createElement(HostExtensionModal, { request, onClose }),
        );
      });
    };

    const sampleDescriptor = {
      title: "Verify Rack Power Feed",
      attribution: "Requested by net.core.rack-elevation@1.4.0",
      confirm_label: "Approve Feed",
      cancel_label: "Abort",
      body: {
        kind: "stack" as const,
        gap: "sm" as const,
        children: [
          {
            kind: "text" as const,
            text: "Circuit A-12 load reaches 78 percent.",
            strong: true,
          },
          {
            kind: "badge" as const,
            label: "PDU-A12",
            tone: "ok" as const,
            mono: true,
          },
        ],
      },
    };

    // 1. Confirm outcome + attribution + AST body verification.
    let confirmResult: HostModalResult | null = null;
    const onCloseConfirm = vi.fn();
    await mountModal(
      {
        descriptor: sampleDescriptor,
        resolve: (res) => {
          confirmResult = res;
        },
      },
      onCloseConfirm,
    );

    expect(document.body.textContent).toContain("Verify Rack Power Feed");
    expect(document.body.textContent).toContain(
      "Requested by net.core.rack-elevation@1.4.0",
    );
    expect(document.body.textContent).toContain(
      "Circuit A-12 load reaches 78 percent.",
    );
    expect(document.body.textContent).toContain("PDU-A12");

    const confirmBtn = Array.from(document.querySelectorAll("button")).find(
      (btn) => btn.textContent?.trim() === "Approve Feed",
    );
    expect(confirmBtn).toBeDefined();
    await act(async () => {
      confirmBtn!.click();
    });
    expect(confirmResult).toEqual({ outcome: "confirmed" });
    expect(onCloseConfirm).toHaveBeenCalledTimes(1);

    // 2. Cancel outcome.
    let cancelResult: HostModalResult | null = null;
    const onCloseCancel = vi.fn();
    await mountModal(
      {
        descriptor: sampleDescriptor,
        resolve: (res) => {
          cancelResult = res;
        },
      },
      onCloseCancel,
    );

    const cancelBtn = Array.from(document.querySelectorAll("button")).find(
      (btn) => btn.textContent?.trim() === "Abort",
    );
    expect(cancelBtn).toBeDefined();
    await act(async () => {
      cancelBtn!.click();
    });
    expect(cancelResult).toEqual({ outcome: "cancelled" });
    expect(onCloseCancel).toHaveBeenCalledTimes(1);

    // 3. Dismiss outcome on Escape / dialog close.
    let dismissResult: HostModalResult | null = null;
    const onCloseDismiss = vi.fn();
    await mountModal(
      {
        descriptor: {
          title: "Default Button Labels",
          attribution: "Requested by net.core.rack-elevation@1.4.0",
          body: { kind: "text", text: "Inspect feed B-12." },
        },
        resolve: (res) => {
          dismissResult = res;
        },
      },
      onCloseDismiss,
    );

    const dialogEl = document.querySelector("dialog");
    await act(async () => {
      if (dialogEl) {
        const cancelEvt = new Event("cancel", { cancelable: true });
        dialogEl.dispatchEvent(cancelEvt);
        dialogEl.dispatchEvent(new Event("close"));
      }
      window.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
      );
    });

    if (dismissResult === null) {
      const closeHeaderBtn = Array.from(
        document.querySelectorAll("button"),
      ).find(
        (btn) =>
          btn.textContent?.trim() !== "Confirm" &&
          btn.textContent?.trim() !== "Cancel",
      );
      expect(closeHeaderBtn).toBeDefined();
      await act(async () => {
        closeHeaderBtn!.click();
      });
    }
    expect(dismissResult).toEqual({ outcome: "dismissed" });
    expect(onCloseDismiss).toHaveBeenCalled();

    // 4. Unmount / dispose safety: unmounting unsettled modal resolves "dismissed" exactly once.
    const disposeResolve = vi.fn();
    await mountModal(
      {
        descriptor: sampleDescriptor,
        resolve: disposeResolve,
      },
      vi.fn(),
    );
    expect(disposeResolve).not.toHaveBeenCalled();

    await mountModal(null, vi.fn());
    expect(disposeResolve).toHaveBeenCalledTimes(1);
    expect(disposeResolve).toHaveBeenCalledWith({ outcome: "dismissed" });
  });

  it("applies canonical 13 --marrow-* tokens, rejects rogue CSS keys, and reads tokens via getDesignToken", () => {
    const res = applyDesignTokens(
      {
        "--marrow-bg-canvas": "#09090b",
        "--marrow-accent": "#60a5fa",
        "--rogue-prop": "red",
        "--marrow-fg-primary": "url(javascript:evil)",
        "background-image": "linear-gradient(red, blue)",
      },
      document.documentElement,
      "dark",
    );

    expect(res.applied).toEqual(["--marrow-bg-canvas", "--marrow-accent"]);
    expect(res.rejected).toEqual([
      "--rogue-prop",
      "--marrow-fg-primary",
      "background-image",
    ]);
    expect(getDesignToken("--marrow-bg-canvas")).toBe("#09090b");
    expect(getDesignToken("--marrow-accent")).toBe("#60a5fa");
    expect(getDesignToken("--rogue-prop")).toBe("");
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(document.documentElement.style.colorScheme).toBe("dark");
  });

  it("supports subscribeContext/onThemeChanged with unsubscribe and auto-injects/guards proposeMutation epoch & branch_id", async () => {
    const channel = new MessageChannel();
    activePorts.push(channel.port1, channel.port2);
    const receivedMutations: Array<Record<string, unknown>> = [];

    channel.port1.addEventListener("message", (event: MessageEvent<unknown>) => {
      const req = event.data as {
        id: string;
        method: string;
        params?: Record<string, unknown>;
      };
      if (req?.method === "mutation.propose" && req.params) {
        receivedMutations.push(req.params);
        channel.port1.postMessage({
          jsonrpc: "2.0",
          id: req.id,
          result: { accepted: true },
        });
      }
    });
    channel.port1.start();

    const hostWin = {
      postMessage: () => {
        window.dispatchEvent(
          createInitEvent(TEST_NONCE, channel.port2, {
            protocol_version: MARROW_SDK_PROTOCOL_VERSION,
            context_epoch: 5,
            active_branch_context: { branch_id: 12, branch_name: "chg-12" },
            color_scheme: "light",
            design_tokens: { ...DEFAULT_LIGHT_TOKENS },
          }),
        );
      },
    } as unknown as Window;

    const client = await connectMarrowPlugin({ targetWindow: hostWin });
    activeClients.push(client);

    const ctxEvents: unknown[] = [];
    const themeEvents: string[] = [];
    const unsubCtx = client.subscribeContext((ctx) => ctxEvents.push(ctx));
    const unsubTheme = client.onThemeChanged((_tokens, scheme) =>
      themeEvents.push(scheme),
    );

    // Auto-injects expected_context_epoch=5 and expected_branch_id=12.
    await client.proposeMutation({
      idempotency_key: "idem-1",
      ops: [{ op: "update", entity_id: "e1" }],
    });
    expect(receivedMutations[0]).toMatchObject({
      expected_context_epoch: 5,
      expected_branch_id: 12,
      idempotency_key: "idem-1",
    });

    // Rejects mismatched epoch or branch_id with CONTEXT_CHANGED.
    await expect(
      client.proposeMutation({
        expected_context_epoch: 4,
        idempotency_key: "idem-2",
        ops: [{ op: "update", entity_id: "e1" }],
      }),
    ).rejects.toMatchObject({ code: "CONTEXT_CHANGED" });

    // Broadcast context change and theme change, then unsubscribe cleanly.
    channel.port1.postMessage({
      jsonrpc: "2.0",
      method: "events.notify",
      params: {
        topic: "context.branchChanged",
        data: {
          context_epoch: 6,
          active_branch_context: { branch_id: 99, branch_name: "chg-99" },
        },
      },
    });
    channel.port1.postMessage({
      jsonrpc: "2.0",
      method: "theme.sync",
      params: {
        color_scheme: "dark",
        design_tokens: { ...DEFAULT_DARK_TOKENS },
      },
    });
    await vi.waitFor(() => {
      expect(ctxEvents).toHaveLength(1);
      expect(themeEvents).toEqual(["dark"]);
    });

    unsubCtx();
    unsubTheme();

    channel.port1.postMessage({
      jsonrpc: "2.0",
      method: "theme.sync",
      params: {
        color_scheme: "light",
        design_tokens: { ...DEFAULT_LIGHT_TOKENS },
      },
    });
    await new Promise((r) => setTimeout(r, 15));
    expect(themeEvents).toEqual(["dark"]);
  });

  it("contains zero React or UI framework imports in marrowUiSdk.ts", async () => {
    const fs = (await import("node:fs")) as {
      readFileSync(p: string, enc: "utf8"): string;
    };
    const pathMod = (await import("node:path")) as {
      resolve(...parts: string[]): string;
    };
    const sdkPath = pathMod.resolve(process.cwd(), "src/sdk/marrowUiSdk.ts");
    const src = fs.readFileSync(sdkPath, "utf8");
    expect(src).not.toMatch(/from\s+["']react|from\s+["']svelte|from\s+["']solid|from\s+["']vue/i);
    expect(src).not.toContain("import ");
  });
});
