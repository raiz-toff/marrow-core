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
import {
  clearBearerToken,
  commitMutations,
  listEntities,
  setActiveNamespaceId,
  setBearerToken,
} from "../src/api/client";
import {
  DEFAULT_NAMESPACE_ID,
  type BranchRecord,
  type SchemaKindRecord,
} from "../src/api/types";
import { NamespaceSwitcher } from "../src/shell/NamespaceSwitcher";
import { BulkDataDrawer } from "../src/views/BulkDataDrawer";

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

function setTextValue(
  el: HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement,
  value: string,
): void {
  const proto =
    el instanceof HTMLTextAreaElement
      ? HTMLTextAreaElement.prototype
      : el instanceof HTMLSelectElement
        ? HTMLSelectElement.prototype
        : HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value")?.set;
  setter?.call(el, value);
  el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? "change" : "input", { bubbles: true }));
}

const MAIN_BRANCH: BranchRecord = {
  branch_id: 0,
  name: "main",
  parent_branch_id: null,
  base_snapshot_seq: 0,
  head_snapshot_seq: 5,
  last_snapshot_seq: 5,
  last_intended_seq: 5,
  last_observed_seq: 5,
  pinned_schema_bundle_id: "bundle-v1",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "0@5",
};

const SAMPLE_KINDS: ReadonlyArray<SchemaKindRecord> = [
  {
    kind_id: "net.core.Device",
    pack_id: "net.core",
    kind_name: "Device",
    schema_bundle_id: "bundle-v1",
    storage_epoch: 1,
    spec_table: "net_core_device_spec",
    obs_table: "net_core_device_obs",
    spec_columns: ["name", "role"],
    obs_columns: ["oper_status"],
  },
];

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
  styleEl.setAttribute("data-marrow-s3c-test-styles", "true");
  styleEl.textContent = `${tokensCss}\n${primitivesCss}\n${shellCss}\n${viewsCss}`;
  document.head.appendChild(styleEl);
});

beforeEach(() => {
  clearBearerToken();
  setActiveNamespaceId(null);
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
  setActiveNamespaceId(null);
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

describe("NamespaceSwitcher and namespace client scoping", () => {
  it("loads /v1/namespaces, switches active namespace, and passes axe-core in light/dark", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        items: [
          {
            namespace_id: DEFAULT_NAMESPACE_ID,
            name: "default",
            enforce_4eyes_on_admins: false,
            created_at: "2026-12-25T00:00:00Z",
          },
          {
            namespace_id: "01940b12-0000-7000-8000-0000000000aa",
            name: "prod-nyc",
            enforce_4eyes_on_admins: true,
            created_at: "2026-12-25T00:00:00Z",
          },
        ],
      }),
    );

    const onSelect = vi.fn();
    await act(async () => {
      root?.render(
        <NamespaceSwitcher
          activeNamespaceId={DEFAULT_NAMESPACE_ID}
          onSelectNamespace={onSelect}
        />,
      );
    });
    await flushAsync();

    await runAxeAudit("light");
    await runAxeAudit("dark");

    const select = document.querySelector("select") as HTMLSelectElement;
    expect(select.options.length).toBe(2);
    await act(async () => {
      setTextValue(select, "01940b12-0000-7000-8000-0000000000aa");
    });
    expect(onSelect).toHaveBeenCalledWith(
      "01940b12-0000-7000-8000-0000000000aa",
    );
  });

  it("falls back to default namespace when /v1/namespaces returns 404", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ code: "NOT_FOUND" }, 404),
    );
    await act(async () => {
      root?.render(
        <NamespaceSwitcher
          activeNamespaceId={DEFAULT_NAMESPACE_ID}
          onSelectNamespace={() => undefined}
        />,
      );
    });
    await flushAsync();

    const select = document.querySelector("select") as HTMLSelectElement;
    expect(select.options.length).toBe(1);
    expect(select.value).toBe(DEFAULT_NAMESPACE_ID);
    expect(select.options[0]?.textContent).toBe("default");
  });

  it("applies activeNamespaceId automatically to listEntities and commitMutations", async () => {
    const urls: string[] = [];
    const bodies: string[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      urls.push(String(input));
      if (typeof init?.body === "string") {
        bodies.push(init.body);
      }
      if (String(input).includes("/entities")) {
        return jsonResponse({
          snapshot_id: "0@1",
          items: [],
          truncated: false,
          scanned_rows: 0,
        });
      }
      return jsonResponse({
        branch_id: 1,
        snapshot_seq: 1,
        snapshot_id: "1@1",
      });
    });

    setBearerToken("v4.public.ns_tok");
    setActiveNamespaceId("01940b12-0000-7000-8000-0000000000bb");
    await listEntities(0, { kind: "net.core.Device" });
    await commitMutations(1, [
      { op: "create", kind_id: "net.core.Device", entity_id: "dev-1" },
    ]);

    expect(urls[0]).toContain(
      "namespace_id=01940b12-0000-7000-8000-0000000000bb",
    );
    expect(bodies[0]).toContain("01940b12-0000-7000-8000-0000000000bb");
  });
});

describe("BulkDataDrawer", () => {
  it("blocks direct import to main without new branch name, then stages import onto a new branch", async () => {
    let sentBody = "";
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      if (String(input) === "/v1/branches/0/import") {
        sentBody = typeof init?.body === "string" ? init.body : "";
        return jsonResponse({
          branch_id: 42,
          branch_name: "import-nyc",
          snapshot_id: "42@1",
          staged_count: 2,
          skipped_count: 1,
          errors: [
            { index: 2, code: "CONSTRAINT_VIOLATION", message: "bad value" },
          ],
        });
      }
      return jsonResponse({}, 404);
    });

    const onImported = vi.fn();
    await act(async () => {
      root?.render(
        <BulkDataDrawer
          open
          branch={MAIN_BRANCH}
          kinds={SAMPLE_KINDS}
          activeNamespaceId={DEFAULT_NAMESPACE_ID}
          defaultKindId="net.core.Device"
          onClose={() => undefined}
          onImported={onImported}
        />,
      );
    });

    expect(document.body.textContent).toContain(
      "Direct writes to main are blocked",
    );
    await runAxeAudit("light");
    await runAxeAudit("dark");

    const textarea = document.querySelector("textarea") as HTMLTextAreaElement;
    const branchInput = document.querySelector(
      'input[type="text"]',
    ) as HTMLInputElement;
    const form = textarea.closest("form")!;

    await act(async () => {
      setTextValue(textarea, "- name: rtr-1\n");
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    expect(document.body.textContent).toContain("DIRECT_MAIN_WRITE_FORBIDDEN");

    await act(async () => {
      setTextValue(branchInput, "import-nyc");
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushAsync();

    expect(sentBody).toContain('"create_branch_name":"import-nyc"');
    expect(sentBody).toContain('"format":"yaml"');
    expect(onImported).toHaveBeenCalledWith(42);
    expect(document.body.textContent).toContain("2 staged");
    expect(document.body.textContent).toContain("1 skipped");
    expect(document.body.textContent).toContain("CONSTRAINT_VIOLATION");
  });

  it("exports redacted snapshot data on Export tab and passes axe-core", async () => {
    let requestedUrl = "";
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      requestedUrl = String(input);
      return new Response("name,serial\nrtr-1,[REDACTED:CONFIDENTIAL]\n", {
        status: 200,
        headers: { "Content-Type": "text/csv" },
      });
    });

    await act(async () => {
      root?.render(
        <BulkDataDrawer
          open
          branch={MAIN_BRANCH}
          kinds={SAMPLE_KINDS}
          activeNamespaceId="01940b12-0000-7000-8000-0000000000cc"
          defaultKindId="net.core.Device"
          onClose={() => undefined}
          onImported={() => undefined}
        />,
      );
    });

    const exportTab = Array.from(document.querySelectorAll('[role="tab"]')).find(
      (el) => el.textContent?.includes("Export"),
    ) as HTMLButtonElement;
    await act(async () => {
      exportTab.click();
    });

    const formatSelect = document.querySelector("select") as HTMLSelectElement;
    await act(async () => {
      setTextValue(formatSelect, "csv");
      formatSelect
        .closest("form")!
        .dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    });
    await flushAsync();

    expect(requestedUrl).toContain(
      "/v1/branches/0/export?kind=net.core.Device&format=csv&namespace=01940b12-0000-7000-8000-0000000000cc",
    );
    expect(document.body.textContent).toContain("[REDACTED:CONFIDENTIAL]");
    expect(document.body.textContent).toContain("Download File");

    await runAxeAudit("light");
    await runAxeAudit("dark");
  });
});
