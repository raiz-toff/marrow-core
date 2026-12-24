import { useEffect, useRef, type ReactNode } from "react";

export type ShellViewId = "entities" | "branches" | "drift";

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
  chordTimeoutMs?: number;
  children?: ReactNode;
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
  chordTimeoutMs = 800,
  children,
}: KeyboardRouterProps) {
  const gChordArmedRef = useRef(false);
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
    chordTimeoutMs,
  };

  useEffect(() => {
    function clearGChord(): void {
      gChordArmedRef.current = false;
      if (chordTimerRef.current !== null) {
        clearTimeout(chordTimerRef.current);
        chordTimerRef.current = null;
      }
    }

    function armGChord(): void {
      clearGChord();
      gChordArmedRef.current = true;
      chordTimerRef.current = setTimeout(() => {
        gChordArmedRef.current = false;
        chordTimerRef.current = null;
      }, stateRef.current.chordTimeoutMs);
    }

    function handleKeyDown(event: KeyboardEvent): void {
      const current = stateRef.current;
      const lowerKey = event.key.toLowerCase();

      if (
        (event.metaKey || event.ctrlKey) &&
        !event.altKey &&
        !event.shiftKey &&
        lowerKey === "k"
      ) {
        event.preventDefault();
        clearGChord();
        current.onToggleCommandBar();
        return;
      }

      if (
        event.key === "Escape" &&
        !event.metaKey &&
        !event.ctrlKey &&
        !event.altKey
      ) {
        clearGChord();
        if (current.commandBarOpen) {
          event.preventDefault();
          current.onCloseCommandBar();
          return;
        }
        if (current.drawerOpen) {
          event.preventDefault();
          current.onCloseDrawer();
          return;
        }
        const activeEl =
          typeof document !== "undefined" ? document.activeElement : null;
        if (activeEl instanceof HTMLElement && isEditableElement(activeEl)) {
          event.preventDefault();
          activeEl.blur();
          return;
        }
        return;
      }

      const activeEl =
        typeof document !== "undefined" ? document.activeElement : null;
      if (isEditableElement(event.target) || isEditableElement(activeEl)) {
        clearGChord();
        return;
      }

      if (current.commandBarOpen) {
        clearGChord();
        return;
      }

      if (event.metaKey || event.ctrlKey || event.altKey) {
        clearGChord();
        return;
      }

      if (gChordArmedRef.current) {
        clearGChord();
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
        if (lowerKey === "g" && !event.shiftKey) {
          event.preventDefault();
          armGChord();
          return;
        }
        return;
      }

      if (event.key === "g") {
        event.preventDefault();
        armGChord();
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

    window.addEventListener("keydown", handleKeyDown);
    return () => {
      clearGChord();
      window.removeEventListener("keydown", handleKeyDown);
    };
  }, []);

  return <>{children}</>;
}
