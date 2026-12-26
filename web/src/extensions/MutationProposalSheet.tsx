import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  Button,
  Drawer,
  HairlineTable,
  OwnerLock,
  PlaneChip,
  SecretPill,
  StatusDot,
  type HairlineColumn,
} from "@marrow/ui-primitives";
import { commitMutations } from "../api/client";
import { MarrowApiError, formatApiError } from "../api/errors";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
} from "../api/secretMask";
import type { CommitMutationResponse } from "../api/types";
import "../styles/extensions.css";
import type { PendingMutationProposal, ProposedFieldDiff } from "./rpcBridge";

const CONTEXT_CHANGED_MESSAGE =
  "CONTEXT_CHANGED: The Active Branch Context changed. Check the target Branch and retry.";

const DIRECT_MAIN_WRITE_MESSAGE =
  "DIRECT_MAIN_WRITE_FORBIDDEN: Branch main rejects direct writes. Open a Branch and merge.";

export interface ProposalBranchSnapshotLike {
  branch_id: number;
  snapshot_id: string;
  name?: string;
  branch_name?: string;
}

export interface MutationProposalSheetProps {
  open?: boolean;
  proposal: PendingMutationProposal | null;
  currentBranch: ProposalBranchSnapshotLike;
  currentContextEpoch: number;
  onClose: () => void;
  onCommitted?: (receipt: CommitMutationResponse) => void;
  commitMutationsImpl?: typeof commitMutations;
}

function formatDiffScalarText(value: unknown): string {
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

function renderDiffValue(
  value: unknown,
  isAfter: boolean,
  forceSecretPill: boolean,
): React.ReactNode {
  if (
    isSecretRefUri(value) ||
    (forceSecretPill && typeof value === "string" && value.length > 0)
  ) {
    const safeUri = isSecretRefUri(value)
      ? maskSecretUri(value)
      : String(value);
    return <SecretPill value={safeUri} />;
  }
  const className = isAfter ? "marrow-diff-after" : "marrow-diff-before";
  return <span className={className}>{formatDiffScalarText(value)}</span>;
}

export function MutationProposalSheet({
  open,
  proposal,
  currentBranch,
  currentContextEpoch,
  onClose,
  onCommitted,
  commitMutationsImpl,
}: MutationProposalSheetProps): React.JSX.Element | null {
  const isOpen = (open ?? true) && proposal !== null;
  const commitFn = commitMutationsImpl ?? commitMutations;

  const [submitting, setSubmitting] = useState<boolean>(false);
  const [submitError, setSubmitError] = useState<{
    code: string;
    message: string;
  } | null>(null);
  const settledProposalIdRef = useRef<string | null>(null);

  const liveContextRef = useRef<{
    epoch: number;
    branchId: number;
    snapshotId: string;
  }>({
    epoch: currentContextEpoch,
    branchId: currentBranch.branch_id,
    snapshotId: currentBranch.snapshot_id,
  });
  liveContextRef.current = {
    epoch: currentContextEpoch,
    branchId: currentBranch.branch_id,
    snapshotId: currentBranch.snapshot_id,
  };

  useEffect(() => {
    setSubmitting(false);
    setSubmitError(null);
  }, [proposal?.proposalId]);

  const columns = useMemo<
    ReadonlyArray<HairlineColumn<ProposedFieldDiff & { resolvedKey: string }>>
  >(
    () => [
      {
        key: "field",
        header: "Operation, Entity & Field",
        render: (row) => {
          const name = row.fieldName ?? row.field ?? "(field)";
          return (
            <div className="marrow-kv-key-stack">
              <span className="marrow-mono">
                {`${row.op.toUpperCase()} · ${row.kindId} · ${row.entityId} · ${name}`}
              </span>
              {row.ownerPrincipalId ? (
                <OwnerLock principalId={row.ownerPrincipalId} />
              ) : null}
            </div>
          );
        },
      },
      {
        key: "before",
        header: "Current Intended",
        render: (row) => renderDiffValue(row.beforeValue, false, row.isSecretRef),
      },
      {
        key: "after",
        header: "Proposed Intended",
        render: (row) => renderDiffValue(row.afterValue, true, row.isSecretRef),
      },
    ],
    [],
  );

  if (!isOpen || proposal === null) {
    return null;
  }

  const rawRows: ReadonlyArray<ProposedFieldDiff> = Array.isArray(
    proposal.fieldDiffs,
  )
    ? proposal.fieldDiffs
    : Array.isArray(proposal.diffs)
      ? proposal.diffs
      : [];

  const diffRows: ReadonlyArray<ProposedFieldDiff & { resolvedKey: string }> =
    rawRows.map((row, idx) => ({
      ...row,
      resolvedKey:
        row.key ??
        `${idx}:${row.kindId}:${row.entityId}:${row.fieldName ?? row.field ?? "field"}`,
    }));

  const isContextChangedOnRender =
    currentContextEpoch !== proposal.expectedContextEpoch ||
    currentBranch.branch_id !== proposal.expectedBranchId ||
    currentBranch.snapshot_id !== proposal.expectedSnapshotId;

  const isMainBranchTarget =
    proposal.expectedBranchId === 0 || currentBranch.branch_id === 0;

  const handleReject = (): void => {
    if (settledProposalIdRef.current !== proposal.proposalId) {
      settledProposalIdRef.current = proposal.proposalId;
      const rejectFn = proposal.rejectProposal ?? proposal.rejectConfirm;
      rejectFn?.({
        code: isContextChangedOnRender ? "CONTEXT_CHANGED" : "OPERATOR_REJECTED",
        message: isContextChangedOnRender
          ? CONTEXT_CHANGED_MESSAGE
          : "OPERATOR_REJECTED: The operator rejected the proposed Mutation.",
      });
    }
    onClose();
  };

  const handleConfirm = async (): Promise<void> => {
    if (submitting) {
      return;
    }

    const latest = liveContextRef.current;
    const movedAtClick =
      currentContextEpoch !== proposal.expectedContextEpoch ||
      currentBranch.branch_id !== proposal.expectedBranchId ||
      currentBranch.snapshot_id !== proposal.expectedSnapshotId ||
      latest.epoch !== proposal.expectedContextEpoch ||
      latest.branchId !== proposal.expectedBranchId ||
      latest.snapshotId !== proposal.expectedSnapshotId;

    if (movedAtClick) {
      setSubmitError({
        code: "CONTEXT_CHANGED",
        message: CONTEXT_CHANGED_MESSAGE,
      });
      return;
    }

    if (proposal.expectedBranchId === 0 || latest.branchId === 0) {
      setSubmitError({
        code: "DIRECT_MAIN_WRITE_FORBIDDEN",
        message: DIRECT_MAIN_WRITE_MESSAGE,
      });
      return;
    }

    setSubmitting(true);
    setSubmitError(null);

    try {
      const receipt = await commitFn(proposal.expectedBranchId, {
        entities: proposal.ops,
        rationale: proposal.rationale,
      });
      settledProposalIdRef.current = proposal.proposalId;
      proposal.resolveConfirm(receipt);
      onCommitted?.(receipt);
      onClose();
    } catch (err) {
      if (err instanceof MarrowApiError) {
        setSubmitError({
          code: err.code,
          message: err.userMessage,
        });
      } else {
        setSubmitError({
          code: "COMMIT_FAILED",
          message: formatApiError({
            code: "COMMIT_FAILED",
            message: "The kernel rejected the proposed Mutation batch",
            fix_hint: "Inspect field constraints and retry",
          }),
        });
      }
    } finally {
      setSubmitting(false);
    }
  };

  const activeError = isContextChangedOnRender
    ? { code: "CONTEXT_CHANGED", message: CONTEXT_CHANGED_MESSAGE }
    : isMainBranchTarget
      ? {
          code: "DIRECT_MAIN_WRITE_FORBIDDEN",
          message: DIRECT_MAIN_WRITE_MESSAGE,
        }
      : submitError;

  const confirmDisabled =
    submitting ||
    isContextChangedOnRender ||
    isMainBranchTarget ||
    submitError?.code === "CONTEXT_CHANGED";

  return (
    <Drawer
      open
      title="Confirm UI Extension Mutation"
      subtitle={`${proposal.expectedBranchName} · ${proposal.expectedSnapshotId}`}
      onClose={handleReject}
    >
      <div className="marrow-ext-proposal-sheet">
        <div className="marrow-ext-proposal-attribution">
          <span className="marrow-mono">
            {`Requested by ${proposal.extensionId}@${proposal.extensionVersion}`}
          </span>
          <PlaneChip plane="intended" />
        </div>

        <div className="grid grid-cols-2 gap-3 rounded-xl border border-border bg-muted/20 p-3.5 text-xs">
          <div>
            <p className="text-muted-foreground">Target Branch</p>
            <p className="font-medium text-foreground">
              {`${proposal.expectedBranchName} (#${proposal.expectedBranchId})`}
            </p>
          </div>
          <div>
            <p className="text-muted-foreground">Pinned Snapshot ID</p>
            <p className="marrow-mono font-mono text-foreground">
              {proposal.expectedSnapshotId}
            </p>
          </div>
          <div>
            <p className="text-muted-foreground">Context Epoch</p>
            <p className="marrow-mono font-mono text-foreground">
              {String(proposal.expectedContextEpoch)}
            </p>
          </div>
          <div>
            <p className="text-muted-foreground">Idempotency Key</p>
            <p className="marrow-mono truncate font-mono text-foreground">
              {proposal.idempotencyKey}
            </p>
          </div>
        </div>

        {proposal.rationale ? (
          <p className="marrow-status-banner-text">{proposal.rationale}</p>
        ) : null}

        {activeError !== null ? (
          <div className="marrow-ext-proposal-error" role="alert">
            <StatusDot status="error" label={activeError.code} mono />
            <span>{activeError.message}</span>
          </div>
        ) : null}

        <HairlineTable
          caption={`Proposed Intended Plane changes (${diffRows.length} fields)`}
          columns={columns}
          rows={diffRows}
          getRowKey={(row) => row.resolvedKey}
          emptyMessage="No Intended Plane field changes exist in this proposal. Reject this proposal."
        />

        <div className="marrow-ext-proposal-actions">
          <Button
            variant="secondary"
            disabled={submitting}
            onClick={handleReject}
          >
            Reject Proposal
          </Button>
          <Button
            variant="primary"
            disabled={confirmDisabled}
            onClick={() => {
              void handleConfirm();
            }}
          >
            {submitting ? "Staging Mutation..." : "Confirm & Stage Mutation"}
          </Button>
        </div>
      </div>
    </Drawer>
  );
}
