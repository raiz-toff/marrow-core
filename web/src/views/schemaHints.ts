import type {
  DefaultSortHint,
  EntityRecord,
  FieldDescriptor,
  FieldSectionHint,
  KindDescriptor,
  KindViewOverride,
  SchemaKindRecord,
  UIHintsDescriptor,
} from "../api/types";

export const MAX_LIST_COLUMNS = 8;
export const MAX_UNIT_SUFFIX_CHARS = 8;
export const MAX_SECRET_REF_BYTES = 512;

export const SECRET_REF_URI_RE =
  /^(vault|env|sops|k8s-secret):\/\/[A-Za-z0-9._:/@=-]+$/;

const MONOSPACE_FIELD_TYPES = new Set([
  "int",
  "int4",
  "int8",
  "integer",
  "float",
  "float4",
  "float8",
  "number",
  "cidr",
  "ip",
  "inet",
  "mac",
  "macaddr",
  "int4range",
  "int8range",
  "numrange",
  "entity_ref",
  "uuid",
  "timestamp",
  "timestamptz",
]);

const STATUS_CANDIDATE_NAMES = [
  "status",
  "state",
  "oper_status",
  "admin_status",
] as const;

function collectKnownFieldNames(
  kind: KindDescriptor | null,
  fallbackKind?: SchemaKindRecord | null,
  sampleEntity?: EntityRecord | null,
): string[] {
  const names: string[] = [];
  const seen = new Set<string>();
  const push = (raw: string): void => {
    const trimmed = raw.trim();
    if (trimmed.length > 0 && !seen.has(trimmed)) {
      seen.add(trimmed);
      names.push(trimmed);
    }
  };

  if (kind && kind.fields.length > 0) {
    for (const field of kind.fields) {
      push(field.name);
    }
    return names;
  }

  if (fallbackKind) {
    for (const col of fallbackKind.spec_columns) {
      push(col);
    }
    for (const col of fallbackKind.obs_columns) {
      push(col);
    }
  }

  if (sampleEntity?.intended) {
    for (const key of Object.keys(sampleEntity.intended)) {
      push(key);
    }
  }
  if (sampleEntity?.observed) {
    for (const key of Object.keys(sampleEntity.observed)) {
      push(key);
    }
  }

  return names;
}

export function resolveDisplayField(
  kind: KindDescriptor | null,
  fallbackKind?: SchemaKindRecord | null,
  sampleEntity?: EntityRecord | null,
): string {
  const known = collectKnownFieldNames(kind, fallbackKind, sampleEntity);
  const knownSet = new Set(known);
  const secretSet = new Set(
    (kind?.fields ?? [])
      .filter((f) => f.type === "secret_ref")
      .map((f) => f.name),
  );

  const configured = kind?.ui_hints?.display_field?.trim();
  if (
    configured &&
    configured.length > 0 &&
    !secretSet.has(configured) &&
    (configured === "entity_id" || known.length === 0 || knownSet.has(configured))
  ) {
    return configured;
  }

  if (knownSet.has("slug") && !secretSet.has("slug")) {
    return "slug";
  }
  if (knownSet.has("name") && !secretSet.has("name")) {
    return "name";
  }
  return "entity_id";
}

function findStatusFieldName(kind: KindDescriptor | null): string | null {
  if (!kind || kind.fields.length === 0) {
    return null;
  }
  const statusKeys = Object.keys(kind.ui_hints?.status_mapping ?? {});
  if (statusKeys.length > 0) {
    const statusKeySet = new Set(statusKeys);
    for (const field of kind.fields) {
      if (
        field.values &&
        field.values.some((val) => statusKeySet.has(val))
      ) {
        return field.name;
      }
    }
  }

  for (const candidate of STATUS_CANDIDATE_NAMES) {
    const found = kind.fields.find(
      (field) => field.name === candidate && field.type !== "secret_ref",
    );
    if (found) {
      return found.name;
    }
  }
  return null;
}

export function resolveListColumns(
  kind: KindDescriptor | null,
  viewOverride?: KindViewOverride,
  fallbackKind?: SchemaKindRecord | null,
): string[] {
  const known = collectKnownFieldNames(kind, fallbackKind);
  const knownSet = new Set(known);

  const sanitizeColumnList = (rawCols: ReadonlyArray<string>): string[] => {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const rawCol of rawCols) {
      const col = rawCol.trim();
      if (col.length === 0 || seen.has(col)) {
        continue;
      }
      if (known.length > 0 && col !== "entity_id" && !knownSet.has(col)) {
        continue;
      }
      seen.add(col);
      out.push(col);
      if (out.length >= MAX_LIST_COLUMNS) {
        break;
      }
    }
    return out;
  };

  if (viewOverride?.list_columns && viewOverride.list_columns.length > 0) {
    const overridden = sanitizeColumnList(viewOverride.list_columns);
    if (overridden.length > 0) {
      return overridden;
    }
  }

  if (kind?.ui_hints?.list_columns && kind.ui_hints.list_columns.length > 0) {
    const hinted = sanitizeColumnList(kind.ui_hints.list_columns);
    if (hinted.length > 0) {
      return hinted;
    }
  }

  const fallbackCols: string[] = [];
  const seen = new Set<string>();
  const pushUnique = (col: string | null | undefined): void => {
    if (!col) {
      return;
    }
    const trimmed = col.trim();
    if (
      trimmed.length > 0 &&
      !seen.has(trimmed) &&
      fallbackCols.length < MAX_LIST_COLUMNS
    ) {
      seen.add(trimmed);
      fallbackCols.push(trimmed);
    }
  };

  pushUnique(resolveDisplayField(kind, fallbackKind));
  pushUnique(findStatusFieldName(kind));

  if (kind && kind.fields.length > 0) {
    let requiredAdded = 0;
    for (const field of kind.fields) {
      if (field.required) {
        const before = fallbackCols.length;
        pushUnique(field.name);
        if (fallbackCols.length > before) {
          requiredAdded += 1;
        }
        if (requiredAdded >= 4 || fallbackCols.length >= MAX_LIST_COLUMNS) {
          break;
        }
      }
    }
    if (fallbackCols.length === 1 && fallbackCols[0] === "entity_id") {
      let extraAdded = 0;
      for (const field of kind.fields) {
        pushUnique(field.name);
        extraAdded += 1;
        if (extraAdded >= 4 || fallbackCols.length >= MAX_LIST_COLUMNS) {
          break;
        }
      }
    }
  } else if (known.length > 0) {
    let extraAdded = 0;
    for (const col of known) {
      if (col === "branch_id" || col === "snapshot_seq") {
        continue;
      }
      pushUnique(col);
      extraAdded += 1;
      if (extraAdded >= 4 || fallbackCols.length >= MAX_LIST_COLUMNS) {
        break;
      }
    }
  }

  return fallbackCols.slice(0, MAX_LIST_COLUMNS);
}

export function resolveFieldSections(
  kind: KindDescriptor | null,
  viewOverride?: KindViewOverride,
  sampleEntity?: EntityRecord | null,
): FieldSectionHint[] {
  let baseSections: FieldSectionHint[];

  if (
    kind?.ui_hints?.field_sections &&
    kind.ui_hints.field_sections.length > 0
  ) {
    const knownSet =
      kind.fields.length > 0
        ? new Set(kind.fields.map((f) => f.name))
        : null;
    baseSections = kind.ui_hints.field_sections
      .map((sec) => ({
        label: sec.label.trim() || "Section",
        fields: sec.fields.filter(
          (f) => f.trim().length > 0 && (!knownSet || knownSet.has(f)),
        ),
      }))
      .filter((sec) => sec.fields.length > 0);
  } else if (kind && kind.fields.length > 0) {
    const intendedFields = kind.fields
      .filter((f) => f.plane === "intended" || f.plane === "paired")
      .map((f) => f.name);
    const observedFields = kind.fields
      .filter((f) => f.plane === "observed" || f.plane === "paired")
      .map((f) => f.name);
    baseSections = [
      { label: "Intended", fields: intendedFields },
      { label: "Observed", fields: observedFields },
    ];
  } else {
    const intendedFields = Object.keys(sampleEntity?.intended ?? {});
    const observedFields = Object.keys(sampleEntity?.observed ?? {});
    baseSections = [
      { label: "Intended", fields: intendedFields },
      { label: "Observed", fields: observedFields },
    ];
  }

  if (
    viewOverride?.field_sections &&
    viewOverride.field_sections.length > 0
  ) {
    const knownSet =
      kind && kind.fields.length > 0
        ? new Set(kind.fields.map((f) => f.name))
        : null;
    const byLabel = new Map<string, FieldSectionHint>();
    for (const sec of baseSections) {
      byLabel.set(sec.label, sec);
    }
    const ordered: FieldSectionHint[] = [];
    const seen = new Set<string>();
    for (const entry of viewOverride.field_sections) {
      if (typeof entry === "string") {
        const label = entry.trim();
        const matched = byLabel.get(label);
        if (matched && !seen.has(label)) {
          seen.add(label);
          ordered.push(matched);
        }
      } else {
        const label = entry.label.trim() || "Section";
        const fields = entry.fields.filter(
          (f) => f.trim().length > 0 && (!knownSet || knownSet.has(f)),
        );
        if (fields.length > 0 && !seen.has(label)) {
          seen.add(label);
          ordered.push({ label, fields });
        }
      }
    }
    if (ordered.length > 0) {
      return ordered;
    }
  }

  return baseSections;
}

function isKindDescriptor(
  input:
    | KindDescriptor
    | UIHintsDescriptor["status_mapping"]
    | Readonly<Record<string, string>>
    | null
    | undefined,
): input is KindDescriptor {
  return (
    typeof input === "object" &&
    input !== null &&
    "kind_id" in input &&
    "fields" in input &&
    Array.isArray((input as KindDescriptor).fields)
  );
}

export function resolveStatusDot(
  kindOrMapping:
    | KindDescriptor
    | UIHintsDescriptor["status_mapping"]
    | null
    | undefined,
  value: unknown,
): "ok" | "drift" | "error" | "muted" {
  if (
    typeof value !== "string" &&
    typeof value !== "number" &&
    typeof value !== "boolean"
  ) {
    return "muted";
  }
  const mapping = isKindDescriptor(kindOrMapping)
    ? kindOrMapping.ui_hints?.status_mapping
    : kindOrMapping;
  if (!mapping) {
    return "muted";
  }
  const mapped = mapping[String(value)];
  switch (mapped) {
    case "ok":
      return "ok";
    case "warn":
      return "drift";
    case "error":
      return "error";
    default:
      return "muted";
  }
}

export function formatWithUnitSuffix(
  kindOrUnits:
    | KindDescriptor
    | Readonly<Record<string, string>>
    | null
    | undefined,
  fieldName: string,
  value: unknown,
): string {
  if (value === null || value === undefined) {
    return "—";
  }
  let bare: string;
  if (typeof value === "string") {
    bare = value;
  } else if (typeof value === "number" || typeof value === "boolean") {
    bare = String(value);
  } else {
    bare = JSON.stringify(value);
  }

  const units = isKindDescriptor(kindOrUnits)
    ? kindOrUnits.ui_hints?.unit_suffix
    : kindOrUnits;
  const rawSuffix = units?.[fieldName];
  if (typeof rawSuffix === "string" && rawSuffix.trim().length > 0) {
    const capped = rawSuffix.trim().slice(0, MAX_UNIT_SUFFIX_CHARS);
    return `${bare} ${capped}`;
  }
  return bare;
}

export function resolveDefaultSort(
  kind: KindDescriptor | null,
  viewOverride?: KindViewOverride,
): DefaultSortHint {
  if (
    viewOverride?.default_sort &&
    viewOverride.default_sort.field.trim().length > 0
  ) {
    return viewOverride.default_sort;
  }
  if (
    kind?.ui_hints?.default_sort &&
    kind.ui_hints.default_sort.field.trim().length > 0
  ) {
    return kind.ui_hints.default_sort;
  }
  return { field: "entity_id", dir: "asc" };
}

export function isValidSecretRefUri(value: string): boolean {
  if (typeof value !== "string" || value.length === 0) {
    return false;
  }
  const byteLength = new TextEncoder().encode(value).byteLength;
  if (byteLength > MAX_SECRET_REF_BYTES) {
    return false;
  }
  return SECRET_REF_URI_RE.test(value);
}

export function generateUuidV7(nowMs: number = Date.now()): string {
  const bytes = new Uint8Array(16);
  globalThis.crypto.getRandomValues(bytes);

  const ts = BigInt(Math.max(0, Math.trunc(nowMs)));
  bytes[0] = Number((ts >> 40n) & 0xffn);
  bytes[1] = Number((ts >> 32n) & 0xffn);
  bytes[2] = Number((ts >> 24n) & 0xffn);
  bytes[3] = Number((ts >> 16n) & 0xffn);
  bytes[4] = Number((ts >> 8n) & 0xffn);
  bytes[5] = Number(ts & 0xffn);

  bytes[6] = ((bytes[6] ?? 0) & 0x0f) | 0x70;
  bytes[8] = ((bytes[8] ?? 0) & 0x3f) | 0x80;

  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join(
    "",
  );
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20, 32)}`;
}

export function isMonospaceFieldType(
  fieldType: string | undefined,
  fieldName: string,
): boolean {
  if (
    fieldName === "entity_id" ||
    fieldName === "snapshot_id" ||
    fieldName.endsWith("_id")
  ) {
    return true;
  }
  if (!fieldType) {
    return false;
  }
  return MONOSPACE_FIELD_TYPES.has(fieldType.toLowerCase());
}

export function isSecretRefField(
  field: FieldDescriptor | undefined,
  rawValue?: unknown,
): boolean {
  if (field?.type === "secret_ref") {
    return true;
  }
  if (typeof rawValue === "string") {
    return /^(vault|env|sops|k8s-secret):\/\//i.test(rawValue.trim());
  }
  return false;
}

export function arePlaneValuesEqual(left: unknown, right: unknown): boolean {
  if (Object.is(left, right)) {
    return true;
  }
  if (left === null || right === null || left === undefined || right === undefined) {
    return left === right;
  }
  if (typeof left !== typeof right) {
    return false;
  }
  if (Array.isArray(left) && Array.isArray(right)) {
    if (left.length !== right.length) {
      return false;
    }
    return left.every((item, idx) => arePlaneValuesEqual(item, right[idx]));
  }
  if (typeof left === "object" && typeof right === "object") {
    const leftRec = left as Record<string, unknown>;
    const rightRec = right as Record<string, unknown>;
    const leftKeys = Object.keys(leftRec);
    const rightKeys = Object.keys(rightRec);
    if (leftKeys.length !== rightKeys.length) {
      return false;
    }
    return leftKeys.every(
      (k) =>
        Object.prototype.hasOwnProperty.call(rightRec, k) &&
        arePlaneValuesEqual(leftRec[k], rightRec[k]),
    );
  }
  return false;
}
