import React from "react";
import {
  Button,
  Drawer,
  Input,
  OwnerLock,
  StatusDot,
} from "@marrow/ui-primitives";
import { cutoverOwnership } from "../api/client";
import { MarrowApiError } from "../api/errors";
import {
  MARROW_LOCAL_OWNER,
  type EntityRecord,
  type KindDescriptor,
  type OwnershipCutoverInput,
  type OwnershipCutoverResponse,
  type PrincipalSummary,
} from "../api/types";
import "../styles/views.css";
import { resolveDisplayField } from "./schemaHints";

export interface OwnershipCutoverDrawerProps {
  open: boolean;
  kind: KindDescriptor | null;
  targetEntity?: EntityRecord | null;
  equalsFilters?: Readonly<Record<string, string | number | boolean>>;
  initialFromPrincipal?: string;
  principal?: PrincipalSummary;
  onClose: () => void;
  onCutoverComplete: (response: OwnershipCutoverResponse) => void;
}

type AuthorityTargetChoice = "transfer_marrow" | "transfer_self" | "release";

interface LockedFieldEntry {
  field: string;
  owner: string;
}

const UTF8_ENCODER = new TextEncoder();
const DEFAULT_EXTERNAL_OWNER = "rcn_netbox";

export function isExternalManagedOwner(
  owner: string | undefined,
  currentPrincipalId?: string,
): owner is string {
  if (typeof owner !== "string") {
    return false;
  }
  const trimmed = owner.trim();
  return (
    trimmed.length > 0 &&
    trimmed !== MARROW_LOCAL_OWNER &&
    trimmed !== currentPrincipalId
  );
}

export function formatOwnershipCutoverSummary(
  res: OwnershipCutoverResponse,
): string {
  const fieldWord = res.affected_fields === 1 ? "field" : "fields";
  const entityWord = res.affected_entities === 1 ? "entity" : "entities";
  if (res.mode === "release") {
    return `Released ${res.affected_fields} ${fieldWord} across ${res.affected_entities} ${entityWord} from ${res.from_principal}.`;
  }
  const target = res.to_principal.trim() || MARROW_LOCAL_OWNER;
  return `Transferred ${res.affected_fields} ${fieldWord} across ${res.affected_entities} ${entityWord} to ${target}.`;
}

function describeAuthorityTarget(choice: AuthorityTargetChoice): string {
  switch (choice) {
    case "transfer_marrow":
      return "Blocks external reconciler overwrites while unlocking Marrow Branch Proposals.";
    case "transfer_self":
      return "Assigns exclusive field lock authority to the current human Principal.";
    case "release":
      return "Removes field lock rows so any authorized Principal or reconciler can write.";
  }
}

export function OwnershipCutoverDrawer({
  open,
  kind,
  targetEntity,
  equalsFilters,
  initialFromPrincipal,
  principal,
  onClose,
  onCutoverComplete,
}: OwnershipCutoverDrawerProps): React.JSX.Element | null {
  const idPrefix = React.useId();

  const intendedKindFields = React.useMemo(
    () =>
      (kind?.fields ?? []).filter(
        (f) => f.plane === "intended" || f.plane === "paired",
      ),
    [kind],
  );

  const entityLockedFields = React.useMemo<
    ReadonlyArray<LockedFieldEntry>
  >(() => {
    if (!targetEntity?.managed_fields) {
      return [];
    }
    const entries: LockedFieldEntry[] = [];
    const seen = new Set<string>();
    for (const fieldDesc of kind?.fields ?? []) {
      const owner = targetEntity.managed_fields[fieldDesc.name];
      if (isExternalManagedOwner(owner, principal?.principal_id)) {
        seen.add(fieldDesc.name);
        entries.push({ field: fieldDesc.name, owner: owner.trim() });
      }
    }
    for (const [fieldName, owner] of Object.entries(
      targetEntity.managed_fields,
    )) {
      if (
        !seen.has(fieldName) &&
        isExternalManagedOwner(owner, principal?.principal_id)
      ) {
        seen.add(fieldName);
        entries.push({ field: fieldName, owner: owner.trim() });
      }
    }
    return entries;
  }, [targetEntity, kind, principal?.principal_id]);

  const selectableFieldNames = React.useMemo<ReadonlyArray<string>>(() => {
    if (targetEntity) {
      if (entityLockedFields.length > 0) {
        return entityLockedFields.map((entry) => entry.field);
      }
      return intendedKindFields.map((f) => f.name);
    }
    return intendedKindFields.map((f) => f.name);
  }, [targetEntity, entityLockedFields, intendedKindFields]);

  const [fromPrincipal, setFromPrincipal] = React.useState<string>(
    DEFAULT_EXTERNAL_OWNER,
  );
  const [targetChoice, setTargetChoice] =
    React.useState<AuthorityTargetChoice>("transfer_marrow");
  const [selectAllFields, setSelectAllFields] = React.useState<boolean>(true);
  const [selectedFields, setSelectedFields] = React.useState<
    Record<string, boolean>
  >({});
  const [rationale, setRationale] = React.useState<string>("");
  const [submitting, setSubmitting] = React.useState<boolean>(false);
  const [fromError, setFromError] = React.useState<string | undefined>(
    undefined,
  );
  const [rationaleError, setRationaleError] = React.useState<
    string | undefined
  >(undefined);
  const [submitError, setSubmitError] = React.useState<string | null>(null);

  React.useEffect(() => {
    if (!open || !kind) {
      return;
    }
    const defaultFrom =
      (initialFromPrincipal && initialFromPrincipal.trim().length > 0
        ? initialFromPrincipal.trim()
        : undefined) ??
      entityLockedFields[0]?.owner ??
      DEFAULT_EXTERNAL_OWNER;

    const initialFieldSelection: Record<string, boolean> = {};
    for (const fieldName of selectableFieldNames) {
      initialFieldSelection[fieldName] = true;
    }

    setFromPrincipal(defaultFrom);
    setTargetChoice("transfer_marrow");
    setSelectAllFields(true);
    setSelectedFields(initialFieldSelection);
    setRationale("");
    setFromError(undefined);
    setRationaleError(undefined);
    setSubmitError(null);
  }, [
    open,
    kind,
    targetEntity,
    initialFromPrincipal,
    entityLockedFields,
    selectableFieldNames,
  ]);

  if (!open || !kind) {
    return null;
  }

  const filterEntries = equalsFilters ? Object.entries(equalsFilters) : [];
  const hasCurrentOperator = Boolean(
    principal?.principal_id && principal.principal_id.trim().length > 0,
  );

  const entityDisplayTitle = targetEntity
    ? (() => {
        const displayField = resolveDisplayField(kind, null, targetEntity);
        const raw =
          displayField === "entity_id"
            ? targetEntity.entity_id
            : (targetEntity.intended?.[displayField] ??
              targetEntity.observed?.[displayField] ??
              targetEntity.entity_id);
        return String(raw);
      })()
    : null;

  const ownerByField = new Map<string, string>();
  for (const item of entityLockedFields) {
    ownerByField.set(item.field, item.owner);
  }

  const handleToggleAllFields = (checked: boolean): void => {
    setSelectAllFields(checked);
    const next: Record<string, boolean> = {};
    for (const fieldName of selectableFieldNames) {
      next[fieldName] = checked;
    }
    setSelectedFields(next);
  };

  const handleToggleSingleField = (
    fieldName: string,
    checked: boolean,
  ): void => {
    const next = {
      ...selectedFields,
      [fieldName]: checked,
    };
    setSelectedFields(next);
    const allChecked =
      selectableFieldNames.length > 0 &&
      selectableFieldNames.every((name) => Boolean(next[name]));
    setSelectAllFields(allChecked);
  };

  const handleSubmit = async (
    event: React.FormEvent<HTMLFormElement>,
  ): Promise<void> => {
    event.preventDefault();
    setFromError(undefined);
    setRationaleError(undefined);
    setSubmitError(null);

    const trimmedFrom = fromPrincipal.trim();
    if (trimmedFrom.length === 0) {
      setFromError("From Principal requires a non-empty Principal ID.");
      return;
    }

    const trimmedRationale = rationale.trim();
    if (UTF8_ENCODER.encode(trimmedRationale).byteLength > 512) {
      setRationaleError("Rationale must not exceed 512 UTF-8 bytes.");
      return;
    }

    const chosenFields = selectableFieldNames.filter((name) =>
      Boolean(selectedFields[name]),
    );
    if (
      !selectAllFields &&
      selectableFieldNames.length > 0 &&
      chosenFields.length === 0
    ) {
      setSubmitError(
        "INVALID_REQUEST: Select at least one field or enable all fields.",
      );
      return;
    }

    const mode: "transfer" | "release" =
      targetChoice === "release" ? "release" : "transfer";
    const toPrincipal =
      mode === "release"
        ? undefined
        : targetChoice === "transfer_self" && principal?.principal_id
          ? principal.principal_id.trim()
          : MARROW_LOCAL_OWNER;

    const input: OwnershipCutoverInput = {
      kind_id: kind.kind_id,
      from_principal: trimmedFrom,
      plane: "intended",
      mode,
      ...(toPrincipal !== undefined ? { to_principal: toPrincipal } : {}),
      ...(targetEntity
        ? {
            entity_ids: [targetEntity.entity_id],
            ...(targetEntity.namespace_id
              ? { namespace_id: targetEntity.namespace_id }
              : {}),
          }
        : filterEntries.length > 0 && equalsFilters
          ? { equals_filters: { ...equalsFilters } }
          : {}),
      ...(!selectAllFields && chosenFields.length > 0
        ? { fields: chosenFields }
        : {}),
      ...(trimmedRationale.length > 0 ? { rationale: trimmedRationale } : {}),
    };

    setSubmitting(true);
    try {
      const response = await cutoverOwnership(input);
      onCutoverComplete(response);
      onClose();
    } catch (err: unknown) {
      if (err instanceof MarrowApiError) {
        setSubmitError(err.userMessage);
      } else if (err instanceof Error && err.message.trim().length > 0) {
        setSubmitError(err.message.trim());
      } else {
        setSubmitError(
          "API_ERROR: The server rejected the ownership cutover request. Check parameters and retry.",
        );
      }
    } finally {
      setSubmitting(false);
    }
  };

  const drawerTitle = targetEntity
    ? `Cut Over Entity Ownership`
    : `Cut Over ${kind.kind_id} Ownership`;
  const drawerSubtitle = targetEntity
    ? `${kind.kind_id} · ${targetEntity.entity_id} on main`
    : filterEntries.length > 0
      ? `${kind.kind_id} · ${filterEntries.length} active filter${filterEntries.length === 1 ? "" : "s"} on main`
      : `${kind.kind_id} · All matching Entities on main`;

  const targetSelectId = `${idPrefix}-authority-target`;
  const allFieldsCheckboxId = `${idPrefix}-all-fields`;

  return (
    <Drawer
      open={open}
      title={drawerTitle}
      subtitle={drawerSubtitle}
      onClose={onClose}
    >
      <form className="marrow-form-grid" onSubmit={handleSubmit} noValidate>
        <div className="marrow-cutover-scope" aria-label="Cutover scope">
          <div className="marrow-field-header">
            <span className="marrow-section-title">
              {targetEntity
                ? `Entity: ${entityDisplayTitle ?? targetEntity.entity_id}`
                : `Schema Kind: ${kind.kind_id}`}
            </span>
            <code className="marrow-code-uri">{kind.kind_id}</code>
          </div>
          {targetEntity ? (
            <div className="marrow-view-toolbar-group">
              <span className="marrow-muted-meta">Entity ID</span>
              <code className="marrow-code-uri">{targetEntity.entity_id}</code>
            </div>
          ) : filterEntries.length > 0 ? (
            <div className="marrow-view-toolbar-group">
              <span className="marrow-muted-meta">Equality Filters</span>
              {filterEntries.map(([fieldKey, val]) => (
                <span key={fieldKey} className="marrow-filter-chip">
                  {`eq.${fieldKey}=${String(val)}`}
                </span>
              ))}
            </div>
          ) : (
            <p className="marrow-muted-meta">
              Applies across all Entities of this Schema Kind on main owned by
              the source Principal.
            </p>
          )}
        </div>

        {submitError ? (
          <div className="marrow-witness-box" role="alert">
            <StatusDot status="error" label={submitError} mono />
          </div>
        ) : null}

        <Input
          id={`${idPrefix}-from-principal`}
          label="From Principal *"
          value={fromPrincipal}
          placeholder={DEFAULT_EXTERNAL_OWNER}
          disabled={submitting}
          mono
          hint="Current external owner in managed_fields to hand off."
          error={fromError}
          onChange={(event) => setFromPrincipal(event.target.value)}
        />

        <div className="marrow-form-row">
          <label htmlFor={targetSelectId} className="marrow-field__label">
            Authority Target
          </label>
          <select
            id={targetSelectId}
            aria-label="Authority Target"
            className="marrow-select"
            value={targetChoice}
            disabled={submitting}
            onChange={(event) => {
              const val = event.target.value as AuthorityTargetChoice;
              setTargetChoice(val);
            }}
          >
            <option value="transfer_marrow">
              Transfer to Marrow Operators (@marrow)
            </option>
            {hasCurrentOperator ? (
              <option value="transfer_self">
                Transfer to Current Operator
              </option>
            ) : null}
            <option value="release">Release Lock Rows</option>
          </select>
          <span className="marrow-muted-meta">
            {describeAuthorityTarget(targetChoice)}
          </span>
        </div>

        {selectableFieldNames.length > 0 ? (
          <div className="marrow-form-row">
            <div className="marrow-field-header">
              <span className="marrow-field__label">
                {targetEntity ? "Locked Intended Fields" : "Intended Fields"}
              </span>
              <label
                htmlFor={allFieldsCheckboxId}
                className="marrow-checkbox-row"
              >
                <input
                  id={allFieldsCheckboxId}
                  type="checkbox"
                  checked={selectAllFields}
                  disabled={submitting}
                  onChange={(event) =>
                    handleToggleAllFields(event.target.checked)
                  }
                />
                <span>
                  {targetEntity ? "All locked fields" : "All Intended fields"}
                </span>
              </label>
            </div>

            <div className="marrow-cutover-fields">
              {selectableFieldNames.map((fieldName) => {
                const fieldCheckboxId = `${idPrefix}-field-${fieldName}`;
                const fieldOwner = ownerByField.get(fieldName);
                return (
                  <div key={fieldName} className="marrow-cutover-field-item">
                    <label
                      htmlFor={fieldCheckboxId}
                      className="marrow-checkbox-row"
                    >
                      <input
                        id={fieldCheckboxId}
                        type="checkbox"
                        checked={Boolean(selectedFields[fieldName])}
                        disabled={submitting}
                        onChange={(event) =>
                          handleToggleSingleField(
                            fieldName,
                            event.target.checked,
                          )
                        }
                      />
                      <span className="marrow-mono">{fieldName}</span>
                    </label>
                    {fieldOwner ? (
                      <OwnerLock principalId={fieldOwner} />
                    ) : null}
                  </div>
                );
              })}
            </div>
          </div>
        ) : null}

        <Input
          id={`${idPrefix}-rationale`}
          label="Rationale (optional)"
          value={rationale}
          maxLength={512}
          disabled={submitting}
          placeholder="Record brownfield cutover ticket or reason"
          hint="Recorded in Provenance on main (<= 512 bytes)."
          error={rationaleError}
          onChange={(event) => setRationale(event.target.value)}
        />

        <div className="marrow-form-actions">
          <Button variant="secondary" onClick={onClose} disabled={submitting}>
            Cancel
          </Button>
          <Button variant="primary" type="submit" disabled={submitting}>
            {submitting ? "Executing..." : "Execute Cutover"}
          </Button>
        </div>
      </form>
    </Drawer>
  );
}
