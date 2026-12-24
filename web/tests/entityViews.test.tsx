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
  BranchRecord,
  DriftRecord,
  EntityListPage,
  EntityMutationInput,
  EntityRecord,
  KindDescriptor,
  ListEntitiesParams,
  PoolAllocateInput,
  PrincipalSummary,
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
  commitMutations: vi.fn<
    (
      branchId: number,
      mutations: ReadonlyArray<EntityMutationInput>,
      rationale?: string,
    ) => Promise<unknown>
  >(),
  allocatePool: vi.fn<(input: PoolAllocateInput) => Promise<unknown>>(),
}));

vi.mock("../src/api/client", () => ({
  listEntities: apiMocks.listEntities,
  getEntity: apiMocks.getEntity,
  createBranch: apiMocks.createBranch,
  commitMutations: apiMocks.commitMutations,
  allocatePool: apiMocks.allocatePool,
}));

import { EntityDetailView } from "../src/views/EntityDetailView";
import { ListView } from "../src/views/ListView";
import { TypedFormDrawer } from "../src/views/TypedFormDrawer";
import {
  formatWithUnitSuffix,
  generateUuidV7,
  isValidSecretRefUri,
  resolveDefaultSort,
  resolveDisplayField,
  resolveFieldSections,
  resolveListColumns,
  resolveStatusDot,
} from "../src/views/schemaHints";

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
  expect(checkedCount).toBeGreaterThan(15);
}

const MAIN_BRANCH: BranchRecord = {
  branch_id: 0,
  name: "main",
  parent_branch_id: null,
  base_snapshot_seq: 0,
  head_snapshot_seq: 12,
  last_snapshot_seq: 12,
  last_intended_seq: 12,
  last_observed_seq: 12,
  pinned_schema_bundle_id: "bundle_v1",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "0@12",
};

const WORK_BRANCH: BranchRecord = {
  ...MAIN_BRANCH,
  branch_id: 42,
  name: "stage-bgp-01",
  parent_branch_id: 0,
  base_snapshot_seq: 12,
  head_snapshot_seq: 14,
  last_snapshot_seq: 14,
  snapshot_id: "42@14",
};

const OPERATOR_PRINCIPAL: PrincipalSummary = {
  principal_id: "usr_netops",
  principal_type: "human",
  can_revert_force: false,
};

const BGP_ASPECT_KIND: KindDescriptor = {
  kind_id: "routing.BgpPeerAuth",
  pack_id: "routing",
  name: "BgpPeerAuth",
  fields: [
    {
      name: "peer_id",
      type: "entity_ref",
      plane: "intended",
      required: true,
      target_kind: "routing.BgpPeer",
    },
    {
      name: "md5_key",
      type: "secret_ref",
      plane: "intended",
      required: true,
    },
    {
      name: "hold_seconds",
      type: "int",
      plane: "paired",
      required: true,
      min: 3,
      max: 3600,
    },
  ],
  ui_hints: {
    unit_suffix: {
      hold_seconds: "s",
    },
  },
};

const BGP_PEER_KIND: KindDescriptor = {
  kind_id: "routing.BgpPeer",
  pack_id: "routing",
  name: "BgpPeer",
  fields: [
    { name: "slug", type: "string", plane: "paired", required: true },
    {
      name: "state",
      type: "enum",
      plane: "paired",
      required: true,
      values: ["established", "connect", "down"],
    },
    { name: "prefix", type: "cidr", plane: "paired", required: true },
    {
      name: "mtu",
      type: "int",
      plane: "paired",
      required: true,
      bounds: [1280, 9216],
    },
    { name: "vlan_span", type: "int4range", plane: "intended", required: false },
    { name: "bfd_enabled", type: "bool", plane: "intended", required: false },
    {
      name: "auth_secret",
      type: "secret_ref",
      plane: "intended",
      required: false,
    },
    {
      name: "rx_prefixes",
      type: "int",
      plane: "observed",
      untrusted_observed: true,
    },
  ],
  constraints: [
    {
      id: "unique_peer_prefix",
      primitive: "cidr_non_overlapping",
      fields: ["prefix"],
      binding_id: 77,
    },
    {
      id: "unique_vlan_span",
      primitive: "range_non_overlapping",
      fields: ["vlan_span"],
      binding_id: 88,
    },
  ],
  ui_hints: {
    display_field: "slug",
    list_columns: ["slug", "state", "prefix", "mtu", "auth_secret"],
    field_sections: [
      {
        label: "Session Identity",
        fields: ["slug", "state", "prefix", "auth_secret"],
      },
      {
        label: "Transport & Telemetry",
        fields: ["mtu", "vlan_span", "bfd_enabled", "rx_prefixes"],
      },
    ],
    status_mapping: {
      established: "ok",
      connect: "warn",
      down: "error",
    },
    unit_suffix: {
      mtu: "B",
    },
    default_sort: {
      field: "slug",
      dir: "asc",
    },
  },
  sidecar_aspects: [
    {
      kind_id: "routing.BgpPeerAuth",
      pack_id: "routing",
      name: "BgpPeerAuth",
      join_field: "peer_id",
      constraint_id: "one_auth_per_peer",
    },
  ],
};

const SYNCED_ENTITY: EntityRecord = {
  branch_id: 0,
  snapshot_id: "0@12",
  namespace_id: "default",
  kind_id: "routing.BgpPeer",
  entity_id: "0195f3a0-0000-7000-8000-000000000001",
  intended: {
    slug: "edge-peer-01",
    state: "established",
    prefix: "10.10.0.0/24",
    mtu: 9000,
    vlan_span: "[100,110)",
    bfd_enabled: true,
    auth_secret: "vault://kv/net/bgp-01",
  },
  observed: {
    slug: "edge-peer-01",
    state: "established",
    prefix: "10.10.0.0/24",
    mtu: 9000,
    rx_prefixes: 420,
  },
  untrusted_observed: true,
  untrusted_redacted: false,
  managed_fields: {
    prefix: "rcn_ipam-sync",
  },
};

const DRIFTED_ENTITY: EntityRecord = {
  branch_id: 0,
  snapshot_id: "0@12",
  namespace_id: "default",
  kind_id: "routing.BgpPeer",
  entity_id: "0195f3a0-0000-7000-8000-000000000002",
  intended: {
    slug: "edge-peer-02",
    state: "established",
    prefix: "10.10.1.0/24",
    mtu: 9000,
    bfd_enabled: false,
  },
  observed: {
    slug: "edge-peer-02",
    state: "established",
    prefix: "10.10.1.0/24",
    mtu: 1500,
    rx_prefixes: 18,
  },
  untrusted_observed: true,
  untrusted_redacted: false,
};

const OPEN_DRIFT_MTU: DriftRecord = {
  drift_id: "drf_01",
  branch_id: 0,
  entity_id: DRIFTED_ENTITY.entity_id,
  kind_id: "routing.BgpPeer",
  field_name: "mtu",
  intended_value: 9000,
  observed_value: 1500,
  intended_snapshot_id: "0@12",
  observed_snapshot_id: "0@12",
  status: "open",
  severity: "warn",
  detected_snap_seq: 12,
  untrusted_observed: true,
  untrusted_redacted: false,
};

const ATTACHED_ASPECT_ENTITY: EntityRecord = {
  branch_id: 0,
  snapshot_id: "0@12",
  namespace_id: "default",
  kind_id: "routing.BgpPeerAuth",
  entity_id: "0195f3a0-0000-7000-8000-000000000099",
  intended: {
    peer_id: DRIFTED_ENTITY.entity_id,
    md5_key: "vault://kv/net/peer-02-md5",
    hold_seconds: 180,
  },
  observed: {
    hold_seconds: 90,
  },
  untrusted_observed: true,
  untrusted_redacted: false,
  managed_fields: {
    hold_seconds: "rcn_eos-telemetry",
  },
};

const ASPECT_OPEN_DRIFT: DriftRecord = {
  drift_id: "drf_aspect_01",
  branch_id: 0,
  entity_id: ATTACHED_ASPECT_ENTITY.entity_id,
  kind_id: "routing.BgpPeerAuth",
  field_name: "hold_seconds",
  intended_value: 180,
  observed_value: 90,
  intended_snapshot_id: "0@12",
  observed_snapshot_id: "0@12",
  status: "open",
  severity: "warn",
  detected_snap_seq: 12,
  untrusted_observed: true,
  untrusted_redacted: false,
};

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
  styleEl.setAttribute("data-marrow-entity-views-styles", "true");
  styleEl.textContent = `${tokensCss}\n${primitivesCss}\n${viewsCss}`;
  document.head.appendChild(styleEl);
});

beforeEach(() => {
  vi.clearAllMocks();
});

afterEach(() => {
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.removeAttribute("data-density");
});

describe("schemaHints closed 6-key ui_hints + KindViewOverride resolver", () => {
  it("resolves display_field, list_columns (<= 8), field_sections, status_mapping, unit_suffix, default_sort, secret_ref, and UUIDv7", () => {
    expect(resolveDisplayField(BGP_PEER_KIND)).toBe("slug");

    const fallbackSlugKind: KindDescriptor = {
      kind_id: "net.Vrf",
      pack_id: "net",
      name: "Vrf",
      fields: [
        { name: "name", type: "string", plane: "intended", required: true },
        { name: "slug", type: "string", plane: "intended", required: false },
        { name: "status", type: "string", plane: "observed", required: false },
        { name: "rd", type: "string", plane: "intended", required: true },
        { name: "asn", type: "int", plane: "intended", required: true },
        { name: "vni", type: "int", plane: "intended", required: true },
        { name: "table_id", type: "int", plane: "intended", required: true },
      ],
    };
    expect(resolveDisplayField(fallbackSlugKind)).toBe("slug");
    expect(resolveListColumns(fallbackSlugKind)).toEqual([
      "slug",
      "status",
      "name",
      "rd",
      "asn",
      "vni",
    ]);

    const tenColOverride = {
      list_columns: [
        "mtu",
        "prefix",
        "slug",
        "state",
        "vlan_span",
        "bfd_enabled",
        "auth_secret",
        "rx_prefixes",
        "entity_id",
      ],
      field_sections: ["Transport & Telemetry"],
      default_sort: { field: "mtu", dir: "desc" as const },
    };
    const cappedCols = resolveListColumns(BGP_PEER_KIND, tenColOverride);
    expect(cappedCols).toHaveLength(8);
    expect(cappedCols[0]).toBe("mtu");

    expect(
      resolveFieldSections(BGP_PEER_KIND, tenColOverride).map((s) => s.label),
    ).toEqual(["Transport & Telemetry"]);

    expect(
      resolveFieldSections(BGP_PEER_KIND, {
        field_sections: [{ label: "Custom Group", fields: ["slug", "mtu"] }],
      }),
    ).toEqual([{ label: "Custom Group", fields: ["slug", "mtu"] }]);

    expect(resolveFieldSections(fallbackSlugKind)).toEqual([
      { label: "Intended", fields: ["name", "slug", "rd", "asn", "vni", "table_id"] },
      { label: "Observed", fields: ["status"] },
    ]);

    expect(resolveStatusDot(BGP_PEER_KIND, "established")).toBe("ok");
    expect(resolveStatusDot(BGP_PEER_KIND, "connect")).toBe("drift");
    expect(resolveStatusDot(BGP_PEER_KIND, "down")).toBe("error");
    expect(resolveStatusDot(BGP_PEER_KIND, "unknown")).toBe("muted");

    expect(formatWithUnitSuffix(BGP_PEER_KIND, "mtu", 9000)).toBe("9000 B");
    expect(
      formatWithUnitSuffix({ speed: "1234567890" }, "speed", 100),
    ).toBe("100 12345678");

    expect(resolveDefaultSort(fallbackSlugKind)).toEqual({
      field: "entity_id",
      dir: "asc",
    });
    expect(resolveDefaultSort(BGP_PEER_KIND, tenColOverride)).toEqual({
      field: "mtu",
      dir: "desc",
    });

    expect(isValidSecretRefUri("vault://kv/prod/bgp_md5")).toBe(true);
    expect(isValidSecretRefUri("env://BGP_KEY_01")).toBe(true);
    expect(isValidSecretRefUri("sops://secrets/prod.yaml")).toBe(true);
    expect(isValidSecretRefUri("k8s-secret://net/bgp/md5")).toBe(true);
    expect(isValidSecretRefUri("plaintext-secret-password")).toBe(false);
    expect(isValidSecretRefUri("http://vault.internal/secret")).toBe(false);
    expect(isValidSecretRefUri(`vault://${"a".repeat(510)}`)).toBe(false);

    const uuid = generateUuidV7(1735000000000);
    expect(uuid).toMatch(
      /^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/,
    );
  });
});

describe("ListView visual noise discipline, eq.<field> filters, and keyset pagination", () => {
  it("renders quiet single-value rows when Intended == Observed and highlights inline divergence only on drifted fields", async () => {
    apiMocks.listEntities.mockImplementation(async (_branchId, params) => {
      if (params.cursor === "cur_page_2") {
        return {
          snapshot_id: "0@12",
          snapshot_seq: 12,
          items: [SYNCED_ENTITY],
          next_cursor: null,
          truncated: false,
          scanned_rows: 1,
        };
      }
      return {
        snapshot_id: "0@12",
        snapshot_seq: 12,
        items: [SYNCED_ENTITY, DRIFTED_ENTITY],
        next_cursor: "cur_page_2",
        truncated: true,
        scanned_rows: 500,
      };
    });

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    const onInspect = vi.fn();
    const onSelect = vi.fn();

    await act(async () => {
      root.render(
        <ListView
          branch={MAIN_BRANCH}
          kind={BGP_PEER_KIND}
          fallbackKind={null}
          driftItems={[OPEN_DRIFT_MTU]}
          selectedRowIndex={0}
          onSelectRowIndex={onSelect}
          onInspectEntity={onInspect}
          onCreateEntity={() => undefined}
          onError={() => undefined}
          refreshTick={0}
        />,
      );
    });
    await flushEffects();

    const rows = Array.from(host.querySelectorAll("tbody tr"));
    expect(rows).toHaveLength(2);

    const syncedRow = rows[0]!;
    const driftedRow = rows[1]!;

    // Quiet single-value discipline on synced row: zero inline divergence arrows.
    expect(syncedRow.querySelectorAll(".marrow-drift-inline")).toHaveLength(0);
    expect(syncedRow.textContent).toContain("edge-peer-01");
    expect(syncedRow.textContent).toContain("10.10.0.0/24");
    expect(syncedRow.textContent).toContain("9000 B");
    expect(syncedRow.textContent).toContain("vault://…/bgp-01");
    expect(syncedRow.textContent).toContain("In sync");

    // Drifted row: only mtu diverges inline (9000 B -> 1500 B); slug and prefix render once.
    const inlineDrifts = driftedRow.querySelectorAll(".marrow-drift-inline");
    expect(inlineDrifts).toHaveLength(1);
    expect(inlineDrifts[0]?.textContent).toContain("9000 B");
    expect(inlineDrifts[0]?.textContent).toContain("1500 B");
    expect(driftedRow.textContent).toContain("Drift");

    // Truncated ASD-STE100 banner is present.
    expect(host.textContent).toContain(
      "Showing 2 of >=500 items (scan cap). Filter results or load next page.",
    );

    // Filter select excludes secret_ref fields ("auth_secret").
    const filterOptions = Array.from(
      host.querySelectorAll("form select option"),
    ).map((opt) => opt.textContent);
    expect(filterOptions).toContain("eq.slug");
    expect(filterOptions).toContain("eq.mtu");
    expect(filterOptions).not.toContain("eq.auth_secret");

    // Pagination: click "Load next page".
    const nextBtn = Array.from(host.querySelectorAll("button")).find(
      (btn) => btn.textContent === "Load next page",
    );
    expect(nextBtn).toBeDefined();
    await act(async () => {
      nextBtn?.click();
    });
    await flushEffects();
    expect(apiMocks.listEntities).toHaveBeenLastCalledWith(
      0,
      expect.objectContaining({
        kind: "routing.BgpPeer",
        limit: 50,
        cursor: "cur_page_2",
      }),
    );

    // Apply eq.mtu=9000 filter and verify numeric coercion into equals.
    const filterSelect = host.querySelector(
      "form select",
    ) as HTMLSelectElement;
    const filterInput = host.querySelector(
      "form input",
    ) as HTMLInputElement;
    const filterForm = host.querySelector("form") as HTMLFormElement;

    await act(async () => {
      setNativeInputValue(filterSelect, "mtu");
      setNativeInputValue(filterInput, "9000");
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
        kind: "routing.BgpPeer",
        equals: { mtu: 9000 },
      }),
    );

    await act(async () => {
      root.unmount();
    });
  });
});

describe("EntityDetailView and SidecarAspectPanel dual-plane & 1:1 aspect hydration", () => {
  it("hydrates attached 1:1 Sidecar Aspects and handles empty attach, edit, and drift adopt callbacks", async () => {
    apiMocks.listEntities.mockResolvedValueOnce({
      snapshot_id: "0@12",
      snapshot_seq: 12,
      items: [ATTACHED_ASPECT_ENTITY],
      next_cursor: null,
      truncated: false,
      scanned_rows: 1,
    });
    apiMocks.getEntity.mockResolvedValueOnce(ATTACHED_ASPECT_ENTITY);

    const onEditEntity = vi.fn();
    const onEditSidecarAspect = vi.fn();
    const onAdoptDrift = vi.fn();
    const onOpenRelations = vi.fn();

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    await act(async () => {
      root.render(
        <EntityDetailView
          branch={MAIN_BRANCH}
          entity={DRIFTED_ENTITY}
          kind={BGP_PEER_KIND}
          allKinds={[BGP_PEER_KIND, BGP_ASPECT_KIND]}
          driftItems={[OPEN_DRIFT_MTU, ASPECT_OPEN_DRIFT]}
          principal={OPERATOR_PRINCIPAL}
          onBackToList={() => undefined}
          onEditEntity={onEditEntity}
          onEditSidecarAspect={onEditSidecarAspect}
          onAdoptDrift={onAdoptDrift}
          onOpenRelations={onOpenRelations}
          onError={() => undefined}
          refreshTick={0}
        />,
      );
    });
    await flushEffects();

    expect(apiMocks.listEntities).toHaveBeenCalledWith(0, {
      kind: "routing.BgpPeerAuth",
      namespaceId: "default",
      equals: { peer_id: DRIFTED_ENTITY.entity_id },
      limit: 2,
      maxScanRows: 5000,
    });
    expect(apiMocks.getEntity).toHaveBeenCalledWith(
      0,
      "routing.BgpPeerAuth",
      ATTACHED_ASPECT_ENTITY.entity_id,
    );

    expect(host.textContent).toContain("Intended");
    expect(host.textContent).toContain("Observed · untrusted");
    expect(host.textContent).toContain("1:1 Sidecar Aspects");
    expect(host.textContent).toContain("Owner: rcn_eos-telemetry");
    expect(host.textContent).toContain("180 s");
    expect(host.textContent).toContain("90 s");
    expect(host.textContent).toContain("vault://…/peer-02-md5");

    const adoptEntityBtn = Array.from(host.querySelectorAll("button")).find(
      (b) => b.textContent === "Adopt Observed into Branch",
    );
    const editAspectBtn = Array.from(host.querySelectorAll("button")).find(
      (b) => b.textContent === "Edit Aspect",
    );
    const adoptAspectBtn = Array.from(host.querySelectorAll("button")).find(
      (b) => b.textContent === "Adopt Observed",
    );

    await act(async () => {
      adoptEntityBtn?.click();
      editAspectBtn?.click();
      adoptAspectBtn?.click();
    });

    expect(onAdoptDrift).toHaveBeenNthCalledWith(1, [OPEN_DRIFT_MTU]);
    expect(onEditSidecarAspect).toHaveBeenCalledWith(
      BGP_ASPECT_KIND,
      ATTACHED_ASPECT_ENTITY,
      { field: "peer_id", entityId: DRIFTED_ENTITY.entity_id },
    );
    expect(onAdoptDrift).toHaveBeenNthCalledWith(2, [ASPECT_OPEN_DRIFT]);

    // Re-render for SYNCED_ENTITY without an attached Sidecar Aspect -> shows Attach Aspect button.
    apiMocks.listEntities.mockResolvedValueOnce({
      snapshot_id: "0@12",
      snapshot_seq: 12,
      items: [],
      next_cursor: null,
      truncated: false,
      scanned_rows: 0,
    });

    await act(async () => {
      root.render(
        <EntityDetailView
          branch={MAIN_BRANCH}
          entity={SYNCED_ENTITY}
          kind={BGP_PEER_KIND}
          allKinds={[BGP_PEER_KIND, BGP_ASPECT_KIND]}
          driftItems={[]}
          principal={OPERATOR_PRINCIPAL}
          onBackToList={() => undefined}
          onEditEntity={onEditEntity}
          onEditSidecarAspect={onEditSidecarAspect}
          onAdoptDrift={onAdoptDrift}
          onOpenRelations={onOpenRelations}
          onError={() => undefined}
          refreshTick={1}
        />,
      );
    });
    await flushEffects();

    const attachBtn = Array.from(host.querySelectorAll("button")).find(
      (b) => b.textContent === "Attach Aspect",
    );
    expect(attachBtn).toBeDefined();
    await act(async () => {
      attachBtn?.click();
    });
    expect(onEditSidecarAspect).toHaveBeenLastCalledWith(
      BGP_ASPECT_KIND,
      null,
      { field: "peer_id", entityId: SYNCED_ENTITY.entity_id },
    );

    await act(async () => {
      root.unmount();
    });
  });
});

describe("TypedFormDrawer locks, secret_ref guard, auto-branch from main, and inline constraint witnesses", () => {
  it("locks external managed_fields read-only, rejects plaintext secret_ref, auto-branches from main, and renders witnesses", async () => {
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);
    const onCommitted = vi.fn();
    const onClose = vi.fn();

    await act(async () => {
      root.render(
        <TypedFormDrawer
          open
          branch={MAIN_BRANCH}
          kind={BGP_PEER_KIND}
          existingEntity={SYNCED_ENTITY}
          principal={OPERATOR_PRINCIPAL}
          onClose={onClose}
          onCommitted={onCommitted}
        />,
      );
    });

    // External managed_fields lock on "prefix" ("rcn_ipam-sync" !== "usr_netops").
    expect(host.textContent).toContain("Owner: rcn_ipam-sync");
    const labels = Array.from(host.querySelectorAll("label"));
    const prefixLabel = labels.find((l) =>
      l.textContent?.startsWith("prefix"),
    );
    const prefixInput = host.querySelector(
      `#${CSS.escape(prefixLabel?.getAttribute("for") ?? "")}`,
    ) as HTMLInputElement;
    expect(prefixInput.readOnly).toBe(true);
    expect(prefixInput.disabled).toBe(true);

    // Reject plaintext secret_ref before calling API.
    const secretLabel = labels.find((l) =>
      l.textContent?.startsWith("auth_secret"),
    );
    const secretInput = host.querySelector(
      `#${CSS.escape(secretLabel?.getAttribute("for") ?? "")}`,
    ) as HTMLInputElement;

    await act(async () => {
      setNativeInputValue(secretInput, "raw-cleartext-secret");
    });

    const form = host.querySelector("form") as HTMLFormElement;
    await act(async () => {
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    expect(apiMocks.createBranch).not.toHaveBeenCalled();
    expect(apiMocks.commitMutations).not.toHaveBeenCalled();
    expect(host.textContent).toContain("CONSTRAINT_VIOLATION (domain_range)");

    // Enter valid secret_ref URI; first commit attempt returns inline witness with free_gaps_hint & cycle_witness_path.
    apiMocks.createBranch.mockResolvedValueOnce(WORK_BRANCH);
    apiMocks.commitMutations.mockRejectedValueOnce(
      new MarrowApiError(422, {
        code: "CONSTRAINT_VIOLATION",
        constraint_kind: "cidr_non_overlapping",
        field: "vlan_span",
        entity_id: "0195f3a0-0000-7000-8000-000000000777",
        fix_hint: "Select an available range gap",
        witness: {
          entity_id: "0195f3a0-0000-7000-8000-000000000777",
          free_gaps_hint: ["[200,250)", "[300,400)"],
          cycle_witness_path: ["node-a", "node-b", "node-a"],
        },
        rejected: [
          {
            field: "prefix",
            owner: "rcn_ipam-sync",
          },
        ],
      }),
    );

    await act(async () => {
      setNativeInputValue(secretInput, "vault://kv/prod/net/bgp_01_new");
    });
    await act(async () => {
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    // Auto-branched from main (branch_id 0 -> 42) and never wrote directly to branch 0.
    expect(apiMocks.createBranch).toHaveBeenCalledTimes(1);
    expect(apiMocks.createBranch).toHaveBeenCalledWith(
      expect.objectContaining({ from_branch_id: 0 }),
    );
    expect(apiMocks.commitMutations).toHaveBeenCalledWith(
      42,
      expect.any(Array),
      undefined,
    );

    // Inline witness details rendered.
    const witnessBox = host.querySelector(".marrow-witness-box");
    expect(witnessBox?.textContent).toContain(
      "0195f3a0-0000-7000-8000-000000000777",
    );
    expect(witnessBox?.textContent).toContain("[200,250)");
    expect(witnessBox?.textContent).toContain("node-a -> node-b -> node-a");
    expect(witnessBox?.textContent).toContain("Owner: rcn_ipam-sync");

    // Allocate Next fills vlan_span on the staged branch, then second submit succeeds!
    apiMocks.allocatePool.mockResolvedValueOnce({
      lease_id: "lease_01",
      branch_id: 42,
      binding_id: 88,
      leased_range: "[200,201)",
      expires_at: "2026-12-24T20:00:00Z",
    });
    apiMocks.commitMutations.mockResolvedValueOnce({ ok: true });

    const allocBtn = Array.from(host.querySelectorAll("button")).find(
      (b) => b.textContent === "Allocate Next",
    );
    expect(allocBtn).toBeDefined();
    await act(async () => {
      allocBtn?.click();
    });
    await flushEffects();

    expect(apiMocks.allocatePool).toHaveBeenCalledWith(
      expect.objectContaining({
        branch_id: 42,
        binding_id: 88,
      }),
    );

    await act(async () => {
      form.dispatchEvent(
        new Event("submit", { bubbles: true, cancelable: true }),
      );
    });
    await flushEffects();

    expect(onCommitted).toHaveBeenCalledWith(42);
    expect(onClose).toHaveBeenCalled();

    await act(async () => {
      root.unmount();
    });
  });
});

async function auditAllEntityViewsInTheme(
  theme: "light" | "dark",
): Promise<void> {
  document.documentElement.setAttribute("data-theme", theme);
  document.documentElement.setAttribute("data-density", "default");

  apiMocks.listEntities.mockImplementation(async (_branchId, params) => {
    if (params.kind === "routing.BgpPeerAuth") {
      return {
        snapshot_id: "0@12",
        snapshot_seq: 12,
        items: [ATTACHED_ASPECT_ENTITY],
        next_cursor: null,
        truncated: false,
        scanned_rows: 1,
      };
    }
    return {
      snapshot_id: "0@12",
      snapshot_seq: 12,
      items: [SYNCED_ENTITY, DRIFTED_ENTITY],
      next_cursor: "cur_2",
      truncated: true,
      scanned_rows: 120,
    };
  });
  apiMocks.getEntity.mockResolvedValue(ATTACHED_ASPECT_ENTITY);

  const host = document.createElement("main");
  host.setAttribute("aria-label", `Entity Views Audit (${theme})`);
  document.body.appendChild(host);
  const root = createRoot(host);

  await act(async () => {
    root.render(
      <div>
        <h1>Marrow Schema Entity Views</h1>
        <ListView
          branch={MAIN_BRANCH}
          kind={BGP_PEER_KIND}
          fallbackKind={null}
          driftItems={[OPEN_DRIFT_MTU]}
          selectedRowIndex={0}
          onSelectRowIndex={() => undefined}
          onInspectEntity={() => undefined}
          onCreateEntity={() => undefined}
          onError={() => undefined}
          refreshTick={0}
        />
        <EntityDetailView
          branch={MAIN_BRANCH}
          entity={DRIFTED_ENTITY}
          kind={BGP_PEER_KIND}
          allKinds={[BGP_PEER_KIND, BGP_ASPECT_KIND]}
          driftItems={[OPEN_DRIFT_MTU, ASPECT_OPEN_DRIFT]}
          principal={OPERATOR_PRINCIPAL}
          onBackToList={() => undefined}
          onEditEntity={() => undefined}
          onEditSidecarAspect={() => undefined}
          onAdoptDrift={() => undefined}
          onOpenRelations={() => undefined}
          onError={() => undefined}
          refreshTick={0}
        />
        <TypedFormDrawer
          open
          branch={WORK_BRANCH}
          kind={BGP_PEER_KIND}
          existingEntity={SYNCED_ENTITY}
          principal={OPERATOR_PRINCIPAL}
          onClose={() => undefined}
          onCommitted={() => undefined}
        />
      </div>,
    );
  });
  await flushEffects();

  const results = await axe.run(host);
  const violations = results.violations.map(
    (v) =>
      `${v.id} (${v.impact ?? "unknown"}): ${v.help} -> ${v.nodes
        .map((n) => `${n.html} [${n.failureSummary ?? ""}]`)
        .join(" | ")}`,
  );

  expect(violations, `axe-core violations in ${theme} theme`).toEqual([]);
  assertRenderedContrast(host, theme);

  await act(async () => {
    root.unmount();
  });
}

describe("Entity Views WCAG 2.1 AA axe-core & contrast audit", () => {
  it("passes axe.run with 0 violations and >= 4.5:1 contrast in light theme", async () => {
    await auditAllEntityViewsInTheme("light");
  });

  it("passes axe.run with 0 violations and >= 4.5:1 contrast in dark theme", async () => {
    await auditAllEntityViewsInTheme("dark");
  });
});
