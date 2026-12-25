import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  ALLOWED_FORWARDED_SHORTCUTS,
  KeyboardRouter,
  WORKBENCH_REGION_ORDER,
  cycleWorkbenchRegionFocus,
  handleTablistArrowKey,
  isAllowedForwardedShortcut,
  type AllowedForwardedShortcut,
  type KeyboardRouterProps,
} from "../src/shell/KeyboardRouter";

(
  globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }
).IS_REACT_ACT_ENVIRONMENT = true;

function fireKey(
  target: EventTarget,
  key: string,
  init: KeyboardEventInit = {},
): KeyboardEvent {
  const event = new KeyboardEvent("keydown", {
    key,
    bubbles: true,
    cancelable: true,
    ...init,
  });
  target.dispatchEvent(event);
  return event;
}

function fireForwardedShortcut(shortcut: unknown): void {
  window.dispatchEvent(
    new CustomEvent("marrow:forwarded-shortcut", {
      detail: { shortcut },
    }),
  );
}

describe("KeyboardRouter chord navigation, input suppression, and Escape priority", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(() => {
    vi.useRealTimers();
    act(() => {
      root.unmount();
    });
    container.remove();
    vi.restoreAllMocks();
  });

  function renderRouter(overrides: Partial<KeyboardRouterProps> = {}) {
    const callbacks = {
      onToggleCommandBar: vi.fn(),
      onCloseCommandBar: vi.fn(),
      onCloseDrawer: vi.fn(),
      onNavigate: vi.fn(),
      onMoveRow: vi.fn(),
      onActivateRow: vi.fn(),
      onQuickSearch: vi.fn(),
    };

    act(() => {
      root.render(
        <KeyboardRouter
          commandBarOpen={false}
          drawerOpen={false}
          {...callbacks}
          {...overrides}
        >
          <div>
            <input data-testid="text-input" type="text" />
            <textarea data-testid="text-area" />
            <select data-testid="select-box">
              <option value="0">main</option>
            </select>
            <div
              data-testid="ce-true"
              contentEditable="true"
              suppressContentEditableWarning
            >
              <span data-testid="ce-nested">Editable text</span>
            </div>
            <div
              data-testid="ce-empty"
              contentEditable=""
              suppressContentEditableWarning
            />
            <div data-testid="plain-surface" tabIndex={-1}>
              Read-only surface
            </div>
          </div>
        </KeyboardRouter>,
      );
    });

    return callbacks;
  }

  it("routes j, k, Enter, /, and g d / g b / g l chords when focus is outside editable controls", () => {
    const cb = renderRouter();
    const surface = container.querySelector(
      '[data-testid="plain-surface"]',
    ) as HTMLDivElement;
    surface.focus();

    act(() => {
      fireKey(surface, "j");
      fireKey(surface, "k");
      fireKey(surface, "Enter");
      fireKey(surface, "/");
    });

    expect(cb.onMoveRow).toHaveBeenNthCalledWith(1, 1);
    expect(cb.onMoveRow).toHaveBeenNthCalledWith(2, -1);
    expect(cb.onActivateRow).toHaveBeenCalledTimes(1);
    expect(cb.onQuickSearch).toHaveBeenCalledTimes(1);

    act(() => {
      fireKey(surface, "g");
      fireKey(surface, "d");
      fireKey(surface, "g");
      fireKey(surface, "b");
      fireKey(surface, "g");
      fireKey(surface, "l");
    });

    expect(cb.onNavigate).toHaveBeenNthCalledWith(1, "drift");
    expect(cb.onNavigate).toHaveBeenNthCalledWith(2, "branches");
    expect(cb.onNavigate).toHaveBeenNthCalledWith(3, "entities");
  });

  it("suppresses j, k, Enter, /, g, and diff hunk chords across input, textarea, select, and contenteditable elements", () => {
    const onStepDiffHunk = vi.fn();
    const cb = renderRouter({ onStepDiffHunk });

    const editableSelectors = [
      '[data-testid="text-input"]',
      '[data-testid="text-area"]',
      '[data-testid="select-box"]',
      '[data-testid="ce-true"]',
      '[data-testid="ce-nested"]',
      '[data-testid="ce-empty"]',
    ];

    for (const selector of editableSelectors) {
      const el = container.querySelector(selector) as HTMLElement;
      el.focus();

      act(() => {
        fireKey(el, "j");
        fireKey(el, "k");
        fireKey(el, "/");
        fireKey(el, "Enter");
        fireKey(el, "g");
        fireKey(el, "d");
        fireKey(el, "g");
        fireKey(el, "b");
        fireKey(el, "g");
        fireKey(el, "l");
        fireKey(el, "]");
        fireKey(el, "c");
        fireKey(el, "[");
        fireKey(el, "c");
      });
    }

    expect(cb.onMoveRow).not.toHaveBeenCalled();
    expect(cb.onActivateRow).not.toHaveBeenCalled();
    expect(cb.onQuickSearch).not.toHaveBeenCalled();
    expect(cb.onNavigate).not.toHaveBeenCalled();
    expect(onStepDiffHunk).not.toHaveBeenCalled();
  });

  it("toggles CommandBar on Cmd+K and Ctrl+K even while an input has focus", () => {
    const cb = renderRouter();
    const input = container.querySelector(
      '[data-testid="text-input"]',
    ) as HTMLInputElement;
    input.focus();

    act(() => {
      const metaEvt = fireKey(input, "k", { metaKey: true });
      const ctrlEvt = fireKey(input, "K", { ctrlKey: true });
      expect(metaEvt.defaultPrevented).toBe(true);
      expect(ctrlEvt.defaultPrevented).toBe(true);
    });

    expect(cb.onToggleCommandBar).toHaveBeenCalledTimes(2);
  });

  it("enforces Escape priority: CommandBar -> Drawer -> blur active editable element", () => {
    const bothOpen = renderRouter({ commandBarOpen: true, drawerOpen: true });
    act(() => {
      fireKey(document.body, "Escape");
    });
    expect(bothOpen.onCloseCommandBar).toHaveBeenCalledTimes(1);
    expect(bothOpen.onCloseDrawer).not.toHaveBeenCalled();

    const drawerOnly = renderRouter({
      commandBarOpen: false,
      drawerOpen: true,
    });
    act(() => {
      fireKey(document.body, "Escape");
    });
    expect(drawerOnly.onCloseCommandBar).not.toHaveBeenCalled();
    expect(drawerOnly.onCloseDrawer).toHaveBeenCalledTimes(1);

    const noneOpen = renderRouter({ commandBarOpen: false, drawerOpen: false });
    const input = container.querySelector(
      '[data-testid="text-input"]',
    ) as HTMLInputElement;
    input.focus();
    expect(document.activeElement).toBe(input);

    act(() => {
      fireKey(input, "Escape");
    });
    expect(noneOpen.onCloseCommandBar).not.toHaveBeenCalled();
    expect(noneOpen.onCloseDrawer).not.toHaveBeenCalled();
    expect(document.activeElement).not.toBe(input);
  });

  it("cycles F6 and Shift+F6 across WORKBENCH_REGION_ORDER while skipping inert, hidden, and collapsed regions", () => {
    expect(WORKBENCH_REGION_ORDER).toEqual([
      "topbar",
      "rail",
      "nav",
      "stage",
      "inspector",
      "drawer",
    ]);

    act(() => {
      root.render(
        <KeyboardRouter
          commandBarOpen={false}
          drawerOpen={false}
          onToggleCommandBar={vi.fn()}
          onCloseCommandBar={vi.fn()}
          onCloseDrawer={vi.fn()}
          onNavigate={vi.fn()}
        >
          <div>
            <section data-workbench-region="stage">
              <input data-testid="stage-input" type="text" />
            </section>
            <header data-workbench-region="topbar">
              <button type="button" disabled>
                Disabled action
              </button>
              <button type="button" data-testid="topbar-btn">
                Branch Switcher
              </button>
            </header>
            <nav data-workbench-region="rail">
              <button type="button" data-testid="rail-btn">
                Rail item
              </button>
            </nav>
            <aside data-workbench-region="nav" data-collapsed="true">
              <button type="button" data-testid="nav-collapsed-btn">
                Collapsed nav
              </button>
            </aside>
            <aside data-workbench-region="inspector" data-testid="inspector-el">
              <button type="button" data-testid="inspector-btn">
                Inspector action
              </button>
            </aside>
            <div data-testid="ancestor-inert-wrap">
              <aside data-workbench-region="nav" data-testid="ancestor-inert-nav">
                <button type="button">Ancestor inert nav</button>
              </aside>
            </div>
            <aside data-workbench-region="nav" aria-hidden="true">
              <button type="button">Aria-hidden nav</button>
            </aside>
            <aside data-workbench-region="nav" hidden>
              <button type="button">Hidden nav</button>
            </aside>
            <section data-workbench-region="drawer" data-testid="empty-drawer">
              <span>Empty region without controls</span>
            </section>
          </div>
        </KeyboardRouter>,
      );
    });

    const inspectorEl = container.querySelector(
      '[data-testid="inspector-el"]',
    ) as HTMLElement & { inert?: boolean };
    inspectorEl.setAttribute("inert", "");
    inspectorEl.inert = true;

    const ancestorInertWrap = container.querySelector(
      '[data-testid="ancestor-inert-wrap"]',
    ) as HTMLElement;
    ancestorInertWrap.setAttribute("inert", "");

    const topbarBtn = container.querySelector(
      '[data-testid="topbar-btn"]',
    ) as HTMLButtonElement;
    const railBtn = container.querySelector(
      '[data-testid="rail-btn"]',
    ) as HTMLButtonElement;
    const stageInput = container.querySelector(
      '[data-testid="stage-input"]',
    ) as HTMLInputElement;
    const emptyDrawer = container.querySelector(
      '[data-testid="empty-drawer"]',
    ) as HTMLElement;

    document.body.focus();
    expect(cycleWorkbenchRegionFocus(1, container)).toBe(true);
    expect(document.activeElement).toBe(topbarBtn);

    act(() => {
      const f6FromTopbar = fireKey(topbarBtn, "F6");
      expect(f6FromTopbar.defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(railBtn);

    act(() => {
      fireKey(railBtn, "F6");
    });
    expect(document.activeElement).toBe(stageInput);

    act(() => {
      const f6FromInput = fireKey(stageInput, "F6");
      expect(f6FromInput.defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(emptyDrawer);
    expect(emptyDrawer.getAttribute("tabindex")).toBe("-1");

    act(() => {
      fireKey(emptyDrawer, "F6");
    });
    expect(document.activeElement).toBe(topbarBtn);

    act(() => {
      const shiftF6 = fireKey(topbarBtn, "F6", { shiftKey: true });
      expect(shiftF6.defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(emptyDrawer);

    act(() => {
      fireKey(emptyDrawer, "F6", { shiftKey: true });
    });
    expect(document.activeElement).toBe(stageInput);
  });

  it("routes Mod+B, Ctrl/Cmd+Alt+I, Mod+J, Mod+P, Mod+Shift+D, and ]c / [c diff hunk chords", () => {
    vi.useFakeTimers();

    const onToggleNav = vi.fn();
    const onToggleInspector = vi.fn();
    const onToggleBottomDrawer = vi.fn();
    const onQuickEntityJump = vi.fn();
    const onReviewStagedDiff = vi.fn();
    const onStepDiffHunk = vi.fn();
    const onCycleRegion = vi.fn();

    const cb = renderRouter({
      onToggleNav,
      onToggleInspector,
      onToggleBottomDrawer,
      onQuickEntityJump,
      onReviewStagedDiff,
      onStepDiffHunk,
      onCycleRegion,
      chordTimeoutMs: 400,
    });

    const input = container.querySelector(
      '[data-testid="text-input"]',
    ) as HTMLInputElement;
    input.focus();

    act(() => {
      expect(fireKey(input, "b", { ctrlKey: true }).defaultPrevented).toBe(
        true,
      );
      expect(fireKey(input, "j", { metaKey: true }).defaultPrevented).toBe(
        true,
      );
      expect(
        fireKey(input, "i", { ctrlKey: true, altKey: true }).defaultPrevented,
      ).toBe(true);
      expect(
        fireKey(input, "I", { metaKey: true, altKey: true }).defaultPrevented,
      ).toBe(true);
      expect(fireKey(input, "p", { metaKey: true }).defaultPrevented).toBe(
        true,
      );
      expect(
        fireKey(input, "D", { ctrlKey: true, shiftKey: true }).defaultPrevented,
      ).toBe(true);
      expect(fireKey(input, "F6").defaultPrevented).toBe(true);
      expect(fireKey(input, "F6", { shiftKey: true }).defaultPrevented).toBe(
        true,
      );
    });

    expect(onToggleNav).toHaveBeenCalledTimes(1);
    expect(onToggleBottomDrawer).toHaveBeenCalledTimes(1);
    expect(onToggleInspector).toHaveBeenCalledTimes(2);
    expect(onQuickEntityJump).toHaveBeenCalledTimes(1);
    expect(cb.onToggleCommandBar).not.toHaveBeenCalled();
    expect(onReviewStagedDiff).toHaveBeenCalledTimes(1);
    expect(onCycleRegion).toHaveBeenNthCalledWith(1, 1);
    expect(onCycleRegion).toHaveBeenNthCalledWith(2, -1);

    const surface = container.querySelector(
      '[data-testid="plain-surface"]',
    ) as HTMLDivElement;
    surface.focus();

    act(() => {
      fireKey(surface, "]");
      fireKey(surface, "c");
      fireKey(surface, "[");
      fireKey(surface, "c");
    });

    expect(onStepDiffHunk).toHaveBeenNthCalledWith(1, 1);
    expect(onStepDiffHunk).toHaveBeenNthCalledWith(2, -1);

    act(() => {
      fireKey(surface, "]");
      vi.advanceTimersByTime(450);
      fireKey(surface, "c");
    });
    expect(onStepDiffHunk).toHaveBeenCalledTimes(2);

    const fallbackCb = renderRouter();
    act(() => {
      expect(fireKey(surface, "p", { ctrlKey: true }).defaultPrevented).toBe(
        true,
      );
      expect(
        fireKey(surface, "d", { ctrlKey: true, shiftKey: true })
          .defaultPrevented,
      ).toBe(false);
    });
    expect(fallbackCb.onToggleCommandBar).toHaveBeenCalledTimes(1);
  });

  it("executes allowlisted marrow:forwarded-shortcut events and rejects non-allowlisted values", () => {
    expect(ALLOWED_FORWARDED_SHORTCUTS).toEqual([
      "Mod+K",
      "Mod+P",
      "Mod+Shift+D",
      "F6",
      "Shift+F6",
      "Escape",
    ]);

    for (const valid of ALLOWED_FORWARDED_SHORTCUTS) {
      expect(isAllowedForwardedShortcut(valid)).toBe(true);
    }
    expect(isAllowedForwardedShortcut("Mod+B")).toBe(false);
    expect(isAllowedForwardedShortcut("j")).toBe(false);
    expect(isAllowedForwardedShortcut("")).toBe(false);
    expect(isAllowedForwardedShortcut(null)).toBe(false);
    expect(isAllowedForwardedShortcut(42)).toBe(false);

    const onQuickEntityJump = vi.fn();
    const onReviewStagedDiff = vi.fn();
    const onCycleRegion = vi.fn();

    const cb = renderRouter({
      drawerOpen: true,
      onQuickEntityJump,
      onReviewStagedDiff,
      onCycleRegion,
    });

    const allowedSequence: ReadonlyArray<AllowedForwardedShortcut> = [
      "Mod+K",
      "Mod+P",
      "Mod+Shift+D",
      "F6",
      "Shift+F6",
      "Escape",
    ];

    act(() => {
      for (const shortcut of allowedSequence) {
        fireForwardedShortcut(shortcut);
      }
      fireForwardedShortcut("Mod+B");
      fireForwardedShortcut("g d");
      fireForwardedShortcut(undefined);
    });

    expect(cb.onToggleCommandBar).toHaveBeenCalledTimes(1);
    expect(onQuickEntityJump).toHaveBeenCalledTimes(1);
    expect(onReviewStagedDiff).toHaveBeenCalledTimes(1);
    expect(onCycleRegion).toHaveBeenNthCalledWith(1, 1);
    expect(onCycleRegion).toHaveBeenNthCalledWith(2, -1);
    expect(cb.onCloseDrawer).toHaveBeenCalledTimes(1);
  });

  it("navigates enabled tabs with wrap-around via handleTablistArrowKey", () => {
    const clicks: string[] = [];

    act(() => {
      root.render(
        <div role="tablist" data-testid="tablist" onKeyDown={handleTablistArrowKey}>
          <button
            type="button"
            role="tab"
            data-testid="tab-spec"
            aria-selected="true"
            tabIndex={0}
            onClick={() => clicks.push("spec")}
          >
            Intended
          </button>
          <button
            type="button"
            role="tab"
            data-testid="tab-disabled"
            disabled
            tabIndex={-1}
            onClick={() => clicks.push("disabled")}
          >
            Disabled
          </button>
          <button
            type="button"
            role="tab"
            data-testid="tab-obs"
            aria-selected="false"
            tabIndex={-1}
            onClick={() => clicks.push("obs")}
          >
            Observed
          </button>
          <button
            type="button"
            role="tab"
            data-testid="tab-aria-disabled"
            aria-disabled="true"
            tabIndex={-1}
            onClick={() => clicks.push("aria-disabled")}
          >
            Locked
          </button>
          <button
            type="button"
            role="tab"
            data-testid="tab-drift"
            aria-selected="false"
            tabIndex={-1}
            onClick={() => clicks.push("drift")}
          >
            Drift
          </button>
        </div>,
      );
    });

    const tabSpec = container.querySelector(
      '[data-testid="tab-spec"]',
    ) as HTMLButtonElement;
    const tabObs = container.querySelector(
      '[data-testid="tab-obs"]',
    ) as HTMLButtonElement;
    const tabDrift = container.querySelector(
      '[data-testid="tab-drift"]',
    ) as HTMLButtonElement;

    tabSpec.focus();

    act(() => {
      expect(fireKey(tabSpec, "ArrowRight").defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(tabObs);

    act(() => {
      expect(fireKey(tabObs, "ArrowRight").defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(tabDrift);

    act(() => {
      expect(fireKey(tabDrift, "ArrowRight").defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(tabSpec);

    act(() => {
      expect(fireKey(tabSpec, "ArrowLeft").defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(tabDrift);

    act(() => {
      expect(fireKey(tabDrift, "Home").defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(tabSpec);

    act(() => {
      expect(fireKey(tabSpec, "End").defaultPrevented).toBe(true);
    });
    expect(document.activeElement).toBe(tabDrift);

    expect(clicks).toEqual(["obs", "drift", "spec", "drift", "spec", "drift"]);
  });
});
