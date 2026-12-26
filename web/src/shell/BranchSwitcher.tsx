import { useId, type ChangeEvent } from "react";
import { IconGitBranch } from "@tabler/icons-react";
import { cn } from "cn";
import { cleanBranchName, humanizeBranchStatus } from "../lib/nsotCatalog";
import { useActiveBranch } from "./useActiveBranch";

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

  const visibleBranches = branches.filter(
    (b) =>
      b.branch_id === 0 ||
      b.branch_id === activeBranchId ||
      b.status === "open" ||
      b.status === "pending_human_approval" ||
      b.status === "conflict_requires_rebase",
  );

  const statusMeta = humanizeBranchStatus(
    activeBranch.status,
    activeBranch.branch_id,
  );
  const isDraft = activeBranch.branch_id !== 0;

  return (
    <div
      className={cn(
        "inline-flex h-[30px] items-center gap-1.5 rounded-lg border px-2.5 text-xs transition-colors",
        isDraft
          ? "border-blue-500/35 bg-card text-foreground"
          : "border-border bg-card text-foreground",
      )}
    >
      <IconGitBranch
        stroke={1.8}
        className="size-3.5 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      <span
        className={cn(
          "size-2 shrink-0 rounded-full",
          statusMeta.tone === "ok"
            ? "bg-emerald-600 dark:bg-emerald-400"
            : statusMeta.tone === "warn"
              ? "bg-amber-600 dark:bg-amber-400"
              : statusMeta.tone === "info"
                ? "bg-blue-600 dark:bg-blue-400"
                : "bg-muted-foreground",
        )}
        aria-hidden="true"
      />
      <label className="marrow-sr-only" htmlFor={selectId}>
        Active Branch Context
      </label>
      <select
        id={selectId}
        className="marrow-branch-select h-6 max-w-[180px] cursor-pointer truncate rounded bg-transparent pr-1 font-mono text-xs font-medium text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        aria-label="Active Branch Context"
        value={String(activeBranchId)}
        onChange={handleChange}
      >
        {visibleBranches.map((branch) => {
          const clean = cleanBranchName(branch.name, branch.branch_id);
          const meta = humanizeBranchStatus(branch.status, branch.branch_id);
          return (
            <option
              key={branch.branch_id}
              value={String(branch.branch_id)}
              className="bg-popover font-sans text-popover-foreground"
            >
              {branch.branch_id === 0
                ? "main (live)"
                : `${clean} · ${meta.label}`}
            </option>
          );
        })}
      </select>
    </div>
  );
}
