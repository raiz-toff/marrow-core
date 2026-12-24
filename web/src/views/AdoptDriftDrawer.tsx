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
import { adoptDrift, createBranch } from "../api/client";
import {
  MarrowApiError,
  extractCycleWitnessPath,
  extractFreeGapsHint,
} from "../api/errors";
import { isSecretRefUri, maskSecretUri, maskSecretsInText } from "../api/secretMask";
import type {
  ApiErrorPayload,
  BranchRecord,
  DriftRecord,
  RejectedFieldOwnership,
} from "../api/types";

export interface AdoptDriftDrawerProps {
  open: boolean;
  activeBranch: BranchRecord;
  branches: ReadonlyArray<BranchRecord>;
  records: ReadonlyArray<DriftRecord>;
  onClose: () => void;
  onAdopted: (targetBranchId: number) => void;
}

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
  return <span className="marrow-mono">{formatDriftValueText(value)}</span>;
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
    () => branches.filter((item) => item.branch_id > 0 && item.status === "open"),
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
        header: "Entity and Field",
        mono: true,
        render: (row) => `${row.kind_id} · ${row.entity_id} · ${row.field_name}`,
      },
      {
        key: "intended",
        header: "Current Intended",
        render: (row) => (
          <span className="marrow-inline-chips">
            <PlaneChip plane="intended" />
            {renderDriftPlaneValue(row.intended_value)}
          </span>
        ),
      },
      {
        key: "observed",
        header: "Observed to Stage",
        render: (row) => (
          <span className="marrow-inline-chips">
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
      title="Adopt Observed into Branch"
      subtitle={`${activeBranch.name} · ${activeBranch.snapshot_id} · ${records.length} Drift records`}
      onClose={onClose}
    >
      <div className="marrow-drawer-stack">
        <p className="marrow-status-banner-text">
          Stage {records.length} observed values onto the Intended Plane. The
          Observed Plane stays unchanged.
        </p>

        <div className="marrow-field">
          <label htmlFor={selectId} className="marrow-field__label">
            Target Branch
          </label>
          <select
            id={selectId}
            className="marrow-select"
            value={targetChoice}
            disabled={submitting}
            onChange={(event) => {
              setTargetChoice(event.target.value);
              setErrorState(null);
            }}
          >
            <option value="new">
              Create new Branch from {activeBranch.name} ({activeBranch.snapshot_id})
            </option>
            {openBranches.map((item) => (
              <option key={item.branch_id} value={String(item.branch_id)}>
                {item.name} ({item.snapshot_id})
              </option>
            ))}
          </select>
        </div>

        {targetChoice === "new" ? (
          <Input
            label="New Branch Name"
            value={newBranchName}
            disabled={submitting || createdBranchId !== null}
            mono
            hint={
              activeBranch.branch_id === 0
                ? "Branch main rejects direct writes. The host shell stages edits on this new Branch."
                : "The host shell creates a new child Branch from the active snapshot."
            }
            onChange={(event) => setNewBranchName(event.target.value)}
          />
        ) : null}

        {errorState !== null ? (
          <div className="marrow-witness-box" role="alert">
            <div className="marrow-inline-chips">
              <StatusDot status="error" label={errorState.code} mono />
            </div>
            <p className="marrow-status-banner-text">{errorState.message}</p>

            {errorState.code === "FIELD_OWNER_VIOLATION" ? (
              <div className="marrow-drawer-stack">
                {rejectedEntries.length > 0 ? (
                  <table className="marrow-kv-table">
                    <caption className="marrow-sr-only">
                      Rejected field ownership locks
                    </caption>
                    <thead>
                      <tr>
                        <th scope="col">Field</th>
                        <th scope="col">Authority Lock</th>
                      </tr>
                    </thead>
                    <tbody>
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
                          <tr key={`${fieldLabel}-${idx}`}>
                            <td className="marrow-mono">
                              {fieldLabel || "target field"}
                            </td>
                            <td>
                              <OwnerLock principalId={ownerId} />
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                ) : errorState.payload?.principal_id ? (
                  <OwnerLock principalId={errorState.payload.principal_id} />
                ) : null}
              </div>
            ) : null}

            {collidingEntityId ? (
              <p className="marrow-view-meta">
                Colliding Entity ID: {collidingEntityId}
              </p>
            ) : null}

            {freeGapsHint.length > 0 ? (
              <p className="marrow-view-meta">
                Available candidate values: {freeGapsHint.join(", ")}
              </p>
            ) : null}

            {cyclePath.length > 0 ? (
              <p className="marrow-view-meta">
                Cycle witness path: {cyclePath.join(" -> ")}
              </p>
            ) : null}
          </div>
        ) : null}

        <HairlineTable
          caption="Selected Drift records to stage on Intended Plane"
          columns={previewColumns}
          rows={records}
          getRowKey={(row) => row.drift_id}
          emptyMessage="No open Drift records selected. Select one or more rows in Drift Inbox."
        />

        <div className="marrow-auth-actions">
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
