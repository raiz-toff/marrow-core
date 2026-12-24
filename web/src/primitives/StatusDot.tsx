import React from "react";
import "../styles/primitives.css";

export interface StatusDotProps {
  status: "ok" | "drift" | "error" | "muted";
  label: string;
  mono?: boolean;
}

export function StatusDot({
  status,
  label,
  mono = false,
}: StatusDotProps): React.JSX.Element {
  return (
    <span className="marrow-status">
      <span
        className={`marrow-status__glyph marrow-status__glyph--${status}`}
        aria-hidden="true"
      />
      <span className={mono ? "marrow-mono" : undefined}>{label}</span>
    </span>
  );
}
