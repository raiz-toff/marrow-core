import React, { useEffect, useMemo, useState } from "react";
import { IconArrowLeft } from "@tabler/icons-react";
import {
  Button,
  HairlineTable,
  PlaneChip,
  StatusDot,
  type HairlineColumn,
} from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { cn } from "cn";
import { queryNeighborhood } from "../api/client";
import { maskSecretsInText } from "../api/secretMask";
import type {
  BootstrapPlugin,
  BranchRecord,
  EntityRecord,
  KindViewOverride,
  NeighborhoodPage,
  NeighborhoodRelation,
} from "../api/types";
import {
  IframeSandboxHost,
  resolveTierBSlotMounts,
  type ActiveBranchContextWire,
  type PendingMutationProposal,
  type TargetEntityWire,
  type TokenSyncService,
} from "../extensions";
import { describeNsotKind, formatShortId } from "../lib/nsotCatalog";

export interface RelationInspectorViewProps {
  branch: BranchRecord;
  rootKindId: string;
  rootEntityId: string;
  viewOverride?: KindViewOverride;
  onSelectEntity: (kindId: string, entityId: string) => void;
  onBack: () => void;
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

const MAX_NEIGHBORHOOD_ENTITIES = 50;
const MAX_NEIGHBORHOOD_RELATIONS = 100;

interface AdjacencyRow {
  key: string;
  relType: string;
  plane: "intended" | "observed";
  neighborKind: string;
  neighborId: string;
  neighborLabel: string;
  hopNote: string;
}

function deriveEntityDisplayLabel(entity: EntityRecord | undefined): string {
  if (!entity) {
    return "";
  }
  const source = entity.intended ?? entity.observed;
  if (!source) {
    return "";
  }
  for (const candidate of ["slug", "name", "hostname", "label"]) {
    const val = source[candidate];
    if (typeof val === "string" && val.trim().length > 0) {
      return maskSecretsInText(val.trim());
    }
  }
  return "";
}

function groupByRelationType(
  rows: ReadonlyArray<AdjacencyRow>,
): ReadonlyArray<{ relType: string; items: ReadonlyArray<AdjacencyRow> }> {
  const grouped = new Map<string, AdjacencyRow[]>();
  for (const row of rows) {
    const bucket = grouped.get(row.relType);
    if (bucket !== undefined) {
      bucket.push(row);
    } else {
      grouped.set(row.relType, [row]);
    }
  }
  return Array.from(grouped.entries())
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([relType, items]) => ({ relType, items }));
}

export function RelationInspectorView({
  branch,
  rootKindId,
  rootEntityId,
  viewOverride,
  onSelectEntity,
  onBack,
  onError,
  refreshTick,
  plugins,
  contextEpoch,
  tokenSync,
  principalCanWrite,
  onProposeMutation,
  onExtensionNavigate,
}: RelationInspectorViewProps): React.JSX.Element {
  const tabIdPrefix = React.useId();
  const [tabSelection, setTabSelection] = useState<{
    scopeKey: string;
    tabKey: string;
  } | null>(null);
  const [hopLimit, setHopLimit] = useState<1 | 2>(2);
  const [page, setPage] = useState<NeighborhoodPage | null>(null);
  const [loading, setLoading] = useState<boolean>(false);

  const boundedHops: 1 | 2 = hopLimit === 1 ? 1 : 2;

  useEffect(() => {
    let cancelled = false;
    setLoading(true);

    async function loadNeighborhood(): Promise<void> {
      try {
        const result = await queryNeighborhood(branch.branch_id, {
          kind: rootKindId,
          entityId: rootEntityId,
          maxHops: boundedHops,
          maxEntities: MAX_NEIGHBORHOOD_ENTITIES,
          maxRelations: MAX_NEIGHBORHOOD_RELATIONS,
        });
        if (!cancelled) {
          setPage(result);
        }
      } catch (err) {
        if (!cancelled) {
          onError(err);
        }
      } finally {
        if (!cancelled) {
          setLoading(false);
        }
      }
    }

    void loadNeighborhood();
    return () => {
      cancelled = true;
    };
  }, [
    branch.branch_id,
    branch.snapshot_id,
    rootKindId,
    rootEntityId,
    boundedHops,
    refreshTick,
    onError,
  ]);

  const entityById = useMemo(() => {
    const map = new Map<string, EntityRecord>();
    for (const ent of page?.entities ?? []) {
      map.set(ent.entity_id, ent);
    }
    return map;
  }, [page]);

  const { outboundGroups, inboundGroups, transitGroups } = useMemo(() => {
    const outbound: AdjacencyRow[] = [];
    const inbound: AdjacencyRow[] = [];
    const transit: AdjacencyRow[] = [];

    const relations: ReadonlyArray<NeighborhoodRelation> =
      page?.relations ?? [];

    relations.forEach((rel, index) => {
      const plane: "intended" | "observed" =
        rel.plane === "observed" ? "observed" : "intended";

      if (rel.from_id === rootEntityId) {
        const hydrated = entityById.get(rel.to_id);
        const targetKind = rel.to_kind || hydrated?.kind_id || rootKindId;
        outbound.push({
          key: `out-${rel.rel_type}-${rel.to_id}-${plane}-${index}`,
          relType: rel.rel_type,
          plane,
          neighborKind: targetKind,
          neighborId: rel.to_id,
          neighborLabel: deriveEntityDisplayLabel(hydrated),
          hopNote: "1 hop outbound",
        });
      } else if (rel.to_id === rootEntityId) {
        const hydrated = entityById.get(rel.from_id);
        const sourceKind = rel.from_kind || hydrated?.kind_id || rootKindId;
        inbound.push({
          key: `in-${rel.rel_type}-${rel.from_id}-${plane}-${index}`,
          relType: rel.rel_type,
          plane,
          neighborKind: sourceKind,
          neighborId: rel.from_id,
          neighborLabel: deriveEntityDisplayLabel(hydrated),
          hopNote: "1 hop inbound",
        });
      } else {
        const hydratedTo = entityById.get(rel.to_id);
        const hydratedFrom = entityById.get(rel.from_id);
        const targetKind = rel.to_kind || hydratedTo?.kind_id || rootKindId;
        const fromKind = rel.from_kind || hydratedFrom?.kind_id || "";
        transit.push({
          key: `hop2-${rel.rel_type}-${rel.from_id}-${rel.to_id}-${plane}-${index}`,
          relType: rel.rel_type,
          plane,
          neighborKind: targetKind,
          neighborId: rel.to_id,
          neighborLabel: deriveEntityDisplayLabel(hydratedTo),
          hopNote: `via ${fromKind ? `${fromKind} ` : ""}${rel.from_id}`,
        });
      }
    });

    return {
      outboundGroups: groupByRelationType(outbound),
      inboundGroups: groupByRelationType(inbound),
      transitGroups: groupByRelationType(transit),
    };
  }, [page, entityById, rootEntityId, rootKindId]);

  const adjacencyColumns = useMemo<ReadonlyArray<HairlineColumn<AdjacencyRow>>>(
    () => [
      {
        key: "rel_type",
        header: "Relation",
        mono: true,
        render: (row) => row.relType,
      },
      {
        key: "plane",
        header: "Plane",
        render: (row) => (
          <PlaneChip
            plane={row.plane}
            untrustedText={row.plane === "observed" ? false : undefined}
          />
        ),
      },
      {
        key: "neighbor_kind",
        header: "Connected Type",
        mono: true,
        render: (row) => {
          const meta = describeNsotKind({
            kind_id: row.neighborKind,
            pack_id: "core",
            name: row.neighborKind,
          });
          return (
            <span>
              <span className="font-sans font-medium">{meta.singular}</span>
              <span className="marrow-sr-only sr-only">{` ${row.neighborKind}`}</span>
            </span>
          );
        },
      },
      {
        key: "neighbor_id",
        header: "Neighbor Object",
        mono: true,
        render: (row) =>
          row.neighborLabel.length > 0 ? (
            <span>
              <span className="font-sans font-semibold text-foreground">
                {row.neighborLabel}
              </span>{" "}
              <span className="text-muted-foreground">{`(${formatShortId(row.neighborId)})`}</span>
              <span className="marrow-sr-only sr-only">{` ${row.neighborId}`}</span>
            </span>
          ) : (
            row.neighborId
          ),
      },
      {
        key: "hop_note",
        header: "Path",
        mono: true,
        render: (row) => row.hopNote,
      },
      {
        key: "traverse",
        header: "Traverse",
        render: (row) => (
          <Button
            variant="secondary"
            compact
            aria-label={`Inspect Entity ${row.neighborKind} ${row.neighborId}`}
            onClick={() => onSelectEntity(row.neighborKind, row.neighborId)}
          >
            Inspect Entity
          </Button>
        ),
      },
    ],
    [onSelectEntity],
  );

  const frontierIds = page?.frontier_truncated_ids ?? [];
  const totalRelations = page?.relations.length ?? 0;
  const totalEntities = page?.entities.length ?? 0;

  const defaultPluginId = viewOverride?.default_plugin;
  const branchWire = useMemo<ActiveBranchContextWire>(() => {
    const isWritableBranch =
      branch.branch_id !== 0 &&
      (branch.status === "open" ||
        branch.status === "conflict_requires_rebase");
    return {
      branch_id: branch.branch_id,
      branch_name: branch.name,
      snapshot_id: branch.snapshot_id,
      snapshot_seq: branch.head_snapshot_seq ?? branch.last_snapshot_seq,
      mode:
        (principalCanWrite ?? false) && isWritableBranch
          ? "branch_write"
          : "read_only",
      can_mutate_main: false,
    };
  }, [branch, principalCanWrite]);

  const topologyTabMounts = useMemo(
    () =>
      plugins && plugins.length > 0
        ? resolveTierBSlotMounts(
            plugins,
            "topology.canvas",
            rootKindId,
            defaultPluginId,
          )
        : [],
    [plugins, rootKindId, defaultPluginId],
  );

  const rootTargetWire = useMemo<TargetEntityWire>(() => {
    const hydratedRoot = entityById.get(rootEntityId);
    const label = deriveEntityDisplayLabel(hydratedRoot);
    const out: TargetEntityWire = {
      entity_id: rootEntityId,
      slug: label.length > 0 ? label : rootEntityId,
      schema_kind: rootKindId,
    };
    if (hydratedRoot?.namespace_id && hydratedRoot.namespace_id.length > 0) {
      out.namespace_id = hydratedRoot.namespace_id;
    }
    return out;
  }, [entityById, rootEntityId, rootKindId]);

  const rootMeta = useMemo(
    () =>
      describeNsotKind({
        kind_id: rootKindId,
        pack_id: "core",
        name: rootKindId,
      }),
    [rootKindId],
  );
  const rootLabel =
    deriveEntityDisplayLabel(entityById.get(rootEntityId)) ||
    formatShortId(rootEntityId);

  const tabScopeKey = `${rootKindId}::${rootEntityId}::${defaultPluginId ?? ""}`;
  const getTabKey = (pluginId: string, index: number): string =>
    `ext-${pluginId}-${index}`;
  const defaultTabIndex = topologyTabMounts.findIndex(
    (mount) => mount.isDefaultSelected,
  );
  const initialTabKey =
    defaultTabIndex >= 0 && topologyTabMounts[defaultTabIndex] !== undefined
      ? getTabKey(topologyTabMounts[defaultTabIndex].plugin.id, defaultTabIndex)
      : "host";
  const validTabKeys = new Set(
    topologyTabMounts.map((mount, index) => getTabKey(mount.plugin.id, index)),
  );
  const activeTabKey =
    topologyTabMounts.length === 0
      ? "host"
      : tabSelection !== null &&
          tabSelection.scopeKey === tabScopeKey &&
          (tabSelection.tabKey === "host" ||
            validTabKeys.has(tabSelection.tabKey))
        ? tabSelection.tabKey
        : initialTabKey;

  const activePluginIndex = topologyTabMounts.findIndex(
    (mount, index) => getTabKey(mount.plugin.id, index) === activeTabKey,
  );
  const activePluginMount =
    activePluginIndex >= 0
      ? (topologyTabMounts[activePluginIndex] ?? null)
      : null;

  const activeTabDomId =
    activePluginIndex >= 0
      ? `${tabIdPrefix}-tab-${activePluginIndex}`
      : `${tabIdPrefix}-tab-host`;
  const tabPanelDomId = `${tabIdPrefix}-tabpanel`;

  const hostInspectorBody = (
    <div className="space-y-6">
      {page?.truncated ? (
        <div
          className="marrow-status-banner rounded-xl border border-amber-500/30 bg-amber-500/5 p-4"
          data-tone="drift"
          role="status"
        >
          <div className="flex flex-wrap items-center gap-3">
            <StatusDot status="drift" label="Truncated" />
            <p className="text-sm text-foreground">
              {`Showing ${totalEntities} Entities and ${totalRelations} Relations within ${boundedHops} hops. The kernel capped ${frontierIds.length} frontier Entities.`}
            </p>
            {frontierIds.length > 0 ? (
              <span className="marrow-mono font-mono text-xs text-muted-foreground">
                Frontier IDs: {frontierIds.slice(0, 6).join(", ")}
                {frontierIds.length > 6
                  ? ` (+${frontierIds.length - 6} more)`
                  : ""}
              </span>
            ) : null}
          </div>
        </div>
      ) : null}

      {totalRelations === 0 ? (
        <Card className="overflow-hidden py-0">
          <HairlineTable
            caption={`Adjacency neighborhood for ${rootKindId} ${rootEntityId}`}
            columns={adjacencyColumns}
            rows={[]}
            getRowKey={(row) => row.key}
            emptyMessage={
              loading
                ? "Querying bounded neighborhood relations."
                : `No Relations connect to ${rootEntityId} within ${boundedHops} hops on ${branch.snapshot_id}.`
            }
          />
        </Card>
      ) : (
        <div className="space-y-6">
          <Card
            aria-label="Outbound adjacency relations"
            className="overflow-hidden py-0"
          >
            <CardHeader className="border-b border-border py-4">
              <CardTitle className="text-base">Outbound Connections</CardTitle>
              <CardDescription>{`From ${rootMeta.singular} · ${rootLabel}`}</CardDescription>
            </CardHeader>
            <CardContent className="p-0">
              {outboundGroups.length === 0 ? (
                <HairlineTable
                  caption={`Outbound Relations from ${rootEntityId}`}
                  columns={adjacencyColumns}
                  rows={[]}
                  getRowKey={(row) => row.key}
                  emptyMessage={`No outbound Relations start at ${rootEntityId}.`}
                />
              ) : (
                outboundGroups.map((group) => (
                  <HairlineTable
                    key={`out-group-${group.relType}`}
                    caption={`Outbound ${group.relType} (${group.items.length})`}
                    columns={adjacencyColumns}
                    rows={group.items}
                    getRowKey={(row) => row.key}
                    emptyMessage={`No outbound ${group.relType} Relations exist.`}
                  />
                ))
              )}
            </CardContent>
          </Card>

          <Card
            aria-label="Inbound adjacency relations"
            className="overflow-hidden py-0"
          >
            <CardHeader className="border-b border-border py-4">
              <CardTitle className="text-base">Inbound Connections</CardTitle>
              <CardDescription>{`Pointing to ${rootMeta.singular} · ${rootLabel}`}</CardDescription>
            </CardHeader>
            <CardContent className="p-0">
              {inboundGroups.length === 0 ? (
                <HairlineTable
                  caption={`Inbound Relations into ${rootEntityId}`}
                  columns={adjacencyColumns}
                  rows={[]}
                  getRowKey={(row) => row.key}
                  emptyMessage={`No inbound Relations point to ${rootEntityId}.`}
                />
              ) : (
                inboundGroups.map((group) => (
                  <HairlineTable
                    key={`in-group-${group.relType}`}
                    caption={`Inbound ${group.relType} (${group.items.length})`}
                    columns={adjacencyColumns}
                    rows={group.items}
                    getRowKey={(row) => row.key}
                    emptyMessage={`No inbound ${group.relType} Relations exist.`}
                  />
                ))
              )}
            </CardContent>
          </Card>

          {transitGroups.length > 0 ? (
            <Card
              aria-label="Second-hop transit relations"
              className="overflow-hidden py-0"
            >
              <CardHeader className="border-b border-border py-4">
                <CardTitle className="text-base">
                  2-Hop Transit Connections
                </CardTitle>
                <CardDescription>
                  Indirect neighbors within two hops
                </CardDescription>
              </CardHeader>
              <CardContent className="p-0">
                {transitGroups.map((group) => (
                  <HairlineTable
                    key={`hop2-group-${group.relType}`}
                    caption={`2-hop ${group.relType} (${group.items.length})`}
                    columns={adjacencyColumns}
                    rows={group.items}
                    getRowKey={(row) => row.key}
                    emptyMessage={`No 2-hop ${group.relType} Relations exist.`}
                  />
                ))}
              </CardContent>
            </Card>
          ) : null}
        </div>
      )}
    </div>
  );

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <Button variant="secondary" compact onClick={onBack}>
              <IconArrowLeft
                stroke={1.6}
                className="size-3.5"
                aria-hidden="true"
              />
              <span>Back to Entity</span>
            </Button>
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              Topology &amp; Relations
            </h1>
            <Badge variant="secondary">{`${rootMeta.singular} · ${rootLabel}`}</Badge>
            <Badge variant="outline">
              {`${totalEntities} Objects · ${totalRelations} Links`}
            </Badge>
          </div>
          <span className="marrow-sr-only sr-only">
            {`${rootKindId} · ${rootEntityId} · ${branch.snapshot_id}`}
          </span>
        </div>

        <div
          className="flex items-center gap-1.5"
          role="group"
          aria-label="Neighborhood hop bound"
        >
          <Button
            variant={boundedHops === 1 ? "primary" : "secondary"}
            compact
            aria-pressed={boundedHops === 1}
            onClick={() => setHopLimit(1)}
          >
            1 hop
          </Button>
          <Button
            variant={boundedHops === 2 ? "primary" : "secondary"}
            compact
            aria-pressed={boundedHops === 2}
            onClick={() => setHopLimit(2)}
          >
            2 hops
          </Button>
        </div>
      </div>

      {topologyTabMounts.length > 0 ? (
        <div className="space-y-4">
          <div
            className="inline-flex flex-wrap items-center gap-1 rounded-lg bg-muted p-1"
            role="tablist"
            aria-label="Topology and relation views"
          >
            <button
              id={`${tabIdPrefix}-tab-host`}
              type="button"
              role="tab"
              className={cn(
                "inline-flex h-8 items-center gap-2 rounded-md px-3 text-xs font-medium transition-colors",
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
              <span>Relation Inspector</span>
            </button>
            {topologyTabMounts.map((mount, idx) => {
              const tabKey = getTabKey(mount.plugin.id, idx);
              const isSelected = activeTabKey === tabKey;
              return (
                <button
                  key={tabKey}
                  id={`${tabIdPrefix}-tab-${idx}`}
                  type="button"
                  role="tab"
                  className={cn(
                    "inline-flex h-8 items-center gap-2 rounded-md px-3 text-xs font-medium transition-colors",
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
                  <Badge variant="outline" className="font-mono text-[10px]">
                    {mount.plugin.id}
                  </Badge>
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
                targetEntity={rootTargetWire}
                principalCanWrite={principalCanWrite ?? false}
                tokenSync={tokenSync}
                onProposeMutation={onProposeMutation}
                onNavigate={onExtensionNavigate}
              />
            ) : (
              hostInspectorBody
            )}
          </div>
        </div>
      ) : (
        hostInspectorBody
      )}
    </div>
  );
}
