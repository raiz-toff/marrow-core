import React from "react";
import { IconX } from "@tabler/icons-react";
import { Button } from "./Button";

export interface DrawerProps {
  open: boolean;
  title: string;
  subtitle?: string;
  onClose: () => void;
  children?: React.ReactNode;
}

export function Drawer({
  open,
  title,
  subtitle,
  onClose,
  children,
}: DrawerProps): React.JSX.Element | null {
  const titleId = React.useId();
  const subtitleId = React.useId();
  const dialogRef = React.useRef<HTMLDialogElement | null>(null);

  React.useLayoutEffect(() => {
    if (!open) {
      return;
    }
    const el = dialogRef.current;
    if (!el) {
      return;
    }
    if (!el.open) {
      if (typeof el.showModal === "function") {
        try {
          el.showModal();
        } catch {
          el.setAttribute("open", "");
        }
      } else {
        el.setAttribute("open", "");
      }
      if (!el.open) {
        el.setAttribute("open", "");
      }
    }
  }, [open]);

  if (!open) {
    return null;
  }

  return (
    <dialog
      ref={dialogRef}
      className="marrow-drawer-dialog fixed inset-0 z-50 m-0 h-dvh max-h-dvh w-dvw max-w-none bg-transparent p-0 text-foreground backdrop:bg-black/50"
      aria-labelledby={titleId}
      aria-describedby={subtitle ? subtitleId : undefined}
      tabIndex={-1}
      onCancel={(event) => {
        event.preventDefault();
        onClose();
      }}
      onClick={(event) => {
        if (event.target === dialogRef.current) {
          onClose();
        }
      }}
      onKeyDown={(event) => {
        if (event.key === "Escape") {
          event.stopPropagation();
          onClose();
        }
      }}
    >
      <div
        className="ml-auto flex h-full w-full max-w-xl flex-col border-l border-border bg-background text-foreground shadow-2xl"
        onClick={(event) => event.stopPropagation()}
      >
        <header className="flex shrink-0 items-start justify-between gap-4 border-b border-border px-6 py-4">
          <div className="min-w-0 space-y-1">
            <h2
              id={titleId}
              className="text-base font-semibold tracking-tight text-foreground"
            >
              {title}
            </h2>
            {subtitle ? (
              <p
                id={subtitleId}
                className="text-xs text-muted-foreground"
              >
                {subtitle}
              </p>
            ) : null}
          </div>
          <Button
            variant="ghost"
            compact
            onClick={onClose}
            aria-label="Close drawer"
          >
            <IconX stroke={1.6} className="size-4" aria-hidden="true" />
            <span>Close</span>
          </Button>
        </header>
        <div className="marrow-drawer__body flex-1 space-y-5 overflow-y-auto p-6">
          {children}
        </div>
      </div>
    </dialog>
  );
}
