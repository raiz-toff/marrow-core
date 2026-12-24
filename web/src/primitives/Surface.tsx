import React from "react";
import "../styles/primitives.css";

export interface SurfaceProps {
  as?: "section" | "div" | "aside" | "header" | "main";
  border?: "all" | "bottom" | "right" | "top" | "left" | "none";
  padded?: boolean;
  className?: string;
  children?: React.ReactNode;
  "aria-label"?: string;
}

export function Surface({
  as: Component = "div",
  border = "all",
  padded = false,
  className,
  children,
  "aria-label": ariaLabel,
}: SurfaceProps): React.JSX.Element {
  const classes = [
    "marrow-surface",
    `marrow-surface--border-${border}`,
    padded ? "marrow-surface--padded" : "",
    className ?? "",
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <Component
      className={classes}
      aria-label={ariaLabel}
      role={Component === "div" && ariaLabel ? "region" : undefined}
    >
      {children}
    </Component>
  );
}
