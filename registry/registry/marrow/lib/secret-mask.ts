export const SECRET_REF_SCHEMES = [
  "vault",
  "env",
  "sops",
  "k8s-secret",
] as const;

export type SecretRefScheme = (typeof SECRET_REF_SCHEMES)[number];

const EMBEDDED_SECRET_URI_RE =
  /\b(vault|env|sops|k8s-secret):\/\/[^\s"',);\]{}>]+/gi;

const STANDALONE_SECRET_URI_RE =
  /^(vault|env|sops|k8s-secret):\/\/([^\s\x00-\x1f?#]+)(?:\?[^\s\x00-\x1f#]*)?(?:#([^\s\x00-\x1f]*))?$/i;

const HEX_TAG_SUFFIX_RE = /^(.*?)(#[0-9a-fA-F]{6})$/;
const HEX6_RE = /^[0-9a-fA-F]{6}$/;

function maskSingleSecretMatch(rawUri: string): string {
  const sepIndex = rawUri.indexOf("://");
  if (sepIndex <= 0) {
    return "[REDACTED_SECRET_REF]";
  }
  const scheme = rawUri.slice(0, sepIndex).toLowerCase();
  let remainder = rawUri.slice(sepIndex + 3);
  let hexTag = "";

  const tagMatch = HEX_TAG_SUFFIX_RE.exec(remainder);
  if (tagMatch !== null) {
    remainder = tagMatch[1] ?? "";
    hexTag = tagMatch[2] ?? "";
  }

  const cleanPath = remainder.split(/[?#]/)[0] ?? "";
  const segments = cleanPath
    .split("/")
    .map((part) => part.trim())
    .filter((part) => part.length > 0 && part !== "\u2026" && part !== "...");

  const leaf = segments.length > 0 ? segments[segments.length - 1] : undefined;
  if (leaf !== undefined && leaf.length > 0) {
    return `${scheme}://\u2026/${leaf}${hexTag}`;
  }
  return "[REDACTED_SECRET_REF]";
}

export function isSecretRefUri(value: unknown): value is string {
  return (
    typeof value === "string" && STANDALONE_SECRET_URI_RE.test(value.trim())
  );
}

export function maskSecretUri(uri: string): string {
  if (typeof uri !== "string" || uri.length === 0) {
    return "[REDACTED_SECRET_REF]";
  }
  const match = STANDALONE_SECRET_URI_RE.exec(uri.trim());
  if (!match) {
    return "[REDACTED_SECRET_REF]";
  }
  const scheme = match[1]?.toLowerCase();
  const rawPath = match[2];
  const fragment = match[3];
  if (!scheme || !rawPath) {
    return "[REDACTED_SECRET_REF]";
  }
  const segments = rawPath
    .split("/")
    .map((seg) => seg.trim())
    .filter((seg) => seg.length > 0 && seg !== "\u2026" && seg !== "...");
  const leaf = segments[segments.length - 1];
  if (!leaf) {
    return "[REDACTED_SECRET_REF]";
  }
  const suffix = fragment && HEX6_RE.test(fragment) ? `#${fragment}` : "";
  return `${scheme}://\u2026/${leaf}${suffix}`;
}

export function maskSecretsInText(input: string): string {
  if (!input.includes("://")) {
    return input;
  }
  return input.replace(EMBEDDED_SECRET_URI_RE, (match) =>
    maskSingleSecretMatch(match),
  );
}
