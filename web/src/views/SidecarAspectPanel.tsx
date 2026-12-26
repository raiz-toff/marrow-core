import React from "react";
import {
  Button,
  OwnerLock,
  PlaneChip,
  SecretPill,
  StatusDot,
} from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Table,
  TableBody,
  TableCell,
  TableRow,
} from "@/components/ui/table";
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
import {
  describeNsotKind,
  formatShortId,
  humanizeFieldLabel,
} from "../lib/nsotCatalog";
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
    return <span className="marrow-mono font-mono text-muted-foreground">—</span>;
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
    return <span className="marrow-mono font-mono text-xs">{formatted}</span>;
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

  const aspectMeta = React.useMemo(
    () => describeNsotKind(aspectKind),
    [aspectKind],
  );

  return (
    <Card aria-label={`Sidecar Aspect ${aspect.kind_id}`}>
      <CardHeader className="border-b border-border pb-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <CardTitle className="text-base">{aspectMeta.singular}</CardTitle>
              <Badge variant="outline" className="font-mono text-xs">
                {aspect.kind_id}
              </Badge>
              {aspectOpenDrifts.length > 0 ? (
                <StatusDot status="drift" label="Drift" />
              ) : aspectEntity ? (
                <StatusDot status="ok" label="In sync" />
              ) : null}
            </div>
            <CardDescription>
              {`Attached via ${humanizeFieldLabel(aspect.join_field)}`}
              {aspectEntity
                ? ` · ID ${formatShortId(aspectEntity.entity_id)}`
                : ""}
            </CardDescription>
          </div>

          <div className="flex flex-wrap items-center gap-2">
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
                  onClick={() =>
                    onEditAspect(aspectKind, aspectEntity, lockedJoin)
                  }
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
      </CardHeader>

      <CardContent className="pt-4">
        {loading ? (
          <div
            className="py-6 text-center text-sm text-muted-foreground"
            role="status"
          >
            {`Loading ${aspectMeta.singular}...`}
          </div>
        ) : !aspectEntity ? (
          <div className="rounded-lg border border-dashed border-border bg-muted/20 p-6 text-center text-sm text-muted-foreground">
            {`No ${aspect.kind_id} module is attached yet. Click "Attach Aspect" to configure one.`}
          </div>
        ) : (
          <div
            className={
              observedFields.length > 0
                ? "grid gap-4 lg:grid-cols-2"
                : "space-y-4"
            }
          >
            <div className="overflow-hidden rounded-lg border border-border">
              <div className="flex items-center justify-between gap-2 border-b border-border bg-muted/30 px-4 py-2.5">
                <PlaneChip plane="intended" />
                <span className="text-xs text-muted-foreground">
                  Desired configuration
                </span>
              </div>
              <Table>
                <caption className="marrow-sr-only sr-only">{`${aspect.kind_id} Intended fields`}</caption>
                <TableBody>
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
                      <TableRow key={field.name}>
                        <TableCell className="w-2/5 font-medium text-muted-foreground">
                          <div className="space-y-1">
                            <div>
                              <span>{humanizeFieldLabel(field.name)}</span>
                              <span className="marrow-sr-only sr-only">{` (${field.name})`}</span>
                            </div>
                            {owner ? <OwnerLock principalId={owner} /> : null}
                          </div>
                        </TableCell>
                        <TableCell>
                          <div className="flex flex-wrap items-center gap-2">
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
                        </TableCell>
                      </TableRow>
                    );
                  })}
                </TableBody>
              </Table>
            </div>

            {observedFields.length > 0 ? (
              <div className="overflow-hidden rounded-lg border border-border">
                <div className="flex items-center justify-between gap-2 border-b border-border bg-muted/30 px-4 py-2.5">
                  <PlaneChip plane="observed" untrustedText />
                  <span className="text-xs text-muted-foreground">
                    {aspectEntity.untrusted_redacted
                      ? "Redacted untrusted text"
                      : "Live telemetry"}
                  </span>
                </div>
                <Table>
                  <caption className="marrow-sr-only sr-only">{`${aspect.kind_id} Observed fields`}</caption>
                  <TableBody>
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
                        <TableRow key={field.name}>
                          <TableCell className="w-2/5 font-medium text-muted-foreground">
                            <span>{humanizeFieldLabel(field.name)}</span>
                            <span className="marrow-sr-only sr-only">{` (${field.name})`}</span>
                          </TableCell>
                          <TableCell>
                            <div className="flex flex-wrap items-center gap-2">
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
                          </TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>
              </div>
            ) : null}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
