import React, { useEffect, useId, useMemo, useState } from "react";
import {
  Button,
  Drawer,
  HairlineTable,
  Input,
  SecretPill,
  StatusDot,
  type HairlineColumn,
} from "@marrow/ui-primitives";
import { Card } from "@/components/ui/card";
import { listBranchProvenance, revertProvenance } from "../api/client";
import { MarrowApiError, extractWitnessConflicts } from "../api/errors";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
} from "../api/secretMask";
import type {
  BranchRecord,
  PrincipalSummary,
  ProvenanceRecord,
} from "../api/types";
import { cleanBranchName } from "../lib/nsotCatalog";

export interface ProvenanceRevertDrawerProps {
  open: boolean;
  branch: BranchRecord;
  principal?: PrincipalSummary;
  onClose: () => void;
  onReverted: (stagingBranchId: number) => void;
}

interface RevertConflictWitnessRow {
  key: string;
  kind: string;
  target: string;
  field: string;
  sourceValue: unknown;
  targetValue: unknown;
  detail: string;
}

function extractRevertConflictRows(
  witness: Record<string, unknown> | undefined,
): RevertConflictWitnessRow[] {
  const parsed = extractWitnessConflicts(witness);
  if (!parsed) {
    return [];
  }
  return parsed.map((item, idx) => {
    const kind = item.kind || "conflict";
    const target =
      [item.kind_id, item.entity_id].filter(Boolean).join(" · ") || "—";
    const field = item.field ?? "—";
    const detail =
      [item.message, item.fix_hint].filter(Boolean).join(" ") || "—";
    return {
      key: `${kind}-${target}-${field}-${idx}`,
      kind,
      target,
      field,
      sourceValue: item.source_value,
      targetValue: item.target_value,
      detail,
    };
  });
}

function renderWitnessValue(value: unknown): React.ReactNode {
  if (isSecretRefUri(value)) {
    return <SecretPill value={maskSecretUri(value)} />;
  }
  if (value === null || value === undefined) {
    return "—";
  }
  if (typeof value === "string") {
    return (
      <span className="marrow-mono font-mono text-xs">
        {maskSecretsInText(value)}
      </span>
    );
  }
  if (typeof value === "number" || typeof value === "boolean") {
    return (
      <span className="marrow-mono font-mono text-xs">{String(value)}</span>
    );
  }
  try {
    return (
      <span className="marrow-mono font-mono text-xs">
        {maskSecretsInText(JSON.stringify(value))}
      </span>
    );
  } catch {
    return (
      <span className="marrow-mono font-mono text-xs">
        {maskSecretsInText(String(value))}
      </span>
    );
  }
}

export function ProvenanceRevertDrawer({
  open,
  branch,
  principal,
  onClose,
  onReverted,
}: ProvenanceRevertDrawerProps): React.JSX.Element | null {
  const forceCheckboxId = useId();
  const [records, setRecords] = useState<ReadonlyArray<ProvenanceRecord>>([]);
  const [loading, setLoading] = useState<boolean>(false);
  const [rationale, setRationale] = useState<string>("");
  const [revertingId, setRevertingId] = useState<string | null>(null);
  const [conflictProvId, setConflictProvId] = useState<string | null>(null);
  const [conflictRows, setConflictRows] = useState<
    ReadonlyArray<RevertConflictWitnessRow>
  >([]);
  const [truncatedWitnesses, setTruncatedWitnesses] = useState<boolean>(false);
  const [forceChecked, setForceChecked] = useState<boolean>(false);
  const [errorBanner, setErrorBanner] = useState<{
    code: string;
    message: string;
  } | null>(null);

  const canForceRevert =
    principal?.can_revert_force === true &&
    principal.principal_type === "human";

  useEffect(() => {
    if (!open) {
      return;
    }
    let cancelled = false;
    setLoading(true);
    setRationale("");
    setRevertingId(null);
    setConflictProvId(null);
    setConflictRows([]);
    setTruncatedWitnesses(false);
    setForceChecked(false);
    setErrorBanner(null);

    async function fetchProvenance(): Promise<void> {
      try {
        const list = await listBranchProvenance(branch.branch_id, 25);
        if (!cancelled) {
          setRecords(list);
        }
      } catch (err) {
        if (!cancelled) {
          if (err instanceof MarrowApiError) {
            setErrorBanner({ code: err.code, message: err.userMessage });
          } else {
            setErrorBanner({
              code: "PROVENANCE_LOAD_FAILED",
              message:
                "PROVENANCE_LOAD_FAILED: The host shell could not load Provenance records. Retry the query.",
            });
          }
        }
      } finally {
        if (!cancelled) {
          setLoading(false);
        }
      }
    }

    void fetchProvenance();
    return () => {
      cancelled = true;
    };
  }, [open, branch.branch_id, branch.snapshot_id]);

  const handleStageRevert = async (
    provenanceId: string,
    force: boolean,
  ): Promise<void> => {
    if (revertingId !== null) {
      return;
    }
    setRevertingId(provenanceId);
    setErrorBanner(null);
    if (!force) {
      setConflictProvId(null);
      setConflictRows([]);
      setTruncatedWitnesses(false);
      setForceChecked(false);
    }

    try {
      const stagingBranchId =
        branch.branch_id > 0 && branch.status === "open" ? branch.branch_id : 0;
      const cleanRationale = rationale.trim();
      const response = await revertProvenance(provenanceId, {
        staging_branch_id: stagingBranchId,
        force,
        rationale: cleanRationale.length > 0 ? cleanRationale : undefined,
      });
      onReverted(response.staging_branch_id);
    } catch (err) {
      if (err instanceof MarrowApiError) {
        setErrorBanner({ code: err.code, message: err.userMessage });
        if (err.code === "REVERT_CONFLICT" || err.status === 409) {
          setConflictProvId(provenanceId);
          setConflictRows(extractRevertConflictRows(err.payload.witness));
          setTruncatedWitnesses(
            Boolean(err.payload.witness?.truncated_witnesses),
          );
        }
      } else {
        setErrorBanner({
          code: "REVERT_FAILED",
          message:
            "REVERT_FAILED: The host shell could not stage this revert. Check the Provenance ID and retry.",
        });
      }
    } finally {
      setRevertingId(null);
    }
  };

  const provenanceColumns = useMemo<
    ReadonlyArray<HairlineColumn<ProvenanceRecord>>
  >(
    () => [
      {
        key: "provenance_id",
        header: "Audit ID",
        mono: true,
        render: (row) => row.provenance_id,
      },
      {
        key: "snapshot_id",
        header: "Revision",
        mono: true,
        render: (row) => row.snapshot_id,
      },
      {
        key: "principal_id",
        header: "Operator",
        mono: true,
        render: (row) => `${row.principal_id} (${row.principal_type})`,
      },
      {
        key: "operation",
        header: "Operation",
        mono: true,
        render: (row) => row.operation,
      },
      {
        key: "committed_at",
        header: "Timestamp",
        mono: true,
        render: (row) => row.committed_at,
      },
      {
        key: "action",
        header: "Action",
        render: (row) => (
          <Button
            variant="secondary"
            compact
            disabled={revertingId !== null}
            aria-label={`Stage Revert for ${row.provenance_id}`}
            onClick={() => {
              void handleStageRevert(row.provenance_id, false);
            }}
          >
            {revertingId === row.provenance_id ? "Staging..." : "Stage Revert"}
          </Button>
        ),
      },
    ],
    [revertingId, branch.branch_id, branch.status, rationale],
  );

  const conflictColumns = useMemo<
    ReadonlyArray<HairlineColumn<RevertConflictWitnessRow>>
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
        header: "Object",
        mono: true,
        render: (row) => row.target,
      },
      {
        key: "field",
        header: "Field",
        mono: true,
        render: (row) => row.field,
      },
      {
        key: "values",
        header: "Revert vs Current",
        render: (row) => (
          <span className="inline-flex flex-wrap items-center gap-1.5">
            <span className="rounded bg-destructive/10 px-1.5 py-0.5 text-destructive line-through">
              {renderWitnessValue(row.sourceValue)}
            </span>
            <span>→</span>
            <span className="rounded bg-emerald-500/10 px-1.5 py-0.5 text-emerald-700 dark:text-emerald-400">
              {renderWitnessValue(row.targetValue)}
            </span>
          </span>
        ),
      },
      {
        key: "detail",
        header: "Details",
        render: (row) => row.detail,
      },
    ],
    [],
  );

  return (
    <Drawer
      open={open}
      title="Audit History & Rollback"
      subtitle={cleanBranchName(branch.name, branch.branch_id)}
      onClose={onClose}
    >
      <div className="space-y-5">
        <p className="text-sm text-muted-foreground">
          Stage a compensating rollback onto an open Change Request. Production
          never accepts direct rollback writes.
        </p>

        <Input
          label="Rollback Rationale"
          placeholder="Record reason for staging rollback"
          value={rationale}
          disabled={revertingId !== null}
          onChange={(event) => setRationale(event.target.value)}
        />

        {errorBanner !== null ? (
          <div
            className="marrow-witness-box space-y-4 rounded-xl border border-destructive/30 bg-destructive/5 p-4"
            role="alert"
          >
            <StatusDot status="error" label={errorBanner.code} mono />
            <p className="text-sm text-foreground">{errorBanner.message}</p>

            {conflictProvId !== null ? (
              <div className="space-y-4">
                <Card className="overflow-hidden py-0">
                  <HairlineTable
                    caption={`Revert conflict witnesses for ${conflictProvId}`}
                    columns={conflictColumns}
                    rows={conflictRows}
                    getRowKey={(row) => row.key}
                    emptyMessage="The kernel reported REVERT_CONFLICT without field rows. Rebase or inspect later commits."
                    truncatedMessage={
                      truncatedWitnesses
                        ? "Showing 5 of >=6 items (witness cap 5). Resolve listed conflicts and retry."
                        : undefined
                    }
                  />
                </Card>

                {canForceRevert ? (
                  <div className="space-y-3">
                    <label
                      htmlFor={forceCheckboxId}
                      className="inline-flex cursor-pointer items-center gap-2 text-xs font-medium text-foreground"
                    >
                      <input
                        id={forceCheckboxId}
                        type="checkbox"
                        className="size-4 rounded border-input accent-primary"
                        checked={forceChecked}
                        disabled={revertingId !== null}
                        onChange={(event) =>
                          setForceChecked(event.target.checked)
                        }
                      />
                      <span>
                        Force Revert (break-glass overwrite of later conflicting
                        commits)
                      </span>
                    </label>
                    <div className="flex justify-end">
                      <Button
                        variant="danger"
                        disabled={!forceChecked || revertingId !== null}
                        onClick={() => {
                          void handleStageRevert(conflictProvId, true);
                        }}
                      >
                        Force Stage Revert
                      </Button>
                    </div>
                  </div>
                ) : null}
              </div>
            ) : null}
          </div>
        ) : null}

        <Card className="overflow-hidden py-0">
          <HairlineTable
            caption={`Recent Provenance records on ${branch.name} (limit 25)`}
            columns={provenanceColumns}
            rows={records}
            getRowKey={(row) => row.provenance_id}
            emptyMessage={
              loading
                ? "Loading audit history..."
                : `No audit records exist on ${cleanBranchName(branch.name, branch.branch_id)}.`
            }
          />
        </Card>
      </div>
    </Drawer>
  );
}
