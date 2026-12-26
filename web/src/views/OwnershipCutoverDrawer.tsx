import React from "react";
import {
  Button,
  Drawer,
  Input,
  OwnerLock,
  StatusDot,
} from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import { Label } from "@/components/ui/label";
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
import { describeNsotKind, formatShortId } from "../lib/nsotCatalog";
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
const SELECT_CLASS =
  "flex h-9 w-full rounded-lg border border-input bg-background px-3 py-1 text-sm text-foreground shadow-2xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50";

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

  const nsotMeta = describeNsotKind(kind);
  const drawerTitle = targetEntity
    ? `Cut Over ${nsotMeta.singular} Ownership`
    : `Cut Over ${nsotMeta.plural} Ownership`;
  const drawerSubtitle = targetEntity
    ? `${entityDisplayTitle ?? formatShortId(targetEntity.entity_id)} · Production`
    : filterEntries.length > 0
      ? `${nsotMeta.plural} · ${filterEntries.length} active filter${filterEntries.length === 1 ? "" : "s"}`
      : `All matching ${nsotMeta.plural} on Production`;

  const targetSelectId = `${idPrefix}-authority-target`;
  const allFieldsCheckboxId = `${idPrefix}-all-fields`;

  return (
    <Drawer
      open={open}
      title={drawerTitle}
      subtitle={drawerSubtitle}
      onClose={onClose}
    >
      <form className="space-y-5" onSubmit={handleSubmit} noValidate>
        <div
          className="space-y-2 rounded-xl border border-border bg-muted/20 p-3.5"
          aria-label="Cutover scope"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-sm font-semibold text-foreground">
              {targetEntity
                ? `${nsotMeta.singular}: ${entityDisplayTitle ?? targetEntity.entity_id}`
                : `${nsotMeta.plural}`}
            </span>
            <code className="marrow-code-uri rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-muted-foreground">
              {kind.kind_id}
            </code>
          </div>
          {targetEntity ? (
            <div className="flex items-center gap-2 text-xs text-muted-foreground">
              <span>Object ID</span>
              <code className="marrow-code-uri font-mono">
                {formatShortId(targetEntity.entity_id)}
              </code>
            </div>
          ) : filterEntries.length > 0 ? (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-xs text-muted-foreground">Filters:</span>
              {filterEntries.map(([fieldKey, val]) => (
                <Badge
                  key={fieldKey}
                  variant="secondary"
                  className="font-mono text-xs"
                >
                  {`eq.${fieldKey}=${String(val)}`}
                </Badge>
              ))}
            </div>
          ) : (
            <p className="text-xs text-muted-foreground">
              Applies across all objects of this type on Production owned by the
              source Principal.
            </p>
          )}
        </div>

        {submitError ? (
          <div
            className="marrow-witness-box rounded-xl border border-destructive/30 bg-destructive/5 p-3.5"
            role="alert"
          >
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

        <div className="space-y-2">
          <Label htmlFor={targetSelectId}>Authority Target</Label>
          <select
            id={targetSelectId}
            aria-label="Authority Target"
            className={SELECT_CLASS}
            value={targetChoice}
            disabled={submitting}
            onChange={(event) => {
              const val = event.target.value as AuthorityTargetChoice;
              setTargetChoice(val);
            }}
          >
            <option
              value="transfer_marrow"
              className="bg-popover text-popover-foreground"
            >
              Transfer to Marrow Operators (@marrow)
            </option>
            {hasCurrentOperator ? (
              <option
                value="transfer_self"
                className="bg-popover text-popover-foreground"
              >
                Transfer to Current Operator
              </option>
            ) : null}
            <option
              value="release"
              className="bg-popover text-popover-foreground"
            >
              Release Lock Rows
            </option>
          </select>
          <p className="text-xs text-muted-foreground">
            {describeAuthorityTarget(targetChoice)}
          </p>
        </div>

        {selectableFieldNames.length > 0 ? (
          <div className="space-y-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs font-medium text-foreground">
                {targetEntity ? "Locked Intended Fields" : "Intended Fields"}
              </span>
              <label
                htmlFor={allFieldsCheckboxId}
                className="inline-flex cursor-pointer items-center gap-2 text-xs font-medium text-muted-foreground"
              >
                <input
                  id={allFieldsCheckboxId}
                  type="checkbox"
                  className="size-3.5 rounded border-input accent-primary"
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

            <div className="max-h-52 divide-y divide-border overflow-y-auto rounded-xl border border-border">
              {selectableFieldNames.map((fieldName) => {
                const fieldCheckboxId = `${idPrefix}-field-${fieldName}`;
                const fieldOwner = ownerByField.get(fieldName);
                return (
                  <div
                    key={fieldName}
                    className="flex items-center justify-between gap-2 px-3 py-2"
                  >
                    <label
                      htmlFor={fieldCheckboxId}
                      className="inline-flex cursor-pointer items-center gap-2 text-xs text-foreground"
                    >
                      <input
                        id={fieldCheckboxId}
                        type="checkbox"
                        className="size-3.5 rounded border-input accent-primary"
                        checked={Boolean(selectedFields[fieldName])}
                        disabled={submitting}
                        onChange={(event) =>
                          handleToggleSingleField(
                            fieldName,
                            event.target.checked,
                          )
                        }
                      />
                      <span className="marrow-mono font-mono">{fieldName}</span>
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
          hint="Recorded in Provenance on Production (<= 512 bytes)."
          error={rationaleError}
          onChange={(event) => setRationale(event.target.value)}
        />

        <div className="flex items-center justify-end gap-2 border-t border-border pt-4">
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
