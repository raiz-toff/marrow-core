import {
  CANONICAL_THEME_TOKENS,
  applyThemeOverride,
  isValidColorScheme,
  isValidThemeDensity,
  validateThemeOverride,
} from "../api/themeGuard";
import type {
  BootstrapTheme,
  CanonicalTokenName,
  ColorScheme,
  ThemeDensity,
} from "../api/types";

export const DEFAULT_LIGHT_TOKENS: Readonly<
  Record<CanonicalTokenName, string>
> = {
  "--marrow-bg-canvas": "#f4f4f5",
  "--marrow-bg-surface": "#ffffff",
  "--marrow-fg-primary": "#09090b",
  "--marrow-fg-muted": "#52525b",
  "--marrow-border-default": "#d4d4d8",
  "--marrow-accent": "#1d4ed8",
  "--marrow-status-ok": "#15803d",
  "--marrow-status-drift": "#b45309",
  "--marrow-status-error": "#b91c1c",
  "--marrow-font-sans": "Inter, ui-sans-serif, system-ui",
  "--marrow-font-mono": "JetBrains Mono, ui-monospace, monospace",
  "--marrow-radius-sm": "3px",
  "--marrow-radius-md": "6px",
};

export const DEFAULT_DARK_TOKENS: Readonly<Record<CanonicalTokenName, string>> =
  {
    "--marrow-bg-canvas": "#09090b",
    "--marrow-bg-surface": "#18181b",
    "--marrow-fg-primary": "#f4f4f5",
    "--marrow-fg-muted": "#a1a1aa",
    "--marrow-border-default": "#27272a",
    "--marrow-accent": "#60a5fa",
    "--marrow-status-ok": "#4ade80",
    "--marrow-status-drift": "#fbbf24",
    "--marrow-status-error": "#f87171",
    "--marrow-font-sans": "Inter, ui-sans-serif, system-ui",
    "--marrow-font-mono": "JetBrains Mono, ui-monospace, monospace",
    "--marrow-radius-sm": "3px",
    "--marrow-radius-md": "6px",
  };

export interface TokenSyncSnapshot {
  design_tokens: Record<string, string>;
  color_scheme: ColorScheme;
  density: ThemeDensity;
}

export interface TokenSyncPortLike {
  postMessage(message: unknown): void;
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

export class TokenSyncService {
  private readonly targetRoot: HTMLElement | undefined;
  private readonly ports = new Map<string, TokenSyncPortLike>();
  private snapshot: TokenSyncSnapshot;
  private disposed = false;

  constructor(initialTheme?: BootstrapTheme, targetRoot?: HTMLElement) {
    this.targetRoot = targetRoot;
    const root =
      targetRoot ??
      (typeof document !== "undefined" ? document.documentElement : undefined);

    const rootScheme = root?.dataset.theme;
    const rootDensity = root?.dataset.density;

    const initialScheme: ColorScheme = isValidColorScheme(
      initialTheme?.color_scheme,
    )
      ? initialTheme.color_scheme
      : isValidColorScheme(rootScheme)
        ? rootScheme
        : "light";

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

    if (initialTheme !== undefined) {
      applyThemeOverride(
        {
          color_scheme: initialScheme,
          density: initialDensity,
          tokens: validated.validTokens,
        },
        this.targetRoot,
      );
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
    const nextScheme: ColorScheme = isValidColorScheme(theme?.color_scheme)
      ? theme.color_scheme
      : this.snapshot.color_scheme;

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

    const nextSnapshot: TokenSyncSnapshot = {
      design_tokens: buildMergedTokens(nextScheme, validated.validTokens),
      color_scheme: nextScheme,
      density: nextDensity,
    };

    const changed = !snapshotsEqual(this.snapshot, nextSnapshot);
    this.snapshot = nextSnapshot;

    if (changed && !this.disposed && this.ports.size > 0) {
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

    return this.getSnapshot();
  }

  public dispose(): void {
    this.disposed = true;
    this.ports.clear();
  }
}
