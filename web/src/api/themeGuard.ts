import type {
  CanonicalColorToken,
  CanonicalFontToken,
  CanonicalRadiusToken,
  CanonicalTokenName,
  ColorScheme,
  ThemeDensity,
  ThemeOverrideInput,
} from "./types";

export const CANONICAL_COLOR_TOKENS: ReadonlyArray<CanonicalColorToken> = [
  "--marrow-bg-canvas",
  "--marrow-bg-surface",
  "--marrow-fg-primary",
  "--marrow-fg-muted",
  "--marrow-border-default",
  "--marrow-accent",
  "--marrow-status-ok",
  "--marrow-status-drift",
  "--marrow-status-error",
];

export const CANONICAL_FONT_TOKENS: ReadonlyArray<CanonicalFontToken> = [
  "--marrow-font-sans",
  "--marrow-font-mono",
];

export const CANONICAL_RADIUS_TOKENS: ReadonlyArray<CanonicalRadiusToken> = [
  "--marrow-radius-sm",
  "--marrow-radius-md",
];

export const CANONICAL_THEME_TOKENS: ReadonlyArray<CanonicalTokenName> = [
  ...CANONICAL_COLOR_TOKENS,
  ...CANONICAL_FONT_TOKENS,
  ...CANONICAL_RADIUS_TOKENS,
];

const HEX_COLOR_RE = /^#[0-9a-fA-F]{6}$/;
const SAFE_FONT_FAMILY_RE = /^[A-Za-z0-9 ,'"-]+$/;
const RADIUS_PX_RE = /^\d{1,2}px$/;
const MAX_FONT_TOKEN_LENGTH = 128;

const COLOR_TOKEN_SET = new Set<string>(CANONICAL_COLOR_TOKENS);
const FONT_TOKEN_SET = new Set<string>(CANONICAL_FONT_TOKENS);
const RADIUS_TOKEN_SET = new Set<string>(CANONICAL_RADIUS_TOKENS);

const appliedPropertiesByRoot = new WeakMap<HTMLElement, Set<string>>();

export interface ThemeGuardResult {
  colorScheme: ColorScheme | null;
  density: ThemeDensity | null;
  appliedTokens: CanonicalTokenName[];
  validTokens: Partial<Record<CanonicalTokenName, string>>;
  rejected: string[];
}

export function isValidColorScheme(value: unknown): value is ColorScheme {
  return value === "light" || value === "dark";
}

export function isValidThemeDensity(value: unknown): value is ThemeDensity {
  return value === "default" || value === "compact";
}

export function isCanonicalTokenName(key: string): key is CanonicalTokenName {
  return (
    COLOR_TOKEN_SET.has(key) ||
    FONT_TOKEN_SET.has(key) ||
    RADIUS_TOKEN_SET.has(key)
  );
}

export function isValidThemeTokenValue(
  tokenName: string,
  rawValue: unknown,
): rawValue is string {
  if (typeof rawValue !== "string") {
    return false;
  }
  if (COLOR_TOKEN_SET.has(tokenName)) {
    return HEX_COLOR_RE.test(rawValue);
  }
  if (FONT_TOKEN_SET.has(tokenName)) {
    if (
      rawValue.length === 0 ||
      rawValue.length > MAX_FONT_TOKEN_LENGTH ||
      rawValue.trim().length === 0
    ) {
      return false;
    }
    if (
      rawValue.includes(";") ||
      rawValue.includes("{") ||
      rawValue.includes("}") ||
      rawValue.toLowerCase().includes("url(") ||
      rawValue.includes("/*") ||
      rawValue.includes("\\") ||
      rawValue.includes("@")
    ) {
      return false;
    }
    return SAFE_FONT_FAMILY_RE.test(rawValue);
  }
  if (RADIUS_TOKEN_SET.has(tokenName)) {
    return RADIUS_PX_RE.test(rawValue);
  }
  return false;
}

export function validateThemeOverride(
  input: ThemeOverrideInput | null | undefined,
): ThemeGuardResult {
  const rejected: string[] = [];
  const appliedTokens: CanonicalTokenName[] = [];
  const validTokens: Partial<Record<CanonicalTokenName, string>> = {};
  let colorScheme: ColorScheme | null = null;
  let density: ThemeDensity | null = null;

  if (!input || typeof input !== "object") {
    return { colorScheme, density, appliedTokens, validTokens, rejected };
  }

  if (input.color_scheme !== undefined) {
    if (isValidColorScheme(input.color_scheme)) {
      colorScheme = input.color_scheme;
    } else {
      rejected.push("color_scheme");
    }
  }

  if (input.density !== undefined) {
    if (isValidThemeDensity(input.density)) {
      density = input.density;
    } else {
      rejected.push("density");
    }
  }

  if (input.tokens !== undefined) {
    if (typeof input.tokens !== "object" || input.tokens === null || Array.isArray(input.tokens)) {
      rejected.push("tokens");
    } else {
      for (const key of Object.keys(input.tokens)) {
        if (!Object.prototype.hasOwnProperty.call(input.tokens, key)) {
          continue;
        }
        const candidateValue = input.tokens[key];
        if (!isCanonicalTokenName(key)) {
          rejected.push(key);
          continue;
        }
        if (!isValidThemeTokenValue(key, candidateValue)) {
          rejected.push(key);
          continue;
        }
        validTokens[key] = candidateValue;
        appliedTokens.push(key);
      }
    }
  }

  return { colorScheme, density, appliedTokens, validTokens, rejected };
}

function getTrackedSet(root: HTMLElement): Set<string> {
  let tracked = appliedPropertiesByRoot.get(root);
  if (tracked === undefined) {
    tracked = new Set<string>();
    appliedPropertiesByRoot.set(root, tracked);
  }
  return tracked;
}

export function applyThemeOverride(
  input: ThemeOverrideInput | null | undefined,
  targetRoot?: HTMLElement,
): ThemeGuardResult {
  const result = validateThemeOverride(input);
  const root =
    targetRoot ??
    (typeof document !== "undefined" ? document.documentElement : undefined);

  if (root === undefined) {
    return result;
  }

  const tracked = getTrackedSet(root);
  const nextKeys = new Set<string>(result.appliedTokens);

  for (const prevKey of Array.from(tracked)) {
    if (!nextKeys.has(prevKey)) {
      root.style.removeProperty(prevKey);
      tracked.delete(prevKey);
    }
  }

  for (const tokenKey of result.appliedTokens) {
    const val = result.validTokens[tokenKey];
    if (val !== undefined) {
      root.style.setProperty(tokenKey, val);
      tracked.add(tokenKey);
    }
  }

  if (result.colorScheme !== null) {
    root.dataset.theme = result.colorScheme;
    root.classList.toggle("dark", result.colorScheme === "dark");
  }

  if (result.density !== null) {
    root.dataset.density = result.density;
  }

  return result;
}

export function resetThemeOverride(targetRoot?: HTMLElement): void {
  const root =
    targetRoot ??
    (typeof document !== "undefined" ? document.documentElement : undefined);
  if (root === undefined) {
    return;
  }

  const tracked = appliedPropertiesByRoot.get(root);
  if (tracked !== undefined) {
    for (const tokenKey of tracked) {
      root.style.removeProperty(tokenKey);
    }
    tracked.clear();
  }

  delete root.dataset.theme;
  delete root.dataset.density;
  root.classList.remove("dark");
}
