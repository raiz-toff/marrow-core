import {
  CANONICAL_THEME_TOKENS,
  applyThemeOverride,
  isValidColorScheme,
  isValidThemeDensity,
  isValidThemeTokenValue,
  validateThemeOverride,
} from "../api/themeGuard";
import type {
  BootstrapTheme,
  CanonicalColorToken,
  CanonicalTokenName,
  ColorScheme,
  ThemeDensity,
} from "../api/types";

export const DEFAULT_LIGHT_TOKENS: Readonly<
  Record<CanonicalTokenName, string>
> = {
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

export const DEFAULT_DARK_TOKENS: Readonly<Record<CanonicalTokenName, string>> =
  {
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

export type McpAppsWbTokenName =
  | "--wb-bg-canvas"
  | "--wb-bg-surface"
  | "--wb-fg-primary"
  | "--wb-fg-muted"
  | "--wb-border-subtle"
  | "--wb-accent"
  | "--wb-status-ok"
  | "--wb-status-warn"
  | "--wb-status-crit"
  | "--wb-font-sans"
  | "--wb-font-mono"
  | "--wb-radius-sm"
  | "--wb-radius-md";

const MCP_APPS_WB_TOKEN_KEYS: ReadonlyArray<McpAppsWbTokenName> = [
  "--wb-bg-canvas",
  "--wb-bg-surface",
  "--wb-fg-primary",
  "--wb-fg-muted",
  "--wb-border-subtle",
  "--wb-accent",
  "--wb-status-ok",
  "--wb-status-warn",
  "--wb-status-crit",
  "--wb-font-sans",
  "--wb-font-mono",
  "--wb-radius-sm",
  "--wb-radius-md",
];

export const MCP_APPS_WB_TOKEN_MAP: Readonly<
  Record<McpAppsWbTokenName, CanonicalTokenName>
> = Object.freeze({
  "--wb-bg-canvas": "--marrow-bg-canvas",
  "--wb-bg-surface": "--marrow-bg-surface",
  "--wb-fg-primary": "--marrow-fg-primary",
  "--wb-fg-muted": "--marrow-fg-muted",
  "--wb-border-subtle": "--marrow-border-default",
  "--wb-accent": "--marrow-accent",
  "--wb-status-ok": "--marrow-status-ok",
  "--wb-status-warn": "--marrow-status-drift",
  "--wb-status-crit": "--marrow-status-error",
  "--wb-font-sans": "--marrow-font-sans",
  "--wb-font-mono": "--marrow-font-mono",
  "--wb-radius-sm": "--marrow-radius-sm",
  "--wb-radius-md": "--marrow-radius-md",
});

export interface TokenSyncSnapshot {
  design_tokens: Record<string, string>;
  color_scheme: ColorScheme;
  density: ThemeDensity;
}

export type ThemeSnapshotListener = (snapshot: TokenSyncSnapshot) => void;

export interface ThemeTokenCache {
  getSnapshot(): TokenSyncSnapshot;
  getResolvedColor(token: CanonicalColorToken): string;
  subscribe(listener: ThemeSnapshotListener): () => void;
}

export interface TokenSyncPortLike {
  postMessage(message: unknown): void;
}

export interface HostTokensStyleOptions {
  includeMcpWbAliases?: boolean;
}

const DARK_SCHEME_MEDIA_QUERY = "(prefers-color-scheme: dark)";

interface ColorSchemeMediaChangeEvent {
  readonly matches?: boolean;
}

interface ColorSchemeMediaQueryList {
  readonly matches: boolean;
  addEventListener?: (
    type: "change",
    listener: (event: ColorSchemeMediaChangeEvent) => void,
  ) => void;
  removeEventListener?: (
    type: "change",
    listener: (event: ColorSchemeMediaChangeEvent) => void,
  ) => void;
  addListener?: (
    listener: (event: ColorSchemeMediaChangeEvent) => void,
  ) => void;
  removeListener?: (
    listener: (event: ColorSchemeMediaChangeEvent) => void,
  ) => void;
}

function cloneSnapshot(snapshot: TokenSyncSnapshot): TokenSyncSnapshot {
  return {
    design_tokens: { ...snapshot.design_tokens },
    color_scheme: snapshot.color_scheme,
    density: snapshot.density,
  };
}

function snapshotsEqual(a: TokenSyncSnapshot, b: TokenSyncSnapshot): boolean {
  if (a.color_scheme !== b.color_scheme || a.density !== b.density) {
    return false;
  }
  for (const key of CANONICAL_THEME_TOKENS) {
    if (a.design_tokens[key] !== b.design_tokens[key]) {
      return false;
    }
  }
  return true;
}

function buildMergedTokens(
  scheme: ColorScheme,
  validOverrides: Partial<Record<CanonicalTokenName, string>>,
): Record<string, string> {
  const base = scheme === "dark" ? DEFAULT_DARK_TOKENS : DEFAULT_LIGHT_TOKENS;
  const merged: Record<string, string> = {};
  for (const tokenName of CANONICAL_THEME_TOKENS) {
    const overrideVal = validOverrides[tokenName];
    merged[tokenName] =
      typeof overrideVal === "string" && overrideVal.length > 0
        ? overrideVal
        : base[tokenName];
  }
  return merged;
}

function resolveSafeTokenValue(
  scheme: ColorScheme,
  tokenName: CanonicalTokenName,
  designTokens: Readonly<Record<string, string>> | undefined,
): string {
  const base = scheme === "dark" ? DEFAULT_DARK_TOKENS : DEFAULT_LIGHT_TOKENS;
  const candidate = designTokens?.[tokenName];
  if (isValidThemeTokenValue(tokenName, candidate)) {
    return candidate;
  }
  return base[tokenName];
}

export function buildMcpAppsWbAliases(
  snapshot: TokenSyncSnapshot,
): Record<string, string> {
  const scheme: ColorScheme = isValidColorScheme(snapshot.color_scheme)
    ? snapshot.color_scheme
    : "light";
  const aliases: Record<string, string> = {};
  for (const wbToken of MCP_APPS_WB_TOKEN_KEYS) {
    const canonicalToken = MCP_APPS_WB_TOKEN_MAP[wbToken];
    aliases[wbToken] = resolveSafeTokenValue(
      scheme,
      canonicalToken,
      snapshot.design_tokens,
    );
  }
  return aliases;
}

export function formatHostTokensStyleCss(
  snapshot: TokenSyncSnapshot,
  options?: HostTokensStyleOptions,
): string {
  const scheme: ColorScheme = isValidColorScheme(snapshot.color_scheme)
    ? snapshot.color_scheme
    : "light";
  const declarations: string[] = [`color-scheme: ${scheme};`];
  for (const tokenName of CANONICAL_THEME_TOKENS) {
    const resolved = resolveSafeTokenValue(
      scheme,
      tokenName,
      snapshot.design_tokens,
    );
    declarations.push(`${tokenName}: ${resolved};`);
  }
  if (options?.includeMcpWbAliases === true) {
    const aliases = buildMcpAppsWbAliases(snapshot);
    for (const wbToken of MCP_APPS_WB_TOKEN_KEYS) {
      declarations.push(`${wbToken}: ${aliases[wbToken]};`);
    }
  }
  return `:root { ${declarations.join(" ")} }`;
}

export class TokenSyncService implements ThemeTokenCache {
  private readonly targetRoot: HTMLElement | undefined;
  private readonly ports = new Map<string, TokenSyncPortLike>();
  private readonly subscribers = new Set<ThemeSnapshotListener>();
  private snapshot: TokenSyncSnapshot;
  private explicitScheme: ColorScheme | null;
  private activeTokenOverrides: Partial<Record<CanonicalTokenName, string>>;
  private domThemeApplied: boolean;
  private mediaQueryList: ColorSchemeMediaQueryList | null = null;
  private cleanupMediaListener: (() => void) | null = null;
  private disposed = false;

  constructor(initialTheme?: BootstrapTheme, targetRoot?: HTMLElement) {
    this.targetRoot = targetRoot;
    const root = this.getEffectiveRoot();

    const rootScheme = root?.dataset.theme;
    const rootDensity = root?.dataset.density;

    if (isValidColorScheme(initialTheme?.color_scheme)) {
      this.explicitScheme = initialTheme.color_scheme;
    } else if (isValidColorScheme(rootScheme)) {
      this.explicitScheme = rootScheme;
    } else {
      this.explicitScheme = null;
    }

    if (this.explicitScheme === null) {
      this.attachSystemSchemeListener();
    }

    const initialScheme: ColorScheme =
      this.explicitScheme ?? this.readSystemColorScheme();

    const initialDensity: ThemeDensity = isValidThemeDensity(
      initialTheme?.density,
    )
      ? initialTheme.density
      : isValidThemeDensity(rootDensity)
        ? rootDensity
        : "default";

    const validated = validateThemeOverride({
      color_scheme: initialScheme,
      density: initialDensity,
      tokens: initialTheme?.tokens,
    });

    this.activeTokenOverrides = { ...validated.validTokens };
    this.domThemeApplied = isValidColorScheme(rootScheme);

    if (initialTheme !== undefined) {
      applyThemeOverride(
        {
          color_scheme: initialScheme,
          density: initialDensity,
          tokens: validated.validTokens,
        },
        this.targetRoot,
      );
      this.domThemeApplied = root !== undefined;
    }

    this.snapshot = {
      design_tokens: buildMergedTokens(initialScheme, validated.validTokens),
      color_scheme: initialScheme,
      density: initialDensity,
    };
  }

  public getSnapshot(): TokenSyncSnapshot {
    return cloneSnapshot(this.snapshot);
  }

  public getResolvedColor(token: CanonicalColorToken): string {
    const cached = this.snapshot.design_tokens[token];
    if (typeof cached === "string" && cached.length > 0) {
      return cached;
    }
    const fallback =
      this.snapshot.color_scheme === "dark"
        ? DEFAULT_DARK_TOKENS
        : DEFAULT_LIGHT_TOKENS;
    return fallback[token];
  }

  public subscribe(listener: ThemeSnapshotListener): () => void {
    if (this.disposed) {
      return () => undefined;
    }
    this.subscribers.add(listener);
    return () => {
      this.subscribers.delete(listener);
    };
  }

  public registerPort(
    instanceId: string,
    port: TokenSyncPortLike,
  ): () => void {
    if (this.disposed) {
      return () => undefined;
    }
    this.ports.set(instanceId, port);
    const current = this.getSnapshot();
    try {
      port.postMessage({
        jsonrpc: "2.0",
        method: "theme.sync",
        params: current,
      });
    } catch {
      this.ports.delete(instanceId);
    }

    return () => {
      if (this.ports.get(instanceId) === port) {
        this.ports.delete(instanceId);
      }
    };
  }

  public unregisterPort(instanceId: string): void {
    this.ports.delete(instanceId);
  }

  public applyAndBroadcast(theme?: BootstrapTheme): TokenSyncSnapshot {
    const root = this.getEffectiveRoot();
    if (isValidColorScheme(theme?.color_scheme)) {
      this.explicitScheme = theme.color_scheme;
      this.detachSystemSchemeListener();
    } else if (
      this.domThemeApplied &&
      root !== undefined &&
      !isValidColorScheme(root.dataset.theme)
    ) {
      this.explicitScheme = null;
      this.attachSystemSchemeListener();
    }

    const nextScheme: ColorScheme =
      this.explicitScheme ?? this.readSystemColorScheme();

    const nextDensity: ThemeDensity = isValidThemeDensity(theme?.density)
      ? theme.density
      : this.snapshot.density;

    const validated = applyThemeOverride(
      {
        color_scheme: nextScheme,
        density: nextDensity,
        tokens: theme?.tokens,
      },
      this.targetRoot,
    );

    this.activeTokenOverrides = { ...validated.validTokens };
    this.domThemeApplied = root !== undefined;

    const nextSnapshot: TokenSyncSnapshot = {
      design_tokens: buildMergedTokens(nextScheme, validated.validTokens),
      color_scheme: nextScheme,
      density: nextDensity,
    };

    this.commitSnapshot(nextSnapshot);
    return this.getSnapshot();
  }

  public clearExplicitScheme(): TokenSyncSnapshot {
    this.explicitScheme = null;
    this.attachSystemSchemeListener();

    const nextScheme = this.readSystemColorScheme();
    const root = this.getEffectiveRoot();

    applyThemeOverride(
      {
        color_scheme: nextScheme,
        density: this.snapshot.density,
        tokens: this.activeTokenOverrides,
      },
      this.targetRoot,
    );
    this.domThemeApplied = root !== undefined;

    const nextSnapshot: TokenSyncSnapshot = {
      design_tokens: buildMergedTokens(nextScheme, this.activeTokenOverrides),
      color_scheme: nextScheme,
      density: this.snapshot.density,
    };

    this.commitSnapshot(nextSnapshot);
    return this.getSnapshot();
  }

  public dispose(): void {
    this.disposed = true;
    this.detachSystemSchemeListener();
    this.ports.clear();
    this.subscribers.clear();
  }

  private getEffectiveRoot(): HTMLElement | undefined {
    return (
      this.targetRoot ??
      (typeof document !== "undefined" ? document.documentElement : undefined)
    );
  }

  private queryMediaList(): ColorSchemeMediaQueryList | null {
    if (typeof globalThis.matchMedia !== "function") {
      return null;
    }
    try {
      return (
        (globalThis.matchMedia(
          DARK_SCHEME_MEDIA_QUERY,
        ) as ColorSchemeMediaQueryList | null) ?? null
      );
    } catch {
      return null;
    }
  }

  private readSystemColorScheme(): ColorScheme {
    const mql = this.mediaQueryList ?? this.queryMediaList();
    return mql?.matches === true ? "dark" : "light";
  }

  private attachSystemSchemeListener(): void {
    if (this.disposed || this.cleanupMediaListener !== null) {
      return;
    }
    const mql = this.queryMediaList();
    if (mql === null) {
      return;
    }
    this.mediaQueryList = mql;
    const onChange = (event: ColorSchemeMediaChangeEvent): void => {
      if (this.disposed || this.explicitScheme !== null) {
        return;
      }
      const isDark =
        typeof event?.matches === "boolean"
          ? event.matches
          : Boolean(this.mediaQueryList?.matches);
      const nextScheme: ColorScheme = isDark ? "dark" : "light";
      applyThemeOverride(
        {
          color_scheme: nextScheme,
          density: this.snapshot.density,
          tokens: this.activeTokenOverrides,
        },
        this.targetRoot,
      );
      this.domThemeApplied = this.getEffectiveRoot() !== undefined;
      const nextSnapshot: TokenSyncSnapshot = {
        design_tokens: buildMergedTokens(nextScheme, this.activeTokenOverrides),
        color_scheme: nextScheme,
        density: this.snapshot.density,
      };
      this.commitSnapshot(nextSnapshot);
    };

    if (typeof mql.addEventListener === "function") {
      mql.addEventListener("change", onChange);
      this.cleanupMediaListener = () => {
        mql.removeEventListener?.("change", onChange);
      };
    } else if (typeof mql.addListener === "function") {
      mql.addListener(onChange);
      this.cleanupMediaListener = () => {
        mql.removeListener?.(onChange);
      };
    }
  }

  private detachSystemSchemeListener(): void {
    if (this.cleanupMediaListener !== null) {
      const cleanup = this.cleanupMediaListener;
      this.cleanupMediaListener = null;
      cleanup();
    }
    this.mediaQueryList = null;
  }

  private commitSnapshot(nextSnapshot: TokenSyncSnapshot): void {
    const changed = !snapshotsEqual(this.snapshot, nextSnapshot);
    this.snapshot = nextSnapshot;

    if (!changed || this.disposed) {
      return;
    }

    if (this.ports.size > 0) {
      for (const [instanceId, port] of Array.from(this.ports.entries())) {
        const syncCopy = cloneSnapshot(nextSnapshot);
        const eventCopy = cloneSnapshot(nextSnapshot);
        try {
          port.postMessage({
            jsonrpc: "2.0",
            method: "theme.sync",
            params: syncCopy,
          });
          port.postMessage({
            jsonrpc: "2.0",
            method: "events.notify",
            params: {
              topic: "context.themeChanged",
              data: eventCopy,
            },
          });
        } catch {
          this.ports.delete(instanceId);
        }
      }
    }

    if (this.subscribers.size > 0) {
      for (const listener of Array.from(this.subscribers)) {
        listener(cloneSnapshot(nextSnapshot));
      }
    }
  }
}
