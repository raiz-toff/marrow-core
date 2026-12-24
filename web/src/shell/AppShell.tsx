import { useCallback, useEffect, useMemo, useState } from "react";
import {
  Button,
  CommandBar,
  StatusDot,
  Surface,
  type CommandItem,
} from "@marrow/ui-primitives";
import {
  clearBearerToken,
  fetchBootstrap,
  getEntity,
  hasBearerToken,
  listBranches,
  listDrift,
  listKinds,
  onAuthInvalidated,
} from "../api/client";
import { MarrowApiError, formatApiError } from "../api/errors";
import { resetThemeOverride } from "../api/themeGuard";
import type {
  BootstrapPlugin,
  DriftListPage,
  DriftRecord,
  EntityRecord,
  FieldDescriptor,
  KindDescriptor,
  PluginSlot,
  SchemaKindRecord,
  UIBootstrapPayload,
} from "../api/types";
import {
  DeclarativeWorkerHost,
  IframeSandboxHost,
  MutationProposalSheet,
  TokenSyncService,
  resolveTierASlotMounts,
  resolveTierBSlotMounts,
  type ActiveBranchContextWire,
  type PendingMutationProposal,
} from "../extensions";
import { AdoptDriftDrawer } from "../views/AdoptDriftDrawer";
import { BranchDiffView } from "../views/BranchDiffView";
import { DriftInboxView } from "../views/DriftInboxView";
import { EntityDetailView } from "../views/EntityDetailView";
import { ListView } from "../views/ListView";
import { ProvenanceRevertDrawer } from "../views/ProvenanceRevertDrawer";
import { RelationInspectorView } from "../views/RelationInspectorView";
import { TypedFormDrawer } from "../views/TypedFormDrawer";
import { AuthGate } from "./AuthGate";
import { BranchSwitcher } from "./BranchSwitcher";
import { KeyboardRouter, type ShellViewId } from "./KeyboardRouter";
import { StatusBanner } from "./StatusBanner";
import { ActiveBranchProvider, useActiveBranch } from "./useActiveBranch";

type EntitiesSubView =
  | { mode: "list" }
  | { mode: "detail"; entity: EntityRecord }
  | {
      mode: "relations";
      rootKindId: string;
      rootEntityId: string;
      previousEntity: EntityRecord | null;
    };

interface TypedFormState {
  kind: KindDescriptor;
  existingEntity: EntityRecord | null;
  lockedJoinField: { field: string; entityId: string } | null;
}

interface RailKindEntry {
  kindId: string;
  packId: string;
  displayName: string;
  storageEpoch: number;
}

const RESERVED_SYSTEM_COLUMNS = new Set([
  "entity_id",
  "branch_id",
  "namespace_id",
  "sys_range",
]);

function synthesizeKindDescriptor(record: SchemaKindRecord): KindDescriptor {
  const specSet = new Set(
    record.spec_columns.filter((col) => !RESERVED_SYSTEM_COLUMNS.has(col)),
  );
  const obsSet = new Set(
    record.obs_columns.filter((col) => !RESERVED_SYSTEM_COLUMNS.has(col)),
  );
  const allCols = Array.from(new Set([...specSet, ...obsSet]));
  const fields: FieldDescriptor[] = allCols.map((col) => {
    const inSpec = specSet.has(col);
    const inObs = obsSet.has(col);
    if (inSpec && inObs) {
      return { name: col, type: "string", plane: "paired" };
    }
    if (inObs) {
      return {
        name: col,
        type: "string",
        plane: "observed",
        untrusted_observed: true,
      };
    }
    return { name: col, type: "string", plane: "intended" };
  });

  return {
    kind_id: record.kind_id,
    pack_id: record.pack_id,
    name: record.kind_name,
    storage_epoch: record.storage_epoch,
    fields,
  };
}

function ShellWorkspace({
  onSignOut,
}: {
  onSignOut: (code?: string, message?: string) => void;
}) {
  const { branches, activeBranchId, activeBranch, selectBranch, setBranches } =
    useActiveBranch();

  const [tokenSync] = useState<TokenSyncService>(() => new TokenSyncService());
  const [contextTracker, setContextTracker] = useState<{
    branchId: number;
    snapshotId: string;
    epoch: number;
  }>(() => ({
    branchId: activeBranchId,
    snapshotId: activeBranch.snapshot_id,
    epoch: 1,
  }));

  let contextEpoch = contextTracker.epoch;
  if (
    contextTracker.branchId !== activeBranchId ||
    contextTracker.snapshotId !== activeBranch.snapshot_id
  ) {
    contextEpoch = contextTracker.epoch + 1;
    setContextTracker({
      branchId: activeBranchId,
      snapshotId: activeBranch.snapshot_id,
      epoch: contextEpoch,
    });
  }

  const [bootstrap, setBootstrap] = useState<UIBootstrapPayload | null>(null);
  const [kinds, setKinds] = useState<ReadonlyArray<SchemaKindRecord>>([]);
  const [selectedKindId, setSelectedKindId] = useState<string>("");
  const [activeView, setActiveView] = useState<ShellViewId>("entities");
  const [activeExtensionPageKey, setActiveExtensionPageKey] = useState<
    string | null
  >(null);
  const [activePaletteAction, setActivePaletteAction] = useState<{
    plugin: BootstrapPlugin;
    slot: PluginSlot;
  } | null>(null);
  const [entitiesSubView, setEntitiesSubView] = useState<EntitiesSubView>({
    mode: "list",
  });

  const [driftPage, setDriftPage] = useState<DriftListPage | null>(null);
  const [selectedRowIndex, setSelectedRowIndex] = useState<number>(0);

  const [typedFormState, setTypedFormState] = useState<TypedFormState | null>(
    null,
  );
  const [adoptDriftRecords, setAdoptDriftRecords] =
    useState<ReadonlyArray<DriftRecord> | null>(null);
  const [provenanceOpen, setProvenanceOpen] = useState<boolean>(false);
  const [pendingExtensionProposal, setPendingExtensionProposal] =
    useState<PendingMutationProposal | null>(null);

  const [commandBarOpen, setCommandBarOpen] = useState<boolean>(false);
  const [bannerError, setBannerError] = useState<{
    code: string;
    message: string;
  } | null>(null);
  const [loading, setLoading] = useState<boolean>(false);
  const [refreshTick, setRefreshTick] = useState<number>(0);

  const handleApiFailure = useCallback((err: unknown) => {
    if (err instanceof MarrowApiError) {
      if (err.status === 401 || err.code === "PRINCIPAL_REVOKED") {
        return;
      }
      setBannerError({ code: err.code, message: err.userMessage });
      return;
    }
    setBannerError({
      code: "CLIENT_ERROR",
      message:
        "CLIENT_ERROR: The host view encountered an unexpected failure. Refresh the active view.",
    });
  }, []);

  useEffect(() => {
    let cancelled = false;

    async function loadShellMetadata(): Promise<void> {
      setLoading(true);
      try {
        const [bootData, branchList, kindList] = await Promise.all([
          fetchBootstrap(),
          listBranches(),
          listKinds(),
        ]);
        if (cancelled) {
          return;
        }
        setBootstrap(bootData);
        tokenSync.applyAndBroadcast(bootData.theme);
        setBranches(branchList);
        setKinds(kindList);
        setSelectedKindId((prev) => {
          const bootKinds = bootData.kinds ?? [];
          const knownIds = new Set<string>([
            ...bootKinds.map((item) => item.kind_id),
            ...kindList.map((item) => item.kind_id),
          ]);
          if (prev.length > 0 && knownIds.has(prev)) {
            return prev;
          }
          const firstBoot = bootKinds[0];
          if (firstBoot !== undefined) {
            return firstBoot.kind_id;
          }
          const firstKind = kindList[0];
          return firstKind !== undefined ? firstKind.kind_id : "";
        });
        setBannerError(null);
      } catch (err) {
        if (!cancelled) {
          handleApiFailure(err);
        }
      } finally {
        if (!cancelled) {
          setLoading(false);
        }
      }
    }

    void loadShellMetadata();
    return () => {
      cancelled = true;
    };
  }, [setBranches, handleApiFailure, refreshTick, tokenSync]);

  useEffect(() => {
    let cancelled = false;

    async function loadDriftData(): Promise<void> {
      try {
        const page = await listDrift(activeBranchId);
        if (!cancelled) {
          setDriftPage(page);
        }
      } catch (err) {
        if (!cancelled && activeView === "drift") {
          handleApiFailure(err);
        }
      }
    }

    void loadDriftData();
    return () => {
      cancelled = true;
    };
  }, [activeBranchId, activeView, refreshTick, handleApiFailure]);

  const detailTargetKey =
    entitiesSubView.mode === "detail"
      ? `${entitiesSubView.entity.kind_id}\u0000${entitiesSubView.entity.entity_id}`
      : null;

  useEffect(() => {
    if (detailTargetKey === null) {
      return;
    }
    const sep = detailTargetKey.indexOf("\u0000");
    if (sep <= 0) {
      return;
    }
    const kindId = detailTargetKey.slice(0, sep);
    const entityId = detailTargetKey.slice(sep + 1);
    let cancelled = false;

    async function syncInspectedEntity(): Promise<void> {
      try {
        const refreshed = await getEntity(activeBranchId, kindId, entityId);
        if (!cancelled) {
          setEntitiesSubView((current) =>
            current.mode === "detail" &&
            current.entity.kind_id === kindId &&
            current.entity.entity_id === entityId
              ? { mode: "detail", entity: refreshed }
              : current,
          );
        }
      } catch (err) {
        if (cancelled) {
          return;
        }
        if (err instanceof MarrowApiError && err.status === 404) {
          setEntitiesSubView((current) =>
            current.mode === "detail" &&
            current.entity.kind_id === kindId &&
            current.entity.entity_id === entityId
              ? { mode: "list" }
              : current,
          );
          return;
        }
        handleApiFailure(err);
      }
    }

    void syncInspectedEntity();
    return () => {
      cancelled = true;
    };
  }, [activeBranchId, refreshTick, detailTargetKey, handleApiFailure]);

  const allKindDescriptors = useMemo<ReadonlyArray<KindDescriptor>>(() => {
    const schemaById = new Map<string, SchemaKindRecord>();
    for (const item of kinds) {
      schemaById.set(item.kind_id, item);
    }

    const merged: KindDescriptor[] = [];
    const seen = new Set<string>();

    for (const descriptor of bootstrap?.kinds ?? []) {
      seen.add(descriptor.kind_id);
      const schemaRec = schemaById.get(descriptor.kind_id);
      if (
        descriptor.storage_epoch === undefined &&
        schemaRec !== undefined
      ) {
        merged.push({
          ...descriptor,
          storage_epoch: schemaRec.storage_epoch,
        });
      } else {
        merged.push(descriptor);
      }
    }

    for (const record of kinds) {
      if (!seen.has(record.kind_id)) {
        seen.add(record.kind_id);
        merged.push(synthesizeKindDescriptor(record));
      }
    }

    return merged;
  }, [bootstrap, kinds]);

  const kindDescriptorById = useMemo(() => {
    const map = new Map<string, KindDescriptor>();
    for (const descriptor of allKindDescriptors) {
      map.set(descriptor.kind_id, descriptor);
    }
    return map;
  }, [allKindDescriptors]);

  const activeFallbackKind = useMemo(
    () => kinds.find((item) => item.kind_id === selectedKindId) ?? null,
    [kinds, selectedKindId],
  );

  const activeKindDescriptor = useMemo(
    () => kindDescriptorById.get(selectedKindId) ?? null,
    [kindDescriptorById, selectedKindId],
  );

  const railKindsByPack = useMemo(() => {
    const grouped = new Map<string, RailKindEntry[]>();
    for (const descriptor of allKindDescriptors) {
      const entry: RailKindEntry = {
        kindId: descriptor.kind_id,
        packId: descriptor.pack_id,
        displayName: descriptor.name,
        storageEpoch: descriptor.storage_epoch ?? 1,
      };
      const bucket = grouped.get(entry.packId);
      if (bucket !== undefined) {
        bucket.push(entry);
      } else {
        grouped.set(entry.packId, [entry]);
      }
    }
    return Array.from(grouped.entries()).sort(([a], [b]) =>
      a.localeCompare(b),
    );
  }, [allKindDescriptors]);

  const driftRows = driftPage?.items ?? [];
  const principal = bootstrap?.principal;
  const activePlugins = useMemo(
    () => bootstrap?.plugins ?? [],
    [bootstrap?.plugins],
  );

  const principalCanWrite =
    activeBranch.branch_id !== 0 &&
    (activeBranch.status === "open" ||
      activeBranch.status === "conflict_requires_rebase");

  const activeBranchWire = useMemo<ActiveBranchContextWire>(
    () => ({
      branch_id: activeBranch.branch_id,
      branch_name: activeBranch.name,
      snapshot_id: activeBranch.snapshot_id,
      snapshot_seq:
        activeBranch.head_snapshot_seq ?? activeBranch.last_snapshot_seq,
      mode: principalCanWrite ? "branch_write" : "read_only",
      can_mutate_main: false,
    }),
    [activeBranch, principalCanWrite],
  );

  const fullPageMounts = useMemo(
    () =>
      activePlugins.length > 0
        ? resolveTierBSlotMounts(activePlugins, "app.full_page")
        : [],
    [activePlugins],
  );

  const paletteActionMounts = useMemo(
    () =>
      activePlugins.length > 0
        ? resolveTierASlotMounts(activePlugins, "command.palette_action")
        : [],
    [activePlugins],
  );

  const activeFullPageMount = useMemo(() => {
    if (activeExtensionPageKey === null) {
      return null;
    }
    const idx = fullPageMounts.findIndex(
      (mount, index) =>
        `${mount.plugin.id}::${index}` === activeExtensionPageKey,
    );
    return idx >= 0 ? (fullPageMounts[idx] ?? null) : null;
  }, [activeExtensionPageKey, fullPageMounts]);

  const dismissPendingExtensionProposal = useCallback(() => {
    setPendingExtensionProposal((current) => {
      if (current !== null) {
        current.rejectProposal({
          code: "OPERATOR_REJECTED",
          message:
            "OPERATOR_REJECTED: The operator rejected the proposed Mutation.",
        });
      }
      return null;
    });
  }, []);

  const navigateToView = useCallback((view: ShellViewId) => {
    setActiveExtensionPageKey(null);
    setActiveView(view);
    setSelectedRowIndex(0);
    if (view === "entities") {
      setEntitiesSubView({ mode: "list" });
    }
  }, []);

  const openEntityDetail = useCallback(
    (seed: EntityRecord | { kind_id: string; entity_id: string }) => {
      setActiveExtensionPageKey(null);
      setSelectedKindId(seed.kind_id);
      setActiveView("entities");
      if ("intended" in seed) {
        setEntitiesSubView({ mode: "detail", entity: seed });
        return;
      }
      void (async () => {
        try {
          const full = await getEntity(
            activeBranchId,
            seed.kind_id,
            seed.entity_id,
          );
          setEntitiesSubView({ mode: "detail", entity: full });
        } catch (err) {
          handleApiFailure(err);
        }
      })();
    },
    [activeBranchId, handleApiFailure],
  );

  const handleExtensionNavigate = useCallback(
    (target: {
      route: "entity" | "branch" | "drift";
      id: string;
      kindId?: string;
    }) => {
      if (target.route === "drift") {
        navigateToView("drift");
        return;
      }
      if (target.route === "branch") {
        const parsedBranchId = Number(target.id);
        if (Number.isSafeInteger(parsedBranchId) && parsedBranchId >= 0) {
          selectBranch(parsedBranchId);
        }
        navigateToView("branches");
        return;
      }
      const targetKind = target.kindId ?? selectedKindId;
      if (targetKind.length > 0 && target.id.trim().length > 0) {
        openEntityDetail({ kind_id: targetKind, entity_id: target.id.trim() });
      }
    },
    [navigateToView, selectBranch, selectedKindId, openEntityDetail],
  );

  const openExtensionProposalSheet = useCallback(
    (proposal: PendingMutationProposal) => {
      setTypedFormState(null);
      setAdoptDriftRecords(null);
      setProvenanceOpen(false);
      setPendingExtensionProposal((current) => {
        if (current !== null && current !== proposal) {
          current.rejectProposal({
            code: "OPERATOR_REJECTED",
            message:
              "OPERATOR_REJECTED: Another Mutation confirmation modal replaced this request.",
          });
        }
        return proposal;
      });
    },
    [],
  );

  const openCreateEntityDrawer = useCallback(
    (kind: KindDescriptor) => {
      dismissPendingExtensionProposal();
      setAdoptDriftRecords(null);
      setProvenanceOpen(false);
      setTypedFormState({
        kind,
        existingEntity: null,
        lockedJoinField: null,
      });
    },
    [dismissPendingExtensionProposal],
  );

  const openEditEntityDrawer = useCallback(
    (kind: KindDescriptor, entity: EntityRecord) => {
      dismissPendingExtensionProposal();
      setAdoptDriftRecords(null);
      setProvenanceOpen(false);
      setTypedFormState({
        kind,
        existingEntity: entity,
        lockedJoinField: null,
      });
    },
    [dismissPendingExtensionProposal],
  );

  const openEditSidecarDrawer = useCallback(
    (
      aspectKind: KindDescriptor,
      existing: EntityRecord | null,
      lockedJoin: { field: string; entityId: string },
    ) => {
      dismissPendingExtensionProposal();
      setAdoptDriftRecords(null);
      setProvenanceOpen(false);
      setTypedFormState({
        kind: aspectKind,
        existingEntity: existing,
        lockedJoinField: lockedJoin,
      });
    },
    [dismissPendingExtensionProposal],
  );

  const openAdoptDriftDrawer = useCallback(
    (records: ReadonlyArray<DriftRecord>) => {
      if (records.length === 0) {
        return;
      }
      dismissPendingExtensionProposal();
      setTypedFormState(null);
      setProvenanceOpen(false);
      setAdoptDriftRecords(records);
    },
    [dismissPendingExtensionProposal],
  );

  const openProvenanceDrawer = useCallback(() => {
    dismissPendingExtensionProposal();
    setTypedFormState(null);
    setAdoptDriftRecords(null);
    setProvenanceOpen(true);
  }, [dismissPendingExtensionProposal]);

  const anyDrawerOpen =
    typedFormState !== null ||
    adoptDriftRecords !== null ||
    provenanceOpen ||
    pendingExtensionProposal !== null;

  const handleCloseDrawer = useCallback(() => {
    if (pendingExtensionProposal !== null) {
      dismissPendingExtensionProposal();
      return;
    }
    if (typedFormState !== null) {
      setTypedFormState(null);
      return;
    }
    if (adoptDriftRecords !== null) {
      setAdoptDriftRecords(null);
      return;
    }
    if (provenanceOpen) {
      setProvenanceOpen(false);
    }
  }, [
    pendingExtensionProposal,
    dismissPendingExtensionProposal,
    typedFormState,
    adoptDriftRecords,
    provenanceOpen,
  ]);

  const handleMoveRow = useCallback(
    (delta: 1 | -1) => {
      const renderedRows =
        typeof document !== "undefined"
          ? document.querySelectorAll(
              ".marrow-main tbody tr.marrow-table__row--interactive",
            ).length
          : 0;
      const fallbackCount =
        activeView === "drift"
          ? driftRows.length
          : activeView === "branches"
            ? branches.length
            : 0;
      const totalRows = renderedRows > 0 ? renderedRows : fallbackCount;
      if (totalRows <= 0) {
        return;
      }
      setSelectedRowIndex((prev) => {
        const next = prev + delta;
        if (next < 0) {
          return 0;
        }
        if (next >= totalRows) {
          return totalRows - 1;
        }
        return next;
      });
    },
    [activeView, driftRows.length, branches.length],
  );

  const handleActivateRow = useCallback(() => {
    if (typeof document !== "undefined") {
      const activeRowEl =
        document.activeElement instanceof Element
          ? document.activeElement.closest('tr[data-selected="true"]')
          : null;
      if (activeRowEl !== null) {
        return;
      }
      const selectedRowEl = document.querySelector(
        '.marrow-main tbody tr[data-selected="true"]',
      );
      if (selectedRowEl !== null) {
        selectedRowEl.dispatchEvent(
          new MouseEvent("dblclick", { bubbles: true, cancelable: true }),
        );
        return;
      }
    }

    if (activeView === "drift") {
      const row = driftRows[selectedRowIndex];
      if (row !== undefined) {
        openEntityDetail({ kind_id: row.kind_id, entity_id: row.entity_id });
      }
      return;
    }

    if (activeView === "branches" && activeBranchId === 0) {
      const row = branches[selectedRowIndex];
      if (row !== undefined) {
        selectBranch(row.branch_id);
      }
    }
  }, [
    activeView,
    activeBranchId,
    driftRows,
    branches,
    selectedRowIndex,
    openEntityDetail,
    selectBranch,
  ]);

  const commandItems = useMemo<ReadonlyArray<CommandItem>>(() => {
    const items: CommandItem[] = [
      {
        id: "nav-drift",
        group: "Navigation",
        label: "Drift Inbox",
        meta: `${driftRows.length} open on ${activeBranch.name}`,
        shortcut: "g d",
        onSelect: () => {
          navigateToView("drift");
          setCommandBarOpen(false);
        },
      },
      {
        id: "nav-branches",
        group: "Navigation",
        label: "Branches and Diff",
        meta: `Active: ${activeBranch.name} (${activeBranch.snapshot_id})`,
        shortcut: "g b",
        onSelect: () => {
          navigateToView("branches");
          setCommandBarOpen(false);
        },
      },
      {
        id: "nav-entities",
        group: "Navigation",
        label: "Active Entity List",
        meta:
          activeKindDescriptor !== null
            ? activeKindDescriptor.kind_id
            : "Schema Kinds",
        shortcut: "g l",
        onSelect: () => {
          navigateToView("entities");
          setCommandBarOpen(false);
        },
      },
      {
        id: "op-provenance",
        group: "Navigation",
        label: "Provenance and Stage Revert",
        meta: `Branch ${activeBranch.name} (${activeBranch.snapshot_id})`,
        onSelect: () => {
          setCommandBarOpen(false);
          openProvenanceDrawer();
        },
      },
    ];

    if (activeKindDescriptor !== null) {
      items.push({
        id: `op-create-${activeKindDescriptor.kind_id}`,
        group: "Navigation",
        label: `Create ${activeKindDescriptor.kind_id} Entity`,
        meta: `Stage on ${activeBranch.branch_id === 0 ? "new Branch" : activeBranch.name}`,
        onSelect: () => {
          setCommandBarOpen(false);
          openCreateEntityDrawer(activeKindDescriptor);
        },
      });
    }

    if (driftRows.length > 0) {
      items.push({
        id: "op-adopt-all-drift",
        group: "Navigation",
        label: "Adopt Observed into Branch",
        meta: `${driftRows.length} open Drift records on ${activeBranch.name}`,
        onSelect: () => {
          setCommandBarOpen(false);
          openAdoptDriftDrawer(driftRows);
        },
      });
    }

    fullPageMounts.forEach((mount, idx) => {
      items.push({
        id: `ext-fullpage-${mount.plugin.id}-${idx}`,
        group: "Navigation",
        label: mount.slot.label ?? mount.plugin.id,
        meta: `Extension · ${mount.plugin.id}`,
        onSelect: () => {
          setActiveExtensionPageKey(`${mount.plugin.id}::${idx}`);
          setCommandBarOpen(false);
        },
      });
    });

    paletteActionMounts.forEach((mount, idx) => {
      items.push({
        id: `ext-palette-${mount.plugin.id}-${idx}`,
        group: "Navigation",
        label: mount.slot.label ?? mount.plugin.id,
        meta: `Extension · ${mount.plugin.id}`,
        onSelect: () => {
          setActivePaletteAction({
            plugin: mount.plugin,
            slot: mount.slot,
          });
          setCommandBarOpen(false);
        },
      });
    });

    for (const descriptor of allKindDescriptors) {
      items.push({
        id: `kind-${descriptor.kind_id}`,
        group: "Schema Kinds",
        label: descriptor.kind_id,
        meta: `Pack ${descriptor.pack_id} · Epoch ${descriptor.storage_epoch ?? 1}`,
        onSelect: () => {
          setSelectedKindId(descriptor.kind_id);
          navigateToView("entities");
          setCommandBarOpen(false);
        },
      });
    }

    for (const branch of branches) {
      items.push({
        id: `branch-${branch.branch_id}`,
        group: "Branches",
        label: branch.name,
        meta: `${branch.snapshot_id} · ${branch.status}`,
        onSelect: () => {
          selectBranch(branch.branch_id);
          setCommandBarOpen(false);
        },
      });
    }

    return items;
  }, [
    driftRows,
    activeBranch,
    activeKindDescriptor,
    allKindDescriptors,
    branches,
    fullPageMounts,
    paletteActionMounts,
    navigateToView,
    openProvenanceDrawer,
    openCreateEntityDrawer,
    openAdoptDriftDrawer,
    selectBranch,
  ]);

  const disabledOverlayNotice =
    bootstrap !== null && bootstrap.disabled.length > 0
      ? bootstrap.disabled[0]
      : undefined;

  const activeDetailKind =
    entitiesSubView.mode === "detail"
      ? (kindDescriptorById.get(entitiesSubView.entity.kind_id) ?? null)
      : null;

  return (
    <KeyboardRouter
      commandBarOpen={commandBarOpen}
      drawerOpen={anyDrawerOpen}
      onToggleCommandBar={() => setCommandBarOpen((open) => !open)}
      onCloseCommandBar={() => setCommandBarOpen(false)}
      onCloseDrawer={handleCloseDrawer}
      onNavigate={navigateToView}
      onMoveRow={handleMoveRow}
      onActivateRow={handleActivateRow}
      onQuickSearch={() => setCommandBarOpen(true)}
    >
      <div className="marrow-shell">
        <Surface
          as="header"
          border="bottom"
          padded={false}
          className="marrow-topbar"
          aria-label="Host Shell Toolbar"
        >
          <div className="marrow-topbar-group">
            <span className="marrow-brand">
              Marrow
              <span className="marrow-brand-tag">
                {bootstrap?.layers[0] ?? "core"}
              </span>
            </span>
            <BranchSwitcher />
          </div>

          <div className="marrow-topbar-group">
            <Button
              type="button"
              variant="secondary"
              compact
              onClick={openProvenanceDrawer}
            >
              Provenance
            </Button>
            <Button
              type="button"
              variant="ghost"
              compact
              disabled={loading}
              onClick={() => setRefreshTick((t) => t + 1)}
            >
              Refresh
            </Button>
            <Button
              type="button"
              variant="secondary"
              compact
              aria-label="Open Command Bar"
              onClick={() => setCommandBarOpen(true)}
            >
              Command Bar <span className="marrow-kbd-hint">Cmd+K</span>
            </Button>
            <Button
              type="button"
              variant="ghost"
              compact
              onClick={() => {
                clearBearerToken();
                resetThemeOverride();
                onSignOut();
              }}
            >
              Sign Out
            </Button>
          </div>
        </Surface>

        <div className="marrow-workspace">
          <Surface
            as="aside"
            border="right"
            padded={false}
            className="marrow-rail"
            aria-label="Blueprint Navigation Rail"
          >
            <div className="marrow-rail-section">
              <p className="marrow-rail-heading">Workspace</p>
              <button
                type="button"
                className="marrow-rail-item"
                aria-current={
                  activeFullPageMount === null && activeView === "drift"
                    ? "page"
                    : undefined
                }
                onClick={() => navigateToView("drift")}
              >
                <span>Drift Inbox</span>
                <StatusDot
                  status={driftRows.length > 0 ? "drift" : "ok"}
                  label={
                    driftRows.length > 0
                      ? `${driftRows.length} Drift`
                      : "In sync"
                  }
                  mono={driftRows.length > 0}
                />
              </button>
              <button
                type="button"
                className="marrow-rail-item"
                aria-current={
                  activeFullPageMount === null && activeView === "branches"
                    ? "page"
                    : undefined
                }
                onClick={() => navigateToView("branches")}
              >
                <span>Branches</span>
                <span className="marrow-kbd-hint">{branches.length}</span>
              </button>
            </div>

            <div className="marrow-rail-section">
              <p className="marrow-rail-heading">Schema Packs</p>
              {railKindsByPack.length === 0 ? (
                <p className="marrow-pack-empty">
                  No active Schema Packs exist.
                </p>
              ) : (
                railKindsByPack.map(([packId, packKinds]) => (
                  <details key={packId} className="marrow-pack-group" open>
                    <summary className="marrow-pack-summary">
                      <span>{packId}</span>
                      <span className="marrow-kbd-hint">
                        {packKinds.length}
                      </span>
                    </summary>
                    <div className="marrow-pack-kinds">
                      {packKinds.map((entry) => {
                        const isCurrent =
                          activeFullPageMount === null &&
                          activeView === "entities" &&
                          selectedKindId === entry.kindId;
                        return (
                          <button
                            key={entry.kindId}
                            type="button"
                            className="marrow-rail-item"
                            aria-current={isCurrent ? "page" : undefined}
                            onClick={() => {
                              setSelectedKindId(entry.kindId);
                              navigateToView("entities");
                            }}
                          >
                            <span>{entry.displayName}</span>
                            <span className="marrow-kbd-hint">
                              e{entry.storageEpoch}
                            </span>
                          </button>
                        );
                      })}
                    </div>
                  </details>
                ))
              )}
            </div>

            {fullPageMounts.length > 0 ? (
              <div className="marrow-rail-section">
                <p className="marrow-rail-heading">Extensions</p>
                {fullPageMounts.map((mount, idx) => {
                  const pageKey = `${mount.plugin.id}::${idx}`;
                  const isCurrent =
                    activeFullPageMount !== null &&
                    activeExtensionPageKey === pageKey;
                  return (
                    <button
                      key={pageKey}
                      type="button"
                      className="marrow-rail-item"
                      aria-current={isCurrent ? "page" : undefined}
                      onClick={() => setActiveExtensionPageKey(pageKey)}
                    >
                      <span>{mount.slot.label ?? mount.plugin.id}</span>
                      <span className="marrow-kbd-hint">
                        {mount.plugin.version}
                      </span>
                    </button>
                  );
                })}
              </div>
            ) : null}
          </Surface>

          <Surface
            as="main"
            border="none"
            padded={false}
            className="marrow-main"
            aria-label="Active Workspace View"
          >
            {bannerError !== null && (
              <StatusBanner
                tone="error"
                code={bannerError.code}
                message={bannerError.message}
                actionLabel="Retry"
                onAction={() => setRefreshTick((t) => t + 1)}
                onDismiss={() => setBannerError(null)}
              />
            )}

            {disabledOverlayNotice !== undefined && (
              <StatusBanner
                tone="drift"
                code={disabledOverlayNotice.reason}
                message={`${disabledOverlayNotice.reason}: Overlay skipped ${disabledOverlayNotice.kind} ${disabledOverlayNotice.id} from ${disabledOverlayNotice.source}. Inspect overlay YAML configuration.`}
              />
            )}

            {activePaletteAction !== null && (
              <Surface
                as="section"
                border="bottom"
                padded
                aria-label="Extension command action"
              >
                <div className="marrow-view-toolbar">
                  <div className="marrow-view-toolbar-group">
                    <span className="marrow-section-title">
                      {activePaletteAction.slot.label ??
                        activePaletteAction.plugin.id}
                    </span>
                    <span className="marrow-code-uri">
                      {`${activePaletteAction.plugin.id}@${activePaletteAction.plugin.version}`}
                    </span>
                  </div>
                  <Button
                    variant="ghost"
                    compact
                    onClick={() => setActivePaletteAction(null)}
                  >
                    Dismiss Action
                  </Button>
                </div>
                <DeclarativeWorkerHost
                  plugin={activePaletteAction.plugin}
                  slot={activePaletteAction.slot}
                  contextEpoch={contextEpoch}
                  branch={activeBranchWire}
                  renderPayload={{
                    slot_id: "command.palette_action",
                    selected_kind_id: selectedKindId,
                  }}
                  principalCanWrite={principalCanWrite}
                  tokenSync={tokenSync}
                  onProposeMutation={openExtensionProposalSheet}
                  onNavigate={handleExtensionNavigate}
                />
              </Surface>
            )}

            {activeFullPageMount !== null && (
              <section
                className="marrow-view-pane"
                aria-label={`Extension Page ${activeFullPageMount.slot.label ?? activeFullPageMount.plugin.id}`}
              >
                <div className="marrow-view-toolbar">
                  <div className="marrow-view-toolbar-group">
                    <h2 className="marrow-view-title">
                      {activeFullPageMount.slot.label ??
                        activeFullPageMount.plugin.id}
                    </h2>
                    <span className="marrow-code-uri">
                      {`${activeFullPageMount.plugin.id}@${activeFullPageMount.plugin.version}`}
                    </span>
                    <span className="marrow-code-uri">
                      {activeBranch.snapshot_id}
                    </span>
                  </div>
                  <div className="marrow-view-toolbar-group">
                    <Button
                      variant="secondary"
                      compact
                      onClick={() => navigateToView("entities")}
                    >
                      Back to Entities
                    </Button>
                  </div>
                </div>
                <IframeSandboxHost
                  plugin={activeFullPageMount.plugin}
                  slot={activeFullPageMount.slot}
                  contextEpoch={contextEpoch}
                  branch={activeBranchWire}
                  principalCanWrite={principalCanWrite}
                  tokenSync={tokenSync}
                  onProposeMutation={openExtensionProposalSheet}
                  onNavigate={handleExtensionNavigate}
                />
              </section>
            )}

            {activeFullPageMount === null &&
              activeView === "entities" &&
              entitiesSubView.mode === "list" && (
                <ListView
                  branch={activeBranch}
                  kind={activeKindDescriptor}
                  fallbackKind={activeFallbackKind}
                  viewOverride={
                    selectedKindId.length > 0
                      ? bootstrap?.views.kinds?.[selectedKindId]
                      : undefined
                  }
                  driftItems={driftRows}
                  selectedRowIndex={selectedRowIndex}
                  onSelectRowIndex={(idx) => setSelectedRowIndex(idx)}
                  onInspectEntity={(entity) => openEntityDetail(entity)}
                  onCreateEntity={(kind) => openCreateEntityDrawer(kind)}
                  onError={handleApiFailure}
                  refreshTick={refreshTick}
                  plugins={activePlugins}
                  contextEpoch={contextEpoch}
                  tokenSync={tokenSync}
                  principalCanWrite={principalCanWrite}
                  onProposeMutation={openExtensionProposalSheet}
                  onExtensionNavigate={handleExtensionNavigate}
                />
              )}

            {activeFullPageMount === null &&
              activeView === "entities" &&
              entitiesSubView.mode === "detail" && (
                <EntityDetailView
                  branch={activeBranch}
                  entity={entitiesSubView.entity}
                  kind={activeDetailKind}
                  allKinds={allKindDescriptors}
                  viewOverride={
                    bootstrap?.views.kinds?.[entitiesSubView.entity.kind_id]
                  }
                  driftItems={driftRows}
                  principal={principal}
                  onBackToList={() => {
                    setEntitiesSubView({ mode: "list" });
                  }}
                  onEditEntity={(kind, entity) =>
                    openEditEntityDrawer(kind, entity)
                  }
                  onEditSidecarAspect={(aspectKind, existing, lockedJoin) =>
                    openEditSidecarDrawer(aspectKind, existing, lockedJoin)
                  }
                  onAdoptDrift={(records) => openAdoptDriftDrawer(records)}
                  onOpenRelations={(entity) => {
                    setEntitiesSubView({
                      mode: "relations",
                      rootKindId: entity.kind_id,
                      rootEntityId: entity.entity_id,
                      previousEntity: entity,
                    });
                  }}
                  onError={handleApiFailure}
                  refreshTick={refreshTick}
                  plugins={activePlugins}
                  contextEpoch={contextEpoch}
                  tokenSync={tokenSync}
                  principalCanWrite={principalCanWrite}
                  onProposeMutation={openExtensionProposalSheet}
                  onExtensionNavigate={handleExtensionNavigate}
                />
              )}

            {activeFullPageMount === null &&
              activeView === "entities" &&
              entitiesSubView.mode === "relations" && (
                <RelationInspectorView
                  branch={activeBranch}
                  rootKindId={entitiesSubView.rootKindId}
                  rootEntityId={entitiesSubView.rootEntityId}
                  viewOverride={
                    bootstrap?.views.kinds?.[entitiesSubView.rootKindId]
                  }
                  onSelectEntity={(kindId, entityId) =>
                    openEntityDetail({ kind_id: kindId, entity_id: entityId })
                  }
                  onBack={() => {
                    const prev = entitiesSubView.previousEntity;
                    if (prev !== null) {
                      setEntitiesSubView({ mode: "detail", entity: prev });
                    } else {
                      setEntitiesSubView({ mode: "list" });
                    }
                  }}
                  onError={handleApiFailure}
                  refreshTick={refreshTick}
                  plugins={activePlugins}
                  contextEpoch={contextEpoch}
                  tokenSync={tokenSync}
                  principalCanWrite={principalCanWrite}
                  onProposeMutation={openExtensionProposalSheet}
                  onExtensionNavigate={handleExtensionNavigate}
                />
              )}

            {activeFullPageMount === null && activeView === "branches" && (
              <BranchDiffView
                branch={activeBranch}
                branches={branches}
                principal={principal}
                onSelectBranch={(branchId) => selectBranch(branchId)}
                onOpenProvenance={openProvenanceDrawer}
                onMutated={() => setRefreshTick((t) => t + 1)}
                onError={handleApiFailure}
                refreshTick={refreshTick}
                plugins={activePlugins}
                contextEpoch={contextEpoch}
                tokenSync={tokenSync}
                principalCanWrite={principalCanWrite}
                onProposeMutation={openExtensionProposalSheet}
                onExtensionNavigate={handleExtensionNavigate}
              />
            )}

            {activeFullPageMount === null && activeView === "drift" && (
              <DriftInboxView
                branch={activeBranch}
                items={driftRows}
                truncated={Boolean(driftPage?.truncated)}
                selectedRowIndex={selectedRowIndex}
                onSelectRowIndex={(idx) => setSelectedRowIndex(idx)}
                onInspectEntity={(kindId, entityId) =>
                  openEntityDetail({ kind_id: kindId, entity_id: entityId })
                }
                onAdoptSelected={(records) => openAdoptDriftDrawer(records)}
              />
            )}
          </Surface>
        </div>

        <section aria-label="Workspace Drawers">
          <TypedFormDrawer
            open={typedFormState !== null}
            branch={activeBranch}
            kind={typedFormState?.kind ?? null}
            existingEntity={typedFormState?.existingEntity ?? null}
            lockedJoinField={typedFormState?.lockedJoinField ?? null}
            principal={principal}
            onClose={() => setTypedFormState(null)}
            onCommitted={(targetBranchId) => {
              setTypedFormState(null);
              selectBranch(targetBranchId);
              setRefreshTick((t) => t + 1);
            }}
          />

          <AdoptDriftDrawer
            open={adoptDriftRecords !== null}
            activeBranch={activeBranch}
            branches={branches}
            records={adoptDriftRecords ?? []}
            onClose={() => setAdoptDriftRecords(null)}
            onAdopted={(targetBranchId) => {
              setAdoptDriftRecords(null);
              selectBranch(targetBranchId);
              setRefreshTick((t) => t + 1);
            }}
          />

          <ProvenanceRevertDrawer
            open={provenanceOpen}
            branch={activeBranch}
            principal={principal}
            onClose={() => setProvenanceOpen(false)}
            onReverted={(stagingBranchId) => {
              setProvenanceOpen(false);
              selectBranch(stagingBranchId);
              setActiveView("branches");
              setRefreshTick((t) => t + 1);
            }}
          />

          <MutationProposalSheet
            proposal={pendingExtensionProposal}
            currentBranch={activeBranch}
            currentContextEpoch={contextEpoch}
            onClose={() => setPendingExtensionProposal(null)}
            onCommitted={() => {
              setPendingExtensionProposal(null);
              setRefreshTick((t) => t + 1);
            }}
          />
        </section>

        <CommandBar
          open={commandBarOpen}
          items={commandItems}
          onClose={() => setCommandBarOpen(false)}
          placeholder="Search Schema Kinds, Branches, or Drift Inbox..."
        />
      </div>
    </KeyboardRouter>
  );
}

export function AppShell() {
  const [authenticated, setAuthenticated] = useState<boolean>(() =>
    hasBearerToken(),
  );
  const [authReason, setAuthReason] = useState<{
    code?: string;
    message?: string;
  }>({});

  useEffect(() => {
    return onAuthInvalidated((code) => {
      resetThemeOverride();
      setAuthenticated(false);
      setAuthReason({
        code,
        message: formatApiError({ code }),
      });
    });
  }, []);

  if (!authenticated) {
    return (
      <AuthGate
        reasonCode={authReason.code}
        reasonMessage={authReason.message}
        onAuthenticated={() => {
          setAuthReason({});
          setAuthenticated(true);
        }}
      />
    );
  }

  return (
    <ActiveBranchProvider>
      <ShellWorkspace
        onSignOut={(code, message) => {
          setAuthenticated(false);
          setAuthReason({ code, message });
        }}
      />
    </ActiveBranchProvider>
  );
}
