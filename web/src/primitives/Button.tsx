import React from "react";
import { Button as ShadcnButton } from "@/components/ui/button";

export type ButtonProps = Omit<
  React.ButtonHTMLAttributes<HTMLButtonElement>,
  "style"
> & {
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
  const mappedVariant =
    variant === "primary"
      ? "default"
      : variant === "danger"
        ? "destructive"
        : variant === "ghost"
          ? "ghost"
          : "outline";

  return (
    <ShadcnButton
      type={type}
      variant={mappedVariant}
      size={compact ? "sm" : "default"}
      className={className}
      {...rest}
    >
      {children}
    </ShadcnButton>
  );
}
