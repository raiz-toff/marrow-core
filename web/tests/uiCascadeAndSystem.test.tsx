import axe from "axe-core";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";
import { clearBearerToken } from "../src/api/client";
import {
  DEFAULT_NAMESPACE_ID,
  type BranchRecord,
  type UIBootstrapPayload,
} from "../src/api/types";
import { TokenSyncService } from "../src/extensions/tokenSync";
import { createPreferencesCache } from "../src/shell/layoutPersistence";
import {
  formatWorkbenchUrl,
  parseWorkbenchUrl,
} from "../src/shell/urlRouteCodec";
import { SystemControlView } from "../src/views/SystemControlView";

interface NodeFs {
  readFileSync(filePath: string, encoding: "utf8"): string;
}

const NODE_FS_MODULE = "node:fs";

function resolveFromTests(relativePath: string): string {
  return decodeURIComponent(new URL(relativePath, import.meta.url).pathname);
}

async function flushAsync(): Promise<void> {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

function setSelectValue(el: HTMLSelectElement, value: string): void {
  const setter = Object.getOwnPropertyDescriptor(
    HTMLSelectElement.prototype,
    "value",
  )?.set;
  setter?.call(el, value);
  el.dispatchEvent(new Event("change", { bubbles: true }));
}

const MAIN_BRANCH: BranchRecord = {
  branch_id: 0,
  name: "main",
  parent_branch_id: null,
  base_snapshot_seq: 0,
  head_snapshot_seq: 3,
  last_snapshot_seq: 3,
  last_intended_seq: 3,
  last_observed_seq: 3,
  pinned_schema_bundle_id: "bundle-v1",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "0@3",
};

const SAMPLE_BOOTSTRAP: UIBootstrapPayload = {
  layers: ["workspace"],
  theme: { color_scheme: "light", density: "default", locked: false },
  views: {},
  packs: [{ id: "net.core", version: "1.2.0", source: "workspace" }],
  plugins: [
    {
      id: "org.badge-alpha",
      version: "1.0.0",
      sdk_protocol_range: "^1.0",
      tier: "declarative_worker",
      profile: "worker",
      source: "workspace",
      base_url: "/ext/a/",
      entry_url: "/ext/a/worker.js",
      index: "worker.js",
      bundle_digest: "sha256:aaa",
      slots: [{ slot_id: "entity.badge", target_kinds: ["net.core.Device"] }],
      clipboard_write: false,
      connect_allowlist: [],
    },
    {
      id: "org.badge-beta",
      version: "1.0.0",
      sdk_protocol_range: "^1.0",
      tier: "declarative_worker",
      profile: "worker",
      source: "workspace",
      base_url: "/ext/b/",
      entry_url: "/ext/b/worker.js",
      index: "worker.js",
      bundle_digest: "sha256:bbb",
      slots: [{ slot_id: "entity.badge", target_kinds: ["net.core.Device"] }],
      clipboard_write: false,
      connect_allowlist: [],
    },
  ],
  disabled: [
    {
      kind: "theme_pack",
      id: "org.bad-contrast",
      version: "0.1.0",
      source: "workspace",
      reason: "THEME_PACK_INVALID",
    },
  ],
  themes: [
    {
      id: "org.zinc-dark",
      version: "1.0.0",
      name: "zinc-dark",
      color_scheme: "dark",
      density: "compact",
      source: "workspace",
      tokens: {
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
      },
    },
  ],
  locked_views: {
    theme: false,
    kinds: { "net.core.Device": true },
  },
};

let container: HTMLDivElement | null = null;
let root: Root | null = null;

beforeAll(async () => {
  (
    globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;

  HTMLCanvasElement.prototype.getContext = (() => ({
    fillStyle: "",
    font: "",
    clearRect: () => undefined,
    fillRect: () => undefined,
    fillText: () => undefined,
    measureText: (txt: string) => ({ width: txt.length * 8 }),
    getImageData: (_x: number, _y: number, w: number, h: number) => ({
      data: new Uint8ClampedArray(w * h * 4),
      width: w,
      height: h,
    }),
  })) as unknown as typeof HTMLCanvasElement.prototype.getContext;

  const fs = (await import(NODE_FS_MODULE)) as unknown as NodeFs;
  const tokensCss = fs.readFileSync(
    resolveFromTests("../src/styles/tokens.css"),
    "utf8",
  );
  const primitivesCss = fs.readFileSync(
    resolveFromTests("../src/styles/primitives.css"),
    "utf8",
  );
  const shellCss = fs.readFileSync(
    resolveFromTests("../src/styles/shell.css"),
    "utf8",
  );
  const viewsCss = fs.readFileSync(
    resolveFromTests("../src/styles/views.css"),
    "utf8",
  );
  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-s4c-test-styles", "true");
  styleEl.textContent = `${tokensCss}\n${primitivesCss}\n${shellCss}\n${viewsCss}`;
  document.head.appendChild(styleEl);
});

beforeEach(() => {
  clearBearerToken();
  container = document.createElement("div");
  document.body.appendChild(container);
  root = createRoot(container);
});

afterEach(() => {
  act(() => {
    root?.unmount();
  });
  root = null;
  container?.remove();
  container = null;
  document.documentElement.removeAttribute("data-theme");
  vi.restoreAllMocks();
});

async function runAxeAudit(theme: "light" | "dark"): Promise<void> {
  document.documentElement.setAttribute("data-theme", theme);
  const results = await axe.run(document.body, {
    rules: {
      "color-contrast": { enabled: false },
      region: { enabled: false },
    },
  });
  expect(
    results.violations,
    `axe-core violations in ${theme} theme: ${JSON.stringify(results.violations.map((v) => v.id))}`,
  ).toEqual([]);
}

describe("urlRouteCodec /@{branch}/system and preferences cache", () => {
  it("parses and formats /@{branch}/system routes cleanly", () => {
    const parsed = parseWorkbenchUrl("/@feat-ui/system", "");
    expect(parsed.isRootDefault).toBe(false);
    expect(parsed.branchRef).toBe("feat-ui");
    expect(parsed.domain).toBe("system");
    expect(formatWorkbenchUrl(parsed)).toBe("/@feat-ui/system");
  });

  it("caches valid preferences and drops oversized >16 KiB payloads", async () => {
    const cache = createPreferencesCache(null);
    await cache.save({
      theme_id: "org.zinc-dark",
      color_scheme: "dark",
      density: "compact",
      slot_winners: { "entity.badge::net.core.Device": "org.badge-beta" },
    });
    expect(await cache.load()).toEqual({
      theme_id: "org.zinc-dark",
      color_scheme: "dark",
      density: "compact",
      slot_winners: { "entity.badge::net.core.Device": "org.badge-beta" },
    });

    await cache.save({
      view_overrides: { big: { blob: "x".repeat(17000) } },
    });
    expect(await cache.load()).toEqual({});
  });
});

describe("SystemControlView and TokenSyncService live theme push", () => {
  it("renders packs, plugins, disabled reasons, slot tie-breakers, locked kinds, and passes axe-core", async () => {
    const onUpdatePreferences = vi.fn();
    const onOpenAcl = vi.fn();
    await act(async () => {
      root?.render(
        <SystemControlView
          branch={MAIN_BRANCH}
          bootstrap={SAMPLE_BOOTSTRAP}
          preferences={{}}
          activeNamespaceId={DEFAULT_NAMESPACE_ID}
          onUpdatePreferences={onUpdatePreferences}
          onOpenAclDrawer={onOpenAcl}
          onBack={() => undefined}
          onError={() => undefined}
        />,
      );
    });

    const text = document.body.textContent ?? "";
    expect(text).toContain("net.core@1.2.0");
    expect(text).toContain("org.badge-alpha@1.0.0");
    expect(text).toContain("org.badge-beta@1.0.0");
    expect(text).toContain("THEME_PACK_INVALID");
    expect(text).toContain("net.core.Device");
    expect(text).toContain("1 ties");

    await runAxeAudit("light");
    await runAxeAudit("dark");

    const selects = Array.from(document.querySelectorAll("select"));
    await act(async () => {
      setSelectValue(selects[0]!, "org.zinc-dark");
    });
    expect(onUpdatePreferences).toHaveBeenCalledWith({
      theme_id: "org.zinc-dark",
      color_scheme: "dark",
      density: "compact",
    });

    await act(async () => {
      setSelectValue(selects[3]!, "org.badge-beta");
    });
    expect(onUpdatePreferences).toHaveBeenCalledWith({
      slot_winners: { "entity.badge::net.core.Device": "org.badge-beta" },
    });

    const aclBtn = Array.from(document.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Effective ACL"),
    )!;
    await act(async () => {
      aclBtn.click();
    });
    expect(onOpenAcl).toHaveBeenCalledTimes(1);
  });

  it("disables appearance pickers when theme is locked by policy", async () => {
    const lockedBoot: UIBootstrapPayload = {
      ...SAMPLE_BOOTSTRAP,
      locked_views: { theme: true, kinds: {} },
    };
    await act(async () => {
      root?.render(
        <SystemControlView
          branch={MAIN_BRANCH}
          bootstrap={lockedBoot}
          preferences={{}}
          activeNamespaceId={DEFAULT_NAMESPACE_ID}
          onUpdatePreferences={() => undefined}
          onOpenAclDrawer={() => undefined}
          onBack={() => undefined}
          onError={() => undefined}
        />,
      );
    });

    expect(document.body.textContent).toContain("policy (locked)");
    const selects = Array.from(document.querySelectorAll("select")).slice(0, 3);
    for (const sel of selects) {
      expect(sel.disabled).toBe(true);
    }
  });

  it("exports preferences as views.yaml and broadcasts live theme tokens via TokenSyncService", async () => {
    const seenUrls: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      seenUrls.push(url);
      if (url === "/v1/schema-upgrades") {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response("kinds:\n  net.core.Device:\n    list_columns: [name]\n", {
        status: 200,
        headers: { "Content-Type": "application/yaml; charset=utf-8" },
      });
    });

    await act(async () => {
      root?.render(
        <SystemControlView
          branch={MAIN_BRANCH}
          bootstrap={SAMPLE_BOOTSTRAP}
          preferences={{}}
          activeNamespaceId={DEFAULT_NAMESPACE_ID}
          onUpdatePreferences={() => undefined}
          onOpenAclDrawer={() => undefined}
          onBack={() => undefined}
          onError={() => undefined}
        />,
      );
    });

    const exportBtn = Array.from(document.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Export as views.yaml"),
    )!;
    await act(async () => {
      exportBtn.click();
    });
    await flushAsync();

    expect(seenUrls).toContain("/v1/me/preferences/export?target=views");
    expect(document.body.textContent).toContain("views.yaml");
    expect(document.body.textContent).toContain("list_columns: [name]");

    const sync = new TokenSyncService();
    const received: Array<string> = [];
    sync.subscribe((snap) => received.push(snap.color_scheme));
    sync.applyAndBroadcast(SAMPLE_BOOTSTRAP.themes![0]);
    expect(received).toContain("dark");
  });
});
