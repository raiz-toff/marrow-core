import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  CANONICAL_THEME_TOKENS,
  applyThemeOverride,
  resetThemeOverride,
  validateThemeOverride,
} from "../src/api/themeGuard";

describe("themeGuard 13-token allowlist, CSS injection rejection, and clean reset", () => {
  beforeEach(() => {
    resetThemeOverride();
  });

  afterEach(() => {
    resetThemeOverride();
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
