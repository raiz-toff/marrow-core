import React from "react";
import { cn } from "cn";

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
  return (
    <Component
      {...rest}
      className={cn(
        "bg-card text-card-foreground",
        border === "all" && "rounded-xl border border-border shadow-2xs",
        border === "bottom" && "border-b border-border",
        border === "top" && "border-t border-border",
        border === "left" && "border-l border-border",
        border === "right" && "border-r border-border",
        padded && "p-5",
        className,
      )}
      aria-label={ariaLabel}
      role={role ?? (Component === "div" && ariaLabel ? "region" : undefined)}
    >
      {children}
    </Component>
  );
}
