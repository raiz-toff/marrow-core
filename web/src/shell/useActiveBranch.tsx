import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import { assertSafeBranchId } from "../api/client";
import type { BranchRecord } from "../api/types";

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

export interface ActiveBranchProviderProps {
  initialBranchId?: number;
  initialBranches?: ReadonlyArray<BranchRecord>;
  children: ReactNode;
}

export function ActiveBranchProvider({
  initialBranchId = 0,
  initialBranches,
  children,
}: ActiveBranchProviderProps) {
  const [branches, setBranchesState] = useState<ReadonlyArray<BranchRecord>>(
    () =>
      initialBranches && initialBranches.length > 0
        ? initialBranches
        : [MAIN_BRANCH_RECORD],
  );
  const [activeBranchId, setActiveBranchId] = useState<number>(() =>
    assertSafeBranchId(initialBranchId),
  );

  const selectBranch = useCallback((branchId: number) => {
    const safeId = assertSafeBranchId(branchId);
    setActiveBranchId(safeId);
  }, []);

  const setBranches = useCallback(
    (nextBranches: ReadonlyArray<BranchRecord>) => {
      const normalized =
        nextBranches.length > 0 ? nextBranches : [MAIN_BRANCH_RECORD];
      setBranchesState(normalized);
      setActiveBranchId((currentId) => {
        if (normalized.some((item) => item.branch_id === currentId)) {
          return currentId;
        }
        const mainEntry = normalized.find((item) => item.branch_id === 0);
        if (mainEntry !== undefined) {
          return mainEntry.branch_id;
        }
        const first = normalized[0];
        return first !== undefined ? first.branch_id : 0;
      });
    },
    [],
  );

  const activeBranch = useMemo(() => {
    const matched = branches.find(
      (item) => item.branch_id === activeBranchId,
    );
    if (matched !== undefined) {
      return matched;
    }
    return {
      ...MAIN_BRANCH_RECORD,
      branch_id: activeBranchId,
      name: activeBranchId === 0 ? "main" : `branch-${activeBranchId}`,
      snapshot_id: `${activeBranchId}@0`,
    };
  }, [branches, activeBranchId]);

  const value = useMemo<ActiveBranchContextValue>(
    () => ({
      branches,
      activeBranchId,
      activeBranch,
      selectBranch,
      setBranches,
    }),
    [branches, activeBranchId, activeBranch, selectBranch, setBranches],
  );

  return (
    <ActiveBranchContext.Provider value={value}>
      {children}
    </ActiveBranchContext.Provider>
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
