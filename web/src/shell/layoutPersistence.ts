export interface WorkbenchLayoutRecord {
  readonly version: 1;
  readonly navWidthPx: number;
  readonly inspectorWidthPx: number;
  readonly drawerHeightPx: number;
  readonly navCollapsed: boolean;
  readonly inspectorCollapsed: boolean;
  readonly drawerCollapsed: boolean;
  readonly inspectorExpanded: boolean;
}

export const DEFAULT_WORKBENCH_LAYOUT: WorkbenchLayoutRecord = Object.freeze({
  version: 1,
  navWidthPx: 240,
  inspectorWidthPx: 400,
  drawerHeightPx: 240,
  navCollapsed: false,
  inspectorCollapsed: false,
  drawerCollapsed: true,
  inspectorExpanded: false,
});

const DB_NAME = "marrow_workbench_layout_v1";
const DB_VERSION = 1;
const STORE_NAME = "layouts";
const DEFAULT_WORKSPACE_KEY = "default";

const MIN_NAV_WIDTH_PX = 160;
const MAX_NAV_WIDTH_PX = 480;
const MIN_INSPECTOR_WIDTH_PX = 280;
const MAX_INSPECTOR_WIDTH_PX = 640;
const MIN_DRAWER_HEIGHT_PX = 160;
const MAX_DRAWER_HEIGHT_PX = 480;

const SAFE_WORKSPACE_KEY_RE = /^[A-Za-z0-9._:-]{1,64}$/;
const UNSAFE_WORKSPACE_TOKEN_RE =
  /^(?:v4\.(?:public|local)\.|bearer\b|(?:vault|env|sops|k8s-secret):)/i;

function isPlainObject(value: unknown): value is Record<string, unknown> {
  if (typeof value !== "object" || value === null || Array.isArray(value)) {
    return false;
  }
  const proto = Object.getPrototypeOf(value) as unknown;
  return proto === Object.prototype || proto === null;
}

function clampRoundedInt(
  raw: unknown,
  min: number,
  max: number,
  fallback: number,
): number {
  if (typeof raw !== "number" || !Number.isFinite(raw)) {
    return fallback;
  }
  const rounded = Math.round(raw);
  if (rounded < min) {
    return min;
  }
  if (rounded > max) {
    return max;
  }
  return rounded;
}

function coerceStrictBoolean(raw: unknown, fallback: boolean): boolean {
  return typeof raw === "boolean" ? raw : fallback;
}

export function sanitizeWorkbenchLayout(raw: unknown): WorkbenchLayoutRecord {
  if (!isPlainObject(raw)) {
    return Object.freeze({
      version: 1,
      navWidthPx: DEFAULT_WORKBENCH_LAYOUT.navWidthPx,
      inspectorWidthPx: DEFAULT_WORKBENCH_LAYOUT.inspectorWidthPx,
      drawerHeightPx: DEFAULT_WORKBENCH_LAYOUT.drawerHeightPx,
      navCollapsed: DEFAULT_WORKBENCH_LAYOUT.navCollapsed,
      inspectorCollapsed: DEFAULT_WORKBENCH_LAYOUT.inspectorCollapsed,
      drawerCollapsed: DEFAULT_WORKBENCH_LAYOUT.drawerCollapsed,
      inspectorExpanded: DEFAULT_WORKBENCH_LAYOUT.inspectorExpanded,
    });
  }

  return Object.freeze({
    version: 1,
    navWidthPx: clampRoundedInt(
      raw["navWidthPx"],
      MIN_NAV_WIDTH_PX,
      MAX_NAV_WIDTH_PX,
      DEFAULT_WORKBENCH_LAYOUT.navWidthPx,
    ),
    inspectorWidthPx: clampRoundedInt(
      raw["inspectorWidthPx"],
      MIN_INSPECTOR_WIDTH_PX,
      MAX_INSPECTOR_WIDTH_PX,
      DEFAULT_WORKBENCH_LAYOUT.inspectorWidthPx,
    ),
    drawerHeightPx: clampRoundedInt(
      raw["drawerHeightPx"],
      MIN_DRAWER_HEIGHT_PX,
      MAX_DRAWER_HEIGHT_PX,
      DEFAULT_WORKBENCH_LAYOUT.drawerHeightPx,
    ),
    navCollapsed: coerceStrictBoolean(
      raw["navCollapsed"],
      DEFAULT_WORKBENCH_LAYOUT.navCollapsed,
    ),
    inspectorCollapsed: coerceStrictBoolean(
      raw["inspectorCollapsed"],
      DEFAULT_WORKBENCH_LAYOUT.inspectorCollapsed,
    ),
    drawerCollapsed: coerceStrictBoolean(
      raw["drawerCollapsed"],
      DEFAULT_WORKBENCH_LAYOUT.drawerCollapsed,
    ),
    inspectorExpanded: coerceStrictBoolean(
      raw["inspectorExpanded"],
      DEFAULT_WORKBENCH_LAYOUT.inspectorExpanded,
    ),
  });
}

function sanitizeWorkspaceKey(workspaceKey?: string): string {
  if (typeof workspaceKey !== "string") {
    return DEFAULT_WORKSPACE_KEY;
  }
  if (!SAFE_WORKSPACE_KEY_RE.test(workspaceKey)) {
    return DEFAULT_WORKSPACE_KEY;
  }
  if (
    workspaceKey === "." ||
    workspaceKey === ".." ||
    workspaceKey === "__proto__" ||
    workspaceKey === "constructor" ||
    workspaceKey === "prototype"
  ) {
    return DEFAULT_WORKSPACE_KEY;
  }
  if (UNSAFE_WORKSPACE_TOKEN_RE.test(workspaceKey)) {
    return DEFAULT_WORKSPACE_KEY;
  }
  return workspaceKey;
}

function resolveIdbFactory(
  idbFactory?: IDBFactory | null,
): IDBFactory | undefined {
  if (idbFactory === null) {
    return undefined;
  }
  if (idbFactory !== undefined) {
    return idbFactory;
  }
  try {
    const candidate =
      typeof globalThis !== "undefined" ? globalThis.indexedDB : undefined;
    return candidate ?? undefined;
  } catch {
    return undefined;
  }
}

function closeDbQuietly(db: IDBDatabase): void {
  try {
    if (typeof db.close === "function") {
      db.close();
    }
  } catch {
    // Ignore close errors during fallback cleanup.
  }
}

function openLayoutDb(factory: IDBFactory): Promise<IDBDatabase> {
  return new Promise<IDBDatabase>((resolve, reject) => {
    let settled = false;
    const finishError = (err: unknown): void => {
      if (settled) {
        return;
      }
      settled = true;
      reject(err instanceof Error ? err : new Error("Layout database failure"));
    };

    let openReq: IDBOpenDBRequest;
    try {
      openReq = factory.open(DB_NAME, DB_VERSION);
    } catch (err) {
      finishError(err);
      return;
    }

    openReq.onupgradeneeded = () => {
      try {
        const db = openReq.result;
        if (!db.objectStoreNames.contains(STORE_NAME)) {
          db.createObjectStore(STORE_NAME);
        }
      } catch (err) {
        finishError(err);
      }
    };

    openReq.onsuccess = () => {
      if (settled) {
        closeDbQuietly(openReq.result);
        return;
      }
      settled = true;
      resolve(openReq.result);
    };

    openReq.onerror = () => {
      finishError(openReq.error);
    };

    openReq.onblocked = () => {
      finishError(new Error("Layout database blocked"));
    };
  });
}

function readFromIdb(factory: IDBFactory, key: string): Promise<unknown> {
  return openLayoutDb(factory).then(
    (db) =>
      new Promise<unknown>((resolve, reject) => {
        let settled = false;
        const fail = (err: unknown): void => {
          if (settled) {
            return;
          }
          settled = true;
          closeDbQuietly(db);
          reject(err instanceof Error ? err : new Error("Layout read failure"));
        };

        try {
          const tx = db.transaction(STORE_NAME, "readonly");
          tx.onerror = () => {
            fail(tx.error);
          };
          tx.onabort = () => {
            fail(tx.error);
          };
          const store = tx.objectStore(STORE_NAME);
          const req = store.get(key);
          req.onsuccess = () => {
            if (settled) {
              return;
            }
            settled = true;
            closeDbQuietly(db);
            resolve(req.result);
          };
          req.onerror = () => {
            fail(req.error);
          };
        } catch (err) {
          fail(err);
        }
      }),
  );
}

function writeToIdb(
  factory: IDBFactory,
  key: string,
  record: WorkbenchLayoutRecord,
): Promise<void> {
  return openLayoutDb(factory).then(
    (db) =>
      new Promise<void>((resolve, reject) => {
        let settled = false;
        const fail = (err: unknown): void => {
          if (settled) {
            return;
          }
          settled = true;
          closeDbQuietly(db);
          reject(
            err instanceof Error ? err : new Error("Layout write failure"),
          );
        };

        try {
          const tx = db.transaction(STORE_NAME, "readwrite");
          tx.onerror = () => {
            fail(tx.error);
          };
          tx.onabort = () => {
            fail(tx.error);
          };
          const store = tx.objectStore(STORE_NAME);
          const req = store.put(record, key);
          req.onsuccess = () => {
            if (settled) {
              return;
            }
            settled = true;
            closeDbQuietly(db);
            resolve();
          };
          req.onerror = () => {
            fail(req.error);
          };
        } catch (err) {
          fail(err);
        }
      }),
  );
}

export interface LayoutPersistence {
  load(workspaceKey?: string): Promise<WorkbenchLayoutRecord>;
  save(record: WorkbenchLayoutRecord, workspaceKey?: string): Promise<void>;
}

export function createLayoutPersistence(
  idbFactory?: IDBFactory | null,
): LayoutPersistence {
  const memoryStore = new Map<string, WorkbenchLayoutRecord>();
  const factory = resolveIdbFactory(idbFactory);

  return {
    async load(workspaceKey?: string): Promise<WorkbenchLayoutRecord> {
      const safeKey = sanitizeWorkspaceKey(workspaceKey);
      if (factory !== undefined) {
        try {
          const raw = await readFromIdb(factory, safeKey);
          if (raw !== undefined) {
            const clean = sanitizeWorkbenchLayout(raw);
            memoryStore.set(safeKey, clean);
            return clean;
          }
        } catch {
          // Fall back to the in-memory Map when IndexedDB fails.
        }
      }
      const cached = memoryStore.get(safeKey);
      return cached !== undefined
        ? sanitizeWorkbenchLayout(cached)
        : sanitizeWorkbenchLayout(DEFAULT_WORKBENCH_LAYOUT);
    },

    async save(
      record: WorkbenchLayoutRecord,
      workspaceKey?: string,
    ): Promise<void> {
      const safeKey = sanitizeWorkspaceKey(workspaceKey);
      const clean = sanitizeWorkbenchLayout(record);
      memoryStore.set(safeKey, clean);
      if (factory !== undefined) {
        try {
          await writeToIdb(factory, safeKey, clean);
        } catch {
          // Keep the sanitized record in memoryStore when IndexedDB fails.
        }
      }
    },
  };
}

const MAX_PREFS_BYTES = 16384;

export interface PreferencesCache {
  load(workspaceKey?: string): Promise<Record<string, unknown>>;
  save(prefs: Record<string, unknown>, workspaceKey?: string): Promise<void>;
}

function sanitizePrefsObject(raw: unknown): Record<string, unknown> {
  if (!isPlainObject(raw)) {
    return {};
  }
  const out: Record<string, unknown> = {};
  if (typeof raw.theme_id === "string" && raw.theme_id.trim().length > 0) {
    out.theme_id = raw.theme_id.trim();
  }
  if (raw.color_scheme === "light" || raw.color_scheme === "dark") {
    out.color_scheme = raw.color_scheme;
  }
  if (raw.density === "default" || raw.density === "compact") {
    out.density = raw.density;
  }
  if (
    typeof raw.default_namespace_id === "string" &&
    raw.default_namespace_id.trim().length > 0 &&
    !UNSAFE_WORKSPACE_TOKEN_RE.test(raw.default_namespace_id)
  ) {
    out.default_namespace_id = raw.default_namespace_id.trim();
  }
  if (isPlainObject(raw.view_overrides)) {
    out.view_overrides = raw.view_overrides;
  }
  if (isPlainObject(raw.slot_winners)) {
    const cleanWinners: Record<string, string> = {};
    for (const [k, v] of Object.entries(raw.slot_winners)) {
      if (typeof v === "string" && v.trim().length > 0) {
        cleanWinners[k] = v.trim();
      }
    }
    out.slot_winners = cleanWinners;
  }
  try {
    if (new TextEncoder().encode(JSON.stringify(out)).byteLength > MAX_PREFS_BYTES) {
      return {};
    }
  } catch {
    return {};
  }
  return out;
}

export function createPreferencesCache(
  idbFactory?: IDBFactory | null,
): PreferencesCache {
  const memoryStore = new Map<string, Record<string, unknown>>();
  const factory = resolveIdbFactory(idbFactory);

  return {
    async load(workspaceKey?: string): Promise<Record<string, unknown>> {
      const safeKey = `prefs:${sanitizeWorkspaceKey(workspaceKey)}`;
      if (factory !== undefined) {
        try {
          const raw = await readFromIdb(factory, safeKey);
          if (raw !== undefined) {
            const clean = sanitizePrefsObject(raw);
            memoryStore.set(safeKey, clean);
            return clean;
          }
        } catch {
          // Fall back to in-memory cache when IndexedDB fails.
        }
      }
      return memoryStore.get(safeKey) ?? {};
    },

    async save(
      prefs: Record<string, unknown>,
      workspaceKey?: string,
    ): Promise<void> {
      const safeKey = `prefs:${sanitizeWorkspaceKey(workspaceKey)}`;
      const clean = sanitizePrefsObject(prefs);
      memoryStore.set(safeKey, clean);
      if (factory !== undefined) {
        try {
          await writeToIdb(
            factory,
            safeKey,
            clean as unknown as WorkbenchLayoutRecord,
          );
        } catch {
          // Keep sanitized prefs in memoryStore when IndexedDB fails.
        }
      }
    },
  };
}
