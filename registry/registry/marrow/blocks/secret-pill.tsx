import * as React from "react";
import { maskSecretUri } from "@/registry/marrow/lib/secret-mask";
import { cn } from "@/registry/marrow/lib/utils";

export interface SecretPillProps {
  value: string;
  label?: string;
  className?: string;
}

export function SecretPill({
  value,
  label,
  className,
}: SecretPillProps): React.JSX.Element {
  const masked = maskSecretUri(value);

  return (
    <span
      data-slot="secret-pill"
      className={cn(
        "inline-flex h-6 items-center gap-1.5 rounded-md border border-border bg-muted/60 px-2 text-xs text-foreground",
        className,
      )}
    >
      {label ? (
        <span className="font-sans text-muted-foreground">{label}:</span>
      ) : null}
      <code className="font-mono text-[11px] tabular-nums text-foreground">
        {masked}
      </code>
    </span>
  );
}
