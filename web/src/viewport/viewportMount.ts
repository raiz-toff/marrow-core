import type { ThemeTokenCache } from "../extensions/tokenSync";
import type { Subscribable } from "../shell/workbenchStore";

export interface ViewportDisposable {
  dispose(): void;
}

export interface ViewportMount<TData> {
  mount(
    container: HTMLElement,
    dataPort: Subscribable<TData>,
    tokens: ThemeTokenCache,
  ): ViewportDisposable;
}

export interface MutableDataPort<TData> extends Subscribable<TData> {
  setSnapshot(next: TData): void;
}

export type TopologyRenderTier = "svg" | "canvas2d" | "webgpu";

export const DOM_TABLE_CELL_CLIFF = 400;
export const SVG_NODE_CLIFF = 400;
export const CANVAS_2D_NODE_CLIFF = 4000;

export function shouldUseCanvasDataGrid(
  rowCount: number,
  colCount: number,
): boolean {
  return rowCount * Math.max(1, colCount) > DOM_TABLE_CELL_CLIFF;
}

export function resolveTopologyRenderTier(
  nodeCount: number,
): TopologyRenderTier {
  if (nodeCount <= SVG_NODE_CLIFF) {
    return "svg";
  }
  if (nodeCount <= CANVAS_2D_NODE_CLIFF) {
    return "canvas2d";
  }
  return "webgpu";
}

export function createDataPort<TData>(initial: TData): MutableDataPort<TData> {
  let current = initial;
  const listeners = new Set<() => void>();

  return {
    getSnapshot(): TData {
      return current;
    },
    setSnapshot(next: TData): void {
      if (Object.is(current, next)) {
        return;
      }
      current = next;
      for (const listener of Array.from(listeners)) {
        listener();
      }
    },
    subscribe(listener: () => void): () => void {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
  };
}
