import React from "react";
import { IconKey } from "@tabler/icons-react";
import { Badge } from "@/components/ui/badge";

export interface SecretPillProps {
  value: string;
  label?: string;
}

const SECRET_SCHEME_RE =
  /^(vault|env|sops|k8s-secret):\/\/([^\s\x00-\x1f?#]+)(?:\?[^\s\x00-\x1f#]*)?(?:#([^\s\x00-\x1f]*))?$/;
const HEX6_RE = /^[0-9a-fA-F]{6}$/;

function formatSecretUri(raw: string): string {
  if (typeof raw !== "string" || raw.length === 0) {
    return "[REDACTED_SECRET_REF]";
  }
  const match = SECRET_SCHEME_RE.exec(raw);
  if (!match) {
    return "[REDACTED_SECRET_REF]";
  }
  const scheme = match[1];
  const rawPath = match[2];
  const fragment = match[3];
  if (!scheme || !rawPath) {
    return "[REDACTED_SECRET_REF]";
  }
  const segments = rawPath
    .split("/")
    .filter((seg) => seg.length > 0 && seg !== "…" && seg !== "...");
  const leaf = segments[segments.length - 1];
  if (!leaf) {
    return "[REDACTED_SECRET_REF]";
  }
  const suffix = fragment && HEX6_RE.test(fragment) ? `#${fragment}` : "";
  return `${scheme}://…/${leaf}${suffix}`;
}

export function SecretPill({
  value,
  label,
}: SecretPillProps): React.JSX.Element {
  const masked = formatSecretUri(value);
  return (
    <Badge
      variant="secondary"
      className="marrow-secret-pill gap-1.5 font-normal"
    >
      <IconKey stroke={1.6} className="size-3 shrink-0" aria-hidden="true" />
      {label ? <span className="text-muted-foreground">{label}:</span> : null}
      <code className="marrow-mono font-mono text-xs">{masked}</code>
    </Badge>
  );
}
