import { Button, StatusDot } from "@marrow/ui-primitives";
import { Alert } from "@/components/ui/alert";
import { cn } from "cn";

export interface StatusBannerProps {
  tone: "ok" | "drift" | "error" | "muted";
  code?: string;
  message: string;
  actionLabel?: string;
  onAction?: () => void;
  onDismiss?: () => void;
}

function defaultStatusLabel(tone: StatusBannerProps["tone"]): string {
  switch (tone) {
    case "ok":
      return "In sync";
    case "drift":
      return "Drift";
    case "error":
      return "ERROR";
    case "muted":
      return "Notice";
  }
}

export function StatusBanner({
  tone,
  code,
  message,
  actionLabel,
  onAction,
  onDismiss,
}: StatusBannerProps) {
  const dotLabel =
    code && code.trim().length > 0 ? code.trim() : defaultStatusLabel(tone);

  return (
    <Alert
      variant={tone === "error" ? "destructive" : "default"}
      className={cn(
        "marrow-status-banner flex flex-wrap items-center justify-between gap-3",
        tone === "ok" && "border-emerald-500/30 bg-emerald-500/5",
        tone === "drift" && "border-amber-500/30 bg-amber-500/5",
      )}
      data-tone={tone}
      role={tone === "error" ? "alert" : "status"}
    >
      <div className="flex flex-wrap items-center gap-2.5">
        <StatusDot
          status={tone}
          label={dotLabel}
          mono={tone === "error" || Boolean(code)}
        />
        <p className="text-sm text-foreground">{message}</p>
      </div>
      {(onAction !== undefined || onDismiss !== undefined) && (
        <div className="flex items-center gap-2">
          {onAction !== undefined && actionLabel !== undefined && (
            <Button
              type="button"
              variant="secondary"
              compact
              onClick={onAction}
            >
              {actionLabel}
            </Button>
          )}
          {onDismiss !== undefined && (
            <Button type="button" variant="ghost" compact onClick={onDismiss}>
              Dismiss
            </Button>
          )}
        </div>
      )}
    </Alert>
  );
}
