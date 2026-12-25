import axe from "axe-core";
import { act, createElement } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  DEFAULT_DARK_TOKENS,
  DEFAULT_LIGHT_TOKENS,
  TokenSyncService,
} from "../src/extensions/tokenSync";
import {
  CanvasDataGrid,
  MAX_VISIBLE_ARIA_ROWS,
  createCanvasDataGridMount,
  type CanvasGridColumn,
} from "../src/viewport/CanvasDataGrid";
import {
  CANVAS_2D_NODE_CLIFF,
  DOM_TABLE_CELL_CLIFF,
  SVG_NODE_CLIFF,
  createDataPort,
  resolveTopologyRenderTier,
  shouldUseCanvasDataGrid,
} from "../src/viewport/viewportMount";
import {
  attachDiffFilterWorker,
  processDiffFilterWorkerMessage,
} from "../src/workers/diffFilter.worker";
import {
  DiffFilterClient,
  computeDualColumnDiff,
  filterRowsToIndices,
  stepDiffHunkOffset,
  type WorkerPortLike,
} from "../src/workers/diffFilterEngine";

(
  globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

interface SampleEntityRow {
  readonly id: string;
  readonly kind: string;
  readonly region: string;
  readonly status: "synced" | "in_drift" | "error";
  readonly meta: {
    readonly rack: string;
  };
}

interface RecordedDrawState {
  readonly fillStyles: string[];
  readonly drawnTexts: string[];
  fillRectCount: number;
  clearRectCount: number;
  currentFillStyle: string;
  font: string;
  textBaseline: CanvasTextBaseline;
}

function createRecordingContext2D(): {
  readonly ctx: CanvasRenderingContext2D;
  readonly state: RecordedDrawState;
  reset(): void;
} {
  const state: RecordedDrawState = {
    fillStyles: [],
    drawnTexts: [],
    fillRectCount: 0,
    clearRectCount: 0,
    currentFillStyle: "#000000",
    font: "12px monospace",
    textBaseline: "alphabetic",
  };

  const mock = {
    get fillStyle(): string {
      return state.currentFillStyle;
    },
    set fillStyle(val: string) {
      state.currentFillStyle = String(val);
      state.fillStyles.push(String(val));
    },
    get font(): string {
      return state.font;
    },
    set font(val: string) {
      state.font = val;
    },
    get textBaseline(): CanvasTextBaseline {
      return state.textBaseline;
    },
    set textBaseline(val: CanvasTextBaseline) {
      state.textBaseline = val;
    },
    save(): void {},
    restore(): void {},
    scale(): void {},
    setTransform(): void {},
    clearRect(): void {
      state.clearRectCount += 1;
    },
    fillRect(): void {
      state.fillRectCount += 1;
    },
    fillText(text: string): void {
      state.drawnTexts.push(text);
    },
    measureText(text: string): TextMetrics {
      return { width: text.length * 7.5 } as TextMetrics;
    },
  };

  return {
    ctx: mock as unknown as CanvasRenderingContext2D,
    state,
    reset(): void {
      state.fillStyles.length = 0;
      state.drawnTexts.length = 0;
      state.fillRectCount = 0;
      state.clearRectCount = 0;
    },
  };
}

function buildRows(count: number): SampleEntityRow[] {
  const rows: SampleEntityRow[] = [];
  for (let i = 0; i < count; i += 1) {
    const status: SampleEntityRow["status"] =
      i % 7 === 0 ? "in_drift" : i % 13 === 0 ? "error" : "synced";
    rows.push({
      id: `ent-${String(i).padStart(5, "0")}`,
      kind: i % 2 === 0 ? "compute.node" : "network.switch",
      region: i % 3 === 0 ? "us-east-1" : "eu-west-1",
      status,
      meta: {
        rack: `rack-${String(i % 40).padStart(2, "0")}`,
      },
    });
  }
  return rows;
}

const SAMPLE_COLUMNS: ReadonlyArray<CanvasGridColumn<SampleEntityRow>> = [
  {
    id: "id",
    header: "Entity ID",
    widthPx: 180,
    mono: true,
    getValue: (row) => row.id,
  },
  {
    id: "kind",
    header: "Kind",
    widthPx: 220,
    mono: true,
    getValue: (row) => row.kind,
  },
  {
    id: "region",
    header: "Region",
    widthPx: 180,
    getValue: (row) => row.region,
    getTone: () => "muted",
  },
  {
    id: "status",
    header: "Status",
    widthPx: 180,
    mono: true,
    getValue: (row) => row.status,
    getTone: (row) => {
      if (row.status === "in_drift") {
        return "drift";
      }
      if (row.status === "error") {
        return "error";
      }
      return "default";
    },
  },
];

describe("Slice 6D ViewportMount Seam, 60fps CanvasDataGrid, and Off-Thread Diff/Filter Engine", () => {
  let hostEl: HTMLDivElement;
  let themeRootEl: HTMLDivElement;
  let reactRoot: Root | null = null;
  let tokenService: TokenSyncService | null = null;
  let recorder: ReturnType<typeof createRecordingContext2D>;

  beforeEach(() => {
    hostEl = document.createElement("div");
    themeRootEl = document.createElement("div");
    document.body.appendChild(themeRootEl);
    document.body.appendChild(hostEl);
    recorder = createRecordingContext2D();

    vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockImplementation(
      function (this: HTMLCanvasElement, contextId: string) {
        if (
          contextId === "2d" &&
          this.classList.contains("marrow-canvas-grid__canvas")
        ) {
          return recorder.ctx;
        }
        return null;
      } as unknown as typeof HTMLCanvasElement.prototype.getContext,
    );
  });

  afterEach(() => {
    if (reactRoot !== null) {
      act(() => {
        reactRoot?.unmount();
      });
      reactRoot = null;
    }
    tokenService?.dispose();
    tokenService = null;
    hostEl.remove();
    themeRootEl.remove();
    vi.restoreAllMocks();
  });

  it("enforces the > 400 cell performance cliff and topology tier thresholds", () => {
    expect(DOM_TABLE_CELL_CLIFF).toBe(400);
    expect(SVG_NODE_CLIFF).toBe(400);
    expect(CANVAS_2D_NODE_CLIFF).toBe(4000);

    expect(shouldUseCanvasDataGrid(0, 4)).toBe(false);
    expect(shouldUseCanvasDataGrid(100, 4)).toBe(false);
    expect(shouldUseCanvasDataGrid(20, 20)).toBe(false);
    expect(shouldUseCanvasDataGrid(101, 4)).toBe(true);
    expect(shouldUseCanvasDataGrid(21, 20)).toBe(true);
    expect(shouldUseCanvasDataGrid(400, 0)).toBe(false);
    expect(shouldUseCanvasDataGrid(401, 0)).toBe(true);

    expect(resolveTopologyRenderTier(400)).toBe("svg");
    expect(resolveTopologyRenderTier(401)).toBe("canvas2d");
    expect(resolveTopologyRenderTier(4000)).toBe("canvas2d");
    expect(resolveTopologyRenderTier(4001)).toBe("webgpu");
  });

  it("renders 10,000 rows at flat DOM node count (<= 40 ARIA rows), zero getComputedStyle calls, and repaints on dark theme broadcast", () => {
    const rows = buildRows(10_000);
    tokenService = new TokenSyncService({ color_scheme: "light" }, themeRootEl);

    const computedStyleSpy = vi.spyOn(window, "getComputedStyle");
    reactRoot = createRoot(hostEl);

    act(() => {
      reactRoot?.render(
        createElement(CanvasDataGrid<SampleEntityRow>, {
          rows,
          columns: SAMPLE_COLUMNS,
          ariaLabel: "Branch entities grid",
          tokens: tokenService!,
          viewportWidthPx: 800,
          viewportHeightPx: 480,
          rowHeightPx: 32,
          headerHeightPx: 32,
        }),
      );
    });

    expect(computedStyleSpy).not.toHaveBeenCalled();

    const gridEl = hostEl.querySelector<HTMLElement>('[role="grid"]');
    expect(gridEl).not.toBeNull();
    expect(gridEl?.getAttribute("aria-rowcount")).toBe("10000");
    expect(gridEl?.getAttribute("aria-colcount")).toBe("4");

    const initialDomRows = hostEl.querySelectorAll('[role="row"]');
    expect(initialDomRows.length).toBeGreaterThan(1);
    expect(initialDomRows.length).toBeLessThanOrEqual(40);
    expect(initialDomRows.length - 1).toBeLessThanOrEqual(
      MAX_VISIBLE_ARIA_ROWS,
    );

    expect(recorder.state.fillStyles).toContain(
      DEFAULT_LIGHT_TOKENS["--marrow-bg-surface"],
    );
    expect(recorder.state.fillStyles).toContain(
      DEFAULT_LIGHT_TOKENS["--marrow-bg-canvas"],
    );
    expect(recorder.state.fillStyles).toContain(
      DEFAULT_LIGHT_TOKENS["--marrow-fg-primary"],
    );
    expect(recorder.state.fillStyles).toContain(
      DEFAULT_LIGHT_TOKENS["--marrow-status-drift"],
    );
    expect(recorder.state.drawnTexts).toContain("ent-00000");

    // Scroll deep into the 10,000-row dataset and verify DOM stays flat with zero getComputedStyle calls.
    recorder.reset();
    const scrollerEl = hostEl.querySelector<HTMLElement>(
      ".marrow-canvas-grid__scroller",
    );
    expect(scrollerEl).not.toBeNull();

    scrollerEl!.scrollTop = 5000 * 32;
    scrollerEl!.dispatchEvent(new Event("scroll"));

    expect(computedStyleSpy).not.toHaveBeenCalled();
    const midDomRows = hostEl.querySelectorAll('[role="row"]');
    expect(midDomRows.length).toBeLessThanOrEqual(40);
    expect(recorder.state.drawnTexts).toContain("ent-05000");
    expect(gridEl?.textContent).toContain("ent-05000");

    // Trigger dark theme token broadcast and verify automatic Canvas 2D repaint using dark tokens.
    recorder.reset();
    tokenService.applyAndBroadcast({ color_scheme: "dark" });

    expect(computedStyleSpy).not.toHaveBeenCalled();
    expect(recorder.state.fillRectCount).toBeGreaterThan(0);
    expect(recorder.state.fillStyles).toContain(
      DEFAULT_DARK_TOKENS["--marrow-bg-surface"],
    );
    expect(recorder.state.fillStyles).toContain(
      DEFAULT_DARK_TOKENS["--marrow-bg-canvas"],
    );
    expect(recorder.state.fillStyles).toContain(
      DEFAULT_DARK_TOKENS["--marrow-fg-primary"],
    );
    expect(recorder.state.fillStyles).toContain(
      DEFAULT_DARK_TOKENS["--marrow-status-drift"],
    );
  });

  it("supports roving keyboard navigation (ArrowDown, PageDown, End, Home, Enter) and Ctrl+C copy across 10,000 rows", () => {
    const rows = buildRows(10_000);
    tokenService = new TokenSyncService({ color_scheme: "light" }, themeRootEl);
    const selectedIndices: number[] = [];
    const activatedIds: string[] = [];

    reactRoot = createRoot(hostEl);
    act(() => {
      reactRoot?.render(
        createElement(CanvasDataGrid<SampleEntityRow>, {
          rows,
          columns: SAMPLE_COLUMNS,
          ariaLabel: "Keyboard navigation grid",
          tokens: tokenService!,
          viewportWidthPx: 800,
          viewportHeightPx: 352,
          rowHeightPx: 32,
          headerHeightPx: 32,
          onSelectRow: (_row, idx) => {
            selectedIndices.push(idx);
          },
          onActivateRow: (row) => {
            activatedIds.push(row.id);
          },
        }),
      );
    });

    const gridEl = hostEl.querySelector<HTMLElement>('[role="grid"]')!;
    const firstRow = hostEl.querySelector<HTMLElement>(
      '[role="row"][aria-rowindex="1"]',
    );
    expect(firstRow).not.toBeNull();
    expect(firstRow?.tabIndex).toBe(0);
    expect(firstRow?.getAttribute("aria-selected")).toBe("true");
    firstRow?.focus();

    // ArrowDown -> row index 1 (aria-rowindex="2")
    gridEl.dispatchEvent(
      new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }),
    );
    const secondRow = hostEl.querySelector<HTMLElement>(
      '[role="row"][aria-rowindex="2"]',
    );
    expect(secondRow?.tabIndex).toBe(0);
    expect(secondRow?.getAttribute("aria-selected")).toBe("true");
    expect(document.activeElement).toBe(secondRow);
    expect(
      hostEl.querySelectorAll('[role="row"][tabindex="0"]'),
    ).toHaveLength(1);

    // PageDown -> jumps forward by viewport page step (10 rows: index 1 -> 11, aria-rowindex="12")
    gridEl.dispatchEvent(
      new KeyboardEvent("keydown", { key: "PageDown", bubbles: true }),
    );
    const pagedRow = hostEl.querySelector<HTMLElement>(
      '[role="row"][aria-rowindex="12"]',
    );
    expect(pagedRow).not.toBeNull();
    expect(pagedRow?.tabIndex).toBe(0);
    expect(document.activeElement).toBe(pagedRow);

    // End -> jumps to row 9,999 (aria-rowindex="10000") while keeping <= 40 DOM rows
    gridEl.dispatchEvent(
      new KeyboardEvent("keydown", { key: "End", bubbles: true }),
    );
    const lastRow = hostEl.querySelector<HTMLElement>(
      '[role="row"][aria-rowindex="10000"]',
    );
    expect(lastRow).not.toBeNull();
    expect(lastRow?.tabIndex).toBe(0);
    expect(lastRow?.textContent).toContain("ent-09999");
    expect(hostEl.querySelectorAll('[role="row"]').length).toBeLessThanOrEqual(
      40,
    );

    // Copy active row via clipboard event
    let copiedPlain = "";
    const copyEvent = new Event("copy", {
      bubbles: true,
      cancelable: true,
    }) as ClipboardEvent;
    Object.defineProperty(copyEvent, "clipboardData", {
      value: {
        setData(mime: string, data: string): void {
          if (mime === "text/plain") {
            copiedPlain = data;
          }
        },
      },
    });
    gridEl.dispatchEvent(copyEvent);
    expect(copiedPlain).toContain("ent-09999\t");

    // Home -> jumps back to row 0 (aria-rowindex="1")
    gridEl.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Home", bubbles: true }),
    );
    const homeRow = hostEl.querySelector<HTMLElement>(
      '[role="row"][aria-rowindex="1"]',
    );
    expect(homeRow).not.toBeNull();
    expect(homeRow?.tabIndex).toBe(0);

    // Enter -> activates row 0
    gridEl.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", bubbles: true }),
    );
    expect(activatedIds).toEqual(["ent-00000"]);
    expect(selectedIndices).toEqual([1, 11, 9999, 0]);
  });

  it("mounts imperatively via ViewportMount without React and passes axe-core WCAG 2.1 AA with 0 violations", async () => {
    const rows = buildRows(1_200);
    tokenService = new TokenSyncService({ color_scheme: "light" }, themeRootEl);

    const dataPort = createDataPort({
      rows,
      columns: SAMPLE_COLUMNS,
      ariaLabel: "Imperative entities viewport",
      viewportWidthPx: 800,
      viewportHeightPx: 384,
      rowHeightPx: 32,
      headerHeightPx: 32,
    });

    const mount = createCanvasDataGridMount<SampleEntityRow>();
    const disposable = mount.mount(hostEl, dataPort, tokenService);

    const lightAudit = await axe.run(hostEl, {
      runOnly: {
        type: "tag",
        values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"],
      },
    });
    expect(lightAudit.violations).toEqual([]);

    tokenService.applyAndBroadcast({ color_scheme: "dark" });
    const darkAudit = await axe.run(hostEl, {
      runOnly: {
        type: "tag",
        values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"],
      },
    });
    expect(darkAudit.violations).toEqual([]);

    disposable.dispose();
    expect(hostEl.children).toHaveLength(0);
  });

  it("computes deterministic Myers dual-column diffs with Uint32Array hunkOffsets for ]c / [c stepping", () => {
    const beforeLines = [
      "apiVersion: marrow.pack/v1",
      "kind: compute.node",
      "replicas: 2",
      "legacyFlag: enabled",
      "region: us-east-1",
      "tier: standard",
    ];
    const afterLines = [
      "apiVersion: marrow.pack/v1",
      "kind: compute.node",
      "replicas: 4",
      "region: us-east-1",
      "tier: performance",
      "zone: us-east-1a",
    ];

    const diff = computeDualColumnDiff(beforeLines, afterLines);
    expect(diff.hunkOffsets).toBeInstanceOf(Uint32Array);
    expect(diff.hunks).toHaveLength(2);

    // Line 0 & 1: equal
    expect(diff.lines[0]?.kind).toBe("equal");
    expect(diff.lines[1]?.kind).toBe("equal");

    // Hunk 0 at rowOffset 2: mod (replicas: 2 -> 4) + del (legacyFlag)
    expect(diff.lines[2]).toMatchObject({
      kind: "mod",
      beforeIdx: 2,
      afterIdx: 2,
      beforeLine: "replicas: 2",
      afterLine: "replicas: 4",
    });
    expect(diff.lines[3]).toMatchObject({
      kind: "del",
      beforeIdx: 3,
      afterIdx: -1,
      beforeLine: "legacyFlag: enabled",
    });

    // Line 4: equal (region: us-east-1)
    expect(diff.lines[4]).toMatchObject({
      kind: "equal",
      beforeIdx: 4,
      afterIdx: 3,
    });

    // Hunk 1 at rowOffset 5: mod (tier) + add (zone)
    expect(diff.lines[5]).toMatchObject({
      kind: "mod",
      beforeIdx: 5,
      afterIdx: 4,
    });
    expect(diff.lines[6]).toMatchObject({
      kind: "add",
      beforeIdx: -1,
      afterIdx: 5,
      afterLine: "zone: us-east-1a",
    });

    expect(Array.from(diff.hunkOffsets)).toEqual([2, 5]);

    // ]c ("next") and [c ("prev") stepping
    expect(stepDiffHunkOffset(diff.hunkOffsets, 0, "next")).toBe(2);
    expect(stepDiffHunkOffset(diff.hunkOffsets, 2, "next")).toBe(5);
    expect(stepDiffHunkOffset(diff.hunkOffsets, 5, "next")).toBe(5);
    expect(stepDiffHunkOffset(diff.hunkOffsets, 6, "prev")).toBe(5);
    expect(stepDiffHunkOffset(diff.hunkOffsets, 5, "prev")).toBe(2);
    expect(stepDiffHunkOffset(diff.hunkOffsets, 2, "prev")).toBe(2);
  });

  it("filters rows to Uint32Array indices and transfers ArrayBuffer zero-copy through diffFilter.worker", async () => {
    const rows = buildRows(500);

    const driftSwitchIndices = filterRowsToIndices(
      rows,
      "status:in_drift kind:network.switch meta.rack:rack-07",
    );
    expect(driftSwitchIndices).toBeInstanceOf(Uint32Array);
    expect(driftSwitchIndices.length).toBeGreaterThan(0);
    for (const idx of driftSwitchIndices) {
      const matched = rows[idx];
      expect(matched?.status).toBe("in_drift");
      expect(matched?.kind).toBe("network.switch");
      expect(matched?.meta.rack).toBe("rack-07");
    }

    // Verify worker message wrapper posts transferable Uint32Array.buffer zero-copy.
    let transferredBuffers: Transferable[] | undefined;
    let postedResult: unknown;
    processDiffFilterWorkerMessage(
      {
        id: 42,
        op: "filter",
        payload: {
          rows: rows as unknown as ReadonlyArray<Record<string, unknown>>,
          query: "ent-0012",
        },
      },
      (response, transfer) => {
        postedResult = response.result;
        transferredBuffers = transfer;
      },
    );

    expect(postedResult).toBeInstanceOf(Uint32Array);
    const typedIndices = postedResult as Uint32Array;
    expect(Array.from(typedIndices)).toEqual([
      120, 121, 122, 123, 124, 125, 126, 127, 128, 129,
    ]);
    expect(transferredBuffers).toEqual([typedIndices.buffer]);

    // Verify DiffFilterClient synchronous fallback in jsdom AND simulated Worker port transport.
    const fallbackClient = new DiffFilterClient({ createWorker: () => null });
    expect(fallbackClient.isUsingWorker()).toBe(false);
    const syncFiltered = await fallbackClient.filter(rows, "id:ent-00499");
    expect(Array.from(syncFiltered)).toEqual([499]);
    fallbackClient.dispose();

    const workerListeners = new Set<(ev: { readonly data: unknown }) => void>();
    const clientListeners = new Set<(ev: { readonly data: unknown }) => void>();
    const observedTransfers: Transferable[][] = [];

    attachDiffFilterWorker({
      addEventListener(_type, listener) {
        workerListeners.add(listener);
      },
      postMessage(message, transfer) {
        if (transfer !== undefined) {
          observedTransfers.push(transfer);
        }
        for (const l of Array.from(clientListeners)) {
          l({ data: message });
        }
      },
    });

    const simulatedPort: WorkerPortLike = {
      postMessage(message) {
        for (const l of Array.from(workerListeners)) {
          l({ data: message });
        }
      },
      addEventListener(_type, listener) {
        clientListeners.add(listener);
      },
      removeEventListener(_type, listener) {
        clientListeners.delete(listener);
      },
      terminate() {
        clientListeners.clear();
      },
    };

    const workerClient = new DiffFilterClient({
      createWorker: () => simulatedPort,
    });
    expect(workerClient.isUsingWorker()).toBe(true);

    const workerFiltered = await workerClient.filter(rows, "id:ent-00007");
    expect(Array.from(workerFiltered)).toEqual([7]);
    expect(observedTransfers).toHaveLength(1);
    expect(observedTransfers[0]?.[0]).toBe(workerFiltered.buffer);

    const workerDiff = await workerClient.diff(["a", "b"], ["a", "c"]);
    expect(Array.from(workerDiff.hunkOffsets)).toEqual([1]);
    expect(observedTransfers).toHaveLength(2);
    expect(observedTransfers[1]?.[0]).toBe(workerDiff.hunkOffsets.buffer);

    workerClient.dispose();
  });
});
