import React from "react";
import { Badge } from "@/components/ui/badge";
import { cn } from "cn";

export interface PlaneChipProps {
  plane: "intended" | "observed";
  untrustedText?: boolean;
}

export function PlaneChip({
  plane,
  untrustedText,
}: PlaneChipProps): React.JSX.Element {
  const text =
    plane === "intended"
      ? "Intended"
      : untrustedText !== false
        ? "Observed · untrusted"
        : "Observed";

  return (
    <Badge
      variant="outline"
      className={cn(
        "marrow-plane-chip font-medium",
        plane === "intended"
          ? "border-border bg-secondary text-secondary-foreground"
          : "border-dashed border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-400",
      )}
    >
      {text}
    </Badge>
  );
}
