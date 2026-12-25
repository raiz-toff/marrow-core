import axe from "axe-core";
import React, { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import {
  Button,
  CommandBar,
  Drawer,
  HairlineTable,
  Input,
  OwnerLock,
  PlaneChip,
  SecretPill,
  StatusDot,
  Surface,
} from "@marrow/ui-primitives";
import type { CommandItem, HairlineColumn } from "@marrow/ui-primitives";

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
  minChecked = 20,
): void {
  const walker = document.createTreeWalker(container, NodeFilter.SHOW_TEXT);
  let checkedCount = 0;
  let current = walker.nextNode();
  while (current) {
    const text = current.nodeValue?.trim() ?? "";
    const parent = current.parentElement;
    if (
      text.length > 0 &&
      parent &&
      !parent.closest(".marrow-sr-only")
    ) {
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
  expect(checkedCount).toBeGreaterThan(minChecked);
}

interface SampleEntity {
  id: string;
  name: string;
  cidr: string;
}

const SAMPLE_ROWS: ReadonlyArray<SampleEntity> = [
  {
    id: "0195f3a0-0000-7000-8000-000000000001",
    name: "core-leaf-01",
    cidr: "10.20.0.0/24",
  },
  {
    id: "0195f3a0-0000-7000-8000-000000000002",
    name: "core-leaf-02",
    cidr: "10.20.1.0/24",
  },
];

const SAMPLE_COLUMNS: ReadonlyArray<HairlineColumn<SampleEntity>> = [
  {
    key: "id",
    header: "Entity ID",
    mono: true,
    render: (row) => row.id,
  },
  {
    key: "name",
    header: "Name",
    render: (row) => row.name,
  },
  {
    key: "cidr",
    header: "Prefix",
    mono: true,
    render: (row) => row.cidr,
  },
];

const SAMPLE_COMMANDS: ReadonlyArray<CommandItem> = [
  {
    id: "nav-drift",
    group: "Navigation",
    label: "Open Drift Inbox",
    shortcut: "g d",
    onSelect: () => undefined,
  },
  {
    id: "kind-subnet",
    group: "Schema Kinds",
    label: "ipam.Subnet",
    meta: "ipam",
    onSelect: () => undefined,
  },
  {
    id: "branch-main",
    group: "Branches",
    label: "main",
    meta: "snap#42",
    onSelect: () => undefined,
  },
];

function AllPrimitivesFixture(): React.JSX.Element {
  return (
    <Surface as="main" border="all" padded aria-label="Blueprint primitives gallery">
      <h1>Marrow Blueprint Primitives</h1>

      <Surface as="section" border="bottom" padded aria-label="Action buttons">
        <Button variant="primary">Apply Branch</Button>
        <Button variant="secondary">Inspect Diff</Button>
        <Button variant="ghost" compact>
          Refresh
        </Button>
        <Button variant="danger">Delete Draft</Button>
      </Surface>

      <Surface as="section" border="bottom" padded aria-label="Form inputs">
        <Input
          label="Prefix CIDR"
          placeholder="10.0.0.0/24"
          hint="Enter an IPv4 or IPv6 prefix."
          mono
        />
        <Input
          label="ASN"
          defaultValue="99999999999"
          error="CONSTRAINT_VIOLATION (range): asn exceeds maximum 4294967295. Use a valid 32-bit ASN."
          mono
        />
      </Surface>

      <Surface as="section" border="bottom" padded aria-label="Indicators and badges">
        <StatusDot status="ok" label="In sync" />
        <StatusDot status="drift" label="Drift" />
        <StatusDot status="error" label="CONSTRAINT_VIOLATION" mono />
        <StatusDot status="muted" label="Idle" />
        <PlaneChip plane="intended" />
        <PlaneChip plane="observed" />
        <PlaneChip plane="observed" untrustedText={false} />
        <SecretPill
          label="BGP MD5"
          value="vault://kv/prod/net/bgp_md5#a1b2c3"
        />
        <OwnerLock principalId="spiffe://cluster.local/ns/net/sa/reconciler" />
      </Surface>

      <Surface as="section" border="none" padded aria-label="Entity table">
        <HairlineTable
          caption="ipam.Subnet Entities on snapshot 42"
          columns={SAMPLE_COLUMNS}
          rows={SAMPLE_ROWS}
          getRowKey={(row) => row.id}
          selectedIndex={0}
          onSelectRow={() => undefined}
          onActivateRow={() => undefined}
          emptyMessage="No ipam.Subnet Entities exist on snapshot 42. Open a Branch to add one."
          truncatedMessage="Showing 2 of >=200 items (page_limit). Filter results or load next page."
        />
      </Surface>

      <Drawer
        open
        title="Entity 0195f3a0-0000-7000-8000-000000000001"
        subtitle="ipam.Subnet · snapshot 42"
        onClose={() => undefined}
      >
        <p>Intended and observed field values match on snapshot 42.</p>
      </Drawer>

      <CommandBar
        open
        items={SAMPLE_COMMANDS}
        onClose={() => undefined}
      />
    </Surface>
  );
}

beforeAll(async () => {
  (
    globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  ).IS_REACT_ACT_ENVIRONMENT = true;

  // Provide minimal 2D canvas stub so jsdom does not emit unimplemented getContext warnings during axe.run.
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

  const styleEl = document.createElement("style");
  styleEl.setAttribute("data-marrow-test-styles", "true");
  styleEl.textContent = `${tokensCss}\n${primitivesCss}`;
  document.head.appendChild(styleEl);
});

afterEach(() => {
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-theme");
  document.documentElement.removeAttribute("data-density");
});

async function mountAndAuditTheme(theme: "light" | "dark"): Promise<void> {
  document.documentElement.setAttribute("data-theme", theme);
  document.documentElement.setAttribute("data-density", "default");

  const host = document.createElement("div");
  document.body.appendChild(host);
  const root = createRoot(host);

  await act(async () => {
    root.render(<AllPrimitivesFixture />);
  });

  const results = await axe.run(host);
  const summary = results.violations.map(
    (v) =>
      `${v.id} (${v.impact ?? "unknown"}): ${v.help} -> ${v.nodes
        .map((n) => `${n.html} [${n.failureSummary ?? ""}]`)
        .join(" | ")}`,
  );

  expect(summary, `axe violations in ${theme} theme`).toEqual([]);
  assertRenderedContrast(host, theme);

  await act(async () => {
    root.unmount();
  });
}

describe("@marrow/ui-primitives WCAG 2.1 AA accessibility & defensive rendering", () => {
  it("passes axe-core with 0 violations and >= 4.5:1 contrast across all 10 primitives in light theme", async () => {
    await mountAndAuditTheme("light");
  });

  it("passes axe-core with 0 violations and >= 4.5:1 contrast across all 10 primitives in dark theme", async () => {
    await mountAndAuditTheme("dark");
  });

  it("defensively masks secret_ref URIs and redacts non-URI strings in SecretPill", async () => {
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    await act(async () => {
      root.render(
        <div>
          <SecretPill value="vault://kv/prod/db/root_password" />
          <SecretPill value="sops://secrets/prod/net.yaml#0a1b2c" />
          <SecretPill value="env://MARROW_API_TOKEN" />
          <SecretPill value="k8s-secret://marrow-system/api-creds/token#ABCDEF" />
          <SecretPill value="vault://…/already_masked#123456" />
          <SecretPill value="raw-unmasked-plaintext-secret" />
        </div>,
      );
    });

    const codes = Array.from(host.querySelectorAll("code")).map(
      (el) => el.textContent,
    );
    expect(codes).toEqual([
      "vault://…/root_password",
      "sops://…/net.yaml#0a1b2c",
      "env://…/MARROW_API_TOKEN",
      "k8s-secret://…/token#ABCDEF",
      "vault://…/already_masked#123456",
      "[REDACTED_SECRET_REF]",
    ]);
    expect(host.textContent).not.toContain("kv/prod/db");
    expect(host.textContent).not.toContain("raw-unmasked-plaintext-secret");

    await act(async () => {
      root.unmount();
    });
  });

  it("renders PlaneChip, StatusDot, OwnerLock, and HairlineTable empty state with required text indicators", async () => {
    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    await act(async () => {
      root.render(
        <div>
          <PlaneChip plane="intended" />
          <PlaneChip plane="observed" />
          <PlaneChip plane="observed" untrustedText={false} />
          <StatusDot status="error" label="FIELD_OWNER_VIOLATION" mono />
          <OwnerLock principalId="netbox-sync" />
          <HairlineTable
            caption="Empty table check"
            columns={SAMPLE_COLUMNS}
            rows={[]}
            getRowKey={(row) => row.id}
            emptyMessage="No ipam.Subnet Entities exist on snapshot 1. Open a Branch to add one."
          />
        </div>,
      );
    });

    const chips = Array.from(host.querySelectorAll(".marrow-plane-chip")).map(
      (el) => el.textContent,
    );
    expect(chips).toEqual(["Intended", "Observed · untrusted", "Observed"]);
    expect(host.textContent).toContain("FIELD_OWNER_VIOLATION");
    expect(host.textContent).toContain("Owner: netbox-sync");
    expect(host.textContent).toContain(
      "No ipam.Subnet Entities exist on snapshot 1. Open a Branch to add one.",
    );

    await act(async () => {
      root.unmount();
    });
  });

  it("renders native Top-Layer <dialog> elements for Drawer and CommandBar, dismisses on Escape and cancel, and passes axe + >= 4.5:1 contrast", async () => {
    for (const theme of ["light", "dark"] as const) {
      document.documentElement.setAttribute("data-theme", theme);
      document.documentElement.setAttribute("data-density", "default");

      const onCloseDrawer = vi.fn();
      const onCloseCommandBar = vi.fn();
      const host = document.createElement("div");
      document.body.appendChild(host);
      const root = createRoot(host);

      const dialogProto = HTMLDialogElement.prototype as HTMLDialogElement & {
        showModal?: () => void;
      };
      const originalShowModal = dialogProto.showModal;
      const showModalSpy = vi.fn(function (this: HTMLDialogElement) {
        this.setAttribute("open", "");
      });
      dialogProto.showModal = showModalSpy;

      try {
        await act(async () => {
          root.render(
            <Surface as="main" border="all" padded aria-label="Dialog audit host">
              <h1>Dialog Accessibility Check</h1>
              <Drawer
                open={false}
                title="Closed Drawer"
                onClose={onCloseDrawer}
              />
              <CommandBar
                open={false}
                items={SAMPLE_COMMANDS}
                onClose={onCloseCommandBar}
              />
            </Surface>,
          );
        });

        expect(host.querySelectorAll("dialog")).toHaveLength(0);

        await act(async () => {
          root.render(
            <Surface as="main" border="all" padded aria-label="Dialog audit host">
              <h1>Dialog Accessibility Check</h1>
              <Drawer
                open
                title="Entity 0195f3a0-0000-7000-8000-000000000001"
                subtitle="ipam.Subnet · snapshot 42"
                onClose={onCloseDrawer}
              >
                <p>Intended and observed field values match on snapshot 42.</p>
              </Drawer>
              <CommandBar
                open
                items={SAMPLE_COMMANDS}
                onClose={onCloseCommandBar}
              />
            </Surface>,
          );
        });

        const drawerDialog = host.querySelector(
          ".marrow-drawer-dialog",
        ) as HTMLDialogElement | null;
        const commandDialog = host.querySelector(
          ".marrow-command-dialog",
        ) as HTMLDialogElement | null;

        expect(drawerDialog).not.toBeNull();
        expect(commandDialog).not.toBeNull();
        if (!drawerDialog || !commandDialog) {
          throw new Error("Expected native <dialog> elements for Drawer and CommandBar");
        }

        expect(drawerDialog.tagName).toBe("DIALOG");
        expect(commandDialog.tagName).toBe("DIALOG");
        expect(drawerDialog.open).toBe(true);
        expect(commandDialog.open).toBe(true);
        expect(showModalSpy).toHaveBeenCalledTimes(2);

        const axeResults = await axe.run(host);
        expect(
          axeResults.violations.map((v) => v.id),
          `axe violations on open <dialog> elements in ${theme} theme`,
        ).toEqual([]);
        assertRenderedContrast(host, theme, 10);

        // Escape keydown dismisses Drawer and CommandBar.
        await act(async () => {
          drawerDialog.dispatchEvent(
            new KeyboardEvent("keydown", {
              key: "Escape",
              bubbles: true,
              cancelable: true,
            }),
          );
          commandDialog.dispatchEvent(
            new KeyboardEvent("keydown", {
              key: "Escape",
              bubbles: true,
              cancelable: true,
            }),
          );
        });
        expect(onCloseDrawer).toHaveBeenCalledTimes(1);
        expect(onCloseCommandBar).toHaveBeenCalledTimes(1);

        // Native cancel event prevents uncontrolled close and calls onClose.
        const drawerCancel = new Event("cancel", {
          bubbles: false,
          cancelable: true,
        });
        const commandCancel = new Event("cancel", {
          bubbles: false,
          cancelable: true,
        });
        await act(async () => {
          drawerDialog.dispatchEvent(drawerCancel);
          commandDialog.dispatchEvent(commandCancel);
        });
        expect(drawerCancel.defaultPrevented).toBe(true);
        expect(commandCancel.defaultPrevented).toBe(true);
        expect(onCloseDrawer).toHaveBeenCalledTimes(2);
        expect(onCloseCommandBar).toHaveBeenCalledTimes(2);

        // Backdrop click (target === dialog) dismisses; inner surface click does not.
        const drawerBody = drawerDialog.querySelector(".marrow-drawer__body");
        const commandSearch = commandDialog.querySelector(
          ".marrow-command-bar__search",
        );
        await act(async () => {
          drawerBody?.dispatchEvent(
            new MouseEvent("click", { bubbles: true, cancelable: true }),
          );
          commandSearch?.dispatchEvent(
            new MouseEvent("click", { bubbles: true, cancelable: true }),
          );
        });
        expect(onCloseDrawer).toHaveBeenCalledTimes(2);
        expect(onCloseCommandBar).toHaveBeenCalledTimes(2);

        await act(async () => {
          drawerDialog.dispatchEvent(
            new MouseEvent("click", { bubbles: true, cancelable: true }),
          );
          commandDialog.dispatchEvent(
            new MouseEvent("click", { bubbles: true, cancelable: true }),
          );
        });
        expect(onCloseDrawer).toHaveBeenCalledTimes(3);
        expect(onCloseCommandBar).toHaveBeenCalledTimes(3);
      } finally {
        if (originalShowModal === undefined) {
          delete dialogProto.showModal;
        } else {
          dialogProto.showModal = originalShowModal;
        }
        await act(async () => {
          root.unmount();
        });
        host.remove();
      }
    }
  });

  it("maintains roving tabindex and moves real DOM focus across HairlineTable rows on ArrowDown, ArrowUp, Home, and End", async () => {
    const threeRows: ReadonlyArray<SampleEntity> = [
      ...SAMPLE_ROWS,
      {
        id: "0195f3a0-0000-7000-8000-000000000003",
        name: "core-leaf-03",
        cidr: "10.20.2.0/24",
      },
    ];
    const selectedCalls: Array<{ index: number; id: string }> = [];

    function RovingTableHarness(): React.JSX.Element {
      const [selected, setSelected] = React.useState<number>(0);
      return (
        <HairlineTable
          caption="Roving focus subnet table"
          columns={SAMPLE_COLUMNS}
          rows={threeRows}
          getRowKey={(row) => row.id}
          selectedIndex={selected}
          onSelectRow={(idx, row) => {
            selectedCalls.push({ index: idx, id: row.id });
            setSelected(idx);
          }}
          emptyMessage="No ipam.Subnet Entities exist on snapshot 42. Open a Branch to add one."
        />
      );
    }

    const host = document.createElement("div");
    document.body.appendChild(host);
    const root = createRoot(host);

    await act(async () => {
      root.render(<RovingTableHarness />);
    });

    const rows = Array.from(
      host.querySelectorAll<HTMLTableRowElement>("tbody tr[data-row-index]"),
    );
    expect(rows).toHaveLength(3);
    const [row0, row1, row2] = rows;
    if (!row0 || !row1 || !row2) {
      throw new Error("Expected 3 interactive table rows");
    }

    expect(row0.getAttribute("data-row-index")).toBe("0");
    expect(row1.getAttribute("data-row-index")).toBe("1");
    expect(row2.getAttribute("data-row-index")).toBe("2");
    expect([row0.tabIndex, row1.tabIndex, row2.tabIndex]).toEqual([0, -1, -1]);

    row0.focus();
    expect(document.activeElement).toBe(row0);

    const pressRowKey = async (
      targetRow: HTMLTableRowElement,
      key: string,
    ): Promise<KeyboardEvent> => {
      const evt = new KeyboardEvent("keydown", {
        key,
        bubbles: true,
        cancelable: true,
      });
      await act(async () => {
        targetRow.dispatchEvent(evt);
      });
      return evt;
    };

    const down1 = await pressRowKey(row0, "ArrowDown");
    expect(down1.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(row1);
    expect([row0.tabIndex, row1.tabIndex, row2.tabIndex]).toEqual([-1, 0, -1]);

    const down2 = await pressRowKey(row1, "ArrowDown");
    expect(down2.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(row2);
    expect([row0.tabIndex, row1.tabIndex, row2.tabIndex]).toEqual([-1, -1, 0]);

    // Clamped at last row.
    const downClamped = await pressRowKey(row2, "ArrowDown");
    expect(downClamped.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(row2);
    expect([row0.tabIndex, row1.tabIndex, row2.tabIndex]).toEqual([-1, -1, 0]);

    // Home jumps to first row.
    const homeEvt = await pressRowKey(row2, "Home");
    expect(homeEvt.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(row0);
    expect([row0.tabIndex, row1.tabIndex, row2.tabIndex]).toEqual([0, -1, -1]);

    // Clamped at first row.
    const upClamped = await pressRowKey(row0, "ArrowUp");
    expect(upClamped.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(row0);
    expect([row0.tabIndex, row1.tabIndex, row2.tabIndex]).toEqual([0, -1, -1]);

    // End jumps to last row.
    const endEvt = await pressRowKey(row0, "End");
    expect(endEvt.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(row2);
    expect([row0.tabIndex, row1.tabIndex, row2.tabIndex]).toEqual([-1, -1, 0]);

    // ArrowUp moves back to middle row.
    const up1 = await pressRowKey(row2, "ArrowUp");
    expect(up1.defaultPrevented).toBe(true);
    expect(document.activeElement).toBe(row1);
    expect([row0.tabIndex, row1.tabIndex, row2.tabIndex]).toEqual([-1, 0, -1]);

    expect(selectedCalls.map((entry) => entry.index)).toEqual([
      1, 2, 2, 0, 0, 2, 1,
    ]);

    await act(async () => {
      root.unmount();
    });
  });
});
