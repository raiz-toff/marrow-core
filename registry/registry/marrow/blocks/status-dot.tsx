import * as React from "react";
import { cn } from "@/registry/marrow/lib/utils";

const GLYPH_CLASSES = {
  ok: "rounded-full bg-status-ok",
  drift: "rounded-full bg-status-drift",
  muted: "rounded-full bg-muted-foreground",
  error: "rotate-45 rounded-[1px] bg-status-error",
} as const;

export interface StatusDotProps {
  status: keyof typeof GLYPH_CLASSES;
  label: string;
  mono?: boolean;
  className?: string;
}

export function StatusDot({
  status,
  label,
  mono = false,
  className,
}: StatusDotProps): React.JSX.Element {
  return (
    <span
      data-slot="status-dot"
      className={cn(
        "inline-flex items-center gap-2 text-xs font-medium text-foreground",
        className,
      )}
    >
      <span
        aria-hidden="true"
        className={cn("inline-block size-1.5 shrink-0", GLYPH_CLASSES[status])}
      />
      <span className={cn(mono && "font-mono tabular-nums")}>{label}</span>
    </span>
  );
}
