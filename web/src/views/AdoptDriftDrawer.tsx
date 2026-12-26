import React, { useEffect, useId, useMemo, useState } from "react";
import {
  Button,
  Drawer,
  HairlineTable,
  Input,
  OwnerLock,
  PlaneChip,
  SecretPill,
  StatusDot,
  type HairlineColumn,
} from "@marrow/ui-primitives";
import { Card } from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { adoptDrift, createBranch } from "../api/client";
import {
  MarrowApiError,
  extractCycleWitnessPath,
  extractFreeGapsHint,
} from "../api/errors";
import {
  isSecretRefUri,
  maskSecretUri,
  maskSecretsInText,
} from "../api/secretMask";
import type {
  ApiErrorPayload,
  BranchRecord,
  DriftRecord,
  RejectedFieldOwnership,
} from "../api/types";
import { cleanBranchName } from "../lib/nsotCatalog";

export interface AdoptDriftDrawerProps {
  open: boolean;
  activeBranch: BranchRecord;
  branches: ReadonlyArray<BranchRecord>;
  records: ReadonlyArray<DriftRecord>;
  onClose: () => void;
  onAdopted: (targetBranchId: number) => void;
}

const SELECT_CLASS =
  "flex h-9 w-full rounded-lg border border-input bg-background px-3 py-1 text-sm text-foreground shadow-2xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50";

function formatDriftValueText(value: unknown): string {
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

function renderDriftPlaneValue(value: unknown): React.ReactNode {
  if (isSecretRefUri(value)) {
    return <SecretPill value={maskSecretUri(value)} />;
  }
  return (
    <span className="marrow-mono font-mono text-xs">
      {formatDriftValueText(value)}
    </span>
  );
}

function readWitnessScalar(
  witness: Record<string, unknown> | undefined,
  key: string,
): string | undefined {
  const val = witness?.[key];
  if (typeof val === "string" && val.trim().length > 0) {
    return maskSecretsInText(val.trim());
  }
  if (typeof val === "number" && Number.isFinite(val)) {
    return String(val);
  }
  return undefined;
}

interface AdoptErrorState {
  code: string;
  message: string;
  payload: ApiErrorPayload | null;
}

export function AdoptDriftDrawer({
  open,
  activeBranch,
  branches,
  records,
  onClose,
  onAdopted,
}: AdoptDriftDrawerProps): React.JSX.Element | null {
  const selectId = useId();
  const openBranches = useMemo(
    () =>
      branches.filter((item) => item.branch_id > 0 && item.status === "open"),
    [branches],
  );

  const defaultTargetChoice = useMemo(() => {
    if (activeBranch.branch_id > 0 && activeBranch.status === "open") {
      return String(activeBranch.branch_id);
    }
    return "new";
  }, [activeBranch.branch_id, activeBranch.status]);

  const [targetChoice, setTargetChoice] = useState<string>(defaultTargetChoice);
  const [newBranchName, setNewBranchName] = useState<string>("");
  const [createdBranchId, setCreatedBranchId] = useState<number | null>(null);
  const [submitting, setSubmitting] = useState<boolean>(false);
  const [errorState, setErrorState] = useState<AdoptErrorState | null>(null);

  useEffect(() => {
    if (!open) {
      return;
    }
    setTargetChoice(defaultTargetChoice);
    const snapSlug = activeBranch.snapshot_id.replace(/[^a-zA-Z0-9_-]/g, "-");
    setNewBranchName(`adopt-drift-${snapSlug}`);
    setCreatedBranchId(null);
    setSubmitting(false);
    setErrorState(null);
  }, [open, defaultTargetChoice, activeBranch.snapshot_id]);

  const previewColumns = useMemo<ReadonlyArray<HairlineColumn<DriftRecord>>>(
    () => [
      {
        key: "target",
        header: "Object & Field",
        mono: true,
        render: (row) => `${row.kind_id} · ${row.entity_id} · ${row.field_name}`,
      },
      {
        key: "intended",
        header: "Current Intended",
        render: (row) => (
          <span className="inline-flex flex-wrap items-center gap-1.5">
            <PlaneChip plane="intended" />
            {renderDriftPlaneValue(row.intended_value)}
          </span>
        ),
      },
      {
        key: "observed",
        header: "Observed to Stage",
        render: (row) => (
          <span className="inline-flex flex-wrap items-center gap-1.5">
            <PlaneChip plane="observed" untrustedText={row.untrusted_observed} />
            {renderDriftPlaneValue(row.observed_value)}
          </span>
        ),
      },
    ],
    [],
  );

  const handleConfirmAdopt = async (): Promise<void> => {
    if (records.length === 0 || submitting) {
      return;
    }
    setSubmitting(true);
    setErrorState(null);

    try {
      let targetBranchId: number;
      if (targetChoice === "new") {
        if (createdBranchId !== null && createdBranchId > 0) {
          targetBranchId = createdBranchId;
        } else {
          const cleanName =
            newBranchName.trim() || `adopt-drift-${records.length}`;
          const created = await createBranch({
            name: cleanName,
            parent_branch_id: activeBranch.branch_id,
          });
          targetBranchId = created.branch_id;
          setCreatedBranchId(targetBranchId);
        }
      } else {
        targetBranchId = Number(targetChoice);
      }

      const driftIds = records.map((item) => item.drift_id);
      const result = await adoptDrift(targetBranchId, {
        drift_ids: driftIds,
        source_branch_id: activeBranch.branch_id,
      });
      onAdopted(result.branch_id > 0 ? result.branch_id : targetBranchId);
    } catch (err) {
      if (err instanceof MarrowApiError) {
        setErrorState({
          code: err.code,
          message: err.userMessage,
          payload: err.payload,
        });
      } else {
        setErrorState({
          code: "ADOPT_FAILED",
          message:
            "ADOPT_FAILED: The host shell could not stage observed values. Check the target Branch and retry.",
          payload: null,
        });
      }
    } finally {
      setSubmitting(false);
    }
  };

  const rejectedEntries: ReadonlyArray<RejectedFieldOwnership> =
    errorState?.payload?.rejected ?? [];
  const freeGapsHint =
    extractFreeGapsHint(errorState?.payload ?? undefined) ?? [];
  const cyclePath =
    extractCycleWitnessPath(errorState?.payload ?? undefined) ?? [];
  const collidingEntityId =
    readWitnessScalar(errorState?.payload?.witness, "entity_id") ??
    errorState?.payload?.entity_id;

  return (
    <Drawer
      open={open}
      title="Adopt Live Telemetry into Change Request"
      subtitle={`${cleanBranchName(activeBranch.name, activeBranch.branch_id)} · ${records.length} drift ${records.length === 1 ? "item" : "items"}`}
      onClose={onClose}
    >
      <div className="space-y-5">
        <p className="text-sm text-muted-foreground">
          Stage {records.length} observed telemetry{" "}
          {records.length === 1 ? "value" : "values"} onto the desired
          configuration plane. Live telemetry stays untouched.
        </p>

        <div className="space-y-2">
          <Label htmlFor={selectId}>Target Change Request</Label>
          <select
            id={selectId}
            className={SELECT_CLASS}
            value={targetChoice}
            disabled={submitting}
            onChange={(event) => {
              setTargetChoice(event.target.value);
              setErrorState(null);
            }}
          >
            <option
              value="new"
              className="bg-popover text-popover-foreground"
            >
              {`Create new Change Request from ${cleanBranchName(activeBranch.name, activeBranch.branch_id)}`}
            </option>
            {openBranches.map((item) => (
              <option
                key={item.branch_id}
                value={String(item.branch_id)}
                className="bg-popover text-popover-foreground"
              >
                {cleanBranchName(item.name, item.branch_id)}
              </option>
            ))}
          </select>
        </div>

        {targetChoice === "new" ? (
          <Input
            label="Change Request Name"
            value={newBranchName}
            disabled={submitting || createdBranchId !== null}
            mono
            hint={
              activeBranch.branch_id === 0
                ? "Production requires a draft Change Request to stage adopted telemetry."
                : "Creates a new child draft from the active workspace."
            }
            onChange={(event) => setNewBranchName(event.target.value)}
          />
        ) : null}

        {errorState !== null ? (
          <div
            className="marrow-witness-box space-y-3 rounded-xl border border-destructive/30 bg-destructive/5 p-4"
            role="alert"
          >
            <StatusDot status="error" label={errorState.code} mono />
            <p className="text-sm text-foreground">{errorState.message}</p>

            {errorState.code === "FIELD_OWNER_VIOLATION" ? (
              <div className="space-y-2">
                {rejectedEntries.length > 0 ? (
                  <Table>
                    <caption className="marrow-sr-only sr-only">
                      Rejected field ownership locks
                    </caption>
                    <TableHeader>
                      <TableRow>
                        <TableHead>Field</TableHead>
                        <TableHead>Authority Lock</TableHead>
                      </TableRow>
                    </TableHeader>
                    <TableBody>
                      {rejectedEntries.map((entry, idx) => {
                        const ownerId =
                          entry.owner ??
                          entry.principal_id ??
                          errorState.payload?.principal_id ??
                          "external-owner";
                        const fieldLabel = [
                          entry.kind_id,
                          entry.entity_id,
                          entry.field,
                        ]
                          .filter(Boolean)
                          .join(" · ");
                        return (
                          <TableRow key={`${fieldLabel}-${idx}`}>
                            <TableCell className="marrow-mono font-mono text-xs">
                              {fieldLabel || "target field"}
                            </TableCell>
                            <TableCell>
                              <OwnerLock principalId={ownerId} />
                            </TableCell>
                          </TableRow>
                        );
                      })}
                    </TableBody>
                  </Table>
                ) : errorState.payload?.principal_id ? (
                  <OwnerLock principalId={errorState.payload.principal_id} />
                ) : null}
              </div>
            ) : null}

            {collidingEntityId ? (
              <p className="text-xs text-muted-foreground">
                Colliding Entity ID: {collidingEntityId}
              </p>
            ) : null}

            {freeGapsHint.length > 0 ? (
              <p className="text-xs text-muted-foreground">
                Available candidate values: {freeGapsHint.join(", ")}
              </p>
            ) : null}

            {cyclePath.length > 0 ? (
              <p className="text-xs text-muted-foreground">
                Cycle witness path: {cyclePath.join(" -> ")}
              </p>
            ) : null}
          </div>
        ) : null}

        <Card className="overflow-hidden py-0">
          <HairlineTable
            caption="Selected Drift records to stage on Intended Plane"
            columns={previewColumns}
            rows={records}
            getRowKey={(row) => row.drift_id}
            emptyMessage="No open Drift records selected. Select one or more rows in Drift Inbox."
          />
        </Card>

        <div className="flex items-center justify-end gap-2 border-t border-border pt-4">
          <Button variant="secondary" disabled={submitting} onClick={onClose}>
            Cancel
          </Button>
          <Button
            variant="primary"
            disabled={records.length === 0 || submitting}
            onClick={() => {
              void handleConfirmAdopt();
            }}
          >
            {submitting ? "Staging Mutations..." : "Adopt Observed into Branch"}
          </Button>
        </div>
      </div>
    </Drawer>
  );
}
