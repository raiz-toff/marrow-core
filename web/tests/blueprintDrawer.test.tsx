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
import { MarrowApiError } from "../src/api/errors";
import type {
  BlueprintDescriptor,
  BranchRecord,
  EntityListPage,
  EntityRecord,
  ExpandBlueprintInput,
  ExpandBlueprintResponse,
  KindDescriptor,
  ListEntitiesParams,
} from "../src/api/types";

const apiMocks = vi.hoisted(() => ({
  listEntities: vi.fn<
    (branchId: number, params: ListEntitiesParams) => Promise<EntityListPage>
  >(),
  getEntity: vi.fn<
    (
      branchId: number,
      kindId: string,
      entityId: string,
      snapshotSeq?: number,
    ) => Promise<EntityRecord>
  >(),
  createBranch: vi.fn<
    (input: { name: string; from_branch_id?: number }) => Promise<BranchRecord>
  >(),
  expandBlueprint: vi.fn<
    (
      branchId: number,
      input: ExpandBlueprintInput,
    ) => Promise<ExpandBlueprintResponse>
  >(),
}));

vi.mock("../src/api/client", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../src/api/client")>();
  return {
    ...actual,
    listEntities: apiMocks.listEntities,
    getEntity: apiMocks.getEntity,
    createBranch: apiMocks.createBranch,
    expandBlueprint: apiMocks.expandBlueprint,
  };
});

import {
  clearBearerToken,
  createApiClient,
  normalizeBootstrapPayload,
  normalizeEntityRecord,
  setBearerToken,
} from "../src/api/client";
import { AppShell } from "../src/shell/AppShell";
import { BlueprintExpandDrawer } from "../src/views/BlueprintExpandDrawer";
import { EntityDetailView } from "../src/views/EntityDetailView";
import { ListView } from "../src/views/ListView";

interface NodeFs {
  readFileSync(filePath: string, encoding: "utf8"): string;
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
  minChecked = 10,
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
  head_snapshot_seq: 18,
  last_snapshot_seq: 18,
  last_intended_seq: 18,
  last_observed_seq: 18,
  pinned_schema_bundle_id: "bundle_dcim_v1",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "0@18",
};

const STAGING_BRANCH: BranchRecord = {
  ...MAIN_BRANCH,
  branch_id: 91,
  name: "stage-bp-tor-switch-48p",
  parent_branch_id: 0,
  base_snapshot_seq: 18,
  head_snapshot_seq: 18,
  last_snapshot_seq: 18,
  snapshot_id: "91@18",
};

const DEVICE_KIND: KindDescriptor = {
  kind_id: "net.dcim.Device",
  pack_id: "net.dcim",
  name: "Device",
  fields: [
    { name: "slug", type: "string", plane: "paired", required: true },
    { name: "rack_id", type: "entity_ref", plane: "intended", required: true },
    { name: "asn", type: "int", plane: "intended", required: true },
  ],
  ui_hints: {
    display_field: "slug",
    list_columns: ["slug", "rack_id", "asn"],
  },
};

const RACK_KIND: KindDescriptor = {
  kind_id: "net.dcim.Rack",
  pack_id: "net.dcim",
  name: "Rack",
  fields: [{ name: "slug", type: "string", plane: "intended", required: true }],
};

const TOR_BLUEPRINT_48P: BlueprintDescriptor = {
  id: "tor_switch_48p",
  pack_id: "net.dcim",
  pack_version: "1.2.0",
  template_origin_ref: "net.dcim@1.2.0#tor_switch_48p",
  root_kind: "net.dcim.Device",
  params: [
    { name: "hostname", type: "string" },
    {
      name: "rack_id",
      type: "entity_ref",
      target_kind: "net.dcim.Rack",
    },
    { name: "u_span", type: "int4range" },
    { name: "asn", type: "int32" },
    {
      name: "mgmt_secret",
      type: "secret_ref",
      schemes: ["vault"],
    },
    { name: "tags", type: "list<string>" },
  ],
  emitted_kinds: [
    { kind_id: "net.dcim.Device", count: 1 },
    { kind_id: "net.dcim.RackUnitAllocation", count: 1 },
    { kind_id: "net.dcim.Interface", count: 48 },
  ],
  total_entities: 50,
};

const TOR_BLUEPRINT_24P: BlueprintDescriptor = {
  ...TOR_BLUEPRINT_48P,
  id: "tor_switch_24p",
  template_origin_ref: "net.dcim@1.2.0#tor_switch_24p",
  emitted_kinds: [
    { kind_id: "net.dcim.Device", count: 1 },
    { kind_id: "net.dcim.RackUnitAllocation", count: 1 },
    { kind_id: "net.dcim.Interface", count: 24 },
  ],
  total_entities: 26,
};

const RACK_ENTITY_A1: EntityRecord = {
  branch_id: 0,
  snapshot_id: "0@18",
  kind_id: "net.dcim.Rack",
  entity_id: "0195f3a0-0000-7000-8000-0000000000a1",
  intended: { slug: "rack-a1" },
  observed: null,
  untrusted_observed: false,
  untrusted_redacted: false,
};

const EXPANDED_DEVICE_ENTITY: EntityRecord = {
  branch_id: 91,
  snapshot_id: "91@19",
  kind_id: "net.dcim.Device",
  entity_id: "0195f3a0-0000-7000-8000-0000000000d1",
  template_origin_ref: "net.dcim@1.2.0#tor_switch_48p",
  intended: {
    slug: "tor-leaf-01",
    rack_id: RACK_ENTITY_A1.entity_id,
    asn: 65101,
  },
  observed: {
    slug: "tor-leaf-01",
  },
  untrusted_observed: true,
  untrusted_redacted: false,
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
  const tokensCss = fs.readFileSync(
    resolveFromTests("../src/styles/tokens.css"),
    "utf8",
  );
  const primitivesCss = fs.readFileSync(
    resolveFromTests("../src/styles/primitives.css"),
    "utf8",
  );
  const viewsCss = fs.readFileSync(
    resolveFromTests("../src/styles/views.css"),
    "utf8",
  );

  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-blueprint-test-styles", "true");
  styleEl.textContent = `${tokensCss}\n${primitivesCss}\n${viewsCss}`;
  document.head.appendChild(styleEl);
});

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  clearBearerToken();
  vi.restoreAllMocks();
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.removeAttribute("data-density");
});

describe("Blueprint wire normalization and client POST /v1/branches/{id}/blueprints", () => {
  it("normalizes bootstrap blueprints, entity template_origin_ref, diff template_origin_ref, and expandBlueprint", async () => {
    const boot = normalizeBootstrapPayload({
      layers: ["core"],
      theme: {},
      views: {},
      plugins: [],
      packs: [{ id: "net.dcim", version: "1.2.0", source: "builtin" }],
      disabled: [],
      blueprints: [TOR_BLUEPRINT_48P],
    });
    expect(boot.blueprints).toHaveLength(1);
    expect(boot.blueprints?.[0]?.template_origin_ref).toBe(
      "net.dcim@1.2.0#tor_switch_48p",
    );
    expect(boot.blueprints?.[0]?.total_entities).toBe(50);

    const entity = normalizeEntityRecord({
      branch_id: 91,
      snapshot_id: "91@19",
      kind_id: "net.dcim.Device",
      entity_id: EXPANDED_DEVICE_ENTITY.entity_id,
      template_origin_ref: "net.dcim@1.2.0#tor_switch_48p",
      intended: { slug: "tor-leaf-01" },
    });
    expect(entity.template_origin_ref).toBe("net.dcim@1.2.0#tor_switch_48p");

    const fetchSpy = vi.fn<typeof fetch>(async (input, init) => {
      const url = String(input);
      if (url.endsWith("/v1/branches/91/blueprints")) {
        expect(init?.method).toBe("POST");
        const body = JSON.parse(String(init?.body ?? "{}")) as Record<
          string,
          unknown
        >;
        expect(body).toEqual({
          blueprint_id: "tor_switch_48p",
          params: { hostname: "tor-leaf-01", asn: 65101 },
        });
        return new Response(
          JSON.stringify({
            branch_id: 91,
            blueprint_id: "tor_switch_48p",
            template_origin_ref: "net.dcim@1.2.0#tor_switch_48p",
            root_kind: "net.dcim.Device",
            root_entity_id: EXPANDED_DEVICE_ENTITY.entity_id,
            emitted_count: 50,
            aliases: { device: EXPANDED_DEVICE_ENTITY.entity_id },
            snapshot_id: "91@19",
            snapshot_seq: 19,
            provenance_id: "prv_bp_01",
          }),
          { status: 201 },
        );
      }
      if (url.includes("/v1/branches/91/diff")) {
        return new Response(
          JSON.stringify({
            source_branch_id: 91,
            target_branch_id: 0,
            base_snapshot_seq: 18,
            source_snapshot_id: "91@19",
            target_snapshot_id: "0@18",
            mutations: [
              {
                kind_id: "net.dcim.Device",
                entity_id: EXPANDED_DEVICE_ENTITY.entity_id,
                template_origin_ref: "net.dcim@1.2.0#tor_switch_48p",
                op: "create",
                after: { slug: "tor-leaf-01" },
              },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response("{}", { status: 404 });
    });

    const client = createApiClient({ fetchImpl: fetchSpy });
    const expanded = await client.expandBlueprint(91, {
      blueprint_id: "tor_switch_48p",
      params: { hostname: "tor-leaf-01", asn: 65101 },
    });
    expect(expanded.emitted_count).toBe(50);
    expect(expanded.root_entity_id).toBe(EXPANDED_DEVICE_ENTITY.entity_id);
    expect(expanded.template_origin_ref).toBe("net.dcim@1.2.0#tor_switch_48p");

    const diff = await client.getBranchDiff(91, 0);
    expect(diff.mutations[0]?.template_origin_ref).toBe(
      "net.dcim@1.2.0#tor_switch_48p",
    );
  });
});

describe("ListView Create from Blueprint button and eq.template_origin_ref filter", () => {
  it("shows Create from Blueprint only when a matching root_kind blueprint exists and filters by eq.template_origin_ref", async () => {
    apiMocks.listEntities.mockResolvedValue({
      snapshot_id: "0@18",
      snapshot_seq: 18,
      items: [EXPANDED_DEVICE_ENTITY],
      next_cursor: null,
      truncated: false,
      scanned_rows: 1,
    });

    const onCreateFromBlueprint = vi.fn();
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    // Non-matching kind (Rack) should NOT render "Create from Blueprint".
    await act(async () => {
      root.render(
        <ListView
          branch={MAIN_BRANCH}
          kind={RACK_KIND}
          fallbackKind={null}
          driftItems={[]}
          selectedRowIndex={0}
          onSelectRowIndex={() => undefined}
          onInspectEntity={() => undefined}
          onCreateEntity={() => undefined}
          blueprints={[TOR_BLUEPRINT_48P]}
          onCreateFromBlueprint={onCreateFromBlueprint}
          onError={() => undefined}
          refreshTick={0}
        />,
      );
    });
    await flushEffects();

    const rackButtons = Array.from(host.querySelectorAll("button")).map(
      (b) => b.textContent,
    );
    expect(rackButtons).toContain("Create Entity");
    expect(rackButtons).not.toContain("Create from Blueprint");

    // Matching kind (Device) MUST render "Create from Blueprint" and eq.template_origin_ref filter option.
    await act(async () => {
      root.render(
        <ListView
          branch={MAIN_BRANCH}
          kind={DEVICE_KIND}
          fallbackKind={null}
          driftItems={[]}
          selectedRowIndex={0}
          onSelectRowIndex={() => undefined}
          onInspectEntity={() => undefined}
          onCreateEntity={() => undefined}
          blueprints={[TOR_BLUEPRINT_48P]}
          onCreateFromBlueprint={onCreateFromBlueprint}
          onError={() => undefined}
          refreshTick={1}
        />,
      );
    });
    await flushEffects();

    const bpButton = Array.from(host.querySelectorAll("button")).find(
      (b) => b.textContent === "Create from Blueprint",
    );
    expect(bpButton).toBeDefined();
    await act(async () => {
      bpButton?.click();
    });
    expect(onCreateFromBlueprint).toHaveBeenCalledWith(TOR_BLUEPRINT_48P);

    const filterOptions = Array.from(
      host.querySelectorAll("form select option"),
    ).map((opt) => opt.textContent);
    expect(filterOptions).toContain("eq.template_origin_ref");

    const filterSelect = host.querySelector("form select") as HTMLSelectElement;
    const filterInput = host.querySelector("form input") as HTMLInputElement;
    const filterForm = host.querySelector("form") as HTMLFormElement;

    await act(async () => {
      setNativeInputValue(filterSelect, "template_origin_ref");
      setNativeInputValue(filterInput, "net.dcim@1.2.0#tor_switch_48p");
    });
    await act(async () => {
      filterForm.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    expect(apiMocks.listEntities).toHaveBeenLastCalledWith(
      0,
      expect.objectContaining({
        kind: "net.dcim.Device",
        equals: { template_origin_ref: "net.dcim@1.2.0#tor_switch_48p" },
      }),
    );

    await act(async () => {
      root.unmount();
    });
  });
});

describe("BlueprintExpandDrawer auto-staging branch, typed params, 422 witnesses, and EntityDetailView origin badge", () => {
  it("fetches entity_ref candidates, auto-branches from main, renders 422 Constraint Slot witnesses, and commits typed params", async () => {
    apiMocks.listEntities.mockResolvedValue({
      snapshot_id: "0@18",
      snapshot_seq: 18,
      items: [RACK_ENTITY_A1],
      next_cursor: null,
      truncated: false,
      scanned_rows: 1,
    });
    apiMocks.createBranch.mockResolvedValue(STAGING_BRANCH);

    // First expand call rejects with 422 range_non_overlapping Constraint Slot witness.
    apiMocks.expandBlueprint
      .mockRejectedValueOnce(
        new MarrowApiError(422, {
          code: "CONSTRAINT_VIOLATION",
          constraint_kind: "range_non_overlapping",
          field: "u_span",
          fix_hint: "Choose a free rack unit range such as [10,12)",
          witness: {
            colliding_entity_id: "0195f3a0-0000-7000-8000-0000000000c9",
            free_gaps_hint: ["[10,12)", "[14,42)"],
          },
        }),
      )
      .mockResolvedValueOnce({
        branch_id: 91,
        blueprint_id: "tor_switch_48p",
        template_origin_ref: "net.dcim@1.2.0#tor_switch_48p",
        root_kind: "net.dcim.Device",
        root_entity_id: EXPANDED_DEVICE_ENTITY.entity_id,
        emitted_count: 50,
        aliases: { root: EXPANDED_DEVICE_ENTITY.entity_id },
        snapshot_id: "91@19",
        snapshot_seq: 19,
        provenance_id: "prv_bp_02",
      });

    const onClose = vi.fn();
    const onCommitted = vi.fn();
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    await act(async () => {
      root.render(
        <BlueprintExpandDrawer
          open
          branch={MAIN_BRANCH}
          blueprints={[TOR_BLUEPRINT_48P, TOR_BLUEPRINT_24P]}
          rootKindId="net.dcim.Device"
          initialBlueprintId="tor_switch_48p"
          onClose={onClose}
          onCommitted={onCommitted}
        />,
      );
    });
    await flushEffects();

    // Verify main branch auto-staging notice, selector, summary, and breakdown badges.
    expect(host.textContent).toContain(
      "Branch main rejects direct writes. Submitting creates a staging Branch automatically.",
    );
    expect(host.textContent).toContain("Emits 50 Intended Entities atomically");
    expect(host.textContent).toContain("1 net.dcim.Device");
    expect(host.textContent).toContain("1 net.dcim.RackUnitAllocation");
    expect(host.textContent).toContain("48 net.dcim.Interface");
    expect(host.textContent).toContain("net.dcim@1.2.0#tor_switch_48p");

    const bpSelect = host.querySelector(
      'select[aria-label="Blueprint"]',
    ) as HTMLSelectElement;
    expect(bpSelect).not.toBeNull();
    expect(bpSelect.value).toBe("tor_switch_48p");

    // Verify listEntities was queried for param.target_kind ("net.dcim.Rack").
    expect(apiMocks.listEntities).toHaveBeenCalledWith(0, {
      kind: "net.dcim.Rack",
      limit: 100,
    });

    const findControlByLabel = (prefix: string): HTMLElement => {
      const label = Array.from(host.querySelectorAll("label")).find((el) =>
        (el.textContent ?? "").startsWith(prefix),
      );
      expect(label, `Missing label for ${prefix}`).toBeDefined();
      const targetId = label!.getAttribute("for");
      expect(targetId).toBeTruthy();
      const control = document.getElementById(targetId!);
      expect(control, `Missing control for ${prefix}`).not.toBeNull();
      return control!;
    };

    const hostnameInput = findControlByLabel("hostname") as HTMLInputElement;
    const rackSelect = findControlByLabel("rack_id") as HTMLSelectElement;
    const uSpanInput = findControlByLabel("u_span") as HTMLInputElement;
    const asnInput = findControlByLabel("asn") as HTMLInputElement;
    const secretInput = findControlByLabel("mgmt_secret") as HTMLInputElement;
    const tagsInput = findControlByLabel("tags") as HTMLInputElement;

    expect(rackSelect.tagName).toBe("SELECT");
    expect(secretInput.placeholder).toBe("vault://ops/device/secret");

    await act(async () => {
      setNativeInputValue(hostnameInput, "  tor-leaf-01  ");
      setNativeInputValue(rackSelect, RACK_ENTITY_A1.entity_id);
      setNativeInputValue(uSpanInput, "[1,3)");
      setNativeInputValue(asnInput, "65101");
      setNativeInputValue(secretInput, "vault://ops/device/tor-leaf-01");
      setNativeInputValue(tagsInput, "leaf, prod");
    });

    const form = host.querySelector("form") as HTMLFormElement;
    await act(async () => {
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    // Auto-branch ran once and expandBlueprint received coerced typed parameters.
    expect(apiMocks.createBranch).toHaveBeenCalledTimes(1);
    expect(apiMocks.createBranch).toHaveBeenCalledWith(
      expect.objectContaining({ from_branch_id: 0 }),
    );
    expect(apiMocks.expandBlueprint).toHaveBeenCalledWith(91, {
      blueprint_id: "tor_switch_48p",
      params: {
        hostname: "tor-leaf-01",
        rack_id: RACK_ENTITY_A1.entity_id,
        u_span: "[1,3)",
        asn: 65101,
        mgmt_secret: "vault://ops/device/tor-leaf-01",
        tags: ["leaf", "prod"],
      },
    });

    // 422 witness box renders colliding_entity_id, free_gaps_hint, and fix_hint.
    const witnessBox = host.querySelector(".marrow-witness-box");
    expect(witnessBox).not.toBeNull();
    expect(witnessBox?.textContent).toContain(
      "0195f3a0-0000-7000-8000-0000000000c9",
    );
    expect(witnessBox?.textContent).toContain("[10,12)");
    expect(witnessBox?.textContent).toContain("[14,42)");
    expect(witnessBox?.textContent).toContain(
      "Choose a free rack unit range such as [10,12)",
    );
    expect(onCommitted).not.toHaveBeenCalled();

    // Fix u_span to free gap [10,12) and resubmit; reuses staging branch 91 and commits.
    await act(async () => {
      setNativeInputValue(uSpanInput, "[10,12)");
    });
    await act(async () => {
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    expect(apiMocks.createBranch).toHaveBeenCalledTimes(1);
    expect(apiMocks.expandBlueprint).toHaveBeenLastCalledWith(
      91,
      expect.objectContaining({
        blueprint_id: "tor_switch_48p",
        params: expect.objectContaining({ u_span: "[10,12)", asn: 65101 }),
      }),
    );
    expect(onCommitted).toHaveBeenCalledWith(
      91,
      "net.dcim.Device",
      EXPANDED_DEVICE_ENTITY.entity_id,
    );
    expect(onClose).toHaveBeenCalledTimes(1);

    await act(async () => {
      root.unmount();
    });
  });

  it("renders read-only Blueprint Origin badge in EntityDetailView and passes axe-core + WCAG AA contrast in light and dark themes", async () => {
    apiMocks.listEntities.mockResolvedValue({
      snapshot_id: "91@19",
      snapshot_seq: 19,
      items: [RACK_ENTITY_A1],
      next_cursor: null,
      truncated: false,
      scanned_rows: 1,
    });

    for (const theme of ["light", "dark"] as const) {
      document.documentElement.setAttribute("data-theme", theme);
      document.documentElement.setAttribute("data-density", "default");

      const host = document.createElement("main");
      host.setAttribute("aria-label", `Blueprint Views Audit (${theme})`);
      document.body.appendChild(host);
      const root = createRoot(host);

      await act(async () => {
        root.render(
          <div>
            <h1>Marrow Blueprint Expansion Views</h1>
            <EntityDetailView
              branch={STAGING_BRANCH}
              entity={EXPANDED_DEVICE_ENTITY}
              kind={DEVICE_KIND}
              allKinds={[DEVICE_KIND, RACK_KIND]}
              driftItems={[]}
              onBackToList={() => undefined}
              onEditEntity={() => undefined}
              onEditSidecarAspect={() => undefined}
              onAdoptDrift={() => undefined}
              onOpenRelations={() => undefined}
              onError={() => undefined}
              refreshTick={0}
            />
            <BlueprintExpandDrawer
              open
              branch={STAGING_BRANCH}
              blueprints={[TOR_BLUEPRINT_48P, TOR_BLUEPRINT_24P]}
              rootKindId="net.dcim.Device"
              initialBlueprintId="tor_switch_48p"
              onClose={() => undefined}
              onCommitted={() => undefined}
            />
          </div>,
        );
      });
      await flushEffects();

      const originBadge = host.querySelector('[aria-label="Blueprint Origin"]');
      expect(originBadge).not.toBeNull();
      expect(originBadge?.textContent).toContain("Blueprint Origin");
      expect(
        originBadge?.querySelector("code.marrow-code-uri")?.textContent,
      ).toBe("net.dcim@1.2.0#tor_switch_48p");

      const axeResults = await axe.run(host);
      expect(axeResults.violations).toEqual([]);
      assertRenderedContrast(host, theme, 15);

      await act(async () => {
        root.unmount();
      });
      host.remove();
    }
  });

  it("wires AppShell Create from Blueprint drawer, switches to staged branch on commit, and refreshes views", async () => {
    setBearerToken("v4.public.blueprint_shell_tok");

    let branchCreated = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/v1/ui/bootstrap")) {
        return new Response(
          JSON.stringify({
            layers: ["core"],
            theme: { color_scheme: "light", density: "default" },
            views: {},
            plugins: [],
            packs: [{ id: "net.dcim", version: "1.2.0", source: "builtin" }],
            disabled: [],
            principal: {
              principal_id: "usr_netops",
              principal_type: "human",
              can_revert_force: false,
            },
            kinds: [DEVICE_KIND, RACK_KIND],
            relations: [],
            blueprints: [TOR_BLUEPRINT_48P],
          }),
          { status: 200 },
        );
      }
      if (url.endsWith("/v1/branches")) {
        return new Response(
          JSON.stringify({
            branches: branchCreated
              ? [MAIN_BRANCH, STAGING_BRANCH]
              : [MAIN_BRANCH],
          }),
          { status: 200 },
        );
      }
      if (url.endsWith("/v1/kinds")) {
        return new Response(JSON.stringify({ kinds: [] }), { status: 200 });
      }
      if (url.includes("/drift")) {
        return new Response(JSON.stringify({ branch_id: 0, items: [] }), {
          status: 200,
        });
      }
      return new Response("{}", { status: 200 });
    });

    apiMocks.listEntities.mockImplementation(async (branchId, params) => {
      if (params.kind === "net.dcim.Rack") {
        return {
          snapshot_id: `${branchId}@18`,
          snapshot_seq: 18,
          items: [RACK_ENTITY_A1],
          next_cursor: null,
          truncated: false,
          scanned_rows: 1,
        };
      }
      return {
        snapshot_id: `${branchId}@19`,
        snapshot_seq: 19,
        items: branchId === 91 ? [EXPANDED_DEVICE_ENTITY] : [],
        next_cursor: null,
        truncated: false,
        scanned_rows: branchId === 91 ? 1 : 0,
      };
    });

    apiMocks.createBranch.mockImplementation(async () => {
      branchCreated = true;
      return STAGING_BRANCH;
    });

    apiMocks.expandBlueprint.mockResolvedValue({
      branch_id: 91,
      blueprint_id: "tor_switch_48p",
      template_origin_ref: "net.dcim@1.2.0#tor_switch_48p",
      root_kind: "net.dcim.Device",
      root_entity_id: EXPANDED_DEVICE_ENTITY.entity_id,
      emitted_count: 50,
      aliases: { root: EXPANDED_DEVICE_ENTITY.entity_id },
      snapshot_id: "91@19",
      snapshot_seq: 19,
      provenance_id: "prv_bp_shell",
    });

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    await act(async () => {
      root.render(<AppShell />);
    });
    await flushEffects();
    await flushEffects();

    const openBtn = Array.from(host.querySelectorAll("button")).find(
      (b) => b.textContent === "Create from Blueprint",
    );
    expect(openBtn).toBeDefined();

    await act(async () => {
      openBtn?.click();
    });
    await flushEffects();

    const overlayHost = host.querySelector(".marrow-overlay-host");
    expect(overlayHost).not.toBeNull();
    const dialog = overlayHost?.querySelector("dialog");
    expect(dialog).not.toBeNull();
    expect(dialog?.textContent).toContain(
      "Emits 50 Intended Entities atomically",
    );

    const findDialogControl = (prefix: string): HTMLElement => {
      const label = Array.from(dialog!.querySelectorAll("label")).find((el) =>
        (el.textContent ?? "").startsWith(prefix),
      );
      return document.getElementById(label!.getAttribute("for")!)!;
    };

    await act(async () => {
      setNativeInputValue(
        findDialogControl("hostname") as HTMLInputElement,
        "tor-leaf-01",
      );
      setNativeInputValue(
        findDialogControl("rack_id") as HTMLSelectElement,
        RACK_ENTITY_A1.entity_id,
      );
      setNativeInputValue(
        findDialogControl("u_span") as HTMLInputElement,
        "[10,12)",
      );
      setNativeInputValue(
        findDialogControl("asn") as HTMLInputElement,
        "65101",
      );
      setNativeInputValue(
        findDialogControl("mgmt_secret") as HTMLInputElement,
        "vault://ops/device/tor-leaf-01",
      );
      setNativeInputValue(
        findDialogControl("tags") as HTMLInputElement,
        "tor, leaf",
      );
    });

    const form = dialog!.querySelector("form") as HTMLFormElement;
    await act(async () => {
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();
    await flushEffects();

    // Drawer closed, active branch switched to staging branch 91, and newly emitted device is listed.
    expect(overlayHost?.querySelector("dialog")).toBeNull();
    expect(host.textContent).toContain("stage-bp-tor-switch-48p");
    expect(host.textContent).toContain("tor-leaf-01");

    await act(async () => {
      root.unmount();
    });
  });
});
