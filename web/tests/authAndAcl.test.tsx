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
import { clearBearerToken, hasActiveSession } from "../src/api/client";
import { AuthGate } from "../src/shell/AuthGate";
import { EffectiveAclDrawer } from "../src/views/EffectiveAclDrawer";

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

function setInputValue(input: HTMLInputElement, value: string): void {
  const setter = Object.getOwnPropertyDescriptor(
    HTMLInputElement.prototype,
    "value",
  )?.set;
  setter?.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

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
  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-auth-test-styles", "true");
  styleEl.textContent = `${tokensCss}\n${primitivesCss}\n${shellCss}`;
  document.head.appendChild(styleEl);
});

beforeEach(() => {
  clearBearerToken();
  window.history.replaceState(null, "", "/");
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
  clearBearerToken();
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

describe("AuthGate adaptive authentication UI", () => {
  it("auto-exchanges #login=<ticket> fragment, clears URL hash, and sends credentials same-origin", async () => {
    window.history.replaceState(null, "", "/#login=tkt_secret_123");
    const calls: Array<{ url: string; credentials?: RequestCredentials; body?: string }> = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      calls.push({
        url: String(input),
        credentials: init?.credentials,
        body: typeof init?.body === "string" ? init.body : undefined,
      });
      if (String(input) === "/v1/auth/login") {
        return jsonResponse({
          principal_id: "usr_alice",
          principal_type: "human",
          expires_at: "2026-12-26T00:00:00Z",
          token: "v4.public.session",
        });
      }
      return jsonResponse({}, 404);
    });

    const onAuthenticated = vi.fn();
    await act(async () => {
      root?.render(<AuthGate onAuthenticated={onAuthenticated} />);
    });
    await flushAsync();

    expect(window.location.hash).toBe("");
    expect(calls[0]?.url).toBe("/v1/auth/login");
    expect(calls[0]?.credentials).toBe("same-origin");
    expect(calls[0]?.body).toContain("tkt_secret_123");
    expect(hasActiveSession()).toBe(true);
    expect(onAuthenticated).toHaveBeenCalledTimes(1);
  });

  it("hides username/password form when userpass is disabled or profile is enterprise", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        mode: "local",
        policy_profile: "enterprise",
        adapters: ["cli-login", "passkey", "userpass"],
        session_ttl_seconds: 3600,
        idle_timeout_seconds: 1800,
      }),
    );

    await act(async () => {
      root?.render(<AuthGate onAuthenticated={() => undefined} />);
    });
    await flushAsync();

    const text = document.body.textContent ?? "";
    expect(text).toContain("enterprise");
    expect(text).toContain("Sign in with Passkey");
    expect(text).toContain("Passkeys require HTTPS or localhost");
    expect(text).not.toContain("Sign in with Password");
    expect(document.querySelector('input[autocomplete="current-password"]')).toBeNull();
    expect(text).toContain("Bearer Token Fallback");
  });

  it("shows username/password form only when userpass is enabled in standard profile", async () => {
    let loginBody = "";
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      if (String(input) === "/v1/auth/methods") {
        return jsonResponse({
          mode: "local",
          policy_profile: "standard",
          adapters: ["cli-login", "userpass"],
          session_ttl_seconds: 3600,
          idle_timeout_seconds: 1800,
        });
      }
      if (String(input) === "/v1/auth/login") {
        loginBody = typeof init?.body === "string" ? init.body : "";
        return jsonResponse({
          principal_id: "usr_bob",
          principal_type: "human",
          expires_at: "2026-12-26T00:00:00Z",
          token: "v4.public.bob",
        });
      }
      return jsonResponse({}, 404);
    });

    const onAuthenticated = vi.fn();
    await act(async () => {
      root?.render(<AuthGate onAuthenticated={onAuthenticated} />);
    });
    await flushAsync();

    const userInput = document.querySelector(
      'input[autocomplete="username"]',
    ) as HTMLInputElement;
    const passInput = document.querySelector(
      'input[autocomplete="current-password"]',
    ) as HTMLInputElement;
    expect(userInput).not.toBeNull();
    expect(passInput).not.toBeNull();

    await act(async () => {
      setInputValue(userInput, "bob");
      setInputValue(passInput, "hunter2-secret");
      const form = passInput.closest("form")!;
      form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    });
    await flushAsync();

    expect(loginBody).toContain('"adapter":"userpass"');
    expect(loginBody).toContain('"username":"bob"');
    expect(onAuthenticated).toHaveBeenCalledTimes(1);
  });

  it("falls back to Bearer token paste when /v1/auth/methods returns 404", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ code: "NOT_FOUND", message: "missing" }, 404),
    );

    const onAuthenticated = vi.fn();
    await act(async () => {
      root?.render(<AuthGate onAuthenticated={onAuthenticated} />);
    });
    await flushAsync();

    expect(document.body.textContent).toContain("Authenticate Session");
    expect(document.querySelector("details.marrow-auth-disclosure")).toBeNull();

    const tokenInput = document.querySelector(
      'input[type="password"]',
    ) as HTMLInputElement;
    await act(async () => {
      setInputValue(tokenInput, "v4.public.fallback_token");
      tokenInput
        .closest("form")!
        .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    });
    expect(onAuthenticated).toHaveBeenCalledTimes(1);
  });

  it("passes axe-core checks in light and dark themes", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        mode: "local",
        policy_profile: "standard",
        adapters: ["cli-login", "passkey", "userpass"],
        session_ttl_seconds: 3600,
        idle_timeout_seconds: 1800,
      }),
    );

    await act(async () => {
      root?.render(<AuthGate onAuthenticated={() => undefined} />);
    });
    await flushAsync();

    await runAxeAudit("light");
    await runAxeAudit("dark");
  });
});

describe("EffectiveAclDrawer", () => {
  it("renders identity, delegated actor, scopes, and hides revoke when can_revoke is false", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        principal_id: "usr_alice",
        actor_id: "agt_01940b12",
        principal_type: "human",
        policy_profile: "enterprise",
        roles: ["operator"],
        allowed_namespaces: ["prod-nyc"],
        allowed_branches: ["main", "chg-*"],
        allowed_planes: ["intended"],
        allowed_operations: ["read_snapshot", "write_intended"],
        approval_policies: {
          require_4eyes: true,
          enforce_on_admins: false,
          namespaces: {
            "prod-nyc": { require_4eyes: true, enforce_on_admins: true },
          },
        },
        can_revoke: false,
        expires_at: "2026-12-26T00:00:00Z",
      }),
    );

    await act(async () => {
      root?.render(<EffectiveAclDrawer open onClose={() => undefined} />);
    });
    await flushAsync();

    const text = document.body.textContent ?? "";
    expect(text).toContain("usr_alice");
    expect(text).toContain("agt_01940b12");
    expect(text).toContain("prod-nyc");
    expect(text).toContain("4-Eyes (incl. admins)");
    expect(text).not.toContain("Emergency Principal Revoke");
  });

  it("supports confirmed Emergency Principal Revoke flow and passes axe-core in light and dark themes", async () => {
    let revokeBody = "";
    let revokeCreds: RequestCredentials | undefined;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      if (String(input) === "/v1/auth/effective-acl") {
        return jsonResponse({
          principal_id: "usr_admin",
          principal_type: "human",
          policy_profile: "enterprise",
          roles: ["admin"],
          allowed_namespaces: ["*"],
          allowed_branches: ["*"],
          allowed_planes: ["intended", "observed"],
          allowed_operations: ["*"],
          approval_policies: {
            require_4eyes: true,
            enforce_on_admins: false,
            namespaces: {},
          },
          can_revoke: true,
          expires_at: "2026-12-26T00:00:00Z",
        });
      }
      if (String(input) === "/v1/auth/revoke") {
        revokeBody = typeof init?.body === "string" ? init.body : "";
        revokeCreds = init?.credentials;
        return jsonResponse({
          status: "revoked",
          principal_id: "rcn_rogue",
          min_issued_at: "2026-12-25T22:00:00Z",
        });
      }
      return jsonResponse({}, 404);
    });

    const onRevoked = vi.fn();
    await act(async () => {
      root?.render(
        <EffectiveAclDrawer
          open
          onClose={() => undefined}
          onPrincipalRevoked={onRevoked}
        />,
      );
    });
    await flushAsync();

    await runAxeAudit("light");
    await runAxeAudit("dark");

    const inputs = Array.from(document.querySelectorAll("input"));
    await act(async () => {
      setInputValue(inputs[0]!, "rcn_rogue");
      setInputValue(inputs[1]!, "compromised key");
      inputs[0]!
        .closest("form")!
        .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    });
    expect(document.body.textContent).toContain("Confirm revocation for rcn_rogue");

    const confirmBtn = Array.from(document.querySelectorAll("button")).find(
      (btn) => btn.textContent?.includes("Confirm Revoke"),
    )!;
    await act(async () => {
      confirmBtn.click();
    });
    await flushAsync();

    expect(revokeCreds).toBe("same-origin");
    expect(revokeBody).toContain('"principal_id":"rcn_rogue"');
    expect(revokeBody).toContain('"reason":"compromised key"');
    expect(onRevoked).toHaveBeenCalledWith("rcn_rogue");
    expect(document.body.textContent).toContain("Revoked rcn_rogue");
  });
});
