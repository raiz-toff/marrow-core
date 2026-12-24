import { Button, StatusDot } from "@marrow/ui-primitives";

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
    <div
      className="marrow-status-banner"
      data-tone={tone}
      role={tone === "error" ? "alert" : "status"}
    >
      <div className="marrow-status-banner-main">
        <StatusDot
          status={tone}
          label={dotLabel}
          mono={tone === "error" || Boolean(code)}
        />
        <p className="marrow-status-banner-text">{message}</p>
      </div>
      {(onAction !== undefined || onDismiss !== undefined) && (
        <div className="marrow-status-banner-actions">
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
    </div>
  );
}
