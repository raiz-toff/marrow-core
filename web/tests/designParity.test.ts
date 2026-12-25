import { describe, expect, it } from "vitest";

interface FsDirent {
  name: string;
  isDirectory(): boolean;
  isFile(): boolean;
}

interface NodeFs {
  readFileSync(filePath: string, encoding: "utf8"): string;
  readdirSync(dirPath: string, options: { withFileTypes: true }): FsDirent[];
  existsSync(filePath: string): boolean;
}

interface CssStatement {
  kind: "semicolon" | "block";
  prelude: string;
  body: string;
}

const NODE_FS_MODULE = "node:fs";

const CANONICAL_LAYERS = [
  "reset",
  "tokens",
  "primitives",
  "shell",
  "views",
  "extensions",
  "overrides",
] as const;

const CANONICAL_LAYER_ORDER_PRELUDE = `@layer ${CANONICAL_LAYERS.join(", ")}`;
const CANONICAL_LAYER_ORDER_STATEMENT = `${CANONICAL_LAYER_ORDER_PRELUDE};`;

const FILE_ALLOWED_LAYERS: Record<string, readonly string[]> = {
  "layers.css": [],
  "tokens.css": ["reset", "tokens"],
  "primitives.css": ["primitives"],
  "shell.css": ["shell"],
  "views.css": ["views"],
  "extensions.css": ["extensions"],
  "overrides.css": ["overrides"],
};

const ALLOWED_PROPERTY_DESCRIPTORS = new Set([
  "syntax",
  "inherits",
  "initial-value",
]);

async function loadFs(): Promise<NodeFs> {
  return (await import(NODE_FS_MODULE)) as unknown as NodeFs;
}

function resolveFromTests(relativePath: string): string {
  return decodeURIComponent(new URL(relativePath, import.meta.url).pathname);
}

function stripCssComments(css: string): { stripped: string; errors: string[] } {
  const errors: string[] = [];
  let out = "";
  let quote: '"' | "'" | null = null;
  let i = 0;

  while (i < css.length) {
    const ch = css[i];
    if (quote !== null) {
      out += ch ?? "";
      if (ch === "\\" && i + 1 < css.length) {
        out += css[i + 1] ?? "";
        i += 2;
        continue;
      }
      if (ch === quote) {
        quote = null;
      }
      i += 1;
      continue;
    }

    if (ch === '"' || ch === "'") {
      quote = ch;
      out += ch;
      i += 1;
      continue;
    }

    if (ch === "/" && css[i + 1] === "*") {
      const closeIdx = css.indexOf("*/", i + 2);
      if (closeIdx === -1) {
        errors.push("Unclosed CSS block comment");
        break;
      }
      out += " ";
      i = closeIdx + 2;
      continue;
    }

    out += ch ?? "";
    i += 1;
  }

  return { stripped: out, errors };
}

function scanCssStatements(cleanCss: string): {
  statements: CssStatement[];
  errors: string[];
} {
  const statements: CssStatement[] = [];
  const errors: string[] = [];
  let quote: '"' | "'" | null = null;
  let depth = 0;
  let stmtStart = 0;
  let blockPrelude = "";
  let bodyStart = 0;

  for (let i = 0; i < cleanCss.length; i += 1) {
    const ch = cleanCss[i];
    if (quote !== null) {
      if (ch === "\\") {
        i += 1;
        continue;
      }
      if (ch === quote) {
        quote = null;
      }
      continue;
    }

    if (ch === '"' || ch === "'") {
      quote = ch;
      continue;
    }

    if (depth === 0) {
      if (ch === ";") {
        const prelude = cleanCss.slice(stmtStart, i).trim();
        statements.push({ kind: "semicolon", prelude, body: "" });
        stmtStart = i + 1;
      } else if (ch === "{") {
        blockPrelude = cleanCss.slice(stmtStart, i).trim();
        bodyStart = i + 1;
        depth = 1;
      } else if (ch === "}") {
        errors.push('Unexpected closing brace "}" at depth 0');
        stmtStart = i + 1;
      }
    } else if (ch === "{") {
      depth += 1;
    } else if (ch === "}") {
      depth -= 1;
      if (depth === 0) {
        const body = cleanCss.slice(bodyStart, i);
        statements.push({ kind: "block", prelude: blockPrelude, body });
        stmtStart = i + 1;
        blockPrelude = "";
      }
    }
  }

  if (quote !== null) {
    errors.push("Unclosed CSS string literal");
  } else if (depth !== 0) {
    errors.push(`Unclosed CSS block for "${blockPrelude}"`);
  } else {
    const trailing = cleanCss.slice(stmtStart).trim();
    if (trailing.length > 0) {
      errors.push(`Unterminated top-level CSS text "${trailing}"`);
    }
  }

  return { statements, errors };
}

function splitCssTopLevel(input: string, delimiter: string): string[] {
  const parts: string[] = [];
  let quote: '"' | "'" | null = null;
  let parenDepth = 0;
  let segStart = 0;

  for (let i = 0; i < input.length; i += 1) {
    const ch = input[i];
    if (quote !== null) {
      if (ch === "\\") {
        i += 1;
        continue;
      }
      if (ch === quote) {
        quote = null;
      }
      continue;
    }

    if (ch === '"' || ch === "'") {
      quote = ch;
      continue;
    }

    if (ch === "(") {
      parenDepth += 1;
      continue;
    }
    if (ch === ")" && parenDepth > 0) {
      parenDepth -= 1;
      continue;
    }

    if (parenDepth === 0 && ch === delimiter) {
      parts.push(input.slice(segStart, i));
      segStart = i + 1;
    }
  }

  parts.push(input.slice(segStart));
  return parts;
}

function findCharOutsideQuotes(input: string, target: string): number {
  let quote: '"' | "'" | null = null;
  for (let i = 0; i < input.length; i += 1) {
    const ch = input[i];
    if (quote !== null) {
      if (ch === "\\") {
        i += 1;
        continue;
      }
      if (ch === quote) {
        quote = null;
      }
      continue;
    }
    if (ch === '"' || ch === "'") {
      quote = ch;
      continue;
    }
    if (ch === target) {
      return i;
    }
  }
  return -1;
}

function hasBracesOutsideQuotes(input: string): boolean {
  return (
    findCharOutsideQuotes(input, "{") !== -1 ||
    findCharOutsideQuotes(input, "}") !== -1
  );
}

function parseCssDeclarations(body: string): Array<[string, string]> {
  const decls: Array<[string, string]> = [];
  for (const raw of splitCssTopLevel(body, ";")) {
    const trimmed = raw.trim();
    if (trimmed.length === 0) {
      continue;
    }
    const colonIdx = findCharOutsideQuotes(trimmed, ":");
    if (colonIdx <= 0) {
      throw new Error(`Malformed CSS declaration "${trimmed}"`);
    }
    const prop = trimmed.slice(0, colonIdx).trim();
    const val = trimmed.slice(colonIdx + 1).trim();
    decls.push([prop, val]);
  }
  return decls;
}

export function validateLayeredStylesheet(
  fileName: string,
  css: string,
): string[] {
  const baseName = fileName.split(/[\\/]/).pop() ?? fileName;
  const violations: string[] = [];

  const commentRes = stripCssComments(css);
  for (const err of commentRes.errors) {
    violations.push(`${baseName}: ${err}`);
  }
  if (violations.length > 0) {
    return violations;
  }

  const scanRes = scanCssStatements(commentRes.stripped);
  for (const err of scanRes.errors) {
    violations.push(`${baseName}: ${err}`);
  }

  for (const stmt of scanRes.statements) {
    const normalizedPrelude = stmt.prelude.replace(/\s+/g, " ").trim();

    if (stmt.kind === "semicolon") {
      if (normalizedPrelude !== CANONICAL_LAYER_ORDER_PRELUDE) {
        violations.push(
          `${baseName}: forbidden top-level statement "${normalizedPrelude};"`,
        );
      }
      continue;
    }

    if (normalizedPrelude.startsWith("@layer")) {
      const layerMatch = /^@layer\s+([a-zA-Z0-9_-]+)$/.exec(normalizedPrelude);
      const layerName = layerMatch?.[1];
      if (!layerName) {
        violations.push(
          `${baseName}: invalid @layer block "${normalizedPrelude}"`,
        );
        continue;
      }
      if (!(CANONICAL_LAYERS as readonly string[]).includes(layerName)) {
        violations.push(`${baseName}: unknown @layer "${layerName}"`);
        continue;
      }
      const allowedForFile = FILE_ALLOWED_LAYERS[baseName];
      if (allowedForFile !== undefined && !allowedForFile.includes(layerName)) {
        violations.push(
          `${baseName}: @layer "${layerName}" is not permitted in ${baseName}`,
        );
      }
      continue;
    }

    if (normalizedPrelude.startsWith("@property")) {
      const propMatch = /^@property\s+(--[a-zA-Z0-9_-]+)$/.exec(
        normalizedPrelude,
      );
      if (!propMatch?.[1]) {
        violations.push(
          `${baseName}: invalid @property identifier in "${normalizedPrelude}"`,
        );
      }
      if (baseName !== "tokens.css") {
        violations.push(
          `${baseName}: top-level @property "${normalizedPrelude}" is only permitted in tokens.css`,
        );
      }
      if (hasBracesOutsideQuotes(stmt.body)) {
        violations.push(
          `${baseName}: nested block forbidden inside "${normalizedPrelude}"`,
        );
        continue;
      }
      const seenDescriptors = new Set<string>();
      for (const rawDecl of splitCssTopLevel(stmt.body, ";")) {
        const decl = rawDecl.trim();
        if (decl.length === 0) {
          continue;
        }
        const colonIdx = findCharOutsideQuotes(decl, ":");
        if (colonIdx <= 0) {
          violations.push(
            `${baseName}: malformed declaration "${decl}" in "${normalizedPrelude}"`,
          );
          continue;
        }
        const descName = decl.slice(0, colonIdx).trim();
        const descVal = decl.slice(colonIdx + 1).trim();
        if (!ALLOWED_PROPERTY_DESCRIPTORS.has(descName)) {
          violations.push(
            `${baseName}: disallowed descriptor "${descName}" in "${normalizedPrelude}"`,
          );
        } else if (descVal.length === 0) {
          violations.push(
            `${baseName}: empty descriptor "${descName}" in "${normalizedPrelude}"`,
          );
        } else if (seenDescriptors.has(descName)) {
          violations.push(
            `${baseName}: duplicate descriptor "${descName}" in "${normalizedPrelude}"`,
          );
        }
        seenDescriptors.add(descName);
      }
      if (seenDescriptors.size === 0) {
        violations.push(
          `${baseName}: empty @property block "${normalizedPrelude}"`,
        );
      }
      continue;
    }

    violations.push(
      `${baseName}: unlayered top-level CSS rule "${normalizedPrelude}"`,
    );
  }

  return violations;
}

export function parseTokensCssLightDark(tokensCss: string): {
  light: Record<string, string>;
  dark: Record<string, string>;
} {
  const commentRes = stripCssComments(tokensCss);
  if (commentRes.errors.length > 0) {
    throw new Error(commentRes.errors.join("; "));
  }
  const topRes = scanCssStatements(commentRes.stripped);
  if (topRes.errors.length > 0) {
    throw new Error(topRes.errors.join("; "));
  }

  const tokenLayerBlocks = topRes.statements.filter(
    (s) =>
      s.kind === "block" &&
      s.prelude.replace(/\s+/g, " ").trim() === "@layer tokens",
  );
  if (tokenLayerBlocks.length === 0) {
    throw new Error("Missing @layer tokens block in tokens.css");
  }

  const light: Record<string, string> = {};
  const dark: Record<string, string> = {};
  let rootColorScheme: string | null = null;
  let lightThemeColorScheme: string | null = null;
  let darkThemeColorScheme: string | null = null;
  let lightDarkCount = 0;

  for (const layerBlock of tokenLayerBlocks) {
    const innerRes = scanCssStatements(layerBlock.body);
    if (innerRes.errors.length > 0) {
      throw new Error(innerRes.errors.join("; "));
    }

    for (const rule of innerRes.statements) {
      if (rule.kind !== "block") {
        continue;
      }
      const sel = rule.prelude.replace(/\s+/g, " ").trim();
      const compactSel = sel.replace(/\s+/g, "");

      if (sel === ":root") {
        for (const [prop, val] of parseCssDeclarations(rule.body)) {
          if (prop === "color-scheme") {
            rootColorScheme = val.replace(/\s+/g, " ").trim();
            continue;
          }
          if (!prop.startsWith("--marrow-")) {
            continue;
          }
          if (val.startsWith("light-dark(") && val.endsWith(")")) {
            const inner = val.slice("light-dark(".length, -1);
            const parts = splitCssTopLevel(inner, ",");
            const lightVal = parts[0]?.trim();
            const darkVal = parts[1]?.trim();
            if (parts.length !== 2 || !lightVal || !darkVal) {
              throw new Error(
                `Malformed light-dark() declaration for ${prop}: ${val}`,
              );
            }
            light[prop] = lightVal;
            dark[prop] = darkVal;
            lightDarkCount += 1;
          } else if (val.includes("light-dark(")) {
            throw new Error(
              `Invalid partial light-dark() value for ${prop}: ${val}`,
            );
          } else {
            light[prop] = val;
            dark[prop] = val;
          }
        }
      } else if (
        compactSel === ':root[data-theme="light"]' ||
        compactSel === ":root[data-theme='light']"
      ) {
        for (const [prop, val] of parseCssDeclarations(rule.body)) {
          if (prop === "color-scheme") {
            lightThemeColorScheme = val.replace(/\s+/g, " ").trim();
          }
        }
      } else if (
        compactSel === ':root[data-theme="dark"]' ||
        compactSel === ":root[data-theme='dark']"
      ) {
        for (const [prop, val] of parseCssDeclarations(rule.body)) {
          if (prop === "color-scheme") {
            darkThemeColorScheme = val.replace(/\s+/g, " ").trim();
          }
        }
      }
    }
  }

  if (rootColorScheme !== "light dark") {
    throw new Error(
      `Expected :root in @layer tokens to set color-scheme: light dark, got ${String(rootColorScheme)}`,
    );
  }
  if (lightThemeColorScheme !== "light") {
    throw new Error(
      `Expected :root[data-theme="light"] in @layer tokens to set color-scheme: light, got ${String(lightThemeColorScheme)}`,
    );
  }
  if (darkThemeColorScheme !== "dark") {
    throw new Error(
      `Expected :root[data-theme="dark"] in @layer tokens to set color-scheme: dark, got ${String(darkThemeColorScheme)}`,
    );
  }
  if (lightDarkCount !== 9) {
    throw new Error(
      `Expected 9 color tokens using light-dark() in @layer tokens :root, got ${lightDarkCount}`,
    );
  }

  return { light, dark };
}

function parseDesignMdTokens(markdown: string): {
  light: Record<string, string>;
  dark: Record<string, string>;
} {
  const light: Record<string, string> = {};
  const dark: Record<string, string> = {};
  const rowRe =
    /^\|\s*`(--marrow-[a-z0-9-]+)`\s*\|\s*`([^`]+)`\s*\|\s*`([^`]+)`\s*\|/gm;
  let match: RegExpExecArray | null;
  while ((match = rowRe.exec(markdown)) !== null) {
    const token = match[1];
    const lightVal = match[2];
    const darkVal = match[3];
    if (token && lightVal && darkVal) {
      light[token] = lightVal.trim();
      dark[token] = darkVal.trim();
    }
  }
  return { light, dark };
}

function parseGoTokenMap(
  goSource: string,
  varName: string,
): Record<string, string> {
  const blockRe = new RegExp(
    `${varName}\\s*=\\s*map\\[string\\]string\\{([\\s\\S]*?)\\}`,
    "m",
  );
  const blockMatch = blockRe.exec(goSource);
  if (!blockMatch || !blockMatch[1]) {
    throw new Error(`Unable to locate Go map ${varName}`);
  }
  const result: Record<string, string> = {};
  const entryRe = /"(--marrow-[a-z0-9-]+)"\s*:\s*"([^"]+)"/g;
  let match: RegExpExecArray | null;
  while ((match = entryRe.exec(blockMatch[1])) !== null) {
    const key = match[1];
    const val = match[2];
    if (key && val) {
      result[key] = val;
    }
  }
  return result;
}

async function loadTsTokenConstant(
  fs: NodeFs,
  srcFiles: string[],
  constName: string,
): Promise<Record<string, string> | null> {
  const declRe = new RegExp(`\\b(?:const|let)\\s+${constName}\\b`);
  for (const filePath of srcFiles) {
    if (!filePath.endsWith(".ts") && !filePath.endsWith(".tsx")) {
      continue;
    }
    const content = fs.readFileSync(filePath, "utf8");
    const declMatch = declRe.exec(content);
    if (!declMatch) {
      continue;
    }

    let eqIdx = -1;
    for (
      let i = declMatch.index + declMatch[0].length;
      i < content.length;
      i += 1
    ) {
      if (
        content[i] === "=" &&
        content[i + 1] !== ">" &&
        content[i - 1] !== "!" &&
        content[i - 1] !== "="
      ) {
        eqIdx = i;
        break;
      }
    }

    if (eqIdx !== -1) {
      const openBrace = content.indexOf("{", eqIdx);
      if (openBrace !== -1) {
        let depth = 0;
        let quote: '"' | "'" | "`" | null = null;
        let closeBrace = -1;
        for (let i = openBrace; i < content.length; i += 1) {
          const ch = content[i];
          if (quote !== null) {
            if (ch === "\\") {
              i += 1;
              continue;
            }
            if (ch === quote) {
              quote = null;
            }
            continue;
          }
          if (ch === '"' || ch === "'" || ch === "`") {
            quote = ch;
            continue;
          }
          if (ch === "/" && content[i + 1] === "/") {
            const nl = content.indexOf("\n", i + 2);
            if (nl === -1) {
              break;
            }
            i = nl;
            continue;
          }
          if (ch === "/" && content[i + 1] === "*") {
            const endComment = content.indexOf("*/", i + 2);
            if (endComment === -1) {
              break;
            }
            i = endComment + 1;
            continue;
          }
          if (ch === "{") {
            depth += 1;
          } else if (ch === "}") {
            depth -= 1;
            if (depth === 0) {
              closeBrace = i;
              break;
            }
          }
        }
        if (closeBrace !== -1) {
          const body = content.slice(openBrace + 1, closeBrace);
          if (!body.includes("...")) {
            const parsed: Record<string, string> = {};
            const entryRe = /['"](--marrow-[a-z0-9-]+)['"]\s*:\s*['"]([^'"]+)['"]/g;
            let entryMatch: RegExpExecArray | null;
            while ((entryMatch = entryRe.exec(body)) !== null) {
              const key = entryMatch[1];
              const val = entryMatch[2];
              if (key && val) {
                parsed[key] = val;
              }
            }
            if (Object.keys(parsed).length > 0) {
              return parsed;
            }
          }
        }
      }
    }

    const mod = (await import(filePath)) as Record<string, unknown>;
    const exportedVal = mod[constName];
    if (exportedVal && typeof exportedVal === "object") {
      return { ...(exportedVal as Record<string, string>) };
    }
  }
  return null;
}

function listFilesRecursive(fs: NodeFs, dir: string): string[] {
  if (!fs.existsSync(dir)) {
    return [];
  }
  const out: string[] = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = `${dir}/${entry.name}`;
    if (entry.isDirectory()) {
      out.push(...listFilesRecursive(fs, full));
    } else if (entry.isFile()) {
      out.push(full);
    }
  }
  return out.sort();
}

describe("Slice 6A Design System, 7-Layer Cascade & Governance Parity", () => {
  it("enforces exact 1:1 parity on the 13 --marrow-* tokens (with light-dark()) and density across DESIGN.md, Go backend, DEFAULT_LIGHT_TOKENS, and tokens.css", async () => {
    const fs = await loadFs();
    const designMd = fs.readFileSync(
      resolveFromTests("../../docs/architecture/DESIGN.md"),
      "utf8",
    );
    const uiOverridesGo = fs.readFileSync(
      resolveFromTests("../../internal/schema/ui_overrides.go"),
      "utf8",
    );
    const overlayGo = fs.readFileSync(
      resolveFromTests("../../internal/api/overlay.go"),
      "utf8",
    );
    const tokensCss = fs.readFileSync(
      resolveFromTests("../src/styles/tokens.css"),
      "utf8",
    );
    const srcDir = resolveFromTests("../src");
    const srcFiles = listFilesRecursive(fs, srcDir);

    const designTokens = parseDesignMdTokens(designMd);
    const schemaLight = parseGoTokenMap(
      uiOverridesGo,
      "defaultLightThemeTokens",
    );
    const schemaDark = parseGoTokenMap(uiOverridesGo, "defaultDarkThemeTokens");
    const overlayLight = parseGoTokenMap(overlayGo, "defaultLightTokens");
    const overlayDark = parseGoTokenMap(overlayGo, "defaultDarkTokens");
    const tsDefaultLight = await loadTsTokenConstant(
      fs,
      srcFiles,
      "DEFAULT_LIGHT_TOKENS",
    );
    const tsDefaultDark = await loadTsTokenConstant(
      fs,
      srcFiles,
      "DEFAULT_DARK_TOKENS",
    );

    expect(Object.keys(designTokens.light)).toHaveLength(13);
    expect(Object.keys(designTokens.dark)).toHaveLength(13);

    expect(schemaLight).toEqual(designTokens.light);
    expect(schemaDark).toEqual(designTokens.dark);
    expect(overlayLight).toEqual(designTokens.light);
    expect(overlayDark).toEqual(designTokens.dark);
    expect(tsDefaultLight).not.toBeNull();
    expect(tsDefaultLight).toEqual(designTokens.light);
    if (tsDefaultDark !== null) {
      expect(tsDefaultDark).toEqual(designTokens.dark);
    }

    const cssTokens = parseTokensCssLightDark(tokensCss);
    expect(cssTokens.light).toEqual(designTokens.light);
    expect(cssTokens.dark).toEqual(designTokens.dark);

    // Zero 14th --marrow-* CSS custom property and light-dark() confined to tokens.css.
    const stylesDir = resolveFromTests("../src/styles");
    const cssFiles = listFilesRecursive(fs, stylesDir).filter((f) =>
      f.endsWith(".css"),
    );
    const canonicalNames = new Set(Object.keys(designTokens.light));
    for (const cssFile of cssFiles) {
      const content = fs.readFileSync(cssFile, "utf8");
      const matches = content.match(/--marrow-[a-zA-Z0-9_-]+/g) ?? [];
      for (const tokenName of matches) {
        expect(
          canonicalNames.has(tokenName),
          `Unexpected non-canonical token ${tokenName} in ${cssFile}`,
        ).toBe(true);
      }

      if (cssFile.endsWith("/tokens.css")) {
        expect(content.includes("light-dark(")).toBe(true);
      } else {
        expect(
          content.includes("light-dark("),
          `Forbidden light-dark() outside tokens.css in ${cssFile}`,
        ).toBe(false);
      }
    }

    // Density parity ("default" -> 32px, "compact" -> 26px; no "comfortable").
    expect(uiOverridesGo).toContain(
      't.Density != "compact" && t.Density != "default"',
    );
    expect(overlayGo).toContain('Density: "default"');
    expect(tokensCss).toContain('[data-density="default"]');
    expect(tokensCss).toContain("32px");
    expect(tokensCss).toContain('[data-density="compact"]');
    expect(tokensCss).toContain("26px");
    expect(tokensCss).not.toContain("comfortable");
  });

  it("enforces the canonical 7-layer cascade order in layers.css/main.tsx and zero unlayered top-level CSS across src/styles/*.css", async () => {
    const fs = await loadFs();
    const layersCss = fs.readFileSync(
      resolveFromTests("../src/styles/layers.css"),
      "utf8",
    );
    const mainTsx = fs.readFileSync(resolveFromTests("../src/main.tsx"), "utf8");

    const strippedLayers = stripCssComments(layersCss);
    expect(strippedLayers.errors).toEqual([]);
    expect(strippedLayers.stripped.replace(/\s+/g, " ").trim()).toBe(
      CANONICAL_LAYER_ORDER_STATEMENT,
    );

    const styleImports = Array.from(
      mainTsx.matchAll(/import\s+["'](\.\/styles\/[^"']+\.css)["']/g),
      (m) => m[1] ?? "",
    );
    const layersImportIdx = styleImports.indexOf("./styles/layers.css");
    const tokensImportIdx = styleImports.indexOf("./styles/tokens.css");
    expect(layersImportIdx).toBe(0);
    expect(tokensImportIdx).toBeGreaterThan(layersImportIdx);

    const stylesDir = resolveFromTests("../src/styles");
    const cssFiles = listFilesRecursive(fs, stylesDir).filter((f) =>
      f.endsWith(".css"),
    );
    expect(cssFiles.length).toBeGreaterThanOrEqual(2);

    for (const cssFile of cssFiles) {
      const baseName = cssFile.split(/[\\/]/).pop() ?? cssFile;
      expect(
        Object.prototype.hasOwnProperty.call(FILE_ALLOWED_LAYERS, baseName),
        `Unexpected stylesheet ${baseName} without canonical layer mapping`,
      ).toBe(true);
      const content = fs.readFileSync(cssFile, "utf8");
      expect(validateLayeredStylesheet(cssFile, content)).toEqual([]);
    }
  });

  it("rejects synthetic unlayered rules, top-level @media/@container, invalid @layer blocks, and @property outside tokens.css", () => {
    expect(
      validateLayeredStylesheet(
        "primitives.css",
        `/* .commented { color: red; } */
         ${CANONICAL_LAYER_ORDER_STATEMENT}
         @layer primitives {
           .btn::after { content: "} /* safe string */ ;"; }
         }`,
      ),
    ).toEqual([]);

    expect(
      validateLayeredStylesheet(
        "shell.css",
        ".unlayered { color: var(--marrow-fg-primary); }",
      ),
    ).toEqual(['shell.css: unlayered top-level CSS rule ".unlayered"']);

    expect(
      validateLayeredStylesheet(
        "tokens.css",
        ":root { --marrow-radius-sm: 3px; }",
      ),
    ).toEqual(['tokens.css: unlayered top-level CSS rule ":root"']);

    expect(
      validateLayeredStylesheet("tokens.css", "* { box-sizing: border-box; }"),
    ).toEqual(['tokens.css: unlayered top-level CSS rule "*"']);

    expect(
      validateLayeredStylesheet(
        "views.css",
        "@media (max-width: 768px) { .pane { display: none; } }",
      ),
    ).toEqual([
      'views.css: unlayered top-level CSS rule "@media (max-width: 768px)"',
    ]);

    expect(
      validateLayeredStylesheet(
        "views.css",
        "@container (max-width: 640px) { .pane { display: none; } }",
      ),
    ).toEqual([
      'views.css: unlayered top-level CSS rule "@container (max-width: 640px)"',
    ]);

    expect(
      validateLayeredStylesheet(
        "shell.css",
        '@property --ui-nav-w { syntax: "<length>"; inherits: true; initial-value: 240px; }',
      ),
    ).toEqual([
      'shell.css: top-level @property "@property --ui-nav-w" is only permitted in tokens.css',
    ]);

    expect(
      validateLayeredStylesheet(
        "tokens.css",
        '@property --ui-nav-w { syntax: "<length>"; color: red; }',
      ),
    ).toEqual([
      'tokens.css: disallowed descriptor "color" in "@property --ui-nav-w"',
    ]);

    expect(
      validateLayeredStylesheet(
        "primitives.css",
        "@layer unknown { .btn { display: inline-flex; } }",
      ),
    ).toEqual(['primitives.css: unknown @layer "unknown"']);

    expect(
      validateLayeredStylesheet(
        "primitives.css",
        "@layer shell { .btn { display: inline-flex; } }",
      ),
    ).toEqual([
      'primitives.css: @layer "shell" is not permitted in primitives.css',
    ]);
  });

  it("enforces GOV-08 exact pinned package.json versions across the 11 approved packages", async () => {
    const fs = await loadFs();
    const pkgRaw = fs.readFileSync(resolveFromTests("../package.json"), "utf8");
    const pkg = JSON.parse(pkgRaw) as {
      dependencies?: Record<string, string>;
      devDependencies?: Record<string, string>;
    };

    const deps = pkg.dependencies ?? {};
    const devDeps = pkg.devDependencies ?? {};

    expect(Object.keys(deps).sort()).toEqual(["react", "react-dom"]);
    expect(Object.keys(devDeps).sort()).toEqual([
      "@types/react",
      "@types/react-dom",
      "@vitejs/plugin-react",
      "axe-core",
      "jsdom",
      "stylelint",
      "typescript",
      "vite",
      "vitest",
    ]);

    const exactSemverRe = /^\d+\.\d+\.\d+$/;
    for (const [name, version] of [
      ...Object.entries(deps),
      ...Object.entries(devDeps),
    ]) {
      expect(
        /[~^*><=| ]/.test(version),
        `Range operator forbidden in ${name}: ${version}`,
      ).toBe(false);
      expect(
        exactSemverRe.test(version),
        `Expected exact x.y.z version for ${name}, got ${version}`,
      ).toBe(true);
    }
  });

  it("enforces zero inline style props, zero storage/XSS sinks, pure primitives boundary, and zero GOV-11 banned terms", async () => {
    const fs = await loadFs();
    const srcDir = resolveFromTests("../src");
    const primitivesDir = resolveFromTests("../src/primitives");

    const srcFiles = listFilesRecursive(fs, srcDir).filter(
      (f) => f.endsWith(".ts") || f.endsWith(".tsx") || f.endsWith(".css"),
    );
    expect(srcFiles.length).toBeGreaterThanOrEqual(13);

    const bannedParts = [
      "man" + "ager",
      "orchestr" + "ator",
      "sub" + "strate",
      "fab" + "ric",
      "fac" + "ade",
      "bro" + "ker",
      "coordin" + "ator",
      "holis" + "tic",
      "polymor" + "phic",
      "seam" + "less",
      "synergis" + "tic",
    ];
    const bannedGov11Re = new RegExp(`(${bannedParts.join("|")})`, "i");
    const inlineJsxStyleRe = /\bstyle\s*=\s*[{'"`]/;
    const globallyForbiddenBrowserApis = [
      "dangerouslySetInnerHTML",
      "localStorage",
      "sessionStorage",
      "document.cookie",
    ];
    const indexedDbJailRelPath = "shell/layoutPersistence.ts";

    for (const filePath of srcFiles) {
      const content = fs.readFileSync(filePath, "utf8");
      const relFromSrc = filePath
        .slice(srcDir.length + 1)
        .replace(/\\/g, "/");

      if (filePath.endsWith(".ts") || filePath.endsWith(".tsx")) {
        expect(
          inlineJsxStyleRe.test(content),
          `Forbidden inline style= prop in ${filePath}`,
        ).toBe(false);

        for (const sink of globallyForbiddenBrowserApis) {
          expect(
            content.includes(sink),
            `Forbidden API ${sink} in ${filePath}`,
          ).toBe(false);
        }

        if (relFromSrc !== indexedDbJailRelPath) {
          expect(
            content.includes("indexedDB"),
            `Forbidden API indexedDB outside ${indexedDbJailRelPath} in ${filePath}`,
          ).toBe(false);
        }
      }

      const gov11Match = bannedGov11Re.exec(content);
      expect(
        gov11Match,
        `GOV-11 banned term "${gov11Match?.[0] ?? ""}" found in ${filePath}`,
      ).toBeNull();
    }

    const layoutPersistencePath = resolveFromTests(
      "../src/shell/layoutPersistence.ts",
    );
    expect(fs.existsSync(layoutPersistencePath)).toBe(true);
    const layoutSource = fs.readFileSync(layoutPersistencePath, "utf8");
    expect(layoutSource.includes("indexedDB")).toBe(true);
    expect(
      /\bimport\b[\s\S]*?(?:client|secretMask|\/api)\b/.test(layoutSource),
      "layoutPersistence.ts must never import client or secretMask modules",
    ).toBe(false);

    const recordBlockMatch =
      /export\s+interface\s+WorkbenchLayoutRecord\s*\{([\s\S]*?)\}/.exec(
        layoutSource,
      );
    expect(recordBlockMatch?.[1]).toBeDefined();
    const recordFields = (recordBlockMatch?.[1] ?? "")
      .split(";")
      .map((line) => line.trim())
      .filter((line) => line.length > 0);
    expect(recordFields).toHaveLength(8);
    for (const fieldLine of recordFields) {
      const colonIdx = fieldLine.indexOf(":");
      expect(colonIdx).toBeGreaterThan(0);
      const typeExpr = fieldLine.slice(colonIdx + 1).trim();
      expect(["1", "number", "boolean"]).toContain(typeExpr);
    }

    const layoutMod = await import("../src/shell/layoutPersistence");
    const sanitizedProbe = layoutMod.sanitizeWorkbenchLayout({
      version: 99,
      navWidthPx: 9999,
      inspectorWidthPx: 9999,
      drawerHeightPx: -200,
      navCollapsed: "invalid",
      inspectorCollapsed: true,
      drawerCollapsed: false,
      inspectorExpanded: 1,
      token: "v4.public.leaked",
      secret: "vault://kv/prod/key",
    });
    expect(sanitizedProbe.version).toBe(1);
    for (const [key, value] of Object.entries(sanitizedProbe)) {
      if (key === "version") {
        expect(value).toBe(1);
      } else if (typeof value === "number") {
        expect(Number.isInteger(value)).toBe(true);
        expect(value).toBeGreaterThanOrEqual(0);
        expect(value).toBeLessThanOrEqual(640);
      } else {
        expect(typeof value).toBe("boolean");
      }
    }

    const selfSource = fs.readFileSync(
      resolveFromTests("./designParity.test.ts"),
      "utf8",
    );
    expect(bannedGov11Re.exec(selfSource)).toBeNull();

    const primitiveFiles = listFilesRecursive(fs, primitivesDir).filter(
      (f) => f.endsWith(".ts") || f.endsWith(".tsx"),
    );
    expect(primitiveFiles).toHaveLength(11);

    const forbiddenPrimitiveImportRe = /from\s+["'][^"']*(?:\/api|\/shell)\b/;
    for (const primFile of primitiveFiles) {
      const content = fs.readFileSync(primFile, "utf8");
      expect(
        forbiddenPrimitiveImportRe.test(content),
        `Forbidden api/shell import in primitive ${primFile}`,
      ).toBe(false);
    }
  });
});
