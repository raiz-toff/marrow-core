import React from "react";
import {
  Button,
  Drawer,
  Input,
  OwnerLock,
  SecretPill,
  StatusDot,
} from "@marrow/ui-primitives";
import { allocatePool, commitMutations, createBranch } from "../api/client";
import { MarrowApiError } from "../api/errors";
import {
  MARROW_LOCAL_OWNER,
  type BranchRecord,
  type ConstraintDescriptor,
  type EntityMutationInput,
  type EntityRecord,
  type FieldDescriptor,
  type KindDescriptor,
  type PrincipalSummary,
  type RejectedFieldOwnership,
} from "../api/types";
import {
  cleanBranchName,
  describeNsotKind,
  humanizeFieldLabel,
  resolveEntityHumanLabel,
} from "../lib/nsotCatalog";
import { useEntityDirectory } from "../lib/useEntityDirectory";
import { generateUuidV7, isValidSecretRefUri } from "./schemaHints";

export interface TypedFormDrawerProps {
  open: boolean;
  branch: BranchRecord;
  kind: KindDescriptor | null;
  allKinds?: ReadonlyArray<KindDescriptor>;
  existingEntity: EntityRecord | null;
  lockedJoinField?: { field: string; entityId: string } | null;
  principal?: PrincipalSummary;
  onRequestCutover?: (entity: EntityRecord, fromPrincipal: string) => void;
  onClose: () => void;
  onCommitted: (targetBranchId: number) => void;
}

interface ParsedWitnessDetails {
  summary: string;
  collidingEntityId?: string;
  freeGaps: string[];
  cyclePath?: string;
  rejected: ReadonlyArray<RejectedFieldOwnership>;
  fieldErrorMap: Record<string, string>;
}

function isRecord(val: unknown): val is Record<string, unknown> {
  return typeof val === "object" && val !== null && !Array.isArray(val);
}

function extractAllocatedPoolValue(result: unknown): string | null {
  if (typeof result === "string" && result.trim().length > 0) {
    return result.trim();
  }
  if (!isRecord(result)) {
    return null;
  }
  const candidates = [
    result.leased_cidr,
    result.leased_range,
    result.value,
    result.cidr,
    result.range,
    result.allocated,
  ];
  for (const item of candidates) {
    if (typeof item === "string" && item.trim().length > 0) {
      return item.trim();
    }
  }
  if (
    typeof result.range_lo === "number" &&
    typeof result.range_hi === "number"
  ) {
    return `[${result.range_lo},${result.range_hi})`;
  }
  return null;
}

function parseErrorWitness(err: unknown): ParsedWitnessDetails {
  if (!(err instanceof MarrowApiError)) {
    const fallback =
      err instanceof Error && err.message.trim().length > 0
        ? err.message.trim()
        : "API_ERROR: The server rejected the Mutation. Check field values and retry.";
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

  const rawEntityId =
    typeof witness?.entity_id === "string" && witness.entity_id.trim().length > 0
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
  } else if (Array.isArray(rawCycle) && rawCycle.length > 0) {
    cyclePath = rawCycle.map((node) => String(node)).join(" -> ");
  }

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
    collidingEntityId: rawEntityId,
    freeGaps,
    cyclePath,
    rejected,
    fieldErrorMap,
  };
}

function isIntegerFieldType(fieldType: string): boolean {
  const lower = fieldType.toLowerCase();
  return (
    lower === "int" ||
    lower === "int4" ||
    lower === "int8" ||
    lower === "integer"
  );
}

function isFloatFieldType(fieldType: string): boolean {
  const lower = fieldType.toLowerCase();
  return (
    lower === "float" ||
    lower === "float4" ||
    lower === "float8" ||
    lower === "number"
  );
}

function isBoolFieldType(fieldType: string): boolean {
  const lower = fieldType.toLowerCase();
  return lower === "bool" || lower === "boolean";
}

function isEnumField(field: FieldDescriptor): boolean {
  return (
    field.type.toLowerCase() === "enum" ||
    Boolean(field.values && field.values.length > 0)
  );
}

export function TypedFormDrawer({
  open,
  branch,
  kind,
  allKinds,
  existingEntity,
  lockedJoinField,
  principal,
  onRequestCutover,
  onClose,
  onCommitted,
}: TypedFormDrawerProps): React.JSX.Element | null {
  const idPrefix = React.useId();

  const kindById = React.useMemo(() => {
    const map = new Map<string, KindDescriptor>();
    for (const k of allKinds ?? []) {
      map.set(k.kind_id, k);
    }
    if (kind) {
      map.set(kind.kind_id, kind);
    }
    return map;
  }, [allKinds, kind]);

  const refTargetKinds = React.useMemo(() => {
    if (!open || !allKinds || !kind) {
      return [];
    }
    const out: string[] = [];
    for (const f of kind.fields) {
      if (f.type === "entity_ref" && f.target_kind) {
        out.push(f.target_kind);
      }
    }
    return out;
  }, [open, allKinds, kind]);

  const entityDirectory = useEntityDirectory(
    branch.branch_id,
    refTargetKinds,
    kindById,
    0,
  );

  const [entityId, setEntityId] = React.useState<string>("");
  const [formValues, setFormValues] = React.useState<
    Record<string, string | boolean>
  >({});
  const [rationale, setRationale] = React.useState<string>("");
  const [stagedBranchId, setStagedBranchId] = React.useState<number | null>(
    null,
  );
  const [submitting, setSubmitting] = React.useState<boolean>(false);
  const [allocatingField, setAllocatingField] = React.useState<string | null>(
    null,
  );
  const [localFieldErrors, setLocalFieldErrors] = React.useState<
    Record<string, string>
  >({});
  const [witnessError, setWitnessError] =
    React.useState<ParsedWitnessDetails | null>(null);

  const editableFields = React.useMemo(
    () =>
      (kind?.fields ?? []).filter(
        (f) => f.plane === "intended" || f.plane === "paired",
      ),
    [kind],
  );

  React.useEffect(() => {
    if (!open || !kind) {
      return;
    }
    const nextEntityId = existingEntity?.entity_id ?? generateUuidV7();
    const initial: Record<string, string | boolean> = {};

    for (const field of editableFields) {
      if (lockedJoinField && lockedJoinField.field === field.name) {
        initial[field.name] = lockedJoinField.entityId;
        continue;
      }

      const rawExisting = existingEntity?.intended?.[field.name];
      if (isBoolFieldType(field.type)) {
        initial[field.name] = Boolean(rawExisting);
      } else if (field.type === "secret_ref") {
        if (typeof rawExisting === "string" && !rawExisting.includes("\u2026")) {
          initial[field.name] = rawExisting;
        } else {
          initial[field.name] = "";
        }
      } else if (rawExisting !== undefined && rawExisting !== null) {
        initial[field.name] = String(rawExisting);
      } else if (isEnumField(field) && field.required && field.values?.[0]) {
        initial[field.name] = field.values[0];
      } else {
        initial[field.name] = "";
      }
    }

    setEntityId(nextEntityId);
    setFormValues(initial);
    setRationale("");
    setStagedBranchId(null);
    setLocalFieldErrors({});
    setWitnessError(null);
  }, [open, kind, existingEntity, lockedJoinField, editableFields]);

  const poolConstraintByField = React.useMemo(() => {
    const map = new Map<string, ConstraintDescriptor>();
    for (const constraint of kind?.constraints ?? []) {
      if (
        (constraint.primitive === "cidr_non_overlapping" ||
          constraint.primitive === "range_non_overlapping") &&
        typeof constraint.binding_id === "number"
      ) {
        for (const fieldName of constraint.fields) {
          map.set(fieldName, constraint);
        }
      }
    }
    return map;
  }, [kind]);

  if (!open || !kind) {
    return null;
  }

  const isFieldOwnerLocked = (field: FieldDescriptor): string | null => {
    const managedOwner = existingEntity?.managed_fields?.[field.name];
    if (typeof managedOwner === "string") {
      const trimmedOwner = managedOwner.trim();
      if (
        trimmedOwner.length > 0 &&
        trimmedOwner !== MARROW_LOCAL_OWNER &&
        trimmedOwner !== principal?.principal_id
      ) {
        return trimmedOwner;
      }
    }
    return null;
  };

  const lockedExternalOwners = editableFields
    .map((field) => isFieldOwnerLocked(field))
    .filter((owner): owner is string => owner !== null);
  const firstExternalOwner = lockedExternalOwners[0] ?? null;
  const allFieldsExternallyLocked =
    Boolean(existingEntity) &&
    editableFields.length > 0 &&
    lockedExternalOwners.length === editableFields.length;

  const isFieldJoinLocked = (field: FieldDescriptor): boolean =>
    Boolean(lockedJoinField && lockedJoinField.field === field.name);

  const ensureWritableBranchId = async (): Promise<number> => {
    if (stagedBranchId !== null && stagedBranchId > 0) {
      return stagedBranchId;
    }
    if (branch.branch_id > 0) {
      return branch.branch_id;
    }
    const cleanSlug = kind.kind_id
      .toLowerCase()
      .replace(/[^a-z0-9-]+/g, "-")
      .replace(/^-+|-+$/g, "");
    const created = await createBranch({
      name: `stage-${cleanSlug || "entity"}-${entityId.slice(0, 8)}`,
      from_branch_id: 0,
    });
    setStagedBranchId(created.branch_id);
    return created.branch_id;
  };

  const handleAllocateNext = async (
    field: FieldDescriptor,
    constraint: ConstraintDescriptor,
  ): Promise<void> => {
    if (typeof constraint.binding_id !== "number") {
      return;
    }
    setAllocatingField(field.name);
    setWitnessError(null);
    try {
      const targetBranchId = await ensureWritableBranchId();
      const scopeParts: string[] = [];
      for (const scopeField of constraint.scope ?? []) {
        const scopeVal = formValues[scopeField];
        if (typeof scopeVal === "string" && scopeVal.trim().length > 0) {
          scopeParts.push(`${scopeField}=${scopeVal.trim()}`);
        }
      }

      const allocated = await allocatePool({
        branch_id: targetBranchId,
        binding_id: constraint.binding_id,
        scope_key: scopeParts.length > 0 ? scopeParts.join(",") : undefined,
        prefix_len:
          constraint.primitive === "cidr_non_overlapping"
            ? field.family === "ipv6"
              ? 64
              : 24
            : undefined,
        range_size:
          constraint.primitive === "range_non_overlapping" ? 1 : undefined,
      });

      const resolvedValue = extractAllocatedPoolValue(allocated);
      if (resolvedValue) {
        setFormValues((prev) => ({
          ...prev,
          [field.name]: resolvedValue,
        }));
        setLocalFieldErrors((prev) => {
          const next = { ...prev };
          delete next[field.name];
          return next;
        });
      }
    } catch (err: unknown) {
      setWitnessError(parseErrorWitness(err));
    } finally {
      setAllocatingField(null);
    }
  };

  const handleSubmit = async (
    event: React.FormEvent<HTMLFormElement>,
  ): Promise<void> => {
    event.preventDefault();
    if (allFieldsExternallyLocked) {
      return;
    }
    setLocalFieldErrors({});
    setWitnessError(null);

    const validationErrors: Record<string, string> = {};
    const payloadFields: Record<string, unknown> = {};

    for (const field of editableFields) {
      const ownerLocked = isFieldOwnerLocked(field);
      const joinLocked = isFieldJoinLocked(field);

      if (ownerLocked && existingEntity) {
        continue;
      }

      const rawVal = formValues[field.name];

      if (isBoolFieldType(field.type)) {
        payloadFields[field.name] = Boolean(rawVal);
        continue;
      }

      const strVal = typeof rawVal === "string" ? rawVal.trim() : "";

      if (joinLocked && lockedJoinField) {
        payloadFields[field.name] = lockedJoinField.entityId;
        continue;
      }

      if (field.type === "secret_ref") {
        const hadMaskedExisting =
          typeof existingEntity?.intended?.[field.name] === "string" &&
          String(existingEntity.intended[field.name]).includes("\u2026");

        if (strVal.length === 0) {
          if (hadMaskedExisting) {
            continue;
          }
          if (field.required) {
            validationErrors[field.name] =
              `CONSTRAINT_VIOLATION (domain_range): ${field.name} requires a vault://, env://, sops://, or k8s-secret:// URI.`;
          }
          continue;
        }

        if (!isValidSecretRefUri(strVal)) {
          validationErrors[field.name] =
            `CONSTRAINT_VIOLATION (domain_range): ${field.name} rejects plaintext or invalid URIs. Use vault://, env://, sops://, or k8s-secret:// (<= 512 bytes).`;
          continue;
        }

        payloadFields[field.name] = strVal;
        continue;
      }

      if (strVal.length === 0) {
        if (field.required) {
          validationErrors[field.name] =
            `CONSTRAINT_VIOLATION (required): ${field.name} requires a non-empty value.`;
        }
        continue;
      }

      if (isIntegerFieldType(field.type)) {
        const parsed = Number(strVal);
        if (!/^-?\d+$/.test(strVal) || !Number.isSafeInteger(parsed)) {
          validationErrors[field.name] =
            `CONSTRAINT_VIOLATION (domain_range): ${field.name} requires a safe integer.`;
          continue;
        }
        payloadFields[field.name] = parsed;
        continue;
      }

      if (isFloatFieldType(field.type)) {
        const parsed = Number(strVal);
        if (!Number.isFinite(parsed)) {
          validationErrors[field.name] =
            `CONSTRAINT_VIOLATION (domain_range): ${field.name} requires a finite number.`;
          continue;
        }
        payloadFields[field.name] = parsed;
        continue;
      }

      payloadFields[field.name] = strVal;
    }

    if (Object.keys(validationErrors).length > 0) {
      setLocalFieldErrors(validationErrors);
      return;
    }

    setSubmitting(true);
    try {
      const targetBranchId = await ensureWritableBranchId();
      const mutation: EntityMutationInput = {
        op: existingEntity ? "update" : "create",
        kind_id: kind.kind_id,
        entity_id: entityId,
        ...(existingEntity?.namespace_id
          ? { namespace_id: existingEntity.namespace_id }
          : {}),
        plane: "intended",
        fields: payloadFields,
      };

      await commitMutations(
        targetBranchId,
        [mutation],
        rationale.trim() || undefined,
      );
      onCommitted(targetBranchId);
      onClose();
    } catch (err: unknown) {
      setWitnessError(parseErrorWitness(err));
    } finally {
      setSubmitting(false);
    }
  };

  const nsotMeta = describeNsotKind(kind);
  const drawerTitle = existingEntity
    ? `Edit ${resolveEntityHumanLabel(existingEntity, kind, null)}`
    : lockedJoinField
      ? `Attach ${nsotMeta.singular}`
      : `Add ${nsotMeta.singular}`;

  const drawerSubtitle =
    branch.branch_id === 0
      ? "Production · stages change in an isolated draft"
      : `Draft workspace: ${cleanBranchName(branch.name, branch.branch_id)}`;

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

        {allFieldsExternallyLocked && existingEntity && firstExternalOwner ? (
          <div className="marrow-view-banner" role="status">
            <span className="marrow-muted-meta">
              {`External owner ${firstExternalOwner} locks all Intended fields on this Entity. Cut over ownership to edit.`}
            </span>
            {onRequestCutover ? (
              <Button
                variant="secondary"
                compact
                onClick={() =>
                  onRequestCutover(existingEntity, firstExternalOwner)
                }
              >
                Cut Over Ownership
              </Button>
            ) : null}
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

        {editableFields.map((field) => {
          const ownerLockedBy = isFieldOwnerLocked(field);
          const joinLocked = isFieldJoinLocked(field);
          const isLocked = Boolean(ownerLockedBy) || joinLocked;
          const fieldError =
            localFieldErrors[field.name] ??
            witnessError?.fieldErrorMap[field.name];
          const poolConstraint = poolConstraintByField.get(field.name);
          const controlId = `${idPrefix}-${field.name}`;
          const labelText = field.required ? `${field.name} *` : field.name;

          if (isBoolFieldType(field.type)) {
            return (
              <div key={field.name} className="marrow-form-row">
                <div className="marrow-field-header">
                  <label htmlFor={controlId} className="marrow-checkbox-row">
                    <input
                      id={controlId}
                      type="checkbox"
                      checked={Boolean(formValues[field.name])}
                      disabled={isLocked}
                      aria-readonly={isLocked || undefined}
                      onChange={(event) => {
                        const checked = event.target.checked;
                        setFormValues((prev) => ({
                          ...prev,
                          [field.name]: checked,
                        }));
                      }}
                    />
                    <span>{labelText}</span>
                  </label>
                  {ownerLockedBy ? (
                    <OwnerLock principalId={ownerLockedBy} />
                  ) : null}
                </div>
                {fieldError ? (
                  <div className="marrow-field__error" role="alert">
                    {fieldError}
                  </div>
                ) : null}
              </div>
            );
          }

          if (isEnumField(field)) {
            return (
              <div key={field.name} className="marrow-form-row">
                <div className="marrow-field-header">
                  <label htmlFor={controlId} className="marrow-field__label">
                    {labelText}
                  </label>
                  {ownerLockedBy ? (
                    <OwnerLock principalId={ownerLockedBy} />
                  ) : null}
                </div>
                <select
                  id={controlId}
                  className="marrow-select"
                  value={String(formValues[field.name] ?? "")}
                  disabled={isLocked}
                  aria-readonly={isLocked || undefined}
                  aria-invalid={fieldError ? true : undefined}
                  onChange={(event) => {
                    const nextVal = event.target.value;
                    setFormValues((prev) => ({
                      ...prev,
                      [field.name]: nextVal,
                    }));
                  }}
                >
                  {!field.required ? (
                    <option value="">Select option</option>
                  ) : null}
                  {(field.values ?? []).map((opt) => (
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

          const existingSecretPreview =
            field.type === "secret_ref" &&
            typeof existingEntity?.intended?.[field.name] === "string"
              ? String(existingEntity.intended[field.name])
              : null;

          const isNumberControl =
            isIntegerFieldType(field.type) || isFloatFieldType(field.type);
          const isMonoControl =
            isNumberControl ||
            field.type === "cidr" ||
            field.type === "ip" ||
            field.type === "inet" ||
            field.type === "int4range" ||
            field.type === "int8range" ||
            field.type === "entity_ref" ||
            field.type === "secret_ref";

          let hintText: string | undefined;
          if (joinLocked) {
            hintText = "Locked 1:1 Sidecar Aspect join key.";
          } else if (field.type === "secret_ref") {
            hintText =
              "Use vault://, env://, sops://, or k8s-secret:// URI (<= 512 bytes).";
          } else if (field.type === "entity_ref" && field.target_kind) {
            hintText = `Target Schema Kind: ${field.target_kind}`;
          } else if (
            field.type === "int4range" ||
            field.type === "int8range"
          ) {
            hintText = "Enter range bounds such as [100,200).";
          }

          const refCandidates =
            field.type === "entity_ref" && field.target_kind
              ? (entityDirectory.byKind.get(field.target_kind) ?? [])
              : [];

          return (
            <div key={field.name} className="marrow-form-row">
              {ownerLockedBy || existingSecretPreview ? (
                <div className="marrow-field-header">
                  {ownerLockedBy ? (
                    <OwnerLock principalId={ownerLockedBy} />
                  ) : null}
                  {existingSecretPreview ? (
                    <SecretPill
                      label="Current"
                      value={existingSecretPreview}
                    />
                  ) : null}
                </div>
              ) : null}

              {refCandidates.length > 0 && !isLocked ? (
                <div className="space-y-1 pb-1">
                  <label
                    htmlFor={`${controlId}-picker`}
                    className="text-xs font-medium text-muted-foreground"
                  >
                    {`Choose ${humanizeFieldLabel(field.name, field)}`}
                  </label>
                  <select
                    id={`${controlId}-picker`}
                    className="marrow-select"
                    value={String(formValues[field.name] ?? "")}
                    onChange={(event) => {
                      const nextVal = event.target.value;
                      setFormValues((prev) => ({
                        ...prev,
                        [field.name]: nextVal,
                      }));
                    }}
                  >
                    <option value="">
                      {`Select ${humanizeFieldLabel(field.name, field)}…`}
                    </option>
                    {refCandidates.map((cand) => (
                      <option key={cand.entityId} value={cand.entityId}>
                        {cand.label}
                      </option>
                    ))}
                  </select>
                </div>
              ) : null}

              <div className="marrow-input-cluster">
                <Input
                  id={controlId}
                  label={labelText}
                  type={isNumberControl ? "number" : "text"}
                  step={
                    isFloatFieldType(field.type)
                      ? "any"
                      : isIntegerFieldType(field.type)
                        ? "1"
                        : undefined
                  }
                  min={field.min ?? field.bounds?.[0]}
                  max={field.max ?? field.bounds?.[1]}
                  maxLength={field.max_len}
                  value={String(formValues[field.name] ?? "")}
                  readOnly={isLocked}
                  disabled={isLocked}
                  mono={isMonoControl}
                  hint={hintText}
                  error={fieldError}
                  onChange={(event) => {
                    const nextVal = event.target.value;
                    setFormValues((prev) => ({
                      ...prev,
                      [field.name]: nextVal,
                    }));
                  }}
                />
                {poolConstraint && !isLocked ? (
                  <Button
                    variant="secondary"
                    compact
                    disabled={allocatingField === field.name || submitting}
                    onClick={() => {
                      void handleAllocateNext(field, poolConstraint);
                    }}
                  >
                    {allocatingField === field.name
                      ? "Allocating..."
                      : "Allocate Next"}
                  </Button>
                ) : null}
              </div>
            </div>
          );
        })}

        <Input
          id={`${idPrefix}-rationale`}
          label="Rationale (optional)"
          value={rationale}
          placeholder="State reason for this Intended Plane change"
          onChange={(event) => setRationale(event.target.value)}
        />

        <div className="marrow-form-actions">
          <Button variant="secondary" onClick={onClose} disabled={submitting}>
            Cancel
          </Button>
          <Button
            variant="primary"
            type="submit"
            disabled={submitting || allFieldsExternallyLocked}
          >
            {submitting
              ? "Committing..."
              : branch.branch_id === 0
                ? "Create Branch and Commit"
                : "Commit Mutation"}
          </Button>
        </div>
      </form>
    </Drawer>
  );
}
