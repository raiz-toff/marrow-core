import React from "react";
import "../styles/primitives.css";

export type InputProps = Omit<React.InputHTMLAttributes<HTMLInputElement>, "style"> & {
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

  const inputClasses = [
    "marrow-field__input",
    mono ? "marrow-mono" : "",
    error ? "marrow-field__input--error" : "",
    className ?? "",
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <div className="marrow-field">
      <label
        htmlFor={inputId}
        className={hideLabel ? "marrow-sr-only" : "marrow-field__label"}
      >
        {label}
      </label>
      <input
        id={inputId}
        className={inputClasses}
        aria-describedby={describedBy || undefined}
        aria-invalid={error ? true : ariaInvalid}
        {...rest}
      />
      {hint ? (
        <div id={hintId} className="marrow-field__hint">
          {hint}
        </div>
      ) : null}
      {error ? (
        <div id={errorId} className="marrow-field__error" role="alert">
          {error}
        </div>
      ) : null}
    </div>
  );
}
