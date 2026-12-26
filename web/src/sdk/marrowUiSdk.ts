export const MCP_APPS_PROTOCOL_VERSION = "2026-01-26" as const;
export const MARROW_SDK_PROTOCOL_VERSION = "1.0" as const;

export const FORWARDABLE_HOST_SHORTCUTS = [
  "Mod+K",
  "Mod+P",
  "Mod+Shift+D",
  "F6",
  "Shift+F6",
  "Escape",
] as const;

export type ForwardableHostShortcut =
  (typeof FORWARDABLE_HOST_SHORTCUTS)[number];
export type MarrowSdkProfile = "marrow-v1" | "mcp-app";
export type MarrowColorScheme = "light" | "dark";
export type MarrowThemeDensity = "default" | "compact";

const HOST_TOKENS_ELEMENT_ID = "__host_tokens";
const DEFAULT_HANDSHAKE_TIMEOUT_MS = 5000;
const DEFAULT_RPC_TIMEOUT_MS = 15000;

const COLOR_HEX_RE =
  /^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$/;
const FONT_STACK_RE = /^[A-Za-z0-9 ,'"_-]{1,160}$/;
const RADIUS_PX_RE = /^(?:0|\d{1,2}(?:\.\d{1,2})?px)$/;
const HEX_NONCE_RE = /^[0-9a-f]{16,64}$/i;

const CANONICAL_MARROW_TOKENS = [
  "--marrow-bg-canvas",
  "--marrow-bg-surface",
  "--marrow-fg-primary",
  "--marrow-fg-muted",
  "--marrow-border-default",
  "--marrow-accent",
  "--marrow-status-ok",
  "--marrow-status-drift",
  "--marrow-status-error",
  "--marrow-font-sans",
  "--marrow-font-mono",
  "--marrow-radius-sm",
  "--marrow-radius-md",
] as const;

type CanonicalMarrowToken = (typeof CANONICAL_MARROW_TOKENS)[number];

const FALLBACK_LIGHT_TOKENS: Readonly<Record<CanonicalMarrowToken, string>> = {
  "--marrow-bg-canvas": "#ffffff",
  "--marrow-bg-surface": "#ffffff",
  "--marrow-fg-primary": "#09090b",
  "--marrow-fg-muted": "#71717a",
  "--marrow-border-default": "#e4e4e7",
  "--marrow-accent": "#18181b",
  "--marrow-status-ok": "#15803d",
  "--marrow-status-drift": "#b45309",
  "--marrow-status-error": "#dc2626",
  "--marrow-font-sans": "Geist, Inter, ui-sans-serif, system-ui",
  "--marrow-font-mono": "Geist Mono, JetBrains Mono, ui-monospace, monospace",
  "--marrow-radius-sm": "6px",
  "--marrow-radius-md": "10px",
};

const FALLBACK_DARK_TOKENS: Readonly<Record<CanonicalMarrowToken, string>> = {
  "--marrow-bg-canvas": "#09090b",
  "--marrow-bg-surface": "#18181b",
  "--marrow-fg-primary": "#fafafa",
  "--marrow-fg-muted": "#a1a1aa",
  "--marrow-border-default": "#27272a",
  "--marrow-accent": "#fafafa",
  "--marrow-status-ok": "#4ade80",
  "--marrow-status-drift": "#fbbf24",
  "--marrow-status-error": "#f87171",
  "--marrow-font-sans": "Geist, Inter, ui-sans-serif, system-ui",
  "--marrow-font-mono": "Geist Mono, JetBrains Mono, ui-monospace, monospace",
  "--marrow-radius-sm": "6px",
  "--marrow-radius-md": "10px",
};

const WB_ALIAS_TO_MARROW: ReadonlyArray<
  readonly [string, CanonicalMarrowToken]
> = [
  ["--wb-bg-canvas", "--marrow-bg-canvas"],
  ["--wb-bg-surface", "--marrow-bg-surface"],
  ["--wb-fg-primary", "--marrow-fg-primary"],
  ["--wb-fg-muted", "--marrow-fg-muted"],
  ["--wb-border-subtle", "--marrow-border-default"],
  ["--wb-accent", "--marrow-accent"],
  ["--wb-status-ok", "--marrow-status-ok"],
  ["--wb-status-warn", "--marrow-status-drift"],
  ["--wb-status-crit", "--marrow-status-error"],
  ["--wb-font-sans", "--marrow-font-sans"],
  ["--wb-font-mono", "--marrow-font-mono"],
  ["--wb-radius-sm", "--marrow-radius-sm"],
  ["--wb-radius-md", "--marrow-radius-md"],
];

export interface MarrowUiInitializeParams {
  protocolVersion?: typeof MCP_APPS_PROTOCOL_VERSION;
  profile?: MarrowSdkProfile;
  appInfo?: {
    name: string;
    version: string;
  };
  capabilities?: Record<string, unknown>;
}

export interface MarrowHostModalOutcome {
  outcome: "confirmed" | "cancelled" | "dismissed";
  values?: Record<string, string | number | boolean>;
}

export interface ConnectMarrowPluginOptions {
  targetWindow?: Window;
  profile?: MarrowSdkProfile;
  forwardShortcuts?: boolean;
  handshakeTimeoutMs?: number;
  rpcTimeoutMs?: number;
  onThemeChange?: (
    tokens: Record<string, string>,
    scheme: MarrowColorScheme,
  ) => void;
  onContextChange?: (ctx: unknown) => void;
}

export interface ProposeMutationRequest {
  idempotency_key: string;
  ops: ReadonlyArray<Record<string, unknown>>;
  expected_context_epoch?: number;
  expected_branch_id?: number;
}

export interface ApplyDesignTokensResult {
  applied: string[];
  rejected: string[];
}

export interface MarrowPluginClient {
  readonly context: unknown;
  readonly profile: MarrowSdkProfile;
  readonly colorScheme: MarrowColorScheme;
  readonly tokens: Readonly<Record<string, string>>;
  call<T = unknown>(method: string, params?: unknown): Promise<T>;
  uiInitialize<T = Record<string, unknown>>(
    params?: MarrowUiInitializeParams,
  ): Promise<T>;
  updateModelContext<T = Record<string, unknown>>(
    context: Record<string, unknown>,
  ): Promise<T>;
  queryState<T = unknown>(params: Record<string, unknown>): Promise<T>;
  proposeDiff<T = unknown>(params: Record<string, unknown>): Promise<T>;
  proposeMutation<T = unknown>(req: ProposeMutationRequest): Promise<T>;
  subscribeContext(listener: (ctx: unknown) => void): () => void;
  onThemeChanged(
    listener: (tokens: Record<string, string>, scheme: MarrowColorScheme) => void,
  ): () => void;
  openHostModal<T = MarrowHostModalOutcome>(
    descriptor: Record<string, unknown>,
  ): Promise<T>;
  instantiateAssetWasm(
    assetPath: string,
    imports?: WebAssembly.Imports,
  ): Promise<WebAssembly.WebAssemblyInstantiatedSource>;
  dispose(): void;
}

export class MarrowSdkError extends Error {
  public readonly code: string;
  public readonly rpcCode: number | undefined;

  constructor(code: string, message: string, rpcCode?: number) {
    super(message);
    this.name = "MarrowSdkError";
    this.code = code;
    this.rpcCode = rpcCode;
  }
}

interface PendingRpcEntry {
  resolve: (value: unknown) => void;
  reject: (reason: Error) => void;
  timer: ReturnType<typeof setTimeout> | null;
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return false;
  }
  const proto = Object.getPrototypeOf(value) as unknown;
  return proto === Object.prototype || proto === null;
}

function isValidTokenForCanonical(
  canonicalName: CanonicalMarrowToken,
  rawValue: unknown,
): rawValue is string {
  if (typeof rawValue !== "string" || rawValue.length === 0) {
    return false;
  }
  if (
    canonicalName === "--marrow-font-sans" ||
    canonicalName === "--marrow-font-mono"
  ) {
    return FONT_STACK_RE.test(rawValue);
  }
  if (
    canonicalName === "--marrow-radius-sm" ||
    canonicalName === "--marrow-radius-md"
  ) {
    return RADIUS_PX_RE.test(rawValue);
  }
  return COLOR_HEX_RE.test(rawValue);
}

function isCanonicalMarrowToken(name: string): name is CanonicalMarrowToken {
  return (CANONICAL_MARROW_TOKENS as ReadonlyArray<string>).includes(name);
}

export function applyDesignTokens(
  tokens: Readonly<Record<string, string>>,
  root?: HTMLElement,
  scheme?: MarrowColorScheme,
): ApplyDesignTokensResult {
  const target =
    root ??
    (typeof document !== "undefined" ? document.documentElement : undefined);
  const applied: string[] = [];
  const rejected: string[] = [];

  for (const [key, value] of Object.entries(tokens)) {
    if (!isCanonicalMarrowToken(key) || !isValidTokenForCanonical(key, value)) {
      rejected.push(key);
      continue;
    }
    target?.style.setProperty(key, value);
    applied.push(key);
  }

  if (target && (scheme === "light" || scheme === "dark")) {
    target.dataset.theme = scheme;
    target.style.colorScheme = scheme;
  }

  return { applied, rejected };
}

export function getDesignToken(name: string, root?: HTMLElement): string {
  if (!isCanonicalMarrowToken(name)) {
    return "";
  }
  const target =
    root ??
    (typeof document !== "undefined" ? document.documentElement : undefined);
  if (!target) {
    return "";
  }
  const inlineVal = target.style.getPropertyValue(name).trim();
  if (inlineVal.length > 0) {
    return inlineVal;
  }
  if (typeof getComputedStyle === "function") {
    return getComputedStyle(target).getPropertyValue(name).trim();
  }
  return "";
}

function constantTimeNonceMatch(expected: string, actual: unknown): boolean {
  if (typeof actual !== "string" || actual.length !== expected.length) {
    return false;
  }
  const left = expected.toLowerCase();
  const right = actual.toLowerCase();
  let diff = 0;
  for (let i = 0; i < left.length; i += 1) {
    diff |= left.charCodeAt(i) ^ right.charCodeAt(i);
  }
  return diff === 0;
}

export function extractHandshakeNonce(rawHash: string | undefined): string {
  if (typeof rawHash !== "string" || rawHash.length === 0) {
    return "";
  }
  const stripped = rawHash.startsWith("#") ? rawHash.slice(1) : rawHash;
  const params = new URLSearchParams(stripped);
  const candidate = params.get("nonce") ?? "";
  return HEX_NONCE_RE.test(candidate) ? candidate.toLowerCase() : "";
}

export function matchForwardableHostShortcut(
  event: Pick<
    KeyboardEvent,
    | "key"
    | "metaKey"
    | "ctrlKey"
    | "altKey"
    | "shiftKey"
    | "defaultPrevented"
    | "isComposing"
  >,
): ForwardableHostShortcut | null {
  if (event.defaultPrevented || event.isComposing) {
    return null;
  }
  const hasMod = Boolean(event.metaKey || event.ctrlKey);
  const hasAlt = Boolean(event.altKey);
  const hasShift = Boolean(event.shiftKey);
  if (hasAlt) {
    return null;
  }

  const key = typeof event.key === "string" ? event.key : "";
  if (hasMod) {
    const lower = key.toLowerCase();
    if (!hasShift && lower === "k") {
      return "Mod+K";
    }
    if (!hasShift && lower === "p") {
      return "Mod+P";
    }
    if (hasShift && lower === "d") {
      return "Mod+Shift+D";
    }
    return null;
  }

  if (key === "F6") {
    return hasShift ? "Shift+F6" : "F6";
  }
  if (!hasShift && key === "Escape") {
    return "Escape";
  }
  return null;
}

function hasAnyWbTokenKey(tokens: Record<string, unknown> | undefined): boolean {
  if (!tokens) {
    return false;
  }
  for (const [wbName] of WB_ALIAS_TO_MARROW) {
    if (typeof tokens[wbName] === "string") {
      return true;
    }
  }
  return false;
}

function buildValidatedThemeCss(
  rawTokens: Record<string, unknown> | undefined,
  rawScheme: unknown,
  includeWbAliases: boolean,
): {
  scheme: MarrowColorScheme;
  tokens: Record<string, string>;
  cssText: string;
} {
  const scheme: MarrowColorScheme = rawScheme === "dark" ? "dark" : "light";
  const fallback =
    scheme === "dark" ? FALLBACK_DARK_TOKENS : FALLBACK_LIGHT_TOKENS;
  const resolved: Record<string, string> = {};
  const declarations: string[] = [`color-scheme: ${scheme};`];

  for (const tokenName of CANONICAL_MARROW_TOKENS) {
    const candidate = rawTokens?.[tokenName];
    const safeVal = isValidTokenForCanonical(tokenName, candidate)
      ? candidate
      : fallback[tokenName];
    resolved[tokenName] = safeVal;
    declarations.push(`${tokenName}: ${safeVal};`);
  }

  if (includeWbAliases) {
    for (const [wbName, canonicalName] of WB_ALIAS_TO_MARROW) {
      const wbCandidate = rawTokens?.[wbName];
      const safeWbVal = isValidTokenForCanonical(canonicalName, wbCandidate)
        ? wbCandidate
        : resolved[canonicalName]!;
      resolved[wbName] = safeWbVal;
      declarations.push(`${wbName}: ${safeWbVal};`);
    }
  }

  return {
    scheme,
    tokens: resolved,
    cssText: `:root { ${declarations.join(" ")} }`,
  };
}

function applyHostTokensElement(
  doc: Document | undefined,
  cssText: string,
  scheme: MarrowColorScheme,
  density: MarrowThemeDensity,
): void {
  if (!doc || !doc.head) {
    return;
  }
  let el = doc.getElementById(HOST_TOKENS_ELEMENT_ID);
  if (!el || el.tagName.toLowerCase() !== "style") {
    if (el && el.parentNode) {
      el.parentNode.removeChild(el);
    }
    el = doc.createElement("style");
    el.id = HOST_TOKENS_ELEMENT_ID;
    doc.head.appendChild(el);
  }
  el.textContent = cssText;

  if (doc.documentElement) {
    doc.documentElement.dataset.theme = scheme;
    doc.documentElement.dataset.density = density;
  }
}

function extractThemeFromPayload(payload: unknown): {
  tokens: Record<string, unknown> | undefined;
  scheme: MarrowColorScheme | undefined;
  density: MarrowThemeDensity | undefined;
  hasWb: boolean;
} {
  if (!isPlainRecord(payload)) {
    return {
      tokens: undefined,
      scheme: undefined,
      density: undefined,
      hasWb: false,
    };
  }

  const hostCtx = isPlainRecord(payload.hostContext)
    ? payload.hostContext
    : undefined;
  const stylesObj = isPlainRecord(payload.styles)
    ? payload.styles
    : isPlainRecord(hostCtx?.styles)
      ? hostCtx.styles
      : undefined;

  const mergedTokens: Record<string, unknown> = {};
  let foundTokens = false;

  const mergeSource = (candidate: unknown): void => {
    if (!isPlainRecord(candidate)) {
      return;
    }
    for (const [k, v] of Object.entries(candidate)) {
      if (typeof v === "string") {
        mergedTokens[k] = v;
        foundTokens = true;
      }
    }
  };

  mergeSource(payload.design_tokens);
  mergeSource(payload.tokens);
  mergeSource(payload.wb_tokens);
  mergeSource(hostCtx?.design_tokens);
  mergeSource(stylesObj?.variables);

  const rawScheme =
    payload.color_scheme ??
    payload.colorScheme ??
    payload.theme ??
    hostCtx?.colorScheme ??
    hostCtx?.theme;
  const scheme: MarrowColorScheme | undefined =
    rawScheme === "dark" || rawScheme === "light" ? rawScheme : undefined;

  const rawDensity = payload.density ?? hostCtx?.density;
  const density: MarrowThemeDensity | undefined =
    rawDensity === "compact" || rawDensity === "default"
      ? rawDensity
      : undefined;

  return {
    tokens: foundTokens ? mergedTokens : undefined,
    scheme,
    density,
    hasWb: hasAnyWbTokenKey(mergedTokens),
  };
}

function toArrayBuffer(value: unknown): ArrayBuffer {
  if (
    value instanceof ArrayBuffer ||
    Object.prototype.toString.call(value) === "[object ArrayBuffer]"
  ) {
    return value as ArrayBuffer;
  }
  if (ArrayBuffer.isView(value)) {
    const copied = new Uint8Array(value.byteLength);
    copied.set(
      new Uint8Array(value.buffer, value.byteOffset, value.byteLength),
    );
    return copied.buffer;
  }
  throw new MarrowSdkError(
    "INVALID_ASSET_BUFFER",
    "INVALID_ASSET_BUFFER: Host assets.read did not return an ArrayBuffer.",
  );
}

function extractTransferredPort(event: MessageEvent<unknown>): MessagePort | null {
  const ports = event.ports;
  if (ports && ports.length > 0 && ports[0]) {
    return ports[0];
  }
  if (isPlainRecord(event.data)) {
    const candidate = event.data.port as MessagePort | undefined;
    if (candidate && typeof candidate.postMessage === "function") {
      return candidate;
    }
  }
  return null;
}

export function connectMarrowPlugin(
  options?: ConnectMarrowPluginOptions,
): Promise<MarrowPluginClient> {
  const localWin = typeof window !== "undefined" ? window : undefined;
  const localGlobal = globalThis as unknown as {
    addEventListener?: Window["addEventListener"];
    removeEventListener?: Window["removeEventListener"];
    postMessage?: (...args: unknown[]) => void;
    location?: Location;
    document?: Document;
  };

  const doc =
    localWin?.document ??
    options?.targetWindow?.document ??
    localGlobal.document;
  const nonce = extractHandshakeNonce(
    localWin?.location?.hash ??
      options?.targetWindow?.location?.hash ??
      localGlobal.location?.hash,
  );

  const postTarget =
    options?.targetWindow ??
    (localWin && localWin.parent && localWin.parent !== localWin
      ? localWin.parent
      : (localWin ?? localGlobal));

  const handshakeTimeoutMs = Math.max(
    50,
    Math.trunc(options?.handshakeTimeoutMs ?? DEFAULT_HANDSHAKE_TIMEOUT_MS),
  );
  const rpcTimeoutMs = Math.max(
    50,
    Math.trunc(options?.rpcTimeoutMs ?? DEFAULT_RPC_TIMEOUT_MS),
  );

  return new Promise<MarrowPluginClient>((resolveConnect, rejectConnect) => {
    let handshakeSettled = false;

    const listenerTargets: Array<{
      addEventListener: Window["addEventListener"];
      removeEventListener: Window["removeEventListener"];
    }> = [];

    if (
      typeof localGlobal.addEventListener === "function" &&
      typeof localGlobal.removeEventListener === "function"
    ) {
      listenerTargets.push({
        addEventListener: localGlobal.addEventListener.bind(localGlobal),
        removeEventListener:
          localGlobal.removeEventListener.bind(localGlobal),
      });
    }
    if (
      options?.targetWindow &&
      options.targetWindow !== (localGlobal as unknown) &&
      typeof options.targetWindow.addEventListener === "function" &&
      typeof options.targetWindow.removeEventListener === "function"
    ) {
      listenerTargets.push({
        addEventListener: options.targetWindow.addEventListener.bind(
          options.targetWindow,
        ),
        removeEventListener: options.targetWindow.removeEventListener.bind(
          options.targetWindow,
        ),
      });
    }

    const cleanupHandshakeListeners = (): void => {
      for (const target of listenerTargets) {
        target.removeEventListener("message", onHandshakeMessage as EventListener);
      }
    };

    const handshakeTimer = setTimeout(() => {
      if (handshakeSettled) {
        return;
      }
      handshakeSettled = true;
      cleanupHandshakeListeners();
      rejectConnect(
        new MarrowSdkError(
          "HANDSHAKE_TIMEOUT",
          `HANDSHAKE_TIMEOUT: Host did not complete marrow:init within ${handshakeTimeoutMs} ms.`,
        ),
      );
    }, handshakeTimeoutMs);

    function onHandshakeMessage(event: MessageEvent<unknown>): void {
      if (handshakeSettled || !isPlainRecord(event.data)) {
        return;
      }
      if (event.data.type !== "marrow:init") {
        return;
      }
      if (
        nonce.length > 0 &&
        !constantTimeNonceMatch(nonce, event.data.nonce)
      ) {
        return;
      }
      const port = extractTransferredPort(event);
      if (port === null || typeof port.postMessage !== "function") {
        return;
      }

      handshakeSettled = true;
      clearTimeout(handshakeTimer);
      cleanupHandshakeListeners();

      const client = createConnectedClient(
        port,
        event.data.context,
        doc,
        localWin ?? options?.targetWindow,
        options,
        rpcTimeoutMs,
      );
      resolveConnect(client);
    }

    for (const target of listenerTargets) {
      target.addEventListener("message", onHandshakeMessage as EventListener);
    }

    if (typeof postTarget?.postMessage !== "function") {
      handshakeSettled = true;
      clearTimeout(handshakeTimer);
      cleanupHandshakeListeners();
      rejectConnect(
        new MarrowSdkError(
          "HANDSHAKE_UNAVAILABLE",
          "HANDSHAKE_UNAVAILABLE: No host target window is available for marrow:ready.",
        ),
      );
      return;
    }

    const readyPayload = { type: "marrow:ready" as const, nonce };
    const windowLikeTarget =
      typeof window !== "undefined" ||
      "document" in postTarget ||
      "parent" in postTarget;

    try {
      if (windowLikeTarget) {
        (postTarget.postMessage as (msg: unknown, origin: string) => void)(
          readyPayload,
          "*",
        );
      } else {
        (postTarget.postMessage as (msg: unknown) => void)(readyPayload);
      }
    } catch {
      (postTarget.postMessage as (msg: unknown) => void)(readyPayload);
    }
  });
}

function createConnectedClient(
  port: MessagePort,
  initialContext: unknown,
  doc: Document | undefined,
  shortcutWindow: Window | undefined,
  options: ConnectMarrowPluginOptions | undefined,
  rpcTimeoutMs: number,
): MarrowPluginClient {
  let disposed = false;
  let seq = 0;
  let currentContext: unknown = initialContext;
  let activeProfile: MarrowSdkProfile = options?.profile ?? "marrow-v1";

  const initTheme = extractThemeFromPayload(initialContext);
  let includeWbAliases = activeProfile === "mcp-app" || initTheme.hasWb;
  let currentScheme: MarrowColorScheme = initTheme.scheme ?? "light";
  let currentDensity: MarrowThemeDensity = initTheme.density ?? "default";
  let rawTokenState: Record<string, unknown> = { ...(initTheme.tokens ?? {}) };

  const initialBuilt = buildValidatedThemeCss(
    rawTokenState,
    currentScheme,
    includeWbAliases,
  );
  let activeTokens: Record<string, string> = initialBuilt.tokens;
  let lastAppliedCss = initialBuilt.cssText;
  applyHostTokensElement(doc, lastAppliedCss, currentScheme, currentDensity);

  const pendingCalls = new Map<string, PendingRpcEntry>();
  const contextListeners = new Set<(ctx: unknown) => void>();
  const themeListeners = new Set<
    (tokens: Record<string, string>, scheme: MarrowColorScheme) => void
  >();

  const notifyContextListeners = (ctx: unknown): void => {
    options?.onContextChange?.(ctx);
    for (const listener of Array.from(contextListeners)) {
      listener(ctx);
    }
  };

  const syncThemeState = (
    payload: unknown,
    forceWbAliases = false,
    notifyCallback = true,
  ): void => {
    const extracted = extractThemeFromPayload(payload);
    if (forceWbAliases || extracted.hasWb) {
      includeWbAliases = true;
    }
    if (extracted.scheme !== undefined) {
      currentScheme = extracted.scheme;
    }
    if (extracted.density !== undefined) {
      currentDensity = extracted.density;
    }
    if (extracted.tokens !== undefined) {
      rawTokenState = { ...rawTokenState, ...extracted.tokens };
    }

    const nextBuilt = buildValidatedThemeCss(
      rawTokenState,
      currentScheme,
      includeWbAliases,
    );
    const changed = nextBuilt.cssText !== lastAppliedCss;
    activeTokens = nextBuilt.tokens;
    lastAppliedCss = nextBuilt.cssText;
    applyHostTokensElement(doc, lastAppliedCss, currentScheme, currentDensity);

    if (changed && notifyCallback) {
      options?.onThemeChange?.({ ...activeTokens }, currentScheme);
      for (const listener of Array.from(themeListeners)) {
        listener({ ...activeTokens }, currentScheme);
      }
    }
  };

  const onPortMessage = (event: MessageEvent<unknown>): void => {
    if (disposed || !isPlainRecord(event.data)) {
      return;
    }
    const msg = event.data;

    if (
      msg.id !== undefined &&
      !("method" in msg) &&
      ("result" in msg || "error" in msg)
    ) {
      const key = String(msg.id);
      const pending = pendingCalls.get(key);
      if (!pending) {
        return;
      }
      if (pending.timer !== null) {
        clearTimeout(pending.timer);
      }
      pendingCalls.delete(key);

      if ("error" in msg && msg.error !== undefined) {
        const errRecord = isPlainRecord(msg.error) ? msg.error : {};
        const rpcCode =
          typeof errRecord.code === "number" ? errRecord.code : -32000;
        const dataRecord = isPlainRecord(errRecord.data) ? errRecord.data : {};
        const marrowCode =
          typeof dataRecord.code === "string" ? dataRecord.code : "RPC_ERROR";
        const errMsg =
          typeof errRecord.message === "string"
            ? errRecord.message
            : "RPC_ERROR: Host rejected the extension request.";
        pending.reject(new MarrowSdkError(marrowCode, errMsg, rpcCode));
      } else {
        pending.resolve(msg.result);
      }
      return;
    }

    if (typeof msg.method !== "string") {
      return;
    }

    if (msg.method === "theme.sync") {
      syncThemeState(msg.params, false, true);
      return;
    }

    if (msg.method === "ui/notifications/host-context-changed") {
      syncThemeState(msg.params, false, true);
      currentContext = msg.params;
      notifyContextListeners(msg.params);
      return;
    }

    if (msg.method === "events.notify" && isPlainRecord(msg.params)) {
      const topic = msg.params.topic;
      if (topic === "context.themeChanged") {
        syncThemeState(msg.params.data, false, true);
      } else if (
        topic === "context.branchChanged" ||
        topic === "data.snapshotAdvanced"
      ) {
        currentContext = msg.params.data;
        notifyContextListeners(msg.params.data);
      }
    }
  };

  if (typeof port.addEventListener === "function") {
    port.addEventListener("message", onPortMessage);
    port.start?.();
  } else {
    port.onmessage = onPortMessage;
    port.start?.();
  }

  const shouldForwardShortcuts = options?.forwardShortcuts !== false;
  const onKeyDown = (event: KeyboardEvent): void => {
    if (disposed) {
      return;
    }
    const shortcut = matchForwardableHostShortcut(event);
    if (shortcut === null) {
      return;
    }
    event.preventDefault();
    try {
      port.postMessage({
        jsonrpc: "2.0",
        id: `sdk-shortcut-${++seq}`,
        method: "ui/forwardShortcut",
        params: { shortcut },
      });
    } catch {
      // Ignore post failures on a closing channel.
    }
  };

  if (
    shouldForwardShortcuts &&
    shortcutWindow &&
    typeof shortcutWindow.addEventListener === "function"
  ) {
    shortcutWindow.addEventListener("keydown", onKeyDown, false);
  }

  const call = <T = unknown>(method: string, params?: unknown): Promise<T> => {
    if (disposed) {
      return Promise.reject(
        new MarrowSdkError(
          "SDK_DISPOSED",
          "SDK_DISPOSED: MarrowPluginClient has been disposed.",
        ),
      );
    }

    const reqId = `sdk-${++seq}`;
    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        pendingCalls.delete(reqId);
        reject(
          new MarrowSdkError(
            "RPC_TIMEOUT",
            `RPC_TIMEOUT: Request "${method}" timed out after ${rpcTimeoutMs} ms.`,
          ),
        );
      }, rpcTimeoutMs);

      pendingCalls.set(reqId, {
        resolve: (val) => resolve(val as T),
        reject,
        timer,
      });

      try {
        port.postMessage({
          jsonrpc: "2.0",
          id: reqId,
          method,
          params,
        });
      } catch {
        clearTimeout(timer);
        pendingCalls.delete(reqId);
        reject(
          new MarrowSdkError(
            "PORT_SEND_FAILED",
            `PORT_SEND_FAILED: Unable to post "${method}" over MessagePort.`,
          ),
        );
      }
    });
  };

  const uiInitialize = async <T = Record<string, unknown>>(
    params?: MarrowUiInitializeParams,
  ): Promise<T> => {
    const requestedProfile = params?.profile ?? activeProfile;
    const payload: Record<string, unknown> = {
      protocolVersion: params?.protocolVersion ?? MCP_APPS_PROTOCOL_VERSION,
      profile: requestedProfile,
    };
    if (params?.appInfo !== undefined) {
      payload.appInfo = params.appInfo;
    }
    if (params?.capabilities !== undefined) {
      payload.capabilities = params.capabilities;
    }

    const response = await call<T>("ui/initialize", payload);
    const responseIsMcp =
      requestedProfile === "mcp-app" ||
      (isPlainRecord(response) && response.profile === "mcp-app");
    if (responseIsMcp) {
      activeProfile = "mcp-app";
    }
    syncThemeState(response, activeProfile === "mcp-app", true);
    return response;
  };

  const updateModelContext = <T = Record<string, unknown>>(
    context: Record<string, unknown>,
  ): Promise<T> => call<T>("ui/update-model-context", context);

  const queryState = <T = unknown>(
    params: Record<string, unknown>,
  ): Promise<T> => call<T>("workbench/queryState", params);

  const proposeDiff = <T = unknown>(
    params: Record<string, unknown>,
  ): Promise<T> => call<T>("workbench/proposeDiff", params);

  const readLiveBranchGuards = (): {
    epoch: number | undefined;
    branchId: number | undefined;
  } => {
    if (!isPlainRecord(currentContext)) {
      return { epoch: undefined, branchId: undefined };
    }
    const rawEpoch = currentContext.context_epoch;
    const epoch =
      typeof rawEpoch === "number" && Number.isSafeInteger(rawEpoch) && rawEpoch >= 0
        ? rawEpoch
        : undefined;
    const branchCtx = isPlainRecord(currentContext.active_branch_context)
      ? currentContext.active_branch_context
      : undefined;
    const rawBranchId = branchCtx?.branch_id ?? currentContext.branch_id;
    const branchId =
      typeof rawBranchId === "number" &&
      Number.isSafeInteger(rawBranchId) &&
      rawBranchId >= 0
        ? rawBranchId
        : undefined;
    return { epoch, branchId };
  };

  const proposeMutation = <T = unknown>(
    req: ProposeMutationRequest,
  ): Promise<T> => {
    const key =
      typeof req?.idempotency_key === "string"
        ? req.idempotency_key.trim()
        : "";
    if (key.length === 0 || !Array.isArray(req?.ops) || req.ops.length === 0) {
      return Promise.reject(
        new MarrowSdkError(
          "INVALID_PARAMS",
          "INVALID_PARAMS: proposeMutation requires idempotency_key and non-empty ops.",
        ),
      );
    }
    const live = readLiveBranchGuards();
    const expectedEpoch = req.expected_context_epoch ?? live.epoch;
    const expectedBranchId = req.expected_branch_id ?? live.branchId;
    if (
      expectedEpoch === undefined ||
      expectedBranchId === undefined ||
      !Number.isSafeInteger(expectedEpoch) ||
      !Number.isSafeInteger(expectedBranchId)
    ) {
      return Promise.reject(
        new MarrowSdkError(
          "CONTEXT_CHANGED",
          "CONTEXT_CHANGED: Active Branch Context lacks epoch or branch_id.",
        ),
      );
    }
    if (
      (live.epoch !== undefined && expectedEpoch !== live.epoch) ||
      (live.branchId !== undefined && expectedBranchId !== live.branchId)
    ) {
      return Promise.reject(
        new MarrowSdkError(
          "CONTEXT_CHANGED",
          "CONTEXT_CHANGED: Expected Branch Context does not match active host context.",
        ),
      );
    }
    return call<T>("mutation.propose", {
      expected_context_epoch: expectedEpoch,
      expected_branch_id: expectedBranchId,
      idempotency_key: key,
      ops: req.ops,
    });
  };

  const subscribeContext = (listener: (ctx: unknown) => void): (() => void) => {
    contextListeners.add(listener);
    return () => {
      contextListeners.delete(listener);
    };
  };

  const onThemeChanged = (
    listener: (tokens: Record<string, string>, scheme: MarrowColorScheme) => void,
  ): (() => void) => {
    themeListeners.add(listener);
    return () => {
      themeListeners.delete(listener);
    };
  };

  const openHostModal = <T = MarrowHostModalOutcome>(
    descriptor: Record<string, unknown>,
  ): Promise<T> => call<T>("ui.openHostModal", descriptor);

  const instantiateAssetWasm = async (
    assetPath: string,
    imports?: WebAssembly.Imports,
  ): Promise<WebAssembly.WebAssemblyInstantiatedSource> => {
    const trimmed = typeof assetPath === "string" ? assetPath.trim() : "";
    if (trimmed.length === 0) {
      throw new MarrowSdkError(
        "INVALID_PARAMS",
        "INVALID_PARAMS: instantiateAssetWasm requires a non-empty assetPath.",
      );
    }
    const rawResult = await call<unknown>("assets.read", { path: trimmed });
    const wasmBytes = toArrayBuffer(rawResult);
    return WebAssembly.instantiate(wasmBytes, imports ?? {});
  };

  const dispose = (): void => {
    if (disposed) {
      return;
    }
    disposed = true;

    if (
      shouldForwardShortcuts &&
      shortcutWindow &&
      typeof shortcutWindow.removeEventListener === "function"
    ) {
      shortcutWindow.removeEventListener("keydown", onKeyDown, false);
    }

    if (typeof port.removeEventListener === "function") {
      port.removeEventListener("message", onPortMessage);
    } else if (port.onmessage === onPortMessage) {
      port.onmessage = null;
    }

    for (const [id, entry] of Array.from(pendingCalls.entries())) {
      if (entry.timer !== null) {
        clearTimeout(entry.timer);
      }
      pendingCalls.delete(id);
      entry.reject(
        new MarrowSdkError(
          "SDK_DISPOSED",
          "SDK_DISPOSED: MarrowPluginClient closed while RPC was in flight.",
        ),
      );
    }

    contextListeners.clear();
    themeListeners.clear();
    try {
      port.close();
    } catch {
      // Ignore close errors during teardown.
    }
  };

  return {
    get context(): unknown {
      return currentContext;
    },
    get profile(): MarrowSdkProfile {
      return activeProfile;
    },
    get colorScheme(): MarrowColorScheme {
      return currentScheme;
    },
    get tokens(): Readonly<Record<string, string>> {
      return { ...activeTokens };
    },
    call,
    uiInitialize,
    updateModelContext,
    queryState,
    proposeDiff,
    proposeMutation,
    subscribeContext,
    onThemeChanged,
    openHostModal,
    instantiateAssetWasm,
    dispose,
  };
}
