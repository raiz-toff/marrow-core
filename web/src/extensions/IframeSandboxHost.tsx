import React from "react";
import { Button, StatusDot } from "@marrow/ui-primitives";
import type { BootstrapPlugin, PluginSlot } from "../api/types";
import "../styles/extensions.css";
import {
  HostExtensionModal,
  type ActiveHostModalRequest,
} from "./HostExtensionModal";
import {
  clampFrameHeightPx,
  constantTimeNonceEquals,
  generateHandshakeNonce,
} from "./protocol";
import type {
  ActiveBranchContextWire,
  HostInitContext,
  TargetEntityWire,
} from "./protocol";
import { HostSdkBridge } from "./rpcBridge";
import type {
  ExtensionNavigationTarget,
  HostModalResult,
  HostSdkBridgeOptions,
  PendingMutationProposal,
} from "./rpcBridge";
import type { TokenSyncService } from "./tokenSync";

export interface IframeSandboxHostProps {
  plugin: BootstrapPlugin;
  slot: PluginSlot;
  contextEpoch: number;
  branch: ActiveBranchContextWire;
  targetEntity?: TargetEntityWire;
  principalCanWrite?: boolean;
  tokenSync?: TokenSyncService;
  onProposeMutation?: (proposal: PendingMutationProposal) => void;
  onNavigate?: (target: ExtensionNavigationTarget) => void;
  onOpenHostModal?: HostSdkBridgeOptions["onOpenHostModal"];
  onUpdateModelContext?: HostSdkBridgeOptions["onUpdateModelContext"];
  onExitFocus?: () => void;
}

const MAX_ACTIVE_IFRAMES = 3;
const MAX_PRE_HANDSHAKE_STRIKES = 5;
const DEFAULT_FRAME_HEIGHT_PX = 420;

type FrameSuspendReason = null | "manual" | "lru" | "rejected";
type HandshakeStatus = "pending" | "connected" | "suspended" | "rejected";

const activeIframeLru = new Map<string, () => void>();
let iframeInstanceSeq = 0;

function activateInIframeLru(instanceId: string, onEvict: () => void): void {
  if (activeIframeLru.has(instanceId)) {
    activeIframeLru.delete(instanceId);
  }
  activeIframeLru.set(instanceId, onEvict);

  while (activeIframeLru.size > MAX_ACTIVE_IFRAMES) {
    const oldestKey = activeIframeLru.keys().next().value;
    if (oldestKey === undefined) {
      break;
    }
    const evictOldest = activeIframeLru.get(oldestKey);
    activeIframeLru.delete(oldestKey);
    evictOldest?.();
  }
}

function removeFromIframeLru(instanceId: string): void {
  activeIframeLru.delete(instanceId);
}

export function resetIframeLruForTesting(): void {
  activeIframeLru.clear();
  iframeInstanceSeq = 0;
}

function isPlainRecord(val: unknown): val is Record<string, unknown> {
  return typeof val === "object" && val !== null && !Array.isArray(val);
}

function computeInitialFrameHeight(slot: PluginSlot): number {
  const candidate = slot.layout?.min_height_px ?? DEFAULT_FRAME_HEIGHT_PX;
  const direct = clampFrameHeightPx(candidate, slot.layout);
  if (direct !== null) {
    return direct;
  }
  const relaxed = clampFrameHeightPx(candidate, {
    min_height_px: slot.layout?.min_height_px,
    max_height_px: slot.layout?.max_height_px,
  });
  return relaxed ?? DEFAULT_FRAME_HEIGHT_PX;
}

function resolveGrantedCapabilities(
  plugin: BootstrapPlugin,
  branch: ActiveBranchContextWire,
  principalCanWrite: boolean,
): string[] {
  const base = Array.isArray(plugin.granted_capabilities)
    ? [...plugin.granted_capabilities]
    : Array.isArray(plugin.requested_capabilities?.operations)
      ? [...plugin.requested_capabilities.operations]
      : ["read_entities", "read_relations", "read_drift"];
  const canWrite =
    principalCanWrite &&
    branch.branch_id !== 0 &&
    branch.mode === "branch_write";
  const filtered = canWrite
    ? base
    : base.filter((cap) => cap !== "propose_mutation");
  if (plugin.clipboard_write && !filtered.includes("clipboard_write")) {
    filtered.push("clipboard_write");
  }
  return filtered;
}

function readTokenSnapshot(tokenSync?: TokenSyncService): {
  design_tokens: Record<string, string>;
  color_scheme: "light" | "dark";
  density: "default" | "compact";
} {
  if (tokenSync) {
    return tokenSync.getSnapshot();
  }
  return {
    design_tokens: {},
    color_scheme: "light",
    density: "default",
  };
}

export function IframeSandboxHost(
  props: IframeSandboxHostProps,
): React.JSX.Element {
  const {
    plugin,
    slot,
    contextEpoch,
    branch,
    targetEntity,
    principalCanWrite = false,
    onExitFocus,
  } = props;

  const instanceIdRef = React.useRef<string>("");
  if (!instanceIdRef.current) {
    iframeInstanceSeq += 1;
    instanceIdRef.current = `iframe-${plugin.id}-${iframeInstanceSeq}`;
  }
  const instanceId = instanceIdRef.current;

  const [nonce, setNonce] = React.useState<string>(() =>
    generateHandshakeNonce(),
  );
  const [mountGeneration, setMountGeneration] = React.useState(0);
  const [suspendReason, setSuspendReason] =
    React.useState<FrameSuspendReason>(null);
  const [handshakeStatus, setHandshakeStatus] =
    React.useState<HandshakeStatus>("pending");
  const [frameHeightPx, setFrameHeightPx] = React.useState<number>(() =>
    computeInitialFrameHeight(slot),
  );
  const [activeModalRequest, setActiveModalRequest] =
    React.useState<ActiveHostModalRequest | null>(null);

  const shellRef = React.useRef<HTMLDivElement | null>(null);
  const wrapRef = React.useRef<HTMLDivElement | null>(null);
  const iframeRef = React.useRef<HTMLIFrameElement | null>(null);
  const port1Ref = React.useRef<MessagePort | null>(null);
  const bridgeRef = React.useRef<HostSdkBridge | null>(null);

  const latestPropsRef = React.useRef(props);
  latestPropsRef.current = props;

  const cleanupTransport = React.useCallback(() => {
    setActiveModalRequest(null);
    try {
      latestPropsRef.current.tokenSync?.unregisterPort(instanceId);
    } catch {
      // Ignore unregister errors.
    }
    if (bridgeRef.current) {
      try {
        const bridgeDisposable = bridgeRef.current as unknown as {
          dispose?: () => void;
        };
        bridgeDisposable.dispose?.();
      } catch {
        // Ignore bridge teardown errors.
      }
      bridgeRef.current = null;
    }
    if (port1Ref.current) {
      try {
        port1Ref.current.close();
      } catch {
        // Ignore port close errors.
      }
      port1Ref.current = null;
    }
  }, [instanceId]);

  const applyClampedViewportHeight = React.useCallback((px: number) => {
    if (
      typeof px === "number" &&
      Number.isFinite(px) &&
      px >= 120 &&
      px <= 2400
    ) {
      wrapRef.current?.style.setProperty(
        "--ext-frame-height",
        `${Math.round(px)}px`,
      );
    }
  }, []);

  // Apply Safeguard #2 validated height variable whenever mounted or resized.
  React.useEffect(() => {
    if (suspendReason === null) {
      applyClampedViewportHeight(frameHeightPx);
    }
  }, [frameHeightPx, suspendReason, applyClampedViewportHeight]);

  // Keep active bridge synchronized with branch/contextEpoch changes.
  React.useEffect(() => {
    bridgeRef.current?.updateContext({
      contextEpoch,
      branch,
      targetEntity,
      principalCanWrite,
    });
  }, [contextEpoch, branch, targetEntity, principalCanWrite]);

  // Enforce LRU=3 active frames and run nonce-guarded MessageChannel handshake.
  React.useEffect(() => {
    if (suspendReason !== null) {
      removeFromIframeLru(instanceId);
      cleanupTransport();
      return undefined;
    }

    let active = true;
    let nonceConsumed = false;
    let strikes = 0;

    setHandshakeStatus("pending");

    activateInIframeLru(instanceId, () => {
      if (!active) {
        return;
      }
      active = false;
      window.removeEventListener("message", onWindowMessage);
      cleanupTransport();
      setSuspendReason("lru");
      setHandshakeStatus("suspended");
    });

    function onWindowMessage(event: MessageEvent): void {
      if (!active || nonceConsumed) {
        return;
      }
      const targetWin = iframeRef.current?.contentWindow;
      if (!targetWin || event.source !== targetWin) {
        return;
      }

      const data = event.data;
      const validOrigin = event.origin === "null";
      const validReady =
        isPlainRecord(data) &&
        data.type === "marrow:ready" &&
        typeof data.nonce === "string" &&
        constantTimeNonceEquals(nonce, data.nonce);

      if (!validOrigin || !validReady) {
        strikes += 1;
        if (strikes >= MAX_PRE_HANDSHAKE_STRIKES) {
          active = false;
          window.removeEventListener("message", onWindowMessage);
          removeFromIframeLru(instanceId);
          cleanupTransport();
          setSuspendReason("rejected");
          setHandshakeStatus("rejected");
        }
        return;
      }

      nonceConsumed = true;
      window.removeEventListener("message", onWindowMessage);

      const channel = new MessageChannel();
      port1Ref.current = channel.port1;

      const cur = latestPropsRef.current;
      const tokenSnap = readTokenSnapshot(cur.tokenSync);
      const grantedCapabilities = resolveGrantedCapabilities(
        cur.plugin,
        cur.branch,
        cur.principalCanWrite ?? false,
      );

      const bridge = new HostSdkBridge({
        plugin: cur.plugin,
        slot: cur.slot,
        instanceId,
        port: channel.port1,
        tokenSync: cur.tokenSync,
        principalCanWrite: cur.principalCanWrite ?? false,
        getContext: () => ({
          contextEpoch: latestPropsRef.current.contextEpoch,
          branch: latestPropsRef.current.branch,
          targetEntity: latestPropsRef.current.targetEntity,
          principalCanWrite: latestPropsRef.current.principalCanWrite ?? false,
        }),
        onResize: (requestedHeight) => {
          const clamped = clampFrameHeightPx(
            requestedHeight,
            latestPropsRef.current.slot.layout,
          );
          if (clamped === null) {
            return;
          }
          setFrameHeightPx(clamped);
          applyClampedViewportHeight(clamped);
        },
        onRequestMutationConfirm: (proposal) => {
          latestPropsRef.current.onProposeMutation?.(proposal);
        },
        onNavigate: (target) => {
          latestPropsRef.current.onNavigate?.(target);
        },
        onUpdateModelContext: (pluginId, modelContext) => {
          latestPropsRef.current.onUpdateModelContext?.(pluginId, modelContext);
        },
        onOpenHostModal: (descriptor) => {
          const customOpenModal = latestPropsRef.current.onOpenHostModal;
          if (customOpenModal !== undefined) {
            return customOpenModal(descriptor);
          }
          return new Promise<HostModalResult>((resolve) => {
            setActiveModalRequest({ descriptor, resolve });
          });
        },
        onRateLimitBreach: () => {
          if (!active) {
            return;
          }
          active = false;
          removeFromIframeLru(instanceId);
          cleanupTransport();
          setSuspendReason("rejected");
          setHandshakeStatus("rejected");
        },
      });
      bridgeRef.current = bridge;

      cur.tokenSync?.registerPort(instanceId, channel.port1);
      channel.port1.start?.();

      const initContext: HostInitContext = {
        protocol_version: "1.0",
        extension_id: cur.plugin.id,
        extension_version: cur.plugin.version,
        extension_instance_id: instanceId,
        slot_id: cur.slot.slot_id,
        context_epoch: cur.contextEpoch,
        active_branch_context: cur.branch,
        target_entity: cur.targetEntity,
        granted_capabilities: grantedCapabilities,
        design_tokens: tokenSnap.design_tokens,
        color_scheme: tokenSnap.color_scheme,
        density: tokenSnap.density,
      };

      targetWin.postMessage(
        {
          type: "marrow:init",
          protocol: "1.0",
          nonce,
          context: initContext,
        },
        "*",
        [channel.port2],
      );

      setHandshakeStatus("connected");
    }

    window.addEventListener("message", onWindowMessage);

    return () => {
      active = false;
      window.removeEventListener("message", onWindowMessage);
      removeFromIframeLru(instanceId);
      cleanupTransport();
    };
  }, [
    instanceId,
    nonce,
    mountGeneration,
    suspendReason,
    cleanupTransport,
    applyClampedViewportHeight,
  ]);

  const handleSuspend = React.useCallback(() => {
    removeFromIframeLru(instanceId);
    cleanupTransport();
    setSuspendReason("manual");
    setHandshakeStatus("suspended");
  }, [instanceId, cleanupTransport]);

  const handleResume = React.useCallback(() => {
    cleanupTransport();
    setNonce(generateHandshakeNonce());
    setSuspendReason(null);
    setHandshakeStatus("pending");
    setMountGeneration((n) => n + 1);
  }, [cleanupTransport]);

  const focusExitButton = React.useCallback(() => {
    const btn = shellRef.current?.querySelector<HTMLButtonElement>(
      '[data-ext-exit-focus="true"]',
    );
    btn?.focus();
  }, []);

  const focusTrailingSentinel = React.useCallback(() => {
    const sentinel = shellRef.current?.querySelector<HTMLButtonElement>(
      '[data-ext-focus-sentinel="true"]',
    );
    sentinel?.focus();
  }, []);

  const handleExitFocusClick = React.useCallback(() => {
    focusTrailingSentinel();
    onExitFocus?.();
  }, [focusTrailingSentinel, onExitFocus]);

  const handleSentinelClick = React.useCallback(() => {
    onExitFocus?.();
  }, [onExitFocus]);

  const isFrameActive = suspendReason === null;
  const slotLabel = slot.label ?? slot.slot_id;

  const statusDotProps: {
    status: "ok" | "drift" | "error" | "muted";
    label: string;
  } =
    suspendReason === "lru"
      ? { status: "muted", label: "Suspended (LRU cap 3)" }
      : suspendReason === "manual"
        ? { status: "muted", label: "Suspended" }
        : suspendReason === "rejected" || handshakeStatus === "rejected"
          ? { status: "error", label: "Handshake rejected" }
          : handshakeStatus === "connected"
            ? { status: "ok", label: "Connected" }
            : { status: "muted", label: "Handshake pending" };

  return (
    <>
      <section
        ref={shellRef}
        className="marrow-ext-frame-shell"
        aria-label={`Extension frame ${plugin.id}`}
        data-extension-id={plugin.id}
        data-extension-slot={slot.slot_id}
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.stopPropagation();
            focusExitButton();
            onExitFocus?.();
          }
        }}
      >
        <header className="marrow-ext-frame-header">
          <div className="marrow-ext-frame-meta">
            <span className="marrow-ext-frame-id">
              {plugin.id}@{plugin.version}
            </span>
            <span className="marrow-ext-frame-slot">{slotLabel}</span>
            <StatusDot
              status={statusDotProps.status}
              label={statusDotProps.label}
            />
          </div>
          <div className="marrow-ext-frame-actions">
            <Button
              variant="ghost"
              compact
              data-ext-exit-focus="true"
              onClick={handleExitFocusClick}
            >
              Exit Frame Focus
            </Button>
            {isFrameActive ? (
              <Button
                variant="secondary"
                compact
                data-ext-suspend-toggle="suspend"
                onClick={handleSuspend}
              >
                Suspend Frame
              </Button>
            ) : (
              <Button
                variant="secondary"
                compact
                data-ext-suspend-toggle="resume"
                onClick={handleResume}
              >
                Resume Frame
              </Button>
            )}
          </div>
        </header>

        {isFrameActive ? (
          <div
            ref={wrapRef}
            className="marrow-ext-frame-viewport"
            data-ext-frame-viewport="true"
          >
            <iframe
              ref={iframeRef}
              className="marrow-ext-iframe"
              sandbox="allow-scripts"
              referrerPolicy="no-referrer"
              src={`${plugin.entry_url}#nonce=${nonce}`}
              title={`${plugin.id} (${slotLabel})`}
            />
          </div>
        ) : (
          <div className="marrow-ext-frame-suspended" role="status">
            <span>
              {suspendReason === "lru"
                ? `Suspended (LRU cap 3): Frame ${plugin.id} paused to keep 3 active frames. The host view stays active.`
                : suspendReason === "rejected"
                  ? `UI Extension ${plugin.id} stopped after invalid handshake or flood. The host view stays active.`
                  : `Frame ${plugin.id} is suspended. The host view stays active.`}
            </span>
          </div>
        )}

        <footer className="marrow-ext-frame-footer">
          <span>Host focus boundary ({plugin.id})</span>
          <Button
            variant="ghost"
            compact
            data-ext-focus-sentinel="true"
            onClick={handleSentinelClick}
          >
            Focus Host View
          </Button>
        </footer>
      </section>
      <HostExtensionModal
        request={activeModalRequest}
        onClose={() => setActiveModalRequest(null)}
      />
    </>
  );
}
