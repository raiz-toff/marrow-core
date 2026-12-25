import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { assertSafeBranchId } from "../api/client";
import type { BranchRecord } from "../api/types";
import {
  WorkbenchStore,
  type WorkbenchSnapshot,
  type WorkbenchStoreOptions,
} from "./workbenchStore";

export const MAIN_BRANCH_RECORD: BranchRecord = {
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

export interface ActiveBranchContextValue {
  branches: ReadonlyArray<BranchRecord>;
  activeBranchId: number;
  activeBranch: BranchRecord;
  selectBranch: (branchId: number) => void;
  setBranches: (nextBranches: ReadonlyArray<BranchRecord>) => void;
}

const ActiveBranchContext = createContext<ActiveBranchContextValue | null>(
  null,
);

const WorkbenchStoreContext = createContext<WorkbenchStore | null>(null);

export interface ActiveBranchProviderProps {
  initialBranchId?: number;
  initialBranches?: ReadonlyArray<BranchRecord>;
  store?: WorkbenchStore;
  syncHistory?: boolean;
  children: ReactNode;
}

function buildFallbackStoreOptions(
  initialBranchId: number,
  initialBranches: ReadonlyArray<BranchRecord> | undefined,
  syncHistory: boolean,
): WorkbenchStoreOptions {
  const safeInitialId = assertSafeBranchId(initialBranchId);
  const normalizedBranches =
    initialBranches !== undefined && initialBranches.length > 0
      ? initialBranches
      : [MAIN_BRANCH_RECORD];
  return {
    initialBranchId: safeInitialId,
    initialBranches: normalizedBranches,
    syncHistory,
  };
}

export function ActiveBranchProvider({
  initialBranchId = 0,
  initialBranches,
  store: externalStore,
  syncHistory = false,
  children,
}: ActiveBranchProviderProps) {
  const initConfigRef = useRef({
    initialBranchId,
    initialBranches,
    syncHistory,
  });
  initConfigRef.current = {
    initialBranchId,
    initialBranches,
    syncHistory,
  };

  const [fallbackStore, setFallbackStore] = useState<WorkbenchStore | null>(
    () =>
      externalStore === undefined
        ? new WorkbenchStore(
            buildFallbackStoreOptions(
              initialBranchId,
              initialBranches,
              syncHistory,
            ),
          )
        : null,
  );
  const disposedFallbackRef = useRef<WorkbenchStore | null>(null);

  useEffect(() => {
    if (externalStore !== undefined) {
      if (fallbackStore !== null) {
        disposedFallbackRef.current = fallbackStore;
        fallbackStore.dispose();
        setFallbackStore(null);
      }
      return;
    }

    if (
      fallbackStore === null ||
      disposedFallbackRef.current === fallbackStore
    ) {
      const cfg = initConfigRef.current;
      const fresh = new WorkbenchStore(
        buildFallbackStoreOptions(
          cfg.initialBranchId,
          cfg.initialBranches,
          cfg.syncHistory,
        ),
      );
      disposedFallbackRef.current = null;
      setFallbackStore(fresh);
      return;
    }

    const owned = fallbackStore;
    return () => {
      disposedFallbackRef.current = owned;
      owned.dispose();
    };
  }, [externalStore, fallbackStore]);

  const activeStore = useMemo<WorkbenchStore>(() => {
    if (externalStore !== undefined) {
      return externalStore;
    }
    if (fallbackStore !== null) {
      return fallbackStore;
    }
    const cfg = initConfigRef.current;
    return new WorkbenchStore(
      buildFallbackStoreOptions(
        cfg.initialBranchId,
        cfg.initialBranches,
        cfg.syncHistory,
      ),
    );
  }, [externalStore, fallbackStore]);

  const subscribe = useCallback(
    (listener: () => void) => activeStore.subscribe(listener),
    [activeStore],
  );
  const getSnapshot = useCallback(
    (): WorkbenchSnapshot => activeStore.getSnapshot(),
    [activeStore],
  );
  const snapshot = useSyncExternalStore(subscribe, getSnapshot, getSnapshot);

  const selectBranch = useCallback(
    (branchId: number) => {
      const safeId = assertSafeBranchId(branchId);
      activeStore.selectBranch(safeId);
    },
    [activeStore],
  );

  const setBranches = useCallback(
    (nextBranches: ReadonlyArray<BranchRecord>) => {
      const normalized =
        nextBranches.length > 0 ? nextBranches : [MAIN_BRANCH_RECORD];
      activeStore.setBranches(normalized);
    },
    [activeStore],
  );

  const value = useMemo<ActiveBranchContextValue>(
    () => ({
      branches: snapshot.branches,
      activeBranchId: snapshot.activeBranchId,
      activeBranch: snapshot.activeBranch,
      selectBranch,
      setBranches,
    }),
    [
      snapshot.branches,
      snapshot.activeBranchId,
      snapshot.activeBranch,
      selectBranch,
      setBranches,
    ],
  );

  return (
    <WorkbenchStoreContext.Provider value={activeStore}>
      <ActiveBranchContext.Provider value={value}>
        {children}
      </ActiveBranchContext.Provider>
    </WorkbenchStoreContext.Provider>
  );
}

export function useActiveBranch(): ActiveBranchContextValue {
  const ctx = useContext(ActiveBranchContext);
  if (ctx === null) {
    throw new Error(
      "useActiveBranch requires an ancestor ActiveBranchProvider.",
    );
  }
  return ctx;
}

export function useWorkbenchStore(): WorkbenchStore {
  const store = useContext(WorkbenchStoreContext);
  if (store === null) {
    throw new Error(
      "useWorkbenchStore requires an ancestor ActiveBranchProvider.",
    );
  }
  return store;
}
