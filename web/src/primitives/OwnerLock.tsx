import React from "react";
import "../styles/primitives.css";

export interface OwnerLockProps {
  principalId: string;
}

export function OwnerLock({ principalId }: OwnerLockProps): React.JSX.Element {
  return (
    <span className="marrow-owner-lock">
      <svg
        className="marrow-owner-lock__icon"
        viewBox="0 0 12 12"
        fill="none"
        aria-hidden="true"
        focusable="false"
      >
        <rect
          x="2.5"
          y="5.5"
          width="7"
          height="5"
          rx="1"
          stroke="currentColor"
          strokeWidth="1.2"
        />
        <path
          d="M4 5.5V3.8C4 2.7 4.9 1.8 6 1.8C7.1 1.8 8 2.7 8 3.8V5.5"
          stroke="currentColor"
          strokeWidth="1.2"
        />
      </svg>
      <span>
        Owner: <span className="marrow-mono">{principalId}</span>
      </span>
    </span>
  );
}
