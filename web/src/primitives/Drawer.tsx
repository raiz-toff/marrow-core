import React from "react";
import "../styles/primitives.css";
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
      className="marrow-drawer-dialog"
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
        className="marrow-drawer"
        onClick={(event) => event.stopPropagation()}
      >
        <header className="marrow-drawer__header">
          <div className="marrow-drawer__titles">
            <h2 id={titleId} className="marrow-drawer__title">
              {title}
            </h2>
            {subtitle ? (
              <p id={subtitleId} className="marrow-drawer__subtitle marrow-mono">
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
            Close
          </Button>
        </header>
        <div className="marrow-drawer__body">{children}</div>
      </div>
    </dialog>
  );
}
