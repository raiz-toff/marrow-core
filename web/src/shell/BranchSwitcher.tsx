import { useId, type ChangeEvent } from "react";
import { StatusDot } from "@marrow/ui-primitives";
import { useActiveBranch } from "./useActiveBranch";

function resolveBranchDotStatus(
  branchId: number,
  status: string,
): "ok" | "drift" | "error" | "muted" {
  if (status === "conflict_requires_rebase") {
    return "drift";
  }
  if (status === "aborted") {
    return "muted";
  }
  if (branchId === 0 || status === "open" || status === "merged") {
    return "ok";
  }
  return "muted";
}

function resolveBranchStatusLabel(branchId: number, status: string): string {
  if (branchId === 0) {
    return "In sync";
  }
  if (status === "conflict_requires_rebase") {
    return "Drift";
  }
  return status;
}

export function BranchSwitcher() {
  const selectId = useId();
  const { branches, activeBranchId, activeBranch, selectBranch } =
    useActiveBranch();

  function handleChange(event: ChangeEvent<HTMLSelectElement>): void {
    const parsed = Number(event.target.value);
    if (Number.isSafeInteger(parsed) && parsed >= 0) {
      selectBranch(parsed);
    }
  }

  return (
    <div className="marrow-branch-switcher">
      <label className="marrow-branch-label" htmlFor={selectId}>
        Branch
      </label>
      <select
        id={selectId}
        className="marrow-branch-select"
        aria-label="Active Branch Context"
        value={String(activeBranchId)}
        onChange={handleChange}
      >
        {branches.map((branch) => (
          <option key={branch.branch_id} value={String(branch.branch_id)}>
            {branch.name} ({branch.snapshot_id})
          </option>
        ))}
      </select>
      <StatusDot
        status={resolveBranchDotStatus(
          activeBranch.branch_id,
          activeBranch.status,
        )}
        label={resolveBranchStatusLabel(
          activeBranch.branch_id,
          activeBranch.status,
        )}
      />
      <span className="marrow-snapshot-badge" title="Active Snapshot ID">
        {activeBranch.snapshot_id}
      </span>
    </div>
  );
}
