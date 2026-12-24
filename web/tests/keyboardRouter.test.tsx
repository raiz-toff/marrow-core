import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  KeyboardRouter,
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

describe("KeyboardRouter chord navigation, input suppression, and Escape priority", () => {
  let container: HTMLDivElement;
  let root: Root;

  beforeEach(() => {
    container = document.createElement("div");
    document.body.appendChild(container);
    root = createRoot(container);
  });

  afterEach(() => {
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

  it("suppresses j, k, Enter, /, and g chords across input, textarea, select, and contenteditable elements", () => {
    const cb = renderRouter();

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
      });
    }

    expect(cb.onMoveRow).not.toHaveBeenCalled();
    expect(cb.onActivateRow).not.toHaveBeenCalled();
    expect(cb.onQuickSearch).not.toHaveBeenCalled();
    expect(cb.onNavigate).not.toHaveBeenCalled();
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
});
