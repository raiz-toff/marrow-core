import axe from "axe-core";
import React, { act } from "react";
import { createRoot } from "react-dom/client";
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
  createApiClient,
  normalizeEntityRecord,
  setBearerToken,
} from "../src/api/client";
import { formatApiError } from "../src/api/errors";
import {
  MARROW_LOCAL_OWNER,
  type BranchRecord,
  type EntityRecord,
  type KindDescriptor,
  type OwnershipCutoverInput,
  type OwnershipCutoverResponse,
  type PrincipalSummary,
} from "../src/api/types";
import { AppShell } from "../src/shell/AppShell";
import { createLayoutPersistence } from "../src/shell/layoutPersistence";
import { BranchDiffView } from "../src/views/BranchDiffView";
import { EntityDetailView } from "../src/views/EntityDetailView";
import { ListView } from "../src/views/ListView";
import {
  OwnershipCutoverDrawer,
  formatOwnershipCutoverSummary,
} from "../src/views/OwnershipCutoverDrawer";
import { TypedFormDrawer } from "../src/views/TypedFormDrawer";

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

function assertRenderedContrast(
  container: HTMLElement,
  theme: string,
  minChecked = 12,
): void {
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT);
  let checkedCount = 0;
  let current = walker.nextNode();
  while (current) {
    const text = current.nodeValue?.trim() ?? "";
    const parent = current.parentElement;
    if (text.length > 0 && parent && !parent.closest(".marrow-sr-only")) {
      const fg = parseComputedColor(window.getComputedStyle(parent).color);
      const bg = resolveEffectiveBackground(parent);
      expect(
        fg,
        `Unparseable foreground on <${parent.tagName}>`,
      ).not.toBeNull();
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
  expect(checkedCount).toBeGreaterThan(minChecked);
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function setNativeInputValue(
  el: HTMLInputElement | HTMLSelectElement,
  value: string,
): void {
  const proto =
    el instanceof HTMLSelectElement
      ? window.HTMLSelectElement.prototype
      : window.HTMLInputElement.prototype;
  const descriptor = Object.getOwnPropertyDescriptor(proto, "value");
  descriptor?.set?.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
  el.dispatchEvent(new Event("change", { bubbles: true }));
}

async function flushEffects(): Promise<void> {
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
  head_snapshot_seq: 20,
  last_snapshot_seq: 20,
  last_intended_seq: 20,
  last_observed_seq: 20,
  pinned_schema_bundle_id: "bundle_dcim_v1",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "0@20",
};

const WORK_BRANCH_55: BranchRecord = {
  ...MAIN_BRANCH,
  branch_id: 55,
  name: "chg-site-cutover",
  parent_branch_id: 0,
  base_snapshot_seq: 20,
  head_snapshot_seq: 2,
  last_snapshot_seq: 2,
  last_intended_seq: 2,
  last_observed_seq: 2,
  snapshot_id: "55@2",
};

const HUMAN_OPERATOR: PrincipalSummary = {
  principal_id: "usr_netops_alice",
  principal_type: "human",
  can_revert_force: true,
};

const SITE_ID_NYC = "0195f3a0-0000-7000-8000-0000000000aa";
const DEVICE_ENTITY_ID = "0195f3a0-0000-7000-8000-0000000000d1";

const DEVICE_KIND: KindDescriptor = {
  kind_id: "net.dcim.Device",
  pack_id: "net.dcim",
  name: "Device",
  fields: [
    { name: "hostname", type: "string", plane: "paired", required: true },
    { name: "site_id", type: "entity_ref", plane: "intended", required: true },
    { name: "asn", type: "int", plane: "intended", required: true },
    {
      name: "oper_status",
      type: "string",
      plane: "observed",
      untrusted_observed: true,
    },
  ],
  ui_hints: {
    display_field: "hostname",
    list_columns: ["hostname", "site_id", "asn", "oper_status"],
  },
};

const NETBOX_LOCKED_DEVICE: EntityRecord = {
  branch_id: 55,
  snapshot_id: "55@2",
  namespace_id: "default",
  kind_id: "net.dcim.Device",
  entity_id: DEVICE_ENTITY_ID,
  intended: {
    hostname: "nyc-leaf-01",
    site_id: SITE_ID_NYC,
    asn: 65101,
  },
  observed: {
    hostname: "nyc-leaf-01",
    oper_status: "active",
  },
  untrusted_observed: true,
  untrusted_redacted: false,
  managed_fields: {
    hostname: "rcn_netbox",
    site_id: "rcn_netbox",
    asn: "rcn_netbox",
  },
};

const MARROW_UNLOCKED_DEVICE: EntityRecord = {
  ...NETBOX_LOCKED_DEVICE,
  managed_fields: {
    hostname: MARROW_LOCAL_OWNER,
    site_id: MARROW_LOCAL_OWNER,
    asn: MARROW_LOCAL_OWNER,
  },
};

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
  styleEl.setAttribute("data-marrow-cutover-test-styles", "true");
  styleEl.textContent = combinedCss;
  document.head.appendChild(styleEl);
});

beforeEach(() => {
  setBearerToken("v4.public.cutover_test_token");
});

afterEach(() => {
  clearBearerToken();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.removeAttribute("data-density");
});

describe("(a) normalizeEntityRecord managed_fields normalization & POST /v1/ownership/cutover client", () => {
  it("normalizes both bare <field> and legacy <entity_id>:intended:<field> keys while ignoring observed keys", () => {
    const entity = normalizeEntityRecord({
      branch_id: 0,
      snapshot_id: "0@20",
      kind_id: "net.dcim.Device",
      entity_id: DEVICE_ENTITY_ID,
      intended: { hostname: "nyc-leaf-01", asn: 65101, site_id: SITE_ID_NYC },
      observed: { oper_status: "active" },
      managed_fields: {
        hostname: "rcn_netbox",
        [`${DEVICE_ENTITY_ID}:intended:asn`]: "rcn_netbox",
        [`${DEVICE_ENTITY_ID}:intended:site_id`]: "@marrow",
        [`${DEVICE_ENTITY_ID}:observed:oper_status`]: "rcn_netbox",
      },
    });

    expect(entity.managed_fields).toEqual({
      hostname: "rcn_netbox",
      asn: "rcn_netbox",
      site_id: "@marrow",
    });
  });

  it("posts OwnershipCutoverInput to POST /v1/ownership/cutover and normalizes OwnershipCutoverResponse", async () => {
    const seenBodies: Array<Record<string, unknown>> = [];
    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      expect(url).toBe("/v1/ownership/cutover");
      expect(init?.method).toBe("POST");
      const parsed = JSON.parse(String(init?.body ?? "{}")) as Record<
        string,
        unknown
      >;
      seenBodies.push(parsed);
      return jsonResponse({
        mode: parsed.mode ?? "transfer",
        kind_id: parsed.kind_id,
        from_principal: parsed.from_principal,
        to_principal: parsed.mode === "release" ? "" : parsed.to_principal,
        affected_entities: 2,
        affected_fields: 6,
        snapshot_seq: 21,
        snapshot_id: "0@21",
        provenance_id: "prv_cutover_01",
        outbox_seq: 109,
        replayed: false,
      });
    });

    const client = createApiClient({ fetchImpl: fetchSpy });
    const res = await client.cutoverOwnership({
      kind_id: "net.dcim.Device",
      equals_filters: { site_id: SITE_ID_NYC },
      from_principal: "rcn_netbox",
      rationale: "NYC site brownfield handoff",
    });

    expect(seenBodies[0]).toEqual({
      kind_id: "net.dcim.Device",
      from_principal: "rcn_netbox",
      to_principal: "@marrow",
      mode: "transfer",
      plane: "intended",
      equals_filters: { site_id: SITE_ID_NYC },
      rationale: "NYC site brownfield handoff",
    });
    expect(res).toEqual({
      mode: "transfer",
      kind_id: "net.dcim.Device",
      from_principal: "rcn_netbox",
      to_principal: "@marrow",
      affected_entities: 2,
      affected_fields: 6,
      snapshot_seq: 21,
      snapshot_id: "0@21",
      provenance_id: "prv_cutover_01",
      outbox_seq: 109,
      replayed: false,
    });
    expect(formatOwnershipCutoverSummary(res)).toBe(
      "Transferred 6 fields across 2 entities to @marrow.",
    );
  });
});

describe("(b) TypedFormDrawer @marrow local authority unlock vs external owner lock", () => {
  it("locks rcn_netbox fields read-only (disabling empty no-op submit and offering Cut Over Ownership) while unlocking @marrow fields for human editing", async () => {
    const submittedPayloads: Array<Record<string, unknown>> = [];
    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/v1/branches/55/mutations") && init?.method === "POST") {
        const body = JSON.parse(String(init.body ?? "{}")) as Record<
          string,
          unknown
        >;
        submittedPayloads.push(body);
        return jsonResponse({
          branch_id: 55,
          snapshot_seq: 3,
          snapshot_id: "55@3",
          provenance_id: "prv_edit_01",
        });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const onRequestCutover = vi.fn();
    const onCommitted = vi.fn();
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    // 1. All editable Intended fields locked by rcn_netbox -> inputs disabled, submit disabled, Cut Over Ownership button rendered.
    await act(async () => {
      root.render(
        <TypedFormDrawer
          open
          branch={WORK_BRANCH_55}
          kind={DEVICE_KIND}
          existingEntity={NETBOX_LOCKED_DEVICE}
          principal={HUMAN_OPERATOR}
          onRequestCutover={onRequestCutover}
          onClose={() => undefined}
          onCommitted={onCommitted}
        />,
      );
    });
    await flushEffects();

    const findInputByLabel = (prefix: string): HTMLInputElement => {
      const label = Array.from(host.querySelectorAll("label")).find((el) =>
        (el.textContent ?? "").startsWith(prefix),
      );
      expect(label, `Missing label for ${prefix}`).toBeDefined();
      const id = label!.getAttribute("for")!;
      return document.getElementById(id) as HTMLInputElement;
    };

    expect(findInputByLabel("hostname").disabled).toBe(true);
    expect(findInputByLabel("site_id").disabled).toBe(true);
    expect(findInputByLabel("asn").disabled).toBe(true);
    expect(host.textContent).toContain("Owner: rcn_netbox");

    const submitBtnLocked = host.querySelector(
      'button[type="submit"]',
    ) as HTMLButtonElement;
    expect(submitBtnLocked.disabled).toBe(true);

    const cutoverBannerBtn = Array.from(
      host.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "Cut Over Ownership");
    expect(cutoverBannerBtn).toBeDefined();
    await act(async () => {
      cutoverBannerBtn?.click();
    });
    expect(onRequestCutover).toHaveBeenCalledWith(
      NETBOX_LOCKED_DEVICE,
      "rcn_netbox",
    );

    // 2. Fields owned by "@marrow" -> unlocked for human operator editing and submitted cleanly!
    await act(async () => {
      root.render(
        <TypedFormDrawer
          open
          branch={WORK_BRANCH_55}
          kind={DEVICE_KIND}
          existingEntity={MARROW_UNLOCKED_DEVICE}
          principal={HUMAN_OPERATOR}
          onRequestCutover={onRequestCutover}
          onClose={() => undefined}
          onCommitted={onCommitted}
        />,
      );
    });
    await flushEffects();

    const hostnameInput = findInputByLabel("hostname");
    const siteInput = findInputByLabel("site_id");
    const asnInput = findInputByLabel("asn");

    expect(hostnameInput.disabled).toBe(false);
    expect(siteInput.disabled).toBe(false);
    expect(asnInput.disabled).toBe(false);
    expect(host.textContent).not.toContain("Owner: @marrow");

    const submitBtnUnlocked = host.querySelector(
      'button[type="submit"]',
    ) as HTMLButtonElement;
    expect(submitBtnUnlocked.disabled).toBe(false);

    await act(async () => {
      setNativeInputValue(hostnameInput, "nyc-leaf-01-cutover");
      setNativeInputValue(asnInput, "65199");
    });

    const form = host.querySelector("form") as HTMLFormElement;
    await act(async () => {
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    expect(submittedPayloads).toHaveLength(1);
    expect(submittedPayloads[0]).toEqual({
      entities: [
        {
          op: "update",
          kind_id: "net.dcim.Device",
          entity_id: DEVICE_ENTITY_ID,
          namespace_id: "default",
          plane: "intended",
          fields: {
            hostname: "nyc-leaf-01-cutover",
            site_id: SITE_ID_NYC,
            asn: 65199,
          },
        },
      ],
    });
    expect(onCommitted).toHaveBeenCalledWith(55);

    await act(async () => {
      root.unmount();
    });
  });
});

describe("(c) EntityDetailView, ListView, AppShell & OwnershipCutoverDrawer per-Entity + per-Site cutover and axe-core WCAG AA", () => {
  it("opens OwnershipCutoverDrawer from EntityDetailView (per-Entity) and ListView (per-Site equals_filters) and displays StatusBanner in AppShell", async () => {
    const cutoverRequests: OwnershipCutoverInput[] = [];
    let cutoverDone = false;

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";

      if (url.endsWith("/v1/ui/bootstrap")) {
        return jsonResponse({
          layers: ["core"],
          theme: { color_scheme: "light", density: "default", tokens: {} },
          views: { kinds: {} },
          plugins: [],
          packs: [{ id: "net.dcim", version: "1.2.0", source: "builtin" }],
          disabled: [],
          principal: HUMAN_OPERATOR,
          kinds: [DEVICE_KIND],
        });
      }
      if (url.endsWith("/v1/branches")) {
        return jsonResponse({ branches: [MAIN_BRANCH, WORK_BRANCH_55] });
      }
      if (url.endsWith("/v1/kinds")) {
        return jsonResponse({
          kinds: [
            {
              kind_id: "net.dcim.Device",
              pack_id: "net.dcim",
              kind_name: "Device",
              schema_bundle_id: "bundle_dcim_v1",
              storage_epoch: 1,
              spec_table: "m_device_spec",
              obs_table: "m_device_obs",
              spec_columns: ["hostname", "site_id", "asn"],
              obs_columns: ["hostname", "oper_status"],
            },
          ],
        });
      }
      if (url.includes("/v1/branches/") && url.includes("/drift")) {
        return jsonResponse({ branch_id: 0, items: [], truncated: false });
      }
      if (url.includes("/v1/branches/") && url.includes("/entities?")) {
        return jsonResponse({
          snapshot_id: "0@20",
          snapshot_seq: 20,
          items: [cutoverDone ? MARROW_UNLOCKED_DEVICE : NETBOX_LOCKED_DEVICE],
          next_cursor: null,
          truncated: false,
          scanned_rows: 1,
        });
      }
      if (url.includes(`/entities/net.dcim.Device/${DEVICE_ENTITY_ID}`)) {
        return jsonResponse(
          cutoverDone ? MARROW_UNLOCKED_DEVICE : NETBOX_LOCKED_DEVICE,
        );
      }
      if (url.endsWith("/v1/ownership/cutover") && method === "POST") {
        const parsed = JSON.parse(
          String(init?.body ?? "{}"),
        ) as OwnershipCutoverInput;
        cutoverRequests.push(parsed);
        cutoverDone = true;
        const response: OwnershipCutoverResponse = {
          mode: "transfer",
          kind_id: parsed.kind_id,
          from_principal: parsed.from_principal,
          to_principal: parsed.to_principal ?? "@marrow",
          affected_entities: parsed.entity_ids ? 1 : 3,
          affected_fields: parsed.entity_ids ? 2 : 9,
          snapshot_seq: 21,
          snapshot_id: "0@21",
          provenance_id: "prv_cutover_site",
          outbox_seq: 200,
          replayed: false,
        };
        return jsonResponse(response);
      }
      if (url.endsWith("/v1/ui/context")) {
        return jsonResponse({ ok: true });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    // First verify EntityDetailView single-entity cutover with subset field toggle
    const detailHost = document.createElement("div");
    document.body.appendChild(detailHost);
    const detailRoot = createRoot(detailHost);
    let capturedEntityCutover: {
      entity: EntityRecord;
      fromPrincipal: string;
    } | null = null;

    await act(async () => {
      detailRoot.render(
        <EntityDetailView
          branch={WORK_BRANCH_55}
          entity={NETBOX_LOCKED_DEVICE}
          kind={DEVICE_KIND}
          allKinds={[DEVICE_KIND]}
          driftItems={[]}
          principal={HUMAN_OPERATOR}
          onBackToList={() => undefined}
          onEditEntity={() => undefined}
          onEditSidecarAspect={() => undefined}
          onAdoptDrift={() => undefined}
          onOpenRelations={() => undefined}
          onCutoverOwnership={(entity, fromPrincipal) => {
            capturedEntityCutover = { entity, fromPrincipal };
          }}
          onError={() => undefined}
          refreshTick={0}
        />,
      );
    });
    await flushEffects();

    const entityCutoverBtn = Array.from(
      detailHost.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "Cut Over Ownership");
    expect(entityCutoverBtn).toBeDefined();
    await act(async () => {
      entityCutoverBtn?.click();
    });
    expect(capturedEntityCutover).toEqual({
      entity: NETBOX_LOCKED_DEVICE,
      fromPrincipal: "rcn_netbox",
    });

    const completedResponses: OwnershipCutoverResponse[] = [];
    await act(async () => {
      detailRoot.render(
        <OwnershipCutoverDrawer
          open
          kind={DEVICE_KIND}
          targetEntity={NETBOX_LOCKED_DEVICE}
          initialFromPrincipal="rcn_netbox"
          principal={HUMAN_OPERATOR}
          onClose={() => undefined}
          onCutoverComplete={(res) => completedResponses.push(res)}
        />,
      );
    });
    await flushEffects();

    expect(detailHost.textContent).toContain(
      "Blocks external reconciler overwrites while unlocking Marrow Branch Proposals.",
    );

    // Uncheck "site_id" so only ["hostname", "asn"] are cut over for this Entity
    const siteCheckboxLabel = Array.from(
      detailHost.querySelectorAll("label"),
    ).find((l) => l.textContent?.trim() === "site_id");
    expect(siteCheckboxLabel).toBeDefined();
    const siteCheckbox = document.getElementById(
      siteCheckboxLabel!.getAttribute("for")!,
    ) as HTMLInputElement;
    await act(async () => {
      siteCheckbox.click();
    });

    const singleForm = detailHost.querySelector("form") as HTMLFormElement;
    await act(async () => {
      singleForm.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    expect(cutoverRequests[0]).toEqual({
      kind_id: "net.dcim.Device",
      namespace_id: "default",
      entity_ids: [DEVICE_ENTITY_ID],
      fields: ["hostname", "asn"],
      plane: "intended",
      mode: "transfer",
      from_principal: "rcn_netbox",
      to_principal: "@marrow",
    });
    expect(completedResponses).toHaveLength(1);

    await act(async () => {
      detailRoot.unmount();
    });
    detailHost.remove();

    // Next verify full AppShell: ListView eq.site_id filter -> Cut Over Ownership -> StatusBanner tone="ok"
    cutoverDone = false;
    window.history.replaceState(null, "", "/");
    const shellHost = document.createElement("div");
    document.body.appendChild(shellHost);
    const shellRoot = createRoot(shellHost);

    await act(async () => {
      shellRoot.render(
        <AppShell layoutPersistence={createLayoutPersistence(null)} />,
      );
    });
    await flushEffects();
    await flushEffects();

    // Verify CommandBar includes "Cut Over Field Ownership"
    const cmdBarBtn = shellHost.querySelector(
      'button[aria-label="Open Command Bar"]',
    ) as HTMLButtonElement;
    expect(cmdBarBtn).not.toBeNull();
    await act(async () => {
      cmdBarBtn.click();
    });
    await flushEffects();
    expect(shellHost.textContent).toContain("Cut Over Field Ownership");
    await act(async () => {
      window.dispatchEvent(
        new KeyboardEvent("keydown", { key: "Escape", bubbles: true }),
      );
    });
    await flushEffects();

    // Apply eq.site_id filter in ListView
    const filterForm = shellHost.querySelector(
      "form.marrow-filter-bar",
    ) as HTMLFormElement;
    expect(filterForm).not.toBeNull();
    const filterSelect = filterForm.querySelector(
      "select",
    ) as HTMLSelectElement;
    const filterInput = filterForm.querySelector("input") as HTMLInputElement;

    await act(async () => {
      setNativeInputValue(filterSelect, "site_id");
      setNativeInputValue(filterInput, SITE_ID_NYC);
    });
    await act(async () => {
      filterForm.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    const listCutoverBtn = Array.from(
      shellHost.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "Cut Over Ownership");
    expect(listCutoverBtn).toBeDefined();
    await act(async () => {
      listCutoverBtn?.click();
    });
    await flushEffects();

    expect(shellHost.textContent).toContain(`eq.site_id=${SITE_ID_NYC}`);
    const targetSelect = shellHost.querySelector(
      'select[aria-label="Authority Target"]',
    ) as HTMLSelectElement;
    expect(targetSelect).not.toBeNull();
    expect(targetSelect.value).toBe("transfer_marrow");

    const executeBtn = Array.from(
      shellHost.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "Execute Cutover");
    expect(executeBtn).toBeDefined();

    const drawerForm = executeBtn!.closest("form") as HTMLFormElement;
    await act(async () => {
      drawerForm.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();
    await flushEffects();

    expect(cutoverRequests[1]).toEqual({
      kind_id: "net.dcim.Device",
      equals_filters: { site_id: SITE_ID_NYC },
      plane: "intended",
      mode: "transfer",
      from_principal: "rcn_netbox",
      to_principal: "@marrow",
    });

    const okBanner = shellHost.querySelector(
      '.marrow-status-banner[data-tone="ok"]',
    );
    expect(okBanner).not.toBeNull();
    expect(okBanner?.textContent).toContain(
      "Transferred 9 fields across 3 entities to @marrow.",
    );

    await act(async () => {
      shellRoot.unmount();
    });
  });

  it("passes axe-core and WCAG AA contrast (>= 4.5:1) in both light and dark themes", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn<typeof fetch>(async () =>
        jsonResponse({
          snapshot_id: "55@2",
          snapshot_seq: 2,
          items: [NETBOX_LOCKED_DEVICE],
          next_cursor: null,
          truncated: false,
          scanned_rows: 1,
        }),
      ),
    );

    for (const theme of ["light", "dark"] as const) {
      document.documentElement.setAttribute("data-theme", theme);
      document.documentElement.setAttribute("data-density", "default");

      const host = document.createElement("main");
      host.setAttribute("aria-label", `Ownership Cutover Audit (${theme})`);
      document.body.appendChild(host);
      const root = createRoot(host);

      await act(async () => {
        root.render(
          <div>
            <h1>Brownfield Ownership Cutover Views</h1>
            <ListView
              branch={WORK_BRANCH_55}
              kind={DEVICE_KIND}
              fallbackKind={null}
              driftItems={[]}
              selectedRowIndex={0}
              onSelectRowIndex={() => undefined}
              onInspectEntity={() => undefined}
              onCreateEntity={() => undefined}
              onCutoverKindOwnership={() => undefined}
              onError={() => undefined}
              refreshTick={0}
            />
            <EntityDetailView
              branch={WORK_BRANCH_55}
              entity={NETBOX_LOCKED_DEVICE}
              kind={DEVICE_KIND}
              allKinds={[DEVICE_KIND]}
              driftItems={[]}
              principal={HUMAN_OPERATOR}
              onBackToList={() => undefined}
              onEditEntity={() => undefined}
              onEditSidecarAspect={() => undefined}
              onAdoptDrift={() => undefined}
              onOpenRelations={() => undefined}
              onCutoverOwnership={() => undefined}
              onError={() => undefined}
              refreshTick={0}
            />
            <OwnershipCutoverDrawer
              open
              kind={DEVICE_KIND}
              targetEntity={NETBOX_LOCKED_DEVICE}
              initialFromPrincipal="rcn_netbox"
              principal={HUMAN_OPERATOR}
              onClose={() => undefined}
              onCutoverComplete={() => undefined}
            />
          </div>,
        );
      });
      await flushEffects();

      assertRenderedContrast(host, theme);

      const axeResults = await axe.run(host, {
        rules: {
          "color-contrast": { enabled: true },
        },
      });
      expect(axeResults.violations).toEqual([]);

      await act(async () => {
        root.unmount();
      });
      host.remove();
    }
  });
});

describe("(d) BranchDiffView Required vs Advisory tags, Refresh Checks, bounded 3s pending auto-poll, and EXTERNAL_CHECK_BLOCKED", () => {
  it("formats EXTERNAL_CHECK_BLOCKED with exact ASD-STE100 microcopy", () => {
    expect(formatApiError({ code: "EXTERNAL_CHECK_BLOCKED" })).toBe(
      "EXTERNAL_CHECK_BLOCKED: Required external proposal checks have not passed on the current Snapshot.",
    );
  });

  it("renders Required vs Advisory tags, refreshes checks on demand, and auto-polls every 3000 ms strictly while a check is pending", async () => {
    vi.useFakeTimers();
    let checkFetchCount = 0;

    const fetchMock = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.includes("/v1/branches/55/diff")) {
        return jsonResponse({
          source_branch_id: 55,
          target_branch_id: 0,
          base_snapshot_seq: 20,
          source_snapshot_id: "55@2",
          target_snapshot_id: "0@20",
          mutations: [
            {
              kind_id: "net.dcim.Device",
              entity_id: DEVICE_ENTITY_ID,
              op: "update",
              plane: "intended",
              before: { asn: 65101 },
              after: { asn: 65199 },
              changed_fields: ["asn"],
            },
          ],
        });
      }
      if (
        url.includes("/v1/branches/55/validate-merge") &&
        init?.method === "POST"
      ) {
        return jsonResponse({
          mergeable: true,
          status: "clean",
          conflicts: [],
        });
      }
      if (url.includes("/v1/branches/55/proposal")) {
        return jsonResponse({
          proposal_id: "prop_55_cutover",
          branch_id: 55,
          target_branch_id: 0,
          snapshot_id: "55@2",
          author_principal: "usr_netops_alice",
          status: "open",
        });
      }
      if (url.includes("/v1/proposals/prop_55_cutover/checks")) {
        checkFetchCount += 1;
        const reqStatus = checkFetchCount >= 2 ? "pass" : "pending";
        return jsonResponse({
          proposal_id: "prop_55_cutover",
          current_snapshot_id: "55@2",
          items: [
            {
              check_id: "chk_netbox_req",
              proposal_id: "prop_55_cutover",
              snapshot_id: "55@2",
              producer_principal: "rcn_netbox",
              name: "netbox-shadow-verify",
              status: reqStatus,
              required_for_merge: true,
              summary:
                reqStatus === "pass"
                  ? "Verified against NetBox staging."
                  : "Running NetBox shadow dry-run.",
              reported_at: "2026-12-25T19:00:00Z",
            },
            {
              check_id: "chk_telemetry_adv",
              proposal_id: "prop_55_cutover",
              snapshot_id: "55@2",
              producer_principal: "rcn_capacity",
              name: "rack-power-budget",
              status: "fail",
              required_for_merge: false,
              summary: "Rack at 82% power threshold.",
              reported_at: "2026-12-25T19:00:01Z",
            },
          ],
        });
      }
      return jsonResponse({});
    });
    vi.stubGlobal("fetch", fetchMock);

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    await act(async () => {
      root.render(
        <BranchDiffView
          branch={WORK_BRANCH_55}
          branches={[MAIN_BRANCH, WORK_BRANCH_55]}
          principal={HUMAN_OPERATOR}
          onSelectBranch={() => undefined}
          onOpenProvenance={() => undefined}
          onMutated={() => undefined}
          onError={() => undefined}
          refreshTick={0}
        />,
      );
    });
    await flushEffects();

    // Initial load fetched checks once: 1 Required (Pending) + 1 Advisory (Fail)
    expect(checkFetchCount).toBe(1);
    const tags = Array.from(host.querySelectorAll(".marrow-brand-tag")).map(
      (el) => el.textContent,
    );
    expect(tags).toContain("Required");
    expect(tags).toContain("Advisory");
    expect(host.textContent).toContain("Pending");

    // Merge to main is blocked while Required check is Pending
    const findMergeBtn = (): HTMLButtonElement | undefined =>
      Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find(
        (b) => b.textContent === "Apply to Production",
      );
    expect(findMergeBtn()?.disabled).toBe(true);

    // Advance 3000 ms -> bounded poll fires once and transitions pending -> pass!
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3000);
    });
    await flushEffects();

    expect(checkFetchCount).toBe(2);
    expect(host.textContent).toContain("Pass");
    // Advisory fail does NOT block merge once Required check passes!
    expect(findMergeBtn()?.disabled).toBe(false);

    // Advance another 9000 ms -> zero extra polling once no check is pending!
    await act(async () => {
      await vi.advanceTimersByTimeAsync(9000);
    });
    await flushEffects();
    expect(checkFetchCount).toBe(2);

    // Clicking "Refresh Checks" explicitly triggers an immediate check refresh
    const refreshBtn = Array.from(
      host.querySelectorAll<HTMLButtonElement>("button"),
    ).find((b) => b.textContent === "Refresh Checks");
    expect(refreshBtn).toBeDefined();
    await act(async () => {
      refreshBtn?.click();
    });
    await flushEffects();
    expect(checkFetchCount).toBe(3);

    await act(async () => {
      root.unmount();
    });
  });
});
