import React, {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import {
  Button,
  CommandBar,
  SecretPill,
  StatusDot,
  Surface,
  type CommandItem,
} from "@marrow/ui-primitives";
import {
  clearBearerToken,
  fetchBootstrap,
  getEntity,
  getUserPreferences,
  hasActiveSession,
  listBranches,
  listDrift,
  listKinds,
  logoutSession,
  onAuthInvalidated,
  publishActiveUiContext,
  saveUserPreferences,
  setActiveNamespaceId,
  streamOutboxEvents,
} from "../api/client";
import { MarrowApiError, formatApiError } from "../api/errors";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
} from "../api/secretMask";
import { resetThemeOverride } from "../api/themeGuard";
import {
  DEFAULT_NAMESPACE_ID,
  type BlueprintDescriptor,
  BootstrapPlugin,
  type BootstrapTheme,
  DriftListPage,
  DriftRecord,
  EntityRecord,
  FieldDescriptor,
  KindDescriptor,
  PluginSlot,
  SchemaKindRecord,
  UIBootstrapPayload,
  type UserPreferencesPayload,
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
import { BlueprintExpandDrawer } from "../views/BlueprintExpandDrawer";
import { BranchDiffView } from "../views/BranchDiffView";
import { BulkDataDrawer } from "../views/BulkDataDrawer";
import { DriftInboxView } from "../views/DriftInboxView";
import { EffectiveAclDrawer } from "../views/EffectiveAclDrawer";
import { EntityDetailView } from "../views/EntityDetailView";
import { ListView } from "../views/ListView";
import {
  OwnershipCutoverDrawer,
  formatOwnershipCutoverSummary,
} from "../views/OwnershipCutoverDrawer";
import { ProvenanceRevertDrawer } from "../views/ProvenanceRevertDrawer";
import { RelationInspectorView } from "../views/RelationInspectorView";
import { SystemControlView } from "../views/SystemControlView";
import { TypedFormDrawer } from "../views/TypedFormDrawer";
import { isSecretRefField } from "../views/schemaHints";
import { AuthGate } from "./AuthGate";
import { BranchSwitcher } from "./BranchSwitcher";
import { KeyboardRouter, type ShellViewId } from "./KeyboardRouter";
import { NamespaceSwitcher } from "./NamespaceSwitcher";
import {
  DEFAULT_WORKBENCH_LAYOUT,
  createLayoutPersistence,
  createPreferencesCache,
  sanitizeWorkbenchLayout,
  type LayoutPersistence,
  type WorkbenchLayoutRecord,
} from "./layoutPersistence";
import { StatusBanner } from "./StatusBanner";
import { formatWorkbenchUrl, parseWorkbenchUrl } from "./urlRouteCodec";
import {
  ActiveBranchProvider,
  useActiveBranch,
  useWorkbenchStore,
} from "./useActiveBranch";
import {
  WorkbenchStore,
  createBrowserHistoryAdapter,
  type EntitiesSubViewState,
  type WorkbenchSnapshot,
} from "./workbenchStore";

interface TypedFormState {
  kind: KindDescriptor;
  existingEntity: EntityRecord | null;
  lockedJoinField: { field: string; entityId: string } | null;
}

interface BlueprintDrawerState {
  open: boolean;
  rootKindId: string;
  blueprintId?: string;
}

interface OwnershipCutoverDrawerState {
  kind: KindDescriptor;
  targetEntity: EntityRecord | null;
  equalsFilters?: Readonly<Record<string, string | number | boolean>>;
  initialFromPrincipal?: string;
}

interface RailKindEntry {
  kindId: string;
  packId: string;
  displayName: string;
  storageEpoch: number;
}

type SashKind = "nav" | "inspector" | "drawer";

interface ActiveSashDragState {
  readonly kind: SashKind;
  readonly pointerId: number;
  readonly startCoord: number;
  readonly startSizePx: number;
  currentSizePx: number;
  rafId: number | null;
}

const MIN_NAV_WIDTH_PX = 160;
const MAX_NAV_WIDTH_PX = 480;
const MIN_INSPECTOR_WIDTH_PX = 280;
const MAX_INSPECTOR_WIDTH_PX = 640;
const EXPANDED_INSPECTOR_WIDTH_PX = 640;
const MIN_DRAWER_HEIGHT_PX = 160;
const MAX_DRAWER_HEIGHT_PX = 480;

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

function clampSizePx(raw: number, min: number, max: number): number {
  const rounded = Math.round(raw);
  if (rounded < min) {
    return min;
  }
  if (rounded > max) {
    return max;
  }
  return rounded;
}

function applyWorkbenchLayoutVariables(
  element: HTMLDivElement | null,
  layout: WorkbenchLayoutRecord,
): void {
  if (element === null) {
    return;
  }
  const clean = sanitizeWorkbenchLayout(layout);
  const navW = `${clean.navWidthPx}px`;
  const navEffW = clean.navCollapsed ? "0px" : navW;

  const inspectorW = `${clean.inspectorWidthPx}px`;
  const inspectorEffW = clean.inspectorCollapsed
    ? "0px"
    : clean.inspectorExpanded
      ? `${EXPANDED_INSPECTOR_WIDTH_PX}px`
      : inspectorW;

  const drawerH = `${clean.drawerHeightPx}px`;
  const drawerEffH = clean.drawerCollapsed ? "0px" : drawerH;

  element.style.setProperty("--ui-nav-w", navW);
  element.style.setProperty("--ui-nav-eff-w", navEffW);
  element.style.setProperty("--ui-inspector-w", inspectorW);
  element.style.setProperty("--ui-inspector-eff-w", inspectorEffW);
  element.style.setProperty("--ui-drawer-h", drawerH);
  element.style.setProperty("--ui-drawer-eff-h", drawerEffH);
}

function applyDraggedSashVariable(
  element: HTMLDivElement | null,
  kind: SashKind,
  sizePx: number,
): void {
  if (element === null) {
    return;
  }
  const pxValue = `${sizePx}px`;
  if (kind === "nav") {
    element.style.setProperty("--ui-nav-w", pxValue);
    element.style.setProperty("--ui-nav-eff-w", pxValue);
    return;
  }
  if (kind === "inspector") {
    element.style.setProperty("--ui-inspector-w", pxValue);
    element.style.setProperty("--ui-inspector-eff-w", pxValue);
    return;
  }
  element.style.setProperty("--ui-drawer-h", pxValue);
  element.style.setProperty("--ui-drawer-eff-h", pxValue);
}

function formatPreviewScalar(
  field: FieldDescriptor | undefined,
  rawValue: unknown,
): React.ReactNode {
  if (rawValue === undefined || rawValue === null) {
    return <span className="marrow-mono">—</span>;
  }
  if (isSecretRefField(field, rawValue) || isSecretRefUri(rawValue)) {
    return <SecretPill value={maskSecretUri(String(rawValue))} />;
  }
  if (typeof rawValue === "string") {
    return <span className="marrow-mono">{maskSecretsInText(rawValue)}</span>;
  }
  if (typeof rawValue === "number" || typeof rawValue === "boolean") {
    return <span className="marrow-mono">{String(rawValue)}</span>;
  }
  try {
    return (
      <span className="marrow-mono">
        {maskSecretsInText(JSON.stringify(rawValue))}
      </span>
    );
  } catch {
    return (
      <span className="marrow-mono">{maskSecretsInText(String(rawValue))}</span>
    );
  }
}

function collectPreviewFieldNames(
  entity: EntityRecord,
  kind: KindDescriptor | null,
): ReadonlyArray<string> {
  const ordered: string[] = [];
  const seen = new Set<string>();
  const addKey = (key: string): void => {
    if (!RESERVED_SYSTEM_COLUMNS.has(key) && !seen.has(key)) {
      seen.add(key);
      ordered.push(key);
    }
  };
  for (const field of kind?.fields ?? []) {
    addKey(field.name);
  }
  for (const key of Object.keys(entity.intended ?? {})) {
    addKey(key);
  }
  for (const key of Object.keys(entity.observed ?? {})) {
    addKey(key);
  }
  return ordered.slice(0, 6);
}

function resolveEffectiveTheme(
  bootstrap: UIBootstrapPayload | null,
  prefs: UserPreferencesPayload,
): BootstrapTheme {
  const layer2 = bootstrap?.theme ?? {};
  const locked = Boolean(bootstrap?.locked_views?.theme || layer2.locked);
  if (locked) {
    return layer2;
  }
  const chosenPack =
    prefs.theme_id !== undefined && prefs.theme_id.length > 0
      ? bootstrap?.themes?.find((t) => t.id === prefs.theme_id)
      : undefined;
  return {
    color_scheme:
      prefs.color_scheme ?? chosenPack?.color_scheme ?? layer2.color_scheme,
    density: prefs.density ?? chosenPack?.density ?? layer2.density,
    tokens: chosenPack?.tokens ?? layer2.tokens,
  };
}

function ShellWorkspace({
  onSignOut,
  layoutPersistence,
}: {
  onSignOut: (code?: string, message?: string) => void;
  layoutPersistence?: LayoutPersistence;
}) {
  const store = useWorkbenchStore();
  const { branches, activeBranchId, activeBranch, selectBranch } =
    useActiveBranch();

  const subscribeStore = useCallback(
    (listener: () => void) => store.subscribe(listener),
    [store],
  );
  const getStoreSnapshot = useCallback(
    (): WorkbenchSnapshot => store.getSnapshot(),
    [store],
  );
  const snap = useSyncExternalStore(
    subscribeStore,
    getStoreSnapshot,
    getStoreSnapshot,
  );
  const {
    contextEpoch,
    activeView,
    activeExtensionPageKey,
    selectedKindId,
    pendingEntityRoute,
    query,
  } = snap;
  const entitiesSubView: EntitiesSubViewState = snap.entitiesSubView;

  const shellRef = useRef<HTMLDivElement | null>(null);
  const lastHydratedEntityRef = useRef<string | null>(null);
  const selectedRowIndexRef = useRef<number>(0);
  const dragStateRef = useRef<ActiveSashDragState | null>(null);

  const persistenceRef = useRef<LayoutPersistence | null>(null);
  if (persistenceRef.current === null) {
    persistenceRef.current = layoutPersistence ?? createLayoutPersistence();
  }
  useEffect(() => {
    if (layoutPersistence !== undefined) {
      persistenceRef.current = layoutPersistence;
    }
  }, [layoutPersistence]);

  const [layout, setLayout] = useState<WorkbenchLayoutRecord>(
    () => DEFAULT_WORKBENCH_LAYOUT,
  );
  const layoutRef = useRef<WorkbenchLayoutRecord>(DEFAULT_WORKBENCH_LAYOUT);
  layoutRef.current = layout;

  const attachShellRef = useCallback((node: HTMLDivElement | null) => {
    shellRef.current = node;
    if (node !== null) {
      applyWorkbenchLayoutVariables(node, layoutRef.current);
    }
  }, []);

  useLayoutEffect(() => {
    applyWorkbenchLayoutVariables(shellRef.current, layout);
  }, [layout]);

  useEffect(() => {
    let cancelled = false;
    const persistence = persistenceRef.current ?? createLayoutPersistence();

    void Promise.resolve(persistence.load())
      .then((loaded) => {
        if (!cancelled) {
          const clean = sanitizeWorkbenchLayout(
            loaded ?? DEFAULT_WORKBENCH_LAYOUT,
          );
          layoutRef.current = clean;
          setLayout(clean);
          applyWorkbenchLayoutVariables(shellRef.current, clean);
        }
      })
      .catch(() => {
        if (!cancelled) {
          layoutRef.current = DEFAULT_WORKBENCH_LAYOUT;
          setLayout(DEFAULT_WORKBENCH_LAYOUT);
          applyWorkbenchLayoutVariables(
            shellRef.current,
            DEFAULT_WORKBENCH_LAYOUT,
          );
        }
      });

    return () => {
      cancelled = true;
      const activeDrag = dragStateRef.current;
      if (
        activeDrag !== null &&
        activeDrag.rafId !== null &&
        typeof cancelAnimationFrame === "function"
      ) {
        cancelAnimationFrame(activeDrag.rafId);
      }
      dragStateRef.current = null;
    };
  }, [layoutPersistence]);

  const updateAndPersistLayout = useCallback(
    (updater: (prev: WorkbenchLayoutRecord) => WorkbenchLayoutRecord) => {
      const next = sanitizeWorkbenchLayout(updater(layoutRef.current));
      layoutRef.current = next;
      applyWorkbenchLayoutVariables(shellRef.current, next);
      setLayout(next);
      const persistence = persistenceRef.current;
      if (persistence !== null) {
        void Promise.resolve(persistence.save(next)).catch(() => {
          // Ignore persistence errors; in-memory layout state stays active.
        });
      }
    },
    [],
  );

  const handleToggleNav = useCallback(() => {
    updateAndPersistLayout((prev) => ({
      ...prev,
      navCollapsed: !prev.navCollapsed,
    }));
  }, [updateAndPersistLayout]);

  const handleToggleInspector = useCallback(() => {
    updateAndPersistLayout((prev) => ({
      ...prev,
      inspectorCollapsed: !prev.inspectorCollapsed,
    }));
  }, [updateAndPersistLayout]);

  const handleToggleInspectorExpand = useCallback(() => {
    updateAndPersistLayout((prev) => ({
      ...prev,
      inspectorCollapsed: false,
      inspectorExpanded: !prev.inspectorExpanded,
    }));
  }, [updateAndPersistLayout]);

  const handleToggleBottomDrawer = useCallback(() => {
    updateAndPersistLayout((prev) => ({
      ...prev,
      drawerCollapsed: !prev.drawerCollapsed,
    }));
  }, [updateAndPersistLayout]);

  const handleSashPointerDown = useCallback(
    (kind: SashKind, event: React.PointerEvent<HTMLDivElement>) => {
      if (event.button !== 0 && event.pointerType === "mouse") {
        return;
      }
      event.preventDefault();
      const current = layoutRef.current;
      const startSizePx =
        kind === "nav"
          ? current.navCollapsed
            ? MIN_NAV_WIDTH_PX
            : current.navWidthPx
          : kind === "inspector"
            ? current.inspectorCollapsed
              ? MIN_INSPECTOR_WIDTH_PX
              : current.inspectorExpanded
                ? EXPANDED_INSPECTOR_WIDTH_PX
                : current.inspectorWidthPx
            : current.drawerCollapsed
              ? MIN_DRAWER_HEIGHT_PX
              : current.drawerHeightPx;
      const startCoord = kind === "drawer" ? event.clientY : event.clientX;

      const targetEl = event.currentTarget;
      targetEl.setAttribute("data-dragging", "true");
      try {
        targetEl.setPointerCapture?.(event.pointerId);
      } catch {
        // Ignore synthetic test events without active pointer registration.
      }

      dragStateRef.current = {
        kind,
        pointerId: event.pointerId,
        startCoord,
        startSizePx,
        currentSizePx: startSizePx,
        rafId: null,
      };
    },
    [],
  );

  const handleSashPointerMove = useCallback(
    (kind: SashKind, event: React.PointerEvent<HTMLDivElement>) => {
      const activeDrag = dragStateRef.current;
      if (
        activeDrag === null ||
        activeDrag.kind !== kind ||
        activeDrag.pointerId !== event.pointerId
      ) {
        return;
      }

      let nextSizePx: number;
      if (kind === "nav") {
        nextSizePx = clampSizePx(
          activeDrag.startSizePx + (event.clientX - activeDrag.startCoord),
          MIN_NAV_WIDTH_PX,
          MAX_NAV_WIDTH_PX,
        );
      } else if (kind === "inspector") {
        nextSizePx = clampSizePx(
          activeDrag.startSizePx + (activeDrag.startCoord - event.clientX),
          MIN_INSPECTOR_WIDTH_PX,
          MAX_INSPECTOR_WIDTH_PX,
        );
      } else {
        nextSizePx = clampSizePx(
          activeDrag.startSizePx + (activeDrag.startCoord - event.clientY),
          MIN_DRAWER_HEIGHT_PX,
          MAX_DRAWER_HEIGHT_PX,
        );
      }

      activeDrag.currentSizePx = nextSizePx;
      if (activeDrag.rafId === null) {
        if (typeof requestAnimationFrame === "function") {
          activeDrag.rafId = requestAnimationFrame(() => {
            const live = dragStateRef.current;
            if (live !== null && live.kind === kind) {
              live.rafId = null;
              applyDraggedSashVariable(
                shellRef.current,
                kind,
                live.currentSizePx,
              );
            }
          });
        } else {
          applyDraggedSashVariable(shellRef.current, kind, nextSizePx);
        }
      }
    },
    [],
  );

  const finishSashPointerDrag = useCallback(
    (kind: SashKind, event: React.PointerEvent<HTMLDivElement>) => {
      const activeDrag = dragStateRef.current;
      if (
        activeDrag === null ||
        activeDrag.kind !== kind ||
        activeDrag.pointerId !== event.pointerId
      ) {
        return;
      }
      if (
        activeDrag.rafId !== null &&
        typeof cancelAnimationFrame === "function"
      ) {
        cancelAnimationFrame(activeDrag.rafId);
      }
      dragStateRef.current = null;

      const targetEl = event.currentTarget;
      targetEl.removeAttribute("data-dragging");
      try {
        targetEl.releasePointerCapture?.(event.pointerId);
      } catch {
        // Ignore synthetic test events without active pointer registration.
      }

      const finalPx = activeDrag.currentSizePx;
      applyDraggedSashVariable(shellRef.current, kind, finalPx);

      updateAndPersistLayout((prev) => {
        if (kind === "nav") {
          return {
            ...prev,
            navWidthPx: finalPx,
            navCollapsed: false,
          };
        }
        if (kind === "inspector") {
          return {
            ...prev,
            inspectorWidthPx: finalPx,
            inspectorCollapsed: false,
            inspectorExpanded: false,
          };
        }
        return {
          ...prev,
          drawerHeightPx: finalPx,
          drawerCollapsed: false,
        };
      });
    },
    [updateAndPersistLayout],
  );

  const [tokenSync] = useState<TokenSyncService>(() => new TokenSyncService());
  const [bootstrap, setBootstrap] = useState<UIBootstrapPayload | null>(null);
  const [preferences, setPreferences] = useState<UserPreferencesPayload>({});
  const [systemViewOpen, setSystemViewOpen] = useState<boolean>(() => {
    if (typeof window === "undefined") {
      return false;
    }
    return (
      parseWorkbenchUrl(window.location.pathname, window.location.search)
        .domain === "system"
    );
  });
  const [prefsCache] = useState(() => createPreferencesCache());
  const [kinds, setKinds] = useState<ReadonlyArray<SchemaKindRecord>>([]);
  const [metadataReady, setMetadataReady] = useState<boolean>(false);
  const [activePaletteAction, setActivePaletteAction] = useState<{
    plugin: BootstrapPlugin;
    slot: PluginSlot;
  } | null>(null);

  const [driftPage, setDriftPage] = useState<DriftListPage | null>(null);
  const [selectedRowIndex, setSelectedRowIndex] = useState<number>(0);
  selectedRowIndexRef.current = selectedRowIndex;

  const updateSelectedRowIndex = useCallback((idx: number) => {
    selectedRowIndexRef.current = idx;
    setSelectedRowIndex(idx);
  }, []);

  const [typedFormState, setTypedFormState] = useState<TypedFormState | null>(
    null,
  );
  const [blueprintDrawerState, setBlueprintDrawerState] =
    useState<BlueprintDrawerState>({
      open: false,
      rootKindId: "",
    });
  const [adoptDriftRecords, setAdoptDriftRecords] =
    useState<ReadonlyArray<DriftRecord> | null>(null);
  const [cutoverDrawerState, setCutoverDrawerState] =
    useState<OwnershipCutoverDrawerState | null>(null);
  const [provenanceOpen, setProvenanceOpen] = useState<boolean>(
    () => store.getSnapshot().query.drawer === "provenance",
  );
  const [aclDrawerOpen, setAclDrawerOpen] = useState<boolean>(false);
  const [bulkDataOpen, setBulkDataOpen] = useState<boolean>(false);
  const [activeNamespaceId, setActiveNamespaceIdState] = useState<string>(
    DEFAULT_NAMESPACE_ID,
  );
  const [pendingExtensionProposal, setPendingExtensionProposal] =
    useState<PendingMutationProposal | null>(null);

  const [commandBarOpen, setCommandBarOpen] = useState<boolean>(false);
  const [bannerError, setBannerError] = useState<{
    code: string;
    message: string;
  } | null>(null);
  const [bannerNotice, setBannerNotice] = useState<{
    code: string;
    message: string;
  } | null>(null);
  const [loading, setLoading] = useState<boolean>(false);
  const [refreshTick, setRefreshTick] = useState<number>(0);

  useEffect(() => {
    let cancelled = false;
    void prefsCache.load().then((cached) => {
      if (!cancelled && Object.keys(cached).length > 0) {
        const typed = cached as UserPreferencesPayload;
        setPreferences(typed);
        if (typed.default_namespace_id) {
          setActiveNamespaceIdState(typed.default_namespace_id);
          setActiveNamespaceId(typed.default_namespace_id);
        }
      }
    });
    return () => {
      cancelled = true;
    };
  }, [prefsCache]);

  useEffect(() => {
    setActiveNamespaceId(activeNamespaceId);
  }, [activeNamespaceId]);

  useEffect(() => {
    if (bootstrap === null) {
      return;
    }
    tokenSync.applyAndBroadcast(resolveEffectiveTheme(bootstrap, preferences));
  }, [bootstrap, preferences, tokenSync]);

  const handleUpdatePreferences = useCallback(
    async (next: UserPreferencesPayload): Promise<void> => {
      setPreferences(next);
      void prefsCache.save(next as Record<string, unknown>);
      try {
        const saved = await saveUserPreferences(next);
        setPreferences(saved);
        void prefsCache.save(saved as Record<string, unknown>);
      } catch (err) {
        if (err instanceof MarrowApiError && err.code === "VIEW_LOCKED_BY_POLICY") {
          setBannerError({ code: err.code, message: err.userMessage });
        }
      }
    },
    [prefsCache],
  );

  const handleSelectNamespace = useCallback(
    (nextId: string) => {
      setActiveNamespaceIdState(nextId);
      setActiveNamespaceId(nextId);
      setRefreshTick((t) => t + 1);
      const nextPrefs: UserPreferencesPayload = {
        ...preferences,
        default_namespace_id: nextId,
      };
      void prefsCache.save(nextPrefs as Record<string, unknown>);
      setPreferences(nextPrefs);
    },
    [preferences, prefsCache],
  );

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
    let activeController: AbortController | null = null;
    store.setContextPublisher((payload) => {
      activeController?.abort();
      const ac = new AbortController();
      activeController = ac;
      void publishActiveUiContext(payload, { signal: ac.signal }).catch(
        () => undefined,
      );
    });
    return () => {
      store.setContextPublisher(null);
      activeController?.abort();
      activeController = null;
    };
  }, [store]);

  useEffect(() => {
    if (!metadataReady) {
      return;
    }
    const ac = new AbortController();
    void streamOutboxEvents({
      signal: ac.signal,
      onEvent: () => {
        setRefreshTick((t) => t + 1);
      },
    }).catch(() => undefined);
    return () => {
      ac.abort();
    };
  }, [metadataReady]);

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
        store.setBranches(branchList);
        setKinds(kindList);
        void getUserPreferences()
          .then((remotePrefs) => {
            if (!cancelled && Object.keys(remotePrefs).length > 0) {
              setPreferences(remotePrefs);
              void prefsCache.save(remotePrefs as Record<string, unknown>);
              if (remotePrefs.default_namespace_id) {
                setActiveNamespaceIdState(remotePrefs.default_namespace_id);
                setActiveNamespaceId(remotePrefs.default_namespace_id);
              }
            }
          })
          .catch(() => undefined);

        const bootKinds = bootData.kinds ?? [];
        const knownKindIds: string[] = [];
        const seenKindIds = new Set<string>();
        for (const item of bootKinds) {
          if (!seenKindIds.has(item.kind_id)) {
            seenKindIds.add(item.kind_id);
            knownKindIds.push(item.kind_id);
          }
        }
        for (const item of kindList) {
          if (!seenKindIds.has(item.kind_id)) {
            seenKindIds.add(item.kind_id);
            knownKindIds.push(item.kind_id);
          }
        }
        store.ensureDefaultKind(knownKindIds);
        setMetadataReady(true);
        setBannerError(null);
      } catch (err) {
        if (!cancelled) {
          setMetadataReady(true);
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
  }, [store, handleApiFailure, refreshTick, tokenSync]);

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

  const pendingRouteKey =
    pendingEntityRoute !== null
      ? `${pendingEntityRoute.kindId}\u0000${pendingEntityRoute.entityId}`
      : null;

  useEffect(() => {
    if (!metadataReady || pendingRouteKey === null) {
      return;
    }
    const sep = pendingRouteKey.indexOf("\u0000");
    if (sep <= 0) {
      return;
    }
    const kindId = pendingRouteKey.slice(0, sep);
    const entityId = pendingRouteKey.slice(sep + 1);
    const fetchSignature = `${activeBranchId}\u0000${refreshTick}\u0000${kindId}\u0000${entityId}`;
    let cancelled = false;

    async function hydratePendingEntity(): Promise<void> {
      try {
        const full = await getEntity(activeBranchId, kindId, entityId);
        if (!cancelled) {
          lastHydratedEntityRef.current = fetchSignature;
          store.resolveInspectedEntity(full);
        }
      } catch (err) {
        if (cancelled) {
          return;
        }
        if (err instanceof MarrowApiError && err.status === 404) {
          store.clearMissingInspectedEntity(kindId, entityId);
          return;
        }
        handleApiFailure(err);
      }
    }

    void hydratePendingEntity();
    return () => {
      cancelled = true;
    };
  }, [
    metadataReady,
    activeBranchId,
    refreshTick,
    pendingRouteKey,
    store,
    handleApiFailure,
  ]);

  const detailTargetKey =
    entitiesSubView.mode === "detail"
      ? `${entitiesSubView.entity.kind_id}\u0000${entitiesSubView.entity.entity_id}`
      : null;

  useEffect(() => {
    if (detailTargetKey === null) {
      lastHydratedEntityRef.current = null;
      return;
    }
    const sep = detailTargetKey.indexOf("\u0000");
    if (sep <= 0) {
      return;
    }
    const kindId = detailTargetKey.slice(0, sep);
    const entityId = detailTargetKey.slice(sep + 1);
    const fetchSignature = `${activeBranchId}\u0000${refreshTick}\u0000${kindId}\u0000${entityId}`;
    if (lastHydratedEntityRef.current === fetchSignature) {
      return;
    }
    let cancelled = false;

    async function syncInspectedEntity(): Promise<void> {
      try {
        const refreshed = await getEntity(activeBranchId, kindId, entityId);
        if (!cancelled) {
          lastHydratedEntityRef.current = fetchSignature;
          store.resolveInspectedEntity(refreshed);
        }
      } catch (err) {
        if (cancelled) {
          return;
        }
        if (err instanceof MarrowApiError && err.status === 404) {
          store.clearMissingInspectedEntity(kindId, entityId);
          return;
        }
        handleApiFailure(err);
      }
    }

    void syncInspectedEntity();
    return () => {
      cancelled = true;
    };
  }, [activeBranchId, refreshTick, detailTargetKey, store, handleApiFailure]);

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

  const closeProvenanceDrawer = useCallback(() => {
    setProvenanceOpen(false);
    if (store.getSnapshot().query.drawer === "provenance") {
      store.updateQueryImmediate({ drawer: undefined });
    }
  }, [store]);

  const queryDrawer = query.drawer;
  useEffect(() => {
    if (queryDrawer === "provenance") {
      dismissPendingExtensionProposal();
      setTypedFormState(null);
      setBlueprintDrawerState({ open: false, rootKindId: "" });
      setAdoptDriftRecords(null);
      setCutoverDrawerState(null);
      setAclDrawerOpen(false);
      setBulkDataOpen(false);
      setProvenanceOpen(true);
    } else {
      setProvenanceOpen(false);
    }
  }, [queryDrawer, dismissPendingExtensionProposal]);

  const navigateToView = useCallback(
    (view: ShellViewId) => {
      setSystemViewOpen(false);
      updateSelectedRowIndex(0);
      store.navigateToView(view);
    },
    [store, updateSelectedRowIndex],
  );

  const openSystemView = useCallback(() => {
    setSystemViewOpen(true);
    if (typeof window !== "undefined") {
      const nextUrl = formatWorkbenchUrl({
        branchRef: activeBranch.name,
        domain: "system",
        query: {},
      });
      window.history.pushState(null, "", nextUrl);
    }
  }, [activeBranch.name]);

  const selectKindAndNavigate = useCallback(
    (kindId: string) => {
      updateSelectedRowIndex(0);
      store.selectKind(kindId);
      const nextSnap = store.getSnapshot();
      if (
        nextSnap.activeView !== "entities" ||
        nextSnap.activeExtensionPageKey !== null ||
        nextSnap.entitiesSubView.mode !== "list"
      ) {
        store.navigateToView("entities");
      }
    },
    [store, updateSelectedRowIndex],
  );

  const openEntityDetail = useCallback(
    (seed: EntityRecord | { kind_id: string; entity_id: string }) => {
      if ("intended" in seed) {
        store.openEntityDetail(seed);
        return;
      }
      store.setPendingEntitySeed(seed.kind_id, seed.entity_id);
    },
    [store],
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

  const handleUpdateModelContext = useCallback(
    (pluginId: string, modelContext: Record<string, unknown>) => {
      store.setPluginModelContext(pluginId, modelContext);
    },
    [store],
  );

  const openExtensionProposalSheet = useCallback(
    (proposal: PendingMutationProposal) => {
      setTypedFormState(null);
      setBlueprintDrawerState({ open: false, rootKindId: "" });
      setAdoptDriftRecords(null);
      setCutoverDrawerState(null);
      closeProvenanceDrawer();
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
    [closeProvenanceDrawer],
  );

  const openCreateEntityDrawer = useCallback(
    (kind: KindDescriptor) => {
      dismissPendingExtensionProposal();
      setBlueprintDrawerState({ open: false, rootKindId: "" });
      setAdoptDriftRecords(null);
      setCutoverDrawerState(null);
      closeProvenanceDrawer();
      setTypedFormState({
        kind,
        existingEntity: null,
        lockedJoinField: null,
      });
    },
    [dismissPendingExtensionProposal, closeProvenanceDrawer],
  );

  const openCreateFromBlueprintDrawer = useCallback(
    (blueprint: BlueprintDescriptor) => {
      dismissPendingExtensionProposal();
      setTypedFormState(null);
      setAdoptDriftRecords(null);
      setCutoverDrawerState(null);
      closeProvenanceDrawer();
      setBlueprintDrawerState({
        open: true,
        rootKindId: blueprint.root_kind,
        blueprintId: blueprint.id,
      });
    },
    [dismissPendingExtensionProposal, closeProvenanceDrawer],
  );

  const openEditEntityDrawer = useCallback(
    (kind: KindDescriptor, entity: EntityRecord) => {
      dismissPendingExtensionProposal();
      setBlueprintDrawerState({ open: false, rootKindId: "" });
      setAdoptDriftRecords(null);
      setCutoverDrawerState(null);
      closeProvenanceDrawer();
      setTypedFormState({
        kind,
        existingEntity: entity,
        lockedJoinField: null,
      });
    },
    [dismissPendingExtensionProposal, closeProvenanceDrawer],
  );

  const openEditSidecarDrawer = useCallback(
    (
      aspectKind: KindDescriptor,
      existing: EntityRecord | null,
      lockedJoin: { field: string; entityId: string },
    ) => {
      dismissPendingExtensionProposal();
      setBlueprintDrawerState({ open: false, rootKindId: "" });
      setAdoptDriftRecords(null);
      setCutoverDrawerState(null);
      closeProvenanceDrawer();
      setTypedFormState({
        kind: aspectKind,
        existingEntity: existing,
        lockedJoinField: lockedJoin,
      });
    },
    [dismissPendingExtensionProposal, closeProvenanceDrawer],
  );

  const openAdoptDriftDrawer = useCallback(
    (records: ReadonlyArray<DriftRecord>) => {
      if (records.length === 0) {
        return;
      }
      dismissPendingExtensionProposal();
      setTypedFormState(null);
      setBlueprintDrawerState({ open: false, rootKindId: "" });
      setCutoverDrawerState(null);
      closeProvenanceDrawer();
      setAdoptDriftRecords(records);
    },
    [dismissPendingExtensionProposal, closeProvenanceDrawer],
  );

  const openOwnershipCutoverDrawer = useCallback(
    (next: OwnershipCutoverDrawerState) => {
      dismissPendingExtensionProposal();
      setTypedFormState(null);
      setBlueprintDrawerState({ open: false, rootKindId: "" });
      setAdoptDriftRecords(null);
      closeProvenanceDrawer();
      setCutoverDrawerState(next);
    },
    [dismissPendingExtensionProposal, closeProvenanceDrawer],
  );

  const openProvenanceDrawer = useCallback(() => {
    dismissPendingExtensionProposal();
    setTypedFormState(null);
    setBlueprintDrawerState({ open: false, rootKindId: "" });
    setAdoptDriftRecords(null);
    setCutoverDrawerState(null);
    setAclDrawerOpen(false);
    setBulkDataOpen(false);
    setProvenanceOpen(true);
    if (store.getSnapshot().query.drawer !== "provenance") {
      store.updateQueryImmediate({ drawer: "provenance" });
    }
  }, [dismissPendingExtensionProposal, store]);

  const openAclDrawer = useCallback(() => {
    dismissPendingExtensionProposal();
    setTypedFormState(null);
    setBlueprintDrawerState({ open: false, rootKindId: "" });
    setAdoptDriftRecords(null);
    setCutoverDrawerState(null);
    setBulkDataOpen(false);
    closeProvenanceDrawer();
    setAclDrawerOpen(true);
  }, [dismissPendingExtensionProposal, closeProvenanceDrawer]);

  const openBulkDataDrawer = useCallback(() => {
    dismissPendingExtensionProposal();
    setTypedFormState(null);
    setBlueprintDrawerState({ open: false, rootKindId: "" });
    setAdoptDriftRecords(null);
    setCutoverDrawerState(null);
    setAclDrawerOpen(false);
    closeProvenanceDrawer();
    setBulkDataOpen(true);
  }, [dismissPendingExtensionProposal, closeProvenanceDrawer]);

  const anyDrawerOpen =
    typedFormState !== null ||
    blueprintDrawerState.open ||
    adoptDriftRecords !== null ||
    cutoverDrawerState !== null ||
    provenanceOpen ||
    aclDrawerOpen ||
    bulkDataOpen ||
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
    if (blueprintDrawerState.open) {
      setBlueprintDrawerState({ open: false, rootKindId: "" });
      return;
    }
    if (adoptDriftRecords !== null) {
      setAdoptDriftRecords(null);
      return;
    }
    if (cutoverDrawerState !== null) {
      setCutoverDrawerState(null);
      return;
    }
    if (bulkDataOpen) {
      setBulkDataOpen(false);
      return;
    }
    if (aclDrawerOpen) {
      setAclDrawerOpen(false);
      return;
    }
    if (provenanceOpen) {
      closeProvenanceDrawer();
    }
  }, [
    pendingExtensionProposal,
    dismissPendingExtensionProposal,
    typedFormState,
    blueprintDrawerState.open,
    adoptDriftRecords,
    cutoverDrawerState,
    bulkDataOpen,
    aclDrawerOpen,
    provenanceOpen,
    closeProvenanceDrawer,
  ]);

  const handleMoveRow = useCallback(
    (delta: 1 | -1) => {
      const rowNodes =
        typeof document !== "undefined"
          ? document.querySelectorAll<HTMLElement>(
              ".marrow-main tbody tr.marrow-table__row--interactive",
            )
          : null;
      const renderedRows = rowNodes !== null ? rowNodes.length : 0;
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
      const prev = selectedRowIndexRef.current;
      const unclamped = prev + delta;
      const next =
        unclamped < 0
          ? 0
          : unclamped >= totalRows
            ? totalRows - 1
            : unclamped;
      selectedRowIndexRef.current = next;
      setSelectedRowIndex(next);

      const rowEl =
        rowNodes !== null && next >= 0 && next < rowNodes.length
          ? rowNodes.item(next)
          : null;
      if (rowEl !== null) {
        if (!rowEl.hasAttribute("tabindex")) {
          rowEl.tabIndex = -1;
        }
        rowEl.focus({ preventScroll: true });
        rowEl.scrollIntoView?.({ block: "nearest" });
      }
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

    const activeDetailEntityForCmd =
      entitiesSubView.mode === "detail" ? entitiesSubView.entity : null;
    const activeDetailKindForCmd =
      activeDetailEntityForCmd !== null
        ? (kindDescriptorById.get(activeDetailEntityForCmd.kind_id) ?? null)
        : null;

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

    const cutoverTargetKind =
      activeDetailKindForCmd ??
      activeKindDescriptor ??
      allKindDescriptors[0] ??
      null;
    if (cutoverTargetKind !== null) {
      items.push({
        id: "op-cutover-ownership",
        group: "Navigation",
        label: "Cut Over Field Ownership",
        meta:
          activeDetailEntityForCmd !== null
            ? `${cutoverTargetKind.kind_id} · ${activeDetailEntityForCmd.entity_id}`
            : `${cutoverTargetKind.kind_id} on main`,
        onSelect: () => {
          setCommandBarOpen(false);
          openOwnershipCutoverDrawer({
            kind: cutoverTargetKind,
            targetEntity: activeDetailEntityForCmd,
          });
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
          store.openExtensionPage(`${mount.plugin.id}::${idx}`);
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
          selectKindAndNavigate(descriptor.kind_id);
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
    kindDescriptorById,
    entitiesSubView,
    branches,
    fullPageMounts,
    paletteActionMounts,
    navigateToView,
    selectKindAndNavigate,
    openProvenanceDrawer,
    openCreateEntityDrawer,
    openOwnershipCutoverDrawer,
    openAdoptDriftDrawer,
    selectBranch,
    store,
  ]);

  const disabledOverlayNotice =
    bootstrap !== null && bootstrap.disabled.length > 0
      ? bootstrap.disabled[0]
      : undefined;

  const activeDetailEntity =
    entitiesSubView.mode === "detail" ? entitiesSubView.entity : null;

  const activeDetailKind =
    activeDetailEntity !== null
      ? (kindDescriptorById.get(activeDetailEntity.kind_id) ?? null)
      : null;

  const detailFieldMap = useMemo(() => {
    const map = new Map<string, FieldDescriptor>();
    for (const field of activeDetailKind?.fields ?? []) {
      map.set(field.name, field);
    }
    return map;
  }, [activeDetailKind]);

  const scopedDrifts = useMemo(() => {
    if (activeDetailEntity !== null) {
      return driftRows.filter(
        (d) =>
          d.status === "open" &&
          d.kind_id === activeDetailEntity.kind_id &&
          d.entity_id === activeDetailEntity.entity_id,
      );
    }
    if (selectedKindId.length > 0) {
      return driftRows.filter(
        (d) => d.status === "open" && d.kind_id === selectedKindId,
      );
    }
    return driftRows.filter((d) => d.status === "open");
  }, [driftRows, activeDetailEntity, selectedKindId]);

  const selectedDriftRow =
    activeView === "drift" ? (driftRows[selectedRowIndex] ?? null) : null;

  const activeSchemaBundleId =
    activeBranch.pinned_schema_bundle_id.trim().length > 0
      ? activeBranch.pinned_schema_bundle_id.trim()
      : (activeFallbackKind?.schema_bundle_id ?? "unpinned");

  const compareTargetRef =
    typeof query.compare === "string" && query.compare.trim().length > 0
      ? query.compare.trim()
      : null;

  const compareBranchRecord = useMemo(() => {
    if (compareTargetRef === null) {
      return null;
    }
    return (
      branches.find(
        (item) =>
          item.name === compareTargetRef ||
          String(item.branch_id) === compareTargetRef,
      ) ?? null
    );
  }, [branches, compareTargetRef]);

  const stagePrimaryContent = (
    <>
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

      {bannerNotice !== null && (
        <StatusBanner
          tone="ok"
          code={bannerNotice.code}
          message={bannerNotice.message}
          onDismiss={() => setBannerNotice(null)}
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
            onUpdateModelContext={handleUpdateModelContext}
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
            onUpdateModelContext={handleUpdateModelContext}
          />
        </section>
      )}

      {systemViewOpen && (
        <SystemControlView
          branch={activeBranch}
          bootstrap={bootstrap}
          preferences={preferences}
          activeNamespaceId={activeNamespaceId}
          onUpdatePreferences={handleUpdatePreferences}
          onOpenAclDrawer={openAclDrawer}
          onBack={() => navigateToView("entities")}
          onError={handleApiFailure}
        />
      )}

      {!systemViewOpen &&
        activeFullPageMount === null &&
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
            onSelectRowIndex={updateSelectedRowIndex}
            onInspectEntity={(entity) => openEntityDetail(entity)}
            onCreateEntity={(kind) => openCreateEntityDrawer(kind)}
            blueprints={bootstrap?.blueprints}
            onCreateFromBlueprint={(blueprint) =>
              openCreateFromBlueprintDrawer(blueprint)
            }
            onCutoverKindOwnership={(kind, activeFilter, detectedOwner) => {
              openOwnershipCutoverDrawer({
                kind,
                targetEntity: null,
                equalsFilters: activeFilter,
                initialFromPrincipal: detectedOwner,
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

      {!systemViewOpen &&
        activeFullPageMount === null &&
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
              navigateToView("entities");
            }}
            onEditEntity={(kind, entity) => openEditEntityDrawer(kind, entity)}
            onEditSidecarAspect={(aspectKind, existing, lockedJoin) =>
              openEditSidecarDrawer(aspectKind, existing, lockedJoin)
            }
            onAdoptDrift={(records) => openAdoptDriftDrawer(records)}
            onOpenRelations={(entity) => {
              store.openRelations(entity.kind_id, entity.entity_id, entity);
            }}
            onCutoverOwnership={(entity, fromPrincipal) => {
              const resolvedKind =
                activeDetailKind ??
                kindDescriptorById.get(entity.kind_id) ?? {
                  kind_id: entity.kind_id,
                  pack_id: "core",
                  name: entity.kind_id,
                  fields: [],
                };
              openOwnershipCutoverDrawer({
                kind: resolvedKind,
                targetEntity: entity,
                initialFromPrincipal: fromPrincipal,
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

      {!systemViewOpen &&
        activeFullPageMount === null &&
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
              if (prev !== null && prev !== undefined) {
                store.openEntityDetail(prev);
              } else {
                navigateToView("entities");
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

      {!systemViewOpen &&
        activeFullPageMount === null &&
        activeView === "branches" && (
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

      {!systemViewOpen &&
        activeFullPageMount === null &&
        activeView === "drift" && (
        <DriftInboxView
          branch={activeBranch}
          items={driftRows}
          truncated={Boolean(driftPage?.truncated)}
          selectedRowIndex={selectedRowIndex}
          onSelectRowIndex={updateSelectedRowIndex}
          onInspectEntity={(kindId, entityId) =>
            openEntityDetail({ kind_id: kindId, entity_id: entityId })
          }
          onAdoptSelected={(records) => openAdoptDriftDrawer(records)}
        />
      )}
    </>
  );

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
      onToggleNav={handleToggleNav}
      onToggleInspector={handleToggleInspector}
      onToggleBottomDrawer={handleToggleBottomDrawer}
      onQuickEntityJump={() => setCommandBarOpen(true)}
      onReviewStagedDiff={() => navigateToView("branches")}
    >
      <div ref={attachShellRef} className="marrow-shell">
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
            <NamespaceSwitcher
              activeNamespaceId={activeNamespaceId}
              onSelectNamespace={handleSelectNamespace}
              refreshTick={refreshTick}
            />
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
              variant="secondary"
              compact
              onClick={openBulkDataDrawer}
            >
              Data
            </Button>
            <Button
              type="button"
              variant="secondary"
              compact
              onClick={openAclDrawer}
            >
              Access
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
                void logoutSession().finally(() => {
                  clearBearerToken();
                  resetThemeOverride();
                  onSignOut();
                });
              }}
            >
              Sign Out
            </Button>
          </div>
        </Surface>

        <div className="marrow-workspace">
          <nav
            className="marrow-activity-rail"
            data-workbench-region="rail"
            aria-label="Activity Rail"
            tabIndex={-1}
          >
            <div className="marrow-activity-group">
              <button
                type="button"
                className="marrow-activity-btn"
                aria-label="Entities View"
                title="Entities (g l)"
                aria-pressed={
                  activeFullPageMount === null && activeView === "entities"
                }
                onClick={() => navigateToView("entities")}
              >
                <span aria-hidden="true">EN</span>
              </button>
              <button
                type="button"
                className="marrow-activity-btn"
                aria-label="Drift Inbox View"
                title="Drift Inbox (g d)"
                aria-pressed={
                  activeFullPageMount === null && activeView === "drift"
                }
                onClick={() => navigateToView("drift")}
              >
                <span aria-hidden="true">DR</span>
              </button>
              <button
                type="button"
                className="marrow-activity-btn"
                aria-label="Branches and Diff View"
                title="Branches (g b)"
                aria-pressed={
                  !systemViewOpen &&
                  activeFullPageMount === null &&
                  activeView === "branches"
                }
                onClick={() => navigateToView("branches")}
              >
                <span aria-hidden="true">BR</span>
              </button>
              <button
                type="button"
                className="marrow-activity-btn"
                aria-label="System and Extensions View"
                title="System and Extensions"
                aria-pressed={systemViewOpen}
                onClick={openSystemView}
              >
                <span aria-hidden="true">SY</span>
              </button>
            </div>

            <div className="marrow-activity-group">
              <button
                type="button"
                className="marrow-activity-btn"
                aria-label="Toggle Primary Navigation"
                title="Toggle Primary Navigation (Ctrl+B)"
                aria-expanded={!layout.navCollapsed}
                onClick={handleToggleNav}
              >
                <span aria-hidden="true">NV</span>
              </button>
              <button
                type="button"
                className="marrow-activity-btn"
                aria-label="Toggle Contextual Inspector"
                title="Toggle Contextual Inspector (Ctrl+Alt+I)"
                aria-expanded={!layout.inspectorCollapsed}
                onClick={handleToggleInspector}
              >
                <span aria-hidden="true">IN</span>
              </button>
              <button
                type="button"
                className="marrow-activity-btn"
                aria-label="Toggle Bottom Workspace Drawer"
                title="Toggle Bottom Workspace Drawer (Ctrl+J)"
                aria-expanded={!layout.drawerCollapsed}
                onClick={handleToggleBottomDrawer}
              >
                <span aria-hidden="true">DW</span>
              </button>
            </div>
          </nav>

          <Surface
            as="aside"
            border="right"
            padded={false}
            className="marrow-rail marrow-pane"
            data-workbench-region="nav"
            data-collapsed={layout.navCollapsed ? "true" : undefined}
            inert={layout.navCollapsed ? true : undefined}
            aria-label="Blueprint Navigation Rail"
            tabIndex={-1}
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
                              selectKindAndNavigate(entry.kindId);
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
                      onClick={() => store.openExtensionPage(pageKey)}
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

          <div
            className="marrow-sash marrow-sash--nav"
            data-sash="nav"
            data-sash-collapsed={layout.navCollapsed ? "true" : undefined}
            aria-hidden="true"
            onPointerDown={(e) => handleSashPointerDown("nav", e)}
            onPointerMove={(e) => handleSashPointerMove("nav", e)}
            onPointerUp={(e) => finishSashPointerDrag("nav", e)}
            onPointerCancel={(e) => finishSashPointerDrag("nav", e)}
          />

          <Surface
            as="main"
            border="none"
            padded={false}
            className="marrow-main marrow-pane"
            data-workbench-region="stage"
            aria-label="Active Workspace View"
            tabIndex={-1}
          >
            {compareTargetRef !== null ? (
              <div className="marrow-stage-compare">
                <div className="marrow-stage-compare__primary">
                  {stagePrimaryContent}
                </div>
                <section
                  className="marrow-compare-pane"
                  aria-label="Compare Target Snapshot"
                >
                  <div className="marrow-view-header">
                    <div className="marrow-view-title-group">
                      <h2 className="marrow-view-title">
                        {`Compare: ${compareBranchRecord?.name ?? compareTargetRef}`}
                      </h2>
                      <span className="marrow-view-meta">
                        {compareBranchRecord?.snapshot_id ?? "target snapshot"}
                      </span>
                    </div>
                    <div className="marrow-inline-chips">
                      <Button
                        type="button"
                        variant="secondary"
                        compact
                        onClick={() => navigateToView("branches")}
                      >
                        Open Full Branch Diff
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        compact
                        onClick={() =>
                          store.updateQueryImmediate({ compare: undefined })
                        }
                      >
                        Exit Compare
                      </Button>
                    </div>
                  </div>
                  <div className="marrow-compare-body">
                    <div className="marrow-drawer-meta">
                      <div className="marrow-meta-pair">
                        <span className="marrow-meta-key">Active Branch</span>
                        <span className="marrow-meta-val">
                          {`${activeBranch.name} (${activeBranch.snapshot_id})`}
                        </span>
                      </div>
                      <div className="marrow-meta-pair">
                        <span className="marrow-meta-key">Target Branch</span>
                        <span className="marrow-meta-val">
                          {compareBranchRecord !== null
                            ? `${compareBranchRecord.name} (${compareBranchRecord.snapshot_id})`
                            : compareTargetRef}
                        </span>
                      </div>
                      <div className="marrow-meta-pair">
                        <span className="marrow-meta-key">
                          Active Watermarks
                        </span>
                        <span className="marrow-meta-val">
                          {`intended ${activeBranch.last_intended_seq} / observed ${activeBranch.last_observed_seq}`}
                        </span>
                      </div>
                      <div className="marrow-meta-pair">
                        <span className="marrow-meta-key">
                          Target Watermarks
                        </span>
                        <span className="marrow-meta-val">
                          {compareBranchRecord !== null
                            ? `intended ${compareBranchRecord.last_intended_seq} / observed ${compareBranchRecord.last_observed_seq}`
                            : "awaiting branch resolution"}
                        </span>
                      </div>
                    </div>
                  </div>
                </section>
              </div>
            ) : (
              stagePrimaryContent
            )}
          </Surface>

          <div
            className="marrow-sash marrow-sash--inspector"
            data-sash="inspector"
            data-sash-collapsed={
              layout.inspectorCollapsed ? "true" : undefined
            }
            aria-hidden="true"
            onPointerDown={(e) => handleSashPointerDown("inspector", e)}
            onPointerMove={(e) => handleSashPointerMove("inspector", e)}
            onPointerUp={(e) => finishSashPointerDrag("inspector", e)}
            onPointerCancel={(e) => finishSashPointerDrag("inspector", e)}
          />

          <Surface
            as="aside"
            border="left"
            padded={false}
            className="marrow-inspector marrow-pane"
            data-workbench-region="inspector"
            data-collapsed={layout.inspectorCollapsed ? "true" : undefined}
            data-expanded={layout.inspectorExpanded ? "true" : undefined}
            inert={layout.inspectorCollapsed ? true : undefined}
            aria-label="Contextual Inspector"
            tabIndex={-1}
          >
            <div className="marrow-inspector-header">
              <h2 className="marrow-inspector-title">Contextual Inspector</h2>
              <div className="marrow-inspector-actions">
                <Button
                  type="button"
                  variant="secondary"
                  compact
                  aria-pressed={layout.inspectorExpanded}
                  onClick={handleToggleInspectorExpand}
                >
                  {layout.inspectorExpanded
                    ? "Restore Inspector"
                    : "Expand Inspector"}
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  compact
                  title="Collapse Inspector (Ctrl+Alt+I)"
                  onClick={handleToggleInspector}
                >
                  Collapse Inspector
                </Button>
              </div>
            </div>

            <div className="marrow-inspector-body">
              <div className="marrow-drawer-meta">
                <div className="marrow-meta-pair">
                  <span className="marrow-meta-key">Active Branch</span>
                  <span className="marrow-meta-val">{activeBranch.name}</span>
                </div>
                <div className="marrow-meta-pair">
                  <span className="marrow-meta-key">Snapshot ID</span>
                  <span className="marrow-meta-val">
                    {activeBranch.snapshot_id}
                  </span>
                </div>
                <div className="marrow-meta-pair">
                  <span className="marrow-meta-key">Split Watermarks</span>
                  <span className="marrow-meta-val">
                    {`intended ${activeBranch.last_intended_seq} / observed ${activeBranch.last_observed_seq}`}
                  </span>
                </div>
                <div className="marrow-meta-pair">
                  <span className="marrow-meta-key">Schema Bundle ID</span>
                  <span className="marrow-meta-val">
                    {activeSchemaBundleId}
                  </span>
                </div>
              </div>

              <div className="marrow-plane-card">
                <div className="marrow-plane-header">
                  <span className="marrow-field-name">Open Drift Summary</span>
                  <StatusDot
                    status={scopedDrifts.length > 0 ? "drift" : "ok"}
                    label={
                      scopedDrifts.length > 0
                        ? `${scopedDrifts.length} open`
                        : "0 open"
                    }
                    mono
                  />
                </div>
                <div className="marrow-field-list">
                  <div className="marrow-field-row">
                    <div className="marrow-field-top">
                      <span className="marrow-field-name">Scope</span>
                      <span className="marrow-field-value">
                        {activeDetailEntity !== null
                          ? `${activeDetailEntity.kind_id} / ${activeDetailEntity.entity_id}`
                          : selectedKindId.length > 0
                            ? selectedKindId
                            : "All Schema Kinds"}
                      </span>
                    </div>
                  </div>
                  {scopedDrifts.length > 0 ? (
                    <div className="marrow-field-row">
                      <div className="marrow-field-top">
                        <span className="marrow-field-name">
                          {`Branch Total: ${driftRows.length} open`}
                        </span>
                        <Button
                          type="button"
                          variant="secondary"
                          compact
                          onClick={() => navigateToView("drift")}
                        >
                          Open Drift Inbox
                        </Button>
                      </div>
                    </div>
                  ) : null}
                </div>
              </div>

              <div className="marrow-plane-card">
                <div className="marrow-plane-header">
                  <span className="marrow-field-name">
                    Dual-Plane Quick Preview
                  </span>
                  <span className="marrow-kbd-hint">Intended vs Observed</span>
                </div>
                {activeDetailEntity !== null ? (
                  <div className="marrow-field-list">
                    {collectPreviewFieldNames(
                      activeDetailEntity,
                      activeDetailKind,
                    ).map((fieldName) => {
                      const fieldDesc = detailFieldMap.get(fieldName);
                      const intendedVal =
                        activeDetailEntity.intended?.[fieldName];
                      const observedVal =
                        activeDetailEntity.observed?.[fieldName];
                      return (
                        <div key={fieldName} className="marrow-field-row">
                          <span className="marrow-field-name">{fieldName}</span>
                          <div className="marrow-field-top">
                            <span className="marrow-meta-key">Intended</span>
                            <span className="marrow-field-value">
                              {formatPreviewScalar(fieldDesc, intendedVal)}
                            </span>
                          </div>
                          <div className="marrow-field-top">
                            <span className="marrow-meta-key">Observed</span>
                            <span className="marrow-field-value">
                              {formatPreviewScalar(fieldDesc, observedVal)}
                            </span>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                ) : selectedDriftRow !== null ? (
                  <div className="marrow-field-list">
                    <div className="marrow-field-row">
                      <span className="marrow-field-name">
                        {`${selectedDriftRow.kind_id} · ${selectedDriftRow.field_name}`}
                      </span>
                      <div className="marrow-field-top">
                        <span className="marrow-meta-key">Intended</span>
                        <span className="marrow-field-value">
                          {formatPreviewScalar(
                            undefined,
                            selectedDriftRow.intended_value,
                          )}
                        </span>
                      </div>
                      <div className="marrow-field-top">
                        <span className="marrow-meta-key">Observed</span>
                        <span className="marrow-field-value">
                          {formatPreviewScalar(
                            undefined,
                            selectedDriftRow.observed_value,
                          )}
                        </span>
                      </div>
                    </div>
                  </div>
                ) : (
                  <div className="marrow-field-list">
                    <div className="marrow-field-row">
                      <div className="marrow-field-top">
                        <span className="marrow-field-name">Active Kind</span>
                        <span className="marrow-field-value">
                          {activeKindDescriptor?.kind_id ??
                            (selectedKindId || "None")}
                        </span>
                      </div>
                      <div className="marrow-field-top">
                        <span className="marrow-meta-key">Schema Fields</span>
                        <span className="marrow-field-value">
                          {activeKindDescriptor !== null
                            ? `${activeKindDescriptor.fields.length} declared`
                            : "Select an Entity to compare planes"}
                        </span>
                      </div>
                    </div>
                  </div>
                )}
              </div>
            </div>
          </Surface>
        </div>

        <div
          className="marrow-sash marrow-sash--drawer"
          data-sash="drawer"
          data-sash-collapsed={layout.drawerCollapsed ? "true" : undefined}
          aria-hidden="true"
          onPointerDown={(e) => handleSashPointerDown("drawer", e)}
          onPointerMove={(e) => handleSashPointerMove("drawer", e)}
          onPointerUp={(e) => finishSashPointerDrag("drawer", e)}
          onPointerCancel={(e) => finishSashPointerDrag("drawer", e)}
        />

        <Surface
          as="section"
          border="top"
          padded={false}
          className="marrow-bottom-drawer marrow-pane"
          data-workbench-region="drawer"
          data-collapsed={layout.drawerCollapsed ? "true" : undefined}
          inert={layout.drawerCollapsed ? true : undefined}
          aria-label="Bottom Workspace Drawer"
          tabIndex={-1}
        >
          <div className="marrow-bottom-drawer-header">
            <span className="marrow-inspector-title">
              Bottom Workspace Drawer
            </span>
            <div className="marrow-inline-chips">
              <Button
                type="button"
                variant="secondary"
                compact
                onClick={() => navigateToView("branches")}
              >
                Open Branch Diff
              </Button>
              <Button
                type="button"
                variant="secondary"
                compact
                onClick={openProvenanceDrawer}
              >
                Provenance & Revert
              </Button>
              <Button
                type="button"
                variant="ghost"
                compact
                title="Collapse Bottom Drawer (Ctrl+J)"
                onClick={handleToggleBottomDrawer}
              >
                Collapse Drawer
              </Button>
            </div>
          </div>

          <div className="marrow-bottom-drawer-grid">
            <div className="marrow-meta-pair">
              <span className="marrow-meta-key">Staged Branch Status</span>
              <span className="marrow-meta-val">
                {`${activeBranch.name} (${activeBranch.status}) · ${principalCanWrite ? "branch_write" : "read_only"}`}
              </span>
            </div>
            <div className="marrow-meta-pair">
              <span className="marrow-meta-key">Open Drift Queue</span>
              <span className="marrow-meta-val">
                {`${driftRows.length} open on ${activeBranch.name}`}
              </span>
            </div>
            <div className="marrow-meta-pair">
              <span className="marrow-meta-key">Snapshot Lineage</span>
              <span className="marrow-meta-val">
                {`base ${activeBranch.base_snapshot_seq} -> head ${activeBranch.head_snapshot_seq ?? activeBranch.last_snapshot_seq}`}
              </span>
            </div>
          </div>
        </Surface>

        <footer className="marrow-statusbar" aria-label="Workbench Status Bar">
          <div className="marrow-statusbar-group">
            <span className="marrow-statusbar-item">
              {`Branch: ${activeBranch.name} (${activeBranch.snapshot_id})`}
            </span>
            <span className="marrow-statusbar-item">
              {`Drift: ${driftRows.length} open`}
            </span>
          </div>
          <div className="marrow-statusbar-group">
            <span className="marrow-statusbar-item">
              {`Context Epoch: ${contextEpoch}`}
            </span>
            <span className="marrow-statusbar-item">CSP: air-gap</span>
            <button
              type="button"
              className="marrow-statusbar-btn"
              aria-expanded={!layout.drawerCollapsed}
              title="Toggle Bottom Workspace Drawer (Ctrl+J)"
              onClick={handleToggleBottomDrawer}
            >
              Drawer
            </button>
          </div>
        </footer>

        <section
          className="marrow-overlay-host"
          aria-label="Workspace Drawers"
        >
          <TypedFormDrawer
            open={typedFormState !== null}
            branch={activeBranch}
            kind={typedFormState?.kind ?? null}
            existingEntity={typedFormState?.existingEntity ?? null}
            lockedJoinField={typedFormState?.lockedJoinField ?? null}
            principal={principal}
            onRequestCutover={(entity, fromPrincipal) => {
              const targetKind =
                typedFormState?.kind ?? kindDescriptorById.get(entity.kind_id);
              if (targetKind) {
                openOwnershipCutoverDrawer({
                  kind: targetKind,
                  targetEntity: entity,
                  initialFromPrincipal: fromPrincipal,
                });
              }
            }}
            onClose={() => setTypedFormState(null)}
            onCommitted={(targetBranchId) => {
              setTypedFormState(null);
              selectBranch(targetBranchId);
              setRefreshTick((t) => t + 1);
            }}
          />

          <OwnershipCutoverDrawer
            open={cutoverDrawerState !== null}
            kind={cutoverDrawerState?.kind ?? null}
            targetEntity={cutoverDrawerState?.targetEntity ?? null}
            equalsFilters={cutoverDrawerState?.equalsFilters}
            initialFromPrincipal={cutoverDrawerState?.initialFromPrincipal}
            principal={principal}
            onClose={() => setCutoverDrawerState(null)}
            onCutoverComplete={(res) => {
              setCutoverDrawerState(null);
              setBannerError(null);
              setBannerNotice({
                code:
                  res.mode === "release"
                    ? "OWNERSHIP_RELEASED"
                    : "OWNERSHIP_CUTOVER",
                message: formatOwnershipCutoverSummary(res),
              });
              lastHydratedEntityRef.current = null;
              setRefreshTick((t) => t + 1);
            }}
          />

          <BlueprintExpandDrawer
            open={blueprintDrawerState.open}
            branch={activeBranch}
            blueprints={bootstrap?.blueprints ?? []}
            rootKindId={blueprintDrawerState.rootKindId}
            initialBlueprintId={blueprintDrawerState.blueprintId}
            onClose={() =>
              setBlueprintDrawerState({ open: false, rootKindId: "" })
            }
            onCommitted={(targetBranchId, _rootKind, _rootEntityId) => {
              setBlueprintDrawerState({ open: false, rootKindId: "" });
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
            onClose={closeProvenanceDrawer}
            onReverted={(stagingBranchId) => {
              closeProvenanceDrawer();
              selectBranch(stagingBranchId);
              store.navigateToView("branches");
              setRefreshTick((t) => t + 1);
            }}
          />

          <EffectiveAclDrawer
            open={aclDrawerOpen}
            onClose={() => setAclDrawerOpen(false)}
          />

          <BulkDataDrawer
            open={bulkDataOpen}
            branch={activeBranch}
            kinds={kinds}
            activeNamespaceId={activeNamespaceId}
            defaultKindId={selectedKindId}
            onClose={() => setBulkDataOpen(false)}
            onImported={(targetBranchId) => {
              selectBranch(targetBranchId);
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

          <CommandBar
            open={commandBarOpen}
            items={commandItems}
            onClose={() => setCommandBarOpen(false)}
            placeholder="Search Schema Kinds, Branches, or Drift Inbox..."
          />
        </section>
      </div>
    </KeyboardRouter>
  );
}

function createShellWorkbenchStore(): WorkbenchStore {
  return new WorkbenchStore({
    history: createBrowserHistoryAdapter(),
    syncHistory: true,
  });
}

function AuthenticatedShell({
  onSignOut,
  layoutPersistence,
}: {
  onSignOut: (code?: string, message?: string) => void;
  layoutPersistence?: LayoutPersistence;
}) {
  const [store, setStore] = useState<WorkbenchStore>(() =>
    createShellWorkbenchStore(),
  );
  const disposedStoreRef = useRef<WorkbenchStore | null>(null);

  useEffect(() => {
    if (disposedStoreRef.current === store) {
      const fresh = createShellWorkbenchStore();
      disposedStoreRef.current = null;
      setStore(fresh);
      return;
    }
    const owned = store;
    return () => {
      disposedStoreRef.current = owned;
      owned.dispose();
    };
  }, [store]);

  return (
    <ActiveBranchProvider store={store}>
      <ShellWorkspace
        onSignOut={onSignOut}
        layoutPersistence={layoutPersistence}
      />
    </ActiveBranchProvider>
  );
}

export interface AppShellProps {
  readonly layoutPersistence?: LayoutPersistence;
}

export function AppShell({ layoutPersistence }: AppShellProps = {}) {
  const [authenticated, setAuthenticated] = useState<boolean>(() =>
    hasActiveSession(),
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
    <AuthenticatedShell
      layoutPersistence={layoutPersistence}
      onSignOut={(code, message) => {
        setAuthenticated(false);
        setAuthReason({ code, message });
      }}
    />
  );
}
