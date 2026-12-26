import React from "react";
import { Badge } from "@/components/ui/badge";
import { cn } from "cn";

export interface StatusDotProps {
  status: "ok" | "drift" | "error" | "muted";
  label: string;
  mono?: boolean;
}

export function StatusDot({
  status,
  label,
  mono = false,
}: StatusDotProps): React.JSX.Element {
  return (
    <Badge
      variant="outline"
      className={cn(
        "marrow-status gap-1.5 font-medium",
        status === "ok" &&
          "border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400",
        status === "drift" &&
          "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400",
        status === "error" &&
          "border-destructive/30 bg-destructive/10 text-destructive",
        status === "muted" && "text-muted-foreground",
      )}
    >
      <span
        className={cn(
          "size-1.5 shrink-0 rounded-full",
          status === "ok" && "bg-emerald-500",
          status === "drift" && "bg-amber-500",
          status === "error" && "bg-destructive",
          status === "muted" && "bg-muted-foreground",
        )}
        aria-hidden="true"
      />
      <span className={mono ? "marrow-mono font-mono tabular-nums" : undefined}>
        {label}
      </span>
    </Badge>
  );
}
