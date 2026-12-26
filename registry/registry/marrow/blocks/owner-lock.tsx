import * as React from "react";
import { LockIcon } from "@/registry/marrow/icons";
import { cn } from "@/registry/marrow/lib/utils";

export interface OwnerLockProps {
  principalId: string;
  className?: string;
}

export function OwnerLock({
  principalId,
  className,
}: OwnerLockProps): React.JSX.Element {
  return (
    <span
      data-slot="owner-lock"
      className={cn(
        "inline-flex items-center gap-1.5 text-xs text-muted-foreground",
        className,
      )}
    >
      <LockIcon size="xs" />
      <span>
        Owner:{" "}
        <span className="font-mono font-medium tabular-nums text-foreground">
          {principalId}
        </span>
      </span>
    </span>
  );
}
