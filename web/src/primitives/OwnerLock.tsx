import React from "react";
import { IconLock } from "@tabler/icons-react";
import { Badge } from "@/components/ui/badge";

export interface OwnerLockProps {
  principalId: string;
}

export function OwnerLock({ principalId }: OwnerLockProps): React.JSX.Element {
  return (
    <Badge
      variant="outline"
      className="marrow-owner-lock gap-1.5 text-muted-foreground"
    >
      <IconLock stroke={1.6} className="size-3 shrink-0" aria-hidden="true" />
      <span>
        Owner:{" "}
        <span className="marrow-mono font-mono text-foreground">
          {principalId}
        </span>
      </span>
    </Badge>
  );
}
