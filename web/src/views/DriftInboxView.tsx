import React, { useEffect, useId, useMemo, useState } from "react";
import {
  Button,
  HairlineTable,
  Input,
  PlaneChip,
  SecretPill,
  StatusDot,
  type HairlineColumn,
} from "@marrow/ui-primitives";
import {
  formatEmptyDriftMessage,
  formatTruncatedListMessage,
} from "../api/errors";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
} from "../api/secretMask";
import type { BranchRecord, DriftRecord } from "../api/types";

export interface DriftInboxViewProps {
  branch: BranchRecord;
  items: ReadonlyArray<DriftRecord>;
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
    <span className="marrow-mono">{formatValueScalar(value, redacted)}</span>
  );
}

export function DriftInboxView({
  branch,
  items,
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

  const columns = useMemo<ReadonlyArray<HairlineColumn<DriftRecord>>>(
    () => [
      {
        key: "select",
        header: "Select",
        render: (row) => (
          <input
            type="checkbox"
            checked={checkedIds.has(row.drift_id)}
            aria-label={`Select Drift ${row.drift_id} for ${row.kind_id} ${row.field_name}`}
            onClick={(event) => event.stopPropagation()}
            onChange={() => toggleRowCheck(row.drift_id)}
          />
        ),
      },
      {
        key: "severity",
        header: "Severity",
        render: (row) => (
          <StatusDot
            status={row.severity === "error" ? "error" : "drift"}
            label={row.severity === "error" ? "Drift · error" : "Drift"}
          />
        ),
      },
      {
        key: "kind_id",
        header: "Schema Kind",
        mono: true,
        render: (row) => row.kind_id,
      },
      {
        key: "entity_id",
        header: "Entity ID",
        mono: true,
        render: (row) => (
          <Button
            variant="ghost"
            compact
            className="marrow-mono"
            aria-label={`Inspect Entity ${row.kind_id} ${row.entity_id}`}
            onClick={(event) => {
              event.stopPropagation();
              onInspectEntity(row.kind_id, row.entity_id);
            }}
          >
            {row.entity_id}
          </Button>
        ),
      },
      {
        key: "field_name",
        header: "Field",
        mono: true,
        render: (row) => row.field_name,
      },
      {
        key: "intended_value",
        header: "Intended Plane",
        render: (row) => (
          <span className="marrow-inline-chips">
            <PlaneChip plane="intended" />
            {renderPlaneValueNode(row.intended_value)}
          </span>
        ),
      },
      {
        key: "observed_value",
        header: "Observed Plane",
        render: (row) => (
          <span className="marrow-inline-chips">
            <PlaneChip
              plane="observed"
              untrustedText={row.untrusted_observed}
            />
            {renderPlaneValueNode(row.observed_value, row.untrusted_redacted)}
          </span>
        ),
      },
      {
        key: "detected_snapshot",
        header: "Detected Snapshot",
        mono: true,
        render: (row) => {
          const snapLabel =
            row.observed_snapshot_id.trim().length > 0
              ? row.observed_snapshot_id
              : `${row.branch_id}@${row.detected_snap_seq}`;
          return `${snapLabel} (seq ${row.detected_snap_seq})`;
        },
      },
      {
        key: "actions",
        header: "Action",
        render: (row) => (
          <Button
            variant="secondary"
            compact
            aria-label={`Adopt Drift ${row.drift_id} on ${row.field_name}`}
            onClick={(event) => {
              event.stopPropagation();
              onAdoptSelected([row]);
            }}
          >
            Adopt
          </Button>
        ),
      },
    ],
    [checkedIds, onInspectEntity, onAdoptSelected],
  );

  const emptyMessage =
    items.length === 0
      ? formatEmptyDriftMessage(branch.name)
      : "No open Drift matches the active filters. Clear a filter to view records.";

  const truncatedMessage = truncated
    ? formatTruncatedListMessage(
        filteredItems.length,
        Math.max(items.length + 1, 200),
        "page cap 200",
      )
    : undefined;

  return (
    <div className="marrow-view-pane">
      <div className="marrow-view-toolbar">
        <div className="marrow-view-toolbar-group">
          <h2 className="marrow-view-title">Drift Inbox</h2>
          <span className="marrow-view-meta">
            {branch.name} · {branch.snapshot_id} · {filteredItems.length} open
          </span>
        </div>

        <div className="marrow-view-toolbar-group">
          <Button
            variant="secondary"
            compact
            disabled={filteredItems.length === 0}
            onClick={toggleAllFiltered}
          >
            {allFilteredChecked ? "Clear Selection" : "Select Filtered"}
          </Button>
          <Button
            variant="primary"
            disabled={selectedRecords.length === 0}
            onClick={() => onAdoptSelected(selectedRecords)}
          >
            Adopt Observed into Branch ({selectedRecords.length})
          </Button>
        </div>
      </div>

      <div className="marrow-filter-bar" role="search" aria-label="Filter open Drift">
        <div className="marrow-field">
          <label htmlFor={kindSelectId} className="marrow-field__label">
            Schema Kind
          </label>
          <select
            id={kindSelectId}
            className="marrow-select"
            value={kindFilter}
            onChange={(event) => {
              setKindFilter(event.target.value);
              onSelectRowIndex(0);
            }}
          >
            <option value="">All Schema Kinds</option>
            {distinctKinds.map((kindId) => (
              <option key={kindId} value={kindId}>
                {kindId}
              </option>
            ))}
          </select>
        </div>

        <div className="marrow-field">
          <label htmlFor={severitySelectId} className="marrow-field__label">
            Severity
          </label>
          <select
            id={severitySelectId}
            className="marrow-select"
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

        <Input
          label="Field Name"
          placeholder="Filter by field"
          value={fieldFilter}
          mono
          onChange={(event) => {
            setFieldFilter(event.target.value);
            onSelectRowIndex(0);
          }}
        />

        {hasActiveFilters ? (
          <Button
            variant="ghost"
            compact
            onClick={() => {
              setKindFilter("");
              setSeverityFilter("");
              setFieldFilter("");
              onSelectRowIndex(0);
            }}
          >
            Reset Filters
          </Button>
        ) : null}
      </div>

      <HairlineTable
        caption={`Open Drift records on Branch ${branch.name} (${branch.snapshot_id})`}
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
  );
}
