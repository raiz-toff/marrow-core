import React, { useEffect, useId, useMemo, useState } from "react";
import { IconAlertTriangle } from "@tabler/icons-react";
import {
  HairlineTable,
  Input,
  PlaneChip,
  SecretPill,
  StatusDot,
  type HairlineColumn,
} from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import { Button as UiButton } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import {
  formatEmptyDriftMessage,
  formatTruncatedListMessage,
} from "../api/errors";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
} from "../api/secretMask";
import type { BranchRecord, DriftRecord, KindDescriptor } from "../api/types";
import {
  describeNsotKind,
  formatShortId,
  humanizeFieldLabel,
  isUuidLike,
} from "../lib/nsotCatalog";
import { useEntityDirectory } from "../lib/useEntityDirectory";

export interface DriftInboxViewProps {
  branch: BranchRecord;
  items: ReadonlyArray<DriftRecord>;
  allKinds?: ReadonlyArray<KindDescriptor>;
  truncated: boolean;
  selectedRowIndex: number;
  onSelectRowIndex: (index: number) => void;
  onInspectEntity: (kindId: string, entityId: string) => void;
  onAdoptSelected: (records: ReadonlyArray<DriftRecord>) => void;
}

function formatValueScalar(value: unknown, redacted = false): string {
  if (redacted && (value === null || value === undefined || value === "")) {
    return "[REDACTED]";
  }
  if (value === null || value === undefined) {
    return "—";
  }
  if (typeof value === "string") {
    return maskSecretsInText(value);
  }
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  try {
    return maskSecretsInText(JSON.stringify(value));
  } catch {
    return maskSecretsInText(String(value));
  }
}

function renderPlaneValueNode(
  value: unknown,
  redacted = false,
): React.ReactNode {
  if (isSecretRefUri(value)) {
    return <SecretPill value={maskSecretUri(value)} />;
  }
  return (
    <span className="marrow-mono font-medium">
      {formatValueScalar(value, redacted)}
    </span>
  );
}

export function DriftInboxView({
  branch,
  items,
  allKinds,
  truncated,
  selectedRowIndex,
  onSelectRowIndex,
  onInspectEntity,
  onAdoptSelected,
}: DriftInboxViewProps): React.JSX.Element {
  const kindSelectId = useId();
  const severitySelectId = useId();

  const [kindFilter, setKindFilter] = useState<string>("");
  const [severityFilter, setSeverityFilter] = useState<string>("");
  const [fieldFilter, setFieldFilter] = useState<string>("");
  const [checkedIds, setCheckedIds] = useState<ReadonlySet<string>>(
    () => new Set<string>(),
  );

  const kindById = useMemo(() => {
    const map = new Map<string, KindDescriptor>();
    for (const k of allKinds ?? []) {
      map.set(k.kind_id, k);
    }
    return map;
  }, [allKinds]);

  const driftKindIds = useMemo(() => {
    if (!allKinds) {
      return [];
    }
    return Array.from(new Set(items.map((i) => i.kind_id)));
  }, [allKinds, items]);

  const entityDirectory = useEntityDirectory(
    branch.branch_id,
    driftKindIds,
    kindById,
    0,
  );

  useEffect(() => {
    const validIds = new Set(items.map((item) => item.drift_id));
    setCheckedIds((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (validIds.has(id)) {
          next.add(id);
        } else {
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [items]);

  const distinctKinds = useMemo(() => {
    const set = new Set<string>();
    for (const item of items) {
      if (item.kind_id.trim().length > 0) {
        set.add(item.kind_id);
      }
    }
    return Array.from(set).sort((a, b) => a.localeCompare(b));
  }, [items]);

  const distinctSeverities = useMemo(() => {
    const set = new Set<string>(["warn", "error"]);
    for (const item of items) {
      if (item.severity.trim().length > 0) {
        set.add(item.severity);
      }
    }
    return Array.from(set).sort((a, b) => a.localeCompare(b));
  }, [items]);

  const filteredItems = useMemo(() => {
    const needle = fieldFilter.trim().toLowerCase();
    return items.filter((row) => {
      if (kindFilter.length > 0 && row.kind_id !== kindFilter) {
        return false;
      }
      if (severityFilter.length > 0 && row.severity !== severityFilter) {
        return false;
      }
      if (needle.length > 0 && !row.field_name.toLowerCase().includes(needle)) {
        return false;
      }
      return true;
    });
  }, [items, kindFilter, severityFilter, fieldFilter]);

  const selectedRecords = useMemo(
    () => filteredItems.filter((item) => checkedIds.has(item.drift_id)),
    [filteredItems, checkedIds],
  );

  const allFilteredChecked =
    filteredItems.length > 0 &&
    filteredItems.every((item) => checkedIds.has(item.drift_id));

  const toggleRowCheck = (driftId: string): void => {
    setCheckedIds((prev) => {
      const next = new Set(prev);
      if (next.has(driftId)) {
        next.delete(driftId);
      } else {
        next.add(driftId);
      }
      return next;
    });
  };

  const toggleAllFiltered = (): void => {
    setCheckedIds((prev) => {
      const next = new Set(prev);
      if (allFilteredChecked) {
        for (const item of filteredItems) {
          next.delete(item.drift_id);
        }
      } else {
        for (const item of filteredItems) {
          next.add(item.drift_id);
        }
      }
      return next;
    });
  };

  const hasActiveFilters =
    kindFilter.length > 0 ||
    severityFilter.length > 0 ||
    fieldFilter.trim().length > 0;

  const clampedSelectedIndex =
    filteredItems.length === 0
      ? 0
      : Math.min(Math.max(selectedRowIndex, 0), filteredItems.length - 1);

  const resolveKindLabel = (kindId: string): string => {
    const kd = kindById.get(kindId);
    if (kd) {
      return describeNsotKind(kd).singular;
    }
    return describeNsotKind({ kind_id: kindId, pack_id: "core", name: kindId })
      .singular;
  };

  const columns = useMemo<ReadonlyArray<HairlineColumn<DriftRecord>>>(
    () => [
      {
        key: "select",
        header: "Select",
        render: (row) => (
          <input
            type="checkbox"
            className="size-4 rounded border-input"
            checked={checkedIds.has(row.drift_id)}
            aria-label={`Select Drift ${row.drift_id} for ${row.kind_id} ${row.field_name}`}
            onClick={(event) => event.stopPropagation()}
            onChange={() => toggleRowCheck(row.drift_id)}
          />
        ),
      },
      {
        key: "entity_id",
        header: "Network Object",
        render: (row) => {
          const resolved = entityDirectory.resolveRef(row.entity_id);
          const humanName =
            resolved?.label ??
            (isUuidLike(row.entity_id)
              ? formatShortId(row.entity_id)
              : row.entity_id);
          return (
            <button
              type="button"
              className="inline-flex items-center gap-2 font-semibold text-foreground underline-offset-4 hover:underline"
              aria-label={`Inspect Entity ${row.kind_id} ${row.entity_id}`}
              onClick={(event) => {
                event.stopPropagation();
                onInspectEntity(row.kind_id, row.entity_id);
              }}
            >
              <span>{humanName}</span>
            </button>
          );
        },
      },
      {
        key: "kind_id",
        header: "Category",
        render: (row) => (
          <Badge variant="secondary">{resolveKindLabel(row.kind_id)}</Badge>
        ),
      },
      {
        key: "field_name",
        header: "Attribute",
        render: (row) => (
          <span className="font-medium">
            {humanizeFieldLabel(row.field_name)}
            <span className="marrow-sr-only">{` ${row.field_name}`}</span>
          </span>
        ),
      },
      {
        key: "intended_value",
        header: "Designed Value",
        render: (row) => renderPlaneValueNode(row.intended_value),
      },
      {
        key: "observed_value",
        header: "Running Telemetry",
        render: (row) => {
          const snapLabel =
            row.observed_snapshot_id.trim().length > 0
              ? row.observed_snapshot_id
              : `${row.branch_id}@${row.detected_snap_seq}`;
          return (
            <span className="inline-flex items-center gap-2">
              {renderPlaneValueNode(row.observed_value, row.untrusted_redacted)}
              <PlaneChip
                plane="observed"
                untrustedText={row.untrusted_observed}
              />
              <span className="marrow-sr-only">
                {` ${snapLabel} (seq ${row.detected_snap_seq})`}
              </span>
            </span>
          );
        },
      },
      {
        key: "severity",
        header: "Severity",
        render: (row) => (
          <StatusDot
            status={row.severity === "error" ? "error" : "drift"}
            label={row.severity === "error" ? "Critical" : "Drift"}
          />
        ),
      },
      {
        key: "actions",
        header: "Action",
        render: (row) => (
          <UiButton
            type="button"
            variant="outline"
            size="sm"
            className="h-7 text-xs"
            aria-label={`Adopt Drift ${row.drift_id} on ${row.field_name}`}
            onClick={(event) => {
              event.stopPropagation();
              onAdoptSelected([row]);
            }}
          >
            Accept State
          </UiButton>
        ),
      },
    ],
    [
      checkedIds,
      entityDirectory,
      kindById,
      onInspectEntity,
      onAdoptSelected,
    ],
  );

  const emptyMessage =
    items.length === 0
      ? formatEmptyDriftMessage(
          branch.branch_id === 0 ? "Production" : branch.name,
        )
      : "No open Drift matches the active filters. Clear a filter to view records.";

  const truncatedMessage = truncated
    ? formatTruncatedListMessage(
        filteredItems.length,
        Math.max(items.length + 1, 200),
        "page cap 200",
      )
    : undefined;

  return (
    <section className="space-y-5" aria-label="Network State Drift">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <div className="flex items-center gap-2.5">
            <span className="flex size-8 items-center justify-center rounded-lg border border-border bg-card text-foreground shadow-2xs">
              <IconAlertTriangle
                stroke={1.6}
                className="size-4"
                aria-hidden="true"
              />
            </span>
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              Network State Drift
            </h1>
            <Badge variant="secondary" className="font-mono text-xs">
              {`${filteredItems.length} open`}
            </Badge>
          </div>
          <p className="text-sm text-muted-foreground">
            Compare designed NSoT configuration against live telemetry reported
            from the network.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <UiButton
            type="button"
            variant="outline"
            size="sm"
            disabled={filteredItems.length === 0}
            onClick={toggleAllFiltered}
          >
            {allFilteredChecked ? "Clear Selection" : "Select All"}
          </UiButton>
          <UiButton
            type="button"
            size="sm"
            disabled={selectedRecords.length === 0}
            onClick={() => onAdoptSelected(selectedRecords)}
          >
            {`Adopt Observed into Branch (${selectedRecords.length})`}
          </UiButton>
        </div>
      </div>

      {/* Single-Row Shadcn Filter Bar */}
      <Card
        className="flex flex-wrap items-end gap-3 p-3.5 shadow-2xs"
        role="search"
        aria-label="Filter open Drift"
      >
        <div className="space-y-1">
          <label
            htmlFor={kindSelectId}
            className="block text-xs font-medium text-muted-foreground"
          >
            Category
          </label>
          <select
            id={kindSelectId}
            className="h-8 rounded-lg border border-input bg-background px-2.5 text-xs font-medium text-foreground"
            value={kindFilter}
            onChange={(event) => {
              setKindFilter(event.target.value);
              onSelectRowIndex(0);
            }}
          >
            <option value="">All Categories</option>
            {distinctKinds.map((kindId) => (
              <option key={kindId} value={kindId}>
                {resolveKindLabel(kindId)}
              </option>
            ))}
          </select>
        </div>

        <div className="space-y-1">
          <label
            htmlFor={severitySelectId}
            className="block text-xs font-medium text-muted-foreground"
          >
            Severity
          </label>
          <select
            id={severitySelectId}
            className="h-8 rounded-lg border border-input bg-background px-2.5 text-xs font-medium text-foreground"
            value={severityFilter}
            onChange={(event) => {
              setSeverityFilter(event.target.value);
              onSelectRowIndex(0);
            }}
          >
            <option value="">All Severities</option>
            {distinctSeverities.map((sev) => (
              <option key={sev} value={sev}>
                {sev}
              </option>
            ))}
          </select>
        </div>

        <div className="min-w-[200px] flex-1">
          <Input
            label="Attribute"
            placeholder="Filter by field"
            value={fieldFilter}
            onChange={(event) => {
              setFieldFilter(event.target.value);
              onSelectRowIndex(0);
            }}
            className="h-8 text-xs"
          />
        </div>

        {hasActiveFilters ? (
          <UiButton
            type="button"
            variant="ghost"
            size="sm"
            className="h-8 text-xs"
            onClick={() => {
              setKindFilter("");
              setSeverityFilter("");
              setFieldFilter("");
              onSelectRowIndex(0);
            }}
          >
            Reset Filters
          </UiButton>
        ) : null}
      </Card>

      <div className="overflow-hidden rounded-xl border border-border bg-card shadow-2xs">
        <HairlineTable
          caption={`Open state drift on ${branch.name}`}
          columns={columns}
          rows={filteredItems}
          getRowKey={(row) => row.drift_id}
          selectedIndex={clampedSelectedIndex}
          onSelectRow={(index) => onSelectRowIndex(index)}
          onActivateRow={(row) => onInspectEntity(row.kind_id, row.entity_id)}
          emptyMessage={emptyMessage}
          truncatedMessage={truncatedMessage}
        />
      </div>
    </section>
  );
}
