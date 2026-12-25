import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  CANONICAL_COLOR_TOKENS,
  CANONICAL_THEME_TOKENS,
  applyThemeOverride,
  resetThemeOverride,
  validateThemeOverride,
} from "../src/api/themeGuard";
import {
  DEFAULT_DARK_TOKENS,
  DEFAULT_LIGHT_TOKENS,
  MCP_APPS_WB_TOKEN_MAP,
  TokenSyncService,
  buildMcpAppsWbAliases,
  formatHostTokensStyleCss,
  type ThemeTokenCache,
  type TokenSyncSnapshot,
} from "../src/extensions/tokenSync";

describe("themeGuard 13-token allowlist, CSS injection rejection, and clean reset", () => {
  beforeEach(() => {
    resetThemeOverride();
  });

  afterEach(() => {
    resetThemeOverride();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("allows and applies all exact 13 canonical --marrow-* tokens, color_scheme, and density", () => {
    expect(CANONICAL_THEME_TOKENS).toHaveLength(13);

    const validTokens: Record<string, string> = {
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
      "--marrow-font-mono": "'JetBrains Mono', ui-monospace, monospace",
      "--marrow-radius-sm": "3px",
      "--marrow-radius-md": "6px",
    };

    const res = applyThemeOverride({
      color_scheme: "dark",
      density: "compact",
      tokens: validTokens,
    });

    expect(res.rejected).toEqual([]);
    expect(res.appliedTokens).toHaveLength(13);
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(document.documentElement.dataset.density).toBe("compact");

    for (const [token, expected] of Object.entries(validTokens)) {
      expect(
        document.documentElement.style.getPropertyValue(token),
      ).toBe(expected);
    }
  });

  it("rejects unknown tokens, CSS injection payloads, and density 'comfortable'", () => {
    const res = applyThemeOverride({
      color_scheme: "solarized",
      density: "comfortable",
      tokens: {
        "--marrow-bg-canvas": "#123456; background: url(https://evil.invalid/x)",
        "--marrow-bg-surface": "#fff",
        "--marrow-fg-primary": "rgb(9, 9, 11)",
        "--marrow-fg-muted": "#52525b80",
        "--marrow-font-sans": "Inter; } body { display: none }",
        "--marrow-font-mono": "JetBrains Mono, url(https://evil.invalid/font)",
        "--marrow-radius-sm": "100px",
        "--marrow-radius-md": "6px; color: red",
        "--marrow-custom-shadow": "#000000",
        "--unrelated-var": "#ffffff",
      },
    });

    expect(res.appliedTokens).toEqual([]);
    expect(res.colorScheme).toBeNull();
    expect(res.density).toBeNull();
    expect(res.rejected).toContain("color_scheme");
    expect(res.rejected).toContain("density");
    expect(res.rejected).toContain("--marrow-bg-canvas");
    expect(res.rejected).toContain("--marrow-bg-surface");
    expect(res.rejected).toContain("--marrow-fg-primary");
    expect(res.rejected).toContain("--marrow-fg-muted");
    expect(res.rejected).toContain("--marrow-font-sans");
    expect(res.rejected).toContain("--marrow-font-mono");
    expect(res.rejected).toContain("--marrow-radius-sm");
    expect(res.rejected).toContain("--marrow-radius-md");
    expect(res.rejected).toContain("--marrow-custom-shadow");
    expect(res.rejected).toContain("--unrelated-var");

    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(document.documentElement.dataset.density).toBeUndefined();
    expect(
      document.documentElement.style.getPropertyValue("--marrow-bg-canvas"),
    ).toBe("");
    expect(
      document.documentElement.style.getPropertyValue("--marrow-font-sans"),
    ).toBe("");
  });

  it("rejects font tokens containing comments, backslashes, @-rules, or whitespace-only values", () => {
    const vectors = [
      "Inter /* injected */",
      "Inter \\26  monospace",
      "@import 'https://evil.invalid/a.css'",
      "{ color: red }",
      "   ",
    ];

    for (const badFont of vectors) {
      const check = validateThemeOverride({
        tokens: { "--marrow-font-sans": badFont },
      });
      expect(check.appliedTokens).toEqual([]);
      expect(check.rejected).toEqual(["--marrow-font-sans"]);
    }
  });

  it("removes stale custom properties on re-apply and clears all properties on resetThemeOverride", () => {
    applyThemeOverride({
      color_scheme: "light",
      density: "default",
      tokens: {
        "--marrow-accent": "#1d4ed8",
        "--marrow-radius-sm": "4px",
      },
    });

    expect(
      document.documentElement.style.getPropertyValue("--marrow-accent"),
    ).toBe("#1d4ed8");
    expect(
      document.documentElement.style.getPropertyValue("--marrow-radius-sm"),
    ).toBe("4px");

    applyThemeOverride({
      color_scheme: "dark",
      density: "compact",
      tokens: {
        "--marrow-accent": "#60a5fa",
      },
    });

    expect(
      document.documentElement.style.getPropertyValue("--marrow-accent"),
    ).toBe("#60a5fa");
    expect(
      document.documentElement.style.getPropertyValue("--marrow-radius-sm"),
    ).toBe("");
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(document.documentElement.dataset.density).toBe("compact");

    resetThemeOverride();

    expect(
      document.documentElement.style.getPropertyValue("--marrow-accent"),
    ).toBe("");
    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(document.documentElement.dataset.density).toBeUndefined();
  });
});

interface MockColorSchemeMediaController {
  readonly listenerCount: () => number;
  readonly setDark: (dark: boolean) => void;
}

function installMatchMediaMock(
  initialDark: boolean,
): MockColorSchemeMediaController {
  let dark = initialDark;
  const listeners = new Set<(event: { matches: boolean }) => void>();

  const mediaQueryList = {
    media: "(prefers-color-scheme: dark)",
    get matches(): boolean {
      return dark;
    },
    addEventListener(
      type: string,
      listener: (event: { matches: boolean }) => void,
    ): void {
      if (type === "change") {
        listeners.add(listener);
      }
    },
    removeEventListener(
      type: string,
      listener: (event: { matches: boolean }) => void,
    ): void {
      if (type === "change") {
        listeners.delete(listener);
      }
    },
  };

  vi.stubGlobal(
    "matchMedia",
    vi.fn((query: string) => {
      expect(query).toBe("(prefers-color-scheme: dark)");
      return mediaQueryList;
    }),
  );

  return {
    listenerCount: () => listeners.size,
    setDark: (nextDark: boolean) => {
      dark = nextDark;
      for (const listener of Array.from(listeners)) {
        listener({ matches: nextDark });
      }
    },
  };
}

describe("Slice 6A ThemeTokenCache, prefers-color-scheme sync, and MCP Apps --wb-* aliases", () => {
  beforeEach(() => {
    resetThemeOverride();
  });

  afterEach(() => {
    resetThemeOverride();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("implements ThemeTokenCache with O(1) getResolvedColor without getComputedStyle, notifies on change, skips identical re-apply, and cleans up on dispose", () => {
    const rootEl = document.createElement("div");
    const service = new TokenSyncService(
      {
        color_scheme: "light",
        density: "default",
        tokens: { "--marrow-accent": "#2563eb" },
      },
      rootEl,
    );
    const cache: ThemeTokenCache = service;

    const computedStyleSpy = vi.spyOn(window, "getComputedStyle");
    for (const colorToken of CANONICAL_COLOR_TOKENS) {
      const resolved = cache.getResolvedColor(colorToken);
      expect(resolved).toMatch(/^#[0-9a-fA-F]{6}$/);
    }
    expect(cache.getResolvedColor("--marrow-accent")).toBe("#2563eb");
    expect(cache.getResolvedColor("--marrow-bg-canvas")).toBe(
      DEFAULT_LIGHT_TOKENS["--marrow-bg-canvas"],
    );
    expect(computedStyleSpy).not.toHaveBeenCalled();

    const observedSnapshots: TokenSyncSnapshot[] = [];
    const unsubscribe = cache.subscribe((snap) => {
      observedSnapshots.push(snap);
      // Mutating caller copy must not corrupt internal cache state.
      snap.design_tokens["--marrow-accent"] = "#000000";
    });

    // Identical re-apply must be a strict no-op for subscribers.
    service.applyAndBroadcast({
      color_scheme: "light",
      density: "default",
      tokens: { "--marrow-accent": "#2563eb" },
    });
    expect(observedSnapshots).toHaveLength(0);

    // Real theme change notifies subscriber once with cloned snapshot.
    service.applyAndBroadcast({
      color_scheme: "dark",
      density: "compact",
      tokens: { "--marrow-accent": "#38bdf8" },
    });
    expect(observedSnapshots).toHaveLength(1);
    expect(observedSnapshots[0]?.color_scheme).toBe("dark");
    expect(observedSnapshots[0]?.density).toBe("compact");
    expect(cache.getResolvedColor("--marrow-accent")).toBe("#38bdf8");
    expect(cache.getResolvedColor("--marrow-bg-canvas")).toBe(
      DEFAULT_DARK_TOKENS["--marrow-bg-canvas"],
    );
    expect(computedStyleSpy).not.toHaveBeenCalled();

    // Explicit unsubscribe stops notifications.
    unsubscribe();
    service.applyAndBroadcast({
      color_scheme: "light",
      density: "default",
    });
    expect(observedSnapshots).toHaveLength(1);

    // dispose() clears active subscribers and prevents post-dispose subscriptions.
    const postDisposeSnapshots: TokenSyncSnapshot[] = [];
    cache.subscribe((snap) => postDisposeSnapshots.push(snap));
    service.dispose();
    cache.subscribe((snap) => postDisposeSnapshots.push(snap));

    service.applyAndBroadcast({
      color_scheme: "dark",
      density: "compact",
    });
    expect(postDisposeSnapshots).toHaveLength(0);
  });

  it("syncs OS prefers-color-scheme changes when unpinned and broadcasts to subscribers and MessagePorts", () => {
    const media = installMatchMediaMock(true);
    const rootEl = document.createElement("div");

    const service = new TokenSyncService(
      {
        tokens: { "--marrow-accent": "#38bdf8" },
      },
      rootEl,
    );

    expect(media.listenerCount()).toBe(1);
    expect(service.getSnapshot().color_scheme).toBe("dark");
    expect(service.getResolvedColor("--marrow-bg-surface")).toBe(
      DEFAULT_DARK_TOKENS["--marrow-bg-surface"],
    );
    expect(service.getResolvedColor("--marrow-accent")).toBe("#38bdf8");
    expect(rootEl.dataset.theme).toBe("dark");

    const cacheUpdates: TokenSyncSnapshot[] = [];
    service.subscribe((snap) => cacheUpdates.push(snap));

    const portMessages: unknown[] = [];
    service.registerPort("mcp-frame-1", {
      postMessage: (msg) => portMessages.push(msg),
    });
    expect(portMessages).toHaveLength(1);

    // OS switches dark -> light while unpinned.
    media.setDark(false);

    expect(service.getSnapshot().color_scheme).toBe("light");
    expect(service.getResolvedColor("--marrow-bg-surface")).toBe(
      DEFAULT_LIGHT_TOKENS["--marrow-bg-surface"],
    );
    // Custom token override stays intact across OS scheme switch.
    expect(service.getResolvedColor("--marrow-accent")).toBe("#38bdf8");
    expect(rootEl.dataset.theme).toBe("light");

    expect(cacheUpdates).toHaveLength(1);
    expect(cacheUpdates[0]?.color_scheme).toBe("light");

    expect(portMessages).toHaveLength(3);
    expect(portMessages[1]).toEqual({
      jsonrpc: "2.0",
      method: "theme.sync",
      params: service.getSnapshot(),
    });
    expect(portMessages[2]).toEqual({
      jsonrpc: "2.0",
      method: "events.notify",
      params: {
        topic: "context.themeChanged",
        data: service.getSnapshot(),
      },
    });

    // Duplicate OS light notification is a no-op.
    media.setDark(false);
    expect(cacheUpdates).toHaveLength(1);
    expect(portMessages).toHaveLength(3);

    // dispose() removes the matchMedia listener cleanly.
    service.dispose();
    expect(media.listenerCount()).toBe(0);
    media.setDark(true);
    expect(cacheUpdates).toHaveLength(1);
  });

  it("ignores OS prefers-color-scheme toggles when color_scheme is explicitly pinned and resumes tracking on clearExplicitScheme or cleared root dataset", () => {
    const media = installMatchMediaMock(false);
    const rootEl = document.createElement("div");

    // Pinned via initialTheme.color_scheme = "light".
    const pinnedInit = new TokenSyncService({ color_scheme: "light" }, rootEl);
    const initUpdates: TokenSyncSnapshot[] = [];
    pinnedInit.subscribe((snap) => initUpdates.push(snap));

    media.setDark(true);
    expect(pinnedInit.getSnapshot().color_scheme).toBe("light");
    expect(initUpdates).toHaveLength(0);

    // Preserves pinned scheme when applyAndBroadcast updates density without color_scheme.
    pinnedInit.applyAndBroadcast({ color_scheme: "dark" });
    media.setDark(false);
    const afterDensityOnly = pinnedInit.applyAndBroadcast({
      density: "compact",
    });
    expect(afterDensityOnly.color_scheme).toBe("dark");
    expect(afterDensityOnly.density).toBe("compact");

    // clearExplicitScheme() unpins and immediately adopts current OS scheme ("light").
    const unpinnedSnap = pinnedInit.clearExplicitScheme();
    expect(unpinnedSnap.color_scheme).toBe("light");
    expect(rootEl.dataset.theme).toBe("light");

    // Subsequent OS toggle dark -> true now updates the unpinned service.
    media.setDark(true);
    expect(pinnedInit.getSnapshot().color_scheme).toBe("dark");
    pinnedInit.dispose();

    // Pinned via root.dataset.theme, then unpinned by clearing root.dataset.theme before applyAndBroadcast.
    const rootPinnedEl = document.createElement("div");
    rootPinnedEl.dataset.theme = "light";
    const rootPinnedSvc = new TokenSyncService(undefined, rootPinnedEl);
    expect(rootPinnedSvc.getSnapshot().color_scheme).toBe("light");

    media.setDark(true);
    expect(rootPinnedSvc.getSnapshot().color_scheme).toBe("light");

    delete rootPinnedEl.dataset.theme;
    const adoptedAfterClear = rootPinnedSvc.applyAndBroadcast({
      density: "compact",
    });
    expect(adoptedAfterClear.color_scheme).toBe("dark");
    expect(adoptedAfterClear.density).toBe("compact");
    rootPinnedSvc.dispose();
  });

  it("maps all 13 read-only MCP Apps --wb-* aliases and emits them strictly when includeMcpWbAliases is true", () => {
    expect(Object.keys(MCP_APPS_WB_TOKEN_MAP)).toHaveLength(13);
    expect(Object.isFrozen(MCP_APPS_WB_TOKEN_MAP)).toBe(true);

    const rootEl = document.createElement("div");
    const service = new TokenSyncService(
      {
        color_scheme: "dark",
        density: "compact",
        tokens: {
          "--marrow-accent": "#38bdf8",
          "--marrow-border-default": "#3f3f46",
          "--marrow-status-drift": "#f59e0b",
          "--marrow-status-error": "#ef4444",
        },
      },
      rootEl,
    );

    const snap = service.getSnapshot();
    const wbAliases = buildMcpAppsWbAliases(snap);

    expect(wbAliases).toEqual({
      "--wb-bg-canvas": DEFAULT_DARK_TOKENS["--marrow-bg-canvas"],
      "--wb-bg-surface": DEFAULT_DARK_TOKENS["--marrow-bg-surface"],
      "--wb-fg-primary": DEFAULT_DARK_TOKENS["--marrow-fg-primary"],
      "--wb-fg-muted": DEFAULT_DARK_TOKENS["--marrow-fg-muted"],
      "--wb-border-subtle": "#3f3f46",
      "--wb-accent": "#38bdf8",
      "--wb-status-ok": DEFAULT_DARK_TOKENS["--marrow-status-ok"],
      "--wb-status-warn": "#f59e0b",
      "--wb-status-crit": "#ef4444",
      "--wb-font-sans": DEFAULT_DARK_TOKENS["--marrow-font-sans"],
      "--wb-font-mono": DEFAULT_DARK_TOKENS["--marrow-font-mono"],
      "--wb-radius-sm": DEFAULT_DARK_TOKENS["--marrow-radius-sm"],
      "--wb-radius-md": DEFAULT_DARK_TOKENS["--marrow-radius-md"],
    });

    // Default CSS output emits color-scheme + 13 --marrow-* declarations only (no --wb-* aliases).
    const defaultCss = formatHostTokensStyleCss(snap);
    expect(defaultCss.startsWith(":root { color-scheme: dark;")).toBe(true);
    expect(defaultCss.endsWith("}")).toBe(true);
    for (const marrowToken of CANONICAL_THEME_TOKENS) {
      expect(defaultCss).toContain(`${marrowToken}: ${snap.design_tokens[marrowToken]};`);
    }
    expect(defaultCss).not.toContain("--wb-");

    const explicitFalseCss = formatHostTokensStyleCss(snap, {
      includeMcpWbAliases: false,
    });
    expect(explicitFalseCss).toBe(defaultCss);

    // MCP Apps mode includes all 13 --wb-* aliases after the 13 --marrow-* tokens.
    const mcpCss = formatHostTokensStyleCss(snap, {
      includeMcpWbAliases: true,
    });
    expect(mcpCss.startsWith(":root { color-scheme: dark;")).toBe(true);
    for (const marrowToken of CANONICAL_THEME_TOKENS) {
      expect(mcpCss).toContain(`${marrowToken}: ${snap.design_tokens[marrowToken]};`);
    }
    for (const [wbToken, expectedVal] of Object.entries(wbAliases)) {
      expect(mcpCss).toContain(`${wbToken}: ${expectedVal};`);
    }

    // Read-only invariant: --wb-* keys are rejected by themeGuard and cannot overwrite --marrow-* tokens.
    const guardCheck = validateThemeOverride({
      tokens: {
        "--wb-accent": "#ff00ff",
        "--wb-bg-canvas": "#000000",
      },
    });
    expect(guardCheck.appliedTokens).toEqual([]);
    expect(guardCheck.rejected).toEqual(["--wb-accent", "--wb-bg-canvas"]);

    // Tampered snapshot values fall back to canonical safe defaults instead of injecting raw CSS.
    const tamperedCss = formatHostTokensStyleCss(
      {
        color_scheme: "dark",
        density: "default",
        design_tokens: {
          ...snap.design_tokens,
          "--marrow-accent": "#123456; } body { display: none",
        },
      },
      { includeMcpWbAliases: true },
    );
    expect(tamperedCss).not.toContain("display: none");
    expect(tamperedCss).toContain(
      `--marrow-accent: ${DEFAULT_DARK_TOKENS["--marrow-accent"]};`,
    );
    expect(tamperedCss).toContain(
      `--wb-accent: ${DEFAULT_DARK_TOKENS["--marrow-accent"]};`,
    );

    service.dispose();
  });
});
