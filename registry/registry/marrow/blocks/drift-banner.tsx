import * as React from "react";
import { StatusDot } from "@/registry/marrow/blocks/status-dot";
import { cn } from "@/registry/marrow/lib/utils";
import { Button } from "@/registry/marrow/ui/button";

export interface DriftBannerProps {
  branchName: string;
  count: number;
  onAdopt?: () => void;
  adoptLabel?: string;
  className?: string;
}

export function DriftBanner({
  branchName,
  count,
  onAdopt,
  adoptLabel = "Adopt Observed into Branch",
  className,
}: DriftBannerProps): React.JSX.Element {
  const message =
    count === 1
      ? `1 open Drift record exists on ${branchName}.`
      : `${count} open Drift records exist on ${branchName}.`;

  return (
    <div
      data-slot="drift-banner"
      role="status"
      className={cn(
        "flex flex-wrap items-center justify-between gap-3 rounded-lg border border-status-drift/30 bg-[var(--marrow-status-drift-tint)] px-4 py-3",
        className,
      )}
    >
      <div className="flex flex-wrap items-center gap-3">
        <StatusDot status="drift" label="Drift" />
        <span className="text-sm text-foreground">{message}</span>
      </div>
      {onAdopt ? (
        <Button variant="outline" size="sm" onClick={onAdopt}>
          {adoptLabel}
        </Button>
      ) : null}
    </div>
  );
}
