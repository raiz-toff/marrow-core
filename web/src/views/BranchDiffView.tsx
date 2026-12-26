import React, { useCallback, useEffect, useMemo, useState } from "react";
import { IconGitPullRequest, IconHistory, IconPlus } from "@tabler/icons-react";
import {
  Button,
  HairlineTable,
  Input,
  PlaneChip,
  SecretPill,
  StatusDot,
  type HairlineColumn,
} from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import { Button as UiButton } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { NsotStatusBadge } from "../components/nsot/NsotBadges";
import {
  cleanBranchName,
  describeNsotKind,
  formatShortId,
  humanizeBranchStatus,
  humanizeFieldLabel,
  isUuidLike,
} from "../lib/nsotCatalog";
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
        key: "name",
        header: "Workspace / Change Request",
        render: (row) => (
          <div className="flex items-center gap-2 font-semibold text-foreground">
            <span>{cleanBranchName(row.name, row.branch_id)}</span>
            {row.branch_id === 0 ? (
              <Badge variant="outline" className="text-[11px] font-normal">
                Default
              </Badge>
            ) : null}
          </div>
        ),
      },
      {
        key: "status",
        header: "Status",
        render: (row) => {
          const meta = humanizeBranchStatus(row.status, row.branch_id);
          return <NsotStatusBadge tone={meta.tone} label={meta.label} />;
        },
      },
      {
        key: "switch",
        header: "Action",
        render: (row) =>
          row.branch_id === branch.branch_id ? (
            <Badge variant="secondary">Active Workspace</Badge>
          ) : (
            <UiButton
              type="button"
              variant="outline"
              size="sm"
              className="h-7 text-xs"
              onClick={(event) => {
                event.stopPropagation();
                onSelectBranch(row.branch_id);
              }}
            >
              {row.branch_id === 0 ? "Switch to Production" : "Open Change"}
            </UiButton>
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
        key: "entity_id",
        header: "Network Object",
        render: (row) => {
          const candidateKeys = [
            "hostname",
            "name",
            "slug",
            "cidr",
            "router_id",
            "rd",
            "u_span",
          ];
          let humanLabel = "";
          for (const key of candidateKeys) {
            const val = row.after?.[key] ?? row.before?.[key];
            if (
              (typeof val === "string" || typeof val === "number") &&
              String(val).trim().length > 0 &&
              !isSecretRefUri(val) &&
              !isUuidLike(String(val))
            ) {
              humanLabel = String(val).trim();
              break;
            }
          }
          if (!humanLabel) {
            humanLabel = isUuidLike(row.entity_id)
              ? formatShortId(row.entity_id)
              : row.entity_id;
          }
          return (
            <span
              className="font-semibold text-foreground"
              data-diff-active={row === activeDiffRow ? "true" : undefined}
            >
              {humanLabel}
            </span>
          );
        },
      },
      {
        key: "kind_id",
        header: "Category",
        render: (row) => {
          const meta = describeNsotKind({
            kind_id: row.kind_id,
            pack_id: "core",
            name: row.kind_id,
          });
          return <Badge variant="secondary">{meta.singular}</Badge>;
        },
      },
      {
        key: "op",
        header: "Change",
        render: (row) => (
          <Badge variant="outline" className="capitalize">
            {row.op}
          </Badge>
        ),
      },
      {
        key: "changes",
        header: "Modified Attributes",
        render: (row) => {
          const fields = collectChangedFields(row);
          if (fields.length === 0) {
            return <span className="capitalize">{row.op}</span>;
          }
          return (
            <div className="space-y-1">
              {fields.map((fieldName) => (
                <div
                  key={fieldName}
                  className="flex flex-wrap items-center gap-2 text-xs"
                >
                  <span className="font-medium text-muted-foreground">
                    {`${humanizeFieldLabel(fieldName)}:`}
                  </span>
                  <span className="marrow-diff-before">
                    {renderDiffValueNode(row.before?.[fieldName])}
                  </span>
                  <span
                    className="text-muted-foreground"
                    aria-hidden="true"
                  >
                    {"->"}
                  </span>
                  <span className="marrow-diff-after font-semibold">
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
    const activeRows = branches.filter(
      (b) =>
        b.branch_id === 0 ||
        b.status === "open" ||
        b.status === "pending_human_approval" ||
        b.status === "conflict_requires_rebase",
    );
    return (
      <section className="space-y-5" aria-label="Change Requests">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="space-y-1">
            <div className="flex items-center gap-2.5">
              <span className="flex size-8 items-center justify-center rounded-lg border border-border bg-card text-foreground shadow-2xs">
                <IconGitPullRequest
                  stroke={1.6}
                  className="size-4"
                  aria-hidden="true"
                />
              </span>
              <h1 className="text-xl font-semibold tracking-tight text-foreground">
                Change Requests
              </h1>
              <Badge variant="secondary" className="font-mono text-xs">
                {activeRows.length}
              </Badge>
            </div>
            <p className="text-sm text-muted-foreground">
              Stage network modifications in an isolated draft before applying
              them to Production.
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Input
              label="New Draft Name"
              hideLabel
              placeholder="New change request name…"
              value={newBranchName}
              onChange={(event) => setNewBranchName(event.target.value)}
              className="h-8 w-56 text-xs"
            />
            <UiButton
              type="button"
              size="sm"
              className="gap-1.5"
              disabled={busyAction !== null}
              onClick={() => {
                void handleCreateBranch();
              }}
            >
              <IconPlus stroke={1.8} className="size-3.5" aria-hidden="true" />
              <span>
                {busyAction === "create" ? "Creating…" : "Create Draft"}
              </span>
            </UiButton>
            <UiButton
              type="button"
              variant="outline"
              size="sm"
              className="gap-1.5"
              onClick={onOpenProvenance}
            >
              <IconHistory
                stroke={1.6}
                className="size-3.5"
                aria-hidden="true"
              />
              <span>Change History</span>
            </UiButton>
          </div>
        </div>

        <div className="overflow-hidden rounded-xl border border-border bg-card shadow-2xs">
          <HairlineTable
            caption="Active network workspaces and change requests"
            columns={branchSummaryColumns}
            rows={activeRows}
            getRowKey={(row) => String(row.branch_id)}
            emptyMessage="No open change requests exist."
          />
        </div>
      </section>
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

  const branchStatusMeta = humanizeBranchStatus(
    branch.status,
    branch.branch_id,
  );

  const hostDiffBody = (
    <div className="space-y-6">
      {/* KPI Summary Strip */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
        <Card className="p-4 shadow-2xs">
          <p className="text-xs font-medium text-muted-foreground">
            Modified Objects
          </p>
          <p className="mt-1 text-2xl font-semibold tracking-tight">
            {mutations.length}
          </p>
          <p className="mt-0.5 text-xs text-muted-foreground">
            {touchedKindsCount > 0
              ? `Across ${touchedKindsCount} network ${touchedKindsCount === 1 ? "category" : "categories"}`
              : "No staged edits"}
          </p>
        </Card>

        <Card className="p-4 shadow-2xs">
          <p className="text-xs font-medium text-muted-foreground">
            Conflict Check
          </p>
          <p className="mt-1 text-2xl font-semibold tracking-tight">
            {conflicts.length === 0
              ? "Clean"
              : `${conflicts.length} ${conflicts.length === 1 ? "Conflict" : "Conflicts"}`}
          </p>
          <p className="mt-0.5 text-xs text-muted-foreground">
            {conflicts.length === 0
              ? "No conflicting changes on Production"
              : "Sync or edit conflicting attributes"}
          </p>
        </Card>

        <Card className="p-4 shadow-2xs">
          <p className="text-xs font-medium text-muted-foreground">
            Validation &amp; Review
          </p>
          <p className="mt-1 text-2xl font-semibold tracking-tight">
            {checks.length === 0
              ? proposal !== null
                ? "Submitted"
                : "Draft"
              : `${checks.filter((c) => c.status === "pass" && !c.stale).length}/${checks.length} Passed`}
          </p>
          <p className="mt-0.5 text-xs text-muted-foreground">
            {proposal !== null
              ? `Status: ${proposal.status}`
              : "Add a summary below to submit for review"}
          </p>
        </Card>
      </div>

      {/* Full-Width Change Description Card (NEVER clipped at 180px!) */}
      <Card
        className="shadow-2xs"
        aria-label="Mutation blast radius and Proposal context"
      >
        <CardHeader className="pb-3">
          <CardTitle className="text-sm font-semibold">
            Change Summary
          </CardTitle>
          <CardDescription className="text-xs">
            Describe why these network configuration updates are being staged.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <div className="w-full">
            <Input
              label="Change Rationale"
              hideLabel
              placeholder="e.g. Align leaf BGP ASN and uplink MTU with NYC-DC1 spine standard…"
              value={proposalRationale}
              disabled={busyAction !== null}
              onChange={(event) => setProposalRationale(event.target.value)}
              className="w-full"
            />
          </div>
        </CardContent>
      </Card>

      {traceADeltas.length > 0 ? (
        <Card className="p-4 shadow-2xs" aria-label="Trace A schema deltas">
          <div className="mb-2 flex items-center gap-2">
            <StatusDot status="drift" label="Schema Model Updates" />
          </div>
          <ul className="space-y-1 text-xs">
            {traceADeltas.map((delta) => (
              <li key={delta} className="marrow-mono">
                {maskSecretsInText(delta)}
              </li>
            ))}
          </ul>
        </Card>
      ) : null}

      {/* Conflicts Table — ONLY rendered when conflicts actually exist! */}
      {conflicts.length > 0 ? (
        <Card className="overflow-hidden shadow-2xs">
          <CardHeader className="border-b border-border pb-3">
            <CardTitle className="text-sm font-semibold text-destructive">
              {`Conflicts Against Production (${conflicts.length})`}
            </CardTitle>
          </CardHeader>
          <HairlineTable
            caption={`Conflicts on ${branch.name}`}
            columns={conflictColumns}
            rows={conflicts}
            getRowKey={(row) =>
              `${row.kind}-${row.kind_id ?? ""}-${row.entity_id ?? ""}-${row.field ?? ""}`
            }
            emptyMessage="No conflicts."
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
        </Card>
      ) : null}

      {/* Primary Staged Network Changes Card */}
      <Card className="overflow-hidden shadow-2xs">
        <CardHeader className="flex flex-row items-center justify-between gap-3 space-y-0 border-b border-border pb-3">
          <div>
            <CardTitle className="text-sm font-semibold">
              {`Staged Network Changes (${entityDiffRows.length})`}
            </CardTitle>
            <CardDescription className="text-xs">
              Configuration differences relative to Production
            </CardDescription>
          </div>
          {entityDiffRows.length > 1 ? (
            <div className="flex items-center gap-1.5">
              <span
                className="text-xs text-muted-foreground"
                aria-live="polite"
              >
                {`${clampedDiffRowIdx + 1} / ${entityDiffRows.length}`}
              </span>
              <UiButton
                type="button"
                variant="outline"
                size="sm"
                className="h-7 px-2 text-xs"
                disabled={clampedDiffRowIdx <= 0}
                onClick={() => stepDiffRow(-1)}
              >
                Prev
              </UiButton>
              <UiButton
                type="button"
                variant="outline"
                size="sm"
                className="h-7 px-2 text-xs"
                disabled={clampedDiffRowIdx >= entityDiffRows.length - 1}
                onClick={() => stepDiffRow(1)}
              >
                Next
              </UiButton>
            </div>
          ) : null}
        </CardHeader>

        {useCanvasDiffGrid ? (
          <div
            aria-label={`Changed Entities on Branch ${branch.name}`}
            data-diff-grid-mode="canvas"
          >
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
          </div>
        ) : (
          <HairlineTable
            caption={`Staged network changes on ${branch.name}`}
            columns={mutationColumns}
            rows={entityDiffRows}
            getRowKey={(row) =>
              `${row.op}-${row.plane ?? "intended"}-${row.kind_id}-${row.entity_id}`
            }
            emptyMessage={
              loading
                ? "Comparing draft against Production…"
                : "No network changes staged in this draft yet."
            }
          />
        )}
      </Card>

      {/* External Validation Checks — ONLY rendered as a table when checks or an active proposal exist! */}
      {checks.length > 0 || proposal !== null ? (
        <Card
          className="overflow-hidden shadow-2xs"
          aria-label={`External Proposal checks for Branch ${branch.name}`}
        >
          <CardHeader className="flex flex-row items-center justify-between gap-3 space-y-0 border-b border-border pb-3">
            <CardTitle className="text-sm font-semibold">
              {`Automated Validation Checks (${checks.length})`}
            </CardTitle>
            {proposal !== null ? (
              <UiButton
                type="button"
                variant="outline"
                size="sm"
                className="h-7 text-xs"
                disabled={refreshingChecks}
                onClick={() => {
                  void handleRefreshChecks();
                }}
              >
                {refreshingChecks ? "Refreshing…" : "Refresh Checks"}
              </UiButton>
            ) : null}
          </CardHeader>
          <HairlineTable
            caption={`Validation checks for ${branch.name}`}
            columns={externalCheckColumns}
            rows={checks}
            getRowKey={(chk) => chk.check_id}
            emptyMessage="Waiting for external validation pipelines to report results."
          />
        </Card>
      ) : null}
    </div>
  );

  return (
    <section
      className="space-y-6"
      data-selected-diff-row={
        entityDiffRows.length > 0 ? String(clampedDiffRowIdx) : undefined
      }
    >
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <span className="flex size-8 items-center justify-center rounded-lg border border-border bg-card text-foreground shadow-2xs">
              <IconGitPullRequest
                stroke={1.6}
                className="size-4"
                aria-hidden="true"
              />
            </span>
            <h1 className="text-xl font-semibold tracking-tight text-foreground">
              {cleanBranchName(branch.name, branch.branch_id)}
            </h1>
            <NsotStatusBadge
              tone={
                conflicts.length > 0
                  ? "error"
                  : mergeReady
                    ? "ok"
                    : branchStatusMeta.tone
              }
              label={
                conflicts.length > 0
                  ? `${conflicts.length} Conflicts`
                  : mergeReady
                    ? "Ready to Apply"
                    : branchStatusMeta.label
              }
            />
          </div>
          <p className="text-sm text-muted-foreground">
            Review staged network configuration updates before applying them to
            Production.
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <UiButton
            type="button"
            variant="outline"
            size="sm"
            disabled={busyAction !== null || !isBranchOpen}
            onClick={() => {
              void handleRebase();
            }}
          >
            {busyAction === "rebase" ? "Syncing…" : "Sync with Production"}
          </UiButton>
          <UiButton
            type="button"
            variant="outline"
            size="sm"
            disabled={busyAction !== null || !isBranchOpen}
            onClick={() => {
              void handleSubmitProposal();
            }}
          >
            {busyAction === "proposal" ? "Submitting…" : "Submit for Review"}
          </UiButton>
          <UiButton
            type="button"
            variant="outline"
            size="sm"
            onClick={onOpenProvenance}
          >
            History
          </UiButton>
          <UiButton
            type="button"
            variant="destructive"
            size="sm"
            disabled={busyAction !== null || !isBranchOpen}
            onClick={() => {
              void handleAbortBranch();
            }}
          >
            {busyAction === "abort" ? "Discarding…" : "Discard"}
          </UiButton>
          {!isAgentPrincipal ? (
            <UiButton
              type="button"
              size="sm"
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
              {busyAction === "merge" ? "Applying…" : "Apply to Production"}
            </UiButton>
          ) : (
            <StatusDot
              status="muted"
              label="DIRECT_MAIN_WRITE_FORBIDDEN (agent submits Proposal)"
              mono
            />
          )}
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
    </section>
  );
}
