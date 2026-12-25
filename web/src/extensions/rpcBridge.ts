import {
  getEntity,
  listDrift,
  listEntities,
  queryNeighborhood,
} from "../api/client";
import { MarrowApiError, formatApiError } from "../api/errors";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
  sanitizeSecretPayload,
} from "../api/secretMask";
import type {
  BootstrapPlugin,
  CommitMutationResponse,
  EntityMutationInput,
  EntityRecord,
  NeighborhoodRelation,
  PluginSlot,
} from "../api/types";
import {
  isAllowedForwardedShortcut,
  type AllowedForwardedShortcut,
} from "../shell/KeyboardRouter";
import {
  clampFrameHeightPx,
  validateDeclarativeAst,
  type ActiveBranchContextWire,
  type DeclarativeNode,
  type JsonSubgraphChunk,
  type JsonSubgraphEdge,
  type JsonSubgraphNode,
  type SubgraphQueryChunk,
  type TargetEntityWire,
  type TypedArraysSubgraphChunk,
} from "./protocol";
import {
  DEFAULT_LIGHT_TOKENS,
  buildMcpAppsWbAliases,
  formatHostTokensStyleCss,
  type TokenSyncService,
  type TokenSyncSnapshot,
} from "./tokenSync";

const SUSTAINED_RATE_PER_SEC = 60;
const BURST_BUCKET_CAPACITY = 120;
const MAX_CONCURRENT_IN_FLIGHT = 4;
const MAX_RESIZE_PER_SEC = 10;
const MIN_MODAL_INTERVAL_MS = 2000;
const MAX_EVENT_SUBSCRIPTIONS = 10;

const MAX_ENTITY_QUERY_LIMIT = 200;
const MAX_ENTITY_QUERY_BYTES = 2 * 1024 * 1024;
const MAX_SUBGRAPH_HOPS = 4;
const MAX_SUBGRAPH_NODES_PER_CHUNK = 5000;
const MAX_SUBGRAPH_SESSION_NODES = 50000;
const MAX_SUBGRAPH_BFS_REQUESTS = 32;
const MAX_DRIFT_QUERY_LIMIT = 200;
const MAX_ASSET_BYTES = 8 * 1024 * 1024;
const MAX_SESSION_ASSET_BYTES = 32 * 1024 * 1024;
const MAX_CLIPBOARD_BYTES = 64 * 1024;
const MAX_MODEL_CONTEXT_BYTES = 4096;
const MAX_MUTATION_OPS = 50;

export const ALLOWED_EVENT_TOPICS = [
  "context.branchChanged",
  "context.themeChanged",
  "data.snapshotAdvanced",
] as const;

export type SubscribableEventTopic = (typeof ALLOWED_EVENT_TOPICS)[number];

const EVENT_TOPIC_SET = new Set<string>(ALLOWED_EVENT_TOPICS);
const SAFE_NAV_SEGMENT_RE = /^[A-Za-z0-9._-]+$/;
const SHA256_DIGEST_RE = /^sha256:[0-9a-f]{64}$/i;

const HOST_MODAL_ALLOWED_KEYS = new Set<string>([
  "title",
  "body",
  "confirm_label",
  "cancel_label",
]);

export interface ExtensionNavigationTarget {
  route: "entity" | "branch" | "drift";
  id: string;
  kindId?: string;
}

export type RpcNavigationTarget = ExtensionNavigationTarget;

export interface ProposedFieldDiff {
  key?: string;
  kindId: string;
  entityId: string;
  op: "create" | "update" | "delete";
  fieldName?: string;
  field?: string;
  beforeValue: unknown;
  afterValue: unknown;
  ownerPrincipalId?: string;
  isSecretRef: boolean;
}

export interface PendingMutationProposal {
  proposalId: string;
  extensionId: string;
  extensionVersion: string;
  extensionInstanceId?: string;
  slotId?: string;
  idempotencyKey: string;
  rationale?: string;
  expectedContextEpoch: number;
  expectedBranchId: number;
  expectedBranchName: string;
  expectedSnapshotId: string;
  ops: ReadonlyArray<EntityMutationInput>;
  fieldDiffs: ReadonlyArray<ProposedFieldDiff>;
  diffs?: ReadonlyArray<ProposedFieldDiff>;
  resolveConfirm: (receipt: CommitMutationResponse) => void;
  rejectProposal: (reason?: { code: string; message: string }) => void;
  rejectConfirm?: (reason?: { code: string; message: string }) => void;
}

export interface HostModalDescriptor {
  title: string;
  body: DeclarativeNode;
  confirm_label?: string;
  cancel_label?: string;
}

export interface HostModalResult {
  outcome: "confirmed" | "cancelled" | "dismissed";
  values?: Record<string, string | number | boolean>;
}

export interface HostBridgeRuntimeContext {
  contextEpoch: number;
  branch: ActiveBranchContextWire;
  targetEntity?: TargetEntityWire;
  principalCanWrite?: boolean;
}

export interface RpcPortLike {
  postMessage(message: unknown, transfer?: Transferable[]): void;
  start?: () => void;
  close?: () => void;
  addEventListener?: (
    type: "message",
    listener: (event: MessageEvent<unknown>) => void,
  ) => void;
  removeEventListener?: (
    type: "message",
    listener: (event: MessageEvent<unknown>) => void,
  ) => void;
  onmessage?: ((event: MessageEvent<unknown>) => void) | null;
}

export interface HostBridgeApiAdapter {
  listEntities: typeof listEntities;
  getEntity: typeof getEntity;
  queryNeighborhood: typeof queryNeighborhood;
  listDrift: typeof listDrift;
}

export interface HostSdkBridgeOptions {
  plugin: BootstrapPlugin;
  slot: PluginSlot;
  instanceId?: string;
  extensionInstanceId?: string;
  port: RpcPortLike;
  context?: HostBridgeRuntimeContext;
  getContext?: () => HostBridgeRuntimeContext;
  contextEpoch?: number;
  branch?: ActiveBranchContextWire;
  targetEntity?: TargetEntityWire;
  principalCanWrite?: boolean;
  grantedCapabilities?: ReadonlyArray<string>;
  tokenSync?: TokenSyncService;
  fetchImpl?: typeof fetch;
  apiClient?: Partial<HostBridgeApiAdapter>;
  nowMs?: () => number;
  hasTransientUserActivation?: () => boolean;
  writeClipboardText?: (text: string) => Promise<void>;
  onResize?: (clampedHeightPx: number) => void;
  onNavigate?: (target: RpcNavigationTarget) => void;
  onRequestMutationConfirm?: (proposal: PendingMutationProposal) => void;
  onProposeMutation?: (proposal: PendingMutationProposal) => void;
  onOpenHostModal?: (
    descriptor: HostModalDescriptor & { attribution: string },
  ) => Promise<HostModalResult>;
  onUpdateModelContext?: (
    pluginId: string,
    modelContext: Record<string, unknown>,
  ) => void;
  onForwardShortcut?: (shortcut: AllowedForwardedShortcut) => void;
  onRateLimitBreach?: (reason: string) => void;
  onFloodViolation?: (reason: string) => void;
  onTerminate?: (reason: string) => void;
}

class BridgeRpcFailure extends Error {
  public readonly rpcCode: number;
  public readonly marrowCode: string;

  constructor(marrowCode: string, message: string, rpcCode = -32000) {
    super(message);
    this.name = "BridgeRpcFailure";
    this.rpcCode = rpcCode;
    this.marrowCode = marrowCode;
  }
}

interface PendingOutboundCall {
  resolve: (value: unknown) => void;
  reject: (reason: Error) => void;
  timer: ReturnType<typeof setTimeout>;
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return false;
  }
  const proto = Object.getPrototypeOf(value) as unknown;
  return proto === Object.prototype || proto === null;
}

function bufferToHexLower(buffer: ArrayBuffer): string {
  const bytes = new Uint8Array(buffer);
  let out = "";
  for (let i = 0; i < bytes.length; i += 1) {
    const b = bytes[i] ?? 0;
    out += b.toString(16).padStart(2, "0");
  }
  return out;
}

function utf8ByteLength(text: string): number {
  return new TextEncoder().encode(text).byteLength;
}

function sanitizeDiffValue(value: unknown): unknown {
  if (isSecretRefUri(value)) {
    return maskSecretUri(value);
  }
  return sanitizeSecretPayload(value);
}

function normalizeRelativeAssetPath(rawPath: unknown): string | null {
  if (typeof rawPath !== "string") {
    return null;
  }
  const trimmed = rawPath.trim();
  if (
    trimmed.length === 0 ||
    trimmed.length > 512 ||
    trimmed.startsWith("/") ||
    trimmed.includes("\\") ||
    trimmed.includes("\u0000") ||
    trimmed.includes("://") ||
    trimmed.includes("?") ||
    trimmed.includes("#")
  ) {
    return null;
  }
  const segments = trimmed.split("/");
  const cleanSegments: string[] = [];
  for (const seg of segments) {
    if (seg.length === 0 || seg === "." || seg === "..") {
      return null;
    }
    cleanSegments.push(seg);
  }
  return cleanSegments.join("/");
}

export class HostSdkBridge {
  private readonly plugin: BootstrapPlugin;
  private readonly slot: PluginSlot;
  private readonly instanceId: string;
  private readonly port: RpcPortLike;
  private readonly getContextFn: (() => HostBridgeRuntimeContext) | undefined;
  private latestContext: HostBridgeRuntimeContext;
  private readonly principalCanWriteDefault: boolean | undefined;
  private readonly fallbackGrantedCapabilities: ReadonlyArray<string> | undefined;
  private readonly tokenSync?: TokenSyncService;
  private readonly fetchImpl: typeof fetch;
  private readonly api: HostBridgeApiAdapter;
  private readonly nowMs: () => number;
  private readonly hasUserActivationFn: () => boolean;
  private readonly writeClipboardFn: (text: string) => Promise<void>;
  private readonly onResize?: (clampedHeightPx: number) => void;
  private readonly onNavigate?: (target: RpcNavigationTarget) => void;
  private readonly onRequestMutationConfirm?: (
    proposal: PendingMutationProposal,
  ) => void;
  private readonly onOpenHostModal?: (
    descriptor: HostModalDescriptor & { attribution: string },
  ) => Promise<HostModalResult>;
  private readonly onUpdateModelContext?: (
    pluginId: string,
    modelContext: Record<string, unknown>,
  ) => void;
  private readonly onForwardShortcut?: (
    shortcut: AllowedForwardedShortcut,
  ) => void;
  private readonly onRateLimitBreach?: (reason: string) => void;

  private readonly messageHandler: (event: MessageEvent<unknown>) => void;
  private usingEventListener = false;
  private disposed = false;

  private bucketTokens = BURST_BUCKET_CAPACITY;
  private lastBucketRefillMs: number;
  private inFlightInbound = 0;

  private resizeTimestampsMs: number[] = [];
  private lastModalOpenedAtMs = -Infinity;
  private openHostModalLock = false;
  private openProposalLock = false;
  private activeProposalReject:
    | ((reason?: { code: string; message: string }) => void)
    | null = null;

  private sessionSubgraphNodes = 0;
  private sessionAssetBytes = 0;
  private nextProposalSeq = 0;
  private nextOutboundSeq = 0;

  private readonly subscriptions = new Set<SubscribableEventTopic>();
  private readonly pendingOutbound = new Map<string, PendingOutboundCall>();

  constructor(options: HostSdkBridgeOptions) {
    this.plugin = options.plugin;
    this.slot = options.slot;
    this.instanceId =
      options.instanceId ??
      options.extensionInstanceId ??
      `${options.plugin.id}:${options.slot.slot_id}`;
    this.port = options.port;
    this.getContextFn = options.getContext;

    const initialCtx = options.getContext
      ? options.getContext()
      : options.context ??
        (options.branch !== undefined
          ? {
              contextEpoch: options.contextEpoch ?? 1,
              branch: options.branch,
              targetEntity: options.targetEntity,
              principalCanWrite: options.principalCanWrite,
            }
          : undefined);
    if (initialCtx === undefined) {
      throw new Error(
        "HostSdkBridge requires either context, getContext, or branch in options.",
      );
    }
    this.latestContext = initialCtx;
    this.principalCanWriteDefault = options.principalCanWrite;
    this.fallbackGrantedCapabilities = options.grantedCapabilities;
    this.tokenSync = options.tokenSync;
    this.fetchImpl = options.fetchImpl ?? globalThis.fetch.bind(globalThis);
    this.api = {
      listEntities: options.apiClient?.listEntities ?? listEntities,
      getEntity: options.apiClient?.getEntity ?? getEntity,
      queryNeighborhood:
        options.apiClient?.queryNeighborhood ?? queryNeighborhood,
      listDrift: options.apiClient?.listDrift ?? listDrift,
    };
    this.nowMs = options.nowMs ?? (() => Date.now());
    this.hasUserActivationFn =
      options.hasTransientUserActivation ??
      (() => {
        const nav = globalThis.navigator as Navigator & {
          userActivation?: { isActive?: boolean };
        };
        return Boolean(nav?.userActivation?.isActive);
      });
    this.writeClipboardFn =
      options.writeClipboardText ??
      (async (text: string) => {
        await globalThis.navigator.clipboard.writeText(text);
      });
    this.onResize = options.onResize;
    this.onNavigate = options.onNavigate;
    this.onRequestMutationConfirm =
      options.onRequestMutationConfirm ?? options.onProposeMutation;
    this.onOpenHostModal = options.onOpenHostModal;
    this.onUpdateModelContext = options.onUpdateModelContext;
    this.onForwardShortcut = options.onForwardShortcut;
    this.onRateLimitBreach = (reason: string) => {
      options.onRateLimitBreach?.(reason);
      options.onFloodViolation?.(reason);
      options.onTerminate?.(reason);
    };

    this.lastBucketRefillMs = this.nowMs();
    this.messageHandler = (event: MessageEvent<unknown>) => {
      this.handlePortMessage(event.data);
    };

    if (typeof this.port.addEventListener === "function") {
      this.port.addEventListener("message", this.messageHandler);
      this.usingEventListener = true;
      this.port.start?.();
    } else {
      this.port.onmessage = this.messageHandler;
      this.port.start?.();
    }
  }

  public isDisposed(): boolean {
    return this.disposed;
  }

  public updateContext(next: HostBridgeRuntimeContext): void {
    const prev = this.latestContext;
    this.latestContext = next;
    if (this.disposed) {
      return;
    }
    if (prev.branch.branch_id !== next.branch.branch_id) {
      this.notifyEvent("context.branchChanged", {
        context_epoch: next.contextEpoch,
        active_branch_context: next.branch,
      });
    } else if (prev.branch.snapshot_id !== next.branch.snapshot_id) {
      this.notifyEvent("data.snapshotAdvanced", {
        context_epoch: next.contextEpoch,
        active_branch_context: next.branch,
      });
    }
  }

  public notifyEvent(topic: SubscribableEventTopic, data: unknown): void {
    if (this.disposed || !this.subscriptions.has(topic)) {
      return;
    }
    try {
      this.port.postMessage({
        jsonrpc: "2.0",
        method: "events.notify",
        params: {
          topic,
          data: sanitizeSecretPayload(data),
        },
      });
    } catch {
      this.dispose();
    }
  }

  public sendRequest<TResult = unknown>(
    method: string,
    params?: unknown,
    timeoutMs = 50,
  ): Promise<TResult> {
    if (this.disposed) {
      return Promise.reject(
        new BridgeRpcFailure(
          "BRIDGE_DISPOSED",
          "BRIDGE_DISPOSED: The UI Extension RPC channel is closed.",
        ),
      );
    }

    const reqId = `host-${++this.nextOutboundSeq}`;
    const boundedTimeout = Math.max(1, Math.trunc(timeoutMs));

    return new Promise<TResult>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pendingOutbound.delete(reqId);
        reject(
          new BridgeRpcFailure(
            "RPC_TIMEOUT",
            `RPC_TIMEOUT: UI Extension ${this.plugin.id} exceeded ${boundedTimeout} ms on ${method}.`,
          ),
        );
      }, boundedTimeout);

      this.pendingOutbound.set(reqId, {
        resolve: (val) => resolve(val as TResult),
        reject,
        timer,
      });

      try {
        this.port.postMessage({
          jsonrpc: "2.0",
          id: reqId,
          method,
          params,
        });
      } catch {
        clearTimeout(timer);
        this.pendingOutbound.delete(reqId);
        reject(
          new BridgeRpcFailure(
            "PORT_SEND_FAILED",
            `PORT_SEND_FAILED: Host failed to post ${method} to ${this.plugin.id}.`,
          ),
        );
      }
    });
  }

  public dispose(): void {
    if (this.disposed) {
      return;
    }
    this.disposed = true;

    if (
      this.usingEventListener &&
      typeof this.port.removeEventListener === "function"
    ) {
      this.port.removeEventListener("message", this.messageHandler);
    } else if (this.port.onmessage === this.messageHandler) {
      this.port.onmessage = null;
    }

    for (const [reqId, pending] of Array.from(this.pendingOutbound.entries())) {
      clearTimeout(pending.timer);
      this.pendingOutbound.delete(reqId);
      pending.reject(
        new BridgeRpcFailure(
          "BRIDGE_DISPOSED",
          "BRIDGE_DISPOSED: The UI Extension RPC channel closed during flight.",
        ),
      );
    }

    if (this.activeProposalReject !== null) {
      const rejectFn = this.activeProposalReject;
      this.activeProposalReject = null;
      this.openProposalLock = false;
      rejectFn({
        code: "BRIDGE_DISPOSED",
        message: "BRIDGE_DISPOSED: The UI Extension unmounted before confirmation.",
      });
    }

    this.subscriptions.clear();
    try {
      this.port.close?.();
    } catch {
      // Ignore port close errors during teardown.
    }
  }

  private readContext(): HostBridgeRuntimeContext {
    if (this.getContextFn !== undefined) {
      this.latestContext = this.getContextFn();
    }
    return this.latestContext;
  }

  private canPrincipalWrite(ctx: HostBridgeRuntimeContext): boolean {
    if (ctx.principalCanWrite !== undefined) {
      return ctx.principalCanWrite;
    }
    if (this.principalCanWriteDefault !== undefined) {
      return this.principalCanWriteDefault;
    }
    return true;
  }

  private getEffectiveCapabilities(
    ctx: HostBridgeRuntimeContext,
  ): ReadonlySet<string> {
    const granted = Array.isArray(this.plugin.granted_capabilities)
      ? this.plugin.granted_capabilities
      : Array.isArray(this.fallbackGrantedCapabilities)
        ? this.fallbackGrantedCapabilities
        : [];
    const requestedOps = this.plugin.requested_capabilities?.operations;
    const requestedSet = Array.isArray(requestedOps)
      ? new Set<string>(requestedOps)
      : null;

    const effective = new Set<string>();
    for (const cap of granted) {
      if (typeof cap !== "string" || cap.length === 0) {
        continue;
      }
      if (cap === "clipboard_write") {
        if (this.plugin.clipboard_write) {
          effective.add("clipboard_write");
        }
        continue;
      }
      if (requestedSet !== null && !requestedSet.has(cap)) {
        continue;
      }
      if (cap === "propose_mutation" && !this.canPrincipalWrite(ctx)) {
        continue;
      }
      effective.add(cap);
    }
    return effective;
  }

  private assertCapability(
    ctx: HostBridgeRuntimeContext,
    requiredCapability: string,
  ): void {
    const effective = this.getEffectiveCapabilities(ctx);
    if (!effective.has(requiredCapability)) {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        `CAPABILITY_DENIED: UI Extension ${this.plugin.id} lacks "${requiredCapability}" permission.`,
        -32600,
      );
    }
  }

  private isKindAllowed(kindId: string): boolean {
    const allowedKinds = this.plugin.requested_capabilities?.schema_kinds;
    if (!Array.isArray(allowedKinds)) {
      return true;
    }
    if (allowedKinds.length === 0) {
      return false;
    }
    return allowedKinds.includes("*") || allowedKinds.includes(kindId);
  }

  private isPlaneAllowed(plane: "intended" | "observed"): boolean {
    const allowedPlanes = this.plugin.requested_capabilities?.planes;
    if (!Array.isArray(allowedPlanes)) {
      return true;
    }
    if (allowedPlanes.length === 0) {
      return false;
    }
    return (
      allowedPlanes.includes("*") ||
      allowedPlanes.includes("paired") ||
      allowedPlanes.includes(plane)
    );
  }

  private breachRateLimit(reason: string): void {
    if (this.disposed) {
      return;
    }
    this.dispose();
    this.onRateLimitBreach?.(reason);
  }

  private checkFloodControl(): boolean {
    const now = this.nowMs();
    const elapsedMs = Math.max(0, now - this.lastBucketRefillMs);
    this.bucketTokens = Math.min(
      BURST_BUCKET_CAPACITY,
      this.bucketTokens + (elapsedMs * SUSTAINED_RATE_PER_SEC) / 1000,
    );
    this.lastBucketRefillMs = now;

    if (this.bucketTokens < 1) {
      this.breachRateLimit(
        `RATE_LIMIT_EXCEEDED: UI Extension ${this.plugin.id} exceeded ${SUSTAINED_RATE_PER_SEC} req/s flood cap.`,
      );
      return false;
    }

    this.bucketTokens -= 1;

    if (this.inFlightInbound >= MAX_CONCURRENT_IN_FLIGHT) {
      this.breachRateLimit(
        `CONCURRENCY_LIMIT_EXCEEDED: UI Extension ${this.plugin.id} exceeded ${MAX_CONCURRENT_IN_FLIGHT} in-flight RPCs.`,
      );
      return false;
    }

    return true;
  }

  private handlePortMessage(rawMessage: unknown): void {
    if (this.disposed || !isPlainRecord(rawMessage)) {
      return;
    }

    if (
      rawMessage.id !== undefined &&
      !("method" in rawMessage) &&
      ("result" in rawMessage || "error" in rawMessage)
    ) {
      const key = String(rawMessage.id);
      const pending = this.pendingOutbound.get(key);
      if (pending !== undefined) {
        clearTimeout(pending.timer);
        this.pendingOutbound.delete(key);
        if ("error" in rawMessage && rawMessage.error !== undefined) {
          const errObj = isPlainRecord(rawMessage.error)
            ? rawMessage.error
            : {};
          const msg =
            typeof errObj.message === "string"
              ? maskSecretsInText(errObj.message)
              : "Extension returned an RPC error.";
          pending.reject(new BridgeRpcFailure("EXTENSION_RPC_ERROR", msg));
        } else {
          pending.resolve(rawMessage.result);
        }
      }
      return;
    }

    if (typeof rawMessage.method !== "string") {
      return;
    }

    if (!this.checkFloodControl()) {
      return;
    }

    const reqId =
      typeof rawMessage.id === "string" || typeof rawMessage.id === "number"
        ? rawMessage.id
        : null;
    const method = rawMessage.method;
    const params = rawMessage.params;

    this.inFlightInbound += 1;
    void this.dispatchInboundRpc(method, params)
      .then(({ result, transfer }) => {
        if (this.disposed || reqId === null) {
          return;
        }
        const envelope = {
          jsonrpc: "2.0" as const,
          id: reqId,
          result,
        };
        if (transfer !== undefined && transfer.length > 0) {
          this.port.postMessage(envelope, transfer);
        } else {
          this.port.postMessage(envelope);
        }
      })
      .catch((err: unknown) => {
        if (this.disposed || reqId === null) {
          return;
        }
        const formatted = this.toRpcErrorObject(err);
        this.port.postMessage({
          jsonrpc: "2.0",
          id: reqId,
          error: formatted,
        });
      })
      .finally(() => {
        this.inFlightInbound = Math.max(0, this.inFlightInbound - 1);
      });
  }

  private toRpcErrorObject(err: unknown): {
    code: number;
    message: string;
    data: { code: string };
  } {
    if (err instanceof BridgeRpcFailure) {
      return {
        code: err.rpcCode,
        message: maskSecretsInText(err.message),
        data: { code: err.marrowCode },
      };
    }
    if (err instanceof MarrowApiError) {
      return {
        code: -32000,
        message: err.userMessage,
        data: { code: err.code },
      };
    }
    return {
      code: -32603,
      message:
        "INTERNAL_RPC_ERROR: The Host SDK rejected an unexpected RPC failure. Check the request parameters.",
      data: { code: "INTERNAL_RPC_ERROR" },
    };
  }

  private async dispatchInboundRpc(
    method: string,
    params: unknown,
  ): Promise<{ result: unknown; transfer?: Transferable[] }> {
    const ctx = this.readContext();

    switch (method) {
      case "context.getActiveBranch":
        return {
          result: {
            context_epoch: ctx.contextEpoch,
            active_branch_context: ctx.branch,
            target_entity: ctx.targetEntity,
            granted_capabilities: Array.from(
              this.getEffectiveCapabilities(ctx),
            ),
          },
        };

      case "data.queryEntities":
        return { result: await this.handleQueryEntities(ctx, params) };

      case "data.querySubgraph":
        return this.handleQuerySubgraph(ctx, params);

      case "data.getDrift":
        return { result: await this.handleGetDrift(ctx, params) };

      case "assets.read":
        return this.handleAssetsRead(params);

      case "mutation.propose":
      case "workbench/proposeDiff":
        return { result: await this.handleMutationPropose(ctx, params) };

      case "workbench/queryState":
        return { result: await this.handleWorkbenchQueryState(ctx, params) };

      case "ui/initialize":
        return { result: this.handleUiInitialize(ctx, params) };

      case "ui/update-model-context":
        return { result: this.handleUiUpdateModelContext(params) };

      case "ui/forwardShortcut":
      case "ui.forwardShortcut":
        return { result: this.handleUiForwardShortcut(params) };

      case "clipboard.writeText":
        return { result: await this.handleClipboardWrite(ctx, params) };

      case "ui.resize":
        return { result: this.handleUiResize(params) };

      case "ui.navigate":
        return { result: this.handleUiNavigate(ctx, params) };

      case "ui.openHostModal":
        return { result: await this.handleOpenHostModal(params) };

      case "events.subscribe":
        return { result: this.handleEventsSubscribe(params) };

      default:
        throw new BridgeRpcFailure(
          "METHOD_NOT_FOUND",
          `METHOD_NOT_FOUND: Unknown Host SDK method "${method}".`,
          -32601,
        );
    }
  }

  private assertEpochUnchanged(
    startEpoch: number,
    startBranchId: number,
    startSnapshotId?: string,
  ): void {
    const latest = this.readContext();
    if (
      latest.contextEpoch !== startEpoch ||
      latest.branch.branch_id !== startBranchId ||
      (startSnapshotId !== undefined &&
        latest.branch.snapshot_id !== startSnapshotId)
    ) {
      throw new BridgeRpcFailure(
        "CONTEXT_CHANGED",
        formatApiError({ code: "CONTEXT_CHANGED" }),
      );
    }
  }

  private async handleQueryEntities(
    ctx: HostBridgeRuntimeContext,
    rawParams: unknown,
  ): Promise<unknown> {
    this.assertCapability(ctx, "read_entities");
    if (!isPlainRecord(rawParams)) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: data.queryEntities requires a parameter object.",
        -32602,
      );
    }

    const kind =
      typeof rawParams.kind === "string" ? rawParams.kind.trim() : "";
    if (kind.length === 0) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: data.queryEntities requires a non-empty Schema Kind.",
        -32602,
      );
    }
    if (!this.isKindAllowed(kind)) {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        `CAPABILITY_DENIED: Schema Kind "${kind}" is outside requested_capabilities.schema_kinds.`,
        -32600,
      );
    }

    let limit = 50;
    if (rawParams.limit !== undefined) {
      if (
        typeof rawParams.limit !== "number" ||
        !Number.isInteger(rawParams.limit) ||
        rawParams.limit < 1 ||
        rawParams.limit > MAX_ENTITY_QUERY_LIMIT
      ) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: limit must be an integer between 1 and ${MAX_ENTITY_QUERY_LIMIT}.`,
          -32602,
        );
      }
      limit = rawParams.limit;
    }

    const canReadIntended = this.isPlaneAllowed("intended");
    const canReadObserved = this.isPlaneAllowed("observed");
    if (!canReadIntended && !canReadObserved) {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        "CAPABILITY_DENIED: UI Extension has zero readable planes.",
        -32600,
      );
    }

    const includeIntended =
      canReadIntended &&
      (typeof rawParams.include_intended === "boolean"
        ? rawParams.include_intended
        : true);
    const includeObserved =
      canReadObserved &&
      (typeof rawParams.include_observed === "boolean"
        ? rawParams.include_observed
        : true);

    let equalsFilter: Record<string, string | number | boolean> | undefined;
    if (isPlainRecord(rawParams.equals)) {
      equalsFilter = {};
      for (const [k, v] of Object.entries(rawParams.equals)) {
        if (
          typeof v === "string" ||
          typeof v === "number" ||
          typeof v === "boolean"
        ) {
          equalsFilter[k] = v;
        }
      }
    }

    const startEpoch = ctx.contextEpoch;
    const startBranchId = ctx.branch.branch_id;
    const pinnedSeq = ctx.branch.snapshot_seq;

    const page = await this.api.listEntities(startBranchId, {
      kind,
      limit,
      snapshotSeq: pinnedSeq,
      namespaceId:
        typeof rawParams.namespace_id === "string"
          ? rawParams.namespace_id
          : undefined,
      cursor:
        typeof rawParams.cursor === "string" ? rawParams.cursor : undefined,
      includeIntended,
      includeObserved,
      equals: equalsFilter,
    });

    this.assertEpochUnchanged(startEpoch, startBranchId);

    const filteredItems = page.items.map((item) => ({
      ...item,
      intended: includeIntended ? item.intended : null,
      observed: includeObserved ? item.observed : null,
    }));

    const sanitized = sanitizeSecretPayload({
      ...page,
      items: filteredItems,
    });

    const serializedBytes = utf8ByteLength(JSON.stringify(sanitized));
    if (serializedBytes > MAX_ENTITY_QUERY_BYTES) {
      throw new BridgeRpcFailure(
        "PAYLOAD_TOO_LARGE",
        "PAYLOAD_TOO_LARGE: Entity response exceeded the 2 MiB Host SDK cap. Reduce limit or filter fields.",
      );
    }

    return sanitized;
  }

  private async handleQuerySubgraph(
    ctx: HostBridgeRuntimeContext,
    rawParams: unknown,
  ): Promise<{ result: SubgraphQueryChunk; transfer?: Transferable[] }> {
    this.assertCapability(ctx, "read_relations");
    const params = isPlainRecord(rawParams) ? rawParams : {};

    const encoding =
      params.encoding === undefined ? "json-v1" : params.encoding;
    if (encoding !== "json-v1" && encoding !== "typed-arrays-v1") {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        'INVALID_PARAMS: encoding must be "json-v1" or "typed-arrays-v1".',
        -32602,
      );
    }

    let maxHops = 2;
    if (params.max_hops !== undefined) {
      if (
        typeof params.max_hops !== "number" ||
        !Number.isInteger(params.max_hops) ||
        params.max_hops < 1 ||
        params.max_hops > MAX_SUBGRAPH_HOPS
      ) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: max_hops must be an integer between 1 and ${MAX_SUBGRAPH_HOPS}.`,
          -32602,
        );
      }
      maxHops = params.max_hops;
    }

    let maxNodes = 200;
    if (params.max_nodes !== undefined) {
      if (
        typeof params.max_nodes !== "number" ||
        !Number.isInteger(params.max_nodes) ||
        params.max_nodes < 1 ||
        params.max_nodes > MAX_SUBGRAPH_NODES_PER_CHUNK
      ) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: max_nodes must be an integer between 1 and ${MAX_SUBGRAPH_NODES_PER_CHUNK}.`,
          -32602,
        );
      }
      maxNodes = params.max_nodes;
    }

    const rawRootId =
      typeof params.root_id === "string"
        ? params.root_id
        : typeof params.seed_id === "string"
          ? params.seed_id
          : ctx.targetEntity?.entity_id ?? "";
    const rootId = rawRootId.trim();
    if (rootId.length === 0) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: data.querySubgraph requires root_id or target_entity.",
        -32602,
      );
    }

    const rootKind = (
      typeof params.root_kind === "string"
        ? params.root_kind
        : ctx.targetEntity?.schema_kind ?? ""
    ).trim();
    if (rootKind.length > 0 && !this.isKindAllowed(rootKind)) {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        `CAPABILITY_DENIED: Schema Kind "${rootKind}" is outside requested_capabilities.schema_kinds.`,
        -32600,
      );
    }

    const canReadIntended = this.isPlaneAllowed("intended");
    const canReadObserved = this.isPlaneAllowed("observed");
    if (!canReadIntended && !canReadObserved) {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        "CAPABILITY_DENIED: UI Extension has zero readable planes.",
        -32600,
      );
    }

    let planeParam: string | undefined;
    if (typeof params.plane === "string" && params.plane.trim().length > 0) {
      const p = params.plane.trim();
      if (
        (p === "intended" && !canReadIntended) ||
        (p === "observed" && !canReadObserved)
      ) {
        throw new BridgeRpcFailure(
          "CAPABILITY_DENIED",
          `CAPABILITY_DENIED: Plane "${p}" is outside requested_capabilities.planes.`,
          -32600,
        );
      }
      planeParam = p;
    } else if (canReadIntended && !canReadObserved) {
      planeParam = "intended";
    } else if (!canReadIntended && canReadObserved) {
      planeParam = "observed";
    }

    const remainingSessionNodes = Math.max(
      0,
      MAX_SUBGRAPH_SESSION_NODES - this.sessionSubgraphNodes,
    );
    if (remainingSessionNodes === 0) {
      if (encoding === "typed-arrays-v1") {
        const emptyTyped: TypedArraysSubgraphChunk = {
          encoding: "typed-arrays-v1",
          truncated: true,
          kindTable: [],
          nodeIds: [],
          nodeKindIdx: new Uint16Array(0),
          nodeDriftFlag: new Uint8Array(0),
          edgeSrcIdx: new Uint32Array(0),
          edgeDstIdx: new Uint32Array(0),
          edgeKindIdx: new Uint16Array(0),
        };
        return {
          result: emptyTyped,
          transfer: [
            emptyTyped.nodeKindIdx.buffer,
            emptyTyped.nodeDriftFlag.buffer,
            emptyTyped.edgeSrcIdx.buffer,
            emptyTyped.edgeDstIdx.buffer,
            emptyTyped.edgeKindIdx.buffer,
          ],
        };
      }
      return {
        result: {
          encoding: "json-v1",
          snapshot_id: ctx.branch.snapshot_id,
          truncated: true,
          nodes: [],
          edges: [],
        },
      };
    }

    const effectiveCap = Math.min(maxNodes, remainingSessionNodes);
    const startEpoch = ctx.contextEpoch;
    const startBranchId = ctx.branch.branch_id;
    const pinnedSeq = ctx.branch.snapshot_seq;

    const nodesById = new Map<string, EntityRecord>();
    const edgesByKey = new Map<string, NeighborhoodRelation>();
    const visitedSeeds = new Set<string>();
    let frontier: Array<{ id: string; kind: string }> = [
      { id: rootId, kind: rootKind },
    ];
    let remainingHops = maxHops;
    let requestsMade = 0;
    let truncated = maxNodes > remainingSessionNodes;

    while (
      remainingHops > 0 &&
      frontier.length > 0 &&
      nodesById.size < effectiveCap &&
      requestsMade < MAX_SUBGRAPH_BFS_REQUESTS
    ) {
      const stepHops = Math.min(2, remainingHops);
      const nextFrontierMap = new Map<string, string>();

      for (const seed of frontier) {
        if (
          visitedSeeds.has(seed.id) ||
          nodesById.size >= effectiveCap ||
          requestsMade >= MAX_SUBGRAPH_BFS_REQUESTS
        ) {
          continue;
        }
        visitedSeeds.add(seed.id);
        requestsMade += 1;

        const page = await this.api.queryNeighborhood(startBranchId, {
          kind: seed.kind,
          entityId: seed.id,
          maxHops: stepHops,
          maxEntities: Math.min(200, effectiveCap),
          maxRelations: 500,
          plane: planeParam,
          snapshotSeq: pinnedSeq,
        });

        this.assertEpochUnchanged(startEpoch, startBranchId);

        if (page.truncated) {
          truncated = true;
        }

        for (const entity of page.entities) {
          if (!this.isKindAllowed(entity.kind_id)) {
            continue;
          }
          if (!nodesById.has(entity.entity_id)) {
            if (nodesById.size >= effectiveCap) {
              truncated = true;
              break;
            }
            nodesById.set(entity.entity_id, entity);
          }
        }

        for (const rel of page.relations) {
          if (
            !this.isKindAllowed(rel.from_kind) ||
            !this.isKindAllowed(rel.to_kind)
          ) {
            continue;
          }
          if (
            (rel.plane === "intended" && !canReadIntended) ||
            (rel.plane === "observed" && !canReadObserved)
          ) {
            continue;
          }
          const edgeKey = `${rel.from_kind}:${rel.from_id}->${rel.rel_type}:${rel.plane}->${rel.to_kind}:${rel.to_id}`;
          edgesByKey.set(edgeKey, rel);

          if (!visitedSeeds.has(rel.to_id)) {
            nextFrontierMap.set(rel.to_id, rel.to_kind);
          }
          if (!visitedSeeds.has(rel.from_id)) {
            nextFrontierMap.set(rel.from_id, rel.from_kind);
          }
        }
      }

      remainingHops -= stepHops;
      if (remainingHops > 0) {
        frontier = Array.from(nextFrontierMap.entries()).map(([id, kind]) => ({
          id,
          kind,
        }));
      }
    }

    if (
      remainingHops > 0 &&
      frontier.some((f) => !visitedSeeds.has(f.id))
    ) {
      truncated = true;
    }

    const openDriftEntities = new Set<string>();
    if (this.getEffectiveCapabilities(ctx).has("read_drift")) {
      try {
        const driftPage = await this.api.listDrift(startBranchId);
        this.assertEpochUnchanged(startEpoch, startBranchId);
        for (const d of driftPage.items) {
          if (d.status === "open" && this.isKindAllowed(d.kind_id)) {
            openDriftEntities.add(d.entity_id);
          }
        }
      } catch (err) {
        if (err instanceof BridgeRpcFailure) {
          throw err;
        }
      }
    }

    const orderedEntities = Array.from(nodesById.values());
    this.sessionSubgraphNodes += orderedEntities.length;

    const nodeIndexById = new Map<string, number>();
    orderedEntities.forEach((ent, idx) => {
      nodeIndexById.set(ent.entity_id, idx);
    });

    const validEdges = Array.from(edgesByKey.values()).filter(
      (rel) =>
        nodeIndexById.has(rel.from_id) && nodeIndexById.has(rel.to_id),
    );

    if (encoding === "typed-arrays-v1") {
      const kindTable: string[] = [];
      const kindIndexMap = new Map<string, number>();
      const internKind = (name: string): number => {
        const existing = kindIndexMap.get(name);
        if (existing !== undefined) {
          return existing;
        }
        const idx = kindTable.length;
        kindTable.push(name);
        kindIndexMap.set(name, idx);
        return idx;
      };

      const nodeCount = orderedEntities.length;
      const nodeIds = new Array<string>(nodeCount);
      const nodeKindIdx = new Uint16Array(nodeCount);
      const nodeDriftFlag = new Uint8Array(nodeCount);

      for (let i = 0; i < nodeCount; i += 1) {
        const ent = orderedEntities[i]!;
        nodeIds[i] = ent.entity_id;
        nodeKindIdx[i] = internKind(ent.kind_id);
        nodeDriftFlag[i] = openDriftEntities.has(ent.entity_id) ? 1 : 0;
      }

      const edgeCount = validEdges.length;
      const edgeSrcIdx = new Uint32Array(edgeCount);
      const edgeDstIdx = new Uint32Array(edgeCount);
      const edgeKindIdx = new Uint16Array(edgeCount);

      for (let e = 0; e < edgeCount; e += 1) {
        const rel = validEdges[e]!;
        edgeSrcIdx[e] = nodeIndexById.get(rel.from_id) ?? 0;
        edgeDstIdx[e] = nodeIndexById.get(rel.to_id) ?? 0;
        edgeKindIdx[e] = internKind(rel.rel_type);
      }

      const chunk: TypedArraysSubgraphChunk = {
        encoding: "typed-arrays-v1",
        truncated,
        kindTable,
        nodeIds,
        nodeKindIdx,
        nodeDriftFlag,
        edgeSrcIdx,
        edgeDstIdx,
        edgeKindIdx,
      };

      return {
        result: chunk,
        transfer: [
          nodeKindIdx.buffer,
          nodeDriftFlag.buffer,
          edgeSrcIdx.buffer,
          edgeDstIdx.buffer,
          edgeKindIdx.buffer,
        ],
      };
    }

    const jsonNodes: JsonSubgraphNode[] = orderedEntities.map((ent) =>
      sanitizeSecretPayload({
        entity_id: ent.entity_id,
        kind_id: ent.kind_id,
        has_open_drift: openDriftEntities.has(ent.entity_id),
        intended: canReadIntended ? ent.intended : null,
        observed: canReadObserved ? ent.observed : null,
      }),
    );
    const jsonEdges: JsonSubgraphEdge[] = validEdges.map((rel) => ({
      from_kind: rel.from_kind,
      from_id: rel.from_id,
      to_kind: rel.to_kind,
      to_id: rel.to_id,
      rel_type: rel.rel_type,
      plane: rel.plane,
    }));

    const jsonChunk: JsonSubgraphChunk = {
      encoding: "json-v1",
      snapshot_id: ctx.branch.snapshot_id,
      truncated,
      nodes: jsonNodes,
      edges: jsonEdges,
    };

    return { result: jsonChunk };
  }

  private async handleGetDrift(
    ctx: HostBridgeRuntimeContext,
    rawParams: unknown,
  ): Promise<unknown> {
    this.assertCapability(ctx, "read_drift");
    const params = isPlainRecord(rawParams) ? rawParams : {};

    let limit = MAX_DRIFT_QUERY_LIMIT;
    if (params.limit !== undefined) {
      if (
        typeof params.limit !== "number" ||
        !Number.isInteger(params.limit) ||
        params.limit < 1 ||
        params.limit > MAX_DRIFT_QUERY_LIMIT
      ) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: limit must be an integer between 1 and ${MAX_DRIFT_QUERY_LIMIT}.`,
          -32602,
        );
      }
      limit = params.limit;
    }

    const filterKind =
      typeof params.kind === "string" && params.kind.trim().length > 0
        ? params.kind.trim()
        : undefined;
    if (filterKind !== undefined && !this.isKindAllowed(filterKind)) {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        `CAPABILITY_DENIED: Schema Kind "${filterKind}" is outside requested_capabilities.schema_kinds.`,
        -32600,
      );
    }

    const filterEntityId =
      typeof params.entity_id === "string" &&
      params.entity_id.trim().length > 0
        ? params.entity_id.trim()
        : undefined;

    const startEpoch = ctx.contextEpoch;
    const startBranchId = ctx.branch.branch_id;

    const page = await this.api.listDrift(startBranchId);
    this.assertEpochUnchanged(startEpoch, startBranchId);

    const canReadIntended = this.isPlaneAllowed("intended");
    const canReadObserved = this.isPlaneAllowed("observed");

    const matching = page.items.filter((item) => {
      if (!this.isKindAllowed(item.kind_id)) {
        return false;
      }
      if (filterKind !== undefined && item.kind_id !== filterKind) {
        return false;
      }
      if (filterEntityId !== undefined && item.entity_id !== filterEntityId) {
        return false;
      }
      return true;
    });

    const sliced = matching.slice(0, limit).map((item) => ({
      ...item,
      intended_value: canReadIntended ? item.intended_value : null,
      observed_value: canReadObserved ? item.observed_value : null,
    }));

    return sanitizeSecretPayload({
      branch_id: page.branch_id,
      snapshot_id: ctx.branch.snapshot_id,
      items: sliced,
      truncated: page.truncated || matching.length > limit,
    });
  }

  private async handleAssetsRead(
    rawParams: unknown,
  ): Promise<{ result: ArrayBuffer; transfer: Transferable[] }> {
    const rawPath =
      typeof rawParams === "string"
        ? rawParams
        : Array.isArray(rawParams) && typeof rawParams[0] === "string"
          ? rawParams[0]
          : isPlainRecord(rawParams)
            ? rawParams.path
            : undefined;

    const relPath = normalizeRelativeAssetPath(rawPath);
    if (relPath === null) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: assets.read requires a safe relative bundle path.",
        -32602,
      );
    }

    const digests = this.plugin.asset_digests;
    if (
      !isPlainRecord(digests) ||
      !Object.prototype.hasOwnProperty.call(digests, relPath)
    ) {
      throw new BridgeRpcFailure(
        "ASSET_NOT_ALLOWLISTED",
        `ASSET_NOT_ALLOWLISTED: Asset "${relPath}" is absent from verified plugin asset_digests.`,
        -32600,
      );
    }

    const expectedDigest = digests[relPath];
    if (
      typeof expectedDigest !== "string" ||
      !SHA256_DIGEST_RE.test(expectedDigest)
    ) {
      throw new BridgeRpcFailure(
        "ASSET_DIGEST_INVALID",
        `ASSET_DIGEST_INVALID: Manifest digest for "${relPath}" is malformed.`,
      );
    }

    const basePrefix = this.plugin.base_url.endsWith("/")
      ? this.plugin.base_url
      : `${this.plugin.base_url}/`;
    const assetUrl = `${basePrefix}${relPath}`;

    let response: Response;
    try {
      response = await this.fetchImpl(assetUrl, {
        method: "GET",
        credentials: "omit",
        headers: { "Cache-Control": "no-store" },
      });
    } catch {
      throw new BridgeRpcFailure(
        "ASSET_FETCH_FAILED",
        `ASSET_FETCH_FAILED: Host could not read bundle asset "${relPath}".`,
      );
    }

    if (!response.ok) {
      throw new BridgeRpcFailure(
        "ASSET_NOT_FOUND",
        `ASSET_NOT_FOUND: Bundle asset "${relPath}" returned HTTP ${response.status}.`,
      );
    }

    const buf = await response.arrayBuffer();
    if (buf.byteLength > MAX_ASSET_BYTES) {
      throw new BridgeRpcFailure(
        "ASSET_SIZE_CAP_EXCEEDED",
        `ASSET_SIZE_CAP_EXCEEDED: Asset "${relPath}" exceeds the 8 MiB per-asset cap.`,
      );
    }
    if (this.sessionAssetBytes + buf.byteLength > MAX_SESSION_ASSET_BYTES) {
      throw new BridgeRpcFailure(
        "ASSET_SESSION_CAP_EXCEEDED",
        `ASSET_SESSION_CAP_EXCEEDED: Reading "${relPath}" exceeds the 32 MiB session asset cap.`,
      );
    }

    const digestBuffer = await globalThis.crypto.subtle.digest("SHA-256", buf);
    const actualDigest = `sha256:${bufferToHexLower(digestBuffer)}`;
    if (actualDigest !== expectedDigest.toLowerCase()) {
      throw new BridgeRpcFailure(
        "ASSET_DIGEST_MISMATCH",
        `ASSET_DIGEST_MISMATCH: Asset "${relPath}" failed SHA-256 verification.`,
      );
    }

    this.sessionAssetBytes += buf.byteLength;
    return {
      result: buf,
      transfer: [buf],
    };
  }

  private async handleMutationPropose(
    ctx: HostBridgeRuntimeContext,
    rawParams: unknown,
  ): Promise<unknown> {
    this.assertCapability(ctx, "propose_mutation");
    if (!this.isPlaneAllowed("intended")) {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        'CAPABILITY_DENIED: UI Extension lacks "intended" plane permission for mutation.propose.',
        -32600,
      );
    }

    if (!isPlainRecord(rawParams)) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: mutation.propose requires a request object.",
        -32602,
      );
    }

    const expectedEpoch = rawParams.expected_context_epoch;
    const expectedBranchId = rawParams.expected_branch_id;
    const idempotencyKey =
      typeof rawParams.idempotency_key === "string"
        ? rawParams.idempotency_key.trim()
        : "";
    const rationale =
      typeof rawParams.rationale === "string" &&
      rawParams.rationale.trim().length > 0
        ? maskSecretsInText(rawParams.rationale.trim().slice(0, 512))
        : undefined;
    const rawOps = rawParams.ops;

    if (
      typeof expectedEpoch !== "number" ||
      !Number.isSafeInteger(expectedEpoch) ||
      typeof expectedBranchId !== "number" ||
      !Number.isSafeInteger(expectedBranchId) ||
      idempotencyKey.length === 0 ||
      idempotencyKey.length > 128 ||
      !Array.isArray(rawOps) ||
      rawOps.length === 0 ||
      rawOps.length > MAX_MUTATION_OPS
    ) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: mutation.propose requires expected_context_epoch, expected_branch_id, idempotency_key, and 1..50 ops.",
        -32602,
      );
    }

    if (expectedBranchId === 0 || ctx.branch.branch_id === 0) {
      throw new BridgeRpcFailure(
        "DIRECT_MAIN_WRITE_FORBIDDEN",
        formatApiError({ code: "DIRECT_MAIN_WRITE_FORBIDDEN" }),
      );
    }

    if (
      expectedEpoch !== ctx.contextEpoch ||
      expectedBranchId !== ctx.branch.branch_id
    ) {
      throw new BridgeRpcFailure(
        "CONTEXT_CHANGED",
        formatApiError({ code: "CONTEXT_CHANGED" }),
      );
    }

    if (ctx.branch.mode !== "branch_write") {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        "CAPABILITY_DENIED: Active Branch Context is not in branch_write mode.",
        -32600,
      );
    }

    const cleanOps: EntityMutationInput[] = [];
    for (let i = 0; i < rawOps.length; i += 1) {
      const item = rawOps[i];
      if (!isPlainRecord(item)) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: ops[${i}] must be an object.`,
          -32602,
        );
      }
      const opType = item.op;
      if (opType !== "create" && opType !== "update" && opType !== "delete") {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: ops[${i}].op must be "create", "update", or "delete".`,
          -32602,
        );
      }
      if (item.plane !== undefined && item.plane !== "intended") {
        throw new BridgeRpcFailure(
          "CAPABILITY_DENIED",
          `CAPABILITY_DENIED: ops[${i}] cannot target plane "${String(item.plane)}".`,
          -32600,
        );
      }
      const kindId =
        typeof item.kind_id === "string" ? item.kind_id.trim() : "";
      const entityId =
        typeof item.entity_id === "string" ? item.entity_id.trim() : "";
      if (kindId.length === 0 || entityId.length === 0) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: ops[${i}] requires kind_id and entity_id.`,
          -32602,
        );
      }
      if (!this.isKindAllowed(kindId)) {
        throw new BridgeRpcFailure(
          "CAPABILITY_DENIED",
          `CAPABILITY_DENIED: Schema Kind "${kindId}" is outside requested_capabilities.schema_kinds.`,
          -32600,
        );
      }
      if (
        (opType === "create" || opType === "update") &&
        !isPlainRecord(item.fields)
      ) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: ops[${i}].fields must be a plain object.`,
          -32602,
        );
      }

      const normalizedOp: EntityMutationInput = {
        op: opType,
        kind_id: kindId,
        entity_id: entityId,
        plane: "intended",
      };
      if (
        typeof item.namespace_id === "string" &&
        item.namespace_id.trim().length > 0
      ) {
        normalizedOp.namespace_id = item.namespace_id.trim();
      }
      if (isPlainRecord(item.fields)) {
        normalizedOp.fields = { ...item.fields };
      }
      cleanOps.push(normalizedOp);
    }

    if (this.onRequestMutationConfirm === undefined) {
      throw new BridgeRpcFailure(
        "HOST_CONFIRMATION_UNAVAILABLE",
        "HOST_CONFIRMATION_UNAVAILABLE: Host mutation confirmation sheet is unavailable.",
      );
    }

    if (this.openProposalLock) {
      throw new BridgeRpcFailure(
        "PROPOSAL_ALREADY_OPEN",
        "PROPOSAL_ALREADY_OPEN: Complete or reject the open Mutation confirmation sheet first.",
      );
    }

    this.openProposalLock = true;
    const pinnedSnapshotId = ctx.branch.snapshot_id;
    const pinnedSnapshotSeq = ctx.branch.snapshot_seq;
    const pinnedBranchName = ctx.branch.branch_name;

    try {
      const entityCache = new Map<string, EntityRecord | null>();
      for (const opItem of cleanOps) {
        const cacheKey = `${opItem.kind_id}\u0000${opItem.entity_id}`;
        if (entityCache.has(cacheKey)) {
          continue;
        }
        try {
          const existing = await this.api.getEntity(
            expectedBranchId,
            opItem.kind_id,
            opItem.entity_id,
            pinnedSnapshotSeq,
          );
          entityCache.set(cacheKey, existing);
        } catch (err) {
          if (
            err instanceof MarrowApiError &&
            (err.status === 404 || err.code === "NOT_FOUND")
          ) {
            entityCache.set(cacheKey, null);
          } else {
            throw err;
          }
        }
      }

      this.assertEpochUnchanged(
        expectedEpoch,
        expectedBranchId,
        pinnedSnapshotId,
      );

      const fieldDiffs: ProposedFieldDiff[] = [];
      for (let i = 0; i < cleanOps.length; i += 1) {
        const opItem = cleanOps[i]!;
        const existing =
          entityCache.get(`${opItem.kind_id}\u0000${opItem.entity_id}`) ?? null;
        const beforeIntended = existing?.intended ?? {};
        const managedFields = existing?.managed_fields ?? {};

        if (opItem.op === "delete") {
          const deleteKeys = Object.keys(beforeIntended).sort();
          if (deleteKeys.length === 0) {
            fieldDiffs.push({
              key: `${i}:${opItem.kind_id}:${opItem.entity_id}:(entity)`,
              kindId: opItem.kind_id,
              entityId: opItem.entity_id,
              op: "delete",
              fieldName: "(entity)",
              beforeValue: existing !== null ? "present" : null,
              afterValue: null,
              isSecretRef: false,
            });
          } else {
            for (const fieldName of deleteKeys) {
              const rawBefore = beforeIntended[fieldName];
              fieldDiffs.push({
                key: `${i}:${opItem.kind_id}:${opItem.entity_id}:${fieldName}`,
                kindId: opItem.kind_id,
                entityId: opItem.entity_id,
                op: "delete",
                fieldName,
                beforeValue: sanitizeDiffValue(rawBefore),
                afterValue: null,
                ownerPrincipalId: managedFields[fieldName],
                isSecretRef: isSecretRefUri(rawBefore),
              });
            }
          }
        } else {
          const proposedFields = opItem.fields ?? {};
          for (const fieldName of Object.keys(proposedFields).sort()) {
            const rawBefore =
              opItem.op === "create"
                ? null
                : (beforeIntended[fieldName] ?? null);
            const rawAfter = proposedFields[fieldName] ?? null;
            fieldDiffs.push({
              key: `${i}:${opItem.kind_id}:${opItem.entity_id}:${fieldName}`,
              kindId: opItem.kind_id,
              entityId: opItem.entity_id,
              op: opItem.op,
              fieldName,
              beforeValue: sanitizeDiffValue(rawBefore),
              afterValue: sanitizeDiffValue(rawAfter),
              ownerPrincipalId: managedFields[fieldName],
              isSecretRef:
                isSecretRefUri(rawBefore) || isSecretRefUri(rawAfter),
            });
          }
        }
      }

      const proposalId = `extprop-${this.instanceId}-${++this.nextProposalSeq}`;

      return await new Promise<unknown>((resolve, reject) => {
        let settled = false;

        const resolveConfirm = (receipt: CommitMutationResponse): void => {
          if (settled) {
            return;
          }
          settled = true;
          this.openProposalLock = false;
          this.activeProposalReject = null;
          resolve({
            committed: true,
            branch_id: receipt.branch_id,
            snapshot_seq: receipt.snapshot_seq,
            snapshot_id: receipt.snapshot_id,
            provenance_id: receipt.provenance_id,
            context_epoch: expectedEpoch,
          });
        };

        const rejectProposal = (reason?: {
          code: string;
          message: string;
        }): void => {
          if (settled) {
            return;
          }
          settled = true;
          this.openProposalLock = false;
          this.activeProposalReject = null;
          const code = reason?.code ?? "OPERATOR_REJECTED";
          const message =
            reason?.message ??
            "OPERATOR_REJECTED: The operator rejected the proposed Mutation.";
          reject(new BridgeRpcFailure(code, message));
        };

        this.activeProposalReject = rejectProposal;

        const proposal: PendingMutationProposal = {
          proposalId,
          extensionId: this.plugin.id,
          extensionVersion: this.plugin.version,
          extensionInstanceId: this.instanceId,
          slotId: this.slot.slot_id,
          idempotencyKey,
          rationale,
          expectedContextEpoch: expectedEpoch,
          expectedBranchId,
          expectedBranchName: pinnedBranchName,
          expectedSnapshotId: pinnedSnapshotId,
          ops: cleanOps,
          fieldDiffs,
          diffs: fieldDiffs,
          resolveConfirm,
          rejectProposal,
          rejectConfirm: rejectProposal,
        };

        this.onRequestMutationConfirm?.(proposal);
      });
    } catch (err) {
      this.openProposalLock = false;
      this.activeProposalReject = null;
      throw err;
    }
  }

  private async handleClipboardWrite(
    ctx: HostBridgeRuntimeContext,
    rawParams: unknown,
  ): Promise<{ ok: true }> {
    if (!this.plugin.clipboard_write) {
      throw new BridgeRpcFailure(
        "CAPABILITY_DENIED",
        `CAPABILITY_DENIED: Manifest clipboard_write is false for ${this.plugin.id}.`,
        -32600,
      );
    }
    this.assertCapability(ctx, "clipboard_write");

    if (!this.hasUserActivationFn()) {
      throw new BridgeRpcFailure(
        "USER_ACTIVATION_REQUIRED",
        "USER_ACTIVATION_REQUIRED: Clipboard write requires an active operator gesture.",
      );
    }

    const text =
      typeof rawParams === "string"
        ? rawParams
        : isPlainRecord(rawParams) && typeof rawParams.text === "string"
          ? rawParams.text
          : null;

    if (text === null || utf8ByteLength(text) > MAX_CLIPBOARD_BYTES) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: clipboard.writeText requires plain text up to 64 KiB.",
        -32602,
      );
    }

    await this.writeClipboardFn(text);
    return { ok: true };
  }

  private handleUiResize(rawParams: unknown): { height_px: number } {
    const now = this.nowMs();
    this.resizeTimestampsMs = this.resizeTimestampsMs.filter(
      (ts) => now - ts < 1000,
    );
    if (this.resizeTimestampsMs.length >= MAX_RESIZE_PER_SEC) {
      throw new BridgeRpcFailure(
        "RATE_LIMIT_EXCEEDED",
        `RATE_LIMIT_EXCEEDED: ui.resize exceeds ${MAX_RESIZE_PER_SEC} requests per second.`,
      );
    }
    this.resizeTimestampsMs.push(now);

    const candidateHeight =
      typeof rawParams === "number"
        ? rawParams
        : Array.isArray(rawParams)
          ? rawParams[0]
          : isPlainRecord(rawParams)
            ? (rawParams.height ?? rawParams.height_px)
            : undefined;

    const clamped = clampFrameHeightPx(candidateHeight, this.slot.layout);
    if (clamped === null) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: ui.resize requires a finite numeric pixel height.",
        -32602,
      );
    }

    this.onResize?.(clamped);
    return { height_px: clamped };
  }

  private handleUiNavigate(
    ctx: HostBridgeRuntimeContext,
    rawParams: unknown,
  ): { ok: true; target: RpcNavigationTarget } {
    let target: RpcNavigationTarget | null = null;

    const parseStringRoute = (
      rawRoute: string,
    ): RpcNavigationTarget | null => {
      const trimmed = rawRoute.trim();
      if (
        trimmed.length === 0 ||
        trimmed.length > 256 ||
        trimmed.startsWith("/") ||
        trimmed.includes("//") ||
        trimmed.includes("..") ||
        trimmed.includes("\\") ||
        trimmed.includes(":") ||
        trimmed.includes("?") ||
        trimmed.includes("#") ||
        /\s/.test(trimmed)
      ) {
        return null;
      }
      const parts = trimmed.split("/");
      if (parts[0] === "entity") {
        if (
          parts.length === 3 &&
          SAFE_NAV_SEGMENT_RE.test(parts[1] ?? "") &&
          SAFE_NAV_SEGMENT_RE.test(parts[2] ?? "")
        ) {
          return { route: "entity", kindId: parts[1]!, id: parts[2]! };
        }
        if (parts.length === 2 && SAFE_NAV_SEGMENT_RE.test(parts[1] ?? "")) {
          const out: RpcNavigationTarget = {
            route: "entity",
            id: parts[1]!,
          };
          if (ctx.targetEntity?.schema_kind) {
            out.kindId = ctx.targetEntity.schema_kind;
          }
          return out;
        }
        return null;
      }
      if (
        (parts[0] === "branch" || parts[0] === "drift") &&
        parts.length === 2 &&
        SAFE_NAV_SEGMENT_RE.test(parts[1] ?? "")
      ) {
        return { route: parts[0], id: parts[1]! };
      }
      return null;
    };

    if (typeof rawParams === "string") {
      target = parseStringRoute(rawParams);
    } else if (isPlainRecord(rawParams)) {
      if (typeof rawParams.path === "string") {
        target = parseStringRoute(rawParams.path);
      } else if (
        typeof rawParams.route === "string" &&
        rawParams.route.includes("/")
      ) {
        target = parseStringRoute(rawParams.route);
      } else if (
        (rawParams.route === "entity" ||
          rawParams.route === "branch" ||
          rawParams.route === "drift") &&
        typeof rawParams.id === "string" &&
        SAFE_NAV_SEGMENT_RE.test(rawParams.id) &&
        !rawParams.id.includes("..")
      ) {
        const rawKind = rawParams.kindId ?? rawParams.kind_id;
        if (
          rawKind !== undefined &&
          (typeof rawKind !== "string" ||
            !SAFE_NAV_SEGMENT_RE.test(rawKind) ||
            rawKind.includes(".."))
        ) {
          target = null;
        } else {
          target = {
            route: rawParams.route,
            id: rawParams.id,
          };
          if (typeof rawKind === "string") {
            target.kindId = rawKind;
          }
        }
      }
    }

    if (target === null) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: ui.navigate accepts only allowlisted relative entity, branch, or drift routes.",
        -32602,
      );
    }

    this.onNavigate?.(target);
    return { ok: true, target };
  }

  private async handleOpenHostModal(
    rawParams: unknown,
  ): Promise<HostModalResult> {
    const now = this.nowMs();
    if (now - this.lastModalOpenedAtMs < MIN_MODAL_INTERVAL_MS) {
      throw new BridgeRpcFailure(
        "RATE_LIMIT_EXCEEDED",
        "RATE_LIMIT_EXCEEDED: ui.openHostModal allows at most 1 modal every 2 seconds.",
      );
    }
    if (this.openHostModalLock) {
      throw new BridgeRpcFailure(
        "MODAL_ALREADY_OPEN",
        "MODAL_ALREADY_OPEN: A host modal is already open for this UI Extension.",
      );
    }
    if (!isPlainRecord(rawParams)) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: ui.openHostModal requires a descriptor object.",
        -32602,
      );
    }

    for (const key of Object.getOwnPropertyNames(rawParams)) {
      if (!HOST_MODAL_ALLOWED_KEYS.has(key)) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: Disallowed modal descriptor field "${key}".`,
          -32602,
        );
      }
    }

    const rawTitle =
      typeof rawParams.title === "string" ? rawParams.title.trim() : "";
    if (rawTitle.length === 0 || rawTitle.length > 120) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: ui.openHostModal requires a title up to 120 characters.",
        -32602,
      );
    }

    const astValidation = validateDeclarativeAst(rawParams.body);
    if (!astValidation.ok) {
      throw new BridgeRpcFailure(
        "INVALID_AST",
        `INVALID_AST: ${astValidation.reason}`,
        -32602,
      );
    }

    const descriptor: HostModalDescriptor & { attribution: string } = {
      title: maskSecretsInText(rawTitle),
      body: astValidation.node,
      attribution: `Requested by ${this.plugin.id}@${this.plugin.version}`,
    };
    if (typeof rawParams.confirm_label === "string") {
      descriptor.confirm_label = maskSecretsInText(
        rawParams.confirm_label.trim().slice(0, 48),
      );
    }
    if (typeof rawParams.cancel_label === "string") {
      descriptor.cancel_label = maskSecretsInText(
        rawParams.cancel_label.trim().slice(0, 48),
      );
    }

    this.lastModalOpenedAtMs = now;
    if (this.onOpenHostModal === undefined) {
      return { outcome: "dismissed" };
    }

    this.openHostModalLock = true;
    try {
      return await this.onOpenHostModal(descriptor);
    } finally {
      this.openHostModalLock = false;
    }
  }

  private handleEventsSubscribe(rawParams: unknown): {
    subscribed: SubscribableEventTopic[];
  } {
    const rawTopics: unknown[] =
      typeof rawParams === "string"
        ? [rawParams]
        : isPlainRecord(rawParams) && typeof rawParams.topic === "string"
          ? [rawParams.topic]
          : isPlainRecord(rawParams) && Array.isArray(rawParams.topics)
            ? rawParams.topics
            : [];

    if (rawTopics.length === 0) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: events.subscribe requires an allowlisted topic.",
        -32602,
      );
    }

    for (const entry of rawTopics) {
      if (typeof entry !== "string" || !EVENT_TOPIC_SET.has(entry)) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          `INVALID_PARAMS: Unknown event topic "${String(entry)}".`,
          -32602,
        );
      }
      const topic = entry as SubscribableEventTopic;
      if (
        !this.subscriptions.has(topic) &&
        this.subscriptions.size >= MAX_EVENT_SUBSCRIPTIONS
      ) {
        throw new BridgeRpcFailure(
          "SUBSCRIPTION_LIMIT_EXCEEDED",
          `SUBSCRIPTION_LIMIT_EXCEEDED: UI Extension exceeded ${MAX_EVENT_SUBSCRIPTIONS} event subscriptions.`,
        );
      }
      this.subscriptions.add(topic);
    }

    return {
      subscribed: Array.from(this.subscriptions),
    };
  }

  private handleUiInitialize(
    ctx: HostBridgeRuntimeContext,
    rawParams: unknown,
  ): Record<string, unknown> {
    const isMcpApp = Boolean(
      isPlainRecord(rawParams) &&
        (rawParams.profile === "mcp-app" ||
          rawParams.mimeType === "text/html;profile=mcp-app"),
    );
    const snap: TokenSyncSnapshot = this.tokenSync?.getSnapshot() ?? {
      design_tokens: { ...DEFAULT_LIGHT_TOKENS },
      color_scheme: "light",
      density: "default",
    };

    return {
      protocolVersion: "2026-01-26",
      hostInfo: { name: "marrow-workbench", version: "1.0.0" },
      capabilities: {
        granted: Array.from(this.getEffectiveCapabilities(ctx)),
      },
      context_epoch: ctx.contextEpoch,
      active_branch_context: ctx.branch,
      target_entity: ctx.targetEntity,
      color_scheme: snap.color_scheme,
      density: snap.density,
      design_tokens: snap.design_tokens,
      ...(isMcpApp ? { wb_token_aliases: buildMcpAppsWbAliases(snap) } : {}),
      host_tokens_css: formatHostTokensStyleCss(snap, {
        includeMcpWbAliases: isMcpApp,
      }),
    };
  }

  private handleUiUpdateModelContext(rawParams: unknown): { ok: true } {
    if (!isPlainRecord(rawParams)) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: ui/update-model-context requires a plain object.",
        -32602,
      );
    }

    let rawContext: Record<string, unknown> = rawParams;
    if (Object.keys(rawParams).length === 1 && "context" in rawParams) {
      if (!isPlainRecord(rawParams.context)) {
        throw new BridgeRpcFailure(
          "INVALID_PARAMS",
          "INVALID_PARAMS: ui/update-model-context context field must be a plain object.",
          -32602,
        );
      }
      rawContext = rawParams.context;
    }

    let serialized: string;
    try {
      serialized = JSON.stringify(rawContext);
    } catch {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: ui/update-model-context payload must be JSON-serializable.",
        -32602,
      );
    }

    if (utf8ByteLength(serialized) > MAX_MODEL_CONTEXT_BYTES) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        `INVALID_PARAMS: ui/update-model-context exceeds ${MAX_MODEL_CONTEXT_BYTES} UTF-8 bytes.`,
        -32602,
      );
    }

    const sanitizedRecord = sanitizeSecretPayload(rawContext);
    this.onUpdateModelContext?.(this.plugin.id, sanitizedRecord);
    return { ok: true };
  }

  private handleUiForwardShortcut(rawParams: unknown): { forwarded: true } {
    if (
      !isPlainRecord(rawParams) ||
      !isAllowedForwardedShortcut(rawParams.shortcut)
    ) {
      throw new BridgeRpcFailure(
        "INVALID_SHORTCUT",
        "INVALID_SHORTCUT: Shortcut is outside the Host Shell forwarding allowlist.",
        -32602,
      );
    }

    const shortcut = rawParams.shortcut;
    this.onForwardShortcut?.(shortcut);
    if (
      typeof window !== "undefined" &&
      typeof window.dispatchEvent === "function"
    ) {
      window.dispatchEvent(
        new CustomEvent("marrow:forwarded-shortcut", {
          detail: { shortcut },
        }),
      );
    }
    return { forwarded: true };
  }

  private async handleWorkbenchQueryState(
    ctx: HostBridgeRuntimeContext,
    rawParams: unknown,
  ): Promise<unknown> {
    if (!isPlainRecord(rawParams)) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        "INVALID_PARAMS: workbench/queryState requires a parameter object.",
        -32602,
      );
    }
    if (
      rawParams.resource !== undefined &&
      rawParams.resource !== "entities" &&
      rawParams.resource !== "drift"
    ) {
      throw new BridgeRpcFailure(
        "INVALID_PARAMS",
        'INVALID_PARAMS: workbench/queryState resource must be "entities" or "drift".',
        -32602,
      );
    }

    const normalizedParams: Record<string, unknown> =
      typeof rawParams.kind === "string" ||
      typeof rawParams.kind_id !== "string"
        ? rawParams
        : { ...rawParams, kind: rawParams.kind_id };

    if (rawParams.resource === "drift") {
      return await this.handleGetDrift(ctx, normalizedParams);
    }
    return await this.handleQueryEntities(ctx, normalizedParams);
  }
}
