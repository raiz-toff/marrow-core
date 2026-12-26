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
import { AuthGate } from "../src/shell/AuthGate";
import { SystemControlView } from "../src/views/SystemControlView";

interface NodeFs {
  readFileSync(filePath: string, encoding: "utf8"): string;
}

const NODE_FS_MODULE = "node:fs";

function resolveFromTests(relativePath: string): string {
  return decodeURIComponent(new URL(relativePath, import.meta.url).pathname);
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

async function flushAsync(): Promise<void> {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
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

const EMPTY_BOOTSTRAP: UIBootstrapPayload = {
  layers: ["workspace"],
  theme: { color_scheme: "light", density: "default" },
  views: {},
  packs: [],
  plugins: [],
  disabled: [],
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
  styleEl.setAttribute("data-marrow-s6c-test-styles", "true");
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

describe("Slice S6-C OIDC SSO button and Schema Upgrades table", () => {
  it("shows Sign in with SSO (OIDC) button only when oidc is enabled, invokes callback, and passes axe-core", async () => {
    window.history.replaceState(null, "", "/");
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        mode: "local",
        policy_profile: "enterprise",
        adapters: ["cli-login", "oidc", "passkey"],
        session_ttl_seconds: 3600,
        idle_timeout_seconds: 1800,
      }),
    );

    const onStartOidc = vi.fn();
    await act(async () => {
      root?.render(
        <AuthGate
          onAuthenticated={() => undefined}
          onStartOidcLogin={onStartOidc}
        />,
      );
    });
    await flushAsync();

    expect(document.body.textContent).toContain("Sign in with SSO (OIDC)");
    expect(document.body.textContent).toContain("Sign in with Passkey");
    expect(document.body.textContent).not.toContain("Sign in with Password");

    await runAxeAudit("light");
    await runAxeAudit("dark");

    const ssoBtn = Array.from(document.querySelectorAll("button")).find((b) =>
      b.textContent?.includes("Sign in with SSO (OIDC)"),
    )!;
    await act(async () => {
      ssoBtn.click();
    });
    expect(onStartOidc).toHaveBeenCalledTimes(1);
  });

  it("reads and scrubs ?auth_error=<code> from URL search with sanitized STE100 banner", async () => {
    window.history.replaceState(null, "", "/?auth_error=oidc_invalid_state&keep=1");
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        mode: "local",
        policy_profile: "enterprise",
        adapters: ["cli-login", "oidc"],
        session_ttl_seconds: 3600,
        idle_timeout_seconds: 1800,
      }),
    );

    await act(async () => {
      root?.render(<AuthGate onAuthenticated={() => undefined} />);
    });
    await flushAsync();

    expect(window.location.search).toBe("?keep=1");
    expect(document.body.textContent).toContain("OIDC_INVALID_STATE");
    expect(document.body.textContent).toContain("Single sign-on failed");
    await runAxeAudit("light");
    await runAxeAudit("dark");
    window.history.replaceState(null, "", "/");
  });

  it("hides Sign in with SSO (OIDC) button when oidc adapter is absent", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        mode: "local",
        policy_profile: "standard",
        adapters: ["cli-login"],
        session_ttl_seconds: 3600,
        idle_timeout_seconds: 1800,
      }),
    );

    await act(async () => {
      root?.render(<AuthGate onAuthenticated={() => undefined} />);
    });
    await flushAsync();

    expect(document.body.textContent).not.toContain("Sign in with SSO (OIDC)");
  });

  it("renders empty Schema Upgrades state when /v1/schema-upgrades returns 404 or empty", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ code: "NOT_FOUND" }, 404),
    );

    await act(async () => {
      root?.render(
        <SystemControlView
          branch={MAIN_BRANCH}
          bootstrap={EMPTY_BOOTSTRAP}
          preferences={{}}
          activeNamespaceId={DEFAULT_NAMESPACE_ID}
          onUpdatePreferences={() => undefined}
          onOpenAclDrawer={() => undefined}
          onBack={() => undefined}
          onError={() => undefined}
        />,
      );
    });
    await flushAsync();

    expect(document.body.textContent).toContain("No schema upgrades exist.");
  });

  it("renders populated Schema Upgrades table with inline violation rows and passes axe-core", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        items: [
          {
            upgrade_id: "upg_01940b12",
            from_bundle_id: "bundle-v1",
            to_bundle_id: "bundle-v2",
            status: "blocked",
            pending_violations_count: 1,
            violations: [
              {
                violation_id: "vio_01",
                entity_id: "ent-rtr-01",
                field_or_relation: "mtu",
                error_code: "DOMAIN_RANGE_VIOLATION",
              },
            ],
          },
        ],
      }),
    );

    await act(async () => {
      root?.render(
        <SystemControlView
          branch={MAIN_BRANCH}
          bootstrap={EMPTY_BOOTSTRAP}
          preferences={{}}
          activeNamespaceId={DEFAULT_NAMESPACE_ID}
          onUpdatePreferences={() => undefined}
          onOpenAclDrawer={() => undefined}
          onBack={() => undefined}
          onError={() => undefined}
        />,
      );
    });
    await flushAsync();

    const text = document.body.textContent ?? "";
    expect(text).toContain("upg_01940b12");
    expect(text).toContain("bundle-v1 -> bundle-v2");
    expect(text).toContain("blocked");
    expect(text).toContain("ent-rtr-01");
    expect(text).toContain("mtu");
    expect(text).toContain("DOMAIN_RANGE_VIOLATION");

    await runAxeAudit("light");
    await runAxeAudit("dark");
  });
});
