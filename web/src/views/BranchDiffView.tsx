import React, { useCallback, useEffect, useMemo, useState } from "react";
import {
  Button,
  HairlineTable,
  Input,
  PlaneChip,
  SecretPill,
  StatusDot,
  Surface,
  type HairlineColumn,
} from "@marrow/ui-primitives";
import {
  abortBranch,
  createBranch,
  getBranchDiff,
  getBranchProposal,
  listProposalChecks,
  mergeBranch,
  rebaseBranch,
  submitProposal,
  validateMerge,
} from "../api/client";
import {
  formatStaleExternalCheckMessage,
  formatTruncatedListMessage,
} from "../api/errors";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
} from "../api/secretMask";
import type {
  BootstrapPlugin,
  BranchDiffReport,
  BranchRecord,
  DiffMutationItem,
  ExternalCheckRecord,
  MergeConflictItem,
  PrincipalSummary,
  ProposalRecord,
  ValidateMergeReport,
} from "../api/types";
import {
  IframeSandboxHost,
  TokenSyncService,
  resolveTierBSlotMounts,
  type ActiveBranchContextWire,
  type PendingMutationProposal,
} from "../extensions";
import {
  handleTablistArrowKey,
  isEditableElement,
} from "../shell/KeyboardRouter";
import {
  CanvasDataGrid,
  type CanvasGridColumn,
} from "../viewport/CanvasDataGrid";
import { shouldUseCanvasDataGrid } from "../viewport/viewportMount";

export interface BranchDiffViewProps {
  branch: BranchRecord;
  branches: ReadonlyArray<BranchRecord>;
  principal?: PrincipalSummary;
  onSelectBranch: (branchId: number) => void;
  onOpenProvenance: () => void;
  onMutated: () => void;
  onError: (err: unknown) => void;
  refreshTick: number;
  plugins?: ReadonlyArray<BootstrapPlugin>;
  contextEpoch?: number;
  tokenSync?: TokenSyncService;
  principalCanWrite?: boolean;
  onProposeMutation?: (proposal: PendingMutationProposal) => void;
  onExtensionNavigate?: (target: {
    route: "entity" | "branch" | "drift";
    id: string;
    kindId?: string;
  }) => void;
}

const UTF8_ENCODER = new TextEncoder();
const DIFF_GRID_COLUMN_COUNT = 4;
const DIFF_CHORD_TIMEOUT_MS = 800;

export function clampCheckSummaryBytes(raw: string, maxBytes = 256): string {
  const masked = maskSecretsInText(raw);
  if (UTF8_ENCODER.encode(masked).byteLength <= maxBytes) {
    return masked;
  }
  let usedBytes = 0;
  let out = "";
  for (const codePoint of masked) {
    const chunkLen = UTF8_ENCODER.encode(codePoint).byteLength;
    if (usedBytes + chunkLen > maxBytes) {
      break;
    }
    out += codePoint;
    usedBytes += chunkLen;
  }
  return out;
}

export function isHttpsArtifactUri(rawUri: string): boolean {
  const trimmed = rawUri.trim();
  if (!/^https:\/\/[^\s<>"'`]+$/.test(trimmed)) {
    return false;
  }
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === "https:";
  } catch {
    return false;
  }
}

function formatDiffScalar(value: unknown): string {
  if (value === null || value === undefined) {
    return "—";
  }
  if (typeof value === "string") {
    return maskSecretsInText(value);
  }
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  try {
    return maskSecretsInText(JSON.stringify(value));
  } catch {
    return maskSecretsInText(String(value));
  }
}

function formatDiffTextValue(value: unknown): string {
  if (isSecretRefUri(value)) {
    return maskSecretUri(value);
  }
  return formatDiffScalar(value);
}

function renderDiffValueNode(value: unknown): React.ReactNode {
  if (isSecretRefUri(value)) {
    return <SecretPill value={maskSecretUri(value)} />;
  }
  return <span className="marrow-mono">{formatDiffScalar(value)}</span>;
}

function collectChangedFields(item: DiffMutationItem): string[] {
  if (item.changed_fields && item.changed_fields.length > 0) {
    return [...item.changed_fields];
  }
  const keys = new Set<string>();
  if (item.before) {
    for (const k of Object.keys(item.before)) {
      keys.add(k);
    }
  }
  if (item.after) {
    for (const k of Object.keys(item.after)) {
      keys.add(k);
    }
  }
  return Array.from(keys).sort((a, b) => a.localeCompare(b));
}

export function BranchDiffView({
  branch,
  branches,
  principal,
  onSelectBranch,
  onOpenProvenance,
  onMutated,
  onError,
  refreshTick,
  plugins,
  contextEpoch,
  tokenSync,
  principalCanWrite,
  onProposeMutation,
  onExtensionNavigate,
}: BranchDiffViewProps): React.JSX.Element {
  const tabIdPrefix = React.useId();
  const [tabSelection, setTabSelection] = useState<{
    scopeKey: string;
    tabKey: string;
  } | null>(null);
  const [newBranchName, setNewBranchName] = useState<string>("");
  const [proposalRationale, setProposalRationale] = useState<string>("");
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [loading, setLoading] = useState<boolean>(false);

  const [diffReport, setDiffReport] = useState<BranchDiffReport | null>(null);
  const [mergeReport, setMergeReport] = useState<ValidateMergeReport | null>(
    null,
  );
  const [proposal, setProposal] = useState<ProposalRecord | null>(null);
  const [checks, setChecks] = useState<ReadonlyArray<ExternalCheckRecord>>([]);
  const [refreshingChecks, setRefreshingChecks] = useState<boolean>(false);
  const [selectedDiffRowIdx, setSelectedDiffRowIdx] = useState<number>(0);

  const isMainBranch = branch.branch_id === 0;
  const isAgentPrincipal = principal?.principal_type === "agent";
  const isBranchOpen = branch.status === "open" || branch.status === "conflict_requires_rebase";
  const diffRowCount = isMainBranch ? 0 : (diffReport?.mutations.length ?? 0);

  const resolvedTokenSync = useMemo<TokenSyncService>(
    () => tokenSync ?? new TokenSyncService(),
    [tokenSync],
  );

  const stepDiffRow = useCallback(
    (direction: 1 | -1): void => {
      setSelectedDiffRowIdx((prev) => {
        if (diffRowCount <= 0) {
          return 0;
        }
        const current = Math.min(Math.max(0, prev), diffRowCount - 1);
        return Math.min(Math.max(0, current + direction), diffRowCount - 1);
      });
    },
    [diffRowCount],
  );

  useEffect(() => {
    if (diffRowCount <= 0) {
      return;
    }

    let armedBracket: "[" | "]" | null = null;
    let chordTimer: ReturnType<typeof setTimeout> | null = null;

    const clearBracketChord = (): void => {
      armedBracket = null;
      if (chordTimer !== null) {
        clearTimeout(chordTimer);
        chordTimer = null;
      }
    };

    const armBracketChord = (bracket: "[" | "]"): void => {
      clearBracketChord();
      armedBracket = bracket;
      chordTimer = setTimeout(() => {
        armedBracket = null;
        chordTimer = null;
      }, DIFF_CHORD_TIMEOUT_MS);
    };

    const handleWindowKeyDown = (event: KeyboardEvent): void => {
      const activeEl =
        typeof document !== "undefined" ? document.activeElement : null;
      if (
        isEditableElement(event.target) ||
        isEditableElement(activeEl) ||
        activeEl?.closest('[aria-modal="true"]') !== null
      ) {
        clearBracketChord();
        return;
      }
      if (event.metaKey || event.ctrlKey || event.altKey) {
        clearBracketChord();
        return;
      }

      if (armedBracket !== null) {
        const prefix = armedBracket;
        clearBracketChord();
        if (event.key.toLowerCase() === "c" && !event.shiftKey) {
          event.preventDefault();
          stepDiffRow(prefix === "]" ? 1 : -1);
          return;
        }
        if (event.key === "]" || event.key === "[") {
          event.preventDefault();
          armBracketChord(event.key);
        }
        return;
      }

      if (event.key === "]" || event.key === "[") {
        event.preventDefault();
        armBracketChord(event.key);
      }
    };

    window.addEventListener("keydown", handleWindowKeyDown);
    return () => {
      clearBracketChord();
      window.removeEventListener("keydown", handleWindowKeyDown);
    };
  }, [diffRowCount, stepDiffRow]);

  useEffect(() => {
    if (isMainBranch) {
      setDiffReport(null);
      setMergeReport(null);
      setProposal(null);
      setChecks([]);
      setLoading(false);
      return;
    }

    let cancelled = false;
    setLoading(true);

    async function loadBranchInspection(): Promise<void> {
      try {
        const [diffRes, mergeRes, proposalRes] = await Promise.all([
          getBranchDiff(branch.branch_id, 0),
          validateMerge(branch.branch_id, 0),
          getBranchProposal(branch.branch_id),
        ]);
        if (cancelled) {
          return;
        }
        setDiffReport(diffRes);
        setSelectedDiffRowIdx(0);
        setMergeReport(mergeRes);
        setProposal(proposalRes);

        if (proposalRes !== null) {
          try {
            const loadedChecks = await listProposalChecks(
              proposalRes.proposal_id,
            );
            if (!cancelled) {
              setChecks(loadedChecks);
            }
          } catch (chkErr) {
            if (!cancelled) {
              setChecks(proposalRes.external_checks ?? []);
              onError(chkErr);
            }
          }
        } else {
          setChecks([]);
        }
      } catch (err) {
        if (!cancelled) {
          onError(err);
        }
      } finally {
        if (!cancelled) {
          setLoading(false);
        }
      }
    }

    void loadBranchInspection();
    return () => {
      cancelled = true;
    };
  }, [branch.branch_id, branch.snapshot_id, isMainBranch, refreshTick, onError]);

  const activeProposalId =
    !isMainBranch && proposal !== null ? proposal.proposal_id : null;
  const hasPendingExternalCheck = useMemo(
    () => checks.some((chk) => chk.status === "pending"),
    [checks],
  );

  const handleRefreshChecks = useCallback(async (): Promise<void> => {
    if (activeProposalId === null) {
      return;
    }
    setRefreshingChecks(true);
    try {
      const latest = await listProposalChecks(activeProposalId);
      setChecks(latest);
    } catch (err) {
      onError(err);
    } finally {
      setRefreshingChecks(false);
    }
  }, [activeProposalId, onError]);

  useEffect(() => {
    if (activeProposalId === null || !hasPendingExternalCheck) {
      return;
    }
    let cancelled = false;
    let inFlight = false;
    const timerId = setInterval(() => {
      if (cancelled || inFlight) {
        return;
      }
      inFlight = true;
      void listProposalChecks(activeProposalId)
        .then((latest) => {
          if (!cancelled) {
            setChecks(latest);
          }
        })
        .catch((err: unknown) => {
          if (!cancelled) {
            onError(err);
          }
        })
        .finally(() => {
          inFlight = false;
        });
    }, 3000);

    return () => {
      cancelled = true;
      clearInterval(timerId);
    };
  }, [activeProposalId, hasPendingExternalCheck, onError]);

  const handleCreateBranch = async (): Promise<void> => {
    if (busyAction !== null) {
      return;
    }
    const cleanName =
      newBranchName.trim() || `branch-${branch.last_snapshot_seq}`;
    setBusyAction("create");
    try {
      const created = await createBranch({
        name: cleanName,
        parent_branch_id: 0,
      });
      setNewBranchName("");
      onMutated();
      onSelectBranch(created.branch_id);
    } catch (err) {
      onError(err);
    } finally {
      setBusyAction(null);
    }
  };

  const handleRebase = async (): Promise<void> => {
    if (busyAction !== null || isMainBranch) {
      return;
    }
    setBusyAction("rebase");
    try {
      await rebaseBranch(branch.branch_id);
      onMutated();
    } catch (err) {
      onError(err);
    } finally {
      setBusyAction(null);
    }
  };

  const handleSubmitProposal = async (): Promise<void> => {
    if (busyAction !== null || isMainBranch) {
      return;
    }
    setBusyAction("proposal");
    try {
      const cleanRationale = proposalRationale.trim();
      const createdProposal = await submitProposal(branch.branch_id, {
        target_branch_id: 0,
        rationale: cleanRationale.length > 0 ? cleanRationale : undefined,
      });
      setProposal(createdProposal);
      setProposalRationale("");
      onMutated();
    } catch (err) {
      onError(err);
    } finally {
      setBusyAction(null);
    }
  };

  const handleMergeToMain = async (): Promise<void> => {
    if (busyAction !== null || isMainBranch || isAgentPrincipal) {
      return;
    }
    setBusyAction("merge");
    try {
      await mergeBranch(branch.branch_id, {
        target_branch_id: 0,
        proposal_id: proposal?.proposal_id,
      });
      onMutated();
      onSelectBranch(0);
    } catch (err) {
      onError(err);
    } finally {
      setBusyAction(null);
    }
  };

  const handleAbortBranch = async (): Promise<void> => {
    if (busyAction !== null || isMainBranch) {
      return;
    }
    setBusyAction("abort");
    try {
      await abortBranch(branch.branch_id);
      onMutated();
      onSelectBranch(0);
    } catch (err) {
      onError(err);
    } finally {
      setBusyAction(null);
    }
  };

  const branchSummaryColumns = useMemo<
    ReadonlyArray<HairlineColumn<BranchRecord>>
  >(
    () => [
      {
        key: "branch_id",
        header: "Branch ID",
        mono: true,
        render: (row) => String(row.branch_id),
      },
      {
        key: "name",
        header: "Branch Name",
        render: (row) => row.name,
      },
      {
        key: "snapshot_id",
        header: "Head Snapshot",
        mono: true,
        render: (row) => row.snapshot_id,
      },
      {
        key: "base_snapshot_seq",
        header: "Base Seq",
        mono: true,
        render: (row) => String(row.base_snapshot_seq),
      },
      {
        key: "status",
        header: "Status",
        render: (row) => (
          <StatusDot
            status={
              row.status === "conflict_requires_rebase"
                ? "drift"
                : row.status === "open"
                  ? "ok"
                  : "muted"
            }
            label={row.branch_id === 0 ? "In sync" : row.status}
          />
        ),
      },
      {
        key: "switch",
        header: "Context",
        render: (row) =>
          row.branch_id === branch.branch_id ? (
            <StatusDot status="ok" label="Active" />
          ) : (
            <Button
              variant="secondary"
              compact
              onClick={(event) => {
                event.stopPropagation();
                onSelectBranch(row.branch_id);
              }}
            >
              Switch Branch
            </Button>
          ),
      },
    ],
    [branch.branch_id, onSelectBranch],
  );

  const conflictColumns = useMemo<
    ReadonlyArray<HairlineColumn<MergeConflictItem>>
  >(
    () => [
      {
        key: "kind",
        header: "Conflict Kind",
        mono: true,
        render: (row) => <StatusDot status="error" label={row.kind} mono />,
      },
      {
        key: "target",
        header: "Entity",
        mono: true,
        render: (row) =>
          [row.kind_id, row.entity_id].filter(Boolean).join(" · ") || "—",
      },
      {
        key: "field",
        header: "Field",
        mono: true,
        render: (row) => row.field ?? "—",
      },
      {
        key: "base_value",
        header: "Base",
        render: (row) => renderDiffValueNode(row.base_value),
      },
      {
        key: "source_value",
        header: "Branch Value",
        render: (row) => (
          <span className="marrow-diff-after">
            {renderDiffValueNode(row.source_value)}
          </span>
        ),
      },
      {
        key: "target_value",
        header: "Target main Value",
        render: (row) => (
          <span className="marrow-diff-before">
            {renderDiffValueNode(row.target_value)}
          </span>
        ),
      },
      {
        key: "guidance",
        header: "Resolution",
        render: (row) => {
          const text = [row.message, row.fix_hint]
            .filter((part): part is string => typeof part === "string" && part.trim().length > 0)
            .map((part) => maskSecretsInText(part.trim()))
            .join(" ");
          return text || "Rebase or edit the conflicting field.";
        },
      },
    ],
    [],
  );

  const entityDiffRows = diffReport?.mutations ?? [];
  const clampedDiffRowIdx =
    entityDiffRows.length === 0
      ? 0
      : Math.min(Math.max(0, selectedDiffRowIdx), entityDiffRows.length - 1);
  const activeDiffRow = entityDiffRows[clampedDiffRowIdx] ?? null;

  const mutationColumns = useMemo<
    ReadonlyArray<HairlineColumn<DiffMutationItem>>
  >(
    () => [
      {
        key: "op",
        header: "Operation",
        mono: true,
        render: (row) => (
          <span
            className="marrow-inline-chips"
            data-diff-active={row === activeDiffRow ? "true" : undefined}
          >
            <span className="marrow-mono">{row.op}</span>
            <PlaneChip
              plane={row.plane === "observed" ? "observed" : "intended"}
            />
          </span>
        ),
      },
      {
        key: "kind_id",
        header: "Schema Kind",
        mono: true,
        render: (row) => row.kind_id,
      },
      {
        key: "entity_id",
        header: "Entity ID",
        mono: true,
        render: (row) => row.entity_id,
      },
      {
        key: "changes",
        header: "Before vs After",
        render: (row) => {
          const fields = collectChangedFields(row);
          if (fields.length === 0) {
            return <span className="marrow-mono">{row.op}</span>;
          }
          return (
            <div className="marrow-field-list">
              {fields.map((fieldName) => (
                <div key={fieldName} className="marrow-inline-chips">
                  <span className="marrow-field-name">{fieldName}:</span>
                  <span className="marrow-diff-before">
                    {renderDiffValueNode(row.before?.[fieldName])}
                  </span>
                  <span aria-hidden="true">-&gt;</span>
                  <span className="marrow-diff-after">
                    {renderDiffValueNode(row.after?.[fieldName])}
                  </span>
                </div>
              ))}
            </div>
          );
        },
      },
    ],
    [activeDiffRow],
  );

  const canvasMutationColumns = useMemo<
    ReadonlyArray<CanvasGridColumn<DiffMutationItem>>
  >(
    () => [
      {
        id: "op",
        header: "Operation",
        widthPx: 180,
        mono: true,
        getValue: (row) =>
          `${row.op} (${row.plane === "observed" ? "observed" : "intended"})`,
      },
      {
        id: "kind_id",
        header: "Schema Kind",
        widthPx: 200,
        mono: true,
        getValue: (row) => row.kind_id,
      },
      {
        id: "entity_id",
        header: "Entity ID",
        widthPx: 240,
        mono: true,
        getValue: (row) => row.entity_id,
      },
      {
        id: "changes",
        header: "Before vs After",
        mono: true,
        getValue: (row) => {
          const fields = collectChangedFields(row);
          if (fields.length === 0) {
            return row.op;
          }
          return fields
            .map(
              (fieldName) =>
                `${fieldName}: ${formatDiffTextValue(row.before?.[fieldName])} -> ${formatDiffTextValue(row.after?.[fieldName])}`,
            )
            .join("; ");
        },
      },
    ],
    [],
  );

  const externalCheckColumns = useMemo<
    ReadonlyArray<HairlineColumn<ExternalCheckRecord>>
  >(
    () => [
      {
        key: "name",
        header: "Check Name",
        mono: true,
        render: (chk) => (
          <span className="marrow-inline-chips">
            <span className="marrow-mono">{chk.name}</span>
            {chk.required_for_merge ? (
              <span className="marrow-brand-tag">Required</span>
            ) : (
              <span className="marrow-brand-tag">Advisory</span>
            )}
          </span>
        ),
      },
      {
        key: "status",
        header: "Status",
        render: (chk) => {
          const isStale =
            Boolean(chk.stale) ||
            chk.status === "stale" ||
            chk.snapshot_id !== branch.snapshot_id;
          if (isStale) {
            return (
              <div className="marrow-field-list">
                <StatusDot status="drift" label="Stale" />
                <span className="marrow-status-banner-text">
                  {formatStaleExternalCheckMessage(
                    chk.name,
                    chk.snapshot_id,
                    branch.snapshot_id,
                  )}
                </span>
              </div>
            );
          }
          if (chk.status === "pass") {
            return <StatusDot status="ok" label="Pass" />;
          }
          if (chk.status === "fail") {
            return <StatusDot status="error" label="Fail" />;
          }
          return <StatusDot status="muted" label="Pending" />;
        },
      },
      {
        key: "snapshot_id",
        header: "Evaluated Snapshot",
        mono: true,
        render: (chk) => chk.snapshot_id,
      },
      {
        key: "producer",
        header: "Producer",
        mono: true,
        render: (chk) => chk.producer_principal,
      },
      {
        key: "summary",
        header: "Summary",
        render: (chk) => clampCheckSummaryBytes(chk.summary, 256),
      },
      {
        key: "artifact_uri",
        header: "Artifact URI",
        render: (chk) => {
          const rawUri = chk.artifact_uri?.trim() ?? "";
          if (rawUri.length === 0) {
            return "—";
          }
          const safeDisplay = maskSecretsInText(rawUri);
          if (isHttpsArtifactUri(rawUri) && !isSecretRefUri(rawUri)) {
            return (
              <a
                className="marrow-code-uri marrow-mono"
                href={rawUri}
                target="_blank"
                rel="noopener noreferrer"
              >
                {safeDisplay}
              </a>
            );
          }
          return (
            <code className="marrow-code-uri marrow-mono">{safeDisplay}</code>
          );
        },
      },
    ],
    [branch.snapshot_id],
  );

  const diffTabMounts = useMemo(
    () =>
      plugins && plugins.length > 0
        ? resolveTierBSlotMounts(plugins, "branch.diff_view")
        : [],
    [plugins],
  );

  const branchWire = useMemo<ActiveBranchContextWire>(() => {
    const isWritableBranch =
      branch.branch_id !== 0 &&
      (branch.status === "open" || branch.status === "conflict_requires_rebase");
    return {
      branch_id: branch.branch_id,
      branch_name: branch.name,
      snapshot_id: branch.snapshot_id,
      snapshot_seq: branch.head_snapshot_seq ?? branch.last_snapshot_seq,
      mode:
        (principalCanWrite ?? false) && isWritableBranch
          ? "branch_write"
          : "read_only",
      can_mutate_main: false,
    };
  }, [branch, principalCanWrite]);

  if (isMainBranch) {
    return (
      <div className="marrow-view-pane">
        <div className="marrow-view-toolbar">
          <div className="marrow-view-toolbar-group">
            <h2 className="marrow-view-title">Branches</h2>
            <span className="marrow-view-meta">
              main · {branch.snapshot_id} · {branches.length} listed
            </span>
          </div>

          <div className="marrow-view-toolbar-group">
            <Input
              label="New Branch Name"
              hideLabel
              placeholder="New Branch name"
              value={newBranchName}
              mono
              onChange={(event) => setNewBranchName(event.target.value)}
            />
            <Button
              variant="primary"
              disabled={busyAction !== null}
              onClick={() => {
                void handleCreateBranch();
              }}
            >
              {busyAction === "create" ? "Creating..." : "Create Branch"}
            </Button>
            <Button variant="secondary" onClick={onOpenProvenance}>
              Open Provenance / Revert
            </Button>
          </div>
        </div>

        <HairlineTable
          caption={`Branches visible from main (${branch.snapshot_id})`}
          columns={branchSummaryColumns}
          rows={branches}
          getRowKey={(row) => String(row.branch_id)}
          emptyMessage="No open Branches exist. Create a Branch to stage Intended Plane Mutations."
        />
      </div>
    );
  }

  const mutations = entityDiffRows;
  const useCanvasDiffGrid = shouldUseCanvasDataGrid(
    entityDiffRows.length,
    DIFF_GRID_COLUMN_COUNT,
  );
  const conflicts = mergeReport?.conflicts ?? [];
  const traceADeltas = Array.from(
    new Set([
      ...(mergeReport?.trace_a_deltas ?? []),
      ...(diffReport?.trace_a_deltas ?? []),
    ]),
  );
  const touchedKindsCount = new Set(mutations.map((m) => m.kind_id)).size;
  const relationsAdded = diffReport?.relations_added ?? 0;
  const relationsRemoved = diffReport?.relations_removed ?? 0;

  const hasBlockingRequiredCheck = checks.some((chk) => {
    if (!chk.required_for_merge) {
      return false;
    }
    const stale =
      Boolean(chk.stale) ||
      chk.status === "stale" ||
      chk.snapshot_id !== branch.snapshot_id;
    return stale || chk.status !== "pass";
  });

  const mergeReady =
    mergeReport !== null &&
    mergeReport.mergeable &&
    conflicts.length === 0 &&
    !hasBlockingRequiredCheck;

  const tabScopeKey = `branch-${branch.branch_id}`;
  const getTabKey = (pluginId: string, index: number): string =>
    `ext-${pluginId}-${index}`;
  const defaultTabIndex = diffTabMounts.findIndex(
    (mount) => mount.isDefaultSelected,
  );
  const initialTabKey =
    defaultTabIndex >= 0 && diffTabMounts[defaultTabIndex] !== undefined
      ? getTabKey(diffTabMounts[defaultTabIndex].plugin.id, defaultTabIndex)
      : "host";
  const validTabKeys = new Set(
    diffTabMounts.map((mount, index) => getTabKey(mount.plugin.id, index)),
  );
  const activeTabKey =
    diffTabMounts.length === 0
      ? "host"
      : tabSelection !== null &&
          tabSelection.scopeKey === tabScopeKey &&
          (tabSelection.tabKey === "host" ||
            validTabKeys.has(tabSelection.tabKey))
        ? tabSelection.tabKey
        : initialTabKey;

  const activePluginIndex = diffTabMounts.findIndex(
    (mount, index) => getTabKey(mount.plugin.id, index) === activeTabKey,
  );
  const activePluginMount =
    activePluginIndex >= 0 ? (diffTabMounts[activePluginIndex] ?? null) : null;

  const activeTabDomId =
    activePluginIndex >= 0
      ? `${tabIdPrefix}-tab-${activePluginIndex}`
      : `${tabIdPrefix}-tab-host`;
  const tabPanelDomId = `${tabIdPrefix}-tabpanel`;

  const hostDiffBody = (
    <>
      <Surface
        as="section"
        border="bottom"
        padded
        aria-label="Mutation blast radius and Proposal context"
      >
        <div className="marrow-drawer-meta">
          <div className="marrow-meta-pair">
            <span className="marrow-meta-key">Blast Radius</span>
            <span className="marrow-meta-val">
              {mutations.length} Entity Mutations across {touchedKindsCount}{" "}
              Schema Kinds (+{relationsAdded} / -{relationsRemoved} Relations)
            </span>
          </div>
          <div className="marrow-meta-pair">
            <span className="marrow-meta-key">Active Proposal</span>
            <span className="marrow-meta-val">
              {proposal !== null
                ? `${proposal.proposal_id} · ${proposal.status} (${proposal.snapshot_id})`
                : "No Proposal submitted for this Branch."}
            </span>
          </div>
        </div>

        <div className="marrow-filter-bar">
          <Input
            label="Proposal Rationale"
            placeholder="Describe Branch intent for review"
            value={proposalRationale}
            disabled={busyAction !== null}
            onChange={(event) => setProposalRationale(event.target.value)}
          />
        </div>
      </Surface>

      {traceADeltas.length > 0 ? (
        <Surface
          as="section"
          border="bottom"
          padded
          aria-label="Trace A schema deltas"
        >
          <div className="marrow-inline-chips">
            <StatusDot status="drift" label="Trace A Schema Deltas" />
          </div>
          <ul className="marrow-witness-list">
            {traceADeltas.map((delta) => (
              <li key={delta} className="marrow-mono">
                {maskSecretsInText(delta)}
              </li>
            ))}
          </ul>
        </Surface>
      ) : null}

      <HairlineTable
        caption={`Merge conflict check for Branch ${branch.name} (${branch.snapshot_id})`}
        columns={conflictColumns}
        rows={conflicts}
        getRowKey={(row) =>
          `${row.kind}-${row.kind_id ?? ""}-${row.entity_id ?? ""}-${row.field ?? ""}`
        }
        emptyMessage={
          loading
            ? "Validating merge conflicts against main."
            : "No merge conflicts exist against main."
        }
        truncatedMessage={
          mergeReport?.truncated_witnesses
            ? formatTruncatedListMessage(
                conflicts.length,
                conflicts.length + 1,
                "conflict witness cap",
              )
            : undefined
        }
      />

      {useCanvasDiffGrid ? (
        <section
          aria-label={`Changed Entities on Branch ${branch.name}`}
          data-diff-grid-mode="canvas"
        >
          <div className="marrow-section-header">
            <h3 className="marrow-section-title">
              Changed Entities on Branch {branch.name} ({entityDiffRows.length}{" "}
              Mutations)
            </h3>
            <span className="marrow-muted-meta">
              Change {clampedDiffRowIdx + 1} of {entityDiffRows.length}
            </span>
          </div>
          <CanvasDataGrid
            ariaLabel={`Changed Entities on Branch ${branch.name} (${entityDiffRows.length} Mutations)`}
            tokens={resolvedTokenSync}
            columns={canvasMutationColumns}
            rows={entityDiffRows}
            selectedRowIndex={clampedDiffRowIdx}
            getRowKey={(row) =>
              `${row.op}-${row.plane ?? "intended"}-${row.kind_id}-${row.entity_id}`
            }
            onSelectRow={(_row, rowIndex) => {
              setSelectedDiffRowIdx(rowIndex);
            }}
            onActivateRow={(row) => {
              onExtensionNavigate?.({
                route: "entity",
                id: row.entity_id,
                kindId: row.kind_id,
              });
            }}
          />
        </section>
      ) : (
        <HairlineTable
          caption={`Changed Entities on Branch ${branch.name} (${entityDiffRows.length} Mutations)`}
          columns={mutationColumns}
          rows={entityDiffRows}
          getRowKey={(row) =>
            `${row.op}-${row.plane ?? "intended"}-${row.kind_id}-${row.entity_id}`
          }
          emptyMessage={
            loading
              ? "Loading Branch diff against main."
              : `No Entity Mutations exist on ${branch.name} relative to main.`
          }
        />
      )}

      <section
        aria-label={`External Proposal checks for Branch ${branch.name}`}
      >
        <div className="marrow-section-header">
          <h3 className="marrow-section-title">
            External Proposal Checks ({checks.length})
          </h3>
          {proposal !== null ? (
            <Button
              variant="secondary"
              compact
              disabled={refreshingChecks}
              onClick={() => {
                void handleRefreshChecks();
              }}
            >
              {refreshingChecks ? "Refreshing..." : "Refresh Checks"}
            </Button>
          ) : null}
        </div>
        <HairlineTable
          caption={`External Proposal checks for Branch ${branch.name}`}
          columns={externalCheckColumns}
          rows={checks}
          getRowKey={(chk) => chk.check_id}
          emptyMessage="No external checks exist for this Branch. Submit a Proposal to attach CI or reconciler checks."
        />
      </section>
    </>
  );

  return (
    <div
      className="marrow-view-pane"
      data-selected-diff-row={
        entityDiffRows.length > 0 ? String(clampedDiffRowIdx) : undefined
      }
    >
      <div className="marrow-view-toolbar">
        <div className="marrow-view-toolbar-group">
          <h2 className="marrow-view-title">Branch Diff: {branch.name}</h2>
          <span className="marrow-view-meta">
            {branch.snapshot_id} -&gt; main (base seq{" "}
            {diffReport?.base_snapshot_seq ?? branch.base_snapshot_seq})
          </span>
          <StatusDot
            status={
              conflicts.length > 0
                ? "error"
                : mergeReady
                  ? "ok"
                  : "drift"
            }
            label={
              conflicts.length > 0
                ? `${conflicts.length} conflicts`
                : mergeReady
                  ? "In sync · mergeable"
                  : mergeReport?.status ?? branch.status
            }
          />
          {entityDiffRows.length > 0 ? (
            <>
              <span className="marrow-view-meta" aria-live="polite">
                Change {clampedDiffRowIdx + 1} of {entityDiffRows.length}
              </span>
              <Button
                variant="secondary"
                compact
                disabled={clampedDiffRowIdx <= 0}
                onClick={() => {
                  stepDiffRow(-1);
                }}
              >
                Prev Change ([c)
              </Button>
              <Button
                variant="secondary"
                compact
                disabled={clampedDiffRowIdx >= entityDiffRows.length - 1}
                onClick={() => {
                  stepDiffRow(1);
                }}
              >
                Next Change (]c)
              </Button>
            </>
          ) : null}
        </div>

        <div className="marrow-view-toolbar-group">
          <Button
            variant="secondary"
            disabled={busyAction !== null || !isBranchOpen}
            onClick={() => {
              void handleRebase();
            }}
          >
            {busyAction === "rebase" ? "Rebasing..." : "Rebase Branch"}
          </Button>
          <Button
            variant="secondary"
            disabled={busyAction !== null || !isBranchOpen}
            onClick={() => {
              void handleSubmitProposal();
            }}
          >
            {busyAction === "proposal" ? "Submitting..." : "Submit Proposal"}
          </Button>
          {!isAgentPrincipal ? (
            <Button
              variant="primary"
              disabled={
                busyAction !== null ||
                !isBranchOpen ||
                mergeReport?.mergeable === false ||
                conflicts.length > 0 ||
                hasBlockingRequiredCheck
              }
              onClick={() => {
                void handleMergeToMain();
              }}
            >
              {busyAction === "merge" ? "Merging..." : "Merge to main"}
            </Button>
          ) : (
            <StatusDot
              status="muted"
              label="DIRECT_MAIN_WRITE_FORBIDDEN (agent submits Proposal)"
              mono
            />
          )}
          <Button variant="secondary" onClick={onOpenProvenance}>
            Provenance / Revert
          </Button>
          <Button
            variant="danger"
            disabled={busyAction !== null || !isBranchOpen}
            onClick={() => {
              void handleAbortBranch();
            }}
          >
            {busyAction === "abort" ? "Aborting..." : "Abort Branch"}
          </Button>
        </div>
      </div>

      {diffTabMounts.length > 0 ? (
        <>
          <div
            className="marrow-ext-tab-strip"
            role="tablist"
            aria-label="Branch diff views"
            onKeyDown={handleTablistArrowKey}
          >
            <button
              id={`${tabIdPrefix}-tab-host`}
              type="button"
              role="tab"
              tabIndex={activeTabKey === "host" ? 0 : -1}
              className={
                activeTabKey === "host"
                  ? "marrow-ext-tab marrow-ext-tab--active"
                  : "marrow-ext-tab"
              }
              aria-selected={activeTabKey === "host"}
              aria-controls={activeTabKey === "host" ? tabPanelDomId : undefined}
              onClick={() =>
                setTabSelection({ scopeKey: tabScopeKey, tabKey: "host" })
              }
            >
              <span>Branch Diff</span>
            </button>
            {diffTabMounts.map((mount, idx) => {
              const tabKey = getTabKey(mount.plugin.id, idx);
              const isSelected = activeTabKey === tabKey;
              return (
                <button
                  key={tabKey}
                  id={`${tabIdPrefix}-tab-${idx}`}
                  type="button"
                  role="tab"
                  tabIndex={isSelected ? 0 : -1}
                  className={
                    isSelected
                      ? "marrow-ext-tab marrow-ext-tab--active"
                      : "marrow-ext-tab"
                  }
                  aria-selected={isSelected}
                  aria-controls={isSelected ? tabPanelDomId : undefined}
                  onClick={() =>
                    setTabSelection({ scopeKey: tabScopeKey, tabKey })
                  }
                >
                  <span>{mount.slot.label ?? mount.plugin.id}</span>
                  <span className="marrow-kbd-hint">{mount.plugin.id}</span>
                </button>
              );
            })}
          </div>
          <div
            id={tabPanelDomId}
            role="tabpanel"
            aria-labelledby={activeTabDomId}
          >
            {activePluginMount !== null ? (
              <IframeSandboxHost
                plugin={activePluginMount.plugin}
                slot={activePluginMount.slot}
                contextEpoch={contextEpoch ?? 0}
                branch={branchWire}
                principalCanWrite={principalCanWrite ?? false}
                tokenSync={tokenSync}
                onProposeMutation={onProposeMutation}
                onNavigate={onExtensionNavigate}
              />
            ) : (
              hostDiffBody
            )}
          </div>
        </>
      ) : (
        hostDiffBody
      )}
    </div>
  );
}
