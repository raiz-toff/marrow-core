export const SECRET_REF_SCHEMES = ["vault", "env", "sops", "k8s-secret"] as const;

export type SecretRefScheme = (typeof SECRET_REF_SCHEMES)[number];

const EMBEDDED_SECRET_URI_RE =
  /\b(vault|env|sops|k8s-secret):\/\/[^\s"',);\]{}>]+/gi;

const STANDALONE_SECRET_URI_RE =
  /^(vault|env|sops|k8s-secret):\/\/[^\s"',);\]{}>]+$/i;

const HEX_TAG_SUFFIX_RE = /^(.*?)(#[0-9a-fA-F]{6})$/;

function maskSingleSecretMatch(rawUri: string): string {
  const sepIndex = rawUri.indexOf("://");
  if (sepIndex <= 0) {
    return rawUri;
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
  return `${scheme}://\u2026${hexTag}`;
}

export function isSecretRefUri(value: unknown): value is string {
  return typeof value === "string" && STANDALONE_SECRET_URI_RE.test(value.trim());
}

export function maskSecretUri(uri: string): string {
  const trimmed = uri.trim();
  if (STANDALONE_SECRET_URI_RE.test(trimmed)) {
    return maskSingleSecretMatch(trimmed);
  }
  return maskSecretsInText(uri);
}

export function maskSecretsInText(input: string): string {
  if (!input.includes("://")) {
    return input;
  }
  return input.replace(EMBEDDED_SECRET_URI_RE, (match) =>
    maskSingleSecretMatch(match),
  );
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return false;
  }
  const proto = Object.getPrototypeOf(value) as unknown;
  return proto === Object.prototype || proto === null;
}

function sanitizeInternal(value: unknown, seen: WeakSet<object>): unknown {
  if (typeof value === "string") {
    return maskSecretsInText(value);
  }
  if (typeof value !== "object" || value === null) {
    return value;
  }
  if (seen.has(value)) {
    return null;
  }
  seen.add(value);

  if (Array.isArray(value)) {
    return value.map((item) => sanitizeInternal(item, seen));
  }

  if (isPlainObject(value)) {
    const out: Record<string, unknown> = {};
    for (const [key, entry] of Object.entries(value)) {
      if (key === "__proto__" || key === "constructor" || key === "prototype") {
        continue;
      }
      const safeKey = maskSecretsInText(key);
      out[safeKey] = sanitizeInternal(entry, seen);
    }
    return out;
  }

  return value;
}

export function sanitizeSecretPayload<T>(payload: T): T {
  return sanitizeInternal(payload, new WeakSet<object>()) as T;
}
