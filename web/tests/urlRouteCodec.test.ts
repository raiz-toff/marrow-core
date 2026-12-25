import { describe, expect, it } from "vitest";
import {
  DEFAULT_WORKBENCH_LAYOUT,
  createLayoutPersistence,
  sanitizeWorkbenchLayout,
  type WorkbenchLayoutRecord,
} from "../src/shell/layoutPersistence";
import {
  formatWorkbenchUrl,
  parseWorkbenchUrl,
  routesEqual,
  routesHaveSamePath,
} from "../src/shell/urlRouteCodec";

interface MockIdbHarness {
  readonly factory: IDBFactory;
  readonly rawData: Map<string, unknown>;
  readonly openedNames: Array<{ name: string; version: number | undefined }>;
  failNextOpen: boolean;
  failNextOp: boolean;
}

function createMockIdbHarness(): MockIdbHarness {
  const rawData = new Map<string, unknown>();
  const storeNames = new Set<string>();
  const openedNames: Array<{ name: string; version: number | undefined }> = [];
  const harnessState = {
    failNextOpen: false,
    failNextOp: false,
  };

  const makeRequest = <T>(
    executor: (
      succeed: (result: T) => void,
      fail: (err: Error) => void,
      req: Record<string, unknown>,
    ) => void,
  ): IDBRequest<T> => {
    const req: Record<string, unknown> = {
      result: undefined,
      error: null,
      onsuccess: null,
      onerror: null,
    };

    queueMicrotask(() => {
      executor(
        (result: T) => {
          req["result"] = result;
          const cb = req["onsuccess"];
          if (typeof cb === "function") {
            (cb as (ev: Event) => void)(new Event("success"));
          }
        },
        (err: Error) => {
          req["error"] = err;
          const cb = req["onerror"];
          if (typeof cb === "function") {
            (cb as (ev: Event) => void)(new Event("error"));
          }
        },
        req,
      );
    });

    return req as unknown as IDBRequest<T>;
  };

  const db = {
    objectStoreNames: {
      contains(name: string): boolean {
        return storeNames.has(name);
      },
    },
    createObjectStore(name: string): IDBObjectStore {
      storeNames.add(name);
      return {} as unknown as IDBObjectStore;
    },
    transaction(storeName: string): IDBTransaction {
      if (!storeNames.has(storeName)) {
        throw new Error(`Missing object store ${storeName}`);
      }
      const store = {
        get(key: IDBValidKey): IDBRequest<unknown> {
          return makeRequest<unknown>((succeed, fail) => {
            if (harnessState.failNextOp) {
              harnessState.failNextOp = false;
              fail(new Error("Mock IDB read error"));
              return;
            }
            succeed(rawData.get(String(key)));
          });
        },
        put(value: unknown, key?: IDBValidKey): IDBRequest<IDBValidKey> {
          return makeRequest<IDBValidKey>((succeed, fail) => {
            if (harnessState.failNextOp) {
              harnessState.failNextOp = false;
              fail(new Error("Mock IDB write error"));
              return;
            }
            const strKey = String(key ?? "");
            rawData.set(strKey, JSON.parse(JSON.stringify(value)) as unknown);
            succeed(strKey);
          });
        },
      };

      return {
        error: null,
        onerror: null,
        onabort: null,
        objectStore(): IDBObjectStore {
          return store as unknown as IDBObjectStore;
        },
      } as unknown as IDBTransaction;
    },
    close(): void {
      // No-op in mock database handle.
    },
  };

  const factory = {
    open(name: string, version?: number): IDBOpenDBRequest {
      openedNames.push({ name, version });
      const req = makeRequest<IDBDatabase>((succeed, fail, rawReq) => {
        if (harnessState.failNextOpen) {
          harnessState.failNextOpen = false;
          fail(new Error("Mock IDB open error"));
          return;
        }
        rawReq["result"] = db;
        if (!storeNames.has("layouts")) {
          const upgradeCb = rawReq["onupgradeneeded"];
          if (typeof upgradeCb === "function") {
            (upgradeCb as (ev: Event) => void)(new Event("upgradeneeded"));
          }
        }
        succeed(db as unknown as IDBDatabase);
      });
      return req as unknown as IDBOpenDBRequest;
    },
  } as unknown as IDBFactory;

  return {
    factory,
    rawData,
    openedNames,
    get failNextOpen(): boolean {
      return harnessState.failNextOpen;
    },
    set failNextOpen(val: boolean) {
      harnessState.failNextOpen = val;
    },
    get failNextOp(): boolean {
      return harnessState.failNextOp;
    },
    set failNextOp(val: boolean) {
      harnessState.failNextOp = val;
    },
  };
}

describe("Slice 6B UrlRouteCodec", () => {
  it("resolves root and non-/@ paths to isRootDefault on main/entities while preserving valid query keys", () => {
    for (const rootPath of ["", "/", "/index.html", "/legacy/view"]) {
      const parsed = parseWorkbenchUrl(rootPath, "?drawer=checks&lens=table");
      expect(parsed).toEqual({
        isRootDefault: true,
        branchRef: "main",
        domain: "entities",
        query: {
          drawer: "checks",
          lens: "table",
        },
      });
      expect(formatWorkbenchUrl(parsed)).toBe(
        "/@main/entities?drawer=checks&lens=table",
      );
    }

    const canonicalMain = parseWorkbenchUrl("/@main/entities", "");
    expect(canonicalMain.isRootDefault).toBe(false);
    expect(canonicalMain.branchRef).toBe("main");
    expect(canonicalMain.domain).toBe("entities");
  });

  it("round-trips slashed branch names, dotted Kind IDs, Entity IDs, and extension page keys", () => {
    const entityUrl = formatWorkbenchUrl({
      branchRef: "b/agent-42",
      domain: "entities",
      targetId: "net.core.Endpoint",
      entityId: "ep-us-east-01",
      query: {
        drawer: "diff",
        filter: "region = us-east",
      },
    });
    expect(entityUrl).toBe(
      "/@b%2Fagent-42/entities/net.core.Endpoint/ep-us-east-01?drawer=diff&filter=region+%3D+us-east",
    );

    const parsedEntity = parseWorkbenchUrl(
      "/@b%2Fagent-42/entities/net.core.Endpoint/ep-us-east-01",
      "?drawer=diff&filter=region+%3D+us-east",
    );
    expect(parsedEntity).toEqual({
      isRootDefault: false,
      branchRef: "b/agent-42",
      domain: "entities",
      targetId: "net.core.Endpoint",
      entityId: "ep-us-east-01",
      query: {
        drawer: "diff",
        filter: "region = us-east",
      },
    });

    const extUrl = formatWorkbenchUrl({
      branchRef: "b/agent-42",
      domain: "ext",
      targetId: "net.core.rack-elevation::0",
      entityId: "ignored-on-ext",
      query: {},
    });
    expect(extUrl).toBe(
      "/@b%2Fagent-42/ext/net.core.rack-elevation%3A%3A0",
    );

    const parsedExt = parseWorkbenchUrl(
      "/@b%2Fagent-42/ext/net.core.rack-elevation%3A%3A0/extra-segment",
      "",
    );
    expect(parsedExt).toEqual({
      isRootDefault: false,
      branchRef: "b/agent-42",
      domain: "ext",
      targetId: "net.core.rack-elevation::0",
      query: {},
    });

    const parsedBranches = parseWorkbenchUrl(
      "/@main/branches/ignored-kind/ignored-entity",
      "?compare=b%2Fagent-42",
    );
    expect(parsedBranches).toEqual({
      isRootDefault: false,
      branchRef: "main",
      domain: "branches",
      query: {
        compare: "b/agent-42",
      },
    });

    const parsedDrift = parseWorkbenchUrl("/@main/drift/ignored-kind", "");
    expect(parsedDrift).toEqual({
      isRootDefault: false,
      branchRef: "main",
      domain: "drift",
      query: {},
    });
  });

  it("sorts query parameters deterministically in alphabetical key order and compares routes accurately", () => {
    const parsed = parseWorkbenchUrl(
      "/@main/entities/net.core.Endpoint",
      "?sel=row-7&lens=grid&inspect=ep-7&filter=active%2Bprod&drawer=provenance&compare=release",
    );
    const formatted = formatWorkbenchUrl(parsed);
    expect(formatted).toBe(
      "/@main/entities/net.core.Endpoint?compare=release&drawer=provenance&filter=active%2Bprod&inspect=ep-7&lens=grid&sel=row-7",
    );

    const samePathDifferentQuery = parseWorkbenchUrl(
      "/@main/entities/net.core.Endpoint",
      "?lens=table",
    );
    const differentEntity = parseWorkbenchUrl(
      "/@main/entities/net.core.Endpoint/ep-7",
      "?lens=table",
    );

    expect(routesHaveSamePath(parsed, samePathDifferentQuery)).toBe(true);
    expect(routesEqual(parsed, samePathDifferentQuery)).toBe(false);
    expect(
      routesEqual(
        parsed,
        parseWorkbenchUrl(
          "/@main/entities/net.core.Endpoint",
          "?compare=release&drawer=provenance&filter=active%2Bprod&inspect=ep-7&lens=grid&sel=row-7",
        ),
      ),
    ).toBe(true);
    expect(routesHaveSamePath(samePathDifferentQuery, differentEntity)).toBe(
      false,
    );
  });

  it("handles malformed percent-encoding without throwing and rejects traversal, secrets, tokens, and unknown query params", () => {
    expect(() => parseWorkbenchUrl("/%E0%A4%A", "?filter=%E0%A4%A")).not.toThrow();
    expect(parseWorkbenchUrl("/%E0%A4%A", "?filter=%E0%A4%A&lens=list")).toEqual({
      isRootDefault: true,
      branchRef: "main",
      domain: "entities",
      query: {
        lens: "list",
      },
    });

    const malformedAtPath = parseWorkbenchUrl(
      "/@%E0%A4%A/unknown-domain/%ZZ/ep-1",
      "?drawer=invalid&token=abc&session=s1&auth=secret&sel=ep-2",
    );
    expect(malformedAtPath).toEqual({
      isRootDefault: false,
      branchRef: "main",
      domain: "entities",
      query: {
        sel: "ep-2",
      },
    });

    const traversalAndSecrets = parseWorkbenchUrl(
      `/@${encodeURIComponent("../admin")}/entities/${encodeURIComponent("vault://kv/prod/db-pass")}/ep-1`,
      "?filter=sops%3A%2F%2Fsecrets%2Fkey.yaml&inspect=v4.public.eyJhbGciOi&compare=Bearer+eyJ123&sel=..&lens=javascript%3Aalert(1)",
    );
    expect(traversalAndSecrets).toEqual({
      isRootDefault: false,
      branchRef: "main",
      domain: "entities",
      query: {},
    });

    const nullByteSchemeBypass = parseWorkbenchUrl(
      "/@main%00/entities/net.core.Endpoint/jav%00ascript%3Aalert(1)",
      "?filter=env%00%3A%2F%2FDB_PASSWORD&inspect=k8s-secret%3A%2F%2Fns%2Fsec&compare=data%3Atext%2Fhtml%2Chi",
    );
    expect(nullByteSchemeBypass).toEqual({
      isRootDefault: false,
      branchRef: "main",
      domain: "entities",
      targetId: "net.core.Endpoint",
      query: {},
    });

    const overlongBranch = "b".repeat(129);
    const overlongFilter = "f".repeat(257);
    const overlongParsed = parseWorkbenchUrl(
      `/@${overlongBranch}/entities/${"k".repeat(129)}`,
      `?filter=${overlongFilter}&lens=${"l".repeat(256)}`,
    );
    expect(overlongParsed.branchRef).toBe("main");
    expect(overlongParsed.targetId).toBeUndefined();
    expect(overlongParsed.query.filter).toBeUndefined();
    expect(overlongParsed.query.lens).toHaveLength(256);

    const formattedUnsafe = formatWorkbenchUrl({
      branchRef: "v4.public.leaked-branch-token",
      domain: "entities",
      targetId: "..",
      entityId: "ep-1",
      query: {
        filter: "vault://kv/prod/token",
        inspect: "v4.public.leaked-query-token",
        compare: "Bearer secret-jwt",
        lens: "table",
      },
    });
    expect(formattedUnsafe).toBe("/@main/entities?lens=table");
  });
});

describe("Slice 6B LayoutPersistence & Single-File IndexedDB Jail", () => {
  it("clamps dimensions to [160..480] / [280..640], rounds floats, strictly coerces booleans, and strips all string fields", () => {
    expect(Object.isFrozen(DEFAULT_WORKBENCH_LAYOUT)).toBe(true);
    expect(sanitizeWorkbenchLayout(null)).toEqual(DEFAULT_WORKBENCH_LAYOUT);
    expect(sanitizeWorkbenchLayout("corrupt")).toEqual(DEFAULT_WORKBENCH_LAYOUT);
    expect(sanitizeWorkbenchLayout([1, 2, 3])).toEqual(DEFAULT_WORKBENCH_LAYOUT);

    const sanitized = sanitizeWorkbenchLayout({
      version: 42,
      navWidthPx: 92.4,
      inspectorWidthPx: 999.9,
      drawerHeightPx: 301.6,
      navCollapsed: true,
      inspectorCollapsed: "true",
      drawerCollapsed: 0,
      inspectorExpanded: true,
      token: "v4.public.secret",
      secretUri: "vault://kv/prod/db",
    });

    expect(Object.isFrozen(sanitized)).toBe(true);
    expect(sanitized).toEqual({
      version: 1,
      navWidthPx: 160,
      inspectorWidthPx: 640,
      drawerHeightPx: 302,
      navCollapsed: true,
      inspectorCollapsed: false,
      drawerCollapsed: true,
      inspectorExpanded: true,
    });
    expect(Object.keys(sanitized).sort()).toEqual([
      "drawerCollapsed",
      "drawerHeightPx",
      "inspectorCollapsed",
      "inspectorExpanded",
      "inspectorWidthPx",
      "navCollapsed",
      "navWidthPx",
      "version",
    ]);
    expect(Object.values(sanitized).some((v) => typeof v === "string")).toBe(
      false,
    );

    const nonFinite = sanitizeWorkbenchLayout({
      navWidthPx: Number.NaN,
      inspectorWidthPx: Number.POSITIVE_INFINITY,
      drawerHeightPx: Number.NEGATIVE_INFINITY,
    });
    expect(nonFinite).toEqual(DEFAULT_WORKBENCH_LAYOUT);
  });

  it("falls back to an isolated in-memory Map when indexedDB is absent and sanitizes unsafe workspace keys to default", async () => {
    const persistence = createLayoutPersistence(null);
    expect(await persistence.load()).toEqual(DEFAULT_WORKBENCH_LAYOUT);

    const customRecord: WorkbenchLayoutRecord = {
      version: 1,
      navWidthPx: 300,
      inspectorWidthPx: 520,
      drawerHeightPx: 200,
      navCollapsed: true,
      inspectorCollapsed: false,
      drawerCollapsed: false,
      inspectorExpanded: true,
    };

    await persistence.save(customRecord, "ns:prod_01");
    expect(await persistence.load("ns:prod_01")).toEqual(customRecord);
    expect(await persistence.load("ns:staging")).toEqual(
      DEFAULT_WORKBENCH_LAYOUT,
    );

    // Unsafe or token-like workspace keys must collapse to "default".
    await persistence.save(
      { ...customRecord, navWidthPx: 180 },
      "v4.public.eyJhbGciOi",
    );
    expect(await persistence.load("default")).toEqual({
      ...customRecord,
      navWidthPx: 180,
    });
    expect(await persistence.load("vault://kv/prod/secret")).toEqual({
      ...customRecord,
      navWidthPx: 180,
    });
    expect(await persistence.load("..")).toEqual({
      ...customRecord,
      navWidthPx: 180,
    });
    expect(await persistence.load("x".repeat(65))).toEqual({
      ...customRecord,
      navWidthPx: 180,
    });
  });

  it("persists strictly sanitized numeric/boolean records through a mock IDBFactory and recovers via memory fallback on IDB errors", async () => {
    const harness = createMockIdbHarness();
    const writer = createLayoutPersistence(harness.factory);

    const taintedInput = {
      version: 1 as const,
      navWidthPx: 720,
      inspectorWidthPx: 120,
      drawerHeightPx: 600,
      navCollapsed: false,
      inspectorCollapsed: true,
      drawerCollapsed: false,
      inspectorExpanded: false,
      leakedBearer: "Bearer v4.public.token",
      leakedSecret: "sops://secrets/prod.yaml",
    } as unknown as WorkbenchLayoutRecord;

    await writer.save(taintedInput, "ws-alpha");

    expect(harness.openedNames[0]).toEqual({
      name: "marrow_workbench_layout_v1",
      version: 1,
    });

    const rawStored = harness.rawData.get("ws-alpha") as Record<
      string,
      unknown
    >;
    expect(rawStored).toBeDefined();
    expect(rawStored).toEqual({
      version: 1,
      navWidthPx: 480,
      inspectorWidthPx: 280,
      drawerHeightPx: 480,
      navCollapsed: false,
      inspectorCollapsed: true,
      drawerCollapsed: false,
      inspectorExpanded: false,
    });
    for (const val of Object.values(rawStored)) {
      expect(typeof val === "number" || typeof val === "boolean").toBe(true);
      if (typeof val === "number") {
        expect(val).toBeGreaterThanOrEqual(0);
        expect(val).toBeLessThanOrEqual(640);
      }
    }

    // Separate instance reading from the same mock IDBFactory recovers persisted layout.
    const reader = createLayoutPersistence(harness.factory);
    expect(await reader.load("ws-alpha")).toEqual(rawStored);

    // Pre-existing corrupt payload in IndexedDB is clamped and stripped on load.
    harness.rawData.set("ws-corrupt", {
      version: 9,
      navWidthPx: -20,
      inspectorWidthPx: 450.7,
      drawerHeightPx: 999,
      navCollapsed: "bad",
      token: "v4.public.bad",
    });
    expect(await reader.load("ws-corrupt")).toEqual({
      version: 1,
      navWidthPx: 160,
      inspectorWidthPx: 451,
      drawerHeightPx: 480,
      navCollapsed: false,
      inspectorCollapsed: false,
      drawerCollapsed: true,
      inspectorExpanded: false,
    });

    // When IDB open or transaction fails, save/load fall back to memory without rejecting.
    harness.failNextOpen = true;
    await writer.save(
      { ...DEFAULT_WORKBENCH_LAYOUT, navWidthPx: 333 },
      "ws-fallback",
    );
    harness.failNextOp = true;
    expect(await writer.load("ws-fallback")).toEqual({
      ...DEFAULT_WORKBENCH_LAYOUT,
      navWidthPx: 333,
    });
  });
});
