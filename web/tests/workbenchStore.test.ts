import { afterEach, describe, expect, it, vi } from "vitest";
import type { BranchRecord, EntityRecord } from "../src/api/types";
import {
  MAIN_BRANCH_FALLBACK,
  WorkbenchStore,
  type HistoryAdapter,
} from "../src/shell/workbenchStore";

class FakeHistoryAdapter implements HistoryAdapter {
  entries: string[];
  index = 0;
  readonly pushCalls: string[] = [];
  readonly replaceCalls: string[] = [];
  readonly popListeners = new Set<() => void>();

  constructor(initialUrl = "/") {
    this.entries = [initialUrl];
  }

  currentUrl(): string {
    return this.entries[this.index] ?? "/";
  }

  getLocation(): { pathname: string; search: string } {
    const raw = this.currentUrl();
    const queryIndex = raw.indexOf("?");
    if (queryIndex < 0) {
      return { pathname: raw || "/", search: "" };
    }
    return {
      pathname: raw.slice(0, queryIndex) || "/",
      search: raw.slice(queryIndex),
    };
  }

  pushUrl(url: string): void {
    this.entries = this.entries.slice(0, this.index + 1);
    this.entries.push(url);
    this.index = this.entries.length - 1;
    this.pushCalls.push(url);
  }

  replaceUrl(url: string): void {
    this.entries[this.index] = url;
    this.replaceCalls.push(url);
  }

  subscribePopState(listener: () => void): () => void {
    this.popListeners.add(listener);
    return () => {
      this.popListeners.delete(listener);
    };
  }

  back(): void {
    if (this.index <= 0) {
      return;
    }
    this.index -= 1;
    for (const listener of Array.from(this.popListeners)) {
      listener();
    }
  }

  forward(): void {
    if (this.index >= this.entries.length - 1) {
      return;
    }
    this.index += 1;
    for (const listener of Array.from(this.popListeners)) {
      listener();
    }
  }
}

function makeBranch(
  branchId: number,
  name: string,
  snapshotSeq = 0,
): BranchRecord {
  return {
    ...MAIN_BRANCH_FALLBACK,
    branch_id: branchId,
    name,
    head_snapshot_seq: snapshotSeq,
    last_snapshot_seq: snapshotSeq,
    last_intended_seq: snapshotSeq,
    last_observed_seq: snapshotSeq,
    snapshot_id: `${branchId}@${snapshotSeq}`,
  };
}

function makeEntity(
  branchId: number,
  kindId: string,
  entityId: string,
  snapshotSeq = 1,
): EntityRecord {
  return {
    branch_id: branchId,
    snapshot_id: `${branchId}@${snapshotSeq}`,
    kind_id: kindId,
    entity_id: entityId,
    intended: { hostname: "edge-01", status: "up" },
    observed: { hostname: "edge-01", status: "down" },
    untrusted_observed: true,
    untrusted_redacted: false,
  };
}

afterEach(() => {
  vi.useRealTimers();
});

describe("WorkbenchStore", () => {
  it("hydrates deep-link URLs and resolves slash-named branches once setBranches runs", () => {
    const deepLink =
      "/@b%2Fagent-42/entities/net.core.Endpoint/01940b12-0001?inspect=planes&filter=status%3Adown";
    const history = new FakeHistoryAdapter(deepLink);
    const store = new WorkbenchStore({ history });

    const initial = store.getSnapshot();
    expect(initial.activeBranchId).toBe(0);
    expect(initial.contextEpoch).toBe(1);
    expect(initial.route.branchRef).toBe("b/agent-42");
    expect(initial.activeView).toBe("entities");
    expect(initial.activeExtensionPageKey).toBeNull();
    expect(initial.selectedKindId).toBe("net.core.Endpoint");
    expect(initial.entitiesSubView).toEqual({ mode: "list" });
    expect(initial.pendingEntityRoute).toEqual({
      kindId: "net.core.Endpoint",
      entityId: "01940b12-0001",
    });
    expect(initial.query.inspect).toBe("planes");
    expect(initial.query.filter).toBe("status:down");

    store.ensureDefaultKind(["net.core.Device", "net.core.Endpoint"]);
    expect(store.getSnapshot().selectedKindId).toBe("net.core.Endpoint");
    expect(history.replaceCalls).toHaveLength(0);
    expect(history.pushCalls).toHaveLength(0);

    const branch42 = makeBranch(42, "b/agent-42", 9);
    store.setBranches([MAIN_BRANCH_FALLBACK, branch42]);

    const afterBranches = store.getSnapshot();
    expect(afterBranches.activeBranchId).toBe(42);
    expect(afterBranches.activeBranch).toEqual(branch42);
    expect(afterBranches.contextEpoch).toBe(2);
    expect(afterBranches.route.branchRef).toBe("b/agent-42");
    expect(afterBranches.pendingEntityRoute).toEqual({
      kindId: "net.core.Endpoint",
      entityId: "01940b12-0001",
    });
    expect(history.pushCalls).toHaveLength(0);
    expect(history.replaceCalls).toHaveLength(0);

    const endpoint = makeEntity(
      42,
      "net.core.Endpoint",
      "01940b12-0001",
      9,
    );
    store.resolveInspectedEntity(endpoint);

    const resolved = store.getSnapshot();
    expect(resolved.pendingEntityRoute).toBeNull();
    expect(resolved.entitiesSubView).toEqual({
      mode: "detail",
      entity: endpoint,
    });
    expect(history.pushCalls).toHaveLength(0);

    store.dispose();
  });

  it("resolves numeric branch refs after setBranches and clears missing deep-linked entities via replaceUrl", () => {
    const history = new FakeHistoryAdapter(
      "/@42/entities/net.core.Endpoint/missing-id?lens=relations",
    );
    const store = new WorkbenchStore({ history });

    expect(store.getSnapshot().activeBranchId).toBe(0);
    expect(store.getSnapshot().pendingEntityRoute).toEqual({
      kindId: "net.core.Endpoint",
      entityId: "missing-id",
      lens: "relations",
    });

    const branch42 = makeBranch(42, "b/agent-42", 4);
    store.setBranches([MAIN_BRANCH_FALLBACK, branch42]);

    expect(store.getSnapshot().activeBranchId).toBe(42);
    expect(store.getSnapshot().contextEpoch).toBe(2);
    expect(history.pushCalls).toHaveLength(0);

    store.clearMissingInspectedEntity("net.core.Endpoint", "missing-id");

    const fallback = store.getSnapshot();
    expect(fallback.entitiesSubView).toEqual({ mode: "list" });
    expect(fallback.pendingEntityRoute).toBeNull();
    expect(fallback.query.lens).toBeUndefined();
    expect(history.pushCalls).toHaveLength(0);
    expect(history.currentUrl()).toBe(
      "/@b%2Fagent-42/entities/net.core.Endpoint",
    );

    store.dispose();
  });

  it("uses pushUrl for path transitions, replaceUrl for ensureDefaultKind, and debounced replaceUrl for transient queries", () => {
    vi.useFakeTimers();
    const branch42 = makeBranch(42, "b/agent-42", 3);
    const history = new FakeHistoryAdapter("/");
    const store = new WorkbenchStore({
      history,
      initialBranches: [MAIN_BRANCH_FALLBACK, branch42],
    });

    store.ensureDefaultKind(["net.core.Device", "net.core.Endpoint"]);
    expect(history.pushCalls).toHaveLength(0);
    expect(history.replaceCalls).toEqual(["/@main/entities/net.core.Device"]);

    store.selectKind("net.core.Endpoint");
    expect(history.pushCalls).toHaveLength(1);
    expect(history.currentUrl()).toBe("/@main/entities/net.core.Endpoint");

    const entity = makeEntity(0, "net.core.Endpoint", "01940b12-0001", 1);
    store.openEntityDetail(entity);
    expect(history.pushCalls).toHaveLength(2);
    expect(history.currentUrl()).toBe(
      "/@main/entities/net.core.Endpoint/01940b12-0001",
    );

    const updatedEntity: EntityRecord = {
      ...entity,
      intended: { hostname: "edge-01-renamed", status: "up" },
    };
    const replaceCountBeforeSamePathDetail = history.replaceCalls.length;
    store.openEntityDetail(updatedEntity);
    expect(history.pushCalls).toHaveLength(2);
    expect(history.replaceCalls.length).toBe(
      replaceCountBeforeSamePathDetail + 1,
    );

    store.openRelations("net.core.Endpoint", "01940b12-0001", updatedEntity);
    expect(history.pushCalls).toHaveLength(3);
    expect(store.getSnapshot().entitiesSubView.mode).toBe("relations");
    expect(store.getSnapshot().query.lens).toBe("relations");
    expect(history.currentUrl()).toContain("lens=relations");

    store.navigateToView("drift");
    expect(history.pushCalls).toHaveLength(4);
    expect(history.currentUrl()).toBe("/@main/drift");

    store.openExtensionPage("pack.net.topology");
    expect(history.pushCalls).toHaveLength(5);
    expect(store.getSnapshot().activeExtensionPageKey).toBe(
      "pack.net.topology",
    );
    expect(history.currentUrl()).toBe("/@main/ext/pack.net.topology");

    store.selectBranch(42);
    expect(history.pushCalls).toHaveLength(6);
    expect(history.currentUrl()).toBe("/@b%2Fagent-42/ext/pack.net.topology");

    store.navigateToView("entities");
    expect(history.pushCalls).toHaveLength(7);
    expect(history.currentUrl()).toBe(
      "/@b%2Fagent-42/entities/net.core.Endpoint",
    );

    const replaceBaseline = history.replaceCalls.length;
    store.updateQueryImmediate({ inspect: "planes" });
    expect(store.getSnapshot().query.inspect).toBe("planes");
    expect(history.replaceCalls.length).toBe(replaceBaseline + 1);
    expect(history.pushCalls).toHaveLength(7);

    store.updateQueryTransient({ filter: "s" });
    expect(store.getSnapshot().query.filter).toBe("s");
    vi.advanceTimersByTime(100);

    store.updateQueryTransient({ filter: "st" });
    expect(store.getSnapshot().query.filter).toBe("st");
    vi.advanceTimersByTime(100);

    store.updateQueryTransient({ filter: "status:down" });
    expect(store.getSnapshot().query.filter).toBe("status:down");
    vi.advanceTimersByTime(349);
    expect(history.replaceCalls.length).toBe(replaceBaseline + 1);

    vi.advanceTimersByTime(1);
    expect(history.replaceCalls.length).toBe(replaceBaseline + 2);
    expect(history.pushCalls).toHaveLength(7);
    expect(history.currentUrl()).toContain("filter=status%3Adown");

    store.dispose();
  });

  it("restores Branch, View, Kind, and pendingEntityRoute on popstate Back/Forward and bumps contextEpoch on Branch change", () => {
    const branch42 = makeBranch(42, "b/agent-42", 5);
    const history = new FakeHistoryAdapter("/@main/entities/net.core.Device");
    const store = new WorkbenchStore({
      history,
      initialBranches: [MAIN_BRANCH_FALLBACK, branch42],
    });

    expect(store.getSnapshot().activeBranchId).toBe(0);
    expect(store.getSnapshot().selectedKindId).toBe("net.core.Device");
    expect(store.getSnapshot().contextEpoch).toBe(1);

    store.selectBranch(42);
    expect(store.getSnapshot().activeBranchId).toBe(42);
    expect(store.getSnapshot().contextEpoch).toBe(2);

    const entity = makeEntity(42, "net.core.Endpoint", "01940b12-0001", 5);
    store.openEntityDetail(entity);
    expect(store.getSnapshot().selectedKindId).toBe("net.core.Endpoint");
    expect(store.getSnapshot().entitiesSubView.mode).toBe("detail");
    expect(store.getSnapshot().contextEpoch).toBe(2);

    store.navigateToView("drift");
    expect(store.getSnapshot().activeView).toBe("drift");
    expect(store.getSnapshot().contextEpoch).toBe(2);

    const pushBaseline = history.pushCalls.length;
    const replaceBaseline = history.replaceCalls.length;

    history.back();
    const backToDetail = store.getSnapshot();
    expect(backToDetail.activeBranchId).toBe(42);
    expect(backToDetail.activeView).toBe("entities");
    expect(backToDetail.selectedKindId).toBe("net.core.Endpoint");
    expect(backToDetail.pendingEntityRoute).toEqual({
      kindId: "net.core.Endpoint",
      entityId: "01940b12-0001",
    });
    expect(backToDetail.contextEpoch).toBe(2);

    history.back();
    const backToBranch42Kind = store.getSnapshot();
    expect(backToBranch42Kind.activeBranchId).toBe(42);
    expect(backToBranch42Kind.selectedKindId).toBe("net.core.Device");
    expect(backToBranch42Kind.pendingEntityRoute).toBeNull();
    expect(backToBranch42Kind.contextEpoch).toBe(2);

    history.back();
    const backToMain = store.getSnapshot();
    expect(backToMain.activeBranchId).toBe(0);
    expect(backToMain.activeBranch.name).toBe("main");
    expect(backToMain.selectedKindId).toBe("net.core.Device");
    expect(backToMain.contextEpoch).toBe(3);

    history.forward();
    const forwardToBranch42 = store.getSnapshot();
    expect(forwardToBranch42.activeBranchId).toBe(42);
    expect(forwardToBranch42.contextEpoch).toBe(4);

    expect(history.pushCalls.length).toBe(pushBaseline);
    expect(history.replaceCalls.length).toBe(replaceBaseline);

    store.dispose();
  });

  it("increments contextEpoch strictly on activeBranchId or active snapshot_id changes and cleans up on dispose", () => {
    vi.useFakeTimers();
    const mainV0 = makeBranch(0, "main", 0);
    const branch7V1 = makeBranch(7, "b/feature-7", 1);
    const history = new FakeHistoryAdapter("/@main/entities/net.core.Device");
    const store = new WorkbenchStore({
      history,
      initialBranches: [mainV0, branch7V1],
    });

    const { subscribe, getSnapshot } = store;
    let notifications = 0;
    const unsubscribe = subscribe(() => {
      notifications += 1;
    });

    const snap1 = getSnapshot();
    expect(Object.is(snap1, getSnapshot())).toBe(true);
    expect(snap1.contextEpoch).toBe(1);

    store.selectKind("net.core.Endpoint");
    store.navigateToView("branches");
    store.updateQueryImmediate({ filter: "open" });
    expect(getSnapshot().contextEpoch).toBe(1);

    const branch7V2 = makeBranch(7, "b/feature-7", 2);
    store.setBranches([mainV0, branch7V2]);
    expect(getSnapshot().contextEpoch).toBe(1);

    const mainV3 = makeBranch(0, "main", 3);
    store.setBranches([mainV3, branch7V2]);
    expect(getSnapshot().activeBranch.snapshot_id).toBe("0@3");
    expect(getSnapshot().contextEpoch).toBe(2);

    store.selectBranch(7);
    expect(getSnapshot().activeBranchId).toBe(7);
    expect(getSnapshot().contextEpoch).toBe(3);

    store.selectBranch(7);
    expect(getSnapshot().contextEpoch).toBe(3);

    store.setBranches([mainV3]);
    expect(getSnapshot().activeBranchId).toBe(0);
    expect(getSnapshot().contextEpoch).toBe(4);
    expect(notifications).toBeGreaterThan(0);

    expect(history.popListeners.size).toBe(1);
    const replaceBeforeDispose = history.replaceCalls.length;
    store.updateQueryTransient({ filter: "pending-before-dispose" });

    store.dispose();
    unsubscribe();

    expect(history.popListeners.size).toBe(0);
    vi.advanceTimersByTime(500);
    expect(history.replaceCalls.length).toBe(replaceBeforeDispose);
  });
});
