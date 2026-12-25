import { useEffect, useRef, type ReactNode } from "react";

export type ShellViewId = "entities" | "branches" | "drift";

export type WorkbenchRegionId =
  | "topbar"
  | "rail"
  | "nav"
  | "stage"
  | "inspector"
  | "drawer";

export const WORKBENCH_REGION_ORDER: ReadonlyArray<WorkbenchRegionId> = [
  "topbar",
  "rail",
  "nav",
  "stage",
  "inspector",
  "drawer",
];

export const ALLOWED_FORWARDED_SHORTCUTS = [
  "Mod+K",
  "Mod+P",
  "Mod+Shift+D",
  "F6",
  "Shift+F6",
  "Escape",
] as const;

export type AllowedForwardedShortcut =
  (typeof ALLOWED_FORWARDED_SHORTCUTS)[number];

export interface KeyboardRouterProps {
  commandBarOpen: boolean;
  drawerOpen: boolean;
  onToggleCommandBar: () => void;
  onCloseCommandBar: () => void;
  onCloseDrawer: () => void;
  onNavigate: (view: ShellViewId) => void;
  onMoveRow?: (delta: 1 | -1) => void;
  onActivateRow?: () => void;
  onQuickSearch?: () => void;
  onCycleRegion?: (direction: 1 | -1) => void;
  onToggleNav?: () => void;
  onToggleInspector?: () => void;
  onToggleBottomDrawer?: () => void;
  onQuickEntityJump?: () => void;
  onReviewStagedDiff?: () => void;
  onStepDiffHunk?: (direction: 1 | -1) => void;
  chordTimeoutMs?: number;
  children?: ReactNode;
}

const REGION_FOCUSABLE_SELECTOR =
  'button:not(:disabled), [href], select:not(:disabled), input:not(:disabled), textarea:not(:disabled), [tabindex="0"]';

type ArmedChordPrefix = "g" | "]" | "[" | null;

function hasInertState(el: Element): boolean {
  return (
    el.hasAttribute("inert") ||
    (el as HTMLElement & { inert?: boolean }).inert === true
  );
}

function hasHiddenState(el: Element): boolean {
  return el.hasAttribute("hidden") || (el as HTMLElement).hidden === true;
}

function isUnavailableRegionOrNode(
  el: Element,
  stopAt?: ParentNode,
): boolean {
  if (
    hasInertState(el) ||
    hasHiddenState(el) ||
    el.getAttribute("aria-hidden") === "true" ||
    el.getAttribute("data-collapsed") === "true"
  ) {
    return true;
  }
  let ancestor: Element | null = el.parentElement;
  while (ancestor !== null && ancestor !== stopAt) {
    if (
      hasInertState(ancestor) ||
      hasHiddenState(ancestor) ||
      ancestor.getAttribute("aria-hidden") === "true" ||
      ancestor.getAttribute("data-collapsed") === "true"
    ) {
      return true;
    }
    ancestor = ancestor.parentElement;
  }
  return false;
}

function resolveDocument(scope: ParentNode): Document | null {
  if (typeof Document !== "undefined" && scope instanceof Document) {
    return scope;
  }
  if ("ownerDocument" in scope && (scope as Node).ownerDocument !== null) {
    return (scope as Node).ownerDocument;
  }
  return typeof document !== "undefined" ? document : null;
}

export function isAllowedForwardedShortcut(
  val: unknown,
): val is AllowedForwardedShortcut {
  return (
    typeof val === "string" &&
    (ALLOWED_FORWARDED_SHORTCUTS as ReadonlyArray<string>).includes(val)
  );
}

export function cycleWorkbenchRegionFocus(
  direction: 1 | -1,
  root?: ParentNode,
): boolean {
  const scope: ParentNode | null =
    root ?? (typeof document !== "undefined" ? document : null);
  if (scope === null) {
    return false;
  }

  const visible: HTMLElement[] = [];
  for (const regionId of WORKBENCH_REGION_ORDER) {
    const matches = scope.querySelectorAll<HTMLElement>(
      `[data-workbench-region="${regionId}"]`,
    );
    for (const candidate of matches) {
      if (!isUnavailableRegionOrNode(candidate)) {
        visible.push(candidate);
      }
    }
  }

  if (visible.length === 0) {
    return false;
  }

  const doc = resolveDocument(scope);
  const beforeActive = doc?.activeElement ?? null;
  const currentIndex = visible.findIndex(
    (region) => beforeActive !== null && region.contains(beforeActive),
  );
  const targetIndex =
    currentIndex === -1
      ? 0
      : (currentIndex + direction + visible.length) % visible.length;

  const targetRegion = visible[targetIndex];
  if (targetRegion === undefined) {
    return false;
  }

  let focusTarget: HTMLElement | null = null;
  const descendants = targetRegion.querySelectorAll<HTMLElement>(
    REGION_FOCUSABLE_SELECTOR,
  );
  for (const descendant of descendants) {
    if (
      descendant.hasAttribute("disabled") ||
      (descendant as HTMLButtonElement).disabled === true ||
      descendant.getAttribute("aria-disabled") === "true"
    ) {
      continue;
    }
    if (!isUnavailableRegionOrNode(descendant, targetRegion)) {
      focusTarget = descendant;
      break;
    }
  }

  if (focusTarget === null) {
    if (!targetRegion.hasAttribute("tabindex")) {
      targetRegion.tabIndex = -1;
    }
    focusTarget = targetRegion;
  }

  focusTarget.focus();
  return doc !== null
    ? doc.activeElement === focusTarget && doc.activeElement !== beforeActive
    : false;
}

export function handleTablistArrowKey(event: {
  key: string;
  currentTarget: HTMLElement;
  preventDefault: () => void;
}): void {
  if (
    event.key !== "ArrowRight" &&
    event.key !== "ArrowLeft" &&
    event.key !== "Home" &&
    event.key !== "End"
  ) {
    return;
  }

  const container =
    event.currentTarget.getAttribute("role") === "tablist"
      ? event.currentTarget
      : (event.currentTarget.closest<HTMLElement>('[role="tablist"]') ??
        event.currentTarget);
  const isTablistContainer = container.getAttribute("role") === "tablist";

  const tabs = Array.from(
    container.querySelectorAll<HTMLElement>('[role="tab"]'),
  ).filter((tab) => {
    if (isTablistContainer && tab.closest('[role="tablist"]') !== container) {
      return false;
    }
    if (
      tab.hasAttribute("disabled") ||
      (tab as HTMLButtonElement).disabled === true ||
      tab.getAttribute("aria-disabled") === "true"
    ) {
      return false;
    }
    return !isUnavailableRegionOrNode(tab, container);
  });

  if (tabs.length === 0) {
    return;
  }

  const doc = resolveDocument(container);
  const activeEl = doc?.activeElement ?? null;
  let currentIndex = tabs.findIndex(
    (tab) => activeEl !== null && (tab === activeEl || tab.contains(activeEl)),
  );
  if (currentIndex === -1) {
    currentIndex = tabs.findIndex(
      (tab) => tab.getAttribute("aria-selected") === "true",
    );
  }
  if (currentIndex === -1) {
    currentIndex = tabs.findIndex(
      (tab) => tab.getAttribute("tabindex") === "0",
    );
  }

  let nextIndex = 0;
  if (event.key === "Home") {
    nextIndex = 0;
  } else if (event.key === "End") {
    nextIndex = tabs.length - 1;
  } else if (event.key === "ArrowRight") {
    nextIndex = currentIndex === -1 ? 0 : (currentIndex + 1) % tabs.length;
  } else if (event.key === "ArrowLeft") {
    nextIndex =
      currentIndex === -1
        ? tabs.length - 1
        : (currentIndex - 1 + tabs.length) % tabs.length;
  }

  const targetTab = tabs[nextIndex];
  if (targetTab === undefined) {
    return;
  }

  event.preventDefault();
  targetTab.focus();
  if (
    nextIndex !== currentIndex ||
    targetTab.getAttribute("aria-selected") !== "true"
  ) {
    targetTab.click();
  }
}

export function isEditableElement(target: EventTarget | null): boolean {
  if (!(target instanceof Element)) {
    return false;
  }
  if (target instanceof HTMLElement && target.isContentEditable) {
    return true;
  }
  if (
    target.closest(
      'input, textarea, select, [contenteditable=""], [contenteditable="true"], [contenteditable="plaintext-only"]',
    ) !== null
  ) {
    let cursor: Element | null = target;
    while (cursor !== null) {
      const tag = cursor.tagName.toLowerCase();
      if (tag === "input" || tag === "textarea" || tag === "select") {
        return true;
      }
      const attr = cursor.getAttribute("contenteditable");
      if (attr !== null) {
        const lower = attr.trim().toLowerCase();
        return lower === "" || lower === "true" || lower === "plaintext-only";
      }
      cursor = cursor.parentElement;
    }
  }
  return false;
}

export function KeyboardRouter({
  commandBarOpen,
  drawerOpen,
  onToggleCommandBar,
  onCloseCommandBar,
  onCloseDrawer,
  onNavigate,
  onMoveRow,
  onActivateRow,
  onQuickSearch,
  onCycleRegion,
  onToggleNav,
  onToggleInspector,
  onToggleBottomDrawer,
  onQuickEntityJump,
  onReviewStagedDiff,
  onStepDiffHunk,
  chordTimeoutMs = 800,
  children,
}: KeyboardRouterProps) {
  const armedChordRef = useRef<ArmedChordPrefix>(null);
  const chordTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const stateRef = useRef({
    commandBarOpen,
    drawerOpen,
    onToggleCommandBar,
    onCloseCommandBar,
    onCloseDrawer,
    onNavigate,
    onMoveRow,
    onActivateRow,
    onQuickSearch,
    onCycleRegion,
    onToggleNav,
    onToggleInspector,
    onToggleBottomDrawer,
    onQuickEntityJump,
    onReviewStagedDiff,
    onStepDiffHunk,
    chordTimeoutMs,
  });
  stateRef.current = {
    commandBarOpen,
    drawerOpen,
    onToggleCommandBar,
    onCloseCommandBar,
    onCloseDrawer,
    onNavigate,
    onMoveRow,
    onActivateRow,
    onQuickSearch,
    onCycleRegion,
    onToggleNav,
    onToggleInspector,
    onToggleBottomDrawer,
    onQuickEntityJump,
    onReviewStagedDiff,
    onStepDiffHunk,
    chordTimeoutMs,
  };

  useEffect(() => {
    function clearChord(): void {
      armedChordRef.current = null;
      if (chordTimerRef.current !== null) {
        clearTimeout(chordTimerRef.current);
        chordTimerRef.current = null;
      }
    }

    function armChord(prefix: Exclude<ArmedChordPrefix, null>): void {
      clearChord();
      armedChordRef.current = prefix;
      chordTimerRef.current = setTimeout(() => {
        armedChordRef.current = null;
        chordTimerRef.current = null;
      }, stateRef.current.chordTimeoutMs);
    }

    function runCycleRegion(direction: 1 | -1): void {
      const current = stateRef.current;
      if (current.onCycleRegion !== undefined) {
        current.onCycleRegion(direction);
      } else {
        cycleWorkbenchRegionFocus(direction);
      }
    }

    function runEscapeDismiss(): boolean {
      const current = stateRef.current;
      if (current.commandBarOpen) {
        current.onCloseCommandBar();
        return true;
      }
      if (current.drawerOpen) {
        current.onCloseDrawer();
        return true;
      }
      const activeEl =
        typeof document !== "undefined" ? document.activeElement : null;
      if (activeEl instanceof HTMLElement && isEditableElement(activeEl)) {
        activeEl.blur();
        return true;
      }
      return false;
    }

    function handleKeyDown(event: KeyboardEvent): void {
      const current = stateRef.current;
      const lowerKey = event.key.toLowerCase();
      const modOnly =
        (event.metaKey || event.ctrlKey) && !event.altKey && !event.shiftKey;

      if (
        event.key === "F6" &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey
      ) {
        event.preventDefault();
        clearChord();
        runCycleRegion(event.shiftKey ? -1 : 1);
        return;
      }

      if (modOnly && lowerKey === "k") {
        event.preventDefault();
        clearChord();
        current.onToggleCommandBar();
        return;
      }

      if (modOnly && lowerKey === "p") {
        event.preventDefault();
        clearChord();
        (current.onQuickEntityJump ?? current.onToggleCommandBar)();
        return;
      }

      if (
        (event.metaKey || event.ctrlKey) &&
        event.shiftKey &&
        !event.altKey &&
        lowerKey === "d"
      ) {
        clearChord();
        if (current.onReviewStagedDiff !== undefined) {
          event.preventDefault();
          current.onReviewStagedDiff();
        }
        return;
      }

      if (modOnly && lowerKey === "b") {
        clearChord();
        if (current.onToggleNav !== undefined) {
          event.preventDefault();
          current.onToggleNav();
        }
        return;
      }

      if (modOnly && lowerKey === "j") {
        clearChord();
        if (current.onToggleBottomDrawer !== undefined) {
          event.preventDefault();
          current.onToggleBottomDrawer();
        }
        return;
      }

      if (
        (event.metaKey || event.ctrlKey) &&
        event.altKey &&
        !event.shiftKey &&
        lowerKey === "i"
      ) {
        clearChord();
        if (current.onToggleInspector !== undefined) {
          event.preventDefault();
          current.onToggleInspector();
        }
        return;
      }

      if (
        event.key === "Escape" &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey
      ) {
        clearChord();
        if (runEscapeDismiss()) {
          event.preventDefault();
        }
        return;
      }

      const activeEl =
        typeof document !== "undefined" ? document.activeElement : null;
      if (isEditableElement(event.target) || isEditableElement(activeEl)) {
        clearChord();
        return;
      }

      if (current.commandBarOpen) {
        clearChord();
        return;
      }

      if (event.metaKey || event.ctrlKey || event.altKey) {
        clearChord();
        return;
      }

      const armed = armedChordRef.current;
      if (armed !== null) {
        clearChord();
        if (armed === "g") {
          if (lowerKey === "d") {
            event.preventDefault();
            current.onNavigate("drift");
            return;
          }
          if (lowerKey === "b") {
            event.preventDefault();
            current.onNavigate("branches");
            return;
          }
          if (lowerKey === "l") {
            event.preventDefault();
            current.onNavigate("entities");
            return;
          }
        } else if (armed === "]" && lowerKey === "c" && !event.shiftKey) {
          event.preventDefault();
          current.onStepDiffHunk?.(1);
          return;
        } else if (armed === "[" && lowerKey === "c" && !event.shiftKey) {
          event.preventDefault();
          current.onStepDiffHunk?.(-1);
          return;
        }

        if (event.key === "g") {
          event.preventDefault();
          armChord("g");
          return;
        }
        if (event.key === "]") {
          event.preventDefault();
          armChord("]");
          return;
        }
        if (event.key === "[") {
          event.preventDefault();
          armChord("[");
          return;
        }
        return;
      }

      if (event.key === "g") {
        event.preventDefault();
        armChord("g");
        return;
      }

      if (event.key === "]") {
        event.preventDefault();
        armChord("]");
        return;
      }

      if (event.key === "[") {
        event.preventDefault();
        armChord("[");
        return;
      }

      if (event.key === "j") {
        event.preventDefault();
        current.onMoveRow?.(1);
        return;
      }

      if (event.key === "k") {
        event.preventDefault();
        current.onMoveRow?.(-1);
        return;
      }

      if (event.key === "/") {
        event.preventDefault();
        if (current.onQuickSearch !== undefined) {
          current.onQuickSearch();
        } else {
          current.onToggleCommandBar();
        }
        return;
      }

      if (event.key === "Enter" && !event.shiftKey) {
        const targetEl = event.target instanceof Element ? event.target : null;
        if (
          targetEl !== null &&
          targetEl.closest('button, a, summary, [role="button"]') !== null
        ) {
          return;
        }
        if (current.onActivateRow !== undefined) {
          event.preventDefault();
          current.onActivateRow();
        }
      }
    }

    function handleForwardedShortcut(event: Event): void {
      const detail = (event as CustomEvent<unknown>).detail;
      const rawShortcut =
        typeof detail === "object" && detail !== null && "shortcut" in detail
          ? (detail as { shortcut: unknown }).shortcut
          : undefined;
      if (!isAllowedForwardedShortcut(rawShortcut)) {
        return;
      }

      clearChord();
      const current = stateRef.current;
      switch (rawShortcut) {
        case "Mod+K":
          current.onToggleCommandBar();
          return;
        case "Mod+P":
          (current.onQuickEntityJump ?? current.onToggleCommandBar)();
          return;
        case "Mod+Shift+D":
          current.onReviewStagedDiff?.();
          return;
        case "F6":
          runCycleRegion(1);
          return;
        case "Shift+F6":
          runCycleRegion(-1);
          return;
        case "Escape": {
          if (!runEscapeDismiss()) {
            const activeEl =
              typeof document !== "undefined" ? document.activeElement : null;
            if (
              activeEl instanceof HTMLElement &&
              activeEl.tagName.toLowerCase() === "iframe"
            ) {
              activeEl.blur();
            }
          }
          return;
        }
      }
    }

    window.addEventListener("keydown", handleKeyDown);
    window.addEventListener(
      "marrow:forwarded-shortcut",
      handleForwardedShortcut,
    );
    return () => {
      clearChord();
      window.removeEventListener("keydown", handleKeyDown);
      window.removeEventListener(
        "marrow:forwarded-shortcut",
        handleForwardedShortcut,
      );
    };
  }, []);

  return <>{children}</>;
}
