import React from "react";
import {
  Button,
  OwnerLock,
  PlaneChip,
  SecretPill,
  StatusDot,
} from "@marrow/ui-primitives";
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
import "../styles/views.css";
import { SidecarAspectPanel } from "./SidecarAspectPanel";
import {
  arePlaneValuesEqual,
  formatWithUnitSuffix,
  isMonospaceFieldType,
  isSecretRefField,
  resolveDisplayField,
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

function renderFieldCell(
  kind: KindDescriptor | null,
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

  const displayField = resolveDisplayField(kind, null, entity);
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
  const rawTitleVal =
    displayField === "entity_id"
      ? entity.entity_id
      : (entity.intended?.[displayField] ??
        entity.observed?.[displayField] ??
        entity.entity_id);
  const displayTitle = String(rawTitleVal);

  const resolvedSidecarAspects = React.useMemo(() => {
    const kindsById = new Map<string, KindDescriptor>();
    for (const candidate of allKinds) {
      kindsById.set(candidate.kind_id, candidate);
    }
    const entries: Array<{
      aspect: NonNullable<KindDescriptor["sidecar_aspects"]>[number];
      aspectKind: KindDescriptor;
    }> = [];
    for (const aspect of kind?.sidecar_aspects ?? []) {
      const matchedKind = kindsById.get(aspect.kind_id);
      if (matchedKind) {
        entries.push({ aspect, aspectKind: matchedKind });
      }
    }
    return entries;
  }, [kind, allKinds]);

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

  const renderPlaneValueWithSlot = (
    plane: "intended" | "observed",
    fieldName: string,
    desc: FieldDescriptor | undefined,
    rawVal: unknown,
    drifted: boolean,
    owner: string | undefined,
  ): React.ReactNode => {
    const hostCell = renderFieldCell(kind, desc, fieldName, rawVal);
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

  const hostDetailBody = (
    <>
      {summaryCardMounts.length > 0 ? (
        <div
          className="marrow-ext-box--bordered marrow-ext-box--padded"
          aria-label="Entity extension summaries"
        >
          <div className="marrow-ext-stack marrow-ext-stack--gap-sm">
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
        </div>
      ) : null}

      <div className="marrow-split-planes">
        <div className="marrow-plane-col" aria-label="Intended Plane">
          <div className="marrow-plane-header">
            <PlaneChip plane="intended" />
            <span className="marrow-muted-meta marrow-mono">
              {`Branch ${branch.name} · ${entity.snapshot_id}`}
            </span>
          </div>

          {intendedSections.length === 0 ? (
            <div className="marrow-empty-state">
              <span>No Intended Plane fields exist on this Entity.</span>
            </div>
          ) : (
            intendedSections.map((sec) => (
              <div key={sec.label} className="marrow-kv-section">
                <table className="marrow-kv-table">
                  <caption>{sec.label}</caption>
                  <tbody>
                    {sec.fields.map((fieldName) => {
                      const desc = fieldByName.get(fieldName);
                      const owner =
                        entity.managed_fields?.[fieldName] ?? desc?.field_owner;
                      const val = entity.intended?.[fieldName];
                      const drifted = isFieldDrifted(fieldName);

                      return (
                        <tr key={fieldName}>
                          <th scope="row">
                            <div className="marrow-kv-key-stack">
                              <span>{fieldName}</span>
                              {owner ? <OwnerLock principalId={owner} /> : null}
                            </div>
                          </th>
                          <td>
                            <div className="marrow-kv-val-row">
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
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ))
          )}
        </div>

        <div className="marrow-plane-col" aria-label="Observed Plane">
          <div className="marrow-plane-header">
            <PlaneChip plane="observed" untrustedText />
            <span className="marrow-muted-meta">
              {entity.untrusted_redacted
                ? "Redacted untrusted text"
                : "Read-only telemetry"}
            </span>
          </div>

          {observedSections.length === 0 ? (
            <div className="marrow-empty-state">
              <span>No Observed Plane fields exist on this Entity.</span>
            </div>
          ) : (
            observedSections.map((sec) => (
              <div key={sec.label} className="marrow-kv-section">
                <table className="marrow-kv-table">
                  <caption>{sec.label}</caption>
                  <tbody>
                    {sec.fields.map((fieldName) => {
                      const desc = fieldByName.get(fieldName);
                      const val = entity.observed?.[fieldName];
                      const drifted = isFieldDrifted(fieldName);

                      return (
                        <tr key={fieldName}>
                          <th scope="row">{fieldName}</th>
                          <td>
                            <div className="marrow-kv-val-row">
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
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ))
          )}
        </div>
      </div>

      {resolvedSidecarAspects.length > 0 ? (
        <div aria-label="1:1 Sidecar Aspects">
          <div className="marrow-section-header">
            <h3 className="marrow-section-title">1:1 Sidecar Aspects</h3>
            <span className="marrow-muted-meta">
              {`${resolvedSidecarAspects.length} attached Schema ${
                resolvedSidecarAspects.length === 1 ? "Aspect" : "Aspects"
              }`}
            </span>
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
    </>
  );

  return (
    <section
      className="marrow-view-pane"
      aria-label={`Entity Detail ${entity.entity_id}`}
    >
      <div className="marrow-view-toolbar">
        <div className="marrow-view-toolbar-group">
          <Button variant="ghost" compact onClick={onBackToList}>
            Back to List
          </Button>
          <h2 className="marrow-section-title">{displayTitle}</h2>
          <span className="marrow-code-uri">{entity.kind_id}</span>
          <span className="marrow-code-uri">{entity.entity_id}</span>
          <span className="marrow-code-uri">{entity.snapshot_id}</span>
          {entity.template_origin_ref &&
          entity.template_origin_ref.trim().length > 0 ? (
            <span
              className="marrow-origin-badge"
              aria-label="Blueprint Origin"
            >
              <span className="marrow-muted-meta">Blueprint Origin</span>
              <code className="marrow-code-uri">
                {entity.template_origin_ref.trim()}
              </code>
            </span>
          ) : null}
          {hasAnyDivergence ? (
            <StatusDot status="drift" label="Drift" />
          ) : (
            <StatusDot status="ok" label="In sync" />
          )}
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

        <div className="marrow-view-toolbar-group">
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
            <Button
              variant="secondary"
              compact
              onClick={() => onCutoverOwnership(entity, firstExternalOwner)}
            >
              Cut Over Ownership
            </Button>
          ) : null}
          <Button
            variant="secondary"
            compact
            onClick={() => onOpenRelations(entity)}
          >
            Inspect Relations
          </Button>
          {kind ? (
            <Button
              variant="primary"
              compact
              onClick={() => onEditEntity(kind, entity)}
            >
              Edit Intended
            </Button>
          ) : null}
        </div>
      </div>

      {entityOpenDrifts.length > 0 ? (
        <div className="marrow-view-banner" role="status">
          <div className="marrow-view-toolbar-group">
            <StatusDot status="drift" label="Drift" />
            <span>
              {`${entityOpenDrifts.length} ${
                entityOpenDrifts.length === 1
                  ? "field diverges"
                  : "fields diverge"
              } between Intended and Observed on ${branch.name}.`}
            </span>
          </div>
          <Button
            variant="secondary"
            compact
            onClick={() => onAdoptDrift(entityOpenDrifts)}
          >
            Adopt Observed into Branch
          </Button>
        </div>
      ) : null}

      {entityTabMounts.length > 0 ? (
        <>
          <div
            className="marrow-ext-tab-strip"
            role="tablist"
            aria-label="Entity detail views"
          >
            <button
              id={`${tabIdPrefix}-tab-host`}
              type="button"
              role="tab"
              className={
                activeTabKey === "host"
                  ? "marrow-ext-tab marrow-ext-tab--active"
                  : "marrow-ext-tab"
              }
              aria-selected={activeTabKey === "host"}
              aria-controls={activeTabKey === "host" ? tabPanelDomId : undefined}
              onClick={() =>
                setTabSelection({ scopeKey: tabScopeKey, tabKey: "host" })
              }
            >
              <span>Dual-Plane Detail</span>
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
                  className={
                    isSelected
                      ? "marrow-ext-tab marrow-ext-tab--active"
                      : "marrow-ext-tab"
                  }
                  aria-selected={isSelected}
                  aria-controls={isSelected ? tabPanelDomId : undefined}
                  onClick={() =>
                    setTabSelection({ scopeKey: tabScopeKey, tabKey })
                  }
                >
                  <span>{mount.slot.label ?? mount.plugin.id}</span>
                  <span className="marrow-kbd-hint">{mount.plugin.id}</span>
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
        </>
      ) : (
        hostDetailBody
      )}
    </section>
  );
}
