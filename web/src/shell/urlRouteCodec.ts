import { isSecretRefUri } from "../api/secretMask";

export type WorkbenchDomain = "entities" | "branches" | "drift" | "ext" | "system";
export type WorkbenchDrawerId = "diff" | "checks" | "provenance";

export interface WorkbenchQuery {
  readonly lens?: string;
  readonly compare?: string;
  readonly inspect?: string;
  readonly filter?: string;
  readonly drawer?: WorkbenchDrawerId;
  readonly sel?: string;
}

export interface WorkbenchRoute {
  readonly isRootDefault: boolean;
  readonly branchRef: string;
  readonly domain: WorkbenchDomain;
  readonly targetId?: string;
  readonly entityId?: string;
  readonly query: WorkbenchQuery;
}

const DEFAULT_BRANCH_REF = "main";
const DEFAULT_DOMAIN: WorkbenchDomain = "entities";
const MAX_SEGMENT_LENGTH = 128;
const MAX_QUERY_VALUE_LENGTH = 256;

const SORTED_QUERY_KEYS = [
  "compare",
  "drawer",
  "filter",
  "inspect",
  "lens",
  "sel",
] as const;

const CONTROL_CHARS_RE = /[\u0000-\u001F\u007F]/g;
const SECRET_SCHEME_RE = /(vault|env|sops|k8s-secret):\/\//i;
const PASETO_TOKEN_RE = /v4\.(?:public|local)\./i;
const BEARER_PREFIX_RE = /^bearer\s/i;
const UNSAFE_URI_SCHEME_RE = /^(?:javascript|data):/i;

function stripControlChars(input: string): string {
  return input.replace(CONTROL_CHARS_RE, "");
}

function decodeSegment(raw: string): string | null {
  try {
    return stripControlChars(decodeURIComponent(raw));
  } catch {
    return null;
  }
}

function decodeQueryComponent(raw: string): string | null {
  return decodeSegment(raw.replace(/\+/g, " "));
}

function hasTraversalSegment(value: string): boolean {
  const parts = value.split(/[\\/]/);
  for (const part of parts) {
    const trimmedPart = part.trim();
    if (trimmedPart === "." || trimmedPart === "..") {
      return true;
    }
  }
  return false;
}

function isUnsafeUrlValue(value: string, maxLength: number): boolean {
  if (value.length === 0 || value.length > maxLength) {
    return true;
  }
  const trimmed = value.trim();
  if (trimmed.length === 0 || trimmed === "." || trimmed === "..") {
    return true;
  }
  if (hasTraversalSegment(value) || hasTraversalSegment(trimmed)) {
    return true;
  }
  if (isSecretRefUri(value) || SECRET_SCHEME_RE.test(value)) {
    return true;
  }
  if (PASETO_TOKEN_RE.test(value) || BEARER_PREFIX_RE.test(trimmed)) {
    return true;
  }
  if (UNSAFE_URI_SCHEME_RE.test(trimmed)) {
    return true;
  }
  return false;
}

function isWorkbenchDomain(value: string): value is WorkbenchDomain {
  return (
    value === "entities" ||
    value === "branches" ||
    value === "drift" ||
    value === "ext" ||
    value === "system"
  );
}

function isWorkbenchDrawerId(value: string): value is WorkbenchDrawerId {
  return value === "diff" || value === "checks" || value === "provenance";
}

function sanitizeQueryObject(raw: Record<string, string | undefined>): WorkbenchQuery {
  const next: {
    lens?: string;
    compare?: string;
    inspect?: string;
    filter?: string;
    drawer?: WorkbenchDrawerId;
    sel?: string;
  } = {};

  for (const key of SORTED_QUERY_KEYS) {
    const val = raw[key];
    if (typeof val !== "string") {
      continue;
    }
    const clean = stripControlChars(val);
    if (key === "drawer") {
      if (isWorkbenchDrawerId(clean)) {
        next.drawer = clean;
      }
      continue;
    }
    if (!isUnsafeUrlValue(clean, MAX_QUERY_VALUE_LENGTH)) {
      next[key] = clean;
    }
  }

  return Object.freeze(next);
}

function parseQuery(search: string): WorkbenchQuery {
  const rawQuery = search.startsWith("?") ? search.slice(1) : search;
  if (rawQuery.length === 0) {
    return Object.freeze({});
  }

  const seen = new Set<string>();
  const collected: Record<string, string | undefined> = {};

  for (const entry of rawQuery.split("&")) {
    if (entry.length === 0) {
      continue;
    }
    const eqIdx = entry.indexOf("=");
    const rawKey = eqIdx === -1 ? entry : entry.slice(0, eqIdx);
    const rawVal = eqIdx === -1 ? "" : entry.slice(eqIdx + 1);

    const decodedKey = decodeQueryComponent(rawKey);
    if (decodedKey === null || seen.has(decodedKey)) {
      continue;
    }
    if (
      decodedKey !== "compare" &&
      decodedKey !== "drawer" &&
      decodedKey !== "filter" &&
      decodedKey !== "inspect" &&
      decodedKey !== "lens" &&
      decodedKey !== "sel"
    ) {
      continue;
    }
    seen.add(decodedKey);

    const decodedVal = decodeQueryComponent(rawVal);
    if (decodedVal === null) {
      continue;
    }
    collected[decodedKey] = decodedVal;
  }

  return sanitizeQueryObject(collected);
}

function sanitizeSegment(raw: string | undefined): string | undefined {
  if (typeof raw !== "string") {
    return undefined;
  }
  const clean = stripControlChars(raw);
  if (isUnsafeUrlValue(clean, MAX_SEGMENT_LENGTH)) {
    return undefined;
  }
  return clean;
}

export function parseWorkbenchUrl(
  pathname: string,
  search: string,
): WorkbenchRoute {
  const query = parseQuery(search);

  if (
    pathname === "" ||
    pathname === "/" ||
    pathname === "/index.html" ||
    !pathname.startsWith("/@")
  ) {
    return Object.freeze({
      isRootDefault: true,
      branchRef: DEFAULT_BRANCH_REF,
      domain: DEFAULT_DOMAIN,
      query,
    });
  }

  const segments = pathname.slice(2).split("/");
  const rawBranch = segments[0];
  const rawDomain = segments[1];
  const rawTarget = segments[2];
  const rawEntity = segments[3];

  const decodedBranch =
    rawBranch !== undefined ? decodeSegment(rawBranch) : null;
  const branchRef =
    decodedBranch !== null &&
    !isUnsafeUrlValue(decodedBranch, MAX_SEGMENT_LENGTH)
      ? decodedBranch
      : DEFAULT_BRANCH_REF;

  const decodedDomain =
    rawDomain !== undefined ? decodeSegment(rawDomain) : null;
  const domain: WorkbenchDomain =
    decodedDomain !== null && isWorkbenchDomain(decodedDomain)
      ? decodedDomain
      : DEFAULT_DOMAIN;

  let targetId: string | undefined;
  if ((domain === "entities" || domain === "ext") && rawTarget !== undefined) {
    const decodedTarget = decodeSegment(rawTarget);
    if (
      decodedTarget !== null &&
      !isUnsafeUrlValue(decodedTarget, MAX_SEGMENT_LENGTH)
    ) {
      targetId = decodedTarget;
    }
  }

  let entityId: string | undefined;
  if (
    domain === "entities" &&
    targetId !== undefined &&
    rawEntity !== undefined
  ) {
    const decodedEntity = decodeSegment(rawEntity);
    if (
      decodedEntity !== null &&
      !isUnsafeUrlValue(decodedEntity, MAX_SEGMENT_LENGTH)
    ) {
      entityId = decodedEntity;
    }
  }

  const draft: {
    isRootDefault: boolean;
    branchRef: string;
    domain: WorkbenchDomain;
    targetId?: string;
    entityId?: string;
    query: WorkbenchQuery;
  } = {
    isRootDefault: false,
    branchRef,
    domain,
    query,
  };
  if (targetId !== undefined) {
    draft.targetId = targetId;
  }
  if (entityId !== undefined) {
    draft.entityId = entityId;
  }

  return Object.freeze(draft);
}

export function formatWorkbenchUrl(
  route: Omit<WorkbenchRoute, "isRootDefault"> & { isRootDefault?: boolean },
): string {
  const safeBranch = sanitizeSegment(route.branchRef) ?? DEFAULT_BRANCH_REF;
  const safeDomain: WorkbenchDomain = isWorkbenchDomain(route.domain)
    ? route.domain
    : DEFAULT_DOMAIN;

  const safeTarget =
    safeDomain === "entities" || safeDomain === "ext"
      ? sanitizeSegment(route.targetId)
      : undefined;

  const safeEntity =
    safeDomain === "entities" && safeTarget !== undefined
      ? sanitizeSegment(route.entityId)
      : undefined;

  let path = `/@${encodeURIComponent(safeBranch)}/${safeDomain}`;
  if (safeTarget !== undefined) {
    path += `/${encodeURIComponent(safeTarget)}`;
    if (safeEntity !== undefined) {
      path += `/${encodeURIComponent(safeEntity)}`;
    }
  }

  const safeQuery = sanitizeQueryObject({
    compare: route.query.compare,
    drawer: route.query.drawer,
    filter: route.query.filter,
    inspect: route.query.inspect,
    lens: route.query.lens,
    sel: route.query.sel,
  });

  const params = new URLSearchParams();
  for (const key of SORTED_QUERY_KEYS) {
    const val = safeQuery[key];
    if (val !== undefined) {
      params.set(key, val);
    }
  }

  const qs = params.toString();
  return qs.length > 0 ? `${path}?${qs}` : path;
}

export function routesHaveSamePath(
  a: WorkbenchRoute,
  b: WorkbenchRoute,
): boolean {
  return (
    a.branchRef === b.branchRef &&
    a.domain === b.domain &&
    a.targetId === b.targetId &&
    a.entityId === b.entityId
  );
}

export function routesEqual(a: WorkbenchRoute, b: WorkbenchRoute): boolean {
  if (!routesHaveSamePath(a, b)) {
    return false;
  }
  return (
    a.query.compare === b.query.compare &&
    a.query.drawer === b.query.drawer &&
    a.query.filter === b.query.filter &&
    a.query.inspect === b.query.inspect &&
    a.query.lens === b.query.lens &&
    a.query.sel === b.query.sel
  );
}
