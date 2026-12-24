import React from "react";
import "../styles/primitives.css";

export type ButtonProps = Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, "style"> & {
  variant?: "primary" | "secondary" | "ghost" | "danger";
  compact?: boolean;
};

export function Button({
  variant = "secondary",
  compact = false,
  type = "button",
  className,
  children,
  ...rest
}: ButtonProps): React.JSX.Element {
  const classes = [
    "marrow-btn",
    `marrow-btn--${variant}`,
    compact ? "marrow-btn--compact" : "",
    className ?? "",
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <button type={type} className={classes} {...rest}>
      {children}
    </button>
  );
}
