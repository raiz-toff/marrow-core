import { useId, useState, type ChangeEvent, type FormEvent } from "react";
import { Button, Drawer, Input, StatusDot } from "@marrow/ui-primitives";
import {
  Card,
  CardContent,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "cn";
import { exportBranchData, importBranchData } from "../api/client";
import { MarrowApiError } from "../api/errors";
import {
  DEFAULT_NAMESPACE_ID,
  type BranchRecord,
  type BulkDataFormat,
  type BulkExportResponse,
  type BulkImportResponse,
  type SchemaKindRecord,
} from "../api/types";
import { cleanBranchName, formatShortId } from "../lib/nsotCatalog";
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
const SELECT_CLASS =
  "flex h-9 w-full rounded-lg border border-input bg-background px-3 py-1 text-sm text-foreground shadow-2xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50";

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
  const resolvedExportKind =
    exportKind || defaultKindId || kinds[0]?.kind_id || "";
  const namespaceLabel =
    activeNamespaceId === DEFAULT_NAMESPACE_ID
      ? "default"
      : formatShortId(activeNamespaceId);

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
      title="Bulk Import & Export"
      subtitle={`${cleanBranchName(branch.name, branch.branch_id)} · Namespace ${namespaceLabel}`}
      onClose={onClose}
    >
      <div className="space-y-5">
        <div
          className="grid grid-cols-2 gap-1 rounded-lg bg-muted p-1"
          role="tablist"
          aria-label="Bulk data mode"
        >
          <button
            type="button"
            role="tab"
            className={cn(
              "h-8 rounded-md text-xs font-medium transition-colors",
              activeTab === "import"
                ? "bg-background text-foreground shadow-2xs"
                : "text-muted-foreground hover:text-foreground",
            )}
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
            className={cn(
              "h-8 rounded-md text-xs font-medium transition-colors",
              activeTab === "export"
                ? "bg-background text-foreground shadow-2xs"
                : "text-muted-foreground hover:text-foreground",
            )}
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
            className="space-y-4"
            onSubmit={(event) => {
              void handleImportSubmit(event);
            }}
          >
            {isMainBranch && (
              <div className="rounded-lg border border-border bg-muted/40 px-3.5 py-2.5 text-xs text-muted-foreground">
                Direct writes to main are blocked. Enter a new Branch name to
                stage imported rows.
              </div>
            )}

            <div className="grid grid-cols-2 gap-3 rounded-lg border border-border bg-muted/20 p-3 text-xs">
              <div>
                <p className="text-muted-foreground">Workspace</p>
                <p className="font-medium text-foreground">
                  {cleanBranchName(branch.name, branch.branch_id)}
                </p>
              </div>
              <div>
                <p className="text-muted-foreground">Namespace</p>
                <p className="font-medium text-foreground">{namespaceLabel}</p>
              </div>
            </div>

            <div className="space-y-2">
              <Label htmlFor={formatId}>Format</Label>
              <select
                id={formatId}
                className={SELECT_CLASS}
                value={importFormat}
                onChange={(event) =>
                  setImportFormat(event.target.value as BulkDataFormat)
                }
              >
                <option
                  value="yaml"
                  className="bg-popover text-popover-foreground"
                >
                  YAML
                </option>
                <option
                  value="ndjson"
                  className="bg-popover text-popover-foreground"
                >
                  NDJSON
                </option>
                <option
                  value="csv"
                  className="bg-popover text-popover-foreground"
                >
                  CSV
                </option>
              </select>
            </div>

            <div className="space-y-2">
              <Label htmlFor={kindId}>
                {importFormat === "csv"
                  ? "Object Type (Required)"
                  : "Object Type (Optional)"}
              </Label>
              <select
                id={kindId}
                className={SELECT_CLASS}
                value={importKind}
                onChange={(event) => setImportKind(event.target.value)}
              >
                <option
                  value=""
                  className="bg-popover text-popover-foreground"
                >
                  Detect from payload
                </option>
                {kinds.map((k) => (
                  <option
                    key={k.kind_id}
                    value={k.kind_id}
                    className="bg-popover text-popover-foreground"
                  >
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
              hint="Creates a staging Change Request from the active workspace."
              mono
              value={newBranchName}
              onChange={(event) => setNewBranchName(event.target.value)}
            />

            <div className="space-y-2">
              <Label htmlFor={fileId}>Upload File (Max 4 MiB)</Label>
              <input
                id={fileId}
                type="file"
                className="block w-full text-xs text-muted-foreground file:mr-3 file:rounded-md file:border file:border-input file:bg-secondary file:px-3 file:py-1.5 file:text-xs file:font-medium file:text-secondary-foreground hover:file:bg-secondary/80"
                accept=".yaml,.yml,.ndjson,.jsonl,.csv,.txt"
                onChange={(event) => {
                  void handleFileSelect(event);
                }}
              />
            </div>

            <div className="space-y-2">
              <Label htmlFor={payloadId}>
                Import Payload (Max 500 records)
              </Label>
              <Textarea
                id={payloadId}
                className="marrow-mono min-h-36 font-mono text-xs"
                rows={8}
                spellCheck={false}
                value={payload}
                onChange={(event) => setPayload(event.target.value)}
              />
            </div>

            <div className="flex justify-end border-t border-border pt-4">
              <Button type="submit" variant="primary" disabled={importing}>
                Stage Import
              </Button>
            </div>

            {importResult !== null && (
              <Card>
                <CardHeader className="border-b border-border py-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <CardTitle className="text-sm">Import Summary</CardTitle>
                    <StatusDot
                      status={importResult.errors.length > 0 ? "drift" : "ok"}
                      label={`${importResult.staged_count} staged · ${importResult.skipped_count} skipped`}
                      mono
                    />
                  </div>
                </CardHeader>
                <CardContent className="space-y-2 pt-3 text-xs">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-muted-foreground">Target Draft</span>
                    <span className="font-medium text-foreground">
                      {importResult.branch_name}
                    </span>
                  </div>
                  {importResult.errors.map((err, idx) => (
                    <div
                      key={`${err.index}-${err.code}-${idx}`}
                      className="rounded-md border border-destructive/20 bg-destructive/5 p-2"
                    >
                      <p className="marrow-mono font-mono font-medium text-destructive">
                        {`Row ${err.index} · ${err.code}`}
                      </p>
                      <p className="text-foreground">{err.message}</p>
                    </div>
                  ))}
                </CardContent>
              </Card>
            )}
          </form>
        ) : (
          <form
            className="space-y-4"
            onSubmit={(event) => {
              void handleExportSubmit(event);
            }}
          >
            <div className="grid grid-cols-2 gap-3 rounded-lg border border-border bg-muted/20 p-3 text-xs">
              <div>
                <p className="text-muted-foreground">Workspace</p>
                <p className="font-medium text-foreground">
                  {cleanBranchName(branch.name, branch.branch_id)}
                </p>
              </div>
              <div>
                <p className="text-muted-foreground">Namespace</p>
                <p className="font-medium text-foreground">{namespaceLabel}</p>
              </div>
            </div>

            <div className="space-y-2">
              <Label htmlFor={exportFormatId}>Format</Label>
              <select
                id={exportFormatId}
                className={SELECT_CLASS}
                value={exportFormat}
                onChange={(event) =>
                  setExportFormat(event.target.value as BulkDataFormat)
                }
              >
                <option
                  value="yaml"
                  className="bg-popover text-popover-foreground"
                >
                  YAML
                </option>
                <option
                  value="ndjson"
                  className="bg-popover text-popover-foreground"
                >
                  NDJSON
                </option>
                <option
                  value="csv"
                  className="bg-popover text-popover-foreground"
                >
                  CSV
                </option>
              </select>
            </div>

            <div className="space-y-2">
              <Label htmlFor={exportKindId}>Object Type</Label>
              <select
                id={exportKindId}
                className={SELECT_CLASS}
                value={resolvedExportKind}
                onChange={(event) => setExportKind(event.target.value)}
              >
                {kinds.length === 0 ? (
                  <option
                    value=""
                    className="bg-popover text-popover-foreground"
                  >
                    No Schema Kinds available
                  </option>
                ) : (
                  kinds.map((k) => (
                    <option
                      key={k.kind_id}
                      value={k.kind_id}
                      className="bg-popover text-popover-foreground"
                    >
                      {k.kind_id}
                    </option>
                  ))
                )}
              </select>
            </div>

            <p className="text-xs text-muted-foreground">
              Exports enforce sensitivity, secret_ref, and field_mask redaction.
            </p>

            <div className="flex justify-end border-t border-border pt-4">
              <Button type="submit" variant="primary" disabled={exporting}>
                Export Snapshot
              </Button>
            </div>

            {exportResult !== null && (
              <Card>
                <CardHeader className="border-b border-border py-3">
                  <div className="flex items-center justify-between gap-2">
                    <CardTitle className="marrow-mono font-mono text-xs">
                      {exportResult.filename}
                    </CardTitle>
                    <Button
                      type="button"
                      variant="secondary"
                      compact
                      onClick={handleDownloadExport}
                    >
                      Download File
                    </Button>
                  </div>
                </CardHeader>
                <CardContent className="pt-3">
                  <pre className="marrow-mono max-h-56 overflow-auto rounded-md border border-border bg-muted/30 p-3 font-mono text-xs text-foreground">
                    {exportResult.body}
                  </pre>
                </CardContent>
              </Card>
            )}
          </form>
        )}
      </div>
    </Drawer>
  );
}
