import React from "react";
import "../styles/primitives.css";

export interface SurfaceProps
  extends Omit<
    React.HTMLAttributes<HTMLElement>,
    "className" | "children" | "style"
  > {
  as?: "section" | "div" | "aside" | "header" | "main";
  border?: "all" | "bottom" | "right" | "top" | "left" | "none";
  padded?: boolean;
  className?: string;
  children?: React.ReactNode;
  inert?: boolean;
}

export function Surface({
  as: Component = "div",
  border = "all",
  padded = false,
  className,
  children,
  "aria-label": ariaLabel,
  role,
  ...rest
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
      {...rest}
      className={classes}
      aria-label={ariaLabel}
      role={role ?? (Component === "div" && ariaLabel ? "region" : undefined)}
    >
      {children}
    </Component>
  );
}
