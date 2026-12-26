import { useId, useState, type ChangeEvent, type FormEvent } from "react";
import { Button, Drawer, Input, StatusDot } from "@marrow/ui-primitives";
import { exportBranchData, importBranchData } from "../api/client";
import { MarrowApiError } from "../api/errors";
import type {
  BranchRecord,
  BulkDataFormat,
  BulkExportResponse,
  BulkImportResponse,
  SchemaKindRecord,
} from "../api/types";
import { StatusBanner } from "../shell/StatusBanner";

export interface BulkDataDrawerProps {
  open: boolean;
  branch: BranchRecord;
  kinds: ReadonlyArray<SchemaKindRecord>;
  activeNamespaceId: string;
  defaultKindId?: string;
  onClose: () => void;
  onImported: (targetBranchId: number) => void;
}

const MAX_IMPORT_BYTES = 4 * 1024 * 1024;

export function BulkDataDrawer({
  open,
  branch,
  kinds,
  activeNamespaceId,
  defaultKindId = "",
  onClose,
  onImported,
}: BulkDataDrawerProps) {
  const formatId = useId();
  const kindId = useId();
  const fileId = useId();
  const payloadId = useId();
  const exportFormatId = useId();
  const exportKindId = useId();

  const [activeTab, setActiveTab] = useState<"import" | "export">("import");
  const [importFormat, setImportFormat] = useState<BulkDataFormat>("yaml");
  const [importKind, setImportKind] = useState<string>(defaultKindId);
  const [newBranchName, setNewBranchName] = useState<string>("");
  const [payload, setPayload] = useState<string>("");
  const [importing, setImporting] = useState<boolean>(false);
  const [importResult, setImportResult] = useState<BulkImportResponse | null>(
    null,
  );

  const [exportFormat, setExportFormat] = useState<BulkDataFormat>("yaml");
  const [exportKind, setExportKind] = useState<string>(
    defaultKindId || kinds[0]?.kind_id || "",
  );
  const [exporting, setExporting] = useState<boolean>(false);
  const [exportResult, setExportResult] = useState<BulkExportResponse | null>(
    null,
  );

  const [errorBanner, setErrorBanner] = useState<{
    code: string;
    message: string;
  } | null>(null);

  const isMainBranch = branch.branch_id === 0;
  const resolvedExportKind = exportKind || defaultKindId || kinds[0]?.kind_id || "";

  async function handleFileSelect(
    event: ChangeEvent<HTMLInputElement>,
  ): Promise<void> {
    const file = event.target.files?.[0];
    if (!file) {
      return;
    }
    if (file.size > MAX_IMPORT_BYTES) {
      setErrorBanner({
        code: "PAYLOAD_TOO_LARGE",
        message: "PAYLOAD_TOO_LARGE: Import file exceeds the 4 MiB limit.",
      });
      return;
    }
    setErrorBanner(null);
    const text = await file.text();
    setPayload(text);
    const lower = file.name.toLowerCase();
    if (lower.endsWith(".csv")) {
      setImportFormat("csv");
    } else if (lower.endsWith(".ndjson") || lower.endsWith(".jsonl")) {
      setImportFormat("ndjson");
    } else if (lower.endsWith(".yaml") || lower.endsWith(".yml")) {
      setImportFormat("yaml");
    }
  }

  async function handleImportSubmit(
    event: FormEvent<HTMLFormElement>,
  ): Promise<void> {
    event.preventDefault();
    if (importing) {
      return;
    }
    setErrorBanner(null);
    setImportResult(null);

    const trimmedBranchName = newBranchName.trim();
    if (isMainBranch && trimmedBranchName.length === 0) {
      setErrorBanner({
        code: "DIRECT_MAIN_WRITE_FORBIDDEN",
        message:
          "DIRECT_MAIN_WRITE_FORBIDDEN: Enter a new Branch name to stage imported rows.",
      });
      return;
    }
    if (importFormat === "csv" && importKind.trim().length === 0) {
      setErrorBanner({
        code: "KIND_REQUIRED",
        message: "KIND_REQUIRED: Select a Schema Kind for CSV imports.",
      });
      return;
    }
    if (payload.trim().length === 0) {
      setErrorBanner({
        code: "EMPTY_PAYLOAD",
        message: "EMPTY_PAYLOAD: Paste data or choose a file to import.",
      });
      return;
    }
    if (new TextEncoder().encode(payload).byteLength > MAX_IMPORT_BYTES) {
      setErrorBanner({
        code: "PAYLOAD_TOO_LARGE",
        message: "PAYLOAD_TOO_LARGE: Import payload exceeds the 4 MiB limit.",
      });
      return;
    }

    setImporting(true);
    try {
      const res = await importBranchData(branch.branch_id, {
        format: importFormat,
        ...(importKind.trim().length > 0 ? { kind: importKind.trim() } : {}),
        ...(activeNamespaceId.length > 0
          ? { namespace_id: activeNamespaceId }
          : {}),
        ...(trimmedBranchName.length > 0
          ? { create_branch_name: trimmedBranchName }
          : {}),
        payload,
      });
      setImportResult(res);
      if (res.staged_count > 0) {
        onImported(res.branch_id);
      }
    } catch (err) {
      if (err instanceof MarrowApiError) {
        setErrorBanner({ code: err.code, message: err.userMessage });
      } else {
        setErrorBanner({
          code: "IMPORT_FAILED",
          message: "IMPORT_FAILED: Bulk import failed. Check payload format.",
        });
      }
    } finally {
      setImporting(false);
    }
  }

  async function handleExportSubmit(
    event: FormEvent<HTMLFormElement>,
  ): Promise<void> {
    event.preventDefault();
    if (exporting) {
      return;
    }
    setErrorBanner(null);
    setExportResult(null);

    if (resolvedExportKind.length === 0) {
      setErrorBanner({
        code: "KIND_REQUIRED",
        message: "KIND_REQUIRED: Select a Schema Kind to export.",
      });
      return;
    }

    setExporting(true);
    try {
      const res = await exportBranchData(branch.branch_id, {
        kind: resolvedExportKind,
        format: exportFormat,
        namespaceId: activeNamespaceId,
      });
      setExportResult(res);
    } catch (err) {
      if (err instanceof MarrowApiError) {
        setErrorBanner({ code: err.code, message: err.userMessage });
      } else {
        setErrorBanner({
          code: "EXPORT_FAILED",
          message: "EXPORT_FAILED: Snapshot export failed. Retry request.",
        });
      }
    } finally {
      setExporting(false);
    }
  }

  function handleDownloadExport(): void {
    if (exportResult === null || typeof URL.createObjectURL !== "function") {
      return;
    }
    const blob = new Blob([exportResult.body], {
      type: exportResult.content_type,
    });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = exportResult.filename;
    document.body.appendChild(link);
    link.click();
    link.remove();
    URL.revokeObjectURL(url);
  }

  return (
    <Drawer
      open={open}
      title="Bulk Import and Export"
      subtitle={`${branch.name} (${branch.snapshot_id})`}
      onClose={onClose}
    >
      <div className="marrow-drawer-stack">
        <div
          className="marrow-bulk-tabs"
          role="tablist"
          aria-label="Bulk data mode"
        >
          <button
            type="button"
            role="tab"
            className="marrow-bulk-tab"
            aria-selected={activeTab === "import"}
            onClick={() => {
              setActiveTab("import");
              setErrorBanner(null);
            }}
          >
            Import
          </button>
          <button
            type="button"
            role="tab"
            className="marrow-bulk-tab"
            aria-selected={activeTab === "export"}
            onClick={() => {
              setActiveTab("export");
              setErrorBanner(null);
            }}
          >
            Export
          </button>
        </div>

        {errorBanner !== null && (
          <StatusBanner
            tone="error"
            code={errorBanner.code}
            message={errorBanner.message}
          />
        )}

        {activeTab === "import" ? (
          <form
            className="marrow-form-grid"
            onSubmit={(event) => {
              void handleImportSubmit(event);
            }}
          >
            {isMainBranch && (
              <div className="marrow-auth-notice">
                Direct writes to main are blocked. Enter a new Branch name to
                stage imported rows.
              </div>
            )}

            <div className="marrow-drawer-meta">
              <div className="marrow-meta-pair">
                <span className="marrow-meta-key">Source Branch</span>
                <span className="marrow-meta-val">{branch.name}</span>
              </div>
              <div className="marrow-meta-pair">
                <span className="marrow-meta-key">Namespace Scope</span>
                <span className="marrow-meta-val">{activeNamespaceId}</span>
              </div>
            </div>

            <div className="marrow-form-row">
              <label className="marrow-branch-label" htmlFor={formatId}>
                Format
              </label>
              <select
                id={formatId}
                className="marrow-select"
                value={importFormat}
                onChange={(event) =>
                  setImportFormat(event.target.value as BulkDataFormat)
                }
              >
                <option value="yaml">YAML</option>
                <option value="ndjson">NDJSON</option>
                <option value="csv">CSV</option>
              </select>
            </div>

            <div className="marrow-form-row">
              <label className="marrow-branch-label" htmlFor={kindId}>
                {importFormat === "csv"
                  ? "Schema Kind (Required)"
                  : "Schema Kind (Optional)"}
              </label>
              <select
                id={kindId}
                className="marrow-select"
                value={importKind}
                onChange={(event) => setImportKind(event.target.value)}
              >
                <option value="">Detect from payload</option>
                {kinds.map((k) => (
                  <option key={k.kind_id} value={k.kind_id}>
                    {k.kind_id}
                  </option>
                ))}
              </select>
            </div>

            <Input
              type="text"
              label={
                isMainBranch
                  ? "New Branch Name (Required)"
                  : "New Branch Name (Optional)"
              }
              hint="Creates a staging Branch from the active snapshot."
              mono
              value={newBranchName}
              onChange={(event) => setNewBranchName(event.target.value)}
            />

            <div className="marrow-form-row">
              <label className="marrow-branch-label" htmlFor={fileId}>
                Upload File (Max 4 MiB)
              </label>
              <input
                id={fileId}
                type="file"
                className="marrow-file-input"
                accept=".yaml,.yml,.ndjson,.jsonl,.csv,.txt"
                onChange={(event) => {
                  void handleFileSelect(event);
                }}
              />
            </div>

            <div className="marrow-form-row">
              <label className="marrow-branch-label" htmlFor={payloadId}>
                Import Payload (Max 500 records)
              </label>
              <textarea
                id={payloadId}
                className="marrow-bulk-textarea marrow-mono"
                rows={8}
                spellCheck={false}
                value={payload}
                onChange={(event) => setPayload(event.target.value)}
              />
            </div>

            <div className="marrow-form-actions">
              <Button type="submit" variant="primary" disabled={importing}>
                Stage Import
              </Button>
            </div>

            {importResult !== null && (
              <div className="marrow-plane-card">
                <div className="marrow-plane-header">
                  <span className="marrow-field-name">Import Summary</span>
                  <StatusDot
                    status={importResult.errors.length > 0 ? "drift" : "ok"}
                    label={`${importResult.staged_count} staged · ${importResult.skipped_count} skipped`}
                    mono
                  />
                </div>
                <div className="marrow-field-list">
                  <div className="marrow-field-row">
                    <span className="marrow-field-name">Target Branch</span>
                    <span className="marrow-field-value">
                      {`${importResult.branch_name} (${importResult.snapshot_id})`}
                    </span>
                  </div>
                  {importResult.errors.map((err, idx) => (
                    <div
                      key={`${err.index}-${err.code}-${idx}`}
                      className="marrow-field-row"
                    >
                      <span className="marrow-field-name">
                        {`Row ${err.index} · ${err.code}`}
                      </span>
                      <span className="marrow-field-value">{err.message}</span>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </form>
        ) : (
          <form
            className="marrow-form-grid"
            onSubmit={(event) => {
              void handleExportSubmit(event);
            }}
          >
            <div className="marrow-drawer-meta">
              <div className="marrow-meta-pair">
                <span className="marrow-meta-key">Branch Snapshot</span>
                <span className="marrow-meta-val">{branch.snapshot_id}</span>
              </div>
              <div className="marrow-meta-pair">
                <span className="marrow-meta-key">Namespace Scope</span>
                <span className="marrow-meta-val">{activeNamespaceId}</span>
              </div>
            </div>

            <div className="marrow-form-row">
              <label className="marrow-branch-label" htmlFor={exportFormatId}>
                Format
              </label>
              <select
                id={exportFormatId}
                className="marrow-select"
                value={exportFormat}
                onChange={(event) =>
                  setExportFormat(event.target.value as BulkDataFormat)
                }
              >
                <option value="yaml">YAML</option>
                <option value="ndjson">NDJSON</option>
                <option value="csv">CSV</option>
              </select>
            </div>

            <div className="marrow-form-row">
              <label className="marrow-branch-label" htmlFor={exportKindId}>
                Schema Kind
              </label>
              <select
                id={exportKindId}
                className="marrow-select"
                value={resolvedExportKind}
                onChange={(event) => setExportKind(event.target.value)}
              >
                {kinds.length === 0 ? (
                  <option value="">No Schema Kinds available</option>
                ) : (
                  kinds.map((k) => (
                    <option key={k.kind_id} value={k.kind_id}>
                      {k.kind_id}
                    </option>
                  ))
                )}
              </select>
            </div>

            <p className="marrow-muted-meta">
              Exports enforce sensitivity, secret_ref, and field_mask redaction.
            </p>

            <div className="marrow-form-actions">
              <Button type="submit" variant="primary" disabled={exporting}>
                Export Snapshot
              </Button>
            </div>

            {exportResult !== null && (
              <div className="marrow-plane-card">
                <div className="marrow-plane-header">
                  <span className="marrow-field-name">
                    {exportResult.filename}
                  </span>
                  <Button
                    type="button"
                    variant="secondary"
                    compact
                    onClick={handleDownloadExport}
                  >
                    Download File
                  </Button>
                </div>
                <pre className="marrow-bulk-preview marrow-mono">
                  {exportResult.body}
                </pre>
              </div>
            )}
          </form>
        )}
      </div>
    </Drawer>
  );
}
