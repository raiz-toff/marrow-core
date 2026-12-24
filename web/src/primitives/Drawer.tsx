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

  if (!open) {
    return null;
  }

  return (
    <div className="marrow-drawer-backdrop" onClick={onClose}>
      <div
        className="marrow-drawer"
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        aria-describedby={subtitle ? subtitleId : undefined}
        tabIndex={-1}
        onClick={(event) => event.stopPropagation()}
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.stopPropagation();
            onClose();
          }
        }}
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
    </div>
  );
}
