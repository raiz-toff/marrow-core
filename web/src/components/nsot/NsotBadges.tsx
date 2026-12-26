import {
  IconAlertTriangle,
  IconArrowsLeftRight,
  IconBoxMultiple,
  IconDatabase,
  IconGitBranch,
  IconNetwork,
  IconPlugConnected,
  IconRoute,
  IconServer,
  IconServer2,
  IconWorld,
} from "@tabler/icons-react";
import { Badge } from "@/components/ui/badge";
import { cn } from "cn";
import type { NsotKindMeta } from "../../lib/nsotCatalog";

export function NsotKindIcon({
  iconKey,
  className,
}: {
  iconKey: NsotKindMeta["iconKey"];
  className?: string;
}) {
  const cls = cn("size-4 shrink-0", className);
  switch (iconKey) {
    case "device":
      return <IconServer2 stroke={1.6} className={cls} aria-hidden="true" />;
    case "rack":
      return <IconServer stroke={1.6} className={cls} aria-hidden="true" />;
    case "slot":
      return <IconBoxMultiple stroke={1.6} className={cls} aria-hidden="true" />;
    case "interface":
      return (
        <IconArrowsLeftRight stroke={1.6} className={cls} aria-hidden="true" />
      );
    case "endpoint":
      return (
        <IconPlugConnected stroke={1.6} className={cls} aria-hidden="true" />
      );
    case "prefix":
      return <IconNetwork stroke={1.6} className={cls} aria-hidden="true" />;
    case "vrf":
      return <IconWorld stroke={1.6} className={cls} aria-hidden="true" />;
    case "bgp":
      return <IconRoute stroke={1.6} className={cls} aria-hidden="true" />;
    default:
      return <IconDatabase stroke={1.6} className={cls} aria-hidden="true" />;
  }
}

export function NsotStatusBadge({
  tone,
  label,
  className,
}: {
  tone: "ok" | "warn" | "error" | "info" | "muted";
  label: string;
  className?: string;
}) {
  const toneClasses =
    tone === "ok"
      ? "border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400"
      : tone === "warn"
        ? "border-amber-500/30 bg-amber-500/10 text-amber-700 dark:text-amber-400"
        : tone === "error"
          ? "border-red-500/30 bg-red-500/10 text-red-700 dark:text-red-400"
          : tone === "info"
            ? "border-blue-500/30 bg-blue-500/10 text-blue-700 dark:text-blue-400"
            : "border-border bg-muted text-muted-foreground";

  const dotClasses =
    tone === "ok"
      ? "bg-emerald-500"
      : tone === "warn"
        ? "bg-amber-500"
        : tone === "error"
          ? "bg-red-500"
          : tone === "info"
            ? "bg-blue-500"
            : "bg-muted-foreground";

  return (
    <Badge
      variant="outline"
      className={cn(
        "gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium capitalize",
        toneClasses,
        className,
      )}
    >
      <span
        className={cn("size-1.5 shrink-0 rounded-full", dotClasses)}
        aria-hidden="true"
      />
      <span>{label}</span>
    </Badge>
  );
}

export { IconAlertTriangle, IconGitBranch };
