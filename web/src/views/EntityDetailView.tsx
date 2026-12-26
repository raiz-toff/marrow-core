import React from "react";
import {
  IconArrowLeft,
  IconEdit,
  IconHierarchy2,
} from "@tabler/icons-react";
import {
  OwnerLock,
  PlaneChip,
  SecretPill,
  StatusDot,
} from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import { Button as UiButton } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  MARROW_LOCAL_OWNER,
  type BootstrapPlugin,
  type BranchRecord,
  type DriftRecord,
  type EntityRecord,
  type FieldDescriptor,
  type FieldSectionHint,
  type KindDescriptor,
  type KindViewOverride,
  type PrincipalSummary,
} from "../api/types";
import { NsotKindIcon } from "../components/nsot/NsotBadges";
import { RackElevationCard } from "../components/nsot/RackElevationCard";
import {
  DeclarativeWorkerHost,
  IframeSandboxHost,
  resolveTierASlotMounts,
  resolveTierBSlotMounts,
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
  resolveEntityHumanLabel,
} from "../lib/nsotCatalog";
import { useEntityDirectory } from "../lib/useEntityDirectory";
import { cn } from "cn";
import { SidecarAspectPanel } from "./SidecarAspectPanel";
import {
  arePlaneValuesEqual,
  formatWithUnitSuffix,
  isMonospaceFieldType,
  isSecretRefField,
  resolveFieldSections,
  resolveStatusDot,
} from "./schemaHints";

export interface EntityDetailViewProps {
  branch: BranchRecord;
  entity: EntityRecord;
  kind: KindDescriptor | null;
  allKinds: ReadonlyArray<KindDescriptor>;
  viewOverride?: KindViewOverride;
  driftItems: ReadonlyArray<DriftRecord>;
  principal?: PrincipalSummary;
  onBackToList: () => void;
  onEditEntity: (kind: KindDescriptor, entity: EntityRecord) => void;
  onEditSidecarAspect: (
    aspectKind: KindDescriptor,
    existing: EntityRecord | null,
    lockedJoin: { field: string; entityId: string },
  ) => void;
  onAdoptDrift: (records: ReadonlyArray<DriftRecord>) => void;
  onOpenRelations: (entity: EntityRecord) => void;
  onCutoverOwnership?: (entity: EntityRecord, fromPrincipal: string) => void;
  onInspectEntity?: (kindId: string, entityId: string) => void;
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

function stripSecretFields(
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

function buildDetailBranchWire(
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

function buildDetailTargetEntityWire(
  entity: EntityRecord,
  displayTitle: string,
): TargetEntityWire {
  const slug =
    displayTitle.trim().length > 0 && !isSecretRefField(undefined, displayTitle)
      ? displayTitle.trim()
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

export function EntityDetailView({
  branch,
  entity,
  kind,
  allKinds,
  viewOverride,
  driftItems,
  principal,
  onBackToList,
  onEditEntity,
  onEditSidecarAspect,
  onAdoptDrift,
  onOpenRelations,
  onCutoverOwnership,
  onInspectEntity,
  onError,
  refreshTick,
  plugins,
  contextEpoch,
  tokenSync,
  principalCanWrite,
  onProposeMutation,
  onExtensionNavigate,
}: EntityDetailViewProps): React.JSX.Element {
  const tabIdPrefix = React.useId();
  const [tabSelection, setTabSelection] = React.useState<{
    scopeKey: string;
    tabKey: string;
  } | null>(null);

  const nsotMeta = React.useMemo(
    () =>
      kind
        ? describeNsotKind(kind)
        : describeNsotKind({
            kind_id: entity.kind_id,
            pack_id: "core",
            name: entity.kind_id,
          }),
    [kind, entity.kind_id],
  );

  const kindById = React.useMemo(() => {
    const map = new Map<string, KindDescriptor>();
    for (const k of allKinds) {
      map.set(k.kind_id, k);
    }
    if (kind) {
      map.set(kind.kind_id, kind);
    }
    return map;
  }, [allKinds, kind]);

  const referencedKindIds = React.useMemo(() => {
    if (!kind) {
      return [];
    }
    const refs: string[] = [];
    for (const f of kind.fields) {
      if (f.type === "entity_ref" && f.target_kind && kindById.has(f.target_kind)) {
        refs.push(f.target_kind);
      }
    }
    return refs;
  }, [kind, kindById]);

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

  const entityOpenDrifts = React.useMemo(
    () =>
      driftItems.filter(
        (d) =>
          d.status === "open" &&
          d.entity_id === entity.entity_id &&
          d.kind_id === entity.kind_id,
      ),
    [driftItems, entity.entity_id, entity.kind_id],
  );

  const openDriftByField = React.useMemo(() => {
    const map = new Map<string, DriftRecord>();
    for (const drift of entityOpenDrifts) {
      map.set(drift.field_name, drift);
    }
    return map;
  }, [entityOpenDrifts]);

  const sections = React.useMemo(
    () => resolveFieldSections(kind, viewOverride, entity),
    [kind, viewOverride, entity],
  );

  const hasCustomSections = Boolean(
    (kind?.ui_hints?.field_sections && kind.ui_hints.field_sections.length > 0) ||
      (viewOverride?.field_sections &&
        viewOverride.field_sections.length > 0 &&
        typeof viewOverride.field_sections[0] === "object"),
  );

  const intendedSections: ReadonlyArray<FieldSectionHint> = React.useMemo(() => {
    if (!hasCustomSections) {
      return sections.filter((sec) => sec.label === "Intended");
    }
    return sections
      .map((sec) => ({
        label: sec.label,
        fields: sec.fields.filter((fieldName) => {
          const desc = fieldByName.get(fieldName);
          return !desc || desc.plane === "intended" || desc.plane === "paired";
        }),
      }))
      .filter((sec) => sec.fields.length > 0);
  }, [hasCustomSections, sections, fieldByName]);

  const observedSections: ReadonlyArray<FieldSectionHint> = React.useMemo(() => {
    if (!hasCustomSections) {
      return sections.filter((sec) => sec.label === "Observed");
    }
    return sections
      .map((sec) => ({
        label: sec.label,
        fields: sec.fields.filter((fieldName) => {
          const desc = fieldByName.get(fieldName);
          return !desc || desc.plane === "observed" || desc.plane === "paired";
        }),
      }))
      .filter((sec) => sec.fields.length > 0);
  }, [hasCustomSections, sections, fieldByName]);

  const firstExternalOwner = React.useMemo(() => {
    if (!entity.managed_fields) {
      return null;
    }
    for (const owner of Object.values(entity.managed_fields)) {
      if (typeof owner === "string") {
        const trimmed = owner.trim();
        if (
          trimmed.length > 0 &&
          trimmed !== MARROW_LOCAL_OWNER &&
          trimmed !== principal?.principal_id
        ) {
          return trimmed;
        }
      }
    }
    return null;
  }, [entity.managed_fields, principal?.principal_id]);

  const displayTitle = resolveEntityHumanLabel(entity, kind, null);

  const resolvedSidecarAspects = React.useMemo(() => {
    const entries: Array<{
      aspect: NonNullable<KindDescriptor["sidecar_aspects"]>[number];
      aspectKind: KindDescriptor;
    }> = [];
    for (const aspect of kind?.sidecar_aspects ?? []) {
      const matchedKind = kindById.get(aspect.kind_id);
      if (matchedKind) {
        entries.push({ aspect, aspectKind: matchedKind });
      }
    }
    return entries;
  }, [kind, kindById]);

  const isFieldDrifted = React.useCallback(
    (fieldName: string): boolean => {
      if (openDriftByField.has(fieldName)) {
        return true;
      }
      const desc = fieldByName.get(fieldName);
      if (desc && desc.plane !== "paired") {
        return false;
      }
      if (entity.intended === null || entity.observed === null) {
        return false;
      }
      return !arePlaneValuesEqual(
        entity.intended[fieldName],
        entity.observed[fieldName],
      );
    },
    [openDriftByField, fieldByName, entity],
  );

  const hasAnyDivergence = React.useMemo(() => {
    if (entityOpenDrifts.length > 0) {
      return true;
    }
    for (const sec of intendedSections) {
      for (const fieldName of sec.fields) {
        if (isFieldDrifted(fieldName)) {
          return true;
        }
      }
    }
    return false;
  }, [entityOpenDrifts, intendedSections, isFieldDrifted]);

  const targetKindId = kind?.kind_id ?? entity.kind_id;
  const defaultPluginId = viewOverride?.default_plugin;

  const branchWire = React.useMemo(
    () => buildDetailBranchWire(branch, principalCanWrite ?? false),
    [branch, principalCanWrite],
  );

  const targetEntityWire = React.useMemo(
    () => buildDetailTargetEntityWire(entity, displayTitle),
    [entity, displayTitle],
  );

  const sanitizedIntended = React.useMemo(
    () => stripSecretFields(entity.intended, fieldByName),
    [entity.intended, fieldByName],
  );

  const sanitizedObserved = React.useMemo(
    () => stripSecretFields(entity.observed, fieldByName),
    [entity.observed, fieldByName],
  );

  const badgeMounts = React.useMemo(
    () =>
      plugins && plugins.length > 0
        ? resolveTierASlotMounts(
            plugins,
            "entity.badge",
            targetKindId,
            defaultPluginId,
          ).slice(0, 3)
        : [],
    [plugins, targetKindId, defaultPluginId],
  );

  const headerActionMounts = React.useMemo(
    () =>
      plugins && plugins.length > 0
        ? resolveTierASlotMounts(
            plugins,
            "entity.header_action",
            targetKindId,
            defaultPluginId,
          ).slice(0, 3)
        : [],
    [plugins, targetKindId, defaultPluginId],
  );

  const summaryCardMounts = React.useMemo(
    () =>
      plugins && plugins.length > 0
        ? resolveTierASlotMounts(
            plugins,
            "entity.summary_card",
            targetKindId,
            defaultPluginId,
          )
        : [],
    [plugins, targetKindId, defaultPluginId],
  );

  const winningFieldRenderer = React.useMemo(() => {
    if (!plugins || plugins.length === 0) {
      return null;
    }
    const mounts = resolveTierASlotMounts(
      plugins,
      "field.renderer",
      targetKindId,
      defaultPluginId,
    );
    return mounts[0] ?? null;
  }, [plugins, targetKindId, defaultPluginId]);

  const entityTabMounts = React.useMemo(
    () =>
      plugins && plugins.length > 0
        ? resolveTierBSlotMounts(
            plugins,
            "entity.tab",
            targetKindId,
            defaultPluginId,
          )
        : [],
    [plugins, targetKindId, defaultPluginId],
  );

  const tabScopeKey = `${targetKindId}::${entity.entity_id}::${defaultPluginId ?? ""}`;
  const getTabKey = (pluginId: string, index: number): string =>
    `ext-${pluginId}-${index}`;

  const defaultTabIndex = entityTabMounts.findIndex(
    (mount) => mount.isDefaultSelected,
  );
  const initialTabKey =
    defaultTabIndex >= 0 && entityTabMounts[defaultTabIndex] !== undefined
      ? getTabKey(entityTabMounts[defaultTabIndex].plugin.id, defaultTabIndex)
      : "host";

  const validTabKeys = new Set(
    entityTabMounts.map((mount, index) => getTabKey(mount.plugin.id, index)),
  );
  const activeTabKey =
    entityTabMounts.length === 0
      ? "host"
      : tabSelection !== null &&
          tabSelection.scopeKey === tabScopeKey &&
          (tabSelection.tabKey === "host" ||
            validTabKeys.has(tabSelection.tabKey))
        ? tabSelection.tabKey
        : initialTabKey;

  const activePluginIndex = entityTabMounts.findIndex(
    (mount, index) => getTabKey(mount.plugin.id, index) === activeTabKey,
  );
  const activePluginMount =
    activePluginIndex >= 0
      ? (entityTabMounts[activePluginIndex] ?? null)
      : null;

  const activeTabDomId =
    activePluginIndex >= 0
      ? `${tabIdPrefix}-tab-${activePluginIndex}`
      : `${tabIdPrefix}-tab-host`;
  const tabPanelDomId = `${tabIdPrefix}-tabpanel`;

  const renderFieldCell = (
    field: FieldDescriptor | undefined,
    fieldName: string,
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
        if (onInspectEntity) {
          return (
            <button
              type="button"
              onClick={() => onInspectEntity(resolved.kindId, resolved.entityId)}
              className="inline-flex items-center rounded-md border border-border bg-muted/50 px-2 py-0.5 text-xs font-medium text-foreground hover:bg-accent"
            >
              {resolved.label}
            </button>
          );
        }
        return <Badge variant="secondary">{resolved.label}</Badge>;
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
    const formatted = formatWithUnitSuffix(kind, fieldName, rawValue);
    if (isMonospaceFieldType(field?.type, fieldName)) {
      return <span className="marrow-mono">{formatted}</span>;
    }
    return <span>{formatted}</span>;
  };

  const renderPlaneValueWithSlot = (
    plane: "intended" | "observed",
    fieldName: string,
    desc: FieldDescriptor | undefined,
    rawVal: unknown,
    drifted: boolean,
    owner: string | undefined,
  ): React.ReactNode => {
    const hostCell = renderFieldCell(desc, fieldName, rawVal);
    const isSecret =
      isSecretRefField(desc, rawVal) ||
      isSecretRefField(desc, entity.intended?.[fieldName]) ||
      isSecretRefField(desc, entity.observed?.[fieldName]);

    if (isSecret || winningFieldRenderer === null) {
      return hostCell;
    }

    return (
      <DeclarativeWorkerHost
        plugin={winningFieldRenderer.plugin}
        slot={winningFieldRenderer.slot}
        contextEpoch={contextEpoch ?? 0}
        branch={branchWire}
        targetEntity={targetEntityWire}
        renderPayload={{
          slot_id: "field.renderer",
          plane,
          field_name: fieldName,
          field_type: desc?.type ?? "string",
          value: rawVal ?? null,
          drifted,
          owner: owner ?? null,
          intended: sanitizedIntended,
          observed: sanitizedObserved,
        }}
        principalCanWrite={principalCanWrite ?? false}
        tokenSync={tokenSync}
        onProposeMutation={onProposeMutation}
        onNavigate={onExtensionNavigate}
        fallback={hostCell}
        compact
      />
    );
  };

  const hasObservedContent = observedSections.length > 0;
  const isRackEntity = nsotMeta.iconKey === "rack";

  const hostDetailBody = (
    <div className="space-y-6">
      {summaryCardMounts.length > 0 ? (
        <Card className="p-4" aria-label="Entity extension summaries">
          <div className="space-y-3">
            {summaryCardMounts.map((mount, idx) => (
              <DeclarativeWorkerHost
                key={`${mount.plugin.id}-summary-${idx}`}
                plugin={mount.plugin}
                slot={mount.slot}
                contextEpoch={contextEpoch ?? 0}
                branch={branchWire}
                targetEntity={targetEntityWire}
                renderPayload={{
                  slot_id: "entity.summary_card",
                  intended: sanitizedIntended,
                  observed: sanitizedObserved,
                  has_drift: hasAnyDivergence,
                }}
                principalCanWrite={principalCanWrite ?? false}
                tokenSync={tokenSync}
                onProposeMutation={onProposeMutation}
                onNavigate={onExtensionNavigate}
              />
            ))}
          </div>
        </Card>
      ) : null}

      <div
        className={cn(
          "grid gap-6",
          hasObservedContent || isRackEntity
            ? "grid-cols-1 lg:grid-cols-2"
            : "grid-cols-1",
        )}
      >
        {/* Configuration Card (Intended) */}
        <Card className="shadow-2xs" aria-label="Intended Plane">
          <CardHeader className="flex flex-row items-center justify-between gap-2 space-y-0 border-b border-border pb-3">
            <CardTitle className="text-sm font-semibold">
              Configuration
            </CardTitle>
            <PlaneChip plane="intended" />
          </CardHeader>

          <CardContent className="divide-y divide-border p-0">
            {intendedSections.length === 0 ? (
              <div className="p-6 text-sm text-muted-foreground">
                No configuration attributes declared.
              </div>
            ) : (
              intendedSections.map((sec) => (
                <div key={sec.label}>
                  {sec.label !== "Intended" ? (
                    <div className="bg-muted/30 px-4 py-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                      {sec.label}
                    </div>
                  ) : null}
                  <dl className="divide-y divide-border/60">
                    {sec.fields.map((fieldName) => {
                      const desc = fieldByName.get(fieldName);
                      const owner =
                        entity.managed_fields?.[fieldName] ?? desc?.field_owner;
                      const val = entity.intended?.[fieldName];
                      const drifted = isFieldDrifted(fieldName);

                      return (
                        <div
                          key={fieldName}
                          className="grid grid-cols-[minmax(140px,38%)_1fr] items-center gap-3 px-4 py-2.5 text-sm"
                        >
                          <dt className="space-y-0.5 text-muted-foreground">
                            <span className="block font-medium text-foreground/85">
                              {humanizeFieldLabel(fieldName, desc)}
                            </span>
                            {owner && owner !== "intended" ? (
                              <OwnerLock principalId={owner} />
                            ) : null}
                          </dt>
                          <dd className="flex flex-wrap items-center gap-2 font-medium text-foreground">
                            {renderPlaneValueWithSlot(
                              "intended",
                              fieldName,
                              desc,
                              val,
                              drifted,
                              owner,
                            )}
                            {drifted ? (
                              <StatusDot status="drift" label="Drift" />
                            ) : null}
                          </dd>
                        </div>
                      );
                    })}
                  </dl>
                </div>
              ))
            )}
          </CardContent>
        </Card>

        {/* Rack 42U Elevation OR Live Telemetry Card (NEVER an empty "No Observed Plane" box!) */}
        {isRackEntity && !hasObservedContent ? (
          <RackElevationCard
            branchId={branch.branch_id}
            rackEntity={entity}
            allKinds={allKinds}
            refreshTick={refreshTick}
            onInspectEntity={onInspectEntity}
          />
        ) : null}

        {hasObservedContent ? (
          <Card className="shadow-2xs" aria-label="Observed Plane">
            <CardHeader className="flex flex-row items-center justify-between gap-2 space-y-0 border-b border-border pb-3">
              <CardTitle className="text-sm font-semibold">
                Live Network Telemetry
              </CardTitle>
              <PlaneChip plane="observed" untrustedText />
            </CardHeader>

            <CardContent className="divide-y divide-border p-0">
              {observedSections.map((sec) => (
                <div key={sec.label}>
                  {sec.label !== "Observed" ? (
                    <div className="bg-muted/30 px-4 py-2 text-xs font-semibold uppercase tracking-wider text-muted-foreground">
                      {sec.label}
                    </div>
                  ) : null}
                  <dl className="divide-y divide-border/60">
                    {sec.fields.map((fieldName) => {
                      const desc = fieldByName.get(fieldName);
                      const val = entity.observed?.[fieldName];
                      const drifted = isFieldDrifted(fieldName);

                      return (
                        <div
                          key={fieldName}
                          className="grid grid-cols-[minmax(140px,38%)_1fr] items-center gap-3 px-4 py-2.5 text-sm"
                        >
                          <dt className="font-medium text-foreground/85">
                            {humanizeFieldLabel(fieldName, desc)}
                          </dt>
                          <dd className="flex flex-wrap items-center gap-2 font-medium text-foreground">
                            {renderPlaneValueWithSlot(
                              "observed",
                              fieldName,
                              desc,
                              val,
                              drifted,
                              undefined,
                            )}
                            {drifted ? (
                              <StatusDot status="drift" label="Drift" />
                            ) : null}
                          </dd>
                        </div>
                      );
                    })}
                  </dl>
                </div>
              ))}
            </CardContent>
          </Card>
        ) : null}
      </div>

      {resolvedSidecarAspects.length > 0 ? (
        <div className="space-y-3" aria-label="1:1 Sidecar Aspects">
          <div className="flex items-center justify-between">
            <h2 className="text-sm font-semibold text-foreground">
              Attached Network Modules
            </h2>
            <span className="marrow-sr-only">1:1 Sidecar Aspects</span>
          </div>
          {resolvedSidecarAspects.map(({ aspect, aspectKind }) => (
            <SidecarAspectPanel
              key={aspect.kind_id}
              branch={branch}
              parentEntity={entity}
              aspect={aspect}
              aspectKind={aspectKind}
              driftItems={driftItems}
              principal={principal}
              onEditAspect={onEditSidecarAspect}
              onAdoptDrift={onAdoptDrift}
              onError={onError}
              refreshTick={refreshTick}
            />
          ))}
        </div>
      ) : null}
    </div>
  );

  return (
    <section
      className="space-y-6"
      aria-label={`Entity Detail ${displayTitle}`}
    >
      {/* Shadcn NSoT Object Detail Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1.5">
          <UiButton
            type="button"
            variant="ghost"
            size="sm"
            className="-ml-2 h-7 gap-1.5 px-2 text-xs text-muted-foreground"
            onClick={onBackToList}
          >
            <IconArrowLeft
              stroke={1.6}
              className="size-3.5"
              aria-hidden="true"
            />
            <span>{`Back to ${nsotMeta.plural}`}</span>
          </UiButton>

          <div className="flex flex-wrap items-center gap-2.5">
            <span className="flex size-8 items-center justify-center rounded-lg border border-border bg-card text-foreground shadow-2xs">
              <NsotKindIcon iconKey={nsotMeta.iconKey} />
            </span>
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              {displayTitle}
            </h1>
            <Badge variant="secondary">{nsotMeta.singular}</Badge>
            {hasAnyDivergence ? (
              <StatusDot status="drift" label="Drift" />
            ) : (
              <StatusDot status="ok" label="In sync" />
            )}
            {entity.template_origin_ref &&
            entity.template_origin_ref.trim().length > 0 ? (
              <Badge
                variant="outline"
                className="gap-1.5 font-normal"
                aria-label="Blueprint Origin"
              >
                <span className="text-muted-foreground">Blueprint Origin</span>
                <code className="marrow-code-uri font-mono text-xs">
                  {entity.template_origin_ref.trim()}
                </code>
              </Badge>
            ) : null}
            {badgeMounts.map((mount, idx) => (
              <DeclarativeWorkerHost
                key={`${mount.plugin.id}-badge-${idx}`}
                plugin={mount.plugin}
                slot={mount.slot}
                contextEpoch={contextEpoch ?? 0}
                branch={branchWire}
                targetEntity={targetEntityWire}
                renderPayload={{
                  slot_id: "entity.badge",
                  intended: sanitizedIntended,
                  observed: sanitizedObserved,
                  has_drift: hasAnyDivergence,
                }}
                principalCanWrite={principalCanWrite ?? false}
                tokenSync={tokenSync}
                onProposeMutation={onProposeMutation}
                onNavigate={onExtensionNavigate}
                compact
              />
            ))}
          </div>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {headerActionMounts.map((mount, idx) => (
            <DeclarativeWorkerHost
              key={`${mount.plugin.id}-action-${idx}`}
              plugin={mount.plugin}
              slot={mount.slot}
              contextEpoch={contextEpoch ?? 0}
              branch={branchWire}
              targetEntity={targetEntityWire}
              renderPayload={{
                slot_id: "entity.header_action",
                intended: sanitizedIntended,
                observed: sanitizedObserved,
                has_drift: hasAnyDivergence,
              }}
              principalCanWrite={principalCanWrite ?? false}
              tokenSync={tokenSync}
              onProposeMutation={onProposeMutation}
              onNavigate={onExtensionNavigate}
              compact
            />
          ))}
          {firstExternalOwner !== null && onCutoverOwnership ? (
            <UiButton
              type="button"
              variant="outline"
              size="sm"
              onClick={() => onCutoverOwnership(entity, firstExternalOwner)}
            >
              Cut Over Ownership
            </UiButton>
          ) : null}
          <UiButton
            type="button"
            variant="outline"
            size="sm"
            className="gap-1.5"
            onClick={() => onOpenRelations(entity)}
          >
            <IconHierarchy2
              stroke={1.6}
              className="size-3.5"
              aria-hidden="true"
            />
            <span>Topology</span>
          </UiButton>
          {kind ? (
            <UiButton
              type="button"
              size="sm"
              className="gap-1.5"
              onClick={() => onEditEntity(kind, entity)}
            >
              <IconEdit stroke={1.6} className="size-3.5" aria-hidden="true" />
              <span>Edit</span>
            </UiButton>
          ) : null}
        </div>
      </div>

      {entityOpenDrifts.length > 0 ? (
        <div
          className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-amber-500/30 bg-amber-500/10 px-4 py-3 text-sm"
          role="status"
        >
          <div className="flex items-center gap-2.5">
            <StatusDot status="drift" label="Drift" />
            <span>
              {`${entityOpenDrifts.length} ${
                entityOpenDrifts.length === 1
                  ? "attribute differs"
                  : "attributes differ"
              } between NSoT configuration and live telemetry.`}
            </span>
          </div>
          <UiButton
            type="button"
            variant="outline"
            size="sm"
            onClick={() => onAdoptDrift(entityOpenDrifts)}
          >
            Adopt Observed into Branch
          </UiButton>
        </div>
      ) : null}

      {entityTabMounts.length > 0 ? (
        <div className="space-y-4">
          <div
            className="inline-flex h-9 items-center gap-1 rounded-lg border border-border bg-muted/50 p-1"
            role="tablist"
            aria-label="Entity detail views"
          >
            <button
              id={`${tabIdPrefix}-tab-host`}
              type="button"
              role="tab"
              className={cn(
                "rounded-md px-3 py-1 text-xs font-medium transition-colors",
                activeTabKey === "host"
                  ? "bg-background text-foreground shadow-2xs"
                  : "text-muted-foreground hover:text-foreground",
              )}
              aria-selected={activeTabKey === "host"}
              aria-controls={activeTabKey === "host" ? tabPanelDomId : undefined}
              onClick={() =>
                setTabSelection({ scopeKey: tabScopeKey, tabKey: "host" })
              }
            >
              <span>Overview</span>
              <span className="marrow-sr-only"> Dual-Plane Detail</span>
            </button>
            {entityTabMounts.map((mount, idx) => {
              const tabKey = getTabKey(mount.plugin.id, idx);
              const isSelected = activeTabKey === tabKey;
              return (
                <button
                  key={tabKey}
                  id={`${tabIdPrefix}-tab-${idx}`}
                  type="button"
                  role="tab"
                  className={cn(
                    "rounded-md px-3 py-1 text-xs font-medium transition-colors",
                    isSelected
                      ? "bg-background text-foreground shadow-2xs"
                      : "text-muted-foreground hover:text-foreground",
                  )}
                  aria-selected={isSelected}
                  aria-controls={isSelected ? tabPanelDomId : undefined}
                  onClick={() =>
                    setTabSelection({ scopeKey: tabScopeKey, tabKey })
                  }
                >
                  <span>{mount.slot.label ?? mount.plugin.id}</span>
                </button>
              );
            })}
          </div>
          <div
            id={tabPanelDomId}
            role="tabpanel"
            aria-labelledby={activeTabDomId}
          >
            {activePluginMount !== null ? (
              <IframeSandboxHost
                plugin={activePluginMount.plugin}
                slot={activePluginMount.slot}
                contextEpoch={contextEpoch ?? 0}
                branch={branchWire}
                targetEntity={targetEntityWire}
                principalCanWrite={principalCanWrite ?? false}
                tokenSync={tokenSync}
                onProposeMutation={onProposeMutation}
                onNavigate={onExtensionNavigate}
              />
            ) : (
              hostDetailBody
            )}
          </div>
        </div>
      ) : (
        hostDetailBody
      )}
    </section>
  );
}
