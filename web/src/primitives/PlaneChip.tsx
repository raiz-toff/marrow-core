import React from "react";
import "../styles/primitives.css";

export interface PlaneChipProps {
  plane: "intended" | "observed";
  untrustedText?: boolean;
}

export function PlaneChip({
  plane,
  untrustedText,
}: PlaneChipProps): React.JSX.Element {
  const text =
    plane === "intended"
      ? "Intended"
      : untrustedText !== false
        ? "Observed · untrusted"
        : "Observed";

  return (
    <span className={`marrow-plane-chip marrow-plane-chip--${plane}`}>
      {text}
    </span>
  );
}
