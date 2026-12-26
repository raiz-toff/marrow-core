import React from "react";
import { Input as ShadcnInput } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn } from "cn";

export type InputProps = Omit<
  React.InputHTMLAttributes<HTMLInputElement>,
  "style"
> & {
  label: string;
  hint?: string;
  error?: string;
  mono?: boolean;
  hideLabel?: boolean;
};

export function Input({
  label,
  hint,
  error,
  mono = false,
  hideLabel = false,
  id,
  className,
  "aria-describedby": ariaDescribedBy,
  "aria-invalid": ariaInvalid,
  ...rest
}: InputProps): React.JSX.Element {
  const generatedId = React.useId();
  const inputId = id ?? generatedId;
  const hintId = `${inputId}-hint`;
  const errorId = `${inputId}-error`;

  const describedBy = [
    ariaDescribedBy ?? "",
    hint ? hintId : "",
    error ? errorId : "",
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <div className="space-y-1.5">
      <Label
        htmlFor={inputId}
        className={
          hideLabel
            ? "marrow-sr-only sr-only"
            : "text-xs font-medium text-foreground"
        }
      >
        {label}
      </Label>
      <ShadcnInput
        id={inputId}
        className={cn(
          mono && "marrow-mono font-mono tabular-nums",
          error && "border-destructive focus-visible:ring-destructive/30",
          className,
        )}
        aria-describedby={describedBy || undefined}
        aria-invalid={error ? true : ariaInvalid}
        {...rest}
      />
      {hint ? (
        <p id={hintId} className="text-xs text-muted-foreground">
          {hint}
        </p>
      ) : null}
      {error ? (
        <p
          id={errorId}
          className="text-xs font-medium text-destructive"
          role="alert"
        >
          {error}
        </p>
      ) : null}
    </div>
  );
}
