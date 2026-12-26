import { MarrowApiError } from "./errors";
import { sanitizeSecretPayload } from "./secretMask";
import { MARROW_LOCAL_OWNER } from "./types";
import type {
  AdoptDriftInput,
  AdoptDriftResponse,
  ApiErrorPayload,
  AuthLoginInput,
  AuthLogoutResponse,
  AuthMethodsResponse,
  AuthRevokeInput,
  AuthRevokeResponse,
  AuthSessionResponse,
  BlueprintDescriptor,
  BlueprintEmitSummary,
  BlueprintParamDescriptor,
  BootstrapPlugin,
  BranchDiffReport,
  BranchRecord,
  BulkExportParams,
  BulkExportResponse,
  BulkImportInput,
  BulkImportResponse,
  BulkImportRowError,
  CommitMutationResponse,
  ConstraintDescriptor,
  CreateNamespaceInput,
  DefaultSortHint,
  DiffMutationItem,
  DriftListPage,
  DriftRecord,
  EffectiveAclResponse,
  EntityListPage,
  EntityMutationInput,
  EntityRecord,
  ExpandBlueprintInput,
  ExpandBlueprintResponse,
  ExternalCheckRecord,
  FieldDescriptor,
  FieldSectionHint,
  KindDescriptor,
  ListEntitiesParams,
  LockedViewsDescriptor,
  MergeConflictItem,
  NamespaceRecord,
  NeighborhoodPage,
  NeighborhoodRelation,
  OwnershipCutoverInput,
  OwnershipCutoverResponse,
  PasskeyBeginResponse,
  PasskeyFinishInput,
  PluginCapabilities,
  PluginSlot,
  PluginSlotLayout,
  PoolAllocateInput,
  PoolLeaseRecord,
  PrincipalSummary,
  ProposalRecord,
  ProvenanceRecord,
  RelationDescriptor,
  RevertResponse,
  SchemaKindRecord,
  SchemaUpgradeRecord,
  SchemaUpgradeViolationRecord,
  SidecarAspectDescriptor,
  ThemePackDescriptor,
  UIBootstrapPayload,
  UIHintsDescriptor,
  UpdateNamespaceInput,
  UserPreferencesPayload,
  ValidateMergeReport,
} from "./types";

export type AuthInvalidatedListener = (reason: string) => void;
export type FetchImplementation = typeof fetch;

export interface CreateBranchInput {
  name: string;
  parent_branch_id?: number;
  from_branch_id?: number;
  branch_id?: number;
  hot_pin_ttl_seconds?: number;
}

export interface MergeBranchInput {
  target_branch_id?: number;
  expected_bundle_id?: string;
  expected_intended_seq?: number;
  proposal_id?: string;
  idempotency_key?: string;
  update_managed_fields?: boolean;
}

export interface SubmitProposalInput {
  target_branch_id?: number;
  rationale?: string;
}

export interface RevertProvenanceInput {
  staging_branch_id?: number;
  force?: boolean;
  rationale?: string;
}

export interface NeighborhoodQueryParams {
  kind: string;
  entityId: string;
  maxHops?: number;
  maxEntities?: number;
  maxRelations?: number;
  plane?: string;
  snapshotSeq?: number;
}

export interface ActiveUiContextPayload {
  readonly branch_id: number;
  readonly branch_name: string;
  readonly snapshot_id: string;
  readonly route: string;
  readonly selected_kind_id?: string;
  readonly selected_entity_ids?: ReadonlyArray<string>;
  readonly compare_branch_ref?: string;
  readonly filter_expr?: string;
  readonly plugin_model_context?: Record<string, unknown>;
}

export interface OutboxStreamEvent {
  readonly id?: string;
  readonly event: string;
  readonly data: Record<string, unknown>;
}

let inMemoryBearerToken: string | null = null;
let cookieSessionActive = false;
let activeNamespaceScopeId: string | null = null;
const authInvalidatedListeners = new Set<AuthInvalidatedListener>();

export function setActiveNamespaceId(namespaceId: string | null): void {
  const trimmed = namespaceId?.trim() ?? "";
  activeNamespaceScopeId = trimmed.length > 0 ? trimmed : null;
}

export function getActiveNamespaceId(): string | null {
  return activeNamespaceScopeId;
}

export function setBearerToken(token: string): void {
  const trimmed = token.trim();
  if (trimmed.length === 0 || /[\s\r\n]/.test(trimmed)) {
    throw new MarrowApiError(401, {
      code: "UNAUTHENTICATED",
      message: "Bearer token format is invalid.",
      fix_hint: "Enter a non-empty PASETO v4.public token without spaces.",
    });
  }
  inMemoryBearerToken = trimmed;
}

export function clearBearerToken(): void {
  inMemoryBearerToken = null;
  cookieSessionActive = false;
}

export function hasBearerToken(): boolean {
  return inMemoryBearerToken !== null && inMemoryBearerToken.length > 0;
}

export function hasActiveSession(): boolean {
  return hasBearerToken() || cookieSessionActive;
}

export function onAuthInvalidated(
  listener: AuthInvalidatedListener,
): () => void {
  authInvalidatedListeners.add(listener);
  return () => {
    authInvalidatedListeners.delete(listener);
  };
}

function invalidateAuthSession(reason: string): void {
  inMemoryBearerToken = null;
  cookieSessionActive = false;
  for (const listener of Array.from(authInvalidatedListeners)) {
    listener(reason);
  }
}

export function assertSafeBranchId(branchId: number): number {
  if (
    typeof branchId !== "number" ||
    !Number.isSafeInteger(branchId) ||
    branchId < 0
  ) {
    throw new MarrowApiError(400, {
      code: "INVALID_BRANCH_ID",
      message: "Branch ID exceeds non-negative safe integer bounds.",
      fix_hint: "Select a Branch with a non-negative safe integer ID.",
    });
  }
  return branchId;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function readSafeNonNegativeInt(value: unknown, fallback: number): number {
  if (typeof value === "number") {
    if (!Number.isSafeInteger(value) || value < 0) {
      throw new MarrowApiError(502, {
        code: "INVALID_INTEGER_FIELD",
        message: "Response integer exceeds safe non-negative bounds.",
        fix_hint: "Inspect kernel sequence values.",
      });
    }
    return value;
  }
  return fallback;
}

function readString(value: unknown, fallback = ""): string {
  return typeof value === "string" ? value : fallback;
}

function readStringArray(value: unknown): string[] {
  if (!Array.isArray(value)) {
    return [];
  }
  return value.filter((item): item is string => typeof item === "string");
}

function splitKindIdParts(kindId: string): { packId: string; name: string } {
  const lastDot = kindId.lastIndexOf(".");
  return {
    packId: lastDot > 0 ? kindId.slice(0, lastDot) : "core",
    name: lastDot >= 0 ? kindId.slice(lastDot + 1) : kindId,
  };
}

export function normalizeBranchRecord(raw: unknown): BranchRecord {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Branch record payload is not an object.",
      fix_hint: "Check /v1/branches response format.",
    });
  }

  const rawId = sanitized.BranchID ?? sanitized.branch_id;
  if (typeof rawId !== "number") {
    throw new MarrowApiError(400, {
      code: "INVALID_BRANCH_ID",
      message: "Branch record lacks a numeric Branch ID.",
      fix_hint: "Check /v1/branches response format.",
    });
  }
  const branchId = assertSafeBranchId(rawId);

  const rawParent = sanitized.ParentBranchID ?? sanitized.parent_branch_id;
  const parentBranchId =
    rawParent === null || rawParent === undefined
      ? null
      : assertSafeBranchId(
          typeof rawParent === "number" ? rawParent : Number.NaN,
        );

  const baseSeq = readSafeNonNegativeInt(
    sanitized.BaseSnapshotSeq ?? sanitized.base_snapshot_seq,
    0,
  );
  const lastSeqCandidate =
    sanitized.LastSnapshotSeq ??
    sanitized.last_snapshot_seq ??
    sanitized.HeadSnapshotSeq ??
    sanitized.head_snapshot_seq;
  const headSeqCandidate =
    sanitized.HeadSnapshotSeq ??
    sanitized.head_snapshot_seq ??
    sanitized.LastSnapshotSeq ??
    sanitized.last_snapshot_seq;

  const lastSnapshotSeq = readSafeNonNegativeInt(lastSeqCandidate, 0);
  const headSnapshotSeq = readSafeNonNegativeInt(
    headSeqCandidate,
    lastSnapshotSeq,
  );
  const lastIntendedSeq = readSafeNonNegativeInt(
    sanitized.LastIntendedSeq ?? sanitized.last_intended_seq,
    lastSnapshotSeq,
  );
  const lastObservedSeq = readSafeNonNegativeInt(
    sanitized.LastObservedSeq ?? sanitized.last_observed_seq,
    lastSnapshotSeq,
  );

  const defaultName = branchId === 0 ? "main" : `branch-${branchId}`;
  const name =
    readString(sanitized.Name ?? sanitized.name, defaultName).trim() ||
    defaultName;
  const status =
    readString(sanitized.Status ?? sanitized.status, "open").trim() || "open";
  const pinState =
    readString(sanitized.PinState ?? sanitized.pin_state, "pinned").trim() ||
    "pinned";
  const pinnedBundle = readString(
    sanitized.PinnedSchemaBundleID ?? sanitized.pinned_schema_bundle_id,
    "",
  );
  const rawExpires = sanitized.HotPinExpiresAt ?? sanitized.hot_pin_expires_at;
  const hotPinExpiresAt = typeof rawExpires === "string" ? rawExpires : null;
  const snapshotId =
    readString(sanitized.SnapshotID ?? sanitized.snapshot_id, "").trim() ||
    `${branchId}@${lastSnapshotSeq}`;

  return {
    branch_id: branchId,
    name,
    parent_branch_id: parentBranchId,
    base_snapshot_seq: baseSeq,
    head_snapshot_seq: headSnapshotSeq,
    last_snapshot_seq: lastSnapshotSeq,
    last_intended_seq: lastIntendedSeq,
    last_observed_seq: lastObservedSeq,
    pinned_schema_bundle_id: pinnedBundle,
    status,
    pin_state: pinState,
    hot_pin_expires_at: hotPinExpiresAt,
    snapshot_id: snapshotId,
  };
}

export function normalizeKindRecord(raw: unknown): SchemaKindRecord {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Schema Kind payload is not an object.",
      fix_hint: "Check /v1/kinds response format.",
    });
  }

  const kindId = readString(sanitized.KindID ?? sanitized.kind_id, "").trim();
  if (kindId.length === 0) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Schema Kind record lacks a kind_id.",
      fix_hint: "Check /v1/kinds response format.",
    });
  }

  const derived = splitKindIdParts(kindId);
  const packId =
    readString(sanitized.PackID ?? sanitized.pack_id, derived.packId).trim() ||
    derived.packId;
  const kindName =
    readString(sanitized.KindName ?? sanitized.kind_name, derived.name).trim() ||
    derived.name;
  const schemaBundleId = readString(
    sanitized.SchemaBundleID ?? sanitized.schema_bundle_id,
    "",
  );
  const storageEpoch = readSafeNonNegativeInt(
    sanitized.StorageEpoch ?? sanitized.storage_epoch,
    1,
  );
  const specTable = readString(sanitized.SpecTable ?? sanitized.spec_table, "");
  const obsTable = readString(sanitized.ObsTable ?? sanitized.obs_table, "");
  const specColumns = readStringArray(
    sanitized.SpecColumns ?? sanitized.spec_columns,
  );
  const obsColumns = readStringArray(
    sanitized.ObsColumns ?? sanitized.obs_columns,
  );

  return {
    kind_id: kindId,
    pack_id: packId,
    kind_name: kindName,
    schema_bundle_id: schemaBundleId,
    storage_epoch: storageEpoch,
    spec_table: specTable,
    obs_table: obsTable,
    spec_columns: specColumns,
    obs_columns: obsColumns,
  };
}

export function normalizeEntityRecord(
  raw: unknown,
  fallbackBranchId = 0,
  fallbackSnapshotId?: string,
): EntityRecord {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Entity record payload is not an object.",
      fix_hint: "Check /v1/branches/{id}/entities response format.",
    });
  }

  const rawBranch =
    sanitized.branch_id ?? sanitized.BranchID ?? fallbackBranchId;
  const branchId = assertSafeBranchId(
    typeof rawBranch === "number" ? rawBranch : Number.NaN,
  );
  const snapshotId =
    readString(
      sanitized.snapshot_id ?? sanitized.SnapshotID,
      fallbackSnapshotId ?? `${branchId}@0`,
    ).trim() || `${branchId}@0`;
  const namespaceId = readString(
    sanitized.namespace_id ?? sanitized.NamespaceID,
    "",
  ).trim();
  const kindId = readString(sanitized.kind_id ?? sanitized.KindID, "").trim();
  const entityId = readString(
    sanitized.entity_id ?? sanitized.EntityID,
    "",
  ).trim();
  const templateOriginRef = readString(
    sanitized.template_origin_ref ?? sanitized.TemplateOriginRef,
    "",
  ).trim();

  const rawIntended = sanitized.intended ?? sanitized.Intended;
  const intended = isRecord(rawIntended) ? rawIntended : null;

  const rawObserved = sanitized.observed ?? sanitized.Observed;
  const observed = isRecord(rawObserved) ? rawObserved : null;

  const untrustedObserved = Boolean(
    sanitized.untrusted_observed ??
      sanitized.UntrustedObserved ??
      observed !== null,
  );
  const untrustedRedacted = Boolean(
    sanitized.untrusted_redacted ?? sanitized.UntrustedRedacted ?? false,
  );

  const rawManaged = sanitized.managed_fields ?? sanitized.ManagedFields;
  let managedFields: Record<string, string> | undefined;
  if (isRecord(rawManaged)) {
    const cleanManaged: Record<string, string> = {};
    for (const [key, owner] of Object.entries(rawManaged)) {
      if (typeof owner !== "string") {
        continue;
      }
      const trimmedOwner = owner.trim();
      if (trimmedOwner.length === 0) {
        continue;
      }
      if (key.includes(":")) {
        const parts = key.split(":");
        if (parts.length >= 3 && parts[1] === "intended") {
          const fieldName = parts.slice(2).join(":").trim();
          if (fieldName.length > 0) {
            cleanManaged[fieldName] = trimmedOwner;
          }
          continue;
        }
        if (parts.length >= 3 && parts[1] === "observed") {
          continue;
        }
      }
      const cleanKey = key.trim();
      if (cleanKey.length > 0) {
        cleanManaged[cleanKey] = trimmedOwner;
      }
    }
    if (Object.keys(cleanManaged).length > 0) {
      managedFields = cleanManaged;
    }
  }

  const record: EntityRecord = {
    branch_id: branchId,
    snapshot_id: snapshotId,
    kind_id: kindId,
    entity_id: entityId,
    intended,
    observed,
    untrusted_observed: untrustedObserved,
    untrusted_redacted: untrustedRedacted,
  };
  if (namespaceId.length > 0) {
    record.namespace_id = namespaceId;
  }
  if (templateOriginRef.length > 0) {
    record.template_origin_ref = templateOriginRef;
  }
  if (managedFields !== undefined) {
    record.managed_fields = managedFields;
  }
  return record;
}

function parseSnapshotSeqFromId(snapshotId: string): number | null {
  const atIndex = snapshotId.indexOf("@");
  if (atIndex < 0) {
    return null;
  }
  const suffix = snapshotId.slice(atIndex + 1);
  if (!/^\d+$/.test(suffix)) {
    return null;
  }
  const parsed = Number(suffix);
  return Number.isSafeInteger(parsed) && parsed >= 0 ? parsed : null;
}

export function normalizeEntityListPage(
  raw: unknown,
  branchId: number,
): EntityListPage {
  assertSafeBranchId(branchId);
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Entity list payload is not an object.",
      fix_hint: "Check /v1/branches/{id}/entities response format.",
    });
  }

  const explicitSeq = sanitized.snapshot_seq ?? sanitized.SnapshotSeq;
  const rawSnapshotId = readString(
    sanitized.snapshot_id ?? sanitized.SnapshotID,
    "",
  ).trim();

  let snapshotSeq: number | null = null;
  if (typeof explicitSeq === "number") {
    snapshotSeq = readSafeNonNegativeInt(explicitSeq, 0);
  } else if (rawSnapshotId.length > 0) {
    snapshotSeq = parseSnapshotSeqFromId(rawSnapshotId);
  }

  const snapshotId =
    rawSnapshotId.length > 0
      ? rawSnapshotId
      : snapshotSeq !== null
        ? `${branchId}@${snapshotSeq}`
        : `${branchId}@0`;

  const rawItems = Array.isArray(sanitized.items) ? sanitized.items : [];
  const items = rawItems.map((entry) =>
    normalizeEntityRecord(entry, branchId, snapshotId),
  );

  const rawCursor = readString(
    sanitized.next_cursor ?? sanitized.NextCursor,
    "",
  ).trim();
  const nextCursor = rawCursor.length > 0 ? rawCursor : null;
  const truncated = Boolean(sanitized.truncated ?? sanitized.Truncated);
  const scannedRows =
    typeof sanitized.scanned_rows === "number" &&
    Number.isSafeInteger(sanitized.scanned_rows) &&
    sanitized.scanned_rows >= 0
      ? sanitized.scanned_rows
      : items.length;

  return {
    snapshot_id: snapshotId,
    snapshot_seq: snapshotSeq,
    items,
    next_cursor: nextCursor,
    truncated,
    scanned_rows: scannedRows,
  };
}

function normalizeDriftRecord(
  raw: unknown,
  fallbackBranchId: number,
): DriftRecord {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Drift record payload is not an object.",
      fix_hint: "Check /v1/branches/{id}/drift response format.",
    });
  }
  const rawBranch =
    sanitized.branch_id ?? sanitized.BranchID ?? fallbackBranchId;
  const branchId = assertSafeBranchId(
    typeof rawBranch === "number" ? rawBranch : Number.NaN,
  );
  return {
    drift_id: readString(sanitized.drift_id ?? sanitized.DriftID, ""),
    branch_id: branchId,
    entity_id: readString(sanitized.entity_id ?? sanitized.EntityID, ""),
    kind_id: readString(sanitized.kind_id ?? sanitized.KindID, ""),
    field_name: readString(sanitized.field_name ?? sanitized.FieldName, ""),
    intended_value: sanitized.intended_value ?? sanitized.IntendedValue ?? null,
    observed_value: sanitized.observed_value ?? sanitized.ObservedValue ?? null,
    intended_snapshot_id: readString(
      sanitized.intended_snapshot_id ?? sanitized.IntendedSnapshotID,
      "",
    ),
    observed_snapshot_id: readString(
      sanitized.observed_snapshot_id ?? sanitized.ObservedSnapshotID,
      "",
    ),
    status: readString(sanitized.status ?? sanitized.Status, "open"),
    severity: readString(sanitized.severity ?? sanitized.Severity, "warn"),
    detected_snap_seq: readSafeNonNegativeInt(
      sanitized.detected_snap_seq ?? sanitized.DetectedSnapSeq,
      0,
    ),
    untrusted_observed: Boolean(
      sanitized.untrusted_observed ?? sanitized.UntrustedObserved ?? true,
    ),
    untrusted_redacted: Boolean(
      sanitized.untrusted_redacted ?? sanitized.UntrustedRedacted ?? false,
    ),
  };
}

function normalizeFieldDescriptor(raw: unknown): FieldDescriptor | null {
  if (!isRecord(raw)) {
    return null;
  }
  const name = readString(raw.name ?? raw.Name, "").trim();
  if (name.length === 0) {
    return null;
  }
  const type = readString(raw.type ?? raw.Type, "string").trim() || "string";
  const rawPlane = readString(raw.plane ?? raw.Plane, "intended").trim();
  const plane: FieldDescriptor["plane"] =
    rawPlane === "observed" || rawPlane === "paired" ? rawPlane : "intended";

  const out: FieldDescriptor = { name, type, plane };

  const fieldOwner = readString(
    raw.field_owner ?? raw.FieldOwner,
    "",
  ).trim();
  if (fieldOwner.length > 0) {
    out.field_owner = fieldOwner;
  }
  const owners = readStringArray(raw.owners ?? raw.Owners);
  if (owners.length > 0) {
    out.owners = owners;
  }
  if (typeof (raw.required ?? raw.Required) === "boolean") {
    out.required = Boolean(raw.required ?? raw.Required);
  }
  const values = readStringArray(raw.values ?? raw.Values);
  if (values.length > 0) {
    out.values = values;
  }
  const targetKind = readString(
    raw.target_kind ?? raw.TargetKind,
    "",
  ).trim();
  if (targetKind.length > 0) {
    out.target_kind = targetKind;
  }
  const rawBounds = raw.bounds ?? raw.Bounds;
  if (
    Array.isArray(rawBounds) &&
    rawBounds.length === 2 &&
    typeof rawBounds[0] === "number" &&
    typeof rawBounds[1] === "number" &&
    Number.isFinite(rawBounds[0]) &&
    Number.isFinite(rawBounds[1])
  ) {
    out.bounds = [rawBounds[0], rawBounds[1]];
  }
  const family = readString(raw.family ?? raw.Family, "").trim();
  if (family.length > 0) {
    out.family = family;
  }
  const maxLen = raw.max_len ?? raw.MaxLen;
  if (typeof maxLen === "number" && Number.isFinite(maxLen)) {
    out.max_len = maxLen;
  }
  const schemes = readStringArray(raw.schemes ?? raw.Schemes);
  if (schemes.length > 0) {
    out.schemes = schemes;
  }
  const minVal = raw.min ?? raw.Min;
  if (typeof minVal === "number" && Number.isFinite(minVal)) {
    out.min = minVal;
  }
  const maxVal = raw.max ?? raw.Max;
  if (typeof maxVal === "number" && Number.isFinite(maxVal)) {
    out.max = maxVal;
  }
  if (typeof (raw.untrusted_observed ?? raw.UntrustedObserved) === "boolean") {
    out.untrusted_observed = Boolean(
      raw.untrusted_observed ?? raw.UntrustedObserved,
    );
  }
  if (
    typeof (raw.observed_constraint ?? raw.ObservedConstraint) === "boolean"
  ) {
    out.observed_constraint = Boolean(
      raw.observed_constraint ?? raw.ObservedConstraint,
    );
  }
  return out;
}

function normalizeConstraintDescriptor(
  raw: unknown,
): ConstraintDescriptor | null {
  if (!isRecord(raw)) {
    return null;
  }
  const id = readString(
    raw.id ?? raw.ID ?? raw.constraint_id ?? raw.ConstraintID,
    "",
  ).trim();
  const primitive = readString(raw.primitive ?? raw.Primitive, "").trim();
  if (id.length === 0 && primitive.length === 0) {
    return null;
  }
  const fields = readStringArray(
    raw.fields ?? raw.Fields ?? raw.target_fields ?? raw.TargetFields,
  );
  const out: ConstraintDescriptor = { id, primitive, fields };

  const rawScope = raw.scope ?? raw.Scope ?? raw.scope_fields ?? raw.ScopeFields;
  if (Array.isArray(rawScope)) {
    out.scope = readStringArray(rawScope);
  }
  const rawBinding = raw.binding_id ?? raw.BindingID;
  if (typeof rawBinding === "number") {
    out.binding_id = readSafeNonNegativeInt(rawBinding, 0);
  }
  const parentKind = readString(
    raw.parent_kind ?? raw.ParentKind,
    "",
  ).trim();
  if (parentKind.length > 0) {
    out.parent_kind = parentKind;
  }
  const parentField = readString(
    raw.parent_field ?? raw.ParentField,
    "",
  ).trim();
  if (parentField.length > 0) {
    out.parent_field = parentField;
  }
  return out;
}

function normalizeUIHintsDescriptor(raw: unknown): UIHintsDescriptor | undefined {
  if (!isRecord(raw)) {
    return undefined;
  }
  const out: UIHintsDescriptor = {};
  const displayField = readString(
    raw.display_field ?? raw.DisplayField,
    "",
  ).trim();
  if (displayField.length > 0) {
    out.display_field = displayField;
  }
  const rawCols = raw.list_columns ?? raw.ListColumns;
  if (Array.isArray(rawCols)) {
    out.list_columns = readStringArray(rawCols);
  }
  const rawSections = raw.field_sections ?? raw.FieldSections;
  if (Array.isArray(rawSections)) {
    const sections: FieldSectionHint[] = [];
    for (const entry of rawSections) {
      if (isRecord(entry)) {
        const label = readString(entry.label ?? entry.Label, "").trim();
        const fields = readStringArray(entry.fields ?? entry.Fields);
        if (label.length > 0 || fields.length > 0) {
          sections.push({ label, fields });
        }
      }
    }
    if (sections.length > 0) {
      out.field_sections = sections;
    }
  }
  const rawStatusMap = raw.status_mapping ?? raw.StatusMapping;
  if (isRecord(rawStatusMap)) {
    const cleanStatus: Record<string, "ok" | "warn" | "error" | "muted"> = {};
    for (const [k, v] of Object.entries(rawStatusMap)) {
      if (v === "ok" || v === "warn" || v === "error" || v === "muted") {
        cleanStatus[k] = v;
      }
    }
    if (Object.keys(cleanStatus).length > 0) {
      out.status_mapping = cleanStatus;
    }
  }
  const rawUnitMap = raw.unit_suffix ?? raw.UnitSuffix;
  if (isRecord(rawUnitMap)) {
    const cleanUnits: Record<string, string> = {};
    for (const [k, v] of Object.entries(rawUnitMap)) {
      if (typeof v === "string") {
        cleanUnits[k] = v;
      }
    }
    if (Object.keys(cleanUnits).length > 0) {
      out.unit_suffix = cleanUnits;
    }
  }
  const rawSort = raw.default_sort ?? raw.DefaultSort;
  if (isRecord(rawSort)) {
    const field = readString(rawSort.field ?? rawSort.Field, "").trim();
    const rawDir = readString(rawSort.dir ?? rawSort.Dir, "asc")
      .trim()
      .toLowerCase();
    if (field.length > 0) {
      const sortHint: DefaultSortHint = {
        field,
        dir: rawDir === "desc" ? "desc" : "asc",
      };
      out.default_sort = sortHint;
    }
  }
  return out;
}

function normalizeSidecarAspectDescriptor(
  raw: unknown,
): SidecarAspectDescriptor | null {
  if (!isRecord(raw)) {
    return null;
  }
  const kindId = readString(raw.kind_id ?? raw.KindID, "").trim();
  const joinField = readString(raw.join_field ?? raw.JoinField, "").trim();
  if (kindId.length === 0 || joinField.length === 0) {
    return null;
  }
  const derived = splitKindIdParts(kindId);
  const packId =
    readString(raw.pack_id ?? raw.PackID, derived.packId).trim() ||
    derived.packId;
  const name =
    readString(raw.name ?? raw.Name, derived.name).trim() || derived.name;
  const constraintId = readString(
    raw.constraint_id ?? raw.ConstraintID,
    "",
  ).trim();

  return {
    kind_id: kindId,
    pack_id: packId,
    name,
    join_field: joinField,
    constraint_id: constraintId,
  };
}

function normalizeKindDescriptor(raw: unknown): KindDescriptor | null {
  if (!isRecord(raw)) {
    return null;
  }
  const kindId = readString(raw.kind_id ?? raw.KindID, "").trim();
  if (kindId.length === 0) {
    return null;
  }
  const derived = splitKindIdParts(kindId);
  const packId =
    readString(raw.pack_id ?? raw.PackID, derived.packId).trim() ||
    derived.packId;
  const name =
    readString(
      raw.name ?? raw.Name ?? raw.kind_name ?? raw.KindName,
      derived.name,
    ).trim() || derived.name;

  const rawFields = Array.isArray(raw.fields ?? raw.Fields)
    ? ((raw.fields ?? raw.Fields) as unknown[])
    : [];
  const fields: FieldDescriptor[] = [];
  for (const item of rawFields) {
    const field = normalizeFieldDescriptor(item);
    if (field !== null) {
      fields.push(field);
    }
  }

  const out: KindDescriptor = {
    kind_id: kindId,
    pack_id: packId,
    name,
    fields,
  };

  const rawEpoch = raw.storage_epoch ?? raw.StorageEpoch;
  if (typeof rawEpoch === "number") {
    out.storage_epoch = readSafeNonNegativeInt(rawEpoch, 1);
  }

  const rawConstraints = raw.constraints ?? raw.Constraints;
  if (Array.isArray(rawConstraints)) {
    const constraints: ConstraintDescriptor[] = [];
    for (const item of rawConstraints) {
      const constraint = normalizeConstraintDescriptor(item);
      if (constraint !== null) {
        constraints.push(constraint);
      }
    }
    out.constraints = constraints;
  }

  const uiHints = normalizeUIHintsDescriptor(raw.ui_hints ?? raw.UIHints);
  if (uiHints !== undefined) {
    out.ui_hints = uiHints;
  }

  const rawAspects = raw.sidecar_aspects ?? raw.SidecarAspects;
  if (Array.isArray(rawAspects)) {
    const aspects: SidecarAspectDescriptor[] = [];
    for (const item of rawAspects) {
      const aspect = normalizeSidecarAspectDescriptor(item);
      if (aspect !== null) {
        aspects.push(aspect);
      }
    }
    out.sidecar_aspects = aspects;
  }

  return out;
}

function normalizeRelationDescriptor(raw: unknown): RelationDescriptor | null {
  if (!isRecord(raw)) {
    return null;
  }
  const name = readString(raw.name ?? raw.Name, "").trim();
  const fromKind = readString(raw.from_kind ?? raw.FromKind, "").trim();
  const toKind = readString(raw.to_kind ?? raw.ToKind, "").trim();
  if (name.length === 0) {
    return null;
  }
  const packId = readString(raw.pack_id ?? raw.PackID, "").trim();
  const out: RelationDescriptor = {
    name,
    pack_id: packId,
    from_kind: fromKind,
    to_kind: toKind,
  };
  const cardinality = readString(
    raw.cardinality ?? raw.Cardinality,
    "",
  ).trim();
  if (cardinality.length > 0) {
    out.cardinality = cardinality;
  }
  if (typeof (raw.dag_acyclic ?? raw.DAGAcyclic) === "boolean") {
    out.dag_acyclic = Boolean(raw.dag_acyclic ?? raw.DAGAcyclic);
  }
  return out;
}

function normalizeBlueprintParamDescriptor(
  raw: unknown,
): BlueprintParamDescriptor | null {
  if (!isRecord(raw)) {
    return null;
  }
  const name = readString(raw.name ?? raw.Name, "").trim();
  if (name.length === 0) {
    return null;
  }
  const type = readString(raw.type ?? raw.Type, "string").trim() || "string";
  const out: BlueprintParamDescriptor = { name, type };

  const targetKind = readString(
    raw.target_kind ?? raw.TargetKind,
    "",
  ).trim();
  if (targetKind.length > 0) {
    out.target_kind = targetKind;
  }
  const schemes = readStringArray(raw.schemes ?? raw.Schemes);
  if (schemes.length > 0) {
    out.schemes = schemes;
  }
  const values = readStringArray(raw.values ?? raw.Values);
  if (values.length > 0) {
    out.values = values;
  }
  return out;
}

function normalizeBlueprintEmitSummary(
  raw: unknown,
): BlueprintEmitSummary | null {
  if (!isRecord(raw)) {
    return null;
  }
  const kindId = readString(raw.kind_id ?? raw.KindID, "").trim();
  if (kindId.length === 0) {
    return null;
  }
  const count = readSafeNonNegativeInt(raw.count ?? raw.Count, 0);
  return { kind_id: kindId, count };
}

function normalizeBlueprintDescriptor(
  raw: unknown,
): BlueprintDescriptor | null {
  if (!isRecord(raw)) {
    return null;
  }
  const id = readString(raw.id ?? raw.ID, "").trim();
  if (id.length === 0) {
    return null;
  }
  const packId = readString(raw.pack_id ?? raw.PackID, "").trim();
  const packVersion = readString(
    raw.pack_version ?? raw.PackVersion,
    "",
  ).trim();
  const templateOriginRef = readString(
    raw.template_origin_ref ?? raw.TemplateOriginRef,
    "",
  ).trim();
  const rootKind = readString(raw.root_kind ?? raw.RootKind, "").trim();

  const rawParams = Array.isArray(raw.params ?? raw.Params)
    ? ((raw.params ?? raw.Params) as unknown[])
    : [];
  const params: BlueprintParamDescriptor[] = [];
  for (const item of rawParams) {
    const param = normalizeBlueprintParamDescriptor(item);
    if (param !== null) {
      params.push(param);
    }
  }

  const rawEmitted = Array.isArray(raw.emitted_kinds ?? raw.EmittedKinds)
    ? ((raw.emitted_kinds ?? raw.EmittedKinds) as unknown[])
    : [];
  const emittedKinds: BlueprintEmitSummary[] = [];
  let derivedTotal = 0;
  for (const item of rawEmitted) {
    const summary = normalizeBlueprintEmitSummary(item);
    if (summary !== null) {
      emittedKinds.push(summary);
      derivedTotal += summary.count;
    }
  }

  const rawTotal = raw.total_entities ?? raw.TotalEntities;
  const totalEntities =
    typeof rawTotal === "number"
      ? readSafeNonNegativeInt(rawTotal, derivedTotal)
      : derivedTotal;

  return {
    id,
    pack_id: packId,
    pack_version: packVersion,
    template_origin_ref: templateOriginRef,
    root_kind: rootKind,
    params,
    emitted_kinds: emittedKinds,
    total_entities: totalEntities,
  };
}

function normalizePrincipalSummary(
  raw: unknown,
): PrincipalSummary | undefined {
  if (!isRecord(raw)) {
    return undefined;
  }
  const principalId = readString(
    raw.principal_id ?? raw.PrincipalID,
    "",
  ).trim();
  const principalType =
    readString(raw.principal_type ?? raw.PrincipalType, "human").trim() ||
    "human";
  const canRevertForce = Boolean(
    raw.can_revert_force ?? raw.CanRevertForce ?? false,
  );
  return {
    principal_id: principalId,
    principal_type: principalType,
    can_revert_force: canRevertForce,
  };
}

function normalizePluginSlotLayout(raw: unknown): PluginSlotLayout | undefined {
  if (!isRecord(raw)) {
    return undefined;
  }
  const out: PluginSlotLayout = {};
  const minHeight = raw.min_height_px ?? raw.MinHeightPX;
  if (
    typeof minHeight === "number" &&
    Number.isFinite(minHeight) &&
    minHeight > 0
  ) {
    out.min_height_px = Math.trunc(minHeight);
  }
  const maxHeight = raw.max_height_px ?? raw.MaxHeightPX;
  if (
    typeof maxHeight === "number" &&
    Number.isFinite(maxHeight) &&
    maxHeight > 0
  ) {
    out.max_height_px = Math.trunc(maxHeight);
  }
  const resizable = raw.resizable ?? raw.Resizable;
  if (typeof resizable === "boolean") {
    out.resizable = resizable;
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

function normalizePluginSlot(raw: unknown): PluginSlot | null {
  if (!isRecord(raw)) {
    return null;
  }
  const slotId = readString(raw.slot_id ?? raw.SlotID, "").trim();
  if (slotId.length === 0) {
    return null;
  }
  const out: PluginSlot = { slot_id: slotId };
  const rawTargets = raw.target_kinds ?? raw.TargetKinds;
  if (Array.isArray(rawTargets)) {
    out.target_kinds = readStringArray(rawTargets);
  }
  const label = readString(raw.label ?? raw.Label, "").trim();
  if (label.length > 0) {
    out.label = label;
  }
  const layout = normalizePluginSlotLayout(raw.layout ?? raw.Layout);
  if (layout !== undefined) {
    out.layout = layout;
  }
  return out;
}

function normalizePluginCapabilities(
  raw: unknown,
): PluginCapabilities | undefined {
  if (!isRecord(raw)) {
    return undefined;
  }
  const out: PluginCapabilities = {};
  const rawOps = raw.operations ?? raw.Operations;
  if (Array.isArray(rawOps)) {
    out.operations = readStringArray(rawOps);
  }
  const rawKinds = raw.schema_kinds ?? raw.SchemaKinds;
  if (Array.isArray(rawKinds)) {
    out.schema_kinds = readStringArray(rawKinds);
  }
  const rawPlanes = raw.planes ?? raw.Planes;
  if (Array.isArray(rawPlanes)) {
    out.planes = readStringArray(rawPlanes);
  }
  const rawClipboard = raw.clipboard_write ?? raw.ClipboardWrite;
  if (typeof rawClipboard === "boolean") {
    out.clipboard_write = rawClipboard;
  }
  return Object.keys(out).length > 0 ? out : undefined;
}

function normalizeBootstrapPlugin(raw: unknown): BootstrapPlugin | null {
  if (!isRecord(raw)) {
    return null;
  }
  const id = readString(raw.id ?? raw.ID, "").trim();
  if (id.length === 0) {
    return null;
  }
  const rawSlots = Array.isArray(raw.slots ?? raw.Slots)
    ? ((raw.slots ?? raw.Slots) as unknown[])
    : [];
  const slots: PluginSlot[] = [];
  for (const entry of rawSlots) {
    const slot = normalizePluginSlot(entry);
    if (slot !== null) {
      slots.push(slot);
    }
  }

  const out: BootstrapPlugin = {
    id,
    version: readString(raw.version ?? raw.Version, ""),
    sdk_protocol_range: readString(
      raw.sdk_protocol_range ?? raw.SDKProtocolRange,
      "",
    ),
    tier: readString(raw.tier ?? raw.Tier, ""),
    profile: readString(raw.profile ?? raw.Profile, ""),
    source: readString(raw.source ?? raw.Source, ""),
    base_url: readString(raw.base_url ?? raw.BaseURL, ""),
    entry_url: readString(raw.entry_url ?? raw.EntryURL, ""),
    index: readString(raw.index ?? raw.Index, ""),
    bundle_digest: readString(raw.bundle_digest ?? raw.BundleDigest, ""),
    slots,
    clipboard_write: Boolean(
      raw.clipboard_write ?? raw.ClipboardWrite ?? false,
    ),
    connect_allowlist: readStringArray(
      raw.connect_allowlist ?? raw.ConnectAllowlist,
    ),
  };

  const requestedCaps = normalizePluginCapabilities(
    raw.requested_capabilities ?? raw.RequestedCapabilities,
  );
  if (requestedCaps !== undefined) {
    out.requested_capabilities = requestedCaps;
  }

  const rawGranted = raw.granted_capabilities ?? raw.GrantedCapabilities;
  if (Array.isArray(rawGranted)) {
    out.granted_capabilities = readStringArray(rawGranted);
  }

  const rawDigests = raw.asset_digests ?? raw.AssetDigests;
  if (isRecord(rawDigests)) {
    const cleanDigests: Record<string, string> = {};
    for (const [k, v] of Object.entries(rawDigests)) {
      if (typeof v === "string" && k.trim().length > 0 && v.trim().length > 0) {
        cleanDigests[k.trim()] = v.trim();
      }
    }
    out.asset_digests = cleanDigests;
  }

  return out;
}

export function normalizeBootstrapPayload(raw: unknown): UIBootstrapPayload {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Bootstrap payload is not an object.",
      fix_hint: "Check /v1/ui/bootstrap response format.",
    });
  }
  const rawTheme = isRecord(sanitized.theme) ? sanitized.theme : {};
  const rawTokens = isRecord(rawTheme.tokens) ? rawTheme.tokens : undefined;
  const cleanTokens: Record<string, string> = {};
  if (rawTokens !== undefined) {
    for (const [k, v] of Object.entries(rawTokens)) {
      if (typeof v === "string") {
        cleanTokens[k] = v;
      }
    }
  }

  const rawPlugins = Array.isArray(sanitized.plugins ?? sanitized.Plugins)
    ? ((sanitized.plugins ?? sanitized.Plugins) as unknown[])
    : [];
  const plugins: BootstrapPlugin[] = [];
  for (const entry of rawPlugins) {
    const normalizedPlugin = normalizeBootstrapPlugin(entry);
    if (normalizedPlugin !== null) {
      plugins.push(normalizedPlugin);
    }
  }

  const payload: UIBootstrapPayload = {
    layers: readStringArray(sanitized.layers),
    theme: {
      color_scheme:
        typeof rawTheme.color_scheme === "string"
          ? rawTheme.color_scheme
          : undefined,
      density:
        typeof rawTheme.density === "string" ? rawTheme.density : undefined,
      tokens: rawTokens !== undefined ? cleanTokens : undefined,
      ...(typeof rawTheme.locked === "boolean"
        ? { locked: rawTheme.locked }
        : {}),
    },
    views: isRecord(sanitized.views)
      ? (sanitized.views as UIBootstrapPayload["views"])
      : {},
    plugins,
    packs: Array.isArray(sanitized.packs)
      ? (sanitized.packs as UIBootstrapPayload["packs"])
      : [],
    disabled: Array.isArray(sanitized.disabled)
      ? (sanitized.disabled as UIBootstrapPayload["disabled"])
      : [],
  };

  const principal = normalizePrincipalSummary(
    sanitized.principal ?? sanitized.Principal,
  );
  if (principal !== undefined) {
    payload.principal = principal;
  }

  const rawKinds = sanitized.kinds ?? sanitized.Kinds;
  if (Array.isArray(rawKinds)) {
    const kinds: KindDescriptor[] = [];
    for (const entry of rawKinds) {
      const kind = normalizeKindDescriptor(entry);
      if (kind !== null) {
        kinds.push(kind);
      }
    }
    payload.kinds = kinds;
  }

  const rawRelations = sanitized.relations ?? sanitized.Relations;
  if (Array.isArray(rawRelations)) {
    const relations: RelationDescriptor[] = [];
    for (const entry of rawRelations) {
      const rel = normalizeRelationDescriptor(entry);
      if (rel !== null) {
        relations.push(rel);
      }
    }
    payload.relations = relations;
  }

  if (Array.isArray(sanitized.themes)) {
    const themes: ThemePackDescriptor[] = [];
    for (const entry of sanitized.themes) {
      if (!isRecord(entry)) {
        continue;
      }
      const id = readString(entry.id, "").trim();
      const name = readString(entry.name, "").trim();
      if (id.length === 0 || name.length === 0) {
        continue;
      }
      const tokMap: Record<string, string> = {};
      if (isRecord(entry.tokens)) {
        for (const [k, v] of Object.entries(entry.tokens)) {
          if (typeof v === "string") {
            tokMap[k] = v;
          }
        }
      }
      themes.push({
        id,
        version: readString(entry.version, "0.0.0"),
        name,
        color_scheme: entry.color_scheme === "dark" ? "dark" : "light",
        density: entry.density === "compact" ? "compact" : "default",
        tokens: tokMap,
        source: readString(entry.source, "workspace"),
      });
    }
    payload.themes = themes;
  }

  if (isRecord(sanitized.locked_views)) {
    const rawLockedKinds = isRecord(sanitized.locked_views.kinds)
      ? sanitized.locked_views.kinds
      : {};
    const lockedKinds: Record<string, boolean> = {};
    for (const [k, v] of Object.entries(rawLockedKinds)) {
      if (typeof v === "boolean") {
        lockedKinds[k] = v;
      }
    }
    const lockedViews: LockedViewsDescriptor = {
      theme: Boolean(sanitized.locked_views.theme),
      kinds: lockedKinds,
    };
    payload.locked_views = lockedViews;
  }

  const rawBlueprints = sanitized.blueprints ?? sanitized.Blueprints;
  if (Array.isArray(rawBlueprints)) {
    const blueprints: BlueprintDescriptor[] = [];
    for (const entry of rawBlueprints) {
      const bp = normalizeBlueprintDescriptor(entry);
      if (bp !== null) {
        blueprints.push(bp);
      }
    }
    payload.blueprints = blueprints;
  }

  return payload;
}

function normalizeExpandBlueprintResponse(
  raw: unknown,
  fallbackBranchId: number,
): ExpandBlueprintResponse {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Expand Blueprint response payload is not an object.",
      fix_hint: "Check /v1/branches/{id}/blueprints response format.",
    });
  }

  const rawBranch =
    sanitized.branch_id ?? sanitized.BranchID ?? fallbackBranchId;
  const branchId = assertSafeBranchId(
    typeof rawBranch === "number" ? rawBranch : fallbackBranchId,
  );
  const blueprintId = readString(
    sanitized.blueprint_id ?? sanitized.BlueprintID,
    "",
  ).trim();
  const templateOriginRef = readString(
    sanitized.template_origin_ref ?? sanitized.TemplateOriginRef,
    "",
  ).trim();
  const rootKind = readString(
    sanitized.root_kind ?? sanitized.RootKind,
    "",
  ).trim();
  const rootEntityId = readString(
    sanitized.root_entity_id ?? sanitized.RootEntityID,
    "",
  ).trim();
  const emittedCount = readSafeNonNegativeInt(
    sanitized.emitted_count ?? sanitized.EmittedCount,
    0,
  );

  const rawAliases = sanitized.aliases ?? sanitized.Aliases;
  const aliases: Record<string, string> = {};
  if (isRecord(rawAliases)) {
    for (const [alias, id] of Object.entries(rawAliases)) {
      if (typeof id === "string") {
        aliases[alias] = id;
      }
    }
  }

  const rawSnapId = readString(
    sanitized.snapshot_id ?? sanitized.SnapshotID,
    "",
  ).trim();
  const explicitSeq = sanitized.snapshot_seq ?? sanitized.SnapshotSeq;
  const snapshotSeq =
    typeof explicitSeq === "number"
      ? readSafeNonNegativeInt(explicitSeq, 0)
      : (parseSnapshotSeqFromId(rawSnapId) ?? 0);
  const snapshotId =
    rawSnapId.length > 0 ? rawSnapId : `${branchId}@${snapshotSeq}`;
  const provenanceId = readString(
    sanitized.provenance_id ?? sanitized.ProvenanceID,
    "",
  ).trim();

  return {
    branch_id: branchId,
    blueprint_id: blueprintId,
    template_origin_ref: templateOriginRef,
    root_kind: rootKind,
    root_entity_id: rootEntityId,
    emitted_count: emittedCount,
    aliases,
    snapshot_id: snapshotId,
    snapshot_seq: snapshotSeq,
    provenance_id: provenanceId,
  };
}

function normalizeCommitMutationResponse(
  raw: unknown,
  fallbackBranchId: number,
): CommitMutationResponse {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Commit response payload is not an object.",
      fix_hint: "Check mutation endpoint response format.",
    });
  }

  const rawReceipts = Array.isArray(sanitized.receipts ?? sanitized.Receipts)
    ? ((sanitized.receipts ?? sanitized.Receipts) as unknown[])
    : [];
  const lastReceiptRaw =
    rawReceipts.length > 0 ? rawReceipts[rawReceipts.length - 1] : undefined;
  const receipt = isRecord(lastReceiptRaw)
    ? lastReceiptRaw
    : isRecord(sanitized.receipt ?? sanitized.Receipt)
      ? ((sanitized.receipt ?? sanitized.Receipt) as Record<string, unknown>)
      : sanitized;

  const rawBranch =
    sanitized.branch_id ??
    sanitized.BranchID ??
    receipt.branch_id ??
    receipt.BranchID ??
    fallbackBranchId;
  const branchId = assertSafeBranchId(
    typeof rawBranch === "number" ? rawBranch : fallbackBranchId,
  );

  const rawSnapId = readString(
    receipt.snapshot_id ??
      receipt.SnapshotID ??
      sanitized.snapshot_id ??
      sanitized.SnapshotID,
    "",
  ).trim();

  const explicitSeq =
    receipt.snapshot_seq ??
    receipt.SnapshotSeq ??
    sanitized.snapshot_seq ??
    sanitized.SnapshotSeq ??
    sanitized.relations_snapshot_seq;

  const snapshotSeq =
    typeof explicitSeq === "number"
      ? readSafeNonNegativeInt(explicitSeq, 0)
      : (parseSnapshotSeqFromId(rawSnapId) ?? 0);

  const snapshotId =
    rawSnapId.length > 0 ? rawSnapId : `${branchId}@${snapshotSeq}`;

  const provId = readString(
    receipt.provenance_id ??
      receipt.ProvenanceID ??
      sanitized.provenance_id ??
      sanitized.ProvenanceID,
    "",
  ).trim();

  const out: CommitMutationResponse = {
    branch_id: branchId,
    snapshot_seq: snapshotSeq,
    snapshot_id: snapshotId,
  };
  if (provId.length > 0) {
    out.provenance_id = provId;
  }
  return out;
}

function normalizeAdoptDriftResponse(
  raw: unknown,
  fallbackBranchId: number,
  requestedCount: number,
): AdoptDriftResponse {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Adopt Drift response payload is not an object.",
      fix_hint: "Check /v1/branches/{id}/drift/adopt response format.",
    });
  }
  const receipt = isRecord(sanitized.receipt ?? sanitized.Receipt)
    ? ((sanitized.receipt ?? sanitized.Receipt) as Record<string, unknown>)
    : undefined;

  const rawBranch =
    sanitized.branch_id ??
    sanitized.BranchID ??
    receipt?.branch_id ??
    receipt?.BranchID ??
    fallbackBranchId;
  const branchId = assertSafeBranchId(
    typeof rawBranch === "number" ? rawBranch : fallbackBranchId,
  );

  const rawSeq =
    sanitized.snapshot_seq ??
    sanitized.SnapshotSeq ??
    receipt?.snapshot_seq ??
    receipt?.SnapshotSeq;
  const seq =
    typeof rawSeq === "number" ? readSafeNonNegativeInt(rawSeq, 0) : 0;

  const snapshotId =
    readString(
      sanitized.snapshot_id ??
        sanitized.SnapshotID ??
        receipt?.snapshot_id ??
        receipt?.SnapshotID,
      "",
    ).trim() || `${branchId}@${seq}`;

  const rawAdopted = sanitized.adopted_count ?? sanitized.AdoptedCount;
  const adoptedCount =
    typeof rawAdopted === "number"
      ? readSafeNonNegativeInt(rawAdopted, requestedCount)
      : requestedCount;

  const out: AdoptDriftResponse = {
    branch_id: branchId,
    snapshot_id: snapshotId,
    adopted_count: adoptedCount,
  };
  if (
    typeof (sanitized.created_branch ?? sanitized.CreatedBranch) === "boolean"
  ) {
    out.created_branch = Boolean(
      sanitized.created_branch ?? sanitized.CreatedBranch,
    );
  }
  return out;
}

function normalizeMergeConflictItem(raw: unknown): MergeConflictItem | null {
  if (!isRecord(raw)) {
    return null;
  }
  const kind =
    readString(
      raw.kind ??
        raw.Kind ??
        raw.conflict_kind ??
        raw.ConflictKind ??
        raw.code ??
        raw.Code,
      "value_vs_value",
    ).trim() || "value_vs_value";
  const out: MergeConflictItem = { kind };

  const kindId = readString(raw.kind_id ?? raw.KindID, "").trim();
  if (kindId.length > 0) {
    out.kind_id = kindId;
  }
  const entityId = readString(raw.entity_id ?? raw.EntityID, "").trim();
  if (entityId.length > 0) {
    out.entity_id = entityId;
  }
  const field = readString(raw.field ?? raw.Field, "").trim();
  if (field.length > 0) {
    out.field = field;
  }
  if ("base_value" in raw || "BaseValue" in raw) {
    out.base_value = raw.base_value ?? raw.BaseValue;
  }
  if ("source_value" in raw || "SourceValue" in raw) {
    out.source_value = raw.source_value ?? raw.SourceValue;
  }
  if ("target_value" in raw || "TargetValue" in raw) {
    out.target_value = raw.target_value ?? raw.TargetValue;
  }
  const message = readString(raw.message ?? raw.Message, "").trim();
  if (message.length > 0) {
    out.message = message;
  }
  const fixHint = readString(raw.fix_hint ?? raw.FixHint, "").trim();
  if (fixHint.length > 0) {
    out.fix_hint = fixHint;
  }
  return out;
}

function normalizeDiffMutationItem(raw: unknown): DiffMutationItem | null {
  if (!isRecord(raw)) {
    return null;
  }
  const kindId = readString(raw.kind_id ?? raw.KindID, "").trim();
  const entityId = readString(raw.entity_id ?? raw.EntityID, "").trim();
  const op = readString(raw.op ?? raw.Op, "update").trim() || "update";

  const out: DiffMutationItem = {
    kind_id: kindId,
    entity_id: entityId,
    op,
  };

  const namespaceId = readString(
    raw.namespace_id ?? raw.NamespaceID,
    "",
  ).trim();
  if (namespaceId.length > 0) {
    out.namespace_id = namespaceId;
  }
  const templateOriginRef = readString(
    raw.template_origin_ref ?? raw.TemplateOriginRef,
    "",
  ).trim();
  if (templateOriginRef.length > 0) {
    out.template_origin_ref = templateOriginRef;
  }
  const plane = readString(raw.plane ?? raw.Plane, "").trim();
  if (plane.length > 0) {
    out.plane = plane;
  }

  const hasExplicitBefore = "before" in raw || "Before" in raw;
  const hasExplicitAfter = "after" in raw || "After" in raw;
  const rawFields = isRecord(raw.fields ?? raw.Fields)
    ? ((raw.fields ?? raw.Fields) as Record<string, unknown>)
    : undefined;

  if (hasExplicitBefore) {
    const rawBefore = raw.before ?? raw.Before;
    out.before = isRecord(rawBefore) ? rawBefore : null;
  } else if (op === "delete" && rawFields !== undefined) {
    out.before = rawFields;
  }

  if (hasExplicitAfter) {
    const rawAfter = raw.after ?? raw.After;
    out.after = isRecord(rawAfter) ? rawAfter : null;
  } else if (op !== "delete" && rawFields !== undefined) {
    out.after = rawFields;
  }

  const rawChanged = raw.changed_fields ?? raw.ChangedFields;
  if (Array.isArray(rawChanged)) {
    out.changed_fields = readStringArray(rawChanged);
  } else if (rawFields !== undefined) {
    out.changed_fields = Object.keys(rawFields).sort();
  }

  return out;
}

function normalizeBranchDiffReport(
  raw: unknown,
  fallbackSourceId: number,
  fallbackTargetId: number,
): BranchDiffReport {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Branch diff payload is not an object.",
      fix_hint: "Check /v1/branches/{id}/diff response format.",
    });
  }

  const sourceBranchId = assertSafeBranchId(
    typeof (sanitized.source_branch_id ?? sanitized.SourceBranchID) === "number"
      ? ((sanitized.source_branch_id ?? sanitized.SourceBranchID) as number)
      : fallbackSourceId,
  );
  const targetBranchId = assertSafeBranchId(
    typeof (sanitized.target_branch_id ?? sanitized.TargetBranchID) === "number"
      ? ((sanitized.target_branch_id ?? sanitized.TargetBranchID) as number)
      : fallbackTargetId,
  );
  const baseSnapshotSeq = readSafeNonNegativeInt(
    sanitized.base_snapshot_seq ?? sanitized.BaseSnapshotSeq,
    0,
  );
  const sourceSeq = readSafeNonNegativeInt(
    sanitized.source_snapshot_seq ?? sanitized.SourceSnapshotSeq,
    0,
  );
  const targetSeq = readSafeNonNegativeInt(
    sanitized.target_snapshot_seq ?? sanitized.TargetSnapshotSeq,
    0,
  );

  const sourceSnapshotId =
    readString(
      sanitized.source_snapshot_id ?? sanitized.SourceSnapshotID,
      "",
    ).trim() || `${sourceBranchId}@${sourceSeq}`;
  const targetSnapshotId =
    readString(
      sanitized.target_snapshot_id ?? sanitized.TargetSnapshotID,
      "",
    ).trim() || `${targetBranchId}@${targetSeq}`;

  const rawMuts = Array.isArray(sanitized.mutations ?? sanitized.Mutations)
    ? ((sanitized.mutations ?? sanitized.Mutations) as unknown[])
    : [];
  const mutations: DiffMutationItem[] = [];
  for (const entry of rawMuts) {
    const item = normalizeDiffMutationItem(entry);
    if (item !== null) {
      mutations.push(item);
    }
  }

  const out: BranchDiffReport = {
    source_branch_id: sourceBranchId,
    target_branch_id: targetBranchId,
    base_snapshot_seq: baseSnapshotSeq,
    source_snapshot_id: sourceSnapshotId,
    target_snapshot_id: targetSnapshotId,
    mutations,
  };

  const rawRelAdded = sanitized.relations_added ?? sanitized.RelationsAdded;
  if (typeof rawRelAdded === "number") {
    out.relations_added = readSafeNonNegativeInt(rawRelAdded, 0);
  }
  const rawRelRemoved =
    sanitized.relations_removed ?? sanitized.RelationsRemoved;
  if (typeof rawRelRemoved === "number") {
    out.relations_removed = readSafeNonNegativeInt(rawRelRemoved, 0);
  }
  const rawTraceDeltas = sanitized.trace_a_deltas ?? sanitized.TraceADeltas;
  if (Array.isArray(rawTraceDeltas)) {
    out.trace_a_deltas = readStringArray(rawTraceDeltas);
  }

  return out;
}

function normalizeValidateMergeReport(raw: unknown): ValidateMergeReport {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Validate merge payload is not an object.",
      fix_hint: "Check /v1/branches/{id}/validate-merge response format.",
    });
  }

  const rawConflicts = Array.isArray(sanitized.conflicts ?? sanitized.Conflicts)
    ? ((sanitized.conflicts ?? sanitized.Conflicts) as unknown[])
    : [];
  const conflicts: MergeConflictItem[] = [];
  for (const entry of rawConflicts) {
    const conflict = normalizeMergeConflictItem(entry);
    if (conflict !== null) {
      conflicts.push(conflict);
    }
  }

  const mergeable =
    typeof (sanitized.mergeable ?? sanitized.Mergeable) === "boolean"
      ? Boolean(sanitized.mergeable ?? sanitized.Mergeable)
      : conflicts.length === 0;
  const status =
    readString(
      sanitized.status ?? sanitized.Status,
      mergeable ? "clean" : "conflict",
    ).trim() || (mergeable ? "clean" : "conflict");

  const out: ValidateMergeReport = {
    mergeable,
    status,
    conflicts,
  };

  const rawTrace = sanitized.trace_a_deltas ?? sanitized.TraceADeltas;
  if (Array.isArray(rawTrace)) {
    out.trace_a_deltas = readStringArray(rawTrace);
  }
  if (
    typeof (sanitized.truncated_witnesses ?? sanitized.TruncatedWitnesses) ===
    "boolean"
  ) {
    out.truncated_witnesses = Boolean(
      sanitized.truncated_witnesses ?? sanitized.TruncatedWitnesses,
    );
  }
  return out;
}

function normalizeExternalCheckRecord(
  raw: unknown,
  currentSnapshotId?: string,
): ExternalCheckRecord | null {
  if (!isRecord(raw)) {
    return null;
  }
  const checkId = readString(raw.check_id ?? raw.CheckID, "").trim();
  const proposalId = readString(raw.proposal_id ?? raw.ProposalID, "").trim();
  const snapshotId = readString(raw.snapshot_id ?? raw.SnapshotID, "").trim();
  const producerPrincipal = readString(
    raw.producer_principal ?? raw.ProducerPrincipal,
    "",
  ).trim();
  const name = readString(raw.name ?? raw.Name, "").trim();
  const rawStatus = readString(raw.status ?? raw.Status, "pending")
    .trim()
    .toLowerCase();
  const status: ExternalCheckRecord["status"] =
    rawStatus === "pass" ||
    rawStatus === "fail" ||
    rawStatus === "stale" ||
    rawStatus === "pending"
      ? rawStatus
      : "pending";
  const requiredForMerge = Boolean(
    raw.required_for_merge ?? raw.RequiredForMerge ?? false,
  );
  const summary = readString(raw.summary ?? raw.Summary, "").slice(0, 256);
  const reportedAt = readString(raw.reported_at ?? raw.ReportedAt, "");

  const out: ExternalCheckRecord = {
    check_id: checkId,
    proposal_id: proposalId,
    snapshot_id: snapshotId,
    producer_principal: producerPrincipal,
    name,
    status,
    required_for_merge: requiredForMerge,
    summary,
    reported_at: reportedAt,
  };

  const artifactUri = readString(
    raw.artifact_uri ?? raw.ArtifactURI,
    "",
  ).trim();
  if (artifactUri.length > 0) {
    out.artifact_uri = artifactUri;
  }
  const signedDigest = readString(
    raw.signed_digest ?? raw.SignedDigest,
    "",
  ).trim();
  if (signedDigest.length > 0) {
    out.signed_digest = signedDigest;
  }
  const derivedStale =
    status === "stale" ||
    Boolean(raw.stale ?? raw.Stale) ||
    (currentSnapshotId !== undefined &&
      currentSnapshotId.length > 0 &&
      snapshotId.length > 0 &&
      snapshotId !== currentSnapshotId);
  if (derivedStale || typeof (raw.stale ?? raw.Stale) === "boolean") {
    out.stale = derivedStale;
  }
  return out;
}

function normalizeProposalRecord(
  raw: unknown,
  fallbackBranchId: number,
): ProposalRecord {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Proposal record payload is not an object.",
      fix_hint: "Check proposal endpoint response format.",
    });
  }
  const inner = isRecord(sanitized.proposal ?? sanitized.Proposal)
    ? ((sanitized.proposal ?? sanitized.Proposal) as Record<string, unknown>)
    : sanitized;

  const proposalId = readString(
    inner.proposal_id ?? inner.ProposalID,
    "",
  ).trim();
  const branchId = assertSafeBranchId(
    typeof (inner.branch_id ?? inner.BranchID) === "number"
      ? ((inner.branch_id ?? inner.BranchID) as number)
      : fallbackBranchId,
  );
  const targetBranchId = assertSafeBranchId(
    typeof (inner.target_branch_id ?? inner.TargetBranchID) === "number"
      ? ((inner.target_branch_id ?? inner.TargetBranchID) as number)
      : 0,
  );
  const baseSeq = readSafeNonNegativeInt(
    inner.base_snapshot_seq ?? inner.BaseSnapshotSeq,
    0,
  );
  const snapshotId =
    readString(
      inner.snapshot_id ??
        inner.SnapshotID ??
        sanitized.current_snapshot_id ??
        sanitized.CurrentSnapshotID,
      "",
    ).trim() || `${branchId}@${baseSeq}`;
  const authorPrincipal = readString(
    inner.author_principal ??
      inner.AuthorPrincipal ??
      inner.principal_id ??
      inner.PrincipalID,
    "",
  ).trim();
  const status =
    readString(inner.status ?? inner.Status, "open").trim() || "open";

  const out: ProposalRecord = {
    proposal_id: proposalId,
    branch_id: branchId,
    target_branch_id: targetBranchId,
    snapshot_id: snapshotId,
    author_principal: authorPrincipal,
    status,
  };

  const rationale = readString(
    inner.rationale ??
      inner.Rationale ??
      inner.rationale_ref ??
      inner.RationaleRef,
    "",
  ).trim();
  if (rationale.length > 0) {
    out.rationale = rationale;
  }
  const createdAt = readString(inner.created_at ?? inner.CreatedAt, "").trim();
  if (createdAt.length > 0) {
    out.created_at = createdAt;
  }
  const updatedAt = readString(inner.updated_at ?? inner.UpdatedAt, "").trim();
  if (updatedAt.length > 0) {
    out.updated_at = updatedAt;
  }

  const rawChecks =
    inner.external_checks ??
    inner.ExternalChecks ??
    sanitized.external_checks ??
    sanitized.ExternalChecks;
  if (Array.isArray(rawChecks)) {
    const checks: ExternalCheckRecord[] = [];
    for (const item of rawChecks) {
      const check = normalizeExternalCheckRecord(item, snapshotId);
      if (check !== null) {
        checks.push(check);
      }
    }
    out.external_checks = checks;
  }

  return out;
}

function normalizeProvenanceRecord(
  raw: unknown,
  fallbackBranchId: number,
): ProvenanceRecord | null {
  if (!isRecord(raw)) {
    return null;
  }
  const provenanceId = readString(
    raw.provenance_id ?? raw.ProvenanceID,
    "",
  ).trim();
  if (provenanceId.length === 0) {
    return null;
  }
  const branchId = assertSafeBranchId(
    typeof (raw.branch_id ?? raw.BranchID) === "number"
      ? ((raw.branch_id ?? raw.BranchID) as number)
      : fallbackBranchId,
  );
  const rawSnapId = readString(raw.snapshot_id ?? raw.SnapshotID, "").trim();
  const explicitSeq = raw.snapshot_seq ?? raw.SnapshotSeq;
  const snapshotSeq =
    typeof explicitSeq === "number"
      ? readSafeNonNegativeInt(explicitSeq, 0)
      : (parseSnapshotSeqFromId(rawSnapId) ?? 0);
  const snapshotId =
    rawSnapId.length > 0 ? rawSnapId : `${branchId}@${snapshotSeq}`;

  const principalId = readString(
    raw.principal_id ?? raw.PrincipalID,
    "",
  ).trim();
  const principalType =
    readString(raw.principal_type ?? raw.PrincipalType, "human").trim() ||
    "human";

  const revertsId = readString(
    raw.reverts_provenance_id ?? raw.RevertsProvenanceID,
    "",
  ).trim();
  const diffSummary = isRecord(raw.diff_summary ?? raw.DiffSummary)
    ? ((raw.diff_summary ?? raw.DiffSummary) as Record<string, unknown>)
    : undefined;
  const derivedOp =
    revertsId.length > 0
      ? "revert"
      : readString(diffSummary?.operation ?? diffSummary?.op, "commit");
  const operation =
    readString(raw.operation ?? raw.Operation, derivedOp).trim() || "commit";
  const committedAt = readString(raw.committed_at ?? raw.CommittedAt, "");

  const out: ProvenanceRecord = {
    provenance_id: provenanceId,
    branch_id: branchId,
    snapshot_seq: snapshotSeq,
    snapshot_id: snapshotId,
    principal_id: principalId,
    principal_type: principalType,
    operation,
    committed_at: committedAt,
  };
  const rationaleRef = readString(
    raw.rationale_ref ?? raw.RationaleRef,
    "",
  ).trim();
  if (rationaleRef.length > 0) {
    out.rationale_ref = rationaleRef;
  }
  return out;
}

function normalizeRevertResponse(raw: unknown): RevertResponse {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Revert response payload is not an object.",
      fix_hint: "Check /v1/provenance/{id}/revert response format.",
    });
  }
  const rawStaging =
    sanitized.staging_branch_id ??
    sanitized.StagingBranchID ??
    sanitized.branch_id ??
    sanitized.BranchID;
  if (typeof rawStaging !== "number") {
    throw new MarrowApiError(502, {
      code: "INVALID_BRANCH_ID",
      message: "Revert response lacks a numeric staging_branch_id.",
      fix_hint: "Check /v1/provenance/{id}/revert response format.",
    });
  }
  const stagingBranchId = assertSafeBranchId(rawStaging);
  const snapshotId =
    readString(sanitized.snapshot_id ?? sanitized.SnapshotID, "").trim() ||
    `${stagingBranchId}@1`;
  const provenanceId = readString(
    sanitized.provenance_id ?? sanitized.ProvenanceID,
    "",
  ).trim();

  return {
    staging_branch_id: stagingBranchId,
    snapshot_id: snapshotId,
    provenance_id: provenanceId,
  };
}

function normalizeNeighborhoodPage(
  raw: unknown,
  branchId: number,
  rootKind: string,
  rootId: string,
): NeighborhoodPage {
  assertSafeBranchId(branchId);
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Neighborhood response payload is not an object.",
      fix_hint: "Check /v1/branches/{id}/neighborhood response format.",
    });
  }

  const pageBranchId = assertSafeBranchId(
    typeof (sanitized.branch_id ?? sanitized.BranchID) === "number"
      ? ((sanitized.branch_id ?? sanitized.BranchID) as number)
      : branchId,
  );
  const snapshotId = readString(
    sanitized.snapshot_id ?? sanitized.SnapshotID,
    `${pageBranchId}@0`,
  );

  const rawEntities = Array.isArray(sanitized.entities ?? sanitized.Entities)
    ? ((sanitized.entities ?? sanitized.Entities) as unknown[])
    : [];
  const entities = rawEntities.map((entry) =>
    normalizeEntityRecord(entry, pageBranchId, snapshotId),
  );

  const resolvedRootKind =
    readString(sanitized.root_kind ?? sanitized.RootKind, rootKind).trim() ||
    rootKind;
  const resolvedRootId =
    readString(sanitized.root_id ?? sanitized.RootID, rootId).trim() || rootId;

  const kindByEntityId = new Map<string, string>();
  if (resolvedRootId.length > 0 && resolvedRootKind.length > 0) {
    kindByEntityId.set(resolvedRootId, resolvedRootKind);
  }
  for (const entity of entities) {
    if (entity.entity_id.length > 0 && entity.kind_id.length > 0) {
      kindByEntityId.set(entity.entity_id, entity.kind_id);
    }
  }

  const rawRelations = Array.isArray(sanitized.relations ?? sanitized.Relations)
    ? ((sanitized.relations ?? sanitized.Relations) as unknown[])
    : [];
  const relations: NeighborhoodRelation[] = [];
  for (const entry of rawRelations) {
    if (!isRecord(entry)) {
      continue;
    }
    const fromId = readString(
      entry.from_id ?? entry.FromID ?? entry.src_id ?? entry.SrcID,
      "",
    ).trim();
    const toId = readString(
      entry.to_id ?? entry.ToID ?? entry.dst_id ?? entry.DstID,
      "",
    ).trim();
    const relType = readString(
      entry.rel_type ??
        entry.RelType ??
        entry.relation_kind ??
        entry.RelationKind,
      "",
    ).trim();
    const fromKind =
      readString(entry.from_kind ?? entry.FromKind, "").trim() ||
      kindByEntityId.get(fromId) ||
      "";
    const toKind =
      readString(entry.to_kind ?? entry.ToKind, "").trim() ||
      kindByEntityId.get(toId) ||
      "";
    const plane =
      readString(entry.plane ?? entry.Plane, "intended").trim() || "intended";

    relations.push({
      from_kind: fromKind,
      from_id: fromId,
      rel_type: relType,
      to_kind: toKind,
      to_id: toId,
      plane,
    });
  }

  return {
    branch_id: pageBranchId,
    root_kind: resolvedRootKind,
    root_id: resolvedRootId,
    entities,
    relations,
    truncated: Boolean(sanitized.truncated ?? sanitized.Truncated),
    frontier_truncated_ids: readStringArray(
      sanitized.frontier_truncated_ids ?? sanitized.FrontierTruncatedIDs,
    ),
  };
}

function normalizePoolLeaseRecord(
  raw: unknown,
  fallbackBranchId: number,
  fallbackBindingId: number,
): PoolLeaseRecord {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Pool lease response payload is not an object.",
      fix_hint: "Check /v1/pools/allocate response format.",
    });
  }
  const branchId = assertSafeBranchId(
    typeof (sanitized.branch_id ?? sanitized.BranchID) === "number"
      ? ((sanitized.branch_id ?? sanitized.BranchID) as number)
      : fallbackBranchId,
  );
  const bindingId = readSafeNonNegativeInt(
    sanitized.binding_id ?? sanitized.BindingID,
    fallbackBindingId,
  );
  const leasedCidr = readString(
    sanitized.leased_cidr ?? sanitized.LeasedCIDR,
    "",
  ).trim();
  const leasedRange = readString(
    sanitized.leased_range ?? sanitized.LeasedRange,
    "",
  ).trim();
  const allocatedValue = readString(
    sanitized.allocated_value ??
      sanitized.AllocatedValue ??
      sanitized.value ??
      sanitized.Value ??
      (leasedCidr.length > 0 ? leasedCidr : undefined) ??
      (leasedRange.length > 0 ? leasedRange : undefined),
    "",
  ).trim();

  const record: PoolLeaseRecord = {
    lease_id: readString(sanitized.lease_id ?? sanitized.LeaseID, "").trim(),
    branch_id: branchId,
    binding_id: bindingId,
    allocated_value: allocatedValue,
    expires_at: readString(
      sanitized.expires_at ?? sanitized.ExpiresAt,
      "",
    ).trim(),
  };
  if (allocatedValue.length > 0) {
    record.value = allocatedValue;
  }
  if (leasedCidr.length > 0) {
    record.leased_cidr = leasedCidr;
  }
  if (leasedRange.length > 0) {
    record.leased_range = leasedRange;
  }
  return record;
}

function normalizeOwnershipCutoverResponse(
  raw: unknown,
  fallbackInput: OwnershipCutoverInput,
): OwnershipCutoverResponse {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isRecord(sanitized)) {
    throw new MarrowApiError(502, {
      code: "INVALID_RESPONSE",
      message: "Ownership cutover response payload is not an object.",
      fix_hint: "Check /v1/ownership/cutover response format.",
    });
  }

  const rawMode = readString(
    sanitized.mode ?? sanitized.Mode,
    fallbackInput.mode ?? "transfer",
  )
    .trim()
    .toLowerCase();
  const mode: "transfer" | "release" =
    rawMode === "release" ? "release" : "transfer";

  const kindId =
    readString(
      sanitized.kind_id ?? sanitized.KindID,
      fallbackInput.kind_id,
    ).trim() || fallbackInput.kind_id.trim();
  const fromPrincipal =
    readString(
      sanitized.from_principal ?? sanitized.FromPrincipal,
      fallbackInput.from_principal,
    ).trim() || fallbackInput.from_principal.trim();
  const defaultTarget =
    mode === "release"
      ? ""
      : (fallbackInput.to_principal?.trim() || MARROW_LOCAL_OWNER);
  const toPrincipal = readString(
    sanitized.to_principal ?? sanitized.ToPrincipal,
    defaultTarget,
  ).trim();

  const affectedEntities = readSafeNonNegativeInt(
    sanitized.affected_entities ?? sanitized.AffectedEntities,
    0,
  );
  const affectedFields = readSafeNonNegativeInt(
    sanitized.affected_fields ?? sanitized.AffectedFields,
    0,
  );
  const snapshotSeq = readSafeNonNegativeInt(
    sanitized.snapshot_seq ?? sanitized.SnapshotSeq,
    0,
  );
  const snapshotId =
    readString(sanitized.snapshot_id ?? sanitized.SnapshotID, "").trim() ||
    `0@${snapshotSeq}`;
  const provenanceId = readString(
    sanitized.provenance_id ?? sanitized.ProvenanceID,
    "",
  ).trim();

  const rawOutbox = sanitized.outbox_seq ?? sanitized.OutboxSeq;
  let outboxSeq: number | null | undefined;
  if (rawOutbox === null) {
    outboxSeq = null;
  } else if (typeof rawOutbox === "number") {
    outboxSeq = readSafeNonNegativeInt(rawOutbox, 0);
  }

  const response: OwnershipCutoverResponse = {
    mode,
    kind_id: kindId,
    from_principal: fromPrincipal,
    to_principal: toPrincipal,
    affected_entities: affectedEntities,
    affected_fields: affectedFields,
    snapshot_seq: snapshotSeq,
    snapshot_id: snapshotId,
    provenance_id: provenanceId,
    replayed: Boolean(sanitized.replayed ?? sanitized.Replayed ?? false),
  };
  if (outboxSeq !== undefined) {
    response.outbox_seq = outboxSeq;
  }
  return response;
}

export interface ApiClientOptions {
  baseUrl?: string;
  fetchImpl?: FetchImplementation;
}

function isAbortError(err: unknown): boolean {
  if (typeof err !== "object" || err === null) {
    return false;
  }
  return (err as { name?: unknown }).name === "AbortError";
}

async function requestJson(
  path: string,
  init: RequestInit = {},
  options: ApiClientOptions = {},
  skipAuthInvalidation = false,
): Promise<unknown> {
  if (init.signal?.aborted) {
    const reason: unknown = init.signal.reason;
    throw reason instanceof Error
      ? reason
      : new DOMException("The operation was aborted.", "AbortError");
  }

  const fetchFn = options.fetchImpl ?? globalThis.fetch;
  const baseUrl = (options.baseUrl ?? "").replace(/\/+$/, "");
  const headers = new Headers(init.headers);
  headers.set("Accept", "application/json");
  headers.set("Cache-Control", "no-store");
  if (init.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  if (inMemoryBearerToken !== null && inMemoryBearerToken.length > 0) {
    headers.set("Authorization", `Bearer ${inMemoryBearerToken}`);
  }

  let response: Response;
  try {
    response = await fetchFn(`${baseUrl}${path}`, {
      ...init,
      headers,
      credentials: "same-origin",
    });
  } catch (err) {
    if (init.signal?.aborted || isAbortError(err)) {
      throw err instanceof Error
        ? err
        : new DOMException("The operation was aborted.", "AbortError");
    }
    throw new MarrowApiError(0, {
      code: "NETWORK_UNAVAILABLE",
      message: "The host shell could not reach the Marrow API server.",
      fix_hint: "Check network connectivity and server status.",
      retryable: true,
    });
  }

  let parsedBody: unknown = null;
  const text = await response.text();
  if (text.trim().length > 0) {
    try {
      parsedBody = sanitizeSecretPayload(JSON.parse(text) as unknown);
    } catch {
      parsedBody = null;
    }
  }

  if (!response.ok) {
    const payload: ApiErrorPayload = isRecord(parsedBody)
      ? {
          code: readString(
            parsedBody.code,
            response.status === 401
              ? "UNAUTHENTICATED"
              : `HTTP_${response.status}`,
          ),
          constraint_kind:
            typeof parsedBody.constraint_kind === "string"
              ? parsedBody.constraint_kind
              : undefined,
          entity_id:
            typeof parsedBody.entity_id === "string"
              ? parsedBody.entity_id
              : undefined,
          field:
            typeof parsedBody.field === "string" ? parsedBody.field : undefined,
          principal_id:
            typeof parsedBody.principal_id === "string"
              ? parsedBody.principal_id
              : undefined,
          from_bundle:
            typeof parsedBody.from_bundle === "string"
              ? parsedBody.from_bundle
              : undefined,
          to_bundle:
            typeof parsedBody.to_bundle === "string"
              ? parsedBody.to_bundle
              : undefined,
          error_count:
            typeof parsedBody.error_count === "number"
              ? parsedBody.error_count
              : undefined,
          message:
            typeof parsedBody.message === "string"
              ? parsedBody.message
              : undefined,
          witness: isRecord(parsedBody.witness)
            ? parsedBody.witness
            : undefined,
          fix_hint:
            typeof parsedBody.fix_hint === "string"
              ? parsedBody.fix_hint
              : undefined,
          retryable: Boolean(parsedBody.retryable),
          rejected: Array.isArray(parsedBody.rejected)
            ? (parsedBody.rejected as ApiErrorPayload["rejected"])
            : undefined,
        }
      : {
          code:
            response.status === 401
              ? "UNAUTHENTICATED"
              : `HTTP_${response.status}`,
          message: `The server returned HTTP ${response.status}.`,
          fix_hint: "Check request credentials and parameters.",
        };

    if (
      !skipAuthInvalidation &&
      (response.status === 401 || payload.code === "PRINCIPAL_REVOKED")
    ) {
      invalidateAuthSession(payload.code);
    }

    throw new MarrowApiError(response.status, payload);
  }

  return parsedBody;
}

export function createApiClient(options: ApiClientOptions = {}) {
  return {
    async getAuthMethods(
      reqOptions?: { signal?: AbortSignal },
    ): Promise<AuthMethodsResponse> {
      const body = await requestJson(
        "/v1/auth/methods",
        {
          method: "GET",
          ...(reqOptions?.signal !== undefined
            ? { signal: reqOptions.signal }
            : {}),
        },
        options,
        true,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Auth methods payload is not an object.",
          fix_hint: "Check /v1/auth/methods response format.",
        });
      }
      return {
        mode: body.mode === "local" ? "local" : "external",
        policy_profile:
          body.policy_profile === "enterprise" ? "enterprise" : "standard",
        adapters: readStringArray(body.adapters),
        session_ttl_seconds: readSafeNonNegativeInt(
          body.session_ttl_seconds,
          0,
        ),
        idle_timeout_seconds: readSafeNonNegativeInt(
          body.idle_timeout_seconds,
          0,
        ),
      };
    },

    async loginWithAdapter(
      input: AuthLoginInput,
    ): Promise<AuthSessionResponse> {
      const body = await requestJson(
        "/v1/auth/login",
        {
          method: "POST",
          body: JSON.stringify(input),
        },
        options,
        true,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Auth login payload is not an object.",
          fix_hint: "Check /v1/auth/login response format.",
        });
      }
      cookieSessionActive = true;
      const session: AuthSessionResponse = {
        principal_id: readString(body.principal_id, ""),
        principal_type: readString(body.principal_type, ""),
        expires_at: readString(body.expires_at, ""),
        token: readString(body.token, ""),
      };
      const actorId = readString(body.actor_id, "").trim();
      if (actorId.length > 0) {
        session.actor_id = actorId;
      }
      return session;
    },

    async beginPasskeyAuth(
      principalId?: string,
    ): Promise<PasskeyBeginResponse> {
      const payload =
        principalId !== undefined && principalId.trim().length > 0
          ? { principal_id: principalId.trim() }
          : {};
      const body = await requestJson(
        "/v1/auth/passkey/begin",
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
        true,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Passkey begin payload is not an object.",
          fix_hint: "Check /v1/auth/passkey/begin response format.",
        });
      }
      const out: PasskeyBeginResponse = {
        challenge_id: readString(body.challenge_id, ""),
        challenge: readString(body.challenge, ""),
        rp_id: readString(body.rp_id, ""),
        timeout_ms: readSafeNonNegativeInt(body.timeout_ms, 60000),
      };
      const allow = readStringArray(body.allow_credentials);
      if (allow.length > 0) {
        out.allow_credentials = allow;
      }
      return out;
    },

    async finishPasskeyAuth(
      input: PasskeyFinishInput,
    ): Promise<AuthSessionResponse> {
      const body = await requestJson(
        "/v1/auth/passkey/finish",
        {
          method: "POST",
          body: JSON.stringify(input),
        },
        options,
        true,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Passkey finish payload is not an object.",
          fix_hint: "Check /v1/auth/passkey/finish response format.",
        });
      }
      cookieSessionActive = true;
      const session: AuthSessionResponse = {
        principal_id: readString(body.principal_id, ""),
        principal_type: readString(body.principal_type, ""),
        expires_at: readString(body.expires_at, ""),
        token: readString(body.token, ""),
      };
      const actorId = readString(body.actor_id, "").trim();
      if (actorId.length > 0) {
        session.actor_id = actorId;
      }
      return session;
    },

    async logoutSession(): Promise<AuthLogoutResponse | null> {
      try {
        const body = await requestJson(
          "/v1/auth/logout",
          { method: "POST" },
          options,
          true,
        );
        if (isRecord(body)) {
          return { status: readString(body.status, "logged_out") };
        }
        return { status: "logged_out" };
      } catch {
        return null;
      } finally {
        clearBearerToken();
      }
    },

    async getEffectiveAcl(
      reqOptions?: { signal?: AbortSignal },
    ): Promise<EffectiveAclResponse> {
      const body = await requestJson(
        "/v1/auth/effective-acl",
        {
          method: "GET",
          ...(reqOptions?.signal !== undefined
            ? { signal: reqOptions.signal }
            : {}),
        },
        options,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Effective ACL payload is not an object.",
          fix_hint: "Check /v1/auth/effective-acl response format.",
        });
      }
      const rawApproval = isRecord(body.approval_policies)
        ? body.approval_policies
        : {};
      const rawNamespaces = isRecord(rawApproval.namespaces)
        ? rawApproval.namespaces
        : {};
      const namespaces: EffectiveAclResponse["approval_policies"]["namespaces"] =
        {};
      for (const [ns, pol] of Object.entries(rawNamespaces)) {
        if (isRecord(pol)) {
          namespaces[ns] = {
            require_4eyes: Boolean(pol.require_4eyes),
            enforce_on_admins: Boolean(pol.enforce_on_admins),
          };
        }
      }
      const out: EffectiveAclResponse = {
        principal_id: readString(body.principal_id, ""),
        principal_type: readString(body.principal_type, ""),
        policy_profile:
          body.policy_profile === "enterprise" ? "enterprise" : "standard",
        roles: readStringArray(body.roles),
        allowed_namespaces: readStringArray(body.allowed_namespaces),
        allowed_branches: readStringArray(body.allowed_branches),
        allowed_planes: readStringArray(body.allowed_planes),
        allowed_operations: readStringArray(body.allowed_operations),
        approval_policies: {
          require_4eyes: Boolean(rawApproval.require_4eyes),
          enforce_on_admins: Boolean(rawApproval.enforce_on_admins),
          namespaces,
        },
        can_revoke: Boolean(body.can_revoke),
        expires_at: readString(body.expires_at, ""),
      };
      const actorId = readString(body.actor_id, "").trim();
      if (actorId.length > 0) {
        out.actor_id = actorId;
      }
      return out;
    },

    async revokePrincipal(
      input: AuthRevokeInput,
    ): Promise<AuthRevokeResponse> {
      const body = await requestJson(
        "/v1/auth/revoke",
        {
          method: "POST",
          body: JSON.stringify(input),
        },
        options,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Auth revoke payload is not an object.",
          fix_hint: "Check /v1/auth/revoke response format.",
        });
      }
      return {
        status: readString(body.status, "revoked"),
        principal_id: readString(body.principal_id, input.principal_id),
        min_issued_at: readString(body.min_issued_at, ""),
      };
    },

    async listNamespaces(
      includeArchived = false,
      reqOptions?: { signal?: AbortSignal },
    ): Promise<NamespaceRecord[]> {
      const suffix = includeArchived ? "?include_archived=true" : "";
      const body = await requestJson(
        `/v1/namespaces${suffix}`,
        {
          method: "GET",
          ...(reqOptions?.signal !== undefined
            ? { signal: reqOptions.signal }
            : {}),
        },
        options,
      );
      if (!isRecord(body) || !Array.isArray(body.items)) {
        return [];
      }
      const items: NamespaceRecord[] = [];
      for (const raw of body.items) {
        if (!isRecord(raw)) {
          continue;
        }
        const nsId = readString(raw.namespace_id, "").trim();
        const name = readString(raw.name, "").trim();
        if (nsId.length === 0 || name.length === 0) {
          continue;
        }
        const rec: NamespaceRecord = {
          namespace_id: nsId,
          name,
          enforce_4eyes_on_admins: Boolean(raw.enforce_4eyes_on_admins),
          created_at: readString(raw.created_at, ""),
        };
        const desc = readString(raw.description, "").trim();
        if (desc.length > 0) {
          rec.description = desc;
        }
        const archivedAt = readString(raw.archived_at, "").trim();
        if (archivedAt.length > 0) {
          rec.archived_at = archivedAt;
        }
        items.push(rec);
      }
      return items;
    },

    async createNamespace(
      input: CreateNamespaceInput,
    ): Promise<NamespaceRecord> {
      const body = await requestJson(
        "/v1/namespaces",
        {
          method: "POST",
          body: JSON.stringify(input),
        },
        options,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Create namespace payload is not an object.",
          fix_hint: "Check /v1/namespaces response format.",
        });
      }
      const rec: NamespaceRecord = {
        namespace_id: readString(body.namespace_id, ""),
        name: readString(body.name, input.name),
        enforce_4eyes_on_admins: Boolean(body.enforce_4eyes_on_admins),
        created_at: readString(body.created_at, ""),
      };
      const desc = readString(body.description, "").trim();
      if (desc.length > 0) {
        rec.description = desc;
      }
      const archivedAt = readString(body.archived_at, "").trim();
      if (archivedAt.length > 0) {
        rec.archived_at = archivedAt;
      }
      return rec;
    },

    async updateNamespace(
      idOrName: string,
      input: UpdateNamespaceInput,
    ): Promise<NamespaceRecord> {
      const body = await requestJson(
        `/v1/namespaces/${encodeURIComponent(idOrName)}`,
        {
          method: "PATCH",
          body: JSON.stringify(input),
        },
        options,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Update namespace payload is not an object.",
          fix_hint: "Check /v1/namespaces/{id} response format.",
        });
      }
      const rec: NamespaceRecord = {
        namespace_id: readString(body.namespace_id, idOrName),
        name: readString(body.name, ""),
        enforce_4eyes_on_admins: Boolean(body.enforce_4eyes_on_admins),
        created_at: readString(body.created_at, ""),
      };
      const desc = readString(body.description, "").trim();
      if (desc.length > 0) {
        rec.description = desc;
      }
      const archivedAt = readString(body.archived_at, "").trim();
      if (archivedAt.length > 0) {
        rec.archived_at = archivedAt;
      }
      return rec;
    },

    async importBranchData(
      branchId: number,
      input: BulkImportInput,
    ): Promise<BulkImportResponse> {
      const safeId = assertSafeBranchId(branchId);
      const body = await requestJson(
        `/v1/branches/${safeId}/import`,
        {
          method: "POST",
          body: JSON.stringify(input),
        },
        options,
      );
      if (!isRecord(body)) {
        throw new MarrowApiError(502, {
          code: "INVALID_RESPONSE",
          message: "Bulk import payload is not an object.",
          fix_hint: "Check /v1/branches/{id}/import response format.",
        });
      }
      const errors: BulkImportRowError[] = [];
      if (Array.isArray(body.errors)) {
        for (const rawErr of body.errors) {
          if (!isRecord(rawErr)) {
            continue;
          }
          errors.push({
            index: readSafeNonNegativeInt(rawErr.index, 0),
            code: readString(rawErr.code, "IMPORT_ERROR"),
            message: readString(rawErr.message, "Row import failed."),
          });
        }
      }
      return {
        branch_id: assertSafeBranchId(
          typeof body.branch_id === "number" ? body.branch_id : safeId,
        ),
        branch_name: readString(body.branch_name, ""),
        snapshot_id: readString(body.snapshot_id, ""),
        staged_count: readSafeNonNegativeInt(body.staged_count, 0),
        skipped_count: readSafeNonNegativeInt(body.skipped_count, 0),
        errors,
      };
    },

    async exportBranchData(
      branchId: number,
      params: BulkExportParams,
    ): Promise<BulkExportResponse> {
      const safeId = assertSafeBranchId(branchId);
      const query = new URLSearchParams();
      query.set("kind", params.kind);
      query.set("format", params.format);
      const ns = params.namespaceId?.trim() || activeNamespaceScopeId || "";
      if (ns.length > 0 && ns !== "*") {
        query.set("namespace", ns);
      }

      const fetchFn = options.fetchImpl ?? globalThis.fetch;
      const baseUrl = (options.baseUrl ?? "").replace(/\/+$/, "");
      const headers = new Headers();
      headers.set("Cache-Control", "no-store");
      if (inMemoryBearerToken !== null && inMemoryBearerToken.length > 0) {
        headers.set("Authorization", `Bearer ${inMemoryBearerToken}`);
      }

      let response: Response;
      try {
        response = await fetchFn(
          `${baseUrl}/v1/branches/${safeId}/export?${query.toString()}`,
          {
            method: "GET",
            headers,
            credentials: "same-origin",
          },
        );
      } catch {
        throw new MarrowApiError(0, {
          code: "NETWORK_UNAVAILABLE",
          message: "The host shell could not reach the Marrow API server.",
          fix_hint: "Check network connectivity and server status.",
          retryable: true,
        });
      }

      const body = await response.text();
      if (!response.ok) {
        let parsed: ApiErrorPayload = {
          code:
            response.status === 401
              ? "UNAUTHENTICATED"
              : `HTTP_${response.status}`,
          message: `The server returned HTTP ${response.status}.`,
          fix_hint: "Check export parameters and permissions.",
        };
        try {
          const jsonBody = JSON.parse(body) as unknown;
          if (isRecord(jsonBody)) {
            parsed = {
              code: readString(jsonBody.code, parsed.code),
              message: readString(jsonBody.message, parsed.message),
              fix_hint: readString(jsonBody.fix_hint, parsed.fix_hint),
              retryable: Boolean(jsonBody.retryable),
            };
          }
        } catch {
          // Keep default error envelope when body is not JSON.
        }
        if (response.status === 401 || parsed.code === "PRINCIPAL_REVOKED") {
          invalidateAuthSession(parsed.code);
        }
        throw new MarrowApiError(response.status, parsed);
      }

      const contentType =
        response.headers.get("content-type") ??
        (params.format === "csv"
          ? "text/csv"
          : params.format === "ndjson"
            ? "application/x-ndjson"
            : "application/yaml");
      const ext = params.format === "yaml" ? "yaml" : params.format;
      const safeKind = params.kind.replace(/[^A-Za-z0-9._-]/g, "_");
      return {
        body,
        content_type: contentType,
        filename: `${safeKind}-b${safeId}.${ext}`,
      };
    },

    async getUserPreferences(
      reqOptions?: { signal?: AbortSignal },
    ): Promise<UserPreferencesPayload> {
      const body = await requestJson(
        "/v1/me/preferences",
        {
          method: "GET",
          ...(reqOptions?.signal !== undefined
            ? { signal: reqOptions.signal }
            : {}),
        },
        options,
      );
      if (!isRecord(body)) {
        return {};
      }
      const out: UserPreferencesPayload = {};
      if (typeof body.theme_id === "string" && body.theme_id.trim().length > 0) {
        out.theme_id = body.theme_id.trim();
      }
      if (body.color_scheme === "light" || body.color_scheme === "dark") {
        out.color_scheme = body.color_scheme;
      }
      if (body.density === "default" || body.density === "compact") {
        out.density = body.density;
      }
      if (
        typeof body.default_namespace_id === "string" &&
        body.default_namespace_id.trim().length > 0
      ) {
        out.default_namespace_id = body.default_namespace_id.trim();
      }
      if (isRecord(body.view_overrides)) {
        const cleanViews: Record<string, Record<string, unknown>> = {};
        for (const [k, v] of Object.entries(body.view_overrides)) {
          if (isRecord(v)) {
            cleanViews[k] = v;
          }
        }
        out.view_overrides = cleanViews;
      }
      if (isRecord(body.slot_winners)) {
        const cleanWinners: Record<string, string> = {};
        for (const [k, v] of Object.entries(body.slot_winners)) {
          if (typeof v === "string" && v.trim().length > 0) {
            cleanWinners[k] = v.trim();
          }
        }
        out.slot_winners = cleanWinners;
      }
      return out;
    },

    async saveUserPreferences(
      prefs: UserPreferencesPayload,
    ): Promise<UserPreferencesPayload> {
      const body = await requestJson(
        "/v1/me/preferences",
        {
          method: "PUT",
          body: JSON.stringify(prefs),
        },
        options,
      );
      if (!isRecord(body)) {
        return prefs;
      }
      return body as UserPreferencesPayload;
    },

    async exportUserPreferences(
      target: "views" | "theme" = "views",
    ): Promise<{ body: string; filename: string }> {
      const fetchFn = options.fetchImpl ?? globalThis.fetch;
      const baseUrl = (options.baseUrl ?? "").replace(/\/+$/, "");
      const headers = new Headers();
      headers.set("Cache-Control", "no-store");
      if (inMemoryBearerToken !== null && inMemoryBearerToken.length > 0) {
        headers.set("Authorization", `Bearer ${inMemoryBearerToken}`);
      }
      const response = await fetchFn(
        `${baseUrl}/v1/me/preferences/export?target=${encodeURIComponent(target)}`,
        {
          method: "GET",
          headers,
          credentials: "same-origin",
        },
      );
      const text = await response.text();
      if (!response.ok) {
        let parsed: ApiErrorPayload = {
          code: `HTTP_${response.status}`,
          message: `The server returned HTTP ${response.status}.`,
          fix_hint: "Check preferences export permissions.",
        };
        try {
          const jsonBody = JSON.parse(text) as unknown;
          if (isRecord(jsonBody)) {
            parsed = {
              code: readString(jsonBody.code, parsed.code),
              message: readString(jsonBody.message, parsed.message),
              fix_hint: readString(jsonBody.fix_hint, parsed.fix_hint),
              retryable: Boolean(jsonBody.retryable),
            };
          }
        } catch {
          // Keep default envelope.
        }
        throw new MarrowApiError(response.status, parsed);
      }
      return {
        body: text,
        filename: target === "theme" ? "theme.yaml" : "views.yaml",
      };
    },

    async listSchemaUpgrades(
      reqOptions?: { signal?: AbortSignal },
    ): Promise<{ items: SchemaUpgradeRecord[] }> {
      try {
        const body = await requestJson(
          "/v1/schema-upgrades",
          {
            method: "GET",
            ...(reqOptions?.signal !== undefined
              ? { signal: reqOptions.signal }
              : {}),
          },
          options,
        );
        if (!isRecord(body) || !Array.isArray(body.items)) {
          return { items: [] };
        }
        const items: SchemaUpgradeRecord[] = [];
        for (const raw of body.items) {
          if (!isRecord(raw)) {
            continue;
          }
          const id = readString(raw.upgrade_id, "").trim();
          if (id.length === 0) {
            continue;
          }
          const violations: SchemaUpgradeViolationRecord[] = [];
          if (Array.isArray(raw.violations)) {
            for (const v of raw.violations) {
              if (!isRecord(v)) {
                continue;
              }
              const vio: SchemaUpgradeViolationRecord = {
                violation_id: readString(v.violation_id, ""),
                entity_id: readString(v.entity_id, ""),
                field_or_relation: readString(v.field_or_relation, ""),
                error_code: readString(v.error_code, ""),
              };
              const msg = readString(v.message, "").trim();
              if (msg.length > 0) {
                vio.message = msg;
              }
              violations.push(vio);
            }
          }
          const rec: SchemaUpgradeRecord = {
            upgrade_id: id,
            from_bundle_id: readString(raw.from_bundle_id, ""),
            to_bundle_id: readString(raw.to_bundle_id, ""),
            status: readString(raw.status, "pending"),
            pending_violations_count: readSafeNonNegativeInt(
              raw.pending_violations_count,
              violations.length,
            ),
            ...(violations.length > 0 ? { violations } : {}),
          };
          items.push(rec);
        }
        return { items };
      } catch (err) {
        if (err instanceof MarrowApiError && err.status === 404) {
          return { items: [] };
        }
        throw err;
      }
    },

    async getSchemaUpgrade(
      upgradeId: string,
      reqOptions?: { signal?: AbortSignal },
    ): Promise<SchemaUpgradeRecord | null> {
      try {
        const body = await requestJson(
          `/v1/schema-upgrades/${encodeURIComponent(upgradeId)}`,
          {
            method: "GET",
            ...(reqOptions?.signal !== undefined
              ? { signal: reqOptions.signal }
              : {}),
          },
          options,
        );
        if (!isRecord(body)) {
          return null;
        }
        const id = readString(body.upgrade_id, upgradeId).trim();
        if (id.length === 0) {
          return null;
        }
        const violations: SchemaUpgradeViolationRecord[] = [];
        if (Array.isArray(body.violations)) {
          for (const v of body.violations) {
            if (!isRecord(v)) {
              continue;
            }
            const vio: SchemaUpgradeViolationRecord = {
              violation_id: readString(v.violation_id, ""),
              entity_id: readString(v.entity_id, ""),
              field_or_relation: readString(v.field_or_relation, ""),
              error_code: readString(v.error_code, ""),
            };
            const msg = readString(v.message, "").trim();
            if (msg.length > 0) {
              vio.message = msg;
            }
            violations.push(vio);
          }
        }
        return {
          upgrade_id: id,
          from_bundle_id: readString(body.from_bundle_id, ""),
          to_bundle_id: readString(body.to_bundle_id, ""),
          status: readString(body.status, "pending"),
          pending_violations_count: readSafeNonNegativeInt(
            body.pending_violations_count,
            violations.length,
          ),
          ...(violations.length > 0 ? { violations } : {}),
        };
      } catch (err) {
        if (err instanceof MarrowApiError && err.status === 404) {
          return null;
        }
        throw err;
      }
    },

    async fetchBootstrap(): Promise<UIBootstrapPayload> {
      const body = await requestJson(
        "/v1/ui/bootstrap",
        { method: "GET" },
        options,
      );
      return normalizeBootstrapPayload(body);
    },

    async listBranches(): Promise<BranchRecord[]> {
      const body = await requestJson(
        "/v1/branches",
        { method: "GET" },
        options,
      );
      const rawList = Array.isArray(body)
        ? body
        : isRecord(body) && Array.isArray(body.branches)
          ? body.branches
          : [];
      return rawList.map((item) => normalizeBranchRecord(item));
    },

    async getBranch(branchId: number): Promise<BranchRecord> {
      const safeId = assertSafeBranchId(branchId);
      const body = await requestJson(
        `/v1/branches/${safeId}`,
        { method: "GET" },
        options,
      );
      return normalizeBranchRecord(body);
    },

    async createBranch(
      input: string | CreateBranchInput,
    ): Promise<BranchRecord> {
      const spec: CreateBranchInput =
        typeof input === "string" ? { name: input } : input;
      const trimmedName = spec.name.trim();
      if (trimmedName.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message: "Branch creation requires a non-empty Branch name.",
          fix_hint: "Enter a valid Branch name.",
        });
      }
      const parentId = assertSafeBranchId(
        spec.parent_branch_id ?? spec.from_branch_id ?? 0,
      );
      const payload: Record<string, unknown> = {
        name: trimmedName,
        parent_branch_id: parentId,
      };
      if (spec.branch_id !== undefined) {
        payload.branch_id = assertSafeBranchId(spec.branch_id);
      }
      if (spec.hot_pin_ttl_seconds !== undefined) {
        payload.hot_pin_ttl_seconds = readSafeNonNegativeInt(
          spec.hot_pin_ttl_seconds,
          0,
        );
      }
      const body = await requestJson(
        "/v1/branches",
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
      );
      return normalizeBranchRecord(body);
    },

    async abortBranch(branchId: number): Promise<BranchRecord> {
      const safeId = assertSafeBranchId(branchId);
      const body = await requestJson(
        `/v1/branches/${safeId}/abort`,
        { method: "POST" },
        options,
      );
      return normalizeBranchRecord(body);
    },

    async listKinds(): Promise<SchemaKindRecord[]> {
      const body = await requestJson("/v1/kinds", { method: "GET" }, options);
      const rawList = Array.isArray(body)
        ? body
        : isRecord(body) && Array.isArray(body.kinds)
          ? body.kinds
          : [];
      return rawList.map((item) => normalizeKindRecord(item));
    },

    async listEntities(
      branchId: number,
      params: ListEntitiesParams,
    ): Promise<EntityListPage> {
      const safeId = assertSafeBranchId(branchId);
      const trimmedKind = params.kind.trim();
      if (trimmedKind.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message: "Entity query requires a Schema Kind ID.",
          fix_hint: "Select a valid Schema Kind.",
        });
      }

      const query = new URLSearchParams();
      query.set("kind", trimmedKind);
      if (params.limit !== undefined) {
        query.set("limit", String(params.limit));
      }
      if (params.maxScanRows !== undefined) {
        query.set("max_scan_rows", String(params.maxScanRows));
      }
      if (params.snapshotSeq !== undefined) {
        query.set(
          "snapshot_seq",
          String(readSafeNonNegativeInt(params.snapshotSeq, 0)),
        );
      }
      const effectiveNs =
        params.namespaceId !== undefined && params.namespaceId.length > 0
          ? params.namespaceId
          : activeNamespaceScopeId !== null && activeNamespaceScopeId !== "*"
            ? activeNamespaceScopeId
            : "";
      if (effectiveNs.length > 0) {
        query.set("namespace_id", effectiveNs);
      }
      if (params.cursor !== undefined && params.cursor.length > 0) {
        query.set("cursor", params.cursor);
      }
      if (params.includeIntended !== undefined) {
        query.set("include_intended", String(params.includeIntended));
      }
      if (params.includeObserved !== undefined) {
        query.set("include_observed", String(params.includeObserved));
      }
      if (params.equals !== undefined) {
        for (const [rawField, rawVal] of Object.entries(params.equals)) {
          const field = rawField.trim();
          if (
            field.length > 0 &&
            (typeof rawVal === "string" ||
              typeof rawVal === "number" ||
              typeof rawVal === "boolean")
          ) {
            query.set(`eq.${field}`, String(rawVal));
          }
        }
      }

      const body = await requestJson(
        `/v1/branches/${safeId}/entities?${query.toString()}`,
        { method: "GET" },
        options,
      );
      return normalizeEntityListPage(body, safeId);
    },

    async getEntity(
      branchId: number,
      kindId: string,
      entityId: string,
      snapshotSeq?: number,
    ): Promise<EntityRecord> {
      const safeId = assertSafeBranchId(branchId);
      const suffix =
        snapshotSeq !== undefined
          ? `?snapshot_seq=${readSafeNonNegativeInt(snapshotSeq, 0)}`
          : "";
      const body = await requestJson(
        `/v1/branches/${safeId}/entities/${encodeURIComponent(kindId)}/${encodeURIComponent(entityId)}${suffix}`,
        { method: "GET" },
        options,
      );
      return normalizeEntityRecord(body, safeId);
    },

    async commitMutations(
      branchId: number,
      input:
        | ReadonlyArray<EntityMutationInput>
        | { entities: ReadonlyArray<EntityMutationInput>; rationale?: string },
      _rationale?: string,
    ): Promise<CommitMutationResponse> {
      const safeId = assertSafeBranchId(branchId);
      const rawEntities = Array.isArray(input)
        ? input
        : (input as { entities: ReadonlyArray<EntityMutationInput> }).entities;

      if (rawEntities.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message: "Mutation batch contains zero Entity operations.",
          fix_hint: "Include at least one Entity mutation.",
        });
      }

      const entities = rawEntities.map((item) => {
        const dto: Record<string, unknown> = {
          op: item.op,
          kind_id: item.kind_id,
          entity_id: item.entity_id,
          plane: item.plane ?? "intended",
        };
        if (item.namespace_id !== undefined && item.namespace_id.length > 0) {
          dto.namespace_id = item.namespace_id;
        } else if (
          activeNamespaceScopeId !== null &&
          activeNamespaceScopeId !== "*"
        ) {
          dto.namespace_id = activeNamespaceScopeId;
        }
        if (item.fields !== undefined) {
          dto.fields = item.fields;
        }
        return dto;
      });

      const body = await requestJson(
        `/v1/branches/${safeId}/mutations`,
        {
          method: "POST",
          body: JSON.stringify({ entities }),
        },
        options,
      );
      return normalizeCommitMutationResponse(body, safeId);
    },

    async expandBlueprint(
      branchId: number,
      input: ExpandBlueprintInput,
    ): Promise<ExpandBlueprintResponse> {
      const safeId = assertSafeBranchId(branchId);
      const trimmedBlueprintId = input.blueprint_id.trim();
      if (trimmedBlueprintId.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message: "Blueprint expansion requires a blueprint_id.",
          fix_hint: "Select a valid Blueprint.",
        });
      }

      const payload: Record<string, unknown> = {
        blueprint_id: trimmedBlueprintId,
        params: input.params ?? {},
      };
      if (
        input.namespace_id !== undefined &&
        input.namespace_id.trim().length > 0
      ) {
        payload.namespace_id = input.namespace_id.trim();
      }

      const body = await requestJson(
        `/v1/branches/${safeId}/blueprints`,
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
      );
      return normalizeExpandBlueprintResponse(body, safeId);
    },

    async listDrift(branchId: number): Promise<DriftListPage> {
      const safeId = assertSafeBranchId(branchId);
      const body = await requestJson(
        `/v1/branches/${safeId}/drift`,
        { method: "GET" },
        options,
      );
      const record = isRecord(body) ? body : {};
      const rawItems = Array.isArray(record.items) ? record.items : [];
      return {
        branch_id: safeId,
        items: rawItems.map((entry) => normalizeDriftRecord(entry, safeId)),
        truncated: Boolean(record.truncated),
      };
    },

    async adoptDrift(
      branchId: number,
      input: AdoptDriftInput | ReadonlyArray<string>,
    ): Promise<AdoptDriftResponse> {
      const safeId = assertSafeBranchId(branchId);
      const spec: AdoptDriftInput = Array.isArray(input)
        ? { drift_ids: [...input] }
        : (input as AdoptDriftInput);

      if (spec.drift_ids.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message: "Adopt Drift requires at least one open Drift ID.",
          fix_hint: "Select one or more open Drift rows.",
        });
      }

      const srcBranchId =
        spec.source_branch_id !== undefined
          ? assertSafeBranchId(spec.source_branch_id)
          : safeId;
      const resolvedTarget =
        spec.target_branch_id !== undefined
          ? assertSafeBranchId(spec.target_branch_id)
          : safeId !== srcBranchId && safeId > 0
            ? safeId
            : undefined;

      const payload: Record<string, unknown> = {
        drift_ids: spec.drift_ids,
      };
      if (resolvedTarget !== undefined && resolvedTarget > 0) {
        payload.target_branch_id = resolvedTarget;
      }
      if (
        spec.branch_name !== undefined &&
        spec.branch_name.trim().length > 0
      ) {
        payload.branch_name = spec.branch_name.trim();
      }

      const body = await requestJson(
        `/v1/branches/${srcBranchId}/drift/adopt`,
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
      );
      return normalizeAdoptDriftResponse(
        body,
        resolvedTarget ?? safeId,
        spec.drift_ids.length,
      );
    },

    async getBranchDiff(
      branchId: number,
      targetBranchId = 0,
    ): Promise<BranchDiffReport> {
      const safeSource = assertSafeBranchId(branchId);
      const safeTarget = assertSafeBranchId(targetBranchId);
      const body = await requestJson(
        `/v1/branches/${safeSource}/diff?target_branch_id=${safeTarget}`,
        { method: "GET" },
        options,
      );
      return normalizeBranchDiffReport(body, safeSource, safeTarget);
    },

    async validateMerge(
      branchId: number,
      targetBranchId = 0,
    ): Promise<ValidateMergeReport> {
      const safeSource = assertSafeBranchId(branchId);
      const safeTarget = assertSafeBranchId(targetBranchId);
      const body = await requestJson(
        `/v1/branches/${safeSource}/validate-merge`,
        {
          method: "POST",
          body: JSON.stringify({ target_branch_id: safeTarget }),
        },
        options,
      );
      return normalizeValidateMergeReport(body);
    },

    async mergeBranch(
      branchId: number,
      targetOrInput: number | MergeBranchInput = 0,
    ): Promise<CommitMutationResponse> {
      const safeSource = assertSafeBranchId(branchId);
      const spec: MergeBranchInput =
        typeof targetOrInput === "number"
          ? { target_branch_id: targetOrInput }
          : targetOrInput;
      const safeTarget = assertSafeBranchId(spec.target_branch_id ?? 0);

      const payload: Record<string, unknown> = {
        target_branch_id: safeTarget,
      };
      if (
        spec.expected_bundle_id !== undefined &&
        spec.expected_bundle_id.length > 0
      ) {
        payload.expected_bundle_id = spec.expected_bundle_id;
      }
      if (spec.expected_intended_seq !== undefined) {
        payload.expected_intended_seq = readSafeNonNegativeInt(
          spec.expected_intended_seq,
          0,
        );
      }
      if (spec.proposal_id !== undefined && spec.proposal_id.length > 0) {
        payload.proposal_id = spec.proposal_id;
      }
      if (
        spec.idempotency_key !== undefined &&
        spec.idempotency_key.length > 0
      ) {
        payload.idempotency_key = spec.idempotency_key;
      }
      if (spec.update_managed_fields !== undefined) {
        payload.update_managed_fields = spec.update_managed_fields;
      }

      const body = await requestJson(
        `/v1/branches/${safeSource}/merge`,
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
      );
      return normalizeCommitMutationResponse(body, safeTarget);
    },

    async rebaseBranch(branchId: number): Promise<BranchRecord> {
      const safeId = assertSafeBranchId(branchId);
      const body = await requestJson(
        `/v1/branches/${safeId}/rebase`,
        { method: "POST" },
        options,
      );
      return normalizeBranchRecord(body);
    },

    async getBranchProposal(branchId: number): Promise<ProposalRecord | null> {
      const safeId = assertSafeBranchId(branchId);
      try {
        const body = await requestJson(
          `/v1/branches/${safeId}/proposal`,
          { method: "GET" },
          options,
        );
        return normalizeProposalRecord(body, safeId);
      } catch (err) {
        if (
          err instanceof MarrowApiError &&
          (err.status === 404 || err.code === "NOT_FOUND")
        ) {
          return null;
        }
        throw err;
      }
    },

    async submitProposal(
      branchId: number,
      input: string | SubmitProposalInput = {},
    ): Promise<ProposalRecord> {
      const safeId = assertSafeBranchId(branchId);
      const spec: SubmitProposalInput =
        typeof input === "string" ? { rationale: input } : input;
      const safeTarget = assertSafeBranchId(spec.target_branch_id ?? 0);
      const payload: Record<string, unknown> = {
        target_branch_id: safeTarget,
      };
      if (spec.rationale !== undefined && spec.rationale.trim().length > 0) {
        payload.rationale = spec.rationale.trim();
      }
      const body = await requestJson(
        `/v1/branches/${safeId}/proposal`,
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
      );
      return normalizeProposalRecord(body, safeId);
    },

    async listProposalChecks(
      proposalId: string,
    ): Promise<ExternalCheckRecord[]> {
      const trimmed = proposalId.trim();
      if (trimmed.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message: "External check query requires a Proposal ID.",
          fix_hint: "Supply a valid proposal_id.",
        });
      }
      const body = await requestJson(
        `/v1/proposals/${encodeURIComponent(trimmed)}/checks`,
        { method: "GET" },
        options,
      );
      const sanitized = sanitizeSecretPayload(body);
      const currentSnapshotId = isRecord(sanitized)
        ? readString(
            sanitized.current_snapshot_id ?? sanitized.CurrentSnapshotID,
            "",
          ).trim()
        : "";
      const rawItems = Array.isArray(sanitized)
        ? sanitized
        : isRecord(sanitized) &&
            Array.isArray(
              sanitized.items ?? sanitized.Items ?? sanitized.checks,
            )
          ? ((sanitized.items ??
              sanitized.Items ??
              sanitized.checks) as unknown[])
          : [];

      const out: ExternalCheckRecord[] = [];
      for (const entry of rawItems) {
        const check = normalizeExternalCheckRecord(
          entry,
          currentSnapshotId.length > 0 ? currentSnapshotId : undefined,
        );
        if (check !== null) {
          out.push(check);
        }
      }
      return out;
    },

    async listBranchProvenance(
      branchId: number,
      limit = 25,
    ): Promise<ProvenanceRecord[]> {
      const safeId = assertSafeBranchId(branchId);
      const clampedLimit = Math.min(50, Math.max(1, Math.trunc(limit)));
      const body = await requestJson(
        `/v1/branches/${safeId}/provenance?limit=${clampedLimit}`,
        { method: "GET" },
        options,
      );
      const sanitized = sanitizeSecretPayload(body);
      const rawItems = Array.isArray(sanitized)
        ? sanitized
        : isRecord(sanitized) &&
            Array.isArray(
              sanitized.items ?? sanitized.Items ?? sanitized.provenance,
            )
          ? ((sanitized.items ??
              sanitized.Items ??
              sanitized.provenance) as unknown[])
          : [];
      const out: ProvenanceRecord[] = [];
      for (const entry of rawItems) {
        const rec = normalizeProvenanceRecord(entry, safeId);
        if (rec !== null) {
          out.push(rec);
        }
      }
      return out;
    },

    async revertProvenance(
      provenanceId: string,
      input: RevertProvenanceInput = {},
    ): Promise<RevertResponse> {
      const trimmed = provenanceId.trim();
      if (trimmed.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message: "Revert requires a Provenance ID.",
          fix_hint: "Select a committed Provenance Record.",
        });
      }
      const stagingId = assertSafeBranchId(input.staging_branch_id ?? 0);
      const payload: Record<string, unknown> = {
        staging_branch_id: stagingId,
        force: Boolean(input.force),
      };
      if (input.rationale !== undefined && input.rationale.trim().length > 0) {
        payload.rationale = input.rationale.trim();
      }
      const body = await requestJson(
        `/v1/provenance/${encodeURIComponent(trimmed)}/revert`,
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
      );
      return normalizeRevertResponse(body);
    },

    async queryNeighborhood(
      branchId: number,
      params: NeighborhoodQueryParams,
    ): Promise<NeighborhoodPage> {
      const safeId = assertSafeBranchId(branchId);
      const trimmedKind = params.kind.trim();
      const trimmedEntityId = params.entityId.trim();
      if (trimmedEntityId.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message: "Neighborhood query requires a root Entity ID.",
          fix_hint: "Select a valid Entity to inspect relations.",
        });
      }

      const clampedHops = Math.min(
        2,
        Math.max(1, Math.trunc(params.maxHops ?? 2)),
      );
      const clampedEntities = Math.min(
        50,
        Math.max(1, Math.trunc(params.maxEntities ?? 50)),
      );
      const clampedRelations = Math.min(
        100,
        Math.max(1, Math.trunc(params.maxRelations ?? 100)),
      );

      const query = new URLSearchParams();
      query.set("seed_ids", trimmedEntityId);
      query.set("max_hops", String(clampedHops));
      query.set("max_entities", String(clampedEntities));
      query.set("max_relations", String(clampedRelations));
      if (params.plane !== undefined && params.plane.trim().length > 0) {
        query.set("plane", params.plane.trim());
      }
      if (params.snapshotSeq !== undefined) {
        query.set(
          "snapshot_seq",
          String(readSafeNonNegativeInt(params.snapshotSeq, 0)),
        );
      }

      const body = await requestJson(
        `/v1/branches/${safeId}/neighborhood?${query.toString()}`,
        { method: "GET" },
        options,
      );
      return normalizeNeighborhoodPage(
        body,
        safeId,
        trimmedKind,
        trimmedEntityId,
      );
    },

    async allocatePool(input: PoolAllocateInput): Promise<PoolLeaseRecord> {
      const safeBranch = assertSafeBranchId(input.branch_id);
      const safeBinding = readSafeNonNegativeInt(input.binding_id, 0);
      const payload: Record<string, unknown> = {
        branch_id: safeBranch,
        binding_id: safeBinding,
      };
      if (input.scope_key !== undefined && input.scope_key.length > 0) {
        payload.scope_key = input.scope_key;
      }
      if (input.prefix_len !== undefined) {
        payload.prefix_len = input.prefix_len;
      }
      if (input.range_size !== undefined) {
        payload.range_size = input.range_size;
      }
      if (input.namespace_id !== undefined && input.namespace_id.length > 0) {
        payload.namespace_id = input.namespace_id;
      }
      if (input.supernet_cidr !== undefined && input.supernet_cidr.length > 0) {
        payload.supernet_cidr = input.supernet_cidr;
      }
      if (input.range_kind !== undefined && input.range_kind.length > 0) {
        payload.range_kind = input.range_kind;
      }
      if (input.pool_min !== undefined) {
        payload.pool_min = input.pool_min;
      }
      if (input.pool_max !== undefined) {
        payload.pool_max = input.pool_max;
      }
      if (input.span_size !== undefined) {
        payload.span_size = input.span_size;
      }

      const body = await requestJson(
        "/v1/pools/allocate",
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
      );
      return normalizePoolLeaseRecord(body, safeBranch, safeBinding);
    },

    async cutoverOwnership(
      input: OwnershipCutoverInput,
    ): Promise<OwnershipCutoverResponse> {
      const trimmedKind = input.kind_id.trim();
      const trimmedFrom = input.from_principal.trim();
      if (trimmedKind.length === 0 || trimmedFrom.length === 0) {
        throw new MarrowApiError(400, {
          code: "INVALID_REQUEST",
          message:
            "Ownership cutover requires non-empty kind_id and from_principal.",
          fix_hint: "Supply non-empty kind_id and from_principal.",
        });
      }

      const mode: "transfer" | "release" =
        input.mode === "release" ? "release" : "transfer";
      const plane: "intended" | "observed" =
        input.plane === "observed" ? "observed" : "intended";

      const payload: Record<string, unknown> = {
        kind_id: trimmedKind,
        from_principal: trimmedFrom,
        mode,
        plane,
      };

      if (mode === "transfer") {
        payload.to_principal =
          input.to_principal !== undefined &&
          input.to_principal.trim().length > 0
            ? input.to_principal.trim()
            : MARROW_LOCAL_OWNER;
      } else if (
        input.to_principal !== undefined &&
        input.to_principal.trim().length > 0
      ) {
        payload.to_principal = input.to_principal.trim();
      }

      if (
        input.namespace_id !== undefined &&
        input.namespace_id.trim().length > 0
      ) {
        payload.namespace_id = input.namespace_id.trim();
      }

      if (input.entity_ids !== undefined && input.entity_ids.length > 0) {
        const cleanEntityIds = input.entity_ids
          .map((id) => id.trim())
          .filter((id) => id.length > 0);
        if (cleanEntityIds.length > 0) {
          payload.entity_ids = cleanEntityIds;
        }
      }

      if (
        input.equals_filters !== undefined &&
        Object.keys(input.equals_filters).length > 0
      ) {
        const cleanFilters: Record<string, string | number | boolean> = {};
        for (const [rawKey, val] of Object.entries(input.equals_filters)) {
          const cleanKey = rawKey.trim();
          if (
            cleanKey.length > 0 &&
            (typeof val === "string" ||
              typeof val === "number" ||
              typeof val === "boolean")
          ) {
            cleanFilters[cleanKey] = val;
          }
        }
        if (Object.keys(cleanFilters).length > 0) {
          payload.equals_filters = cleanFilters;
        }
      }

      if (input.fields !== undefined && input.fields.length > 0) {
        const cleanFields: string[] = [];
        for (const rawField of input.fields) {
          const trimmedField = rawField.trim();
          if (
            trimmedField.length > 0 &&
            !cleanFields.includes(trimmedField)
          ) {
            cleanFields.push(trimmedField);
          }
        }
        if (cleanFields.length > 0) {
          payload.fields = cleanFields;
        }
      }

      if (
        input.idempotency_key !== undefined &&
        input.idempotency_key.trim().length > 0
      ) {
        payload.idempotency_key = input.idempotency_key.trim();
      }

      if (
        input.rationale !== undefined &&
        input.rationale.trim().length > 0
      ) {
        payload.rationale = input.rationale.trim();
      }

      const body = await requestJson(
        "/v1/ownership/cutover",
        {
          method: "POST",
          body: JSON.stringify(payload),
        },
        options,
      );
      return normalizeOwnershipCutoverResponse(body, input);
    },

    async publishActiveUiContext(
      payload: ActiveUiContextPayload,
      reqOptions?: { signal?: AbortSignal },
    ): Promise<void> {
      if (!hasActiveSession()) {
        return;
      }
      const safeBranchId = assertSafeBranchId(payload.branch_id);
      const sanitized = sanitizeSecretPayload(payload);
      const wireBody: Record<string, unknown> = {
        branch_id: safeBranchId,
        branch_name: sanitized.branch_name,
        snapshot_id: sanitized.snapshot_id,
        route: sanitized.route,
      };
      if (
        sanitized.selected_kind_id !== undefined &&
        sanitized.selected_kind_id.length > 0
      ) {
        wireBody.selected_kind_id = sanitized.selected_kind_id;
      }
      if (
        sanitized.selected_entity_ids !== undefined &&
        sanitized.selected_entity_ids.length > 0
      ) {
        wireBody.selected_entity_ids = [...sanitized.selected_entity_ids];
      }
      if (
        sanitized.compare_branch_ref !== undefined &&
        sanitized.compare_branch_ref.length > 0
      ) {
        wireBody.compare_branch_ref = sanitized.compare_branch_ref;
      }
      if (
        sanitized.filter_expr !== undefined &&
        sanitized.filter_expr.length > 0
      ) {
        wireBody.filter_expr = sanitized.filter_expr;
      }
      if (
        sanitized.plugin_model_context !== undefined &&
        Object.keys(sanitized.plugin_model_context).length > 0
      ) {
        wireBody.plugin_model_context = sanitized.plugin_model_context;
      }

      await requestJson(
        "/v1/ui/context",
        {
          method: "PUT",
          body: JSON.stringify(wireBody),
          ...(reqOptions?.signal !== undefined
            ? { signal: reqOptions.signal }
            : {}),
        },
        options,
      );
    },

    async streamOutboxEvents(reqOptions: {
      cursor?: string;
      signal: AbortSignal;
      onEvent: (ev: OutboxStreamEvent) => void;
    }): Promise<void> {
      const token = inMemoryBearerToken;
      if (!hasActiveSession() || reqOptions.signal.aborted) {
        return;
      }

      const fetchFn = options.fetchImpl ?? globalThis.fetch;
      const baseUrl = (options.baseUrl ?? "").replace(/\/+$/, "");
      const cursorSuffix =
        reqOptions.cursor !== undefined && reqOptions.cursor.length > 0
          ? `&cursor=${encodeURIComponent(reqOptions.cursor)}`
          : "";
      const url = `${baseUrl}/v1/outbox?stream=true${cursorSuffix}`;

      const sseHeaders: Record<string, string> = {
        Accept: "text/event-stream",
      };
      if (token !== null && token.length > 0) {
        sseHeaders.Authorization = `Bearer ${token}`;
      }

      let response: Response;
      try {
        response = await fetchFn(url, {
          method: "GET",
          headers: sseHeaders,
          credentials: "same-origin",
          signal: reqOptions.signal,
        });
      } catch (err) {
        if (reqOptions.signal.aborted || isAbortError(err)) {
          return;
        }
        throw new MarrowApiError(0, {
          code: "NETWORK_UNAVAILABLE",
          message: "The host shell could not reach the Marrow API server.",
          fix_hint: "Check network connectivity and server status.",
          retryable: true,
        });
      }

      const contentType =
        response.headers.get("content-type")?.toLowerCase() ?? "";
      if (
        !response.ok ||
        !contentType.includes("text/event-stream") ||
        response.body === null
      ) {
        return;
      }

      const reader = response.body.getReader();
      const onAbort = () => {
        void reader.cancel().catch(() => undefined);
      };
      if (reqOptions.signal.aborted) {
        onAbort();
        return;
      }
      reqOptions.signal.addEventListener("abort", onAbort, { once: true });

      const decoder = new TextDecoder("utf-8");
      let lineBuffer = "";
      let currentId: string | undefined;
      let currentEvent = "";
      let dataLines: string[] = [];

      const dispatchFrame = (): void => {
        if (dataLines.length > 0) {
          const rawJson = dataLines.join("\n");
          try {
            const parsed = sanitizeSecretPayload(
              JSON.parse(rawJson) as unknown,
            );
            if (isRecord(parsed)) {
              const frame: OutboxStreamEvent = {
                ...(currentId !== undefined ? { id: currentId } : {}),
                event: currentEvent.length > 0 ? currentEvent : "message",
                data: parsed,
              };
              reqOptions.onEvent(frame);
            }
          } catch {
            // Ignore malformed JSON frames on the event stream.
          }
        }
        currentId = undefined;
        currentEvent = "";
        dataLines = [];
      };

      const consumeLines = (flushTrailing: boolean): void => {
        lineBuffer = lineBuffer.replace(/\r\n/g, "\n");
        if (flushTrailing) {
          lineBuffer = lineBuffer.replace(/\r/g, "\n");
        }
        let newlineIdx = lineBuffer.indexOf("\n");
        while (newlineIdx >= 0) {
          const rawLine = lineBuffer.slice(0, newlineIdx);
          lineBuffer = lineBuffer.slice(newlineIdx + 1);
          const line = rawLine.endsWith("\r")
            ? rawLine.slice(0, -1)
            : rawLine;

          if (line.length === 0) {
            dispatchFrame();
          } else if (!line.startsWith(":")) {
            const colonIdx = line.indexOf(":");
            const field = colonIdx >= 0 ? line.slice(0, colonIdx) : line;
            let value = colonIdx >= 0 ? line.slice(colonIdx + 1) : "";
            if (value.startsWith(" ")) {
              value = value.slice(1);
            }
            if (field === "id" && !value.includes("\u0000")) {
              currentId = value;
            } else if (field === "event") {
              currentEvent = value;
            } else if (field === "data") {
              dataLines.push(value);
            }
          }

          newlineIdx = lineBuffer.indexOf("\n");
        }
      };

      try {
        while (!reqOptions.signal.aborted) {
          const { done, value } = await reader.read();
          if (reqOptions.signal.aborted) {
            break;
          }
          if (done) {
            lineBuffer += decoder.decode();
            consumeLines(true);
            break;
          }
          if (value !== undefined) {
            lineBuffer += decoder.decode(value, { stream: true });
            consumeLines(false);
          }
        }
      } catch (err) {
        if (!reqOptions.signal.aborted && !isAbortError(err)) {
          throw err;
        }
      } finally {
        reqOptions.signal.removeEventListener("abort", onAbort);
        try {
          reader.releaseLock();
        } catch {
          // Ignore lock release errors after stream cancellation.
        }
      }
    },
  };
}

const defaultClient = createApiClient();

export const getAuthMethods = defaultClient.getAuthMethods;
export const loginWithAdapter = defaultClient.loginWithAdapter;
export const beginPasskeyAuth = defaultClient.beginPasskeyAuth;
export const finishPasskeyAuth = defaultClient.finishPasskeyAuth;
export const logoutSession = defaultClient.logoutSession;
export const getEffectiveAcl = defaultClient.getEffectiveAcl;
export const revokePrincipal = defaultClient.revokePrincipal;
export const listNamespaces = defaultClient.listNamespaces;
export const createNamespace = defaultClient.createNamespace;
export const updateNamespace = defaultClient.updateNamespace;
export const importBranchData = defaultClient.importBranchData;
export const exportBranchData = defaultClient.exportBranchData;
export const getUserPreferences = defaultClient.getUserPreferences;
export const saveUserPreferences = defaultClient.saveUserPreferences;
export const exportUserPreferences = defaultClient.exportUserPreferences;
export const listSchemaUpgrades = defaultClient.listSchemaUpgrades;
export const getSchemaUpgrade = defaultClient.getSchemaUpgrade;
export const fetchBootstrap = defaultClient.fetchBootstrap;
export const listBranches = defaultClient.listBranches;
export const getBranch = defaultClient.getBranch;
export const createBranch = defaultClient.createBranch;
export const abortBranch = defaultClient.abortBranch;
export const listKinds = defaultClient.listKinds;
export const listEntities = defaultClient.listEntities;
export const getEntity = defaultClient.getEntity;
export const commitMutations = defaultClient.commitMutations;
export const expandBlueprint = defaultClient.expandBlueprint;
export const listDrift = defaultClient.listDrift;
export const adoptDrift = defaultClient.adoptDrift;
export const getBranchDiff = defaultClient.getBranchDiff;
export const validateMerge = defaultClient.validateMerge;
export const mergeBranch = defaultClient.mergeBranch;
export const rebaseBranch = defaultClient.rebaseBranch;
export const getBranchProposal = defaultClient.getBranchProposal;
export const submitProposal = defaultClient.submitProposal;
export const listProposalChecks = defaultClient.listProposalChecks;
export const listBranchProvenance = defaultClient.listBranchProvenance;
export const revertProvenance = defaultClient.revertProvenance;
export const queryNeighborhood = defaultClient.queryNeighborhood;
export const allocatePool = defaultClient.allocatePool;
export const cutoverOwnership = defaultClient.cutoverOwnership;
export const publishActiveUiContext = defaultClient.publishActiveUiContext;
export const streamOutboxEvents = defaultClient.streamOutboxEvents;
