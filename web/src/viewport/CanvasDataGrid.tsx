import { useLayoutEffect, useMemo, useRef, type ReactElement } from "react";
import type { ThemeTokenCache } from "../extensions/tokenSync";
import type { Subscribable } from "../shell/workbenchStore";
import {
  createDataPort,
  type MutableDataPort,
  type ViewportDisposable,
  type ViewportMount,
} from "./viewportMount";

export const MAX_VISIBLE_ARIA_ROWS = 30;
const DEFAULT_VIEWPORT_WIDTH_PX = 960;
const DEFAULT_VIEWPORT_HEIGHT_PX = 480;
const DEFAULT_ROW_HEIGHT_PX = 32;
const COMPACT_ROW_HEIGHT_PX = 26;
const MAX_SCROLL_SURFACE_PX = 15_000_000;

export type CanvasCellTone =
  | "default"
  | "muted"
  | "accent"
  | "drift"
  | "error";

export interface CanvasGridColumn<TRow> {
  readonly id: string;
  readonly header: string;
  readonly widthPx?: number;
  readonly mono?: boolean;
  readonly getValue: (row: TRow, rowIndex: number) => string;
  readonly getTone?: (row: TRow, rowIndex: number) => CanvasCellTone;
}

export interface CanvasDataGridSnapshot<TRow> {
  readonly rows: ReadonlyArray<TRow>;
  readonly columns: ReadonlyArray<CanvasGridColumn<TRow>>;
  readonly ariaLabel: string;
  readonly rowHeightPx?: number;
  readonly headerHeightPx?: number;
  readonly viewportHeightPx?: number;
  readonly viewportWidthPx?: number;
  readonly selectedRowIndex?: number;
  readonly getRowKey?: (row: TRow, rowIndex: number) => string;
  readonly onSelectRow?: (row: TRow, rowIndex: number) => void;
  readonly onActivateRow?: (row: TRow, rowIndex: number) => void;
}

export interface CanvasDataGridMountOptions {
  readonly getContext2D?: (
    canvas: HTMLCanvasElement,
  ) => CanvasRenderingContext2D | null;
}

export interface CanvasDataGridProps<TRow>
  extends CanvasDataGridSnapshot<TRow> {
  readonly tokens: ThemeTokenCache;
  readonly className?: string;
}

interface ResolvedGridMetrics {
  readonly viewportWidth: number;
  readonly viewportHeight: number;
  readonly headerHeight: number;
  readonly rowHeight: number;
  readonly bodyViewportHeight: number;
  readonly visibleCapacity: number;
  readonly pageStep: number;
  readonly colOffsets: ReadonlyArray<number>;
  readonly colWidths: ReadonlyArray<number>;
}

interface PooledRowNode {
  readonly rowEl: HTMLDivElement;
  readonly cellEls: HTMLDivElement[];
}

function resolveColumnWidths<TRow>(
  columns: ReadonlyArray<CanvasGridColumn<TRow>>,
  viewportWidth: number,
): { readonly offsets: number[]; readonly widths: number[] } {
  const count = columns.length;
  if (count === 0) {
    return { offsets: [], widths: [] };
  }

  let fixedSum = 0;
  let flexCount = 0;
  for (let i = 0; i < count; i += 1) {
    const col = columns[i];
    const explicit = col?.widthPx;
    if (typeof explicit === "number" && explicit > 0) {
      fixedSum += Math.floor(explicit);
    } else {
      flexCount += 1;
    }
  }

  const remaining = Math.max(flexCount * 80, viewportWidth - fixedSum);
  const flexWidth = flexCount > 0 ? Math.floor(remaining / flexCount) : 0;

  const widths: number[] = [];
  const offsets: number[] = [];
  let cursorX = 0;

  for (let i = 0; i < count; i += 1) {
    const col = columns[i];
    const explicit = col?.widthPx;
    let w =
      typeof explicit === "number" && explicit > 0
        ? Math.floor(explicit)
        : flexWidth;
    if (i === count - 1 && cursorX + w < viewportWidth) {
      w = viewportWidth - cursorX;
    }
    offsets.push(cursorX);
    widths.push(w);
    cursorX += w;
  }

  return { offsets, widths };
}

function resolveGridMetrics<TRow>(
  container: HTMLElement,
  snapshot: CanvasDataGridSnapshot<TRow>,
  tokens: ThemeTokenCache,
): ResolvedGridMetrics {
  const tokenSnap = tokens.getSnapshot();
  const defaultRowH =
    tokenSnap.density === "compact"
      ? COMPACT_ROW_HEIGHT_PX
      : DEFAULT_ROW_HEIGHT_PX;

  const rowHeight =
    typeof snapshot.rowHeightPx === "number" && snapshot.rowHeightPx >= 16
      ? Math.floor(snapshot.rowHeightPx)
      : defaultRowH;

  const headerHeight =
    typeof snapshot.headerHeightPx === "number" && snapshot.headerHeightPx >= 16
      ? Math.floor(snapshot.headerHeightPx)
      : rowHeight;

  const measuredWidth = container.clientWidth;
  const viewportWidth =
    typeof snapshot.viewportWidthPx === "number" && snapshot.viewportWidthPx > 0
      ? Math.floor(snapshot.viewportWidthPx)
      : measuredWidth > 0
        ? measuredWidth
        : DEFAULT_VIEWPORT_WIDTH_PX;

  const measuredHeight = container.clientHeight;
  const viewportHeight =
    typeof snapshot.viewportHeightPx === "number" &&
    snapshot.viewportHeightPx > 0
      ? Math.floor(snapshot.viewportHeightPx)
      : measuredHeight > 0
        ? measuredHeight
        : DEFAULT_VIEWPORT_HEIGHT_PX;

  const bodyViewportHeight = Math.max(rowHeight, viewportHeight - headerHeight);
  const rawVisible = Math.ceil(bodyViewportHeight / rowHeight) + 1;
  const visibleCapacity = Math.min(
    MAX_VISIBLE_ARIA_ROWS,
    Math.max(1, rawVisible),
  );
  const sliceSpanPx = Math.min(
    bodyViewportHeight,
    visibleCapacity * rowHeight,
  );
  const pageStep = Math.max(1, Math.floor(sliceSpanPx / rowHeight));
  const layout = resolveColumnWidths(snapshot.columns, viewportWidth);

  return {
    viewportWidth,
    viewportHeight,
    headerHeight,
    rowHeight,
    bodyViewportHeight,
    visibleCapacity,
    pageStep,
    colOffsets: layout.offsets,
    colWidths: layout.widths,
  };
}

function truncateCellLabel(text: string, availablePx: number): string {
  if (text.length === 0) {
    return "";
  }
  const approxCharPx = 7.5;
  const maxChars = Math.max(1, Math.floor((availablePx - 20) / approxCharPx));
  if (text.length <= maxChars) {
    return text;
  }
  if (maxChars <= 2) {
    return text.slice(0, maxChars);
  }
  return `${text.slice(0, maxChars - 1)}…`;
}

function resolveCanvasContext(
  canvas: HTMLCanvasElement,
  options?: CanvasDataGridMountOptions,
): CanvasRenderingContext2D | null {
  if (options?.getContext2D !== undefined) {
    return options.getContext2D(canvas);
  }
  try {
    return canvas.getContext("2d");
  } catch {
    return null;
  }
}

export function createCanvasDataGridMount<TRow>(
  options?: CanvasDataGridMountOptions,
): ViewportMount<CanvasDataGridSnapshot<TRow>> {
  return {
    mount(
      container: HTMLElement,
      dataPort: Subscribable<CanvasDataGridSnapshot<TRow>>,
      tokens: ThemeTokenCache,
    ): ViewportDisposable {
      const doc = container.ownerDocument;

      const rootEl = doc.createElement("div");
      rootEl.className = "marrow-canvas-grid";
      rootEl.setAttribute("data-marrow-viewport", "canvas-grid");
      rootEl.style.setProperty("position", "relative");
      rootEl.style.setProperty("width", "100%");
      rootEl.style.setProperty("overflow", "hidden");

      const canvasEl = doc.createElement("canvas");
      canvasEl.className = "marrow-canvas-grid__canvas";
      canvasEl.setAttribute("aria-hidden", "true");
      canvasEl.style.setProperty("position", "absolute");
      canvasEl.style.setProperty("top", "0px");
      canvasEl.style.setProperty("left", "0px");
      canvasEl.style.setProperty("z-index", "1");
      canvasEl.style.setProperty("pointer-events", "none");
      canvasEl.style.setProperty("display", "block");

      const scrollerEl = doc.createElement("div");
      scrollerEl.className = "marrow-canvas-grid__scroller";
      scrollerEl.style.setProperty("position", "relative");
      scrollerEl.style.setProperty("z-index", "0");
      scrollerEl.style.setProperty("width", "100%");
      scrollerEl.style.setProperty("overflow-y", "auto");
      scrollerEl.style.setProperty("overflow-x", "hidden");

      const gridEl = doc.createElement("div");
      gridEl.className = "marrow-canvas-grid__grid";
      gridEl.setAttribute("role", "grid");
      gridEl.style.setProperty("position", "relative");
      gridEl.style.setProperty("width", "100%");

      const headerRowEl = doc.createElement("div");
      headerRowEl.className = "marrow-canvas-grid__header-row";
      headerRowEl.setAttribute("role", "row");
      headerRowEl.style.setProperty("position", "sticky");
      headerRowEl.style.setProperty("top", "0px");
      headerRowEl.style.setProperty("left", "0px");
      headerRowEl.style.setProperty("display", "flex");
      headerRowEl.style.setProperty("width", "100%");

      gridEl.appendChild(headerRowEl);
      scrollerEl.appendChild(gridEl);
      rootEl.appendChild(scrollerEl);
      rootEl.appendChild(canvasEl);
      container.replaceChildren(rootEl);

      let headerCellEls: HTMLDivElement[] = [];
      const rowPool: PooledRowNode[] = [];
      let activeRowIndex = 0;
      let scrollTop = 0;
      let lastExplicitSelection: number | undefined;
      let disposed = false;

      const syncHeaderCells = (
        columns: ReadonlyArray<CanvasGridColumn<TRow>>,
        colWidths: ReadonlyArray<number>,
        headerHeight: number,
        hasDataRows: boolean,
      ): void => {
        if (headerCellEls.length !== columns.length) {
          headerCellEls = [];
          const frag = doc.createDocumentFragment();
          for (let c = 0; c < columns.length; c += 1) {
            const cell = doc.createElement("div");
            cell.className = "marrow-canvas-grid__columnheader";
            cell.setAttribute("role", "columnheader");
            cell.style.setProperty("box-sizing", "border-box");
            cell.style.setProperty("overflow", "hidden");
            cell.style.setProperty("white-space", "nowrap");
            headerCellEls.push(cell);
            frag.appendChild(cell);
          }
          headerRowEl.replaceChildren(frag);
        }

        headerRowEl.style.setProperty("height", `${headerHeight}px`);
        if (hasDataRows) {
          headerRowEl.removeAttribute("tabindex");
        } else {
          headerRowEl.tabIndex = 0;
        }

        for (let c = 0; c < columns.length; c += 1) {
          const col = columns[c];
          const cell = headerCellEls[c];
          const colW = colWidths[c] ?? 120;
          if (col !== undefined && cell !== undefined) {
            cell.setAttribute("aria-colindex", String(c + 1));
            cell.style.setProperty("width", `${colW}px`);
            cell.style.setProperty("height", `${headerHeight}px`);
            if (cell.textContent !== col.header) {
              cell.textContent = col.header;
            }
          }
        }
      };

      const ensureRowPoolSize = (
        targetRows: number,
        colCount: number,
      ): void => {
        while (rowPool.length > targetRows) {
          const removed = rowPool.pop();
          removed?.rowEl.remove();
        }

        for (let i = 0; i < rowPool.length; i += 1) {
          const entry = rowPool[i];
          if (entry !== undefined && entry.cellEls.length !== colCount) {
            entry.cellEls.length = 0;
            const frag = doc.createDocumentFragment();
            for (let c = 0; c < colCount; c += 1) {
              const cell = doc.createElement("div");
              cell.className = "marrow-canvas-grid__cell";
              cell.setAttribute("role", "gridcell");
              cell.style.setProperty("box-sizing", "border-box");
              cell.style.setProperty("overflow", "hidden");
              cell.style.setProperty("white-space", "nowrap");
              entry.cellEls.push(cell);
              frag.appendChild(cell);
            }
            entry.rowEl.replaceChildren(frag);
          }
        }

        while (rowPool.length < targetRows) {
          const rowEl = doc.createElement("div");
          rowEl.className = "marrow-canvas-grid__row";
          rowEl.setAttribute("role", "row");
          rowEl.style.setProperty("position", "absolute");
          rowEl.style.setProperty("left", "0px");
          rowEl.style.setProperty("display", "flex");
          rowEl.style.setProperty("width", "100%");

          const cellEls: HTMLDivElement[] = [];
          for (let c = 0; c < colCount; c += 1) {
            const cell = doc.createElement("div");
            cell.className = "marrow-canvas-grid__cell";
            cell.setAttribute("role", "gridcell");
            cell.style.setProperty("box-sizing", "border-box");
            cell.style.setProperty("overflow", "hidden");
            cell.style.setProperty("white-space", "nowrap");
            cellEls.push(cell);
            rowEl.appendChild(cell);
          }

          gridEl.appendChild(rowEl);
          rowPool.push({ rowEl, cellEls });
        }
      };

      const paintCanvas = (
        snapshot: CanvasDataGridSnapshot<TRow>,
        metrics: ResolvedGridMetrics,
        startRow: number,
        endRow: number,
      ): void => {
        const dpr =
          typeof window !== "undefined" &&
          typeof window.devicePixelRatio === "number" &&
          window.devicePixelRatio > 0
            ? window.devicePixelRatio
            : 1;

        const targetPixelW = Math.max(
          1,
          Math.floor(metrics.viewportWidth * dpr),
        );
        const targetPixelH = Math.max(
          1,
          Math.floor(metrics.viewportHeight * dpr),
        );

        if (canvasEl.width !== targetPixelW) {
          canvasEl.width = targetPixelW;
        }
        if (canvasEl.height !== targetPixelH) {
          canvasEl.height = targetPixelH;
        }
        canvasEl.style.setProperty("width", `${metrics.viewportWidth}px`);
        canvasEl.style.setProperty("height", `${metrics.viewportHeight}px`);

        const ctx = resolveCanvasContext(canvasEl, options);
        if (ctx === null) {
          return;
        }

        const bgSurface = tokens.getResolvedColor("--marrow-bg-surface");
        const bgCanvas = tokens.getResolvedColor("--marrow-bg-canvas");
        const fgPrimary = tokens.getResolvedColor("--marrow-fg-primary");
        const fgMuted = tokens.getResolvedColor("--marrow-fg-muted");
        const borderDefault = tokens.getResolvedColor(
          "--marrow-border-default",
        );
        const accent = tokens.getResolvedColor("--marrow-accent");
        const statusDrift = tokens.getResolvedColor("--marrow-status-drift");
        const statusError = tokens.getResolvedColor("--marrow-status-error");

        const tokenSnap = tokens.getSnapshot();
        const fontSans =
          tokenSnap.design_tokens["--marrow-font-sans"] ??
          "Inter, ui-sans-serif, system-ui";
        const fontMono =
          tokenSnap.design_tokens["--marrow-font-mono"] ??
          "JetBrains Mono, ui-monospace, monospace";

        ctx.save();
        if (typeof ctx.setTransform === "function") {
          ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
        } else {
          ctx.scale(dpr, dpr);
        }

        ctx.clearRect(0, 0, metrics.viewportWidth, metrics.viewportHeight);
        ctx.fillStyle = bgSurface;
        ctx.fillRect(0, 0, metrics.viewportWidth, metrics.viewportHeight);

        const { rows, columns } = snapshot;

        for (let r = startRow; r < endRow; r += 1) {
          const row = rows[r];
          if (row === undefined) {
            continue;
          }
          const rowY = metrics.headerHeight + r * metrics.rowHeight - scrollTop;
          if (
            rowY + metrics.rowHeight < metrics.headerHeight ||
            rowY > metrics.viewportHeight
          ) {
            continue;
          }

          if (r === activeRowIndex) {
            ctx.fillStyle = bgCanvas;
            ctx.fillRect(0, rowY, metrics.viewportWidth, metrics.rowHeight);
            ctx.fillStyle = accent;
            ctx.fillRect(0, rowY, 3, metrics.rowHeight);
          }

          for (let c = 0; c < columns.length; c += 1) {
            const col = columns[c];
            if (col === undefined) {
              continue;
            }
            const colX = metrics.colOffsets[c] ?? 0;
            const colW = metrics.colWidths[c] ?? 120;
            const rawVal = col.getValue(row, r);
            const tone: CanvasCellTone =
              col.getTone !== undefined ? col.getTone(row, r) : "default";

            let fgColor = fgPrimary;
            if (tone === "muted") {
              fgColor = fgMuted;
            } else if (tone === "accent") {
              fgColor = accent;
            } else if (tone === "drift") {
              fgColor = statusDrift;
              ctx.fillStyle = statusDrift;
              ctx.fillRect(colX, rowY, 2, metrics.rowHeight);
            } else if (tone === "error") {
              fgColor = statusError;
              ctx.fillStyle = statusError;
              ctx.fillRect(colX, rowY, 2, metrics.rowHeight);
            }

            ctx.font =
              col.mono === true ? `12px ${fontMono}` : `13px ${fontSans}`;
            ctx.textBaseline = "middle";
            ctx.fillStyle = fgColor;
            ctx.fillText(
              truncateCellLabel(rawVal, colW),
              colX + 12,
              rowY + metrics.rowHeight / 2,
            );

            if (c < columns.length - 1) {
              ctx.fillStyle = borderDefault;
              ctx.fillRect(colX + colW - 1, rowY, 1, metrics.rowHeight);
            }
          }

          ctx.fillStyle = borderDefault;
          ctx.fillRect(
            0,
            rowY + metrics.rowHeight - 1,
            metrics.viewportWidth,
            1,
          );
        }

        ctx.fillStyle = bgCanvas;
        ctx.fillRect(0, 0, metrics.viewportWidth, metrics.headerHeight);

        for (let c = 0; c < columns.length; c += 1) {
          const col = columns[c];
          if (col === undefined) {
            continue;
          }
          const colX = metrics.colOffsets[c] ?? 0;
          const colW = metrics.colWidths[c] ?? 120;
          ctx.font = `600 12px ${fontMono}`;
          ctx.textBaseline = "middle";
          ctx.fillStyle = fgMuted;
          ctx.fillText(
            truncateCellLabel(col.header, colW),
            colX + 12,
            metrics.headerHeight / 2,
          );

          if (c < columns.length - 1) {
            ctx.fillStyle = borderDefault;
            ctx.fillRect(colX + colW - 1, 0, 1, metrics.headerHeight);
          }
        }

        ctx.fillStyle = borderDefault;
        ctx.fillRect(0, metrics.headerHeight - 1, metrics.viewportWidth, 1);

        ctx.restore();
      };

      const renderFrame = (focusActiveRow: boolean): void => {
        if (disposed) {
          return;
        }

        const snapshot = dataPort.getSnapshot();
        const totalRows = snapshot.rows.length;
        const colCount = snapshot.columns.length;
        const metrics = resolveGridMetrics(container, snapshot, tokens);

        if (
          typeof snapshot.selectedRowIndex === "number" &&
          snapshot.selectedRowIndex !== lastExplicitSelection
        ) {
          lastExplicitSelection = snapshot.selectedRowIndex;
          activeRowIndex = snapshot.selectedRowIndex;
        } else if (snapshot.selectedRowIndex === undefined) {
          lastExplicitSelection = undefined;
        }

        if (totalRows === 0) {
          activeRowIndex = 0;
        } else if (activeRowIndex < 0) {
          activeRowIndex = 0;
        } else if (activeRowIndex >= totalRows) {
          activeRowIndex = totalRows - 1;
        }

        const bgSurface = tokens.getResolvedColor("--marrow-bg-surface");
        const bgCanvas = tokens.getResolvedColor("--marrow-bg-canvas");
        const fgPrimary = tokens.getResolvedColor("--marrow-fg-primary");
        const fgMuted = tokens.getResolvedColor("--marrow-fg-muted");
        const borderDefault = tokens.getResolvedColor(
          "--marrow-border-default",
        );

        rootEl.style.setProperty("height", `${metrics.viewportHeight}px`);
        rootEl.style.setProperty("background-color", bgSurface);
        rootEl.style.setProperty("color", fgPrimary);
        rootEl.style.setProperty("border", `1px solid ${borderDefault}`);

        scrollerEl.style.setProperty("height", `${metrics.viewportHeight}px`);
        headerRowEl.style.setProperty("background-color", bgCanvas);
        headerRowEl.style.setProperty("color", fgMuted);

        const totalContentHeight = Math.min(
          MAX_SCROLL_SURFACE_PX,
          metrics.headerHeight + totalRows * metrics.rowHeight,
        );
        const maxScrollTop = Math.max(
          0,
          totalRows * metrics.rowHeight - metrics.bodyViewportHeight,
        );
        if (scrollTop > maxScrollTop) {
          scrollTop = maxScrollTop;
        }
        if (scrollTop < 0) {
          scrollTop = 0;
        }

        const ariaLabel =
          snapshot.ariaLabel.trim().length > 0
            ? snapshot.ariaLabel.trim()
            : "Data grid";
        gridEl.setAttribute("aria-label", ariaLabel);
        gridEl.setAttribute("aria-rowcount", String(totalRows));
        gridEl.setAttribute("aria-colcount", String(Math.max(1, colCount)));
        gridEl.style.setProperty("height", `${totalContentHeight}px`);

        syncHeaderCells(
          snapshot.columns,
          metrics.colWidths,
          metrics.headerHeight,
          totalRows > 0,
        );

        const maxStartRow = Math.max(0, totalRows - metrics.visibleCapacity);
        const rawStartRow = Math.floor(scrollTop / metrics.rowHeight);
        const startRow = Math.min(Math.max(0, rawStartRow), maxStartRow);
        const endRow = Math.min(totalRows, startRow + metrics.visibleCapacity);
        const visibleCount = Math.max(0, endRow - startRow);

        ensureRowPoolSize(visibleCount, colCount);

        const activeInSlice =
          activeRowIndex >= startRow && activeRowIndex < endRow;
        const rovingFocusRow = activeInSlice ? activeRowIndex : startRow;
        let elementToFocus: HTMLDivElement | null = null;

        for (let slotIdx = 0; slotIdx < visibleCount; slotIdx += 1) {
          const rowIdx = startRow + slotIdx;
          const rowData = snapshot.rows[rowIdx];
          const pooled = rowPool[slotIdx];
          if (rowData === undefined || pooled === undefined) {
            continue;
          }

          const isSelected = rowIdx === activeRowIndex;
          const isTabStop = rowIdx === rovingFocusRow;
          const rowTopPx = metrics.headerHeight + rowIdx * metrics.rowHeight;

          pooled.rowEl.setAttribute("aria-rowindex", String(rowIdx + 1));
          pooled.rowEl.setAttribute(
            "aria-selected",
            isSelected ? "true" : "false",
          );
          pooled.rowEl.setAttribute("data-row-index", String(rowIdx));
          if (snapshot.getRowKey !== undefined) {
            pooled.rowEl.setAttribute(
              "data-row-key",
              snapshot.getRowKey(rowData, rowIdx),
            );
          } else {
            pooled.rowEl.removeAttribute("data-row-key");
          }
          pooled.rowEl.tabIndex = isTabStop ? 0 : -1;
          pooled.rowEl.style.setProperty("top", `${rowTopPx}px`);
          pooled.rowEl.style.setProperty("height", `${metrics.rowHeight}px`);
          pooled.rowEl.style.setProperty(
            "background-color",
            isSelected ? bgCanvas : bgSurface,
          );
          pooled.rowEl.style.setProperty("color", fgPrimary);

          if (isSelected) {
            elementToFocus = pooled.rowEl;
          }

          for (let c = 0; c < colCount; c += 1) {
            const col = snapshot.columns[c];
            const cellEl = pooled.cellEls[c];
            const colW = metrics.colWidths[c] ?? 120;
            if (col !== undefined && cellEl !== undefined) {
              const textVal = col.getValue(rowData, rowIdx);
              cellEl.setAttribute("aria-colindex", String(c + 1));
              cellEl.style.setProperty("width", `${colW}px`);
              cellEl.style.setProperty("height", `${metrics.rowHeight}px`);
              if (cellEl.textContent !== textVal) {
                cellEl.textContent = textVal;
              }
            }
          }
        }

        paintCanvas(snapshot, metrics, startRow, endRow);

        if (focusActiveRow && elementToFocus !== null) {
          elementToFocus.focus({ preventScroll: true });
        }
      };

      const ensureRowVisible = (
        rowIndex: number,
        metrics: ResolvedGridMetrics,
      ): void => {
        const sliceHeight = Math.min(
          metrics.bodyViewportHeight,
          metrics.visibleCapacity * metrics.rowHeight,
        );
        const rowTop = rowIndex * metrics.rowHeight;
        const rowBottom = rowTop + metrics.rowHeight;

        if (rowTop < scrollTop) {
          scrollTop = rowTop;
        } else if (rowBottom > scrollTop + sliceHeight) {
          scrollTop = rowBottom - sliceHeight;
        }

        scrollerEl.scrollTop = scrollTop;
        gridEl.scrollTop = scrollTop;
      };

      const handleScrollerScroll = (): void => {
        scrollTop = scrollerEl.scrollTop;
        renderFrame(false);
      };

      const handleGridScroll = (): void => {
        scrollTop = gridEl.scrollTop;
        scrollerEl.scrollTop = scrollTop;
        renderFrame(false);
      };

      const handleKeyDown = (event: KeyboardEvent): void => {
        const snapshot = dataPort.getSnapshot();
        const totalRows = snapshot.rows.length;
        if (totalRows === 0) {
          return;
        }

        if (event.key === "Enter") {
          event.preventDefault();
          const activeRow = snapshot.rows[activeRowIndex];
          if (activeRow !== undefined) {
            snapshot.onActivateRow?.(activeRow, activeRowIndex);
          }
          return;
        }

        const metrics = resolveGridMetrics(container, snapshot, tokens);
        let nextIndex: number | null = null;

        if (event.key === "ArrowDown") {
          nextIndex = Math.min(totalRows - 1, activeRowIndex + 1);
        } else if (event.key === "ArrowUp") {
          nextIndex = Math.max(0, activeRowIndex - 1);
        } else if (event.key === "PageDown") {
          nextIndex = Math.min(
            totalRows - 1,
            activeRowIndex + metrics.pageStep,
          );
        } else if (event.key === "PageUp") {
          nextIndex = Math.max(0, activeRowIndex - metrics.pageStep);
        } else if (event.key === "Home") {
          nextIndex = 0;
        } else if (event.key === "End") {
          nextIndex = totalRows - 1;
        }

        if (nextIndex === null) {
          return;
        }

        event.preventDefault();
        activeRowIndex = nextIndex;
        ensureRowVisible(nextIndex, metrics);
        renderFrame(true);

        const selectedRow = snapshot.rows[nextIndex];
        if (selectedRow !== undefined) {
          snapshot.onSelectRow?.(selectedRow, nextIndex);
        }
      };

      const handleClick = (event: MouseEvent): void => {
        const target = event.target as HTMLElement | null;
        const rowEl = target?.closest<HTMLElement>("[data-row-index]");
        if (!rowEl) {
          return;
        }
        const rawIdx = rowEl.getAttribute("data-row-index");
        if (rawIdx === null) {
          return;
        }
        const parsedIdx = Number(rawIdx);
        const snapshot = dataPort.getSnapshot();
        if (
          !Number.isInteger(parsedIdx) ||
          parsedIdx < 0 ||
          parsedIdx >= snapshot.rows.length
        ) {
          return;
        }
        activeRowIndex = parsedIdx;
        renderFrame(true);
        const selectedRow = snapshot.rows[parsedIdx];
        if (selectedRow !== undefined) {
          snapshot.onSelectRow?.(selectedRow, parsedIdx);
        }
      };

      const handleCopy = (event: ClipboardEvent): void => {
        const snapshot = dataPort.getSnapshot();
        if (snapshot.rows.length === 0) {
          return;
        }
        const selectionText =
          typeof window !== "undefined" &&
          typeof window.getSelection === "function"
            ? (window.getSelection()?.toString() ?? "")
            : "";
        if (selectionText.length > 0) {
          return;
        }
        const activeRow = snapshot.rows[activeRowIndex];
        if (activeRow === undefined || !event.clipboardData) {
          return;
        }
        const values: string[] = [];
        for (let c = 0; c < snapshot.columns.length; c += 1) {
          const col = snapshot.columns[c];
          if (col !== undefined) {
            values.push(col.getValue(activeRow, activeRowIndex));
          }
        }
        event.clipboardData.setData("text/plain", values.join("\t"));
        event.preventDefault();
      };

      scrollerEl.addEventListener("scroll", handleScrollerScroll, {
        passive: true,
      });
      gridEl.addEventListener("scroll", handleGridScroll, { passive: true });
      gridEl.addEventListener("keydown", handleKeyDown);
      gridEl.addEventListener("click", handleClick);
      gridEl.addEventListener("copy", handleCopy);

      const unsubscribeData = dataPort.subscribe(() => {
        renderFrame(false);
      });
      const unsubscribeTokens = tokens.subscribe(() => {
        renderFrame(false);
      });

      renderFrame(false);

      return {
        dispose(): void {
          if (disposed) {
            return;
          }
          disposed = true;
          unsubscribeData();
          unsubscribeTokens();
          scrollerEl.removeEventListener("scroll", handleScrollerScroll);
          gridEl.removeEventListener("scroll", handleGridScroll);
          gridEl.removeEventListener("keydown", handleKeyDown);
          gridEl.removeEventListener("click", handleClick);
          gridEl.removeEventListener("copy", handleCopy);
          container.replaceChildren();
        },
      };
    },
  };
}

export function CanvasDataGrid<TRow>(
  props: CanvasDataGridProps<TRow>,
): ReactElement {
  const {
    tokens,
    className,
    rows,
    columns,
    ariaLabel,
    rowHeightPx,
    headerHeightPx,
    viewportHeightPx,
    viewportWidthPx,
    selectedRowIndex,
    getRowKey,
    onSelectRow,
    onActivateRow,
  } = props;

  const snapshot = useMemo<CanvasDataGridSnapshot<TRow>>(
    () => ({
      rows,
      columns,
      ariaLabel,
      ...(rowHeightPx !== undefined ? { rowHeightPx } : {}),
      ...(headerHeightPx !== undefined ? { headerHeightPx } : {}),
      ...(viewportHeightPx !== undefined ? { viewportHeightPx } : {}),
      ...(viewportWidthPx !== undefined ? { viewportWidthPx } : {}),
      ...(selectedRowIndex !== undefined ? { selectedRowIndex } : {}),
      ...(getRowKey !== undefined ? { getRowKey } : {}),
      ...(onSelectRow !== undefined ? { onSelectRow } : {}),
      ...(onActivateRow !== undefined ? { onActivateRow } : {}),
    }),
    [
      rows,
      columns,
      ariaLabel,
      rowHeightPx,
      headerHeightPx,
      viewportHeightPx,
      viewportWidthPx,
      selectedRowIndex,
      getRowKey,
      onSelectRow,
      onActivateRow,
    ],
  );

  const hostRef = useRef<HTMLDivElement | null>(null);
  const latestSnapshotRef = useRef<CanvasDataGridSnapshot<TRow>>(snapshot);
  latestSnapshotRef.current = snapshot;
  const portRef = useRef<MutableDataPort<CanvasDataGridSnapshot<TRow>> | null>(
    null,
  );

  useLayoutEffect(() => {
    const hostEl = hostRef.current;
    if (hostEl === null) {
      return;
    }
    const port = createDataPort<CanvasDataGridSnapshot<TRow>>(
      latestSnapshotRef.current,
    );
    portRef.current = port;
    const viewportMount = createCanvasDataGridMount<TRow>();
    const disposable = viewportMount.mount(hostEl, port, tokens);
    return () => {
      portRef.current = null;
      disposable.dispose();
    };
  }, [tokens]);

  useLayoutEffect(() => {
    portRef.current?.setSnapshot(snapshot);
  }, [snapshot]);

  const resolvedClassName =
    className !== undefined && className.length > 0
      ? `marrow-canvas-grid-host ${className}`
      : "marrow-canvas-grid-host";

  return <div ref={hostRef} className={resolvedClassName} />;
}
