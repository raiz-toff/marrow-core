import React from "react";
import {
  Button,
  Drawer,
  Input,
  OwnerLock,
  StatusDot,
} from "@marrow/ui-primitives";
import { createBranch, expandBlueprint, listEntities } from "../api/client";
import { MarrowApiError } from "../api/errors";
import type {
  BlueprintDescriptor,
  BlueprintParamDescriptor,
  BranchRecord,
  EntityRecord,
  RejectedFieldOwnership,
} from "../api/types";
import "../styles/views.css";
import { generateUuidV7, isValidSecretRefUri } from "./schemaHints";

export interface BlueprintExpandDrawerProps {
  open: boolean;
  branch: BranchRecord;
  blueprints: ReadonlyArray<BlueprintDescriptor>;
  rootKindId?: string;
  initialBlueprintId?: string;
  onClose: () => void;
  onCommitted: (
    targetBranchId: number,
    rootKind: string,
    rootEntityId: string,
  ) => void;
}

interface ParsedBlueprintWitness {
  summary: string;
  collidingEntityId?: string;
  freeGaps: string[];
  cyclePath?: string;
  fixHint?: string;
  rejected: ReadonlyArray<RejectedFieldOwnership>;
  fieldErrorMap: Record<string, string>;
}

function parseBlueprintWitness(err: unknown): ParsedBlueprintWitness {
  if (!(err instanceof MarrowApiError)) {
    const fallback =
      err instanceof Error && err.message.trim().length > 0
        ? err.message.trim()
        : "API_ERROR: The server rejected the Blueprint expansion. Check parameter values and retry.";
    return {
      summary: fallback,
      freeGaps: [],
      rejected: [],
      fieldErrorMap: {},
    };
  }

  const { payload, userMessage } = err;
  const witness = payload.witness;
  const fieldErrorMap: Record<string, string> = {};

  const targetField =
    payload.field ??
    (typeof witness?.field === "string" ? witness.field : undefined);
  if (targetField) {
    fieldErrorMap[targetField] = userMessage;
  }

  const rawColliding =
    typeof witness?.colliding_entity_id === "string" &&
    witness.colliding_entity_id.trim().length > 0
      ? witness.colliding_entity_id.trim()
      : typeof witness?.entity_id === "string" &&
          witness.entity_id.trim().length > 0
        ? witness.entity_id.trim()
        : typeof payload.entity_id === "string" &&
            payload.entity_id.trim().length > 0
          ? payload.entity_id.trim()
          : undefined;

  const freeGaps: string[] = [];
  const rawGaps = witness?.free_gaps_hint;
  if (typeof rawGaps === "string" && rawGaps.trim().length > 0) {
    freeGaps.push(rawGaps.trim());
  } else if (Array.isArray(rawGaps)) {
    for (const entry of rawGaps) {
      if (typeof entry === "string" && entry.trim().length > 0) {
        freeGaps.push(entry.trim());
      } else if (typeof entry === "number") {
        freeGaps.push(String(entry));
      }
    }
  }

  let cyclePath: string | undefined;
  const rawCycle = witness?.cycle_witness_path ?? witness?.path;
  if (typeof rawCycle === "string" && rawCycle.trim().length > 0) {
    cyclePath = rawCycle.trim();
  } else if (Array.isArray(rawCycle) && Array.isArray(rawCycle) && rawCycle.length > 0) {
    cyclePath = rawCycle.map((node) => String(node)).join(" -> ");
  }

  const rawFixHint =
    typeof payload.fix_hint === "string" && payload.fix_hint.trim().length > 0
      ? payload.fix_hint.trim()
      : typeof witness?.fix_hint === "string" &&
          witness.fix_hint.trim().length > 0
        ? witness.fix_hint.trim()
        : undefined;

  const rejected = payload.rejected ?? [];
  for (const item of rejected) {
    if (item.field) {
      const owner = item.owner ?? item.principal_id ?? "external Principal";
      fieldErrorMap[item.field] =
        `FIELD_OWNER_VIOLATION: ${owner} owns ${item.field}. Request an ownership handoff to edit.`;
    }
  }

  return {
    summary: userMessage,
    collidingEntityId: rawColliding,
    freeGaps,
    cyclePath,
    fixHint: rawFixHint,
    rejected,
    fieldErrorMap,
  };
}

function isIntegerParamType(paramType: string): boolean {
  const lower = paramType.toLowerCase();
  return (
    lower === "int" ||
    lower === "int4" ||
    lower === "int8" ||
    lower === "int32" ||
    lower === "int64" ||
    lower === "integer"
  );
}

function isFloatParamType(paramType: string): boolean {
  const lower = paramType.toLowerCase();
  return (
    lower === "float" ||
    lower === "float4" ||
    lower === "float8" ||
    lower === "float32" ||
    lower === "float64" ||
    lower === "number"
  );
}

function isBoolParamType(paramType: string): boolean {
  const lower = paramType.toLowerCase();
  return lower === "bool" || lower === "boolean";
}

function isListStringParamType(paramType: string): boolean {
  const lower = paramType.toLowerCase().replace(/\s+/g, "");
  return lower === "list<string>" || lower === "string[]";
}

function isEnumParam(param: BlueprintParamDescriptor): boolean {
  return (
    param.type.toLowerCase() === "enum" ||
    Boolean(param.values && param.values.length > 0)
  );
}

function buildInitialParamValues(
  blueprint: BlueprintDescriptor,
): Record<string, string | boolean> {
  const initial: Record<string, string | boolean> = {};
  for (const param of blueprint.params) {
    if (isBoolParamType(param.type)) {
      initial[param.name] = false;
    } else if (isEnumParam(param) && param.values?.[0]) {
      initial[param.name] = param.values[0];
    } else {
      initial[param.name] = "";
    }
  }
  return initial;
}

function formatCandidateOptionLabel(entity: EntityRecord): string {
  const slug =
    typeof entity.intended?.slug === "string" &&
    entity.intended.slug.trim().length > 0
      ? entity.intended.slug.trim()
      : typeof entity.intended?.name === "string" &&
          entity.intended.name.trim().length > 0
        ? entity.intended.name.trim()
        : null;
  return slug ? `${slug} (${entity.entity_id})` : entity.entity_id;
}

export function BlueprintExpandDrawer({
  open,
  branch,
  blueprints,
  rootKindId,
  initialBlueprintId,
  onClose,
  onCommitted,
}: BlueprintExpandDrawerProps): React.JSX.Element | null {
  const idPrefix = React.useId();

  const matchingBlueprints = React.useMemo(() => {
    if (rootKindId && rootKindId.trim().length > 0) {
      return blueprints.filter((bp) => bp.root_kind === rootKindId);
    }
    return blueprints;
  }, [blueprints, rootKindId]);

  const [selectedBlueprintId, setSelectedBlueprintId] =
    React.useState<string>("");
  const [formValues, setFormValues] = React.useState<
    Record<string, string | boolean>
  >({});
  const [candidatesByKind, setCandidatesByKind] = React.useState<
    Record<string, ReadonlyArray<EntityRecord>>
  >({});
  const [stagedBranchId, setStagedBranchId] = React.useState<number | null>(
    null,
  );
  const [submitting, setSubmitting] = React.useState<boolean>(false);
  const [localFieldErrors, setLocalFieldErrors] = React.useState<
    Record<string, string>
  >({});
  const [witnessError, setWitnessError] =
    React.useState<ParsedBlueprintWitness | null>(null);

  React.useEffect(() => {
    if (!open || matchingBlueprints.length === 0) {
      return;
    }
    const chosen =
      (initialBlueprintId
        ? matchingBlueprints.find((bp) => bp.id === initialBlueprintId)
        : undefined) ?? matchingBlueprints[0];
    if (!chosen) {
      return;
    }
    setSelectedBlueprintId(chosen.id);
    setFormValues(buildInitialParamValues(chosen));
    setStagedBranchId(null);
    setLocalFieldErrors({});
    setWitnessError(null);
  }, [open, matchingBlueprints, initialBlueprintId]);

  const activeBlueprint = React.useMemo(() => {
    if (matchingBlueprints.length === 0) {
      return null;
    }
    return (
      matchingBlueprints.find((bp) => bp.id === selectedBlueprintId) ??
      matchingBlueprints[0] ??
      null
    );
  }, [matchingBlueprints, selectedBlueprintId]);

  const targetKindsKey = React.useMemo(() => {
    if (!activeBlueprint) {
      return "";
    }
    const unique = new Set<string>();
    for (const param of activeBlueprint.params) {
      if (
        param.type.toLowerCase() === "entity_ref" &&
        param.target_kind &&
        param.target_kind.trim().length > 0
      ) {
        unique.add(param.target_kind.trim());
      }
    }
    return Array.from(unique).sort().join(",");
  }, [activeBlueprint]);

  React.useEffect(() => {
    if (!open || targetKindsKey.length === 0) {
      setCandidatesByKind({});
      return;
    }
    let cancelled = false;
    const targetKinds = targetKindsKey.split(",").filter((k) => k.length > 0);

    Promise.all(
      targetKinds.map(async (targetKind) => {
        try {
          const page = await listEntities(branch.branch_id, {
            kind: targetKind,
            limit: 100,
          });
          return [targetKind, page.items] as const;
        } catch {
          return [targetKind, [] as ReadonlyArray<EntityRecord>] as const;
        }
      }),
    )
      .then((entries) => {
        if (cancelled) {
          return;
        }
        const nextMap: Record<string, ReadonlyArray<EntityRecord>> = {};
        for (const [kindId, items] of entries) {
          nextMap[kindId] = items;
        }
        setCandidatesByKind(nextMap);
      })
      .catch(() => undefined);

    return () => {
      cancelled = true;
    };
  }, [open, branch.branch_id, targetKindsKey]);

  if (!open || !activeBlueprint) {
    return null;
  }

  const ensureWritableBranchId = async (): Promise<number> => {
    if (stagedBranchId !== null && stagedBranchId > 0) {
      return stagedBranchId;
    }
    if (branch.branch_id > 0) {
      return branch.branch_id;
    }
    const cleanSlug = activeBlueprint.id
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, "-")
      .replace(/^-+|-+$/g, "");
    const suffix = generateUuidV7().slice(0, 8);
    const created = await createBranch({
      name: `stage-bp-${cleanSlug || "blueprint"}-${suffix}`,
      from_branch_id: 0,
    });
    setStagedBranchId(created.branch_id);
    return created.branch_id;
  };

  const handleSelectBlueprint = (nextBlueprintId: string): void => {
    setSelectedBlueprintId(nextBlueprintId);
    const nextBp = matchingBlueprints.find((bp) => bp.id === nextBlueprintId);
    if (nextBp) {
      setFormValues(buildInitialParamValues(nextBp));
    }
    setLocalFieldErrors({});
    setWitnessError(null);
  };

  const handleSubmit = async (
    event: React.FormEvent<HTMLFormElement>,
  ): Promise<void> => {
    event.preventDefault();
    setLocalFieldErrors({});
    setWitnessError(null);

    const validationErrors: Record<string, string> = {};
    const coercedParams: Record<string, unknown> = {};

    for (const param of activeBlueprint.params) {
      const rawVal = formValues[param.name];

      if (isBoolParamType(param.type)) {
        coercedParams[param.name] = Boolean(rawVal);
        continue;
      }

      const strVal = typeof rawVal === "string" ? rawVal.trim() : "";

      if (param.type.toLowerCase() === "secret_ref") {
        if (strVal.length === 0) {
          validationErrors[param.name] =
            `CONSTRAINT_VIOLATION (required): ${param.name} requires a secret_ref URI.`;
          continue;
        }
        if (!isValidSecretRefUri(strVal)) {
          validationErrors[param.name] =
            `CONSTRAINT_VIOLATION (domain_range): ${param.name} rejects plaintext or invalid URIs. Use vault://, env://, sops://, or k8s-secret:// (<= 512 bytes).`;
          continue;
        }
        if (param.schemes && param.schemes.length > 0) {
          const schemePrefix = strVal.split("://")[0]?.toLowerCase() ?? "";
          const allowed = param.schemes.map((s) => s.toLowerCase());
          if (!allowed.includes(schemePrefix)) {
            validationErrors[param.name] =
              `CONSTRAINT_VIOLATION (domain_range): ${param.name} requires one of: ${param.schemes.map((s) => `${s}://`).join(", ")}.`;
            continue;
          }
        }
        coercedParams[param.name] = strVal;
        continue;
      }

      if (strVal.length === 0) {
        validationErrors[param.name] =
          `CONSTRAINT_VIOLATION (required): ${param.name} requires a non-empty value.`;
        continue;
      }

      if (isListStringParamType(param.type)) {
        const items = strVal
          .split(",")
          .map((part) => part.trim())
          .filter((part) => part.length > 0);
        if (items.length === 0) {
          validationErrors[param.name] =
            `CONSTRAINT_VIOLATION (required): ${param.name} requires at least one comma-separated item.`;
          continue;
        }
        coercedParams[param.name] = items;
        continue;
      }

      if (isIntegerParamType(param.type)) {
        const parsed = Number(strVal);
        if (!/^-?\d+$/.test(strVal) || !Number.isSafeInteger(parsed)) {
          validationErrors[param.name] =
            `CONSTRAINT_VIOLATION (domain_range): ${param.name} requires a safe integer.`;
          continue;
        }
        if (
          param.type.toLowerCase() === "int32" &&
          (parsed < -2147483648 || parsed > 2147483647)
        ) {
          validationErrors[param.name] =
            `CONSTRAINT_VIOLATION (domain_range): ${param.name} exceeds int32 bounds.`;
          continue;
        }
        coercedParams[param.name] = parsed;
        continue;
      }

      if (isFloatParamType(param.type)) {
        const parsed = Number(strVal);
        if (!Number.isFinite(parsed)) {
          validationErrors[param.name] =
            `CONSTRAINT_VIOLATION (domain_range): ${param.name} requires a finite number.`;
          continue;
        }
        coercedParams[param.name] = parsed;
        continue;
      }

      coercedParams[param.name] = strVal;
    }

    if (Object.keys(validationErrors).length > 0) {
      setLocalFieldErrors(validationErrors);
      return;
    }

    setSubmitting(true);
    try {
      const targetBranchId = await ensureWritableBranchId();
      const expanded = await expandBlueprint(targetBranchId, {
        blueprint_id: activeBlueprint.id,
        params: coercedParams,
      });
      onCommitted(
        expanded.branch_id,
        expanded.root_kind || activeBlueprint.root_kind,
        expanded.root_entity_id,
      );
      onClose();
    } catch (err: unknown) {
      setWitnessError(parseBlueprintWitness(err));
    } finally {
      setSubmitting(false);
    }
  };

  const blueprintSelectId = `${idPrefix}-blueprint-select`;
  const drawerTitle = `Create ${activeBlueprint.root_kind} from Blueprint`;
  const drawerSubtitle = `${branch.name} (${branch.snapshot_id}) · ${activeBlueprint.pack_id}@${activeBlueprint.pack_version}`;

  return (
    <Drawer
      open={open}
      title={drawerTitle}
      subtitle={drawerSubtitle}
      onClose={onClose}
    >
      <form className="marrow-form-grid" onSubmit={handleSubmit} noValidate>
        {branch.branch_id === 0 ? (
          <div className="marrow-view-banner" role="status">
            <span className="marrow-muted-meta">
              Branch main rejects direct writes. Submitting creates a staging
              Branch automatically.
            </span>
          </div>
        ) : null}

        {witnessError ? (
          <div className="marrow-witness-box" role="alert">
            <StatusDot status="error" label={witnessError.summary} mono />
            <ul className="marrow-witness-list">
              {witnessError.collidingEntityId ? (
                <li>
                  <span>Colliding Entity: </span>
                  <code className="marrow-code-uri">
                    {witnessError.collidingEntityId}
                  </code>
                </li>
              ) : null}
              {witnessError.freeGaps.length > 0 ? (
                <li>
                  <span>Free gaps: </span>
                  {witnessError.freeGaps.map((gap) => (
                    <code key={gap} className="marrow-code-uri">
                      {gap}
                    </code>
                  ))}
                </li>
              ) : null}
              {witnessError.cyclePath ? (
                <li>
                  <span>Cycle path: </span>
                  <code className="marrow-code-uri">
                    {witnessError.cyclePath}
                  </code>
                </li>
              ) : null}
              {witnessError.fixHint ? (
                <li>
                  <span>Fix hint: </span>
                  <span>{witnessError.fixHint}</span>
                </li>
              ) : null}
              {witnessError.rejected.map((rej, idx) => (
                <li key={`${rej.field ?? "field"}-${idx}`}>
                  <span>{`Rejected field ${rej.field ?? "unknown"}: `}</span>
                  <OwnerLock
                    principalId={
                      rej.owner ?? rej.principal_id ?? "external Principal"
                    }
                  />
                </li>
              ))}
            </ul>
          </div>
        ) : null}

        <div className="marrow-form-row">
          <div className="marrow-field-header">
            {matchingBlueprints.length > 1 ? (
              <label
                htmlFor={blueprintSelectId}
                className="marrow-field__label"
              >
                Blueprint
              </label>
            ) : (
              <span className="marrow-field__label">
                {`Blueprint: ${activeBlueprint.id}`}
              </span>
            )}
            <code className="marrow-code-uri">
              {activeBlueprint.template_origin_ref}
            </code>
          </div>
          {matchingBlueprints.length > 1 ? (
            <select
              id={blueprintSelectId}
              aria-label="Blueprint"
              className="marrow-select marrow-mono"
              value={activeBlueprint.id}
              disabled={submitting}
              onChange={(event) => handleSelectBlueprint(event.target.value)}
            >
              {matchingBlueprints.map((bp) => (
                <option key={bp.id} value={bp.id}>
                  {`${bp.id} (${bp.pack_id}@${bp.pack_version})`}
                </option>
              ))}
            </select>
          ) : null}
        </div>

        <div
          className="marrow-blueprint-summary"
          aria-label="Blueprint expansion summary"
        >
          <span className="marrow-section-title">
            {`Emits ${activeBlueprint.total_entities} Intended ${
              activeBlueprint.total_entities === 1 ? "Entity" : "Entities"
            } atomically`}
          </span>
          <div className="marrow-blueprint-emit-list">
            {activeBlueprint.emitted_kinds.map((item) => (
              <code key={item.kind_id} className="marrow-code-uri">
                {`${item.count} ${item.kind_id}`}
              </code>
            ))}
          </div>
        </div>

        {activeBlueprint.params.map((param) => {
          const controlId = `${idPrefix}-param-${param.name}`;
          const fieldError =
            localFieldErrors[param.name] ??
            witnessError?.fieldErrorMap[param.name];
          const labelText = `${param.name} *`;
          const lowerType = param.type.toLowerCase();

          if (isBoolParamType(param.type)) {
            return (
              <div key={param.name} className="marrow-form-row">
                <div className="marrow-field-header">
                  <label htmlFor={controlId} className="marrow-checkbox-row">
                    <input
                      id={controlId}
                      type="checkbox"
                      checked={Boolean(formValues[param.name])}
                      disabled={submitting}
                      onChange={(event) => {
                        const checked = event.target.checked;
                        setFormValues((prev) => ({
                          ...prev,
                          [param.name]: checked,
                        }));
                      }}
                    />
                    <span>{param.name}</span>
                  </label>
                </div>
                {fieldError ? (
                  <div className="marrow-field__error" role="alert">
                    {fieldError}
                  </div>
                ) : null}
              </div>
            );
          }

          if (isEnumParam(param)) {
            return (
              <div key={param.name} className="marrow-form-row">
                <label htmlFor={controlId} className="marrow-field__label">
                  {labelText}
                </label>
                <select
                  id={controlId}
                  className="marrow-select"
                  value={String(formValues[param.name] ?? "")}
                  disabled={submitting}
                  aria-invalid={fieldError ? true : undefined}
                  onChange={(event) => {
                    const nextVal = event.target.value;
                    setFormValues((prev) => ({
                      ...prev,
                      [param.name]: nextVal,
                    }));
                  }}
                >
                  {(param.values ?? []).map((opt) => (
                    <option key={opt} value={opt}>
                      {opt}
                    </option>
                  ))}
                </select>
                {fieldError ? (
                  <div className="marrow-field__error" role="alert">
                    {fieldError}
                  </div>
                ) : null}
              </div>
            );
          }

          const targetCandidates =
            lowerType === "entity_ref" && param.target_kind
              ? (candidatesByKind[param.target_kind] ?? [])
              : [];

          if (
            lowerType === "entity_ref" &&
            param.target_kind &&
            targetCandidates.length > 0
          ) {
            const currentVal = String(formValues[param.name] ?? "");
            const hasCustomCurrent =
              currentVal.length > 0 &&
              !targetCandidates.some((c) => c.entity_id === currentVal);

            return (
              <div key={param.name} className="marrow-form-row">
                <label htmlFor={controlId} className="marrow-field__label">
                  {labelText}
                </label>
                <select
                  id={controlId}
                  className="marrow-select marrow-mono"
                  value={currentVal}
                  disabled={submitting}
                  aria-invalid={fieldError ? true : undefined}
                  onChange={(event) => {
                    const nextVal = event.target.value;
                    setFormValues((prev) => ({
                      ...prev,
                      [param.name]: nextVal,
                    }));
                  }}
                >
                  <option value="">{`Select ${param.target_kind}`}</option>
                  {hasCustomCurrent ? (
                    <option value={currentVal}>{currentVal}</option>
                  ) : null}
                  {targetCandidates.map((candidate) => (
                    <option
                      key={candidate.entity_id}
                      value={candidate.entity_id}
                    >
                      {formatCandidateOptionLabel(candidate)}
                    </option>
                  ))}
                </select>
                <span className="marrow-muted-meta">
                  {`Target Schema Kind: ${param.target_kind}`}
                </span>
                {fieldError ? (
                  <div className="marrow-field__error" role="alert">
                    {fieldError}
                  </div>
                ) : null}
              </div>
            );
          }

          const isNumberControl =
            isIntegerParamType(param.type) || isFloatParamType(param.type);
          const isMonoControl =
            isNumberControl ||
            isListStringParamType(param.type) ||
            lowerType === "cidr" ||
            lowerType === "ip" ||
            lowerType === "inet" ||
            lowerType === "int4range" ||
            lowerType === "int8range" ||
            lowerType === "entity_ref" ||
            lowerType === "secret_ref" ||
            lowerType === "uuid";

          let placeholder: string | undefined;
          let hintText: string | undefined;

          if (lowerType === "secret_ref") {
            const firstScheme = param.schemes?.[0] ?? "vault";
            placeholder = `${firstScheme}://ops/device/secret`;
            hintText =
              param.schemes && param.schemes.length > 0
                ? `Allowed schemes: ${param.schemes.map((s) => `${s}://`).join(", ")} (<= 512 bytes).`
                : "Use vault://, env://, sops://, or k8s-secret:// URI (<= 512 bytes).";
          } else if (lowerType === "entity_ref") {
            placeholder = "0195f3a0-0000-7000-8000-000000000001";
            hintText = param.target_kind
              ? `Target Schema Kind: ${param.target_kind}`
              : "Target Entity UUID (entity_ref).";
          } else if (lowerType === "int4range" || lowerType === "int8range") {
            placeholder = "[1,3)";
            hintText = "Enter range bounds such as [1,3).";
          } else if (
            lowerType === "cidr" ||
            lowerType === "ip" ||
            lowerType === "inet"
          ) {
            placeholder = "10.0.0.0/24";
            hintText = `Type: ${param.type}`;
          } else if (isListStringParamType(param.type)) {
            placeholder = "item-a, item-b";
            hintText = "Comma-separated list<string> values.";
          } else {
            hintText = `Type: ${param.type}`;
          }

          return (
            <div key={param.name} className="marrow-form-row">
              <Input
                id={controlId}
                label={labelText}
                type={isNumberControl ? "number" : "text"}
                step={
                  isFloatParamType(param.type)
                    ? "any"
                    : isIntegerParamType(param.type)
                      ? "1"
                      : undefined
                }
                value={String(formValues[param.name] ?? "")}
                placeholder={placeholder}
                disabled={submitting}
                mono={isMonoControl}
                hint={hintText}
                error={fieldError}
                onChange={(event) => {
                  const nextVal = event.target.value;
                  setFormValues((prev) => ({
                    ...prev,
                    [param.name]: nextVal,
                  }));
                }}
              />
            </div>
          );
        })}

        <div className="marrow-form-actions">
          <Button variant="secondary" onClick={onClose} disabled={submitting}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" disabled={submitting}>
            {submitting ? "Expanding..." : "Expand Blueprint"}
          </Button>
        </div>
      </form>
    </Drawer>
  );
}
