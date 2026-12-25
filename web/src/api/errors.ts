import { maskSecretsInText } from "./secretMask";
import type { ApiErrorPayload, MergeConflictItem } from "./types";

const FILLER_PHRASES_RE =
  /\b(?:please\s+|oops[,!.\s]*|something went wrong[,!.\s]*)/gi;

function cleanFragment(raw: string | undefined, fallback: string): string {
  if (typeof raw !== "string") {
    return fallback;
  }
  const stripped = maskSecretsInText(raw)
    .replace(FILLER_PHRASES_RE, "")
    .replace(/\s+/g, " ")
    .trim()
    .replace(/[.]+$/, "");
  return stripped.length > 0 ? stripped : fallback;
}

function readWitnessString(
  witness: Record<string, unknown> | undefined,
  key: string,
): string | undefined {
  const val = witness?.[key];
  return typeof val === "string" && val.trim().length > 0
    ? maskSecretsInText(val.trim())
    : undefined;
}

function readWitnessNumber(
  witness: Record<string, unknown> | undefined,
  key: string,
): number | undefined {
  const val = witness?.[key];
  return typeof val === "number" && Number.isFinite(val) ? val : undefined;
}

function resolveWitnessRecord(
  source: ApiErrorPayload | Record<string, unknown> | undefined,
): Record<string, unknown> | undefined {
  if (
    source === undefined ||
    source === null ||
    typeof source !== "object" ||
    Array.isArray(source)
  ) {
    return undefined;
  }
  const record = source as Record<string, unknown>;
  if (
    typeof record.witness === "object" &&
    record.witness !== null &&
    !Array.isArray(record.witness)
  ) {
    return record.witness as Record<string, unknown>;
  }
  return record;
}

function readMaskedStringList(raw: unknown): string[] | undefined {
  if (!Array.isArray(raw)) {
    return undefined;
  }
  const out: string[] = [];
  for (const entry of raw) {
    if (typeof entry === "string" && entry.trim().length > 0) {
      out.push(maskSecretsInText(entry.trim()));
    }
  }
  return out.length > 0 ? out : undefined;
}

export function extractFreeGapsHint(
  source: ApiErrorPayload | Record<string, unknown> | undefined,
): string[] | undefined {
  const witness = resolveWitnessRecord(source);
  if (witness === undefined) {
    return undefined;
  }
  return readMaskedStringList(witness.free_gaps_hint ?? witness.FreeGapsHint);
}

export function extractCycleWitnessPath(
  source: ApiErrorPayload | Record<string, unknown> | undefined,
): string[] | undefined {
  const witness = resolveWitnessRecord(source);
  if (witness === undefined) {
    return undefined;
  }
  return readMaskedStringList(
    witness.cycle_witness_path ??
      witness.CycleWitnessPath ??
      witness.path ??
      witness.Path,
  );
}

export function extractWitnessConflicts(
  source: ApiErrorPayload | Record<string, unknown> | undefined,
): MergeConflictItem[] | undefined {
  const witness = resolveWitnessRecord(source);
  const raw = witness?.conflicts ?? witness?.Conflicts;
  if (!Array.isArray(raw)) {
    return undefined;
  }
  const out: MergeConflictItem[] = [];
  for (const entry of raw) {
    if (typeof entry !== "object" || entry === null || Array.isArray(entry)) {
      continue;
    }
    const item = entry as Record<string, unknown>;
    const kind =
      typeof (item.kind ?? item.Kind ?? item.conflict_kind ?? item.ConflictKind) ===
      "string"
        ? maskSecretsInText(
            String(
              item.kind ?? item.Kind ?? item.conflict_kind ?? item.ConflictKind,
            ),
          )
        : "value_vs_value";
    const conflict: MergeConflictItem = { kind };
    const kindId = item.kind_id ?? item.KindID;
    if (typeof kindId === "string" && kindId.length > 0) {
      conflict.kind_id = maskSecretsInText(kindId);
    }
    const entityId = item.entity_id ?? item.EntityID;
    if (typeof entityId === "string" && entityId.length > 0) {
      conflict.entity_id = maskSecretsInText(entityId);
    }
    const field = item.field ?? item.Field;
    if (typeof field === "string" && field.length > 0) {
      conflict.field = maskSecretsInText(field);
    }
    if ("base_value" in item || "BaseValue" in item) {
      conflict.base_value = item.base_value ?? item.BaseValue;
    }
    if ("source_value" in item || "SourceValue" in item) {
      conflict.source_value = item.source_value ?? item.SourceValue;
    }
    if ("target_value" in item || "TargetValue" in item) {
      conflict.target_value = item.target_value ?? item.TargetValue;
    }
    const msg = item.message ?? item.Message;
    if (typeof msg === "string" && msg.length > 0) {
      conflict.message = maskSecretsInText(msg);
    }
    const hint = item.fix_hint ?? item.FixHint;
    if (typeof hint === "string" && hint.length > 0) {
      conflict.fix_hint = maskSecretsInText(hint);
    }
    out.push(conflict);
  }
  return out.length > 0 ? out : undefined;
}

export function formatApiError(error: ApiErrorPayload): string {
  const code = cleanFragment(error.code, "API_ERROR");

  switch (code) {
    case "CONSTRAINT_VIOLATION": {
      const kind = cleanFragment(error.constraint_kind, "invariant");
      const field = cleanFragment(
        error.field ?? readWitnessString(error.witness, "field"),
        "field",
      );
      const collidingId = cleanFragment(
        readWitnessString(error.witness, "entity_id") ?? error.entity_id,
        "existing Entity",
      );
      const hint = cleanFragment(error.fix_hint, "check Schema Kind rules");
      return `CONSTRAINT_VIOLATION (${kind}): ${field} conflicts with ${collidingId}. Use a valid value: ${hint}.`;
    }

    case "FIELD_OWNER_VIOLATION": {
      const firstRejected = error.rejected?.[0];
      const principalId = cleanFragment(
        error.principal_id ??
          firstRejected?.owner ??
          firstRejected?.principal_id,
        "external Principal",
      );
      const field = cleanFragment(
        error.field ?? firstRejected?.field,
        "target field",
      );
      return `FIELD_OWNER_VIOLATION: ${principalId} owns ${field}. Request an ownership handoff to edit.`;
    }

    case "REVERT_CONFLICT": {
      const conflicts = extractWitnessConflicts(error.witness);
      const count =
        error.error_count ??
        readWitnessNumber(error.witness, "count") ??
        (conflicts !== undefined ? conflicts.length : 1);
      const targetId = cleanFragment(
        error.entity_id ?? readWitnessString(error.witness, "provenance_id"),
        "Provenance Record",
      );
      return `REVERT_CONFLICT (${targetId}): Later commits modified ${count} target fields. Resolve Branch conflicts or force revert.`;
    }

    case "MERGE_CONFLICT": {
      const conflicts = extractWitnessConflicts(error.witness);
      const count =
        error.error_count ??
        readWitnessNumber(error.witness, "count") ??
        (conflicts !== undefined ? conflicts.length : 1);
      const idSuffix =
        typeof error.entity_id === "string" && error.entity_id.trim().length > 0
          ? ` (${cleanFragment(error.entity_id, "Branch")})`
          : "";
      return `MERGE_CONFLICT${idSuffix}: Branch merge found ${count} conflicting fields. Rebase the Branch to resolve conflicts.`;
    }

    case "CONTEXT_CHANGED": {
      return "CONTEXT_CHANGED: The Active Branch Context changed. Check the target Branch and retry.";
    }

    case "DRY_RUN_BUSY": {
      return "DRY_RUN_BUSY: The dry-run queue is full. Retry after 1 second.";
    }

    case "SCHEMA_INCOMPATIBLE": {
      const fromBundle = cleanFragment(
        error.from_bundle ?? readWitnessString(error.witness, "from"),
        "base",
      );
      const toBundle = cleanFragment(
        error.to_bundle ?? readWitnessString(error.witness, "to"),
        "head",
      );
      const count =
        error.error_count ??
        readWitnessNumber(error.witness, "count") ??
        1;
      return `SCHEMA_INCOMPATIBLE (${fromBundle} to ${toBundle}): Rebase the Branch to fix ${count} errors.`;
    }

    case "DIRECT_MAIN_WRITE_FORBIDDEN": {
      const idSuffix =
        typeof error.entity_id === "string" && error.entity_id.trim().length > 0
          ? ` (${cleanFragment(error.entity_id, "main")})`
          : "";
      return `DIRECT_MAIN_WRITE_FORBIDDEN${idSuffix}: Branch main rejects direct writes. Open a Branch and merge.`;
    }

    case "EXTERNAL_CHECK_BLOCKED": {
      return "EXTERNAL_CHECK_BLOCKED: Required external proposal checks have not passed on the current Snapshot.";
    }

    case "UNAUTHENTICATED": {
      return "UNAUTHENTICATED: Request requires a valid PASETO Bearer token. Enter a Bearer token to continue.";
    }

    case "PRINCIPAL_REVOKED": {
      return "PRINCIPAL_REVOKED: The kernel rejected this revoked Principal token. Authenticate with a new Bearer token.";
    }

    default: {
      const targetId =
        typeof error.entity_id === "string" && error.entity_id.trim().length > 0
          ? ` (${cleanFragment(error.entity_id, "record")})`
          : "";
      const fact = cleanFragment(
        error.message,
        "The kernel rejected this request",
      );
      const action = cleanFragment(
        error.fix_hint,
        "Check the request parameters and retry",
      );
      return `${code}${targetId}: ${fact}. ${action}.`;
    }
  }
}

export function formatEmptyEntityListMessage(
  kindName: string,
  snapshotId: string,
): string {
  const safeKind = cleanFragment(kindName, "Schema Kind");
  const safeSnap = cleanFragment(snapshotId, "0@0");
  return `No ${safeKind} Entities exist on ${safeSnap}. Open a Branch to add one.`;
}

export function formatEmptyDriftMessage(branchName: string): string {
  const safeBranch = cleanFragment(branchName, "main");
  return `No open Drift exists on ${safeBranch}. Intended and observed values match.`;
}

export function formatTruncatedListMessage(
  shownCount: number,
  totalAtLeast: number,
  reason: string,
): string {
  const safeReason = cleanFragment(reason, "scan cap");
  return `Showing ${shownCount} of >=${totalAtLeast} items (${safeReason}). Filter results or load next page.`;
}

export function formatStaleExternalCheckMessage(
  checkName: string,
  oldSnapshotId: string,
  currentSnapshotId: string,
): string {
  const safeName = cleanFragment(checkName, "external check");
  const safeOld = cleanFragment(oldSnapshotId, "0@0");
  const safeCurrent = cleanFragment(currentSnapshotId, "0@0");
  return `Check ${safeName} ran on ${safeOld}. Run it again on ${safeCurrent}.`;
}

export class MarrowApiError extends Error {
  public readonly status: number;
  public readonly code: string;
  public readonly payload: ApiErrorPayload;
  public readonly userMessage: string;

  constructor(status: number, payload: ApiErrorPayload) {
    const formatted = formatApiError(payload);
    super(formatted);
    this.name = "MarrowApiError";
    this.status = status;
    this.code = payload.code || "API_ERROR";
    this.payload = payload;
    this.userMessage = formatted;
  }
}
