import axe from "axe-core";
import React, { act } from "react";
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
import { clearBearerToken, setBearerToken } from "../src/api/client";
import type { BranchRecord, DriftRecord } from "../src/api/types";
import { AdoptDriftDrawer } from "../src/views/AdoptDriftDrawer";
import {
  BranchDiffView,
  clampCheckSummaryBytes,
} from "../src/views/BranchDiffView";
import { DriftInboxView } from "../src/views/DriftInboxView";
import { ProvenanceRevertDrawer } from "../src/views/ProvenanceRevertDrawer";
import { RelationInspectorView } from "../src/views/RelationInspectorView";

interface NodeFs {
  readFileSync(filePath: string, encoding: "utf8"): string;
  existsSync(filePath: string): boolean;
}

const NODE_FS_MODULE = "node:fs";

function resolveFromTests(relativePath: string): string {
  return decodeURIComponent(new URL(relativePath, import.meta.url).pathname);
}

type RgbTuple = readonly [number, number, number, number];

function parseComputedColor(raw: string): RgbTuple | null {
  const normalized = raw.trim().toLowerCase();
  if (!normalized || normalized === "transparent") {
    return [0, 0, 0, 0];
  }
  const rgbMatch =
    /^rgba?\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)(?:\s*,\s*([0-9.]+))?\s*\)$/.exec(
      normalized,
    );
  if (rgbMatch) {
    return [
      Number(rgbMatch[1]),
      Number(rgbMatch[2]),
      Number(rgbMatch[3]),
      rgbMatch[4] !== undefined ? Number(rgbMatch[4]) : 1,
    ];
  }
  const hexMatch = /^#([0-9a-f]{6})$/i.exec(normalized);
  if (hexMatch && hexMatch[1]) {
    const num = parseInt(hexMatch[1], 16);
    return [(num >> 16) & 255, (num >> 8) & 255, num & 255, 1];
  }
  return null;
}

function relativeLuminance([r, g, b]: RgbTuple): number {
  const toLinear = (channel: number): number => {
    const c = channel / 255;
    return c <= 0.04045 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4);
  };
  return 0.2126 * toLinear(r) + 0.7152 * toLinear(g) + 0.0722 * toLinear(b);
}

function contrastRatio(fg: RgbTuple, bg: RgbTuple): number {
  const l1 = relativeLuminance(fg);
  const l2 = relativeLuminance(bg);
  const bright = Math.max(l1, l2);
  const dark = Math.min(l1, l2);
  return (bright + 0.05) / (dark + 0.05);
}

function resolveEffectiveBackground(el: Element): RgbTuple {
  let current: Element | null = el;
  while (current) {
    const parsed = parseComputedColor(
      window.getComputedStyle(current).backgroundColor,
    );
    if (parsed && parsed[3] > 0) {
      return parsed;
    }
    current = current.parentElement;
  }
  const bodyBg = parseComputedColor(
    window.getComputedStyle(document.body).backgroundColor,
  );
  return bodyBg && bodyBg[3] > 0 ? bodyBg : [255, 255, 255, 1];
}

function assertRenderedContrast(container: HTMLElement, theme: string): void {
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT);
  let checkedCount = 0;
  let current = walker.nextNode();
  while (current) {
    const text = current.nodeValue?.trim() ?? "";
    const parent = current.parentElement;
    if (text.length > 0 && parent && !parent.closest(".marrow-sr-only")) {
      const fg = parseComputedColor(window.getComputedStyle(parent).color);
      const bg = resolveEffectiveBackground(parent);
      expect(fg, `Unparseable foreground on <${parent.tagName}>`).not.toBeNull();
      if (fg) {
        const ratio = contrastRatio(fg, bg);
        expect(
          ratio,
          `WCAG AA contrast failure (${ratio.toFixed(2)}:1 < 4.5:1) in ${theme} theme for "${text}" on <${parent.tagName.toLowerCase()} class="${parent.className}">`,
        ).toBeGreaterThanOrEqual(4.5);
        checkedCount += 1;
      }
    }
    current = walker.nextNode();
  }
  expect(checkedCount).toBeGreaterThan(15);
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

async function flushMicrotasks(): Promise<void> {
  await act(async () => {
    await Promise.resolve();
    await Promise.resolve();
  });
}

const MAIN_BRANCH: BranchRecord = {
  branch_id: 0,
  name: "main",
  parent_branch_id: null,
  base_snapshot_seq: 0,
  head_snapshot_seq: 14,
  last_snapshot_seq: 14,
  last_intended_seq: 12,
  last_observed_seq: 14,
  pinned_schema_bundle_id: "bndl_core_01",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "0@14",
};

const OPEN_BRANCH_42: BranchRecord = {
  branch_id: 42,
  name: "chg-leaf-mtu",
  parent_branch_id: 0,
  base_snapshot_seq: 14,
  head_snapshot_seq: 5,
  last_snapshot_seq: 5,
  last_intended_seq: 5,
  last_observed_seq: 5,
  pinned_schema_bundle_id: "bndl_core_01",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "42@5",
};

const DRIFT_ITEMS: ReadonlyArray<DriftRecord> = [
  {
    drift_id: "drf_01",
    branch_id: 0,
    entity_id: "01940b12-0000-7000-8000-000000000011",
    kind_id: "dcim.Interface",
    field_name: "mtu",
    intended_value: 9000,
    observed_value: 9216,
    intended_snapshot_id: "0@12",
    observed_snapshot_id: "0@14",
    status: "open",
    severity: "error",
    detected_snap_seq: 14,
    untrusted_observed: true,
    untrusted_redacted: false,
  },
  {
    drift_id: "drf_02",
    branch_id: 0,
    entity_id: "01940b12-0000-7000-8000-000000000022",
    kind_id: "net.BgpPeer",
    field_name: "md5_secret",
    intended_value: "vault://kv/prod/core/bgp-old#112233",
    observed_value: "vault://kv/prod/core/bgp-new#445566",
    intended_snapshot_id: "0@12",
    observed_snapshot_id: "0@14",
    status: "open",
    severity: "warn",
    detected_snap_seq: 14,
    untrusted_observed: true,
    untrusted_redacted: false,
  },
  {
    drift_id: "drf_03",
    branch_id: 0,
    entity_id: "01940b12-0000-7000-8000-000000000033",
    kind_id: "dcim.Interface",
    field_name: "admin_state",
    intended_value: "up",
    observed_value: "down",
    intended_snapshot_id: "0@12",
    observed_snapshot_id: "0@14",
    status: "open",
    severity: "warn",
    detected_snap_seq: 14,
    untrusted_observed: true,
    untrusted_redacted: false,
  },
];

beforeAll(async () => {
  (
    globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;

  HTMLCanvasElement.prototype.getContext = (function (
    this: HTMLCanvasElement,
  ) {
    const canvas = this;
    return {
      canvas,
      fillStyle: "#000000",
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
    };
  }) as unknown as typeof HTMLCanvasElement.prototype.getContext;

  const fs = (await import(NODE_FS_MODULE)) as unknown as NodeFs;
  const stylePaths = [
    "../src/styles/tokens.css",
    "../src/styles/primitives.css",
    "../src/styles/shell.css",
    "../src/styles/views.css",
  ];
  const combinedCss = stylePaths
    .map((rel) => resolveFromTests(rel))
    .filter((abs) => fs.existsSync(abs))
    .map((abs) => fs.readFileSync(abs, "utf8"))
    .join("\n");

  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-ops-styles", "true");
  styleEl.textContent = combinedCss;
  document.head.appendChild(styleEl);
});

let activeRoot: Root | null = null;
let activeHost: HTMLDivElement | null = null;

async function mountElement(element: React.JSX.Element): Promise<HTMLDivElement> {
  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);
  activeHost = host;
  activeRoot = root;
  await act(async () => {
    root.render(element);
  });
  await flushMicrotasks();
  return host;
}

beforeEach(() => {
  setBearerToken("v4.public.ops_views_test_token");
});

afterEach(async () => {
  if (activeRoot !== null) {
    const rootToUnmount = activeRoot;
    activeRoot = null;
    await act(async () => {
      rootToUnmount.unmount();
    });
  }
  activeHost = null;
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.removeAttribute("data-density");
  clearBearerToken();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Slice 5B Operational Schema Views & Drawers", () => {
  it("DriftInboxView filters by Schema Kind, severity, and field name, masks secret_ref, and supports batch + single-row selection", async () => {
    const adoptedBatches: Array<ReadonlyArray<DriftRecord>> = [];
    const inspected: Array<[string, string]> = [];

    const host = await mountElement(
      <DriftInboxView
        branch={MAIN_BRANCH}
        items={DRIFT_ITEMS}
        truncated
        selectedRowIndex={0}
        onSelectRowIndex={() => undefined}
        onInspectEntity={(kindId, entityId) => {
          inspected.push([kindId, entityId]);
        }}
        onAdoptSelected={(records) => {
          adoptedBatches.push(records);
        }}
      />,
    );

    // Secret masking check: raw vault path must never render
    expect(host.textContent).not.toContain("kv/prod/core");
    expect(host.textContent).toContain("vault://…/bgp-old#112233");
    expect(host.textContent).toContain("vault://…/bgp-new#445566");
    expect(host.textContent).toContain("Observed · untrusted");
    expect(host.textContent).toContain("0@14 (seq 14)");
    expect(host.textContent).toContain("Showing 3 of >=200 items");

    // Batch selection via checkboxes
    const checkboxes = Array.from(
      host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'),
    );
    expect(checkboxes).toHaveLength(3);

    await act(async () => {
      checkboxes[0]?.click();
      checkboxes[2]?.click();
    });

    const batchButton = Array.from(
      host.querySelectorAll<HTMLButtonElement>("button"),
    ).find((btn) =>
      (btn.textContent ?? "").includes("Adopt Observed into Branch"),
    );
    expect(batchButton).toBeDefined();
    expect(batchButton?.disabled).toBe(false);

    await act(async () => {
      batchButton?.click();
    });
    expect(adoptedBatches).toHaveLength(1);
    expect(adoptedBatches[0]?.map((r) => r.drift_id)).toEqual([
      "drf_01",
      "drf_03",
    ]);

    // Filter by Schema Kind -> dcim.Interface (2 rows), then severity -> error (1 row)
    const selects = Array.from(
      host.querySelectorAll<HTMLSelectElement>("select"),
    );
    expect(selects.length).toBeGreaterThanOrEqual(2);

    await act(async () => {
      if (selects[0]) {
        selects[0].value = "dcim.Interface";
        selects[0].dispatchEvent(new Event("change", { bubbles: true }));
      }
    });
    expect(
      host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'),
    ).toHaveLength(2);

    await act(async () => {
      if (selects[1]) {
        selects[1].value = "error";
        selects[1].dispatchEvent(new Event("change", { bubbles: true }));
      }
    });
    expect(
      host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'),
    ).toHaveLength(1);

    // Filter by field name -> non-matching shows filtered empty state
    const fieldInput = host.querySelector<HTMLInputElement>(
      'input[placeholder="Filter by field"]',
    );
    expect(fieldInput).not.toBeNull();
    await act(async () => {
      if (fieldInput) {
        const setter = Object.getOwnPropertyDescriptor(
          HTMLInputElement.prototype,
          "value",
        )?.set;
        setter?.call(fieldInput, "nonexistent_field");
        fieldInput.dispatchEvent(new Event("input", { bubbles: true }));
        fieldInput.dispatchEvent(new Event("change", { bubbles: true }));
      }
    });
    expect(host.textContent).toContain(
      "No open Drift matches the active filters.",
    );

    // Reset Filters restores all 3 rows, then test single-row Adopt and Entity inspection
    const resetBtn = Array.from(
      host.querySelectorAll<HTMLButtonElement>("button"),
    ).find((btn) => btn.textContent === "Reset Filters");
    expect(resetBtn).toBeDefined();
    await act(async () => {
      resetBtn?.click();
    });
    expect(
      host.querySelectorAll<HTMLInputElement>('input[type="checkbox"]'),
    ).toHaveLength(3);

    const singleAdoptBtn = host.querySelector<HTMLButtonElement>(
      'button[aria-label="Adopt Drift drf_02 on md5_secret"]',
    );
    expect(singleAdoptBtn).not.toBeNull();
    await act(async () => {
      singleAdoptBtn?.click();
    });
    expect(adoptedBatches[1]?.map((r) => r.drift_id)).toEqual(["drf_02"]);

    const inspectBtn = host.querySelector<HTMLButtonElement>(
      'button[aria-label^="Inspect Entity dcim.Interface"]',
    );
    await act(async () => {
      inspectBtn?.click();
    });
    expect(inspected).toEqual([
      ["dcim.Interface", "01940b12-0000-7000-8000-000000000011"],
    ]);
  });

  it("AdoptDriftDrawer auto-branches from main and keeps drawer open on inline FIELD_OWNER_VIOLATION and CONSTRAINT_VIOLATION witnesses", async () => {
    let adoptAttempt = 0;
    let createCalls = 0;
    const adoptedBranchIds: number[] = [];
    let closedCount = 0;

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/v1/branches") && init?.method === "POST") {
        createCalls += 1;
        return jsonResponse(
          {
            branch_id: 77,
            name: "adopt-drift-0-14",
            parent_branch_id: 0,
            base_snapshot_seq: 14,
            head_snapshot_seq: 14,
            last_snapshot_seq: 14,
            status: "open",
            snapshot_id: "77@14",
          },
          201,
        );
      }
      if (url.includes("/drift/adopt") && init?.method === "POST") {
        adoptAttempt += 1;
        if (adoptAttempt === 1) {
          return jsonResponse(
            {
              code: "FIELD_OWNER_VIOLATION",
              message: "Mutation rejected by ownership policy.",
              fix_hint: "Request an ownership handoff to edit.",
              rejected: [
                {
                  kind_id: "dcim.Interface",
                  entity_id: "01940b12-0000-7000-8000-000000000011",
                  field: "mtu",
                  owner: "rcn_netbox_authority",
                },
              ],
            },
            403,
          );
        }
        if (adoptAttempt === 2) {
          return jsonResponse(
            {
              code: "CONSTRAINT_VIOLATION",
              constraint_kind: "domain_range",
              field: "mtu",
              entity_id: "01940b12-0000-7000-8000-000000000011",
              witness: {
                entity_id: "01940b12-0000-7000-8000-000000000099",
                free_gaps_hint: ["1500", "9000"],
              },
              fix_hint: "choose an MTU inside [1500, 9000]",
            },
            422,
          );
        }
        return jsonResponse({
          branch_id: 77,
          created_branch: false,
          snapshot_id: "77@15",
          adopted_count: 1,
        });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const firstDrift = DRIFT_ITEMS[0];
    if (!firstDrift) {
      throw new Error("Missing test fixture DRIFT_ITEMS[0]");
    }

    const host = await mountElement(
      <AdoptDriftDrawer
        open
        activeBranch={MAIN_BRANCH}
        branches={[MAIN_BRANCH, OPEN_BRANCH_42]}
        records={[firstDrift]}
        onClose={() => {
          closedCount += 1;
        }}
        onAdopted={(branchId) => {
          adoptedBranchIds.push(branchId);
        }}
      />,
    );

    const targetSelect = host.querySelector<HTMLSelectElement>("select");
    expect(targetSelect?.value).toBe("new");

    const findConfirmButton = (): HTMLButtonElement | undefined =>
      Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find(
        (btn) => btn.textContent === "Adopt Observed into Branch",
      );

    // Attempt 1: auto-creates staging branch 77, then surfaces FIELD_OWNER_VIOLATION inline without closing
    await act(async () => {
      findConfirmButton()?.click();
    });
    await flushMicrotasks();

    expect(createCalls).toBe(1);
    expect(closedCount).toBe(0);
    expect(adoptedBranchIds).toEqual([]);
    expect(host.textContent).toContain("FIELD_OWNER_VIOLATION");
    expect(host.textContent).toContain("Owner: rcn_netbox_authority");

    // Attempt 2: reuses branch 77 without creating duplicate branch, surfaces CONSTRAINT_VIOLATION + free_gaps_hint
    await act(async () => {
      findConfirmButton()?.click();
    });
    await flushMicrotasks();

    expect(createCalls).toBe(1);
    expect(closedCount).toBe(0);
    expect(host.textContent).toContain("CONSTRAINT_VIOLATION (domain_range)");
    expect(host.textContent).toContain(
      "Available candidate values: 1500, 9000",
    );

    // Attempt 3: succeeds and notifies onAdopted(77)
    await act(async () => {
      findConfirmButton()?.click();
    });
    await flushMicrotasks();

    expect(adoptedBranchIds).toEqual([77]);
  });

  it("BranchDiffView renders conflicts, stale external check ASD-STE100 copy, inert code URIs for s3:// and javascript:, and hides direct merge for agent principals", async () => {
    const longSummary = `${"Rendered leaf configs cleanly. ".repeat(12)}EXTRA_TAIL_BEYOND_256`;

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.includes("/v1/branches/42/diff")) {
        return jsonResponse({
          source_branch_id: 42,
          target_branch_id: 0,
          base_snapshot_seq: 14,
          source_snapshot_id: "42@5",
          target_snapshot_id: "0@14",
          relations_added: 2,
          relations_removed: 1,
          mutations: [
            {
              kind_id: "net.BgpPeer",
              entity_id: "01940b12-0000-7000-8000-000000000022",
              op: "update",
              plane: "intended",
              before: {
                md5_secret: "vault://kv/prod/core/bgp-old#112233",
                hold_time: 90,
              },
              after: {
                md5_secret: "vault://kv/prod/core/bgp-new#445566",
                hold_time: 30,
              },
              changed_fields: ["hold_time", "md5_secret"],
            },
          ],
        });
      }
      if (
        url.includes("/v1/branches/42/validate-merge") &&
        init?.method === "POST"
      ) {
        return jsonResponse({
          mergeable: false,
          status: "conflict_requires_rebase",
          trace_a_deltas: ["ADD COLUMN dcim.Interface.fec_mode"],
          conflicts: [
            {
              kind: "value_vs_value",
              kind_id: "dcim.Interface",
              entity_id: "01940b12-0000-7000-8000-000000000011",
              field: "mtu",
              base_value: 1500,
              source_value: 9000,
              target_value: 9216,
              message: "Concurrent edit on mtu.",
            },
            {
              kind: "delete_vs_modify",
              kind_id: "dcim.Interface",
              entity_id: "01940b12-0000-7000-8000-000000000055",
              field: "admin_state",
            },
            {
              kind: "delete_vs_reference",
              kind_id: "dcim.Device",
              entity_id: "01940b12-0000-7000-8000-000000000088",
            },
          ],
        });
      }
      if (url.includes("/v1/branches/42/proposal")) {
        return jsonResponse({
          proposal_id: "prop_01940b12-89ff",
          branch_id: 42,
          target_branch_id: 0,
          snapshot_id: "42@5",
          author_principal: "agt_planner",
          status: "open",
        });
      }
      if (url.includes("/v1/proposals/prop_01940b12-89ff/checks")) {
        return jsonResponse({
          proposal_id: "prop_01940b12-89ff",
          current_snapshot_id: "42@5",
          items: [
            {
              check_id: "chk_stale_s3",
              proposal_id: "prop_01940b12-89ff",
              snapshot_id: "42@2",
              producer_principal: "rcn_eos_lint",
              name: "arista-eos-syntax-check",
              status: "pass",
              stale: true,
              required_for_merge: true,
              summary: "Rendered 14 leaf configs; 0 lint errors.",
              artifact_uri: "s3://artifacts.internal/marrow/42@2/eos-diff.txt",
              reported_at: "2026-12-24T12:00:00Z",
            },
            {
              check_id: "chk_js_uri",
              proposal_id: "prop_01940b12-89ff",
              snapshot_id: "42@5",
              producer_principal: "rcn_untrusted_ci",
              name: "untrusted-uri-probe",
              status: "fail",
              required_for_merge: false,
              summary: longSummary,
              artifact_uri: "javascript:alert(1)",
              reported_at: "2026-12-24T12:05:00Z",
            },
            {
              check_id: "chk_https_uri",
              proposal_id: "prop_01940b12-89ff",
              snapshot_id: "42@5",
              producer_principal: "rcn_verifier",
              name: "https-artifact-check",
              status: "pass",
              required_for_merge: true,
              summary: "All BGP timers verified.",
              artifact_uri: "https://ci.example.com/marrow/42/report.txt",
              reported_at: "2026-12-24T12:06:00Z",
            },
          ],
        });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const host = await mountElement(
      <BranchDiffView
        branch={OPEN_BRANCH_42}
        branches={[MAIN_BRANCH, OPEN_BRANCH_42]}
        principal={{
          principal_id: "agt_planner",
          principal_type: "agent",
          can_revert_force: false,
        }}
        onSelectBranch={() => undefined}
        onOpenProvenance={() => undefined}
        onMutated={() => undefined}
        onError={() => undefined}
        refreshTick={0}
      />,
    );

    // Conflicts & Trace A delta checks
    expect(host.textContent).toContain("value_vs_value");
    expect(host.textContent).toContain("delete_vs_modify");
    expect(host.textContent).toContain("delete_vs_reference");
    expect(host.textContent).toContain("ADD COLUMN dcim.Interface.fec_mode");

    // Secret masking on diff before/after
    expect(host.textContent).not.toContain("kv/prod/core");
    expect(host.textContent).toContain("vault://…/bgp-old#112233");
    expect(host.textContent).toContain("vault://…/bgp-new#445566");

    // Exact DESIGN.md section 5 stale external check microcopy
    expect(host.textContent).toContain(
      "Check arista-eos-syntax-check ran on 42@2. Run it again on 42@5.",
    );

    // Summary clamped to <= 256 UTF-8 bytes (including multi-byte UTF-8 code points)
    expect(host.textContent).not.toContain("EXTRA_TAIL_BEYOND_256");
    const multiByteClamped = clampCheckSummaryBytes("Δ".repeat(200), 256);
    expect(new TextEncoder().encode(multiByteClamped).byteLength).toBeLessThanOrEqual(256);
    expect(multiByteClamped).toBe("Δ".repeat(128));

    // URI XSS guard: s3:// and javascript: rendered strictly as inert <code>, NEVER <a>
    const allAnchors = Array.from(
      host.querySelectorAll<HTMLAnchorElement>("a"),
    );
    expect(allAnchors).toHaveLength(1);
    expect(allAnchors[0]?.getAttribute("href")).toBe(
      "https://ci.example.com/marrow/42/report.txt",
    );
    expect(allAnchors[0]?.getAttribute("rel")).toBe("noopener noreferrer");

    const codeUris = Array.from(
      host.querySelectorAll<HTMLElement>("code.marrow-code-uri"),
    ).map((el) => el.textContent);
    expect(codeUris).toContain(
      "s3://artifacts.internal/marrow/42@2/eos-diff.txt",
    );
    expect(codeUris).toContain("javascript:alert(1)");

    // Agent principal must not see Apply to Production button
    const mergeButton = Array.from(
      host.querySelectorAll<HTMLButtonElement>("button"),
    ).find((btn) => btn.textContent === "Apply to Production");
    expect(mergeButton).toBeUndefined();
    expect(host.textContent).toContain("DIRECT_MAIN_WRITE_FORBIDDEN");
  });

  it("ProvenanceRevertDrawer renders REVERT_CONFLICT witness table and restricts Force Revert to human principals with can_revert_force", async () => {
    const revertRequests: Array<Record<string, unknown>> = [];
    const revertedBranches: number[] = [];

    const makeFetchMock = () =>
      vi.fn<typeof fetch>(async (input, init) => {
        const url = String(input);
        if (url.includes("/v1/branches/0/provenance")) {
          return jsonResponse({
            branch_id: 0,
            items: [
              {
                provenance_id: "prov_01940b12-0001",
                branch_id: 0,
                snapshot_seq: 14,
                snapshot_id: "0@14",
                principal_id: "usr_netops",
                principal_type: "human",
                operation: "merge",
                committed_at: "2026-12-24T10:00:00Z",
              },
            ],
          });
        }
        if (
          url.includes("/v1/provenance/prov_01940b12-0001/revert") &&
          init?.method === "POST"
        ) {
          const parsedBody = JSON.parse(String(init.body ?? "{}")) as Record<
            string,
            unknown
          >;
          revertRequests.push(parsedBody);
          if (parsedBody.force === true) {
            return jsonResponse({
              staging_branch_id: 88,
              snapshot_id: "88@1",
              provenance_id: "prov_01940b12-0099",
            });
          }
          return jsonResponse(
            {
              code: "REVERT_CONFLICT",
              entity_id: "prov_01940b12-0001",
              message: "Subsequent commit modified mtu.",
              witness: {
                conflicts: [
                  {
                    kind: "value_vs_value",
                    kind_id: "dcim.Interface",
                    entity_id: "01940b12-0000-7000-8000-000000000011",
                    field: "mtu",
                    source_value: 1500,
                    target_value: 9216,
                    message: "Modified at snapshot 0@14.",
                  },
                ],
              },
              fix_hint: "Resolve conflicts on a staging Branch.",
            },
            409,
          );
        }
        return jsonResponse({});
      });

    // 1. Agent / non-force principal: witness table renders, Force Revert checkbox is absent
    vi.stubGlobal("fetch", makeFetchMock());
    const agentHost = await mountElement(
      <ProvenanceRevertDrawer
        open
        branch={MAIN_BRANCH}
        principal={{
          principal_id: "agt_auditor",
          principal_type: "agent",
          can_revert_force: false,
        }}
        onClose={() => undefined}
        onReverted={(id) => revertedBranches.push(id)}
      />,
    );

    const stageBtnAgent = agentHost.querySelector<HTMLButtonElement>(
      'button[aria-label="Stage Revert for prov_01940b12-0001"]',
    );
    expect(stageBtnAgent).not.toBeNull();
    await act(async () => {
      stageBtnAgent?.click();
    });
    await flushMicrotasks();

    expect(agentHost.textContent).toContain("REVERT_CONFLICT");
    expect(agentHost.textContent).toContain("value_vs_value");
    expect(agentHost.textContent).toContain(
      "dcim.Interface · 01940b12-0000-7000-8000-000000000011",
    );
    expect(
      agentHost.querySelector('input[type="checkbox"]'),
    ).toBeNull();

    if (activeRoot !== null) {
      const prevRoot = activeRoot;
      activeRoot = null;
      await act(async () => {
        prevRoot.unmount();
      });
    }
    document.body.innerHTML = "";

    // 2. Human principal with can_revert_force: true -> Force Revert checkbox unlocks Force Stage Revert
    vi.stubGlobal("fetch", makeFetchMock());
    const humanHost = await mountElement(
      <ProvenanceRevertDrawer
        open
        branch={MAIN_BRANCH}
        principal={{
          principal_id: "usr_breakglass",
          principal_type: "human",
          can_revert_force: true,
        }}
        onClose={() => undefined}
        onReverted={(id) => revertedBranches.push(id)}
      />,
    );

    const stageBtnHuman = humanHost.querySelector<HTMLButtonElement>(
      'button[aria-label="Stage Revert for prov_01940b12-0001"]',
    );
    await act(async () => {
      stageBtnHuman?.click();
    });
    await flushMicrotasks();

    const forceCheckbox = humanHost.querySelector<HTMLInputElement>(
      'input[type="checkbox"]',
    );
    expect(forceCheckbox).not.toBeNull();

    const forceBtn = Array.from(
      humanHost.querySelectorAll<HTMLButtonElement>("button"),
    ).find((btn) => btn.textContent === "Force Stage Revert");
    expect(forceBtn).toBeDefined();
    expect(forceBtn?.disabled).toBe(true);

    await act(async () => {
      forceCheckbox?.click();
    });
    expect(forceBtn?.disabled).toBe(false);

    await act(async () => {
      forceBtn?.click();
    });
    await flushMicrotasks();

    expect(revertedBranches).toEqual([88]);
    expect(revertRequests[revertRequests.length - 1]?.force).toBe(true);
  });

  it("RelationInspectorView enforces <= 2 hops, renders zero canvas physics, surfaces frontier_truncated_ids banner, and traverses neighbors", async () => {
    const requestedUrls: string[] = [];
    const traversed: Array<[string, string]> = [];

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      requestedUrls.push(url);
      return jsonResponse({
        branch_id: 42,
        root_kind: "dcim.Device",
        root_id: "dev-leaf-01",
        truncated: true,
        frontier_truncated_ids: ["ent-f1", "ent-f2", "ent-f3"],
        entities: [
          {
            branch_id: 42,
            snapshot_id: "42@5",
            kind_id: "dcim.Device",
            entity_id: "dev-leaf-01",
            intended: { hostname: "leaf-01" },
            observed: null,
            untrusted_observed: false,
            untrusted_redacted: false,
          },
          {
            branch_id: 42,
            snapshot_id: "42@5",
            kind_id: "dcim.Interface",
            entity_id: "iface-et1",
            intended: { name: "Ethernet1" },
            observed: null,
            untrusted_observed: false,
            untrusted_redacted: false,
          },
          {
            branch_id: 42,
            snapshot_id: "42@5",
            kind_id: "dcim.Rack",
            entity_id: "rack-r01",
            intended: { slug: "r01-row-a" },
            observed: null,
            untrusted_observed: false,
            untrusted_redacted: false,
          },
        ],
        relations: [
          {
            from_kind: "dcim.Device",
            from_id: "dev-leaf-01",
            rel_type: "has_interface",
            to_kind: "dcim.Interface",
            to_id: "iface-et1",
            plane: "intended",
          },
          {
            from_kind: "dcim.Rack",
            from_id: "rack-r01",
            rel_type: "contains_device",
            to_kind: "dcim.Device",
            to_id: "dev-leaf-01",
            plane: "observed",
          },
        ],
      });
    });
    vi.stubGlobal("fetch", fetchMock);

    const host = await mountElement(
      <RelationInspectorView
        branch={OPEN_BRANCH_42}
        rootKindId="dcim.Device"
        rootEntityId="dev-leaf-01"
        onSelectEntity={(kindId, entityId) => {
          traversed.push([kindId, entityId]);
        }}
        onBack={() => undefined}
        onError={() => undefined}
        refreshTick={0}
      />,
    );

    // Zero canvas / WebGL elements
    expect(host.querySelectorAll("canvas")).toHaveLength(0);

    // Initial request uses max_hops=2, max_entities=50, max_relations=100
    expect(requestedUrls[0]).toContain("max_hops=2");
    expect(requestedUrls[0]).toContain("max_entities=50");
    expect(requestedUrls[0]).toContain("max_relations=100");

    // Truncation banner lists frontier_truncated_ids count (3) and IDs
    expect(host.textContent).toContain(
      "The kernel capped 3 frontier Entities.",
    );
    expect(host.textContent).toContain("ent-f1, ent-f2, ent-f3");

    // Toggle to 1 hop
    const oneHopBtn = Array.from(
      host.querySelectorAll<HTMLButtonElement>("button"),
    ).find((btn) => btn.textContent === "1 hop");
    expect(oneHopBtn).toBeDefined();
    await act(async () => {
      oneHopBtn?.click();
    });
    await flushMicrotasks();
    expect(requestedUrls[1]).toContain("max_hops=1");

    // Traverse neighbor
    const traverseBtn = host.querySelector<HTMLButtonElement>(
      'button[aria-label="Inspect Entity dcim.Interface iface-et1"]',
    );
    expect(traverseBtn).not.toBeNull();
    await act(async () => {
      traverseBtn?.click();
    });
    expect(traversed).toEqual([["dcim.Interface", "iface-et1"]]);
  });

  async function runOpsThemeA11yAudit(theme: "light" | "dark"): Promise<void> {
    document.documentElement.setAttribute("data-theme", theme);
    document.documentElement.setAttribute("data-density", "default");

    const fetchMock = vi.fn<typeof fetch>(async (input) => {
      const url = String(input);
      if (url.includes("/diff")) {
        return jsonResponse({
          source_branch_id: 42,
          target_branch_id: 0,
          base_snapshot_seq: 14,
          source_snapshot_id: "42@5",
          target_snapshot_id: "0@14",
          mutations: [
            {
              kind_id: "dcim.Interface",
              entity_id: "iface-1",
              op: "update",
              plane: "intended",
              before: { mtu: 1500 },
              after: { mtu: 9000 },
              changed_fields: ["mtu"],
            },
          ],
        });
      }
      if (url.includes("/validate-merge")) {
        return jsonResponse({
          mergeable: true,
          status: "mergeable",
          conflicts: [],
        });
      }
      if (url.includes("/proposal")) {
        return jsonResponse({
          proposal_id: "prop_a11y",
          branch_id: 42,
          target_branch_id: 0,
          snapshot_id: "42@5",
          author_principal: "usr_alice",
          status: "open",
        });
      }
      if (url.includes("/checks")) {
        return jsonResponse({
          proposal_id: "prop_a11y",
          current_snapshot_id: "42@5",
          items: [
            {
              check_id: "chk_a11y_1",
              proposal_id: "prop_a11y",
              snapshot_id: "42@2",
              producer_principal: "rcn_lint",
              name: "eos-lint",
              status: "pass",
              stale: true,
              required_for_merge: true,
              summary: "Checked 4 devices.",
              artifact_uri: "s3://artifacts.internal/eos.txt",
              reported_at: "2026-12-24T12:00:00Z",
            },
          ],
        });
      }
      if (url.includes("/provenance")) {
        return jsonResponse({
          branch_id: 42,
          items: [
            {
              provenance_id: "prov_a11y_1",
              branch_id: 42,
              snapshot_seq: 5,
              snapshot_id: "42@5",
              principal_id: "usr_alice",
              principal_type: "human",
              operation: "commit",
              committed_at: "2026-12-24T12:00:00Z",
            },
          ],
        });
      }
      if (url.includes("/neighborhood")) {
        return jsonResponse({
          branch_id: 42,
          root_kind: "dcim.Device",
          root_id: "dev-1",
          truncated: true,
          frontier_truncated_ids: ["ent-cap-1"],
          entities: [],
          relations: [
            {
              from_kind: "dcim.Device",
              from_id: "dev-1",
              rel_type: "has_interface",
              to_kind: "dcim.Interface",
              to_id: "iface-1",
              plane: "intended",
            },
          ],
        });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const firstDrift = DRIFT_ITEMS[0];
    if (!firstDrift) {
      throw new Error("Missing DRIFT_ITEMS[0]");
    }

    // Audit primary ops views together + each modal drawer individually so aria-modal dialogs never conflict
    const viewsHost = await mountElement(
      <main aria-label="Operational views accessibility fixture">
        <h1>Marrow Operational Views</h1>
        <DriftInboxView
          branch={OPEN_BRANCH_42}
          items={DRIFT_ITEMS}
          truncated={false}
          selectedRowIndex={0}
          onSelectRowIndex={() => undefined}
          onInspectEntity={() => undefined}
          onAdoptSelected={() => undefined}
        />
        <BranchDiffView
          branch={MAIN_BRANCH}
          branches={[MAIN_BRANCH, OPEN_BRANCH_42]}
          principal={{
            principal_id: "usr_alice",
            principal_type: "human",
            can_revert_force: true,
          }}
          onSelectBranch={() => undefined}
          onOpenProvenance={() => undefined}
          onMutated={() => undefined}
          onError={() => undefined}
          refreshTick={0}
        />
        <BranchDiffView
          branch={OPEN_BRANCH_42}
          branches={[MAIN_BRANCH, OPEN_BRANCH_42]}
          principal={{
            principal_id: "usr_alice",
            principal_type: "human",
            can_revert_force: true,
          }}
          onSelectBranch={() => undefined}
          onOpenProvenance={() => undefined}
          onMutated={() => undefined}
          onError={() => undefined}
          refreshTick={0}
        />
        <RelationInspectorView
          branch={OPEN_BRANCH_42}
          rootKindId="dcim.Device"
          rootEntityId="dev-1"
          onSelectEntity={() => undefined}
          onBack={() => undefined}
          onError={() => undefined}
          refreshTick={0}
        />
      </main>,
    );

    const viewsAxe = await axe.run(viewsHost);
    expect(
      viewsAxe.violations.map((v) => `${v.id}: ${v.help}`),
      `axe violations on primary ops views in ${theme} theme`,
    ).toEqual([]);
    assertRenderedContrast(viewsHost, theme);

    if (activeRoot !== null) {
      const prev = activeRoot;
      activeRoot = null;
      await act(async () => {
        prev.unmount();
      });
    }
    document.body.innerHTML = "";

    const adoptHost = await mountElement(
      <AdoptDriftDrawer
        open
        activeBranch={MAIN_BRANCH}
        branches={[MAIN_BRANCH, OPEN_BRANCH_42]}
        records={[firstDrift]}
        onClose={() => undefined}
        onAdopted={() => undefined}
      />,
    );
    const adoptAxe = await axe.run(adoptHost);
    expect(
      adoptAxe.violations.map((v) => `${v.id}: ${v.help}`),
      `axe violations on AdoptDriftDrawer in ${theme} theme`,
    ).toEqual([]);
    assertRenderedContrast(adoptHost, theme);

    if (activeRoot !== null) {
      const prev = activeRoot;
      activeRoot = null;
      await act(async () => {
        prev.unmount();
      });
    }
    document.body.innerHTML = "";

    const provHost = await mountElement(
      <ProvenanceRevertDrawer
        open
        branch={OPEN_BRANCH_42}
        principal={{
          principal_id: "usr_alice",
          principal_type: "human",
          can_revert_force: true,
        }}
        onClose={() => undefined}
        onReverted={() => undefined}
      />,
    );
    const provAxe = await axe.run(provHost);
    expect(
      provAxe.violations.map((v) => `${v.id}: ${v.help}`),
      `axe violations on ProvenanceRevertDrawer in ${theme} theme`,
    ).toEqual([]);
    assertRenderedContrast(provHost, theme);
  }

  it("passes axe-core with 0 violations and >= 4.5:1 contrast across all 5 operational views in light theme", async () => {
    await runOpsThemeA11yAudit("light");
  });

  it("passes axe-core with 0 violations and >= 4.5:1 contrast across all 5 operational views in dark theme", async () => {
    await runOpsThemeA11yAudit("dark");
  });
});
