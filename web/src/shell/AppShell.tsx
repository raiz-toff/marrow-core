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
  IconActivity,
  IconArrowsMaximize,
  IconArrowsMinimize,
  IconGitPullRequest,
  IconLayoutSidebarRight,
  IconMoon,
  IconRefresh,
  IconSearch,
  IconServer,
  IconSettings,
  IconSun,
  IconWorld,
  IconX,
} from "@tabler/icons-react";
import {
  Button,
  CommandBar,
  Surface,
  type CommandItem,
} from "@marrow/ui-primitives";
import {
  AppSidebar,
  type PajamasNavGroup,
  type PajamasNavSubItem,
} from "@/components/app-sidebar";
import { NavUser } from "@/components/nav-user";
import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb";
import { Button as UiButton } from "@/components/ui/button";
import { NsotKindIcon } from "../components/nsot/NsotBadges";
import {
  cleanBranchName,
  describeNsotKind,
  groupKindsByNsotDomain,
  resolveEntityHumanLabel,
} from "../lib/nsotCatalog";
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
  DEFAULT_DARK_TOKENS,
  DEFAULT_LIGHT_TOKENS,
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
import {
  SystemControlView,
  formatPluginDisplayTitle,
  type SettingsSectionId,
} from "../views/SystemControlView";
import { TypedFormDrawer } from "../views/TypedFormDrawer";
import { isSecretRefField } from "../views/schemaHints";
import { AuthGate } from "./AuthGate";
import { BranchSwitcher } from "./BranchSwitcher";
import { KeyboardRouter, type ShellViewId } from "./KeyboardRouter";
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

function filterInheritedPaletteTokens(
  layerTokens: Readonly<Record<string, string>> | undefined,
  layerScheme: string | undefined,
  effectiveScheme: string | undefined,
): Record<string, string> | undefined {
  if (!layerTokens) {
    return undefined;
  }
  const entries = Object.entries(layerTokens);
  if (entries.length === 0) {
    return undefined;
  }
  const layerBase =
    layerScheme === "dark" ? DEFAULT_DARK_TOKENS : DEFAULT_LIGHT_TOKENS;
  const isUnmodifiedDefault = entries.every(
    ([key, val]) => layerBase[key as keyof typeof layerBase] === val,
  );
  if (isUnmodifiedDefault) {
    return undefined;
  }
  if (
    effectiveScheme !== undefined &&
    layerScheme !== undefined &&
    effectiveScheme !== layerScheme
  ) {
    const customOnly: Record<string, string> = {};
    for (const [key, val] of entries) {
      if (layerBase[key as keyof typeof layerBase] !== val) {
        customOnly[key] = val;
      }
    }
    return Object.keys(customOnly).length > 0 ? customOnly : undefined;
  }
  return { ...layerTokens };
}

function resolveEffectiveTheme(
  bootstrap: UIBootstrapPayload | null,
  prefs: UserPreferencesPayload,
): BootstrapTheme {
  const layer2 = bootstrap?.theme ?? {};
  const locked = Boolean(bootstrap?.locked_views?.theme || layer2.locked);
  if (locked) {
    return {
      ...layer2,
      tokens: filterInheritedPaletteTokens(
        layer2.tokens,
        layer2.color_scheme,
        layer2.color_scheme,
      ),
    };
  }
  const chosenPack =
    prefs.theme_id !== undefined && prefs.theme_id.length > 0
      ? bootstrap?.themes?.find((t) => t.id === prefs.theme_id)
      : undefined;
  const effectiveScheme =
    prefs.color_scheme ?? chosenPack?.color_scheme ?? layer2.color_scheme;
  return {
    color_scheme: effectiveScheme,
    density: prefs.density ?? chosenPack?.density ?? layer2.density,
    tokens: chosenPack
      ? chosenPack.tokens
      : filterInheritedPaletteTokens(
          layer2.tokens,
          layer2.color_scheme,
          effectiveScheme,
        ),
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
  const [stylePreset, setStylePreset] = useState<"modern" | "blueprint">(
    "modern",
  );
  const [bootstrap, setBootstrap] = useState<UIBootstrapPayload | null>(null);
  const [preferences, setPreferences] = useState<UserPreferencesPayload>({});
  const [activeThemeSnap, setActiveThemeSnap] = useState(() =>
    tokenSync.getSnapshot(),
  );

  useEffect(() => {
    setActiveThemeSnap(tokenSync.getSnapshot());
    return tokenSync.subscribe((next) => setActiveThemeSnap(next));
  }, [tokenSync]);

  useEffect(() => {
    if (typeof document === "undefined") {
      return;
    }
    if (stylePreset === "blueprint") {
      document.documentElement.setAttribute("data-style", "blueprint");
    } else {
      document.documentElement.removeAttribute("data-style");
    }
  }, [stylePreset]);
  const [systemViewOpen, setSystemViewOpen] = useState<boolean>(() => {
    if (typeof window === "undefined") {
      return false;
    }
    return (
      parseWorkbenchUrl(window.location.pathname, window.location.search)
        .domain === "system"
    );
  });
  const [settingsSection, setSettingsSection] =
    useState<SettingsSectionId>("general");
  const [detailsPanelMode, setDetailsPanelMode] = useState<
    "closed" | "open" | "maximized"
  >("closed");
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

  const openSettingsSection = useCallback(
    (section: SettingsSectionId = "general") => {
      setSettingsSection(section);
      setSystemViewOpen(true);
      if (typeof window !== "undefined") {
        const nextUrl = formatWorkbenchUrl({
          branchRef: activeBranch.name,
          domain: "system",
          query: {},
        });
        window.history.pushState(null, "", nextUrl);
      }
    },
    [activeBranch.name],
  );

  const openSystemView = useCallback(() => {
    openSettingsSection("general");
  }, [openSettingsSection]);

  const selectKindAndNavigate = useCallback(
    (kindId: string) => {
      setSystemViewOpen(false);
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
      setSystemViewOpen(false);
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
          activeSection={settingsSection}
          onSelectSection={(sec) => setSettingsSection(sec)}
          onOpenBulkData={openBulkDataDrawer}
          renderExtensionWorkspace={(plugin) => {
            const fullPageSlot = plugin.slots.find(
              (s) => s.slot_id === "app.full_page",
            );
            if (fullPageSlot && plugin.tier === "webview_iframe") {
              return (
                <IframeSandboxHost
                  plugin={plugin}
                  slot={fullPageSlot}
                  contextEpoch={contextEpoch}
                  branch={activeBranchWire}
                  principalCanWrite={principalCanWrite}
                  tokenSync={tokenSync}
                  onProposeMutation={openExtensionProposalSheet}
                  onNavigate={handleExtensionNavigate}
                  onUpdateModelContext={handleUpdateModelContext}
                />
              );
            }
            const workerActionSlot = plugin.slots.find(
              (s) => s.slot_id === "command.palette_action",
            );
            if (workerActionSlot && plugin.tier === "declarative_worker") {
              return (
                <DeclarativeWorkerHost
                  plugin={plugin}
                  slot={workerActionSlot}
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
              );
            }
            const targetKinds = Array.from(
              new Set(
                plugin.slots.flatMap((s) =>
                  s.target_kinds && s.target_kinds.length > 0
                    ? s.target_kinds
                    : [],
                ),
              ),
            );
            if (targetKinds.length === 0) {
              return null;
            }
            return (
              <Surface as="section" border="all" padded>
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="space-y-0.5">
                    <div className="text-sm font-semibold text-foreground">
                      Open Target Schema Kind View
                    </div>
                    <p className="text-xs text-muted-foreground">
                      Jump directly to an entity collection where this extension
                      mounts its interactive surface.
                    </p>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    {targetKinds.map((kindId) => (
                      <Button
                        key={kindId}
                        type="button"
                        variant="secondary"
                        compact
                        onClick={() => selectKindAndNavigate(kindId)}
                      >
                        {`Open ${kindId}`}
                      </Button>
                    ))}
                  </div>
                </div>
              </Surface>
            );
          }}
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
            allKinds={allKindDescriptors}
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
            onInspectEntity={(kindId, entityId) =>
              openEntityDetail({ kind_id: kindId, entity_id: entityId })
            }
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
          allKinds={allKindDescriptors}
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

  const nsotDomainGroups = useMemo(
    () => groupKindsByNsotDomain(allKindDescriptors),
    [allKindDescriptors],
  );

  const openDraftCount = useMemo(
    () =>
      branches.filter(
        (b) =>
          b.branch_id !== 0 &&
          (b.status === "open" ||
            b.status === "pending_human_approval" ||
            b.status === "conflict_requires_rebase"),
      ).length,
    [branches],
  );

  const activeNsotMeta = useMemo(
    () =>
      activeKindDescriptor !== null
        ? describeNsotKind(activeKindDescriptor)
        : activeFallbackKind !== null
          ? describeNsotKind(activeFallbackKind)
          : null,
    [activeKindDescriptor, activeFallbackKind],
  );

  const activeDetailMeta = useMemo(
    () =>
      activeDetailKind !== null
        ? describeNsotKind(activeDetailKind)
        : activeDetailEntity !== null
          ? describeNsotKind({
              kind_id: activeDetailEntity.kind_id,
              pack_id: "core",
              name: activeDetailEntity.kind_id,
            })
          : null,
    [activeDetailKind, activeDetailEntity],
  );

  const namespaceBreadcrumbLabel =
    activeNamespaceId === DEFAULT_NAMESPACE_ID ? "default" : activeNamespaceId;

  const breadcrumbParts = useMemo<ReadonlyArray<string>>(() => {
    if (systemViewOpen) {
      if (settingsSection.startsWith("ext:")) {
        const extId = settingsSection.slice(4);
        const found = (bootstrap?.plugins ?? []).find((p) => p.id === extId);
        return [
          namespaceBreadcrumbLabel,
          "Settings",
          found ? formatPluginDisplayTitle(found) : extId,
        ];
      }
      const secTitle =
        settingsSection === "appearance"
          ? "Appearance & views"
          : settingsSection === "packs"
            ? "Schema packs"
            : settingsSection === "extensions"
              ? "Extensions"
              : "General";
      return [namespaceBreadcrumbLabel, "Settings", secTitle];
    }
    if (activeFullPageMount !== null) {
      return [
        namespaceBreadcrumbLabel,
        "Settings",
        activeFullPageMount.slot.label ?? activeFullPageMount.plugin.id,
      ];
    }
    if (activeView === "drift") {
      return [namespaceBreadcrumbLabel, "Assurance", "State drift"];
    }
    if (activeView === "branches") {
      return [
        namespaceBreadcrumbLabel,
        "Assurance",
        activeBranch.branch_id === 0
          ? "Change proposals"
          : cleanBranchName(activeBranch.name, activeBranch.branch_id),
      ];
    }
    if (entitiesSubView.mode === "detail" && activeDetailEntity !== null) {
      return [
        namespaceBreadcrumbLabel,
        activeDetailMeta?.domainLabel ?? "Inventory",
        activeDetailMeta?.plural ?? activeDetailEntity.kind_id,
        resolveEntityHumanLabel(activeDetailEntity, activeDetailKind, null),
      ];
    }
    if (entitiesSubView.mode === "relations") {
      const relKind = kindDescriptorById.get(entitiesSubView.rootKindId);
      const relMeta = relKind ? describeNsotKind(relKind) : null;
      return [
        namespaceBreadcrumbLabel,
        relMeta?.domainLabel ?? "Inventory",
        relMeta?.plural ?? entitiesSubView.rootKindId,
        "Topology",
      ];
    }
    return [
      namespaceBreadcrumbLabel,
      activeNsotMeta?.domainLabel ?? "DCIM",
      activeNsotMeta?.plural ?? (selectedKindId || "Inventory"),
    ];
  }, [
    namespaceBreadcrumbLabel,
    systemViewOpen,
    settingsSection,
    bootstrap?.plugins,
    activeFullPageMount,
    activeView,
    activeBranch.branch_id,
    activeBranch.name,
    entitiesSubView,
    activeDetailEntity,
    activeDetailKind,
    activeDetailMeta,
    activeNsotMeta,
    selectedKindId,
    kindDescriptorById,
  ]);

  const pajamasSidebarGroups = useMemo<ReadonlyArray<PajamasNavGroup>>(() => {
    const groups: PajamasNavGroup[] = [];

    for (const group of nsotDomainGroups) {
      const visibleItems = group.items.filter(
        (item) => !item.isSubResource || selectedKindId === item.kindId,
      );
      if (visibleItems.length === 0) {
        continue;
      }
      const groupIcon =
        group.domain === "ipam" ? (
          <IconWorld stroke={1.75} aria-hidden="true" />
        ) : group.domain === "routing" ? (
          <IconActivity stroke={1.75} aria-hidden="true" />
        ) : (
          <IconServer stroke={1.75} aria-hidden="true" />
        );

      groups.push({
        id: group.domain,
        label: group.label,
        icon: groupIcon,
        items: visibleItems.map((entry) => ({
          id: entry.kindId,
          title: entry.plural,
          isActive:
            !systemViewOpen &&
            activeFullPageMount === null &&
            activeView === "entities" &&
            selectedKindId === entry.kindId,
          onSelect: () => selectKindAndNavigate(entry.kindId),
        })),
      });
    }

    groups.push({
      id: "assurance",
      label: "Assurance",
      icon: <IconGitPullRequest stroke={1.75} aria-hidden="true" />,
      items: [
        {
          id: "view-drift",
          title: "State drift",
          isActive:
            !systemViewOpen &&
            activeFullPageMount === null &&
            activeView === "drift",
          count: driftRows.length > 0 ? driftRows.length : undefined,
          onSelect: () => navigateToView("drift"),
        },
        {
          id: "view-branches",
          title: "Change proposals",
          isActive:
            !systemViewOpen &&
            activeFullPageMount === null &&
            activeView === "branches",
          count: openDraftCount > 0 ? openDraftCount : undefined,
          onSelect: () => navigateToView("branches"),
        },
        {
          id: "view-provenance",
          title: "Provenance",
          isActive: provenanceOpen,
          onSelect: openProvenanceDrawer,
        },
      ],
    });

    const installedPlugins = bootstrap?.plugins ?? [];
    const settingsItems: PajamasNavSubItem[] = [
      {
        id: "settings-general",
        title: "General",
        isActive: systemViewOpen && settingsSection === "general",
        onSelect: () => openSettingsSection("general"),
      },
      {
        id: "settings-appearance",
        title: "Appearance & views",
        isActive: systemViewOpen && settingsSection === "appearance",
        onSelect: () => openSettingsSection("appearance"),
      },
      {
        id: "settings-access",
        title: "Access & principals",
        isActive: aclDrawerOpen,
        onSelect: openAclDrawer,
      },
      {
        id: "settings-bulk",
        title: "Bulk import & export",
        isActive: bulkDataOpen,
        onSelect: openBulkDataDrawer,
      },
      {
        id: "settings-packs",
        title: "Schema packs",
        isActive: systemViewOpen && settingsSection === "packs",
        count:
          (bootstrap?.packs.length ?? 0) > 0
            ? bootstrap?.packs.length
            : undefined,
        onSelect: () => openSettingsSection("packs"),
      },
      {
        id: "settings-extensions",
        title: "Extensions",
        isActive: systemViewOpen && settingsSection === "extensions",
        count:
          installedPlugins.length > 0 ? installedPlugins.length : undefined,
        onSelect: () => openSettingsSection("extensions"),
      },
    ];

    installedPlugins.forEach((plugin, idx) => {
      const extSec: SettingsSectionId = `ext:${plugin.id}`;
      const fullPageIdx = fullPageMounts.findIndex(
        (m) => m.plugin.id === plugin.id,
      );
      const fullPageKey =
        fullPageIdx >= 0 ? `${plugin.id}::${fullPageIdx}` : null;
      settingsItems.push({
        id: `settings-ext-${plugin.id}`,
        title: formatPluginDisplayTitle(plugin),
        sectionHeader: idx === 0 ? "Extension settings" : undefined,
        isActive:
          (systemViewOpen && settingsSection === extSec) ||
          (fullPageKey !== null &&
            activeFullPageMount !== null &&
            activeExtensionPageKey === fullPageKey),
        onSelect: () => openSettingsSection(extSec),
      });
    });

    groups.push({
      id: "settings",
      label: "Settings",
      icon: <IconSettings stroke={1.75} aria-hidden="true" />,
      pinnedToBottom: true,
      items: settingsItems,
    });

    return groups;
  }, [
    nsotDomainGroups,
    selectedKindId,
    systemViewOpen,
    settingsSection,
    activeFullPageMount,
    activeExtensionPageKey,
    activeView,
    driftRows.length,
    openDraftCount,
    provenanceOpen,
    aclDrawerOpen,
    bulkDataOpen,
    bootstrap?.packs.length,
    bootstrap?.plugins,
    fullPageMounts,
    selectKindAndNavigate,
    navigateToView,
    openProvenanceDrawer,
    openSettingsSection,
    openAclDrawer,
    openBulkDataDrawer,
  ]);

  const handleToggleColorScheme = useCallback(() => {
    const nextScheme =
      activeThemeSnap.color_scheme === "dark" ? "light" : "dark";
    tokenSync.applyAndBroadcast({ color_scheme: nextScheme });
    void handleUpdatePreferences({
      ...preferences,
      color_scheme: nextScheme,
    });
  }, [
    activeThemeSnap.color_scheme,
    tokenSync,
    handleUpdatePreferences,
    preferences,
  ]);

  const handleToggleDensity = useCallback(() => {
    const nextDensity =
      activeThemeSnap.density === "compact" ? "default" : "compact";
    tokenSync.applyAndBroadcast({ density: nextDensity });
    void handleUpdatePreferences({
      ...preferences,
      density: nextDensity,
    });
  }, [
    activeThemeSnap.density,
    tokenSync,
    handleUpdatePreferences,
    preferences,
  ]);

  const handleSignOutAction = useCallback(() => {
    void logoutSession().finally(() => {
      clearBearerToken();
      resetThemeOverride();
      onSignOut();
    });
  }, [onSignOut]);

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
      onToggleInspector={() => {
        handleToggleInspector();
        setDetailsPanelMode((prev) => (prev === "closed" ? "open" : "closed"));
      }}
      onToggleBottomDrawer={handleToggleBottomDrawer}
      onQuickEntityJump={() => setCommandBarOpen(true)}
      onReviewStagedDiff={() => navigateToView("branches")}
    >
      <div
        ref={attachShellRef}
        className="flex h-dvh w-dvw flex-col overflow-hidden bg-sidebar font-sans text-foreground"
      >
        {/* 1. Pajamas Global Top Bar (48px Chrome — Brand | Search or go to [/] | Branch + Counters + Avatar) */}
        <header
          className="grid h-12 shrink-0 grid-cols-[1fr_minmax(220px,460px)_1fr] items-center gap-4 px-3"
          data-workbench-region="topbar"
          aria-label="Host Shell Toolbar"
          tabIndex={-1}
        >
          <div className="flex min-w-0 items-center gap-2.5 pl-0.5">
            <span
              className="inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] bg-sidebar-primary text-sidebar-primary-foreground"
              aria-hidden="true"
            >
              <svg
                viewBox="0 0 24 24"
                className="size-[15px]"
                fill="none"
                stroke="currentColor"
                strokeWidth={2.1}
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <path d="M4 18V6l8 7 8-7v12" />
              </svg>
            </span>
            <span className="truncate text-sm font-semibold tracking-tight text-sidebar-foreground">
              Marrow
            </span>
          </div>

          <button
            type="button"
            aria-label="Open Command Bar"
            title="Search or go to (Cmd+K / Ctrl+K)"
            onClick={() => setCommandBarOpen(true)}
            className="flex h-8 w-full min-w-0 items-center justify-between gap-2 rounded-lg border border-border bg-card px-2.5 text-[13px] text-muted-foreground transition-colors hover:border-ring/50 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <span className="inline-flex min-w-0 items-center gap-2 truncate">
              <IconSearch
                stroke={1.8}
                className="size-3.5 shrink-0"
                aria-hidden="true"
              />
              <span className="truncate">Search or go to…</span>
            </span>
            <kbd className="inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded border border-border bg-muted px-1 font-mono text-[11px] text-muted-foreground">
              /
            </kbd>
          </button>

          <div className="flex min-w-0 items-center justify-end gap-1.5">
            <BranchSwitcher />

            <div
              className="mx-0.5 h-[18px] w-px shrink-0 bg-sidebar-border"
              aria-hidden="true"
            />

            <button
              type="button"
              onClick={() => navigateToView("drift")}
              aria-label={`Open State Drift (${driftRows.length})`}
              title={`State drift (${driftRows.length})`}
              className="inline-flex h-[30px] items-center gap-1 rounded-lg px-2 text-xs font-medium tabular-nums text-sidebar-foreground transition-colors hover:bg-sidebar-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <IconActivity
                stroke={1.8}
                className="size-3.5 shrink-0"
                aria-hidden="true"
              />
              <span>{driftRows.length}</span>
            </button>

            <button
              type="button"
              onClick={() => navigateToView("branches")}
              aria-label={`Open Change Proposals (${openDraftCount})`}
              title={`Change proposals (${openDraftCount})`}
              className="inline-flex h-[30px] items-center gap-1 rounded-lg px-2 text-xs font-medium tabular-nums text-sidebar-foreground transition-colors hover:bg-sidebar-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              <IconGitPullRequest
                stroke={1.8}
                className="size-3.5 shrink-0"
                aria-hidden="true"
              />
              <span>{openDraftCount}</span>
            </button>

            <UiButton
              type="button"
              variant="ghost"
              size="icon-sm"
              aria-label="Toggle Color Theme"
              title={
                activeThemeSnap.color_scheme === "dark"
                  ? "Switch to Light Mode"
                  : "Switch to Dark Mode"
              }
              onClick={handleToggleColorScheme}
            >
              {activeThemeSnap.color_scheme === "dark" ? (
                <IconSun
                  stroke={1.7}
                  className="size-4"
                  aria-hidden="true"
                />
              ) : (
                <IconMoon
                  stroke={1.7}
                  className="size-4"
                  aria-hidden="true"
                />
              )}
            </UiButton>

            <NavUser
              principalId={principal?.principal_id ?? "Operator"}
              principalType={principal?.principal_type ?? "human"}
              colorScheme={activeThemeSnap.color_scheme}
              density={activeThemeSnap.density}
              onToggleColorScheme={handleToggleColorScheme}
              onToggleDensity={handleToggleDensity}
              onOpenBulkData={openBulkDataDrawer}
              onOpenSystemView={openSystemView}
              onOpenAcl={openAclDrawer}
              onSignOut={handleSignOutAction}
            />
          </div>
        </header>

        {/* 2. Body Row: Pajamas Left Sidebar + Co-Primary Rounded Panel Stage */}
        <div className="flex min-h-0 flex-1 overflow-hidden">
          <AppSidebar
            collapsed={layout.navCollapsed}
            onToggleCollapse={handleToggleNav}
            namespaceProps={{
              activeNamespaceId,
              onSelectNamespace: handleSelectNamespace,
              refreshTick,
            }}
            groups={pajamasSidebarGroups}
          />

          <div className="flex min-h-0 min-w-0 flex-1 items-stretch gap-2 pr-2 pb-2">
            {/* Current Context Panel (Static Panel) */}
            {detailsPanelMode !== "maximized" ? (
              <main
                data-workbench-region="stage"
                aria-label="Active Workspace View"
                className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-xl border border-border bg-background"
              >
                <div className="flex h-10 shrink-0 items-center justify-between gap-3 border-b border-border px-4">
                  <Breadcrumb>
                    <BreadcrumbList>
                      {breadcrumbParts.map((part, idx) => {
                        const isLast = idx === breadcrumbParts.length - 1;
                        return (
                          <React.Fragment key={`${idx}-${part}`}>
                            {idx > 0 ? <BreadcrumbSeparator /> : null}
                            <BreadcrumbItem>
                              {isLast ? (
                                <BreadcrumbPage className="font-semibold">
                                  {part}
                                </BreadcrumbPage>
                              ) : (
                                <span>{part}</span>
                              )}
                            </BreadcrumbItem>
                          </React.Fragment>
                        );
                      })}
                    </BreadcrumbList>
                  </Breadcrumb>

                  <div className="flex shrink-0 items-center gap-1.5">
                    {activeBranch.branch_id !== 0 &&
                    activeView !== "branches" ? (
                      <UiButton
                        type="button"
                        variant="outline"
                        size="sm"
                        className="h-7 text-xs"
                        onClick={() => navigateToView("branches")}
                      >
                        Review Change
                      </UiButton>
                    ) : null}

                    <UiButton
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="h-7 gap-1.5 px-2 text-xs text-muted-foreground hover:text-foreground"
                      disabled={loading}
                      onClick={() => setRefreshTick((t) => t + 1)}
                    >
                      <IconRefresh
                        stroke={1.7}
                        className="size-3.5"
                        aria-hidden="true"
                      />
                      <span>Refresh</span>
                    </UiButton>

                    <UiButton
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label="Toggle details panel"
                      aria-expanded={detailsPanelMode !== "closed"}
                      title="Toggle details panel"
                      onClick={() =>
                        setDetailsPanelMode((prev) =>
                          prev === "closed" ? "open" : "closed",
                        )
                      }
                    >
                      <IconLayoutSidebarRight
                        stroke={1.7}
                        className="size-4"
                        aria-hidden="true"
                      />
                    </UiButton>
                  </div>
                </div>

                <div className="marrow-main flex-1 overflow-y-auto">
                  <div className="mx-auto flex w-full max-w-[1440px] flex-col gap-6 p-6">
                    {stagePrimaryContent}
                  </div>
                </div>
              </main>
            ) : null}

            {/* Details Panel (Dynamic Co-Primary Sibling Panel) */}
            {detailsPanelMode !== "closed" ? (
              <aside
                data-workbench-region="inspector"
                aria-label="Details panel"
                className={
                  detailsPanelMode === "maximized"
                    ? "flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden rounded-xl border border-border bg-background"
                    : "flex min-h-0 w-[clamp(320px,35vw,440px)] shrink-0 flex-col overflow-hidden rounded-xl border border-border bg-background"
                }
              >
                <div className="flex h-10 shrink-0 items-center justify-between gap-2 border-b border-border px-4">
                  <span className="truncate text-[13px] font-semibold text-foreground">
                    Details
                  </span>
                  <div className="flex items-center gap-1">
                    <UiButton
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={
                        detailsPanelMode === "maximized"
                          ? "Restore details panel"
                          : "Maximize details panel"
                      }
                      title={
                        detailsPanelMode === "maximized"
                          ? "Restore panel"
                          : "Maximize panel"
                      }
                      onClick={() => {
                        handleToggleInspectorExpand();
                        setDetailsPanelMode((prev) =>
                          prev === "maximized" ? "open" : "maximized",
                        );
                      }}
                    >
                      {detailsPanelMode === "maximized" ? (
                        <IconArrowsMinimize
                          stroke={1.7}
                          className="size-3.5"
                          aria-hidden="true"
                        />
                      ) : (
                        <IconArrowsMaximize
                          stroke={1.7}
                          className="size-3.5"
                          aria-hidden="true"
                        />
                      )}
                    </UiButton>
                    <UiButton
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label="Close details panel"
                      title="Close details panel"
                      onClick={() => setDetailsPanelMode("closed")}
                    >
                      <IconX
                        stroke={1.7}
                        className="size-4"
                        aria-hidden="true"
                      />
                    </UiButton>
                  </div>
                </div>

                <div className="flex-1 space-y-4 overflow-y-auto p-4 text-sm">
                  <div className="rounded-lg border border-border p-3">
                    <div className="text-xs font-medium text-muted-foreground">
                      Active Context
                    </div>
                    <div className="mt-1 font-mono text-xs font-semibold text-foreground">
                      {`${namespaceBreadcrumbLabel} · ${cleanBranchName(activeBranch.name, activeBranch.branch_id)} (${activeBranch.snapshot_id})`}
                    </div>
                  </div>

                  {activeDetailEntity !== null ? (
                    <div className="space-y-2 rounded-lg border border-border p-3">
                      <div className="text-xs font-medium text-muted-foreground">
                        Selected Entity
                      </div>
                      <div className="font-semibold text-foreground">
                        {resolveEntityHumanLabel(
                          activeDetailEntity,
                          activeDetailKind,
                          null,
                        )}
                      </div>
                      <div className="marrow-mono font-mono text-xs text-muted-foreground">
                        {`${activeDetailEntity.kind_id} · ${activeDetailEntity.entity_id}`}
                      </div>
                      <div className="pt-1">
                        <Button
                          type="button"
                          variant="secondary"
                          compact
                          onClick={() =>
                            store.openRelations(
                              activeDetailEntity.kind_id,
                              activeDetailEntity.entity_id,
                              activeDetailEntity,
                            )
                          }
                        >
                          Inspect Topology
                        </Button>
                      </div>
                    </div>
                  ) : null}

                  <div className="space-y-2 rounded-lg border border-border p-3">
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-xs font-medium text-muted-foreground">
                        Scoped State Drift
                      </span>
                      <span className="font-mono text-xs font-semibold text-foreground">
                        {scopedDrifts.length}
                      </span>
                    </div>
                    {scopedDrifts.length === 0 ? (
                      <p className="text-xs text-muted-foreground">
                        No open drift records in current scope.
                      </p>
                    ) : (
                      <div className="flex flex-wrap gap-2 pt-1">
                        <Button
                          type="button"
                          variant="secondary"
                          compact
                          onClick={() => openAdoptDriftDrawer(scopedDrifts)}
                        >
                          Adopt Drift
                        </Button>
                        <Button
                          type="button"
                          variant="ghost"
                          compact
                          onClick={() => navigateToView("drift")}
                        >
                          Open Drift Inbox
                        </Button>
                      </div>
                    )}
                  </div>
                </div>
              </aside>
            ) : null}
          </div>
        </div>

        <section
          className="marrow-overlay-host"
          aria-label="Workspace Drawers"
        >
          <TypedFormDrawer
            open={typedFormState !== null}
            branch={activeBranch}
            kind={typedFormState?.kind ?? null}
            allKinds={allKindDescriptors}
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
