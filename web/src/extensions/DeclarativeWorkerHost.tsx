import React from "react";
import { StatusDot } from "@marrow/ui-primitives";
import type { BootstrapPlugin, PluginSlot } from "../api/types";
import "../styles/extensions.css";
import { DeclarativeRenderer } from "./DeclarativeRenderer";
import {
  HostExtensionModal,
  type ActiveHostModalRequest,
} from "./HostExtensionModal";
import {
  MAX_AST_DEPTH,
  MAX_AST_NODES,
  MAX_BADGE_AST_NODES,
  generateHandshakeNonce,
  validateDeclarativeAst,
} from "./protocol";
import type {
  ActiveBranchContextWire,
  DeclarativeNode,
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
import { formatExtensionStoppedBanner } from "./slotPrecedence";
import type { TokenSyncService } from "./tokenSync";

export interface WorkerLike {
  postMessage(message: unknown, transfer?: Transferable[]): void;
  terminate(): void;
  addEventListener?: (
    type: string,
    listener: (event: Event | ErrorEvent) => void,
  ) => void;
  removeEventListener?: (
    type: string,
    listener: (event: Event | ErrorEvent) => void,
  ) => void;
}

export type WorkerFactory = (
  entryUrl: string,
  plugin: BootstrapPlugin,
) => WorkerLike;

export interface DeclarativeWorkerHostProps {
  plugin: BootstrapPlugin;
  slot: PluginSlot;
  contextEpoch: number;
  branch: ActiveBranchContextWire;
  targetEntity?: TargetEntityWire;
  renderPayload?: unknown;
  principalCanWrite?: boolean;
  tokenSync?: TokenSyncService;
  onProposeMutation?: (proposal: PendingMutationProposal) => void;
  onNavigate?: (target: ExtensionNavigationTarget) => void;
  onOpenHostModal?: HostSdkBridgeOptions["onOpenHostModal"];
  onUpdateModelContext?: HostSdkBridgeOptions["onUpdateModelContext"];
  fallback?: React.ReactNode;
  compact?: boolean;
  workerFactory?: WorkerFactory;
}

const HARD_RENDER_TIMEOUT_MS = 50;
const ERROR_WINDOW_MS = 60_000;
const CIRCUIT_BREAKER_THRESHOLD = 3;

interface ExtensionCircuitRecord {
  failures: number[];
  stopped: boolean;
  listeners: Set<() => void>;
}

interface SharedWorkerEntry {
  pluginId: string;
  instanceId: string;
  worker: WorkerLike;
  port1: MessagePort;
  bridge: HostSdkBridge;
  tokenSync?: TokenSyncService;
  refCount: number;
  disposed: boolean;
  activeModalRequest: ActiveHostModalRequest | null;
  modalSubscribers: Set<(request: ActiveHostModalRequest | null) => void>;
  latestContext: {
    contextEpoch: number;
    branch: ActiveBranchContextWire;
    targetEntity?: TargetEntityWire;
    principalCanWrite: boolean;
    onProposeMutation?: (proposal: PendingMutationProposal) => void;
    onNavigate?: (target: ExtensionNavigationTarget) => void;
    onOpenHostModal?: HostSdkBridgeOptions["onOpenHostModal"];
    onUpdateModelContext?: HostSdkBridgeOptions["onUpdateModelContext"];
  };
}

const sharedWorkers = new Map<string, SharedWorkerEntry>();
const circuitRecords = new Map<string, ExtensionCircuitRecord>();
let workerSeq = 0;

function isPlainRecord(val: unknown): val is Record<string, unknown> {
  return typeof val === "object" && val !== null && !Array.isArray(val);
}

function getOrCreateCircuit(pluginId: string): ExtensionCircuitRecord {
  let rec = circuitRecords.get(pluginId);
  if (!rec) {
    rec = {
      failures: [],
      stopped: false,
      listeners: new Set(),
    };
    circuitRecords.set(pluginId, rec);
  }
  return rec;
}

function subscribeCircuit(pluginId: string, listener: () => void): () => void {
  const rec = getOrCreateCircuit(pluginId);
  rec.listeners.add(listener);
  return () => {
    rec.listeners.delete(listener);
  };
}

function notifyCircuitListeners(rec: ExtensionCircuitRecord): void {
  for (const listener of Array.from(rec.listeners)) {
    listener();
  }
}

function syncSharedModalSubscribers(entry: SharedWorkerEntry): void {
  let assignedOwner = false;
  for (const subscriber of Array.from(entry.modalSubscribers)) {
    if (!assignedOwner) {
      assignedOwner = true;
      subscriber(entry.activeModalRequest);
    } else {
      subscriber(null);
    }
  }
}

function teardownSharedWorker(pluginId: string, expected?: SharedWorkerEntry): void {
  const entry = sharedWorkers.get(pluginId);
  if (!entry || (expected && entry !== expected)) {
    return;
  }
  sharedWorkers.delete(pluginId);
  if (entry.disposed) {
    return;
  }
  entry.disposed = true;
  if (entry.activeModalRequest !== null) {
    const pendingModal = entry.activeModalRequest;
    entry.activeModalRequest = null;
    syncSharedModalSubscribers(entry);
    entry.modalSubscribers.clear();
    pendingModal.resolve({ outcome: "dismissed" });
  } else {
    entry.modalSubscribers.clear();
  }
  try {
    entry.tokenSync?.unregisterPort(entry.instanceId);
  } catch {
    // Ignore teardown cleanup errors.
  }
  try {
    const bridgeDisposable = entry.bridge as unknown as {
      dispose?: () => void;
    };
    bridgeDisposable.dispose?.();
  } catch {
    // Ignore bridge teardown errors.
  }
  try {
    entry.port1.close();
  } catch {
    // Ignore MessagePort close errors.
  }
  try {
    entry.worker.terminate();
  } catch {
    // Ignore Worker termination errors.
  }
}

function recordExtensionFailure(pluginId: string): boolean {
  const now = Date.now();
  const rec = getOrCreateCircuit(pluginId);
  const cutoff = now - ERROR_WINDOW_MS;
  rec.failures = rec.failures.filter((ts) => ts >= cutoff);
  rec.failures.push(now);
  if (rec.failures.length >= CIRCUIT_BREAKER_THRESHOLD) {
    rec.stopped = true;
    teardownSharedWorker(pluginId);
  }
  notifyCircuitListeners(rec);
  return rec.stopped;
}

function isExtensionStopped(pluginId: string): boolean {
  return circuitRecords.get(pluginId)?.stopped === true;
}

export function resetSharedWorkersForTesting(): void {
  for (const pluginId of Array.from(sharedWorkers.keys())) {
    teardownSharedWorker(pluginId);
  }
  sharedWorkers.clear();
  circuitRecords.clear();
  workerSeq = 0;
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

function defaultWorkerFactory(entryUrl: string, plugin: BootstrapPlugin): WorkerLike {
  return new Worker(entryUrl, { name: `marrow-tier-a-${plugin.id}` });
}

function ensureSharedWorker(
  props: DeclarativeWorkerHostProps,
): SharedWorkerEntry | null {
  const { plugin, slot } = props;
  if (isExtensionStopped(plugin.id)) {
    return null;
  }

  const existing = sharedWorkers.get(plugin.id);
  if (existing && !existing.disposed) {
    existing.latestContext = {
      contextEpoch: props.contextEpoch,
      branch: props.branch,
      targetEntity: props.targetEntity,
      principalCanWrite: props.principalCanWrite ?? false,
      onProposeMutation: props.onProposeMutation,
      onNavigate: props.onNavigate,
      onOpenHostModal: props.onOpenHostModal,
      onUpdateModelContext: props.onUpdateModelContext,
    };
    existing.bridge.updateContext({
      contextEpoch: existing.latestContext.contextEpoch,
      branch: existing.latestContext.branch,
      targetEntity: existing.latestContext.targetEntity,
      principalCanWrite: existing.latestContext.principalCanWrite,
    });
    return existing;
  }

  const factory = props.workerFactory ?? defaultWorkerFactory;
  let worker: WorkerLike;
  try {
    worker = factory(plugin.entry_url, plugin);
  } catch {
    recordExtensionFailure(plugin.id);
    return null;
  }

  workerSeq += 1;
  const instanceId = `worker-${plugin.id}-${workerSeq}`;
  const nonce = generateHandshakeNonce();
  const channel = new MessageChannel();
  const tokenSnap = readTokenSnapshot(props.tokenSync);
  const grantedCapabilities = resolveGrantedCapabilities(
    plugin,
    props.branch,
    props.principalCanWrite ?? false,
  );

  const latestContext: SharedWorkerEntry["latestContext"] = {
    contextEpoch: props.contextEpoch,
    branch: props.branch,
    targetEntity: props.targetEntity,
    principalCanWrite: props.principalCanWrite ?? false,
    onProposeMutation: props.onProposeMutation,
    onNavigate: props.onNavigate,
    onOpenHostModal: props.onOpenHostModal,
    onUpdateModelContext: props.onUpdateModelContext,
  };

  let entryRef: SharedWorkerEntry | null = null;

  const bridge = new HostSdkBridge({
    plugin,
    slot,
    instanceId,
    port: channel.port1,
    tokenSync: props.tokenSync,
    principalCanWrite: latestContext.principalCanWrite,
    getContext: () => {
      const latest = entryRef?.latestContext ?? latestContext;
      return {
        contextEpoch: latest.contextEpoch,
        branch: latest.branch,
        targetEntity: latest.targetEntity,
        principalCanWrite: latest.principalCanWrite,
      };
    },
    onRequestMutationConfirm: (proposal) => {
      (entryRef?.latestContext ?? latestContext).onProposeMutation?.(proposal);
    },
    onNavigate: (target) => {
      (entryRef?.latestContext ?? latestContext).onNavigate?.(target);
    },
    onUpdateModelContext: (pluginId, modelContext) => {
      (entryRef?.latestContext ?? latestContext).onUpdateModelContext?.(
        pluginId,
        modelContext,
      );
    },
    onOpenHostModal: (descriptor) => {
      const customOpenModal = (entryRef?.latestContext ?? latestContext)
        .onOpenHostModal;
      if (customOpenModal !== undefined) {
        return customOpenModal(descriptor);
      }
      if (
        !entryRef ||
        entryRef.disposed ||
        entryRef.modalSubscribers.size === 0
      ) {
        return Promise.resolve({ outcome: "dismissed" });
      }
      const targetEntry = entryRef;
      return new Promise<HostModalResult>((resolve) => {
        let settled = false;
        const modalReq: ActiveHostModalRequest = {
          descriptor,
          resolve: (result) => {
            if (settled) {
              return;
            }
            settled = true;
            if (targetEntry.activeModalRequest === modalReq) {
              targetEntry.activeModalRequest = null;
              syncSharedModalSubscribers(targetEntry);
            }
            resolve(result);
          },
        };
        targetEntry.activeModalRequest = modalReq;
        syncSharedModalSubscribers(targetEntry);
      });
    },
    onRateLimitBreach: () => {
      if (entryRef) {
        teardownSharedWorker(plugin.id, entryRef);
      }
      recordExtensionFailure(plugin.id);
    },
  });

  const entry: SharedWorkerEntry = {
    pluginId: plugin.id,
    instanceId,
    worker,
    port1: channel.port1,
    bridge,
    tokenSync: props.tokenSync,
    refCount: 0,
    disposed: false,
    activeModalRequest: null,
    modalSubscribers: new Set(),
    latestContext,
  };
  entryRef = entry;

  if (typeof worker.addEventListener === "function") {
    worker.addEventListener("error", () => {
      teardownSharedWorker(plugin.id, entry);
      recordExtensionFailure(plugin.id);
    });
  }

  props.tokenSync?.registerPort(instanceId, channel.port1);
  channel.port1.start?.();

  const initContext: HostInitContext = {
    protocol_version: "1.0",
    extension_id: plugin.id,
    extension_version: plugin.version,
    extension_instance_id: instanceId,
    slot_id: slot.slot_id,
    context_epoch: props.contextEpoch,
    active_branch_context: props.branch,
    target_entity: props.targetEntity,
    granted_capabilities: grantedCapabilities,
    design_tokens: tokenSnap.design_tokens,
    color_scheme: tokenSnap.color_scheme,
    density: tokenSnap.density,
  };

  sharedWorkers.set(plugin.id, entry);

  try {
    worker.postMessage(
      {
        type: "marrow:init",
        protocol: "1.0",
        nonce,
        context: initContext,
      },
      [channel.port2],
    );
  } catch {
    teardownSharedWorker(plugin.id, entry);
    recordExtensionFailure(plugin.id);
    return null;
  }

  return entry;
}

function requestWithHardTimeout(
  entry: SharedWorkerEntry,
  method: string,
  payload: Record<string, unknown>,
  timeoutMs: number,
): Promise<{ timedOut: boolean; value?: unknown; failed?: boolean }> {
  return new Promise((resolve) => {
    let settled = false;
    const timer = globalThis.setTimeout(() => {
      if (settled) {
        return;
      }
      settled = true;
      resolve({ timedOut: true });
    }, timeoutMs);

    entry.bridge
      .sendRequest(method, payload, timeoutMs)
      .then((value) => {
        if (settled) {
          return;
        }
        settled = true;
        globalThis.clearTimeout(timer);
        resolve({ timedOut: false, value });
      })
      .catch((err: unknown) => {
        if (settled) {
          return;
        }
        settled = true;
        globalThis.clearTimeout(timer);
        const msg =
          err instanceof Error
            ? err.message
            : typeof err === "string"
              ? err
              : "";
        const isTimeout = /RPC_TIMEOUT|timeout|timed out/i.test(msg);
        resolve({ timedOut: isTimeout, failed: true });
      });
  });
}

export function DeclarativeWorkerHost(
  props: DeclarativeWorkerHostProps,
): React.JSX.Element | null {
  const {
    plugin,
    slot,
    contextEpoch,
    branch,
    targetEntity,
    renderPayload,
    fallback,
    compact = false,
  } = props;

  const [ast, setAst] = React.useState<DeclarativeNode | null>(null);
  const [stopped, setStopped] = React.useState<boolean>(() =>
    isExtensionStopped(plugin.id),
  );
  const [modalRequest, setModalRequest] =
    React.useState<ActiveHostModalRequest | null>(null);
  const [, bumpCircuitTick] = React.useState(0);

  const propsRef = React.useRef(props);
  propsRef.current = props;

  React.useEffect(() => {
    setStopped(isExtensionStopped(plugin.id));
    return subscribeCircuit(plugin.id, () => {
      setStopped(isExtensionStopped(plugin.id));
      bumpCircuitTick((n) => n + 1);
    });
  }, [plugin.id]);

  // Ref-count consumer lifecycle for the shared Worker per plugin.id.
  React.useEffect(() => {
    if (isExtensionStopped(plugin.id)) {
      return undefined;
    }
    const entry = ensureSharedWorker(propsRef.current);
    const modalListener = (nextReq: ActiveHostModalRequest | null): void => {
      setModalRequest(nextReq);
    };
    if (entry) {
      entry.refCount += 1;
      entry.modalSubscribers.add(modalListener);
      syncSharedModalSubscribers(entry);
    }
    return () => {
      setModalRequest(null);
      const current = sharedWorkers.get(plugin.id);
      if (current) {
        current.modalSubscribers.delete(modalListener);
        current.refCount = Math.max(0, current.refCount - 1);
        if (current.refCount === 0) {
          teardownSharedWorker(plugin.id, current);
        } else {
          syncSharedModalSubscribers(current);
        }
      }
    };
  }, [plugin.id]);

  const maxNodesForSlot =
    slot.slot_id === "entity.badge" ? MAX_BADGE_AST_NODES : MAX_AST_NODES;

  React.useEffect(() => {
    if (isExtensionStopped(plugin.id)) {
      setStopped(true);
      setAst(null);
      return undefined;
    }

    let activeEntry = sharedWorkers.get(plugin.id);
    if (!activeEntry || activeEntry.disposed) {
      activeEntry = ensureSharedWorker(propsRef.current) ?? undefined;
      if (activeEntry && activeEntry.refCount === 0) {
        activeEntry.refCount = 1;
      }
    } else {
      activeEntry.latestContext = {
        contextEpoch: propsRef.current.contextEpoch,
        branch: propsRef.current.branch,
        targetEntity: propsRef.current.targetEntity,
        principalCanWrite: propsRef.current.principalCanWrite ?? false,
        onProposeMutation: propsRef.current.onProposeMutation,
        onNavigate: propsRef.current.onNavigate,
        onOpenHostModal: propsRef.current.onOpenHostModal,
        onUpdateModelContext: propsRef.current.onUpdateModelContext,
      };
      activeEntry.bridge.updateContext({
        contextEpoch: activeEntry.latestContext.contextEpoch,
        branch: activeEntry.latestContext.branch,
        targetEntity: activeEntry.latestContext.targetEntity,
        principalCanWrite: activeEntry.latestContext.principalCanWrite,
      });
    }

    if (!activeEntry) {
      setStopped(isExtensionStopped(plugin.id));
      setAst(null);
      return undefined;
    }

    let cancelled = false;
    const capturedEntry = activeEntry;

    void (async () => {
      const outcome = await requestWithHardTimeout(
        capturedEntry,
        "slot.render",
        {
          slot_id: slot.slot_id,
          context_epoch: contextEpoch,
          active_branch_context: branch,
          target_entity: targetEntity,
          payload: renderPayload,
        },
        HARD_RENDER_TIMEOUT_MS,
      );

      if (cancelled) {
        return;
      }

      if (outcome.timedOut) {
        teardownSharedWorker(plugin.id, capturedEntry);
        const nowStopped = recordExtensionFailure(plugin.id);
        setAst(null);
        setStopped(nowStopped);
        return;
      }

      if (outcome.failed) {
        const nowStopped = recordExtensionFailure(plugin.id);
        setAst(null);
        setStopped(nowStopped);
        return;
      }

      const rawPayload = outcome.value;
      const candidateAst =
        isPlainRecord(rawPayload) &&
        !("kind" in rawPayload) &&
        "ast" in rawPayload
          ? rawPayload.ast
          : rawPayload;

      const validation = validateDeclarativeAst(candidateAst, {
        maxDepth: MAX_AST_DEPTH,
        maxNodes: maxNodesForSlot,
      });

      if (!validation.ok) {
        const nowStopped = recordExtensionFailure(plugin.id);
        setAst(null);
        setStopped(nowStopped);
        return;
      }

      setAst(validation.node);
    })();

    return () => {
      cancelled = true;
    };
  }, [
    plugin.id,
    slot.slot_id,
    contextEpoch,
    branch,
    targetEntity,
    renderPayload,
    maxNodesForSlot,
  ]);

  const handleAction = React.useCallback(
    (actionId: string) => {
      const entry = sharedWorkers.get(plugin.id);
      if (!entry || entry.disposed || isExtensionStopped(plugin.id)) {
        return;
      }
      void requestWithHardTimeout(
        entry,
        "slot.action",
        {
          slot_id: slot.slot_id,
          action_id: actionId,
          context_epoch: contextEpoch,
          active_branch_context: branch,
          target_entity: targetEntity,
        },
        HARD_RENDER_TIMEOUT_MS,
      ).then((outcome) => {
        if (outcome.timedOut) {
          teardownSharedWorker(plugin.id, entry);
          const nowStopped = recordExtensionFailure(plugin.id);
          setAst(null);
          setStopped(nowStopped);
        } else if (outcome.failed) {
          const nowStopped = recordExtensionFailure(plugin.id);
          if (nowStopped) {
            setAst(null);
            setStopped(true);
          }
        }
      });
    },
    [plugin.id, slot.slot_id, contextEpoch, branch, targetEntity],
  );

  const handleCloseModal = React.useCallback(() => {
    const entry = sharedWorkers.get(plugin.id);
    if (entry && entry.activeModalRequest !== null) {
      entry.activeModalRequest = null;
      syncSharedModalSubscribers(entry);
    }
    setModalRequest(null);
  }, [plugin.id]);

  if (stopped) {
    const bannerMessage = formatExtensionStoppedBanner(plugin.id);
    if (fallback !== undefined) {
      return (
        <span
          className="marrow-ext-fallback-wrap"
          data-extension-stopped={plugin.id}
        >
          <span>{fallback}</span>
          <span
            className="marrow-ext-stopped-inline"
            role="status"
            title={bannerMessage}
          >
            <StatusDot
              status="error"
              label={`UI Extension ${plugin.id} stopped`}
            />
          </span>
        </span>
      );
    }

    return (
      <div
        className="marrow-ext-stopped-banner"
        role="status"
        data-extension-stopped={plugin.id}
      >
        <StatusDot status="error" label={bannerMessage} />
      </div>
    );
  }

  const modalNode =
    modalRequest !== null ? (
      <HostExtensionModal request={modalRequest} onClose={handleCloseModal} />
    ) : null;

  if (!ast) {
    if (fallback !== undefined) {
      return (
        <>
          {fallback}
          {modalNode}
        </>
      );
    }
    return modalNode;
  }

  return (
    <>
      <div
        className={
          compact
            ? "marrow-ext-slot marrow-ext-slot--compact"
            : "marrow-ext-slot"
        }
        data-extension-slot={slot.slot_id}
        data-extension-id={plugin.id}
      >
        <DeclarativeRenderer
          ast={ast}
          maxDepth={MAX_AST_DEPTH}
          maxNodes={maxNodesForSlot}
          onAction={handleAction}
        />
      </div>
      {modalNode}
    </>
  );
}
