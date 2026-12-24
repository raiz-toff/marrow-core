import React from "react";
import {
  Button,
  OwnerLock,
  PlaneChip,
  SecretPill,
  StatusDot,
} from "@marrow/ui-primitives";
import { getEntity, listEntities } from "../api/client";
import type {
  BranchRecord,
  DriftRecord,
  EntityRecord,
  FieldDescriptor,
  KindDescriptor,
  PrincipalSummary,
  SidecarAspectDescriptor,
} from "../api/types";
import "../styles/views.css";
import {
  arePlaneValuesEqual,
  formatWithUnitSuffix,
  isMonospaceFieldType,
  isSecretRefField,
  resolveStatusDot,
} from "./schemaHints";

export interface SidecarAspectPanelProps {
  branch: BranchRecord;
  parentEntity: EntityRecord;
  aspect: SidecarAspectDescriptor;
  aspectKind: KindDescriptor;
  driftItems: ReadonlyArray<DriftRecord>;
  principal?: PrincipalSummary;
  onEditAspect: (
    aspectKind: KindDescriptor,
    existing: EntityRecord | null,
    lockedJoin: { field: string; entityId: string },
  ) => void;
  onAdoptDrift: (records: ReadonlyArray<DriftRecord>) => void;
  onError: (err: unknown) => void;
  refreshTick: number;
}

function renderPlaneFieldValue(
  kind: KindDescriptor,
  field: FieldDescriptor | undefined,
  fieldName: string,
  rawValue: unknown,
): React.ReactNode {
  if (rawValue === undefined || rawValue === null) {
    return <span className="marrow-mono">—</span>;
  }
  if (isSecretRefField(field, rawValue)) {
    return <SecretPill value={String(rawValue)} />;
  }
  const statusMap = kind.ui_hints?.status_mapping;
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
  const formatted = formatWithUnitSuffix(kind, fieldName, rawValue);
  if (isMonospaceFieldType(field?.type, fieldName)) {
    return <span className="marrow-mono">{formatted}</span>;
  }
  return <span>{formatted}</span>;
}

export function SidecarAspectPanel({
  branch,
  parentEntity,
  aspect,
  aspectKind,
  driftItems,
  onEditAspect,
  onAdoptDrift,
  onError,
  refreshTick,
}: SidecarAspectPanelProps): React.JSX.Element {
  const [aspectEntity, setAspectEntity] = React.useState<EntityRecord | null>(
    null,
  );
  const [loading, setLoading] = React.useState<boolean>(true);

  React.useEffect(() => {
    let cancelled = false;
    setLoading(true);

    listEntities(branch.branch_id, {
      kind: aspect.kind_id,
      namespaceId: parentEntity.namespace_id,
      equals: { [aspect.join_field]: parentEntity.entity_id },
      limit: 2,
      maxScanRows: 5000,
    })
      .then(async (page) => {
        const matched =
          page.items.find((candidate) => {
            const joinVal =
              candidate.intended?.[aspect.join_field] ??
              candidate.observed?.[aspect.join_field];
            return joinVal === undefined || joinVal === parentEntity.entity_id;
          }) ?? null;

        if (!matched) {
          if (!cancelled) {
            setAspectEntity(null);
            setLoading(false);
          }
          return;
        }

        const hydrated = await getEntity(
          branch.branch_id,
          aspect.kind_id,
          matched.entity_id,
        );
        if (!cancelled) {
          setAspectEntity(hydrated);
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
    branch.branch_id,
    branch.snapshot_id,
    parentEntity.entity_id,
    parentEntity.namespace_id,
    aspect.kind_id,
    aspect.join_field,
    refreshTick,
    onError,
  ]);

  const lockedJoin = React.useMemo(
    () => ({
      field: aspect.join_field,
      entityId: parentEntity.entity_id,
    }),
    [aspect.join_field, parentEntity.entity_id],
  );

  const aspectOpenDrifts = React.useMemo(() => {
    if (!aspectEntity) {
      return [];
    }
    return driftItems.filter(
      (d) =>
        d.status === "open" &&
        d.kind_id === aspect.kind_id &&
        d.entity_id === aspectEntity.entity_id,
    );
  }, [driftItems, aspect.kind_id, aspectEntity]);

  const openDriftByField = React.useMemo(() => {
    const map = new Map<string, DriftRecord>();
    for (const drift of aspectOpenDrifts) {
      map.set(drift.field_name, drift);
    }
    return map;
  }, [aspectOpenDrifts]);

  const intendedFields = React.useMemo(
    () =>
      aspectKind.fields.filter(
        (f) => f.plane === "intended" || f.plane === "paired",
      ),
    [aspectKind],
  );

  const observedFields = React.useMemo(
    () =>
      aspectKind.fields.filter(
        (f) => f.plane === "observed" || f.plane === "paired",
      ),
    [aspectKind],
  );

  return (
    <section
      className="marrow-aspect-section"
      aria-label={`Sidecar Aspect ${aspect.kind_id}`}
    >
      <div className="marrow-section-header">
        <div className="marrow-view-toolbar-group">
          <h3 className="marrow-section-title">{aspect.kind_id}</h3>
          <span className="marrow-code-uri">
            {`1:1 ${aspect.join_field} (${aspect.constraint_id})`}
          </span>
          {aspectEntity ? (
            <span className="marrow-code-uri">{aspectEntity.entity_id}</span>
          ) : null}
          {aspectOpenDrifts.length > 0 ? (
            <StatusDot status="drift" label="Drift" />
          ) : aspectEntity ? (
            <StatusDot status="ok" label="In sync" />
          ) : null}
        </div>
        <div className="marrow-view-toolbar-group">
          {aspectEntity ? (
            <>
              {aspectOpenDrifts.length > 0 ? (
                <Button
                  variant="secondary"
                  compact
                  onClick={() => onAdoptDrift(aspectOpenDrifts)}
                >
                  Adopt Observed
                </Button>
              ) : null}
              <Button
                variant="secondary"
                compact
                onClick={() => onEditAspect(aspectKind, aspectEntity, lockedJoin)}
              >
                Edit Aspect
              </Button>
            </>
          ) : (
            <Button
              variant="secondary"
              compact
              onClick={() => onEditAspect(aspectKind, null, lockedJoin)}
            >
              Attach Aspect
            </Button>
          )}
        </div>
      </div>

      {loading ? (
        <div className="marrow-empty-state" role="status">
          <span>{`Loading ${aspect.kind_id} Sidecar Aspect...`}</span>
        </div>
      ) : !aspectEntity ? (
        <div className="marrow-empty-state">
          <span>
            {`No ${aspect.kind_id} Sidecar Aspect attaches to ${parentEntity.entity_id}. Attach one on a Branch.`}
          </span>
        </div>
      ) : (
        <div className="marrow-split-planes">
          <div className="marrow-plane-col">
            <div className="marrow-plane-header">
              <PlaneChip plane="intended" />
              <span className="marrow-muted-meta marrow-mono">
                {aspectEntity.snapshot_id}
              </span>
            </div>
            <table className="marrow-kv-table">
              <caption>{`${aspect.kind_id} Intended fields`}</caption>
              <tbody>
                {intendedFields.map((field) => {
                  const owner =
                    aspectEntity.managed_fields?.[field.name] ??
                    field.field_owner;
                  const intendedVal = aspectEntity.intended?.[field.name];
                  const observedVal = aspectEntity.observed?.[field.name];
                  const hasDrift =
                    openDriftByField.has(field.name) ||
                    (field.plane === "paired" &&
                      aspectEntity.intended !== null &&
                      aspectEntity.observed !== null &&
                      !arePlaneValuesEqual(intendedVal, observedVal));

                  return (
                    <tr key={field.name}>
                      <th scope="row">
                        <div className="marrow-kv-key-stack">
                          <span>{field.name}</span>
                          {owner ? <OwnerLock principalId={owner} /> : null}
                        </div>
                      </th>
                      <td>
                        <div className="marrow-kv-val-row">
                          {renderPlaneFieldValue(
                            aspectKind,
                            field,
                            field.name,
                            intendedVal,
                          )}
                          {hasDrift ? (
                            <StatusDot status="drift" label="Drift" />
                          ) : null}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div className="marrow-plane-col">
            <div className="marrow-plane-header">
              <PlaneChip plane="observed" untrustedText />
              <span className="marrow-muted-meta">
                {aspectEntity.untrusted_redacted
                  ? "Redacted untrusted text"
                  : "Read-only telemetry"}
              </span>
            </div>
            <table className="marrow-kv-table">
              <caption>{`${aspect.kind_id} Observed fields`}</caption>
              <tbody>
                {observedFields.map((field) => {
                  const intendedVal = aspectEntity.intended?.[field.name];
                  const observedVal = aspectEntity.observed?.[field.name];
                  const hasDrift =
                    openDriftByField.has(field.name) ||
                    (field.plane === "paired" &&
                      aspectEntity.intended !== null &&
                      aspectEntity.observed !== null &&
                      !arePlaneValuesEqual(intendedVal, observedVal));

                  return (
                    <tr key={field.name}>
                      <th scope="row">{field.name}</th>
                      <td>
                        <div className="marrow-kv-val-row">
                          {renderPlaneFieldValue(
                            aspectKind,
                            field,
                            field.name,
                            observedVal,
                          )}
                          {hasDrift ? (
                            <StatusDot status="drift" label="Drift" />
                          ) : null}
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </section>
  );
}
