import React from "react";
import { IconPlus, IconSearch, IconX } from "@tabler/icons-react";
import {
  Button,
  HairlineTable,
  Input,
  SecretPill,
  StatusDot,
} from "@marrow/ui-primitives";
import type { HairlineColumn } from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import { Button as UiButton } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input as UiInput } from "@/components/ui/input";
import { listEntities } from "../api/client";
import {
  formatEmptyEntityListMessage,
  formatTruncatedListMessage,
} from "../api/errors";
import {
  MARROW_LOCAL_OWNER,
  type BlueprintDescriptor,
  type BootstrapPlugin,
  type BranchRecord,
  type DriftRecord,
  type EntityListPage,
  type EntityRecord,
  type FieldDescriptor,
  type KindDescriptor,
  type KindViewOverride,
  type SchemaKindRecord,
} from "../api/types";
import { NsotKindIcon } from "../components/nsot/NsotBadges";
import {
  DeclarativeWorkerHost,
  resolveTierASlotMounts,
  type ActiveBranchContextWire,
  type PendingMutationProposal,
  type TargetEntityWire,
  type TokenSyncService,
} from "../extensions";
import {
  describeNsotKind,
  formatShortId,
  humanizeFieldLabel,
  isUuidLike,
} from "../lib/nsotCatalog";
import { useEntityDirectory } from "../lib/useEntityDirectory";
import {
  arePlaneValuesEqual,
  formatWithUnitSuffix,
  isMonospaceFieldType,
  isSecretRefField,
  resolveDefaultSort,
  resolveDisplayField,
  resolveListColumns,
  resolveStatusDot,
} from "./schemaHints";

export interface ListViewProps {
  branch: BranchRecord;
  kind: KindDescriptor | null;
  fallbackKind: SchemaKindRecord | null;
  allKinds?: ReadonlyArray<KindDescriptor>;
  viewOverride?: KindViewOverride;
  driftItems: ReadonlyArray<DriftRecord>;
  selectedRowIndex: number;
  onSelectRowIndex: (index: number) => void;
  onInspectEntity: (entity: EntityRecord) => void;
  onCreateEntity: (kind: KindDescriptor) => void;
  blueprints?: ReadonlyArray<BlueprintDescriptor>;
  onCreateFromBlueprint?: (blueprint: BlueprintDescriptor) => void;
  onCutoverKindOwnership?: (
    kind: KindDescriptor,
    activeFilter?: Record<string, string | number | boolean>,
    detectedOwner?: string,
  ) => void;
  onError: (err: unknown) => void;
  refreshTick: number;
  plugins?: ReadonlyArray<BootstrapPlugin>;
  contextEpoch?: number;
  tokenSync?: TokenSyncService;
  principalCanWrite?: boolean;
  onProposeMutation?: (proposal: PendingMutationProposal) => void;
  onExtensionNavigate?: (target: {
    route: "entity" | "branch" | "drift";
    id: string;
    kindId?: string;
  }) => void;
}

const PAGE_LIMIT_OPTIONS = [25, 50, 100, 200] as const;
const DEFAULT_PAGE_LIMIT = 50;
const MAX_PAGE_LIMIT = 200;

function coerceFilterScalar(
  raw: string,
  field: FieldDescriptor | undefined,
): string | number | boolean {
  const trimmed = raw.trim();
  const fieldType = field?.type.toLowerCase();
  if (fieldType === "bool" || fieldType === "boolean") {
    if (trimmed.toLowerCase() === "true") {
      return true;
    }
    if (trimmed.toLowerCase() === "false") {
      return false;
    }
  }
  if (
    (fieldType === "int" ||
      fieldType === "int4" ||
      fieldType === "int8" ||
      fieldType === "int32" ||
      fieldType === "int64" ||
      fieldType === "integer") &&
    /^-?\d+$/.test(trimmed)
  ) {
    const parsed = Number(trimmed);
    if (Number.isSafeInteger(parsed)) {
      return parsed;
    }
  }
  if (
    (fieldType === "float" ||
      fieldType === "float4" ||
      fieldType === "float8" ||
      fieldType === "number") &&
    /^-?\d+(?:\.\d+)?$/.test(trimmed)
  ) {
    const parsed = Number(trimmed);
    if (Number.isFinite(parsed)) {
      return parsed;
    }
  }
  return trimmed;
}

function readEntitySortKey(
  entity: EntityRecord,
  fieldName: string,
): string | number {
  if (fieldName === "entity_id") {
    return entity.entity_id;
  }
  const val = entity.intended?.[fieldName] ?? entity.observed?.[fieldName];
  if (typeof val === "number" && Number.isFinite(val)) {
    return val;
  }
  if (typeof val === "string") {
    return val;
  }
  if (typeof val === "boolean") {
    return val ? 1 : 0;
  }
  return entity.entity_id;
}

function stripSecretPlaneValues(
  planeValues: Record<string, unknown> | null,
  fieldByName: ReadonlyMap<string, FieldDescriptor>,
): Record<string, unknown> | null {
  if (planeValues === null) {
    return null;
  }
  const clean: Record<string, unknown> = {};
  for (const [key, val] of Object.entries(planeValues)) {
    if (!isSecretRefField(fieldByName.get(key), val)) {
      clean[key] = val;
    }
  }
  return clean;
}

function buildActiveBranchWire(
  branch: BranchRecord,
  principalCanWrite: boolean,
): ActiveBranchContextWire {
  const isWritableBranch =
    branch.branch_id !== 0 &&
    (branch.status === "open" || branch.status === "conflict_requires_rebase");
  return {
    branch_id: branch.branch_id,
    branch_name: branch.name,
    snapshot_id: branch.snapshot_id,
    snapshot_seq: branch.head_snapshot_seq ?? branch.last_snapshot_seq,
    mode:
      principalCanWrite && isWritableBranch ? "branch_write" : "read_only",
    can_mutate_main: false,
  };
}

function buildRowTargetEntityWire(
  entity: EntityRecord,
  kind: KindDescriptor | null,
  fallbackKind: SchemaKindRecord | null,
): TargetEntityWire {
  const displayField = resolveDisplayField(kind, fallbackKind, entity);
  const rawCandidate =
    displayField === "entity_id"
      ? entity.entity_id
      : (entity.intended?.[displayField] ??
        entity.observed?.[displayField] ??
        entity.entity_id);
  const slug =
    typeof rawCandidate === "string" &&
    rawCandidate.trim().length > 0 &&
    !isSecretRefField(undefined, rawCandidate)
      ? rawCandidate.trim()
      : entity.entity_id;
  const out: TargetEntityWire = {
    entity_id: entity.entity_id,
    slug,
    schema_kind: entity.kind_id,
  };
  if (entity.namespace_id && entity.namespace_id.length > 0) {
    out.namespace_id = entity.namespace_id;
  }
  return out;
}

export function ListView({
  branch,
  kind,
  fallbackKind,
  allKinds,
  viewOverride,
  driftItems,
  selectedRowIndex,
  onSelectRowIndex,
  onInspectEntity,
  onCreateEntity,
  blueprints,
  onCreateFromBlueprint,
  onCutoverKindOwnership,
  onError,
  refreshTick,
  plugins,
  contextEpoch,
  tokenSync,
  principalCanWrite,
  onProposeMutation,
  onExtensionNavigate,
}: ListViewProps): React.JSX.Element {
  const activeKindId = kind?.kind_id ?? fallbackKind?.kind_id ?? "";
  const pageSizeSelectId = React.useId();
  const filterFieldSelectId = React.useId();
  const quickSearchId = React.useId();

  const [pageLimit, setPageLimit] = React.useState<number>(DEFAULT_PAGE_LIMIT);
  const [currentCursor, setCurrentCursor] = React.useState<string | null>(null);
  const [previousCursors, setPreviousCursors] = React.useState<
    ReadonlyArray<string | null>
  >([]);
  const [activeFilters, setActiveFilters] = React.useState<
    Record<string, string | number | boolean>
  >({});
  const [draftFilterField, setDraftFilterField] = React.useState<string>("");
  const [draftFilterValue, setDraftFilterValue] = React.useState<string>("");
  const [quickSearch, setQuickSearch] = React.useState<string>("");
  const [page, setPage] = React.useState<EntityListPage | null>(null);
  const [loading, setLoading] = React.useState<boolean>(false);

  const nsotMeta = React.useMemo(() => {
    if (kind) {
      return describeNsotKind(kind);
    }
    if (fallbackKind) {
      return describeNsotKind(fallbackKind);
    }
    return null;
  }, [kind, fallbackKind]);

  const kindById = React.useMemo(() => {
    const map = new Map<string, KindDescriptor>();
    for (const k of allKinds ?? []) {
      map.set(k.kind_id, k);
    }
    if (kind) {
      map.set(kind.kind_id, kind);
    }
    return map;
  }, [allKinds, kind]);

  const referencedKindIds = React.useMemo(() => {
    if (!allKinds || !kind) {
      return [];
    }
    const refs: string[] = [];
    for (const f of kind.fields) {
      if (f.type === "entity_ref" && f.target_kind) {
        refs.push(f.target_kind);
      }
    }
    return refs;
  }, [allKinds, kind]);

  const entityDirectory = useEntityDirectory(
    branch.branch_id,
    referencedKindIds,
    kindById,
    refreshTick,
  );

  const fieldByName = React.useMemo(() => {
    const map = new Map<string, FieldDescriptor>();
    for (const field of kind?.fields ?? []) {
      map.set(field.name, field);
    }
    return map;
  }, [kind]);

  const filterableFields = React.useMemo(() => {
    let base: string[] = [];
    if (kind && kind.fields.length > 0) {
      base = kind.fields
        .filter((f) => f.type !== "secret_ref")
        .map((f) => f.name);
    } else if (fallbackKind) {
      const merged = new Set<string>([
        ...fallbackKind.spec_columns,
        ...fallbackKind.obs_columns,
      ]);
      merged.delete("branch_id");
      merged.delete("snapshot_seq");
      base = Array.from(merged);
    }
    if (activeKindId.length > 0 && !base.includes("template_origin_ref")) {
      return [...base, "template_origin_ref"];
    }
    return base;
  }, [kind, fallbackKind, activeKindId]);

  const kindBlueprints = React.useMemo(
    () =>
      kind
        ? (blueprints ?? []).filter((bp) => bp.root_kind === kind.kind_id)
        : [],
    [blueprints, kind],
  );
  const primaryBlueprint = kindBlueprints[0];

  React.useEffect(() => {
    setCurrentCursor(null);
    setPreviousCursors([]);
    setActiveFilters({});
    setDraftFilterValue("");
    setQuickSearch("");
  }, [activeKindId, branch.branch_id]);

  React.useEffect(() => {
    if (filterableFields.length === 0) {
      setDraftFilterField("");
      return;
    }
    if (!filterableFields.includes(draftFilterField)) {
      setDraftFilterField(filterableFields[0] ?? "");
    }
  }, [filterableFields, draftFilterField]);

  const filtersKey = React.useMemo(
    () => JSON.stringify(activeFilters),
    [activeFilters],
  );

  React.useEffect(() => {
    if (activeKindId.length === 0) {
      setPage(null);
      return;
    }
    let cancelled = false;
    setLoading(true);
    const boundedLimit = Math.min(Math.max(1, pageLimit), MAX_PAGE_LIMIT);
    const hasEquals = Object.keys(activeFilters).length > 0;

    listEntities(branch.branch_id, {
      kind: activeKindId,
      limit: boundedLimit,
      cursor: currentCursor ?? undefined,
      equals: hasEquals ? activeFilters : undefined,
    })
      .then((res) => {
        if (!cancelled) {
          setPage(res);
          setLoading(false);
        }
      })
      .catch((err: unknown) => {
        if (!cancelled) {
          setLoading(false);
          onError(err);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [
    activeKindId,
    branch.branch_id,
    branch.snapshot_id,
    pageLimit,
    currentCursor,
    filtersKey,
    refreshTick,
    activeFilters,
    onError,
  ]);

  const openDriftMap = React.useMemo(() => {
    const byEntityField = new Map<string, DriftRecord>();
    const driftedEntities = new Set<string>();
    for (const drift of driftItems) {
      if (
        drift.status === "open" &&
        (activeKindId.length === 0 || drift.kind_id === activeKindId)
      ) {
        byEntityField.set(`${drift.entity_id}::${drift.field_name}`, drift);
        driftedEntities.add(drift.entity_id);
      }
    }
    return { byEntityField, driftedEntities };
  }, [driftItems, activeKindId]);

  const resolvedColumns = React.useMemo(
    () => resolveListColumns(kind, viewOverride, fallbackKind),
    [kind, viewOverride, fallbackKind],
  );

  const defaultSort = React.useMemo(
    () => resolveDefaultSort(kind, viewOverride),
    [kind, viewOverride],
  );

  const sortedRows = React.useMemo(() => {
    const items = page?.items ?? [];
    let ordered = items;
    if (!(defaultSort.field === "entity_id" && defaultSort.dir === "asc")) {
      const copy = [...items];
      const dirFactor = defaultSort.dir === "desc" ? -1 : 1;
      copy.sort((a, b) => {
        const ka = readEntitySortKey(a, defaultSort.field);
        const kb = readEntitySortKey(b, defaultSort.field);
        if (typeof ka === "number" && typeof kb === "number") {
          return (ka - kb) * dirFactor;
        }
        return String(ka).localeCompare(String(kb)) * dirFactor;
      });
      ordered = copy;
    }

    const needle = quickSearch.trim().toLowerCase();
    if (needle.length === 0) {
      return ordered;
    }
    return ordered.filter((row) => {
      for (const col of resolvedColumns) {
        const val = row.intended?.[col] ?? row.observed?.[col];
        if (val !== undefined && val !== null && !isSecretRefField(fieldByName.get(col), val)) {
          const text = String(val).toLowerCase();
          if (text.includes(needle)) {
            return true;
          }
          const resolvedRef = entityDirectory.resolveRef(val);
          if (resolvedRef && resolvedRef.label.toLowerCase().includes(needle)) {
            return true;
          }
        }
      }
      return false;
    });
  }, [
    page,
    defaultSort,
    quickSearch,
    resolvedColumns,
    fieldByName,
    entityDirectory,
  ]);

  const rowHasDivergence = React.useCallback(
    (entity: EntityRecord): boolean => {
      if (openDriftMap.driftedEntities.has(entity.entity_id)) {
        return true;
      }
      if (entity.intended === null || entity.observed === null) {
        return false;
      }
      if (kind && kind.fields.length > 0) {
        for (const field of kind.fields) {
          if (field.plane === "paired") {
            if (
              !arePlaneValuesEqual(
                entity.intended[field.name],
                entity.observed[field.name],
              )
            ) {
              return true;
            }
          }
        }
        return false;
      }
      const keys = new Set([
        ...Object.keys(entity.intended),
        ...Object.keys(entity.observed),
      ]);
      for (const key of keys) {
        if (!arePlaneValuesEqual(entity.intended[key], entity.observed[key])) {
          return true;
        }
      }
      return false;
    },
    [openDriftMap, kind],
  );

  const renderSingleValue = React.useCallback(
    (
      colName: string,
      field: FieldDescriptor | undefined,
      rawValue: unknown,
    ): React.ReactNode => {
      if (rawValue === undefined || rawValue === null) {
        return <span className="marrow-mono text-muted-foreground">—</span>;
      }
      if (isSecretRefField(field, rawValue)) {
        return <SecretPill value={String(rawValue)} />;
      }
      if (field?.type === "entity_ref" && typeof rawValue === "string") {
        const resolved = entityDirectory.resolveRef(rawValue);
        if (resolved !== undefined) {
          return (
            <Badge variant="secondary" className="font-medium">
              {resolved.label}
            </Badge>
          );
        }
        if (isUuidLike(rawValue)) {
          return (
            <span className="marrow-mono text-xs text-muted-foreground">
              {formatShortId(rawValue)}
            </span>
          );
        }
      }
      const statusMap = kind?.ui_hints?.status_mapping;
      if (
        statusMap &&
        (typeof rawValue === "string" || typeof rawValue === "number") &&
        Object.prototype.hasOwnProperty.call(statusMap, String(rawValue))
      ) {
        return (
          <StatusDot
            status={resolveStatusDot(kind, rawValue)}
            label={String(rawValue)}
          />
        );
      }
      const formatted = formatWithUnitSuffix(kind, colName, rawValue);
      if (isMonospaceFieldType(field?.type, colName)) {
        return <span className="marrow-mono">{formatted}</span>;
      }
      return <span className="font-medium">{formatted}</span>;
    },
    [kind, entityDirectory],
  );

  const branchWire = React.useMemo(
    () => buildActiveBranchWire(branch, principalCanWrite ?? false),
    [branch, principalCanWrite],
  );

  const winningColumnCellMount = React.useMemo(() => {
    if (!plugins || plugins.length === 0 || activeKindId.length === 0) {
      return null;
    }
    const mounts = resolveTierASlotMounts(
      plugins,
      "table.column_cell",
      activeKindId,
      viewOverride?.default_plugin,
    );
    return mounts[0] ?? null;
  }, [plugins, activeKindId, viewOverride?.default_plugin]);

  const tableColumns = React.useMemo((): ReadonlyArray<
    HairlineColumn<EntityRecord>
  > => {
    const dataCols: HairlineColumn<EntityRecord>[] = resolvedColumns.map(
      (colName) => {
        const field = fieldByName.get(colName);
        return {
          key: colName,
          header:
            colName === "entity_id"
              ? "Object"
              : humanizeFieldLabel(colName, field),
          mono:
            field?.type !== "entity_ref" &&
            isMonospaceFieldType(field?.type, colName),
          render: (row: EntityRecord) => {
            if (colName === "entity_id") {
              return (
                <span className="marrow-mono text-xs text-muted-foreground">
                  {formatShortId(row.entity_id)}
                </span>
              );
            }
            const openDrift = openDriftMap.byEntityField.get(
              `${row.entity_id}::${colName}`,
            );
            const intendedVal = row.intended
              ? row.intended[colName]
              : undefined;
            const observedVal = row.observed
              ? row.observed[colName]
              : undefined;

            const isSecretColumn =
              isSecretRefField(field, intendedVal) ||
              isSecretRefField(field, observedVal) ||
              isSecretRefField(field, openDrift?.intended_value) ||
              isSecretRefField(field, openDrift?.observed_value);

            const isPairedOrUnknown =
              field === undefined || field.plane === "paired";
            const planesDiverge =
              openDrift !== undefined ||
              (isPairedOrUnknown &&
                row.intended !== null &&
                row.observed !== null &&
                !arePlaneValuesEqual(intendedVal, observedVal));

            let hostCell: React.ReactNode;
            if (!planesDiverge) {
              const chosen =
                field?.plane === "observed"
                  ? observedVal
                  : intendedVal !== undefined
                    ? intendedVal
                    : observedVal;
              hostCell = renderSingleValue(colName, field, chosen);
            } else {
              const leftRaw =
                intendedVal !== undefined
                  ? intendedVal
                  : openDrift?.intended_value;
              const rightRaw =
                observedVal !== undefined
                  ? observedVal
                  : openDrift?.observed_value;

              if (
                isSecretColumn ||
                isSecretRefField(field, leftRaw) ||
                isSecretRefField(field, rightRaw)
              ) {
                return (
                  <span className="marrow-drift-inline">
                    {leftRaw !== undefined && leftRaw !== null ? (
                      <SecretPill value={String(leftRaw)} />
                    ) : (
                      <span className="marrow-diff-before">—</span>
                    )}
                    <span aria-hidden="true">{"->"}</span>
                    {rightRaw !== undefined && rightRaw !== null ? (
                      <SecretPill value={String(rightRaw)} />
                    ) : (
                      <span className="marrow-diff-after">—</span>
                    )}
                  </span>
                );
              }

              const leftText = formatWithUnitSuffix(kind, colName, leftRaw);
              const rightText = formatWithUnitSuffix(kind, colName, rightRaw);

              hostCell = (
                <span className="marrow-drift-inline">
                  <span className="marrow-diff-before">{leftText}</span>
                  <span aria-hidden="true">{"->"}</span>
                  <span className="marrow-diff-after">{rightText}</span>
                </span>
              );
            }

            if (isSecretColumn || winningColumnCellMount === null) {
              return hostCell;
            }

            const chosenVal =
              field?.plane === "observed"
                ? (observedVal ?? null)
                : intendedVal !== undefined
                  ? intendedVal
                  : (observedVal ?? null);

            return (
              <DeclarativeWorkerHost
                plugin={winningColumnCellMount.plugin}
                slot={winningColumnCellMount.slot}
                contextEpoch={contextEpoch ?? 0}
                branch={branchWire}
                targetEntity={buildRowTargetEntityWire(row, kind, fallbackKind)}
                renderPayload={{
                  slot_id: "table.column_cell",
                  column: colName,
                  field_name: colName,
                  field_type: field?.type ?? "string",
                  plane: field?.plane ?? "intended",
                  value: chosenVal,
                  intended_value:
                    intendedVal ?? openDrift?.intended_value ?? null,
                  observed_value:
                    observedVal ?? openDrift?.observed_value ?? null,
                  drifted: planesDiverge,
                  intended: stripSecretPlaneValues(row.intended, fieldByName),
                  observed: stripSecretPlaneValues(row.observed, fieldByName),
                }}
                principalCanWrite={principalCanWrite ?? false}
                tokenSync={tokenSync}
                onProposeMutation={onProposeMutation}
                onNavigate={onExtensionNavigate}
                fallback={hostCell}
                compact
              />
            );
          },
        };
      },
    );

    dataCols.push({
      key: "__row_status",
      header: "Compliance",
      render: (row: EntityRecord) => (
        <div className="flex items-center justify-between gap-3">
          {rowHasDivergence(row) ? (
            <StatusDot status="drift" label="Drift" />
          ) : (
            <StatusDot status="ok" label="In sync" />
          )}
          <Button
            variant="ghost"
            compact
            onClick={(event) => {
              event.stopPropagation();
              onInspectEntity(row);
            }}
          >
            Inspect
          </Button>
        </div>
      ),
    });

    return dataCols;
  }, [
    resolvedColumns,
    fieldByName,
    openDriftMap,
    renderSingleValue,
    kind,
    fallbackKind,
    winningColumnCellMount,
    contextEpoch,
    branchWire,
    principalCanWrite,
    tokenSync,
    onProposeMutation,
    onExtensionNavigate,
    rowHasDivergence,
    onInspectEntity,
  ]);

  if (activeKindId.length === 0) {
    return (
      <Card className="p-8 text-center text-sm text-muted-foreground">
        Select an inventory module from the sidebar.
      </Card>
    );
  }

  const effectiveSnapshot = page?.snapshot_id ?? branch.snapshot_id;
  const emptyMessage = formatEmptyEntityListMessage(
    nsotMeta?.plural ?? activeKindId,
    branch.branch_id === 0 ? "Production" : branch.name,
  );
  const truncatedMessage = page?.truncated
    ? formatTruncatedListMessage(
        page.items.length,
        Math.max(page.scanned_rows, page.items.length),
        "scan cap",
      )
    : undefined;

  const activeFilterEntries = Object.entries(activeFilters);
  let detectedExternalOwner: string | undefined;
  for (const item of sortedRows) {
    if (!item.managed_fields) {
      continue;
    }
    for (const owner of Object.values(item.managed_fields)) {
      if (typeof owner === "string") {
        const trimmed = owner.trim();
        if (trimmed.length > 0 && trimmed !== MARROW_LOCAL_OWNER) {
          detectedExternalOwner = trimmed;
          break;
        }
      }
    }
    if (detectedExternalOwner !== undefined) {
      break;
    }
  }

  return (
    <section
      className="space-y-5"
      aria-label={`${nsotMeta?.plural ?? activeKindId} List`}
    >
      {/* Shadcn NSoT Page Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <div className="flex items-center gap-2.5">
            {nsotMeta ? (
              <span className="flex size-8 items-center justify-center rounded-lg border border-border bg-card text-foreground shadow-2xs">
                <NsotKindIcon iconKey={nsotMeta.iconKey} />
              </span>
            ) : null}
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              {nsotMeta?.plural ?? activeKindId}
            </h1>
            <Badge variant="secondary" className="font-mono text-xs">
              {sortedRows.length}
            </Badge>
            {loading ? (
              <span className="text-xs text-muted-foreground" role="status">
                Syncing…
              </span>
            ) : null}
          </div>
          {nsotMeta ? (
            <p className="text-sm text-muted-foreground">{nsotMeta.subtitle}</p>
          ) : null}
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {kind &&
          onCutoverKindOwnership &&
          (detectedExternalOwner !== undefined ||
            activeFilterEntries.length > 0) ? (
            <UiButton
              type="button"
              variant="outline"
              size="sm"
              onClick={() => {
                const hasFilter = activeFilterEntries.length > 0;
                onCutoverKindOwnership(
                  kind,
                  hasFilter ? { ...activeFilters } : undefined,
                  detectedExternalOwner,
                );
              }}
            >
              Cut Over Ownership
            </UiButton>
          ) : null}
          {kind &&
          primaryBlueprint !== undefined &&
          onCreateFromBlueprint ? (
            <UiButton
              type="button"
              variant="outline"
              size="sm"
              onClick={() => onCreateFromBlueprint(primaryBlueprint)}
            >
              Create from Blueprint
            </UiButton>
          ) : null}
          {kind ? (
            <UiButton
              type="button"
              size="sm"
              className="gap-1.5"
              onClick={() => onCreateEntity(kind)}
            >
              <IconPlus stroke={1.8} className="size-3.5" aria-hidden="true" />
              <span>{`Add ${nsotMeta?.singular ?? "Record"}`}</span>
            </UiButton>
          ) : null}
        </div>
      </div>

      {/* Single-Row Shadcn Search & Attribute Filter Bar */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="relative w-full max-w-xs">
          <label htmlFor={quickSearchId} className="marrow-sr-only sr-only">
            Search records
          </label>
          <IconSearch
            stroke={1.6}
            className="pointer-events-none absolute top-1/2 left-2.5 size-4 -translate-y-1/2 text-muted-foreground"
            aria-hidden="true"
          />
          <UiInput
            id={quickSearchId}
            value={quickSearch}
            onChange={(e) => setQuickSearch(e.target.value)}
            placeholder={`Filter ${(nsotMeta?.plural ?? "records").toLowerCase()}…`}
            className="h-8 bg-card pl-8 text-xs"
          />
        </div>

        {filterableFields.length > 0 ? (
          <form
            className="marrow-filter-bar flex flex-wrap items-center gap-2 border-0 bg-transparent p-0"
            onSubmit={(event) => {
              event.preventDefault();
              const trimmedVal = draftFilterValue.trim();
              if (!draftFilterField || trimmedVal.length === 0) {
                return;
              }
              const coerced = coerceFilterScalar(
                trimmedVal,
                fieldByName.get(draftFilterField),
              );
              setActiveFilters((prev) => ({
                ...prev,
                [draftFilterField]: coerced,
              }));
              setDraftFilterValue("");
              setCurrentCursor(null);
              setPreviousCursors([]);
              onSelectRowIndex(0);
            }}
          >
            <label
              htmlFor={filterFieldSelectId}
              className="marrow-sr-only sr-only"
            >
              Filter field
            </label>
            <select
              id={filterFieldSelectId}
              className="h-8 rounded-lg border border-input bg-card px-2.5 text-xs font-medium text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              value={draftFilterField}
              onChange={(event) => setDraftFilterField(event.target.value)}
            >
              {filterableFields.map((fieldName) => (
                <option key={fieldName} value={fieldName}>
                  {`eq.${fieldName}`}
                </option>
              ))}
            </select>

            <Input
              label="Exact value"
              hideLabel
              value={draftFilterValue}
              placeholder="Exact match…"
              onChange={(event) => setDraftFilterValue(event.target.value)}
              className="h-8 w-36 text-xs"
            />

            <UiButton type="submit" variant="outline" size="sm" className="h-8">
              Apply Filter
            </UiButton>
          </form>
        ) : null}
      </div>

      {activeFilterEntries.length > 0 ? (
        <div className="flex flex-wrap items-center gap-2">
          {activeFilterEntries.map(([fieldKey, val]) => (
            <Badge
              key={fieldKey}
              variant="secondary"
              className="gap-1.5 px-2.5 py-1 text-xs"
            >
              <span>
                {`${humanizeFieldLabel(fieldKey, fieldByName.get(fieldKey))}: `}
                <span className="marrow-mono font-semibold">{String(val)}</span>
                <span className="marrow-sr-only">{` eq.${fieldKey}=${String(val)}`}</span>
              </span>
              <button
                type="button"
                aria-label={`Remove filter eq.${fieldKey}`}
                className="rounded hover:text-foreground"
                onClick={() => {
                  setActiveFilters((prev) => {
                    const next = { ...prev };
                    delete next[fieldKey];
                    return next;
                  });
                  setCurrentCursor(null);
                  setPreviousCursors([]);
                  onSelectRowIndex(0);
                }}
              >
                <IconX stroke={1.8} className="size-3" aria-hidden="true" />
              </button>
            </Badge>
          ))}
          <UiButton
            type="button"
            variant="ghost"
            size="sm"
            className="h-7 text-xs"
            onClick={() => {
              setActiveFilters({});
              setCurrentCursor(null);
              setPreviousCursors([]);
              onSelectRowIndex(0);
            }}
          >
            Clear Filters
          </UiButton>
        </div>
      ) : null}

      {/* Clean Shadcn Table Card */}
      <div className="overflow-hidden rounded-xl border border-border bg-card shadow-2xs">
        <HairlineTable
          caption={`${nsotMeta?.plural ?? activeKindId} inventory on ${effectiveSnapshot}`}
          columns={tableColumns}
          rows={sortedRows}
          getRowKey={(row) => row.entity_id}
          selectedIndex={selectedRowIndex}
          onSelectRow={(index, row) => {
            onSelectRowIndex(index);
            onInspectEntity(row);
          }}
          onActivateRow={(row) => onInspectEntity(row)}
          emptyMessage={emptyMessage}
          truncatedMessage={truncatedMessage}
        />

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border bg-muted/20 px-4 py-2.5 text-xs text-muted-foreground">
          <div className="flex items-center gap-2">
            <label htmlFor={pageSizeSelectId}>Rows per page</label>
            <select
              id={pageSizeSelectId}
              className="h-7 rounded-md border border-input bg-background px-2 font-mono text-xs text-foreground"
              value={pageLimit}
              onChange={(event) => {
                const nextLimit = Math.min(
                  Number(event.target.value) || DEFAULT_PAGE_LIMIT,
                  MAX_PAGE_LIMIT,
                );
                setPageLimit(nextLimit);
                setCurrentCursor(null);
                setPreviousCursors([]);
                onSelectRowIndex(0);
              }}
            >
              {PAGE_LIMIT_OPTIONS.map((opt) => (
                <option key={opt} value={opt}>
                  {opt}
                </option>
              ))}
            </select>
          </div>

          <div className="flex items-center gap-2">
            {previousCursors.length > 0 ? (
              <UiButton
                type="button"
                variant="outline"
                size="sm"
                className="h-7 text-xs"
                onClick={() => {
                  const nextHistory = previousCursors.slice(0, -1);
                  const prevCursor =
                    previousCursors[previousCursors.length - 1] ?? null;
                  setPreviousCursors(nextHistory);
                  setCurrentCursor(prevCursor);
                  onSelectRowIndex(0);
                }}
              >
                Previous page
              </UiButton>
            ) : null}
            {page?.next_cursor ? (
              <UiButton
                type="button"
                variant="outline"
                size="sm"
                className="h-7 text-xs"
                onClick={() => {
                  if (!page.next_cursor) {
                    return;
                  }
                  setPreviousCursors((prev) => [...prev, currentCursor]);
                  setCurrentCursor(page.next_cursor);
                  onSelectRowIndex(0);
                }}
              >
                Load next page
              </UiButton>
            ) : null}
          </div>
        </div>
      </div>
    </section>
  );
}
