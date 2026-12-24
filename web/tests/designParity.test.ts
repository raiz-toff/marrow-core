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

const NODE_FS_MODULE = "node:fs";

async function loadFs(): Promise<NodeFs> {
  return (await import(NODE_FS_MODULE)) as unknown as NodeFs;
}

function resolveFromTests(relativePath: string): string {
  return decodeURIComponent(new URL(relativePath, import.meta.url).pathname);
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

function parseGoTokenMap(goSource: string, varName: string): Record<string, string> {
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

function parseCssRuleBlock(css: string, selectorMarker: string): Record<string, string> {
  const idx = css.indexOf(selectorMarker);
  if (idx === -1) {
    throw new Error(`Missing CSS selector ${selectorMarker}`);
  }
  const openBrace = css.indexOf("{", idx);
  const closeBrace = css.indexOf("}", openBrace);
  if (openBrace === -1 || closeBrace === -1) {
    throw new Error(`Malformed CSS block for ${selectorMarker}`);
  }
  const body = css.slice(openBrace + 1, closeBrace);
  const tokens: Record<string, string> = {};
  const declRe = /(--marrow-[a-z0-9-]+)\s*:\s*([^;]+);/g;
  let match: RegExpExecArray | null;
  while ((match = declRe.exec(body)) !== null) {
    const key = match[1];
    const val = match[2];
    if (key && val) {
      tokens[key] = val.trim();
    }
  }
  return tokens;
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

describe("Slice 5A Design System & Governance Parity", () => {
  it("enforces exact 1:1 parity on the 13 --marrow-* tokens and density across DESIGN.md, Go backend, and tokens.css", async () => {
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

    const designTokens = parseDesignMdTokens(designMd);
    const schemaLight = parseGoTokenMap(uiOverridesGo, "defaultLightThemeTokens");
    const schemaDark = parseGoTokenMap(uiOverridesGo, "defaultDarkThemeTokens");
    const overlayLight = parseGoTokenMap(overlayGo, "defaultLightTokens");
    const overlayDark = parseGoTokenMap(overlayGo, "defaultDarkTokens");

    expect(Object.keys(designTokens.light)).toHaveLength(13);
    expect(Object.keys(designTokens.dark)).toHaveLength(13);

    expect(schemaLight).toEqual(designTokens.light);
    expect(schemaDark).toEqual(designTokens.dark);
    expect(overlayLight).toEqual(designTokens.light);
    expect(overlayDark).toEqual(designTokens.dark);

    const cssLight = parseCssRuleBlock(tokensCss, ':root[data-theme="light"]');
    const cssDark = parseCssRuleBlock(tokensCss, ':root[data-theme="dark"]');
    const cssMediaDark = parseCssRuleBlock(tokensCss, ":root:not([data-theme])");

    expect(cssLight).toEqual(designTokens.light);
    expect(cssDark).toEqual(designTokens.dark);
    expect(cssMediaDark).toEqual(designTokens.dark);

    // Zero 14th --marrow-* CSS custom property across all stylesheets.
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
    }

    // Density parity ("default" -> 32px, "compact" -> 26px; no "comfortable").
    expect(uiOverridesGo).toContain('t.Density != "compact" && t.Density != "default"');
    expect(overlayGo).toContain('Density: "default"');
    expect(tokensCss).toContain('[data-density="default"]');
    expect(tokensCss).toContain("32px");
    expect(tokensCss).toContain('[data-density="compact"]');
    expect(tokensCss).toContain("26px");
    expect(tokensCss).not.toContain("comfortable");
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
    const forbiddenBrowserApis = [
      "dangerouslySetInnerHTML",
      "localStorage",
      "sessionStorage",
      "indexedDB",
      "document.cookie",
    ];

    for (const filePath of srcFiles) {
      const content = fs.readFileSync(filePath, "utf8");

      if (filePath.endsWith(".ts") || filePath.endsWith(".tsx")) {
        expect(
          inlineJsxStyleRe.test(content),
          `Forbidden inline style= prop in ${filePath}`,
        ).toBe(false);

        for (const sink of forbiddenBrowserApis) {
          expect(
            content.includes(sink),
            `Forbidden API ${sink} in ${filePath}`,
          ).toBe(false);
        }
      }

      const gov11Match = bannedGov11Re.exec(content);
      expect(
        gov11Match,
        `GOV-11 banned term "${gov11Match?.[0] ?? ""}" found in ${filePath}`,
      ).toBeNull();
    }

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
