import * as React from "react";
import { cn } from "@/registry/marrow/lib/utils";

export interface PlaneChipProps {
  plane: "intended" | "observed";
  untrustedText?: boolean;
  className?: string;
}

export function PlaneChip({
  plane,
  untrustedText = true,
  className,
}: PlaneChipProps): React.JSX.Element {
  const label =
    plane === "intended"
      ? "Intended"
      : untrustedText
        ? "Observed \u00b7 untrusted"
        : "Observed";

  return (
    <span
      data-slot="plane-chip"
      className={cn(
        "inline-flex h-5 shrink-0 items-center rounded-md border px-2 font-sans text-[11px] font-medium whitespace-nowrap",
        plane === "intended"
          ? "border-solid border-border bg-card text-foreground shadow-xs"
          : "border-dashed border-border bg-muted/60 text-muted-foreground",
        className,
      )}
    >
      {label}
    </span>
  );
}
