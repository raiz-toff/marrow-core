import {
  assertSafeBranchId,
  type ActiveUiContextPayload,
} from "../api/client";
import { sanitizeSecretPayload } from "../api/secretMask";
import type { BranchRecord, EntityRecord } from "../api/types";
import {
  formatWorkbenchUrl,
  parseWorkbenchUrl,
  routesEqual,
  routesHaveSamePath,
  type WorkbenchDomain,
  type WorkbenchDrawerId,
  type WorkbenchQuery,
  type WorkbenchRoute,
} from "./urlRouteCodec";

export interface Subscribable<T> {
  subscribe(listener: () => void): () => void;
  getSnapshot(): T;
}

export type EntitiesSubViewState =
  | { readonly mode: "list" }
  | { readonly mode: "detail"; readonly entity: EntityRecord }
  | {
      readonly mode: "relations";
      readonly rootKindId: string;
      readonly rootEntityId: string;
      readonly previousEntity: EntityRecord | null;
    };

export interface HistoryAdapter {
  getLocation(): { pathname: string; search: string };
  pushUrl(url: string): void;
  replaceUrl(url: string): void;
  subscribePopState(listener: () => void): () => void;
}

export interface WorkbenchSnapshot {
  readonly branches: ReadonlyArray<BranchRecord>;
  readonly activeBranchId: number;
  readonly activeBranch: BranchRecord;
  readonly contextEpoch: number;
  readonly route: WorkbenchRoute;
  readonly activeView: "entities" | "branches" | "drift";
  readonly activeExtensionPageKey: string | null;
  readonly selectedKindId: string;
  readonly entitiesSubView: EntitiesSubViewState;
  readonly pendingEntityRoute: {
    readonly kindId: string;
    readonly entityId: string;
    readonly lens?: string;
  } | null;
  readonly query: WorkbenchQuery;
  readonly pluginModelContext: Readonly<
    Record<string, Record<string, unknown>>
  >;
}

export interface WorkbenchStoreOptions {
  readonly initialBranchId?: number;
  readonly initialBranches?: ReadonlyArray<BranchRecord>;
  readonly history?: HistoryAdapter | null;
  readonly replaceDebounceMs?: number;
  readonly syncHistory?: boolean;
  readonly onPublishActiveContext?: (payload: ActiveUiContextPayload) => void;
  readonly contextPublishDebounceMs?: number;
}

export const MAIN_BRANCH_FALLBACK: BranchRecord = {
  branch_id: 0,
  name: "main",
  parent_branch_id: null,
  base_snapshot_seq: 0,
  head_snapshot_seq: 0,
  last_snapshot_seq: 0,
  last_intended_seq: 0,
  last_observed_seq: 0,
  pinned_schema_bundle_id: "",
  status: "open",
  pin_state: "pinned",
  hot_pin_expires_at: null,
  snapshot_id: "0@0",
};

const DEFAULT_REPLACE_DEBOUNCE_MS = 350;
const DEFAULT_CONTEXT_PUBLISH_DEBOUNCE_MS = 350;
const MAX_SELECTED_ENTITY_IDS = 64;
const MAX_PLUGIN_CONTEXT_PLUGINS = 16;
const MAX_PLUGIN_CONTEXT_KEYS = 32;
const MAX_PLUGIN_CONTEXT_BYTES = 4096;

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function sanitizeBoundedPluginContext(
  raw: Record<string, unknown>,
): Record<string, unknown> {
  const sanitized = sanitizeSecretPayload(raw);
  if (!isPlainRecord(sanitized)) {
    return {};
  }
  const bounded: Record<string, unknown> = {};
  let count = 0;
  for (const [key, val] of Object.entries(sanitized)) {
    if (
      key.length === 0 ||
      key === "__proto__" ||
      key === "constructor" ||
      key === "prototype" ||
      val === undefined
    ) {
      continue;
    }
    bounded[key] = val;
    count += 1;
    try {
      if (JSON.stringify(bounded).length > MAX_PLUGIN_CONTEXT_BYTES) {
        delete bounded[key];
        count -= 1;
        break;
      }
    } catch {
      delete bounded[key];
      count -= 1;
    }
    if (count >= MAX_PLUGIN_CONTEXT_KEYS) {
      break;
    }
  }
  return bounded;
}

export function createBrowserHistoryAdapter(): HistoryAdapter | null {
  if (
    typeof window === "undefined" ||
    typeof window.location === "undefined" ||
    typeof window.history === "undefined"
  ) {
    return null;
  }

  return {
    getLocation() {
      return {
        pathname: window.location.pathname || "/",
        search: window.location.search || "",
      };
    },
    pushUrl(url: string) {
      window.history.pushState(null, "", url);
    },
    replaceUrl(url: string) {
      window.history.replaceState(null, "", url);
    },
    subscribePopState(listener: () => void) {
      const handler = () => {
        listener();
      };
      window.addEventListener("popstate", handler);
      return () => {
        window.removeEventListener("popstate", handler);
      };
    },
  };
}

function findBranchByRef(
  branches: ReadonlyArray<BranchRecord>,
  branchRef: string,
): BranchRecord | undefined {
  if (/^\d+$/.test(branchRef)) {
    const parsedId = Number(branchRef);
    if (Number.isSafeInteger(parsedId) && parsedId >= 0) {
      return branches.find((item) => item.branch_id === parsedId);
    }
  }
  return branches.find((item) => item.name === branchRef);
}

function resolveActiveBranchRecord(
  branches: ReadonlyArray<BranchRecord>,
  branchId: number,
): BranchRecord {
  const matched = branches.find((item) => item.branch_id === branchId);
  if (matched !== undefined) {
    return matched;
  }
  return {
    ...MAIN_BRANCH_FALLBACK,
    branch_id: branchId,
    name: branchId === 0 ? "main" : `branch-${branchId}`,
    snapshot_id: `${branchId}@0`,
  };
}

function computeBranchRef(
  branches: ReadonlyArray<BranchRecord>,
  branchId: number,
  pendingBranchRef: string | null,
): string {
  if (pendingBranchRef !== null && pendingBranchRef.length > 0) {
    return pendingBranchRef;
  }
  const matched = branches.find((item) => item.branch_id === branchId);
  if (matched !== undefined && matched.name.trim().length > 0) {
    return matched.name.trim();
  }
  return branchId === 0 ? "main" : String(branchId);
}

function buildPendingEntityRoute(
  kindId: string,
  entityId: string,
  lens?: string,
): {
  readonly kindId: string;
  readonly entityId: string;
  readonly lens?: string;
} {
  if (lens !== undefined && lens.length > 0) {
    return { kindId, entityId, lens };
  }
  return { kindId, entityId };
}

function resolveRouteEntityId(
  subView: EntitiesSubViewState,
  pendingEntityRoute: WorkbenchSnapshot["pendingEntityRoute"],
): string | undefined {
  if (subView.mode === "detail") {
    return subView.entity.entity_id;
  }
  if (subView.mode === "relations") {
    return subView.rootEntityId;
  }
  return pendingEntityRoute?.entityId;
}

function buildWorkbenchRoute(params: {
  branchRef: string;
  activeView: "entities" | "branches" | "drift";
  activeExtensionPageKey: string | null;
  selectedKindId: string;
  entityId?: string;
  query: WorkbenchQuery;
}): WorkbenchRoute {
  const domain: WorkbenchDomain =
    params.activeExtensionPageKey !== null ? "ext" : params.activeView;

  if (domain === "ext") {
    return {
      isRootDefault: false,
      branchRef: params.branchRef,
      domain,
      ...(params.activeExtensionPageKey
        ? { targetId: params.activeExtensionPageKey }
        : {}),
      query: params.query,
    };
  }

  if (domain === "entities") {
    const hasKind = params.selectedKindId.length > 0;
    const hasEntity =
      hasKind && params.entityId !== undefined && params.entityId.length > 0;
    return {
      isRootDefault: false,
      branchRef: params.branchRef,
      domain,
      ...(hasKind ? { targetId: params.selectedKindId } : {}),
      ...(hasEntity ? { entityId: params.entityId } : {}),
      query: params.query,
    };
  }

  return {
    isRootDefault: false,
    branchRef: params.branchRef,
    domain,
    query: params.query,
  };
}

function mergeWorkbenchQuery(
  current: WorkbenchQuery,
  patch: Partial<WorkbenchQuery>,
): WorkbenchQuery {
  const merged: Record<string, unknown> = { ...current };
  for (const [key, value] of Object.entries(patch)) {
    if (value === undefined || value === null || value === "") {
      delete merged[key];
    } else {
      merged[key] = value;
    }
  }
  const inspect = merged.inspect as WorkbenchDrawerId | undefined;
  if (inspect === undefined) {
    delete merged.inspect;
  }
  return merged as WorkbenchQuery;
}

function queriesEqual(a: WorkbenchQuery, b: WorkbenchQuery): boolean {
  const aEntries = Object.entries(a).filter(([, val]) => val !== undefined);
  const bEntries = Object.entries(b).filter(([, val]) => val !== undefined);
  if (aEntries.length !== bEntries.length) {
    return false;
  }
  const bRecord = b as Record<string, unknown>;
  for (const [key, val] of aEntries) {
    if (!Object.is(val, bRecord[key])) {
      return false;
    }
  }
  return true;
}

function fallbackBranchIdFromList(
  branches: ReadonlyArray<BranchRecord>,
): number {
  const mainEntry = branches.find((item) => item.branch_id === 0);
  if (mainEntry !== undefined) {
    return mainEntry.branch_id;
  }
  const first = branches[0];
  return first !== undefined ? first.branch_id : 0;
}

export class WorkbenchStore implements Subscribable<WorkbenchSnapshot> {
  private readonly listeners = new Set<() => void>();
  private readonly history: HistoryAdapter | null;
  private readonly replaceDebounceMs: number;
  private readonly contextPublishDebounceMs: number;
  private contextPublisher: ((payload: ActiveUiContextPayload) => void) | null =
    null;
  private unsubscribePopState: (() => void) | null = null;
  private debounceTimer: ReturnType<typeof setTimeout> | null = null;
  private contextPublishTimer: ReturnType<typeof setTimeout> | null = null;
  private hasPendingHistoryReplace = false;
  private pendingBranchRef: string | null = null;
  private reportedSelectedEntityIds: ReadonlyArray<string> = [];
  private disposed = false;
  private snapshot: WorkbenchSnapshot;

  constructor(options?: WorkbenchStoreOptions) {
    this.subscribe = this.subscribe.bind(this);
    this.getSnapshot = this.getSnapshot.bind(this);
    this.dispose = this.dispose.bind(this);
    this.setBranches = this.setBranches.bind(this);
    this.ensureDefaultKind = this.ensureDefaultKind.bind(this);
    this.selectBranch = this.selectBranch.bind(this);
    this.navigateToView = this.navigateToView.bind(this);
    this.selectKind = this.selectKind.bind(this);
    this.openEntityDetail = this.openEntityDetail.bind(this);
    this.setPendingEntitySeed = this.setPendingEntitySeed.bind(this);
    this.resolveInspectedEntity = this.resolveInspectedEntity.bind(this);
    this.clearMissingInspectedEntity =
      this.clearMissingInspectedEntity.bind(this);
    this.openRelations = this.openRelations.bind(this);
    this.openExtensionPage = this.openExtensionPage.bind(this);
    this.updateQueryImmediate = this.updateQueryImmediate.bind(this);
    this.updateQueryTransient = this.updateQueryTransient.bind(this);
    this.flushPendingHistory = this.flushPendingHistory.bind(this);
    this.setContextPublisher = this.setContextPublisher.bind(this);
    this.reportSelectedEntityIds = this.reportSelectedEntityIds.bind(this);
    this.setPluginModelContext = this.setPluginModelContext.bind(this);

    const syncHistory = options?.syncHistory !== false;
    this.history = !syncHistory
      ? null
      : options?.history !== undefined
        ? options.history
        : createBrowserHistoryAdapter();

    const rawDebounce = options?.replaceDebounceMs;
    this.replaceDebounceMs =
      typeof rawDebounce === "number" &&
      Number.isFinite(rawDebounce) &&
      rawDebounce >= 0
        ? rawDebounce
        : DEFAULT_REPLACE_DEBOUNCE_MS;

    const rawContextDebounce = options?.contextPublishDebounceMs;
    this.contextPublishDebounceMs =
      typeof rawContextDebounce === "number" &&
      Number.isFinite(rawContextDebounce) &&
      rawContextDebounce >= 0
        ? rawContextDebounce
        : DEFAULT_CONTEXT_PUBLISH_DEBOUNCE_MS;

    this.contextPublisher = options?.onPublishActiveContext ?? null;

    const branches: ReadonlyArray<BranchRecord> =
      options?.initialBranches && options.initialBranches.length > 0
        ? [...options.initialBranches]
        : [MAIN_BRANCH_FALLBACK];

    let activeBranchId = assertSafeBranchId(options?.initialBranchId ?? 0);
    let activeView: "entities" | "branches" | "drift" = "entities";
    let activeExtensionPageKey: string | null = null;
    let selectedKindId = "";
    let pendingEntityRoute: WorkbenchSnapshot["pendingEntityRoute"] = null;
    let query: WorkbenchQuery = parseWorkbenchUrl("/", "").query;

    if (this.history !== null) {
      const loc = this.history.getLocation();
      const parsed = parseWorkbenchUrl(loc.pathname, loc.search);
      if (!parsed.isRootDefault) {
        const matchedBranch = findBranchByRef(branches, parsed.branchRef);
        if (matchedBranch !== undefined) {
          activeBranchId = matchedBranch.branch_id;
          this.pendingBranchRef = null;
        } else {
          this.pendingBranchRef = parsed.branchRef;
        }
        activeView =
          parsed.domain === "ext" || parsed.domain === "system"
            ? "entities"
            : parsed.domain;
        activeExtensionPageKey =
          parsed.domain === "ext" ? (parsed.targetId ?? null) : null;
        selectedKindId =
          parsed.domain === "entities" && parsed.targetId
            ? parsed.targetId
            : "";
        pendingEntityRoute =
          parsed.domain === "entities" && parsed.targetId && parsed.entityId
            ? buildPendingEntityRoute(
                parsed.targetId,
                parsed.entityId,
                parsed.query.lens,
              )
            : null;
        query = parsed.query;
      }

      this.unsubscribePopState = this.history.subscribePopState(() => {
        this.handlePopState();
      });
    }

    const activeBranch = resolveActiveBranchRecord(branches, activeBranchId);
    const branchRef = computeBranchRef(
      branches,
      activeBranchId,
      this.pendingBranchRef,
    );
    const entitiesSubView: EntitiesSubViewState = { mode: "list" };
    const route = buildWorkbenchRoute({
      branchRef,
      activeView,
      activeExtensionPageKey,
      selectedKindId,
      entityId: resolveRouteEntityId(entitiesSubView, pendingEntityRoute),
      query,
    });

    this.snapshot = {
      branches,
      activeBranchId,
      activeBranch,
      contextEpoch: 1,
      route,
      activeView,
      activeExtensionPageKey,
      selectedKindId,
      entitiesSubView,
      pendingEntityRoute,
      query,
      pluginModelContext: {},
    };
  }

  subscribe(listener: () => void): () => void {
    if (this.disposed) {
      return () => {};
    }
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  getSnapshot(): WorkbenchSnapshot {
    return this.snapshot;
  }

  setContextPublisher(
    fn: ((payload: ActiveUiContextPayload) => void) | null,
  ): void {
    if (this.disposed) {
      return;
    }
    this.contextPublisher = fn;
    if (fn === null) {
      this.clearContextPublishTimer();
    }
  }

  reportSelectedEntityIds(ids: ReadonlyArray<string>): void {
    if (this.disposed) {
      return;
    }
    const normalized: string[] = [];
    for (const raw of ids) {
      if (typeof raw !== "string") {
        continue;
      }
      const clean = sanitizeSecretPayload(raw.trim());
      if (clean.length > 0 && !normalized.includes(clean)) {
        normalized.push(clean);
        if (normalized.length >= MAX_SELECTED_ENTITY_IDS) {
          break;
        }
      }
    }

    const prev = this.reportedSelectedEntityIds;
    if (
      prev.length === normalized.length &&
      prev.every((val, idx) => val === normalized[idx])
    ) {
      return;
    }

    this.reportedSelectedEntityIds = normalized;
    this.scheduleContextPublish();
  }

  setPluginModelContext(
    pluginId: string,
    context: Record<string, unknown>,
  ): void {
    if (this.disposed) {
      return;
    }
    const cleanId = sanitizeSecretPayload(pluginId.trim());
    if (
      cleanId.length === 0 ||
      cleanId === "__proto__" ||
      cleanId === "constructor" ||
      cleanId === "prototype"
    ) {
      return;
    }
    const bounded = isPlainRecord(context)
      ? sanitizeBoundedPluginContext(context)
      : {};
    const prevMap = this.snapshot.pluginModelContext;
    const prevEntry = prevMap[cleanId];
    const nextHasKeys = Object.keys(bounded).length > 0;

    if (!nextHasKeys && prevEntry === undefined) {
      return;
    }
    if (
      nextHasKeys &&
      prevEntry !== undefined &&
      JSON.stringify(prevEntry) === JSON.stringify(bounded)
    ) {
      return;
    }

    const nextEntries = Object.entries(prevMap).filter(
      ([key]) => key !== cleanId,
    );
    if (nextHasKeys) {
      while (nextEntries.length >= MAX_PLUGIN_CONTEXT_PLUGINS) {
        nextEntries.shift();
      }
      nextEntries.push([cleanId, bounded]);
    }

    const nextMap: Record<string, Record<string, unknown>> = {};
    for (const [key, val] of nextEntries) {
      nextMap[key] = val;
    }

    this.snapshot = {
      ...this.snapshot,
      pluginModelContext: nextMap,
    };
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  dispose(): void {
    this.disposed = true;
    this.clearDebounceTimer();
    this.clearContextPublishTimer();
    this.contextPublisher = null;
    this.hasPendingHistoryReplace = false;
    if (this.unsubscribePopState !== null) {
      this.unsubscribePopState();
      this.unsubscribePopState = null;
    }
    this.listeners.clear();
  }

  setBranches(nextBranches: ReadonlyArray<BranchRecord>): void {
    const prev = this.snapshot;
    const normalized: ReadonlyArray<BranchRecord> =
      nextBranches.length > 0 ? [...nextBranches] : [MAIN_BRANCH_FALLBACK];

    let nextActiveBranchId = prev.activeBranchId;
    if (this.pendingBranchRef !== null) {
      const resolved = findBranchByRef(normalized, this.pendingBranchRef);
      this.pendingBranchRef = null;
      if (resolved !== undefined) {
        nextActiveBranchId = resolved.branch_id;
      } else {
        nextActiveBranchId = fallbackBranchIdFromList(normalized);
      }
    } else if (!normalized.some((item) => item.branch_id === nextActiveBranchId)) {
      nextActiveBranchId = fallbackBranchIdFromList(normalized);
    }

    const nextActiveBranch = resolveActiveBranchRecord(
      normalized,
      nextActiveBranchId,
    );
    const branchChanged = nextActiveBranchId !== prev.activeBranchId;
    const epochChanged =
      branchChanged ||
      nextActiveBranch.snapshot_id !== prev.activeBranch.snapshot_id;

    const nextSubView = prev.entitiesSubView;
    const nextPendingEntity = prev.pendingEntityRoute;

    const branchRef = computeBranchRef(
      normalized,
      nextActiveBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: prev.activeView,
      activeExtensionPageKey: prev.activeExtensionPageKey,
      selectedKindId: prev.selectedKindId,
      entityId: resolveRouteEntityId(nextSubView, nextPendingEntity),
      query: prev.query,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);

    this.snapshot = {
      ...prev,
      branches: normalized,
      activeBranchId: nextActiveBranchId,
      activeBranch: nextActiveBranch,
      contextEpoch: epochChanged ? prev.contextEpoch + 1 : prev.contextEpoch,
      route: routeChanged ? nextRoute : prev.route,
      entitiesSubView: nextSubView,
      pendingEntityRoute: nextPendingEntity,
    };

    if (routeChanged) {
      this.replaceUrlImmediate(nextRoute);
    }
    if (branchChanged || epochChanged || routeChanged) {
      this.scheduleContextPublish();
    }
    this.notifyListeners();
  }

  ensureDefaultKind(availableKindIds: ReadonlyArray<string>): void {
    const prev = this.snapshot;
    if (prev.pendingEntityRoute !== null) {
      return;
    }
    if (
      prev.selectedKindId.length > 0 &&
      availableKindIds.includes(prev.selectedKindId)
    ) {
      return;
    }

    const fallbackKind = availableKindIds[0] ?? "";
    if (fallbackKind === prev.selectedKindId) {
      return;
    }

    const nextSubView: EntitiesSubViewState = { mode: "list" };
    const nextQuery =
      prev.query.lens !== undefined
        ? mergeWorkbenchQuery(prev.query, { lens: undefined })
        : prev.query;
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: prev.activeView,
      activeExtensionPageKey: prev.activeExtensionPageKey,
      selectedKindId: fallbackKind,
      entityId: undefined,
      query: nextQuery,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);
    this.snapshot = {
      ...prev,
      selectedKindId: fallbackKind,
      entitiesSubView: nextSubView,
      query: nextQuery,
      route: routeChanged ? nextRoute : prev.route,
    };

    if (routeChanged) {
      this.replaceUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  selectBranch(branchId: number): void {
    const safeId = assertSafeBranchId(branchId);
    const prev = this.snapshot;
    this.pendingBranchRef = null;

    const nextActiveBranch = resolveActiveBranchRecord(prev.branches, safeId);
    const branchChanged = safeId !== prev.activeBranchId;
    const epochChanged =
      branchChanged ||
      nextActiveBranch.snapshot_id !== prev.activeBranch.snapshot_id;

    const nextSubView = prev.entitiesSubView;
    const nextPendingEntity = prev.pendingEntityRoute;

    const branchRef = computeBranchRef(prev.branches, safeId, null);
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: prev.activeView,
      activeExtensionPageKey: prev.activeExtensionPageKey,
      selectedKindId: prev.selectedKindId,
      entityId: resolveRouteEntityId(nextSubView, nextPendingEntity),
      query: prev.query,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);
    if (!branchChanged && !epochChanged && !routeChanged) {
      return;
    }

    this.flushPendingHistory();
    this.snapshot = {
      ...prev,
      activeBranchId: safeId,
      activeBranch: nextActiveBranch,
      contextEpoch: epochChanged ? prev.contextEpoch + 1 : prev.contextEpoch,
      entitiesSubView: nextSubView,
      pendingEntityRoute: nextPendingEntity,
      route: routeChanged ? nextRoute : prev.route,
    };

    if (routeChanged) {
      this.pushUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  navigateToView(view: "entities" | "branches" | "drift"): void {
    const prev = this.snapshot;
    const nextSubView: EntitiesSubViewState =
      view === "entities" ? { mode: "list" } : prev.entitiesSubView;
    const nextQuery =
      prev.query.lens !== undefined
        ? mergeWorkbenchQuery(prev.query, { lens: undefined })
        : prev.query;
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: view,
      activeExtensionPageKey: null,
      selectedKindId: prev.selectedKindId,
      entityId: undefined,
      query: nextQuery,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);
    if (
      prev.activeView === view &&
      prev.activeExtensionPageKey === null &&
      prev.pendingEntityRoute === null &&
      prev.entitiesSubView.mode === nextSubView.mode &&
      !routeChanged
    ) {
      return;
    }

    this.flushPendingHistory();
    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeView: view,
      activeExtensionPageKey: null,
      entitiesSubView: nextSubView,
      pendingEntityRoute: null,
      query: nextQuery,
      route: routeChanged ? nextRoute : prev.route,
    };

    if (routeChanged) {
      this.pushUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  selectKind(kindId: string): void {
    const prev = this.snapshot;
    const nextSubView: EntitiesSubViewState = { mode: "list" };
    const nextQuery =
      prev.query.lens !== undefined
        ? mergeWorkbenchQuery(prev.query, { lens: undefined })
        : prev.query;
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: kindId,
      entityId: undefined,
      query: nextQuery,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);
    if (
      prev.activeView === "entities" &&
      prev.activeExtensionPageKey === null &&
      prev.selectedKindId === kindId &&
      prev.entitiesSubView.mode === "list" &&
      prev.pendingEntityRoute === null &&
      !routeChanged
    ) {
      return;
    }

    this.flushPendingHistory();
    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: kindId,
      entitiesSubView: nextSubView,
      pendingEntityRoute: null,
      query: nextQuery,
      route: routeChanged ? nextRoute : prev.route,
    };

    if (routeChanged) {
      this.pushUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  openEntityDetail(entity: EntityRecord): void {
    const prev = this.snapshot;
    const nextSubView: EntitiesSubViewState = { mode: "detail", entity };
    const nextQuery =
      prev.query.lens !== undefined
        ? mergeWorkbenchQuery(prev.query, { lens: undefined })
        : prev.query;
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: entity.kind_id,
      entityId: entity.entity_id,
      query: nextQuery,
    });

    const samePath = routesHaveSamePath(prev.route, nextRoute);
    if (!samePath) {
      this.flushPendingHistory();
    } else {
      this.clearDebounceTimer();
      this.hasPendingHistoryReplace = false;
    }

    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: entity.kind_id,
      entitiesSubView: nextSubView,
      pendingEntityRoute: null,
      query: nextQuery,
      route: nextRoute,
    };

    if (samePath) {
      this.replaceUrlImmediate(nextRoute);
    } else {
      this.pushUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  setPendingEntitySeed(kindId: string, entityId: string, lens?: string): void {
    const prev = this.snapshot;
    const nextPending = buildPendingEntityRoute(kindId, entityId, lens);
    const nextSubView: EntitiesSubViewState = { mode: "list" };
    const nextQuery = mergeWorkbenchQuery(prev.query, {
      lens: lens !== undefined && lens.length > 0 ? lens : undefined,
    });
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: kindId,
      entityId,
      query: nextQuery,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);
    this.flushPendingHistory();
    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: kindId,
      entitiesSubView: nextSubView,
      pendingEntityRoute: nextPending,
      query: nextQuery,
      route: routeChanged ? nextRoute : prev.route,
    };

    if (routeChanged) {
      this.pushUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  resolveInspectedEntity(entity: EntityRecord): void {
    const prev = this.snapshot;
    const openRelationsLens = prev.pendingEntityRoute?.lens === "relations";
    const nextSubView: EntitiesSubViewState = openRelationsLens
      ? {
          mode: "relations",
          rootKindId: entity.kind_id,
          rootEntityId: entity.entity_id,
          previousEntity: entity,
        }
      : {
          mode: "detail",
          entity,
        };
    const nextQuery = openRelationsLens
      ? mergeWorkbenchQuery(prev.query, { lens: "relations" })
      : prev.query.lens === "relations"
        ? mergeWorkbenchQuery(prev.query, { lens: undefined })
        : prev.query;
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: entity.kind_id,
      entityId: entity.entity_id,
      query: nextQuery,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);
    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: entity.kind_id,
      entitiesSubView: nextSubView,
      pendingEntityRoute: null,
      query: nextQuery,
      route: routeChanged ? nextRoute : prev.route,
    };

    if (routeChanged) {
      this.replaceUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  clearMissingInspectedEntity(kindId: string, entityId: string): void {
    const prev = this.snapshot;
    if (
      prev.pendingEntityRoute !== null &&
      (prev.pendingEntityRoute.kindId !== kindId ||
        prev.pendingEntityRoute.entityId !== entityId)
    ) {
      return;
    }
    if (
      prev.pendingEntityRoute === null &&
      prev.route.entityId !== undefined &&
      prev.route.entityId !== entityId
    ) {
      return;
    }

    const nextSubView: EntitiesSubViewState = { mode: "list" };
    const nextQuery =
      prev.query.lens !== undefined
        ? mergeWorkbenchQuery(prev.query, { lens: undefined })
        : prev.query;
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: kindId,
      entityId: undefined,
      query: nextQuery,
    });

    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: kindId,
      entitiesSubView: nextSubView,
      pendingEntityRoute: null,
      query: nextQuery,
      route: nextRoute,
    };

    this.replaceUrlImmediate(nextRoute);
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  openRelations(
    rootKindId: string,
    rootEntityId: string,
    previousEntity: EntityRecord | null,
  ): void {
    const prev = this.snapshot;
    const nextSubView: EntitiesSubViewState = {
      mode: "relations",
      rootKindId,
      rootEntityId,
      previousEntity,
    };
    const nextQuery = mergeWorkbenchQuery(prev.query, { lens: "relations" });
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: rootKindId,
      entityId: rootEntityId,
      query: nextQuery,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);
    this.flushPendingHistory();
    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeView: "entities",
      activeExtensionPageKey: null,
      selectedKindId: rootKindId,
      entitiesSubView: nextSubView,
      pendingEntityRoute: null,
      query: nextQuery,
      route: routeChanged ? nextRoute : prev.route,
    };

    if (routeChanged) {
      this.pushUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  openExtensionPage(pageKey: string): void {
    const prev = this.snapshot;
    const nextQuery =
      prev.query.lens !== undefined
        ? mergeWorkbenchQuery(prev.query, { lens: undefined })
        : prev.query;
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: prev.activeView,
      activeExtensionPageKey: pageKey,
      selectedKindId: prev.selectedKindId,
      entityId: undefined,
      query: nextQuery,
    });

    const routeChanged = !routesEqual(prev.route, nextRoute);
    if (prev.activeExtensionPageKey === pageKey && !routeChanged) {
      return;
    }

    this.flushPendingHistory();
    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeExtensionPageKey: pageKey,
      pendingEntityRoute: null,
      query: nextQuery,
      route: routeChanged ? nextRoute : prev.route,
    };

    if (routeChanged) {
      this.pushUrlImmediate(nextRoute);
    }
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  updateQueryImmediate(patch: Partial<WorkbenchQuery>): void {
    const prev = this.snapshot;
    this.clearDebounceTimer();
    this.hasPendingHistoryReplace = false;

    const nextQuery = mergeWorkbenchQuery(prev.query, patch);
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: prev.activeView,
      activeExtensionPageKey: prev.activeExtensionPageKey,
      selectedKindId: prev.selectedKindId,
      entityId: resolveRouteEntityId(
        prev.entitiesSubView,
        prev.pendingEntityRoute,
      ),
      query: nextQuery,
    });

    const queryChanged = !queriesEqual(prev.query, nextQuery);
    const routeChanged = !routesEqual(prev.route, nextRoute);
    if (!queryChanged && !routeChanged) {
      return;
    }

    this.snapshot = {
      ...prev,
      query: nextQuery,
      route: nextRoute,
    };

    this.replaceUrlImmediate(nextRoute);
    this.scheduleContextPublish();
    this.notifyListeners();
  }

  updateQueryTransient(patch: Partial<WorkbenchQuery>): void {
    const prev = this.snapshot;
    const nextQuery = mergeWorkbenchQuery(prev.query, patch);
    const branchRef = computeBranchRef(
      prev.branches,
      prev.activeBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: prev.activeView,
      activeExtensionPageKey: prev.activeExtensionPageKey,
      selectedKindId: prev.selectedKindId,
      entityId: resolveRouteEntityId(
        prev.entitiesSubView,
        prev.pendingEntityRoute,
      ),
      query: nextQuery,
    });

    const queryChanged = !queriesEqual(prev.query, nextQuery);
    const routeChanged = !routesEqual(prev.route, nextRoute);
    if (!queryChanged && !routeChanged && !this.hasPendingHistoryReplace) {
      return;
    }

    this.snapshot = {
      ...prev,
      query: nextQuery,
      route: nextRoute,
    };

    this.clearDebounceTimer();
    if (this.history !== null && !this.disposed) {
      this.hasPendingHistoryReplace = true;
      this.debounceTimer = setTimeout(() => {
        this.flushPendingHistory();
      }, this.replaceDebounceMs);
    }

    if (queryChanged || routeChanged) {
      this.scheduleContextPublish();
    }
    this.notifyListeners();
  }

  flushPendingHistory(): void {
    this.clearDebounceTimer();
    if (!this.hasPendingHistoryReplace) {
      return;
    }
    this.hasPendingHistoryReplace = false;
    if (this.history !== null && !this.disposed) {
      this.history.replaceUrl(formatWorkbenchUrl(this.snapshot.route));
    }
  }

  private handlePopState(): void {
    if (this.disposed || this.history === null) {
      return;
    }

    this.clearDebounceTimer();
    this.hasPendingHistoryReplace = false;

    const prev = this.snapshot;
    const loc = this.history.getLocation();
    const parsed = parseWorkbenchUrl(loc.pathname, loc.search);

    let nextActiveBranchId = prev.activeBranchId;
    const matchedBranch = findBranchByRef(prev.branches, parsed.branchRef);
    if (matchedBranch !== undefined) {
      nextActiveBranchId = matchedBranch.branch_id;
      this.pendingBranchRef = null;
    } else {
      this.pendingBranchRef = parsed.branchRef;
      nextActiveBranchId = fallbackBranchIdFromList(prev.branches);
    }

    const nextActiveBranch = resolveActiveBranchRecord(
      prev.branches,
      nextActiveBranchId,
    );
    const epochChanged =
      nextActiveBranchId !== prev.activeBranchId ||
      nextActiveBranch.snapshot_id !== prev.activeBranch.snapshot_id;

    const nextActiveView: "entities" | "branches" | "drift" =
      parsed.domain === "ext" || parsed.domain === "system"
        ? "entities"
        : parsed.domain;
    const nextExtensionPageKey =
      parsed.domain === "ext" ? (parsed.targetId ?? null) : null;
    const nextSelectedKindId =
      parsed.domain === "entities"
        ? (parsed.targetId ?? "")
        : prev.selectedKindId;
    const nextPendingEntity =
      parsed.domain === "entities" && parsed.targetId && parsed.entityId
        ? buildPendingEntityRoute(
            parsed.targetId,
            parsed.entityId,
            parsed.query.lens,
          )
        : null;
    const nextSubView: EntitiesSubViewState = { mode: "list" };
    const nextQuery = parsed.query;
    const branchRef = computeBranchRef(
      prev.branches,
      nextActiveBranchId,
      this.pendingBranchRef,
    );
    const nextRoute = buildWorkbenchRoute({
      branchRef,
      activeView: nextActiveView,
      activeExtensionPageKey: nextExtensionPageKey,
      selectedKindId: nextSelectedKindId,
      entityId: resolveRouteEntityId(nextSubView, nextPendingEntity),
      query: nextQuery,
    });

    this.reportedSelectedEntityIds = [];
    this.snapshot = {
      ...prev,
      activeBranchId: nextActiveBranchId,
      activeBranch: nextActiveBranch,
      contextEpoch: epochChanged ? prev.contextEpoch + 1 : prev.contextEpoch,
      activeView: nextActiveView,
      activeExtensionPageKey: nextExtensionPageKey,
      selectedKindId: nextSelectedKindId,
      entitiesSubView: nextSubView,
      pendingEntityRoute: nextPendingEntity,
      query: nextQuery,
      route: nextRoute,
    };

    this.scheduleContextPublish();
    this.notifyListeners();
  }

  private pushUrlImmediate(route: WorkbenchRoute): void {
    this.clearDebounceTimer();
    this.hasPendingHistoryReplace = false;
    if (this.history !== null && !this.disposed) {
      this.history.pushUrl(formatWorkbenchUrl(route));
    }
  }

  private replaceUrlImmediate(route: WorkbenchRoute): void {
    this.clearDebounceTimer();
    this.hasPendingHistoryReplace = false;
    if (this.history !== null && !this.disposed) {
      this.history.replaceUrl(formatWorkbenchUrl(route));
    }
  }

  private clearDebounceTimer(): void {
    if (this.debounceTimer !== null) {
      clearTimeout(this.debounceTimer);
      this.debounceTimer = null;
    }
  }

  private clearContextPublishTimer(): void {
    if (this.contextPublishTimer !== null) {
      clearTimeout(this.contextPublishTimer);
      this.contextPublishTimer = null;
    }
  }

  private resolveActiveSelectedEntityIds(
    snap: WorkbenchSnapshot,
  ): ReadonlyArray<string> {
    if (this.reportedSelectedEntityIds.length > 0) {
      return [...this.reportedSelectedEntityIds];
    }
    if (snap.entitiesSubView.mode === "detail") {
      return [snap.entitiesSubView.entity.entity_id];
    }
    if (snap.entitiesSubView.mode === "relations") {
      return [snap.entitiesSubView.rootEntityId];
    }
    if (snap.pendingEntityRoute !== null) {
      return [snap.pendingEntityRoute.entityId];
    }
    return [];
  }

  private buildActiveUiContextPayload(): ActiveUiContextPayload {
    const snap = this.snapshot;
    const selectedEntityIds = this.resolveActiveSelectedEntityIds(snap);
    const compareRef =
      snap.query.compare !== undefined && snap.query.compare.trim().length > 0
        ? snap.query.compare.trim()
        : undefined;
    const filterExpr =
      snap.query.filter !== undefined && snap.query.filter.trim().length > 0
        ? snap.query.filter.trim()
        : undefined;
    const hasPluginContext = Object.keys(snap.pluginModelContext).length > 0;

    return {
      branch_id: snap.activeBranch.branch_id,
      branch_name: snap.activeBranch.name,
      snapshot_id: snap.activeBranch.snapshot_id,
      route: formatWorkbenchUrl(snap.route),
      ...(snap.selectedKindId.length > 0
        ? { selected_kind_id: snap.selectedKindId }
        : {}),
      ...(selectedEntityIds.length > 0
        ? { selected_entity_ids: selectedEntityIds }
        : {}),
      ...(compareRef !== undefined ? { compare_branch_ref: compareRef } : {}),
      ...(filterExpr !== undefined ? { filter_expr: filterExpr } : {}),
      ...(hasPluginContext
        ? { plugin_model_context: { ...snap.pluginModelContext } }
        : {}),
    };
  }

  private scheduleContextPublish(): void {
    if (this.disposed) {
      return;
    }
    this.clearContextPublishTimer();
    if (this.contextPublisher === null) {
      return;
    }
    this.contextPublishTimer = setTimeout(() => {
      this.contextPublishTimer = null;
      if (this.disposed || this.contextPublisher === null) {
        return;
      }
      this.contextPublisher(this.buildActiveUiContextPayload());
    }, this.contextPublishDebounceMs);
  }

  private notifyListeners(): void {
    if (this.disposed) {
      return;
    }
    for (const listener of Array.from(this.listeners)) {
      listener();
    }
  }
}
