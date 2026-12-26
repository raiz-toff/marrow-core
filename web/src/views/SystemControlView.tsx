import React, { useEffect, useId, useMemo, useState } from "react";
import {
  IconArrowLeft,
  IconDownload,
  IconFileImport,
  IconPuzzle,
  IconShieldLock,
} from "@tabler/icons-react";
import { Button, OwnerLock, StatusDot } from "@marrow/ui-primitives";
import { Badge } from "@/components/ui/badge";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Label } from "@/components/ui/label";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { exportUserPreferences, listSchemaUpgrades } from "../api/client";
import { MarrowApiError } from "../api/errors";
import {
  DEFAULT_NAMESPACE_ID,
  type BootstrapPlugin,
  type BranchRecord,
  type ColorScheme,
  type SchemaUpgradeRecord,
  type ThemeDensity,
  type UIBootstrapPayload,
  type UserPreferencesPayload,
} from "../api/types";
import { cleanBranchName, formatShortId } from "../lib/nsotCatalog";
import { StatusBanner } from "../shell/StatusBanner";

export type SettingsSectionId =
  | "all"
  | "general"
  | "appearance"
  | "packs"
  | "extensions"
  | `ext:${string}`;

export interface SystemControlViewProps {
  branch: BranchRecord;
  bootstrap: UIBootstrapPayload | null;
  preferences: UserPreferencesPayload;
  activeNamespaceId: string;
  activeSection?: SettingsSectionId;
  onSelectSection?: (section: SettingsSectionId) => void;
  onOpenBulkData?: () => void;
  renderExtensionWorkspace?: (plugin: BootstrapPlugin) => React.ReactNode;
  onUpdatePreferences: (next: UserPreferencesPayload) => Promise<void> | void;
  onOpenAclDrawer: () => void;
  onBack: () => void;
  onError: (err: unknown) => void;
}

interface SlotTieGroup {
  key: string;
  slotId: string;
  targetKind: string;
  candidates: string[];
}

const SELECT_CLASS =
  "flex h-9 w-full rounded-lg border border-input bg-background px-3 py-1 text-sm text-foreground shadow-2xs transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50";

function collectSlotTies(
  bootstrap: UIBootstrapPayload | null,
): ReadonlyArray<SlotTieGroup> {
  const buckets = new Map<string, SlotTieGroup>();
  for (const plugin of bootstrap?.plugins ?? []) {
    if (plugin.tier !== "declarative_worker") {
      continue;
    }
    for (const slot of plugin.slots) {
      const targets =
        slot.target_kinds && slot.target_kinds.length > 0
          ? slot.target_kinds
          : ["*"];
      for (const targetKind of targets) {
        const key = `${slot.slot_id}::${targetKind}`;
        const existing = buckets.get(key);
        if (existing) {
          if (!existing.candidates.includes(plugin.id)) {
            existing.candidates.push(plugin.id);
          }
        } else {
          buckets.set(key, {
            key,
            slotId: slot.slot_id,
            targetKind,
            candidates: [plugin.id],
          });
        }
      }
    }
  }
  return Array.from(buckets.values()).filter((g) => g.candidates.length >= 2);
}

export function formatPluginDisplayTitle(plugin: BootstrapPlugin): string {
  const fullPageLabel = plugin.slots.find(
    (s) => s.slot_id === "app.full_page" && s.label,
  )?.label;
  if (fullPageLabel && fullPageLabel.trim().length > 0) {
    return fullPageLabel.trim();
  }
  const anySlotLabel = plugin.slots.find(
    (s) => s.label && s.label.trim().length > 0,
  )?.label;
  if (anySlotLabel && anySlotLabel.trim().length > 0) {
    return anySlotLabel.trim();
  }
  const tail = plugin.id.split("/").pop() ?? plugin.id;
  return tail
    .split(/[-_.]+/)
    .filter((w) => w.length > 0)
    .map((w) => `${(w[0] ?? "").toUpperCase()}${w.slice(1)}`)
    .join(" ");
}

export function SystemControlView({
  branch,
  bootstrap,
  preferences,
  activeNamespaceId,
  activeSection,
  onSelectSection,
  onOpenBulkData,
  renderExtensionWorkspace,
  onUpdatePreferences,
  onOpenAclDrawer,
  onBack,
  onError,
}: SystemControlViewProps) {
  const themeSelectId = useId();
  const schemeSelectId = useId();
  const densitySelectId = useId();

  const [exportPreview, setExportPreview] = useState<{
    filename: string;
    body: string;
  } | null>(null);
  const [exporting, setExporting] = useState<boolean>(false);
  const [notice, setNotice] = useState<{ code: string; message: string } | null>(
    null,
  );
  const [upgrades, setUpgrades] = useState<ReadonlyArray<SchemaUpgradeRecord>>(
    [],
  );

  useEffect(() => {
    let cancelled = false;
    const ac = new AbortController();
    void listSchemaUpgrades({ signal: ac.signal })
      .then((res) => {
        if (!cancelled) {
          setUpgrades(res.items);
        }
      })
      .catch(() => {
        if (!cancelled) {
          setUpgrades([]);
        }
      });
    return () => {
      cancelled = true;
      ac.abort();
    };
  }, []);

  const section: SettingsSectionId = activeSection ?? "all";
  const themeLocked = Boolean(
    bootstrap?.locked_views?.theme || bootstrap?.theme.locked,
  );
  const themes = bootstrap?.themes ?? [];
  const packs = bootstrap?.packs ?? [];
  const plugins = bootstrap?.plugins ?? [];
  const disabled = bootstrap?.disabled ?? [];
  const lockedKinds = Object.entries(
    bootstrap?.locked_views?.kinds ?? {},
  ).filter(([, locked]) => locked);
  const slotTies = useMemo(() => collectSlotTies(bootstrap), [bootstrap]);

  const selectedExtensionId = section.startsWith("ext:")
    ? section.slice(4)
    : null;
  const selectedPlugin = useMemo(
    () =>
      selectedExtensionId !== null
        ? (plugins.find((p) => p.id === selectedExtensionId) ?? null)
        : null,
    [plugins, selectedExtensionId],
  );

  const namespaceLabel =
    activeNamespaceId === DEFAULT_NAMESPACE_ID
      ? "default"
      : formatShortId(activeNamespaceId);
  const workspaceLabel = cleanBranchName(branch.name, branch.branch_id);

  const showAll = section === "all";
  const showGeneral = showAll || section === "general";
  const showAppearance = showAll || section === "appearance";
  const showPacks = showAll || section === "packs";
  const showExtensions = showAll || section === "extensions";

  const headingTitle =
    selectedPlugin !== null
      ? formatPluginDisplayTitle(selectedPlugin)
      : section === "general"
        ? "General Settings"
        : section === "appearance"
          ? "Appearance & Views"
          : section === "packs"
            ? "Schema Packs & Upgrades"
            : section === "extensions"
              ? "Installed Extensions"
              : "Extensions & Settings";

  const headingSubtitle =
    selectedPlugin !== null
      ? `Extension sub-page for ${selectedPlugin.id}@${selectedPlugin.version}. Configure capabilities, slot bindings, and run extension controls.`
      : section === "general"
        ? "Manage workspace scope, active branch safety rules, access policy, and bulk data staging."
        : section === "appearance"
          ? "Configure theme packs, light or dark color scheme, density, and declarative YAML view exports."
          : section === "packs"
            ? "Inspect registered marrow.pack/v1 network model bundles and active schema migration rollouts."
            : section === "extensions"
              ? "Manage installed UI extensions, Tier A slot tie-breakers, and signature verification status."
              : "Configure personal appearance, inspect installed network model packs and UI extensions, and review schema upgrades.";

  async function handleExport(target: "views" | "theme"): Promise<void> {
    if (exporting) {
      return;
    }
    setExporting(true);
    setNotice(null);
    try {
      const res = await exportUserPreferences(target);
      setExportPreview(res);
      setNotice({
        code: "EXPORT_READY",
        message: `EXPORT_READY: Generated ${res.filename} for GitOps promotion.`,
      });
    } catch (err) {
      if (err instanceof MarrowApiError) {
        onError(err);
      } else {
        setNotice({
          code: "EXPORT_FAILED",
          message: "EXPORT_FAILED: Could not export preferences YAML.",
        });
      }
    } finally {
      setExporting(false);
    }
  }

  function handleDownloadYaml(): void {
    if (exportPreview === null || typeof URL.createObjectURL !== "function") {
      return;
    }
    const blob = new Blob([exportPreview.body], { type: "application/yaml" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = exportPreview.filename;
    document.body.appendChild(link);
    link.click();
    link.remove();
    URL.revokeObjectURL(url);
  }

  return (
    <section
      className="space-y-6"
      aria-label="System and Extensions Control View"
    >
      {/* Page Header */}
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <h1 className="text-2xl font-semibold tracking-tight text-foreground">
              {headingTitle}
            </h1>
            <Badge variant="secondary">{`Namespace · ${namespaceLabel}`}</Badge>
            <Badge variant="outline">{workspaceLabel}</Badge>
          </div>
          <p className="text-sm text-muted-foreground">{headingSubtitle}</p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {onOpenBulkData ? (
            <Button variant="secondary" compact onClick={onOpenBulkData}>
              <IconFileImport
                stroke={1.6}
                className="size-3.5"
                aria-hidden="true"
              />
              <span>Bulk Import / Export</span>
            </Button>
          ) : null}
          <Button variant="secondary" compact onClick={onOpenAclDrawer}>
            <IconShieldLock
              stroke={1.6}
              className="size-3.5"
              aria-hidden="true"
            />
            <span>Effective ACL</span>
          </Button>
          <Button variant="ghost" compact onClick={onBack}>
            <IconArrowLeft
              stroke={1.6}
              className="size-3.5"
              aria-hidden="true"
            />
            <span>Back to Inventory</span>
          </Button>
        </div>
      </div>

      {notice !== null && (
        <StatusBanner
          tone={notice.code === "EXPORT_READY" ? "ok" : "error"}
          code={notice.code}
          message={notice.message}
        />
      )}

      {/* Dedicated Per-Extension Settings Sub-Page */}
      {selectedPlugin !== null && (
        <div className="space-y-6">
          <Card>
            <CardHeader className="border-b border-border pb-4">
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="space-y-0.5">
                  <CardTitle className="flex items-center gap-2">
                    <IconPuzzle
                      stroke={1.7}
                      className="size-4 text-muted-foreground"
                      aria-hidden="true"
                    />
                    <span>{formatPluginDisplayTitle(selectedPlugin)}</span>
                  </CardTitle>
                  <CardDescription className="marrow-mono font-mono text-xs">
                    {`${selectedPlugin.id}@${selectedPlugin.version} · ${selectedPlugin.tier} · ${selectedPlugin.profile}`}
                  </CardDescription>
                </div>
                <StatusDot status="ok" label="Verified & active" />
              </div>
            </CardHeader>
            <CardContent className="space-y-4 pt-4">
              <div className="space-y-2">
                <span className="text-xs font-semibold text-muted-foreground">
                  Registered UI Slots &amp; Target Kinds
                </span>
                {selectedPlugin.slots.length === 0 ? (
                  <p className="text-sm text-muted-foreground">
                    This extension registers no visual slots.
                  </p>
                ) : (
                  <div className="divide-y divide-border rounded-lg border border-border px-3">
                    {selectedPlugin.slots.map((slot, idx) => (
                      <div
                        key={`${slot.slot_id}-${idx}`}
                        className="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs"
                      >
                        <div className="flex items-center gap-2">
                          <Badge variant="secondary" className="font-mono">
                            {slot.slot_id}
                          </Badge>
                          {slot.label ? (
                            <span className="font-medium text-foreground">
                              {slot.label}
                            </span>
                          ) : null}
                        </div>
                        <span className="marrow-mono font-mono text-muted-foreground">
                          {slot.target_kinds && slot.target_kinds.length > 0
                            ? slot.target_kinds.join(", ")
                            : "All kinds"}
                        </span>
                      </div>
                    ))}
                  </div>
                )}
              </div>

              {onSelectSection ? (
                <div className="flex items-center justify-end border-t border-border pt-3">
                  <Button
                    type="button"
                    variant="ghost"
                    compact
                    onClick={() => onSelectSection("extensions")}
                  >
                    All Installed Extensions
                  </Button>
                </div>
              ) : null}
            </CardContent>
          </Card>

          {renderExtensionWorkspace ? (
            <div className="space-y-3">
              {renderExtensionWorkspace(selectedPlugin)}
            </div>
          ) : null}
        </div>
      )}

      {/* General Settings Overview Card (when activeSection === "general") */}
      {!showAll && showGeneral && (
        <Card>
          <CardHeader className="border-b border-border pb-4">
            <CardTitle>Workspace &amp; Namespace Configuration</CardTitle>
            <CardDescription>
              Active isolation boundary, branch protection baseline, and quick
              access to governance drawers.
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 pt-5 sm:grid-cols-3">
            <div className="rounded-lg border border-border p-3.5">
              <div className="text-xs font-medium text-muted-foreground">
                Active Namespace
              </div>
              <div className="mt-1 font-mono text-sm font-semibold text-foreground">
                {namespaceLabel}
              </div>
              <p className="mt-1 text-xs text-muted-foreground">
                Scopes all entity reads, uniqueness slots, and access rules.
              </p>
            </div>
            <div className="rounded-lg border border-border p-3.5">
              <div className="text-xs font-medium text-muted-foreground">
                Active Branch Context
              </div>
              <div className="mt-1 font-mono text-sm font-semibold text-foreground">
                {`${workspaceLabel} (${branch.snapshot_id})`}
              </div>
              <p className="mt-1 text-xs text-muted-foreground">
                Direct writes to main are blocked; mutations stage on branches.
              </p>
            </div>
            <div className="rounded-lg border border-border p-3.5">
              <div className="text-xs font-medium text-muted-foreground">
                Installed Bundles
              </div>
              <div className="mt-1 font-mono text-sm font-semibold text-foreground">
                {`${packs.length} packs · ${plugins.length} extensions`}
              </div>
              <p className="mt-1 text-xs text-muted-foreground">
                Verified against Ed25519 lockfile digests at startup.
              </p>
            </div>
          </CardContent>
        </Card>
      )}

      {/* Appearance & 3-Layer UI Cascade */}
      {showAppearance && (
        <Card>
          <CardHeader className="border-b border-border pb-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="space-y-1">
                <CardTitle>Appearance &amp; Personal Preferences</CardTitle>
                <CardDescription>
                  Personal overrides layer cleanly above workspace defaults and
                  model pack hints.
                </CardDescription>
              </div>
              {themeLocked ? (
                <OwnerLock principalId="policy (locked)" />
              ) : (
                <StatusDot status="ok" label="Personal layer active" />
              )}
            </div>
          </CardHeader>

          <CardContent className="space-y-5 pt-5">
            <div className="grid gap-4 sm:grid-cols-3">
              <div className="space-y-2">
                <Label htmlFor={themeSelectId}>Theme Pack</Label>
                <select
                  id={themeSelectId}
                  className={SELECT_CLASS}
                  disabled={themeLocked}
                  value={preferences.theme_id ?? ""}
                  onChange={(event) => {
                    const themeId = event.target.value;
                    const chosen = themes.find((t) => t.id === themeId);
                    void onUpdatePreferences({
                      ...preferences,
                      theme_id: themeId.length > 0 ? themeId : undefined,
                      ...(chosen
                        ? {
                            color_scheme: chosen.color_scheme,
                            density: chosen.density,
                          }
                        : {}),
                    });
                  }}
                >
                  <option
                    value=""
                    className="bg-popover text-popover-foreground"
                  >
                    Workspace Default
                  </option>
                  {themes.map((t) => (
                    <option
                      key={`${t.id}:${t.name}`}
                      value={t.id}
                      className="bg-popover text-popover-foreground"
                    >
                      {`${t.name} (${t.id}@${t.version})`}
                    </option>
                  ))}
                </select>
              </div>

              <div className="space-y-2">
                <Label htmlFor={schemeSelectId}>Color Scheme</Label>
                <select
                  id={schemeSelectId}
                  className={SELECT_CLASS}
                  disabled={themeLocked}
                  value={
                    preferences.color_scheme ??
                    (bootstrap?.theme.color_scheme === "dark"
                      ? "dark"
                      : "light")
                  }
                  onChange={(event) => {
                    void onUpdatePreferences({
                      ...preferences,
                      color_scheme: event.target.value as ColorScheme,
                    });
                  }}
                >
                  <option
                    value="light"
                    className="bg-popover text-popover-foreground"
                  >
                    Light
                  </option>
                  <option
                    value="dark"
                    className="bg-popover text-popover-foreground"
                  >
                    Dark
                  </option>
                </select>
              </div>

              <div className="space-y-2">
                <Label htmlFor={densitySelectId}>Density</Label>
                <select
                  id={densitySelectId}
                  className={SELECT_CLASS}
                  disabled={themeLocked}
                  value={
                    preferences.density ??
                    (bootstrap?.theme.density === "compact"
                      ? "compact"
                      : "default")
                  }
                  onChange={(event) => {
                    void onUpdatePreferences({
                      ...preferences,
                      density: event.target.value as ThemeDensity,
                    });
                  }}
                >
                  <option
                    value="default"
                    className="bg-popover text-popover-foreground"
                  >
                    Default
                  </option>
                  <option
                    value="compact"
                    className="bg-popover text-popover-foreground"
                  >
                    Compact
                  </option>
                </select>
              </div>
            </div>

            <div className="flex flex-wrap items-center justify-between gap-3 border-t border-border pt-4">
              <p className="text-xs text-muted-foreground">
                Export personal layout or theme tokens as declarative YAML for
                workspace promotion.
              </p>
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  type="button"
                  variant="secondary"
                  compact
                  disabled={exporting}
                  onClick={() => {
                    void handleExport("views");
                  }}
                >
                  Export as views.yaml
                </Button>
                <Button
                  type="button"
                  variant="ghost"
                  compact
                  disabled={exporting}
                  onClick={() => {
                    void handleExport("theme");
                  }}
                >
                  Export as theme.yaml
                </Button>
              </div>
            </div>

            {exportPreview !== null && (
              <div className="space-y-2.5 rounded-lg border border-border bg-muted/30 p-4">
                <div className="flex items-center justify-between gap-2">
                  <span className="marrow-mono font-mono text-xs font-semibold text-foreground">
                    {exportPreview.filename}
                  </span>
                  <Button
                    type="button"
                    variant="secondary"
                    compact
                    onClick={handleDownloadYaml}
                  >
                    <IconDownload
                      stroke={1.6}
                      className="size-3.5"
                      aria-hidden="true"
                    />
                    <span>Download YAML</span>
                  </Button>
                </div>
                <pre className="marrow-mono max-h-56 overflow-auto rounded-md border border-border bg-background p-3 font-mono text-xs text-foreground">
                  {exportPreview.body}
                </pre>
              </div>
            )}

            {lockedKinds.length > 0 && (
              <div className="flex flex-wrap items-center gap-2 border-t border-border pt-3 text-xs">
                <span className="font-medium text-muted-foreground">
                  Policy-Locked Views:
                </span>
                {lockedKinds.map(([kindId]) => (
                  <Badge
                    key={kindId}
                    variant="outline"
                    className="font-mono text-xs"
                  >
                    {kindId}
                  </Badge>
                ))}
              </div>
            )}
          </CardContent>
        </Card>
      )}

      {/* Schema Packs & Extensions Cards */}
      {(showPacks || showExtensions) && (
        <div className="grid gap-6 lg:grid-cols-2">
          {showPacks && (
            <Card>
              <CardHeader className="border-b border-border pb-4">
                <div className="flex items-center justify-between gap-2">
                  <div className="space-y-0.5">
                    <CardTitle>Active Network Model Packs</CardTitle>
                    <CardDescription>
                      Registered schema bundles providing DCIM, IPAM, and
                      routing types.
                    </CardDescription>
                  </div>
                  <Badge variant="secondary" className="font-mono">
                    {packs.length}
                  </Badge>
                </div>
              </CardHeader>
              <CardContent className="pt-4">
                {packs.length === 0 ? (
                  <p className="text-sm text-muted-foreground">
                    No active Schema Packs are registered.
                  </p>
                ) : (
                  <div className="divide-y divide-border">
                    {packs.map((pack) => (
                      <div
                        key={`${pack.id}@${pack.version}`}
                        className="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0"
                      >
                        <span className="marrow-mono font-mono text-sm font-medium text-foreground">
                          {`${pack.id}@${pack.version}`}
                        </span>
                        <Badge variant="outline">{pack.source}</Badge>
                      </div>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          {showExtensions && (
            <Card>
              <CardHeader className="border-b border-border pb-4">
                <div className="flex items-center justify-between gap-2">
                  <div className="space-y-0.5">
                    <CardTitle>Installed UI Extensions</CardTitle>
                    <CardDescription>
                      Sandboxed worker cards and interactive webviews mounted in
                      the shell.
                    </CardDescription>
                  </div>
                  <Badge variant="secondary" className="font-mono">
                    {plugins.length}
                  </Badge>
                </div>
              </CardHeader>
              <CardContent className="pt-4">
                {plugins.length === 0 ? (
                  <p className="text-sm text-muted-foreground">
                    No UI Plugins are active. Host views run standalone.
                  </p>
                ) : (
                  <div className="divide-y divide-border">
                    {plugins.map((plugin) => (
                      <div
                        key={`${plugin.id}@${plugin.version}`}
                        className="space-y-1.5 py-3 first:pt-0 last:pb-0"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="marrow-mono font-mono text-sm font-medium text-foreground">
                            {`${plugin.id}@${plugin.version}`}
                          </span>
                          <div className="flex items-center gap-2">
                            <Badge
                              variant="outline"
                              className="font-mono text-xs"
                            >
                              {`${plugin.tier} · ${plugin.profile}`}
                            </Badge>
                            {onSelectSection ? (
                              <Button
                                type="button"
                                variant="secondary"
                                compact
                                onClick={() =>
                                  onSelectSection(`ext:${plugin.id}`)
                                }
                              >
                                Configure
                              </Button>
                            ) : null}
                          </div>
                        </div>
                        <p className="text-xs text-muted-foreground">
                          {`Mounts: ${plugin.slots.map((s) => s.slot_id).join(", ") || "No slots"}`}
                        </p>
                      </div>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          {showExtensions && (
            <Card>
              <CardHeader className="border-b border-border pb-4">
                <div className="flex items-center justify-between gap-2">
                  <div className="space-y-0.5">
                    <CardTitle>Extension Slot Priority</CardTitle>
                    <CardDescription>
                      Choose the preferred worker extension when multiple
                      plugins target the same slot.
                    </CardDescription>
                  </div>
                  <Badge variant="outline" className="font-mono">
                    {`${slotTies.length} ties`}
                  </Badge>
                </div>
              </CardHeader>
              <CardContent className="pt-4">
                {slotTies.length === 0 ? (
                  <p className="text-sm text-muted-foreground">
                    No competing Tier A plugins share a slot target.
                  </p>
                ) : (
                  <div className="space-y-4">
                    {slotTies.map((group) => (
                      <div key={group.key} className="space-y-2">
                        <Label
                          htmlFor={group.key}
                          className="marrow-mono font-mono text-xs"
                        >
                          {`${group.slotId} · ${group.targetKind}`}
                        </Label>
                        <select
                          id={group.key}
                          className={SELECT_CLASS}
                          value={
                            preferences.slot_winners?.[group.key] ??
                            group.candidates[0]!
                          }
                          onChange={(event) => {
                            void onUpdatePreferences({
                              ...preferences,
                              slot_winners: {
                                ...(preferences.slot_winners ?? {}),
                                [group.key]: event.target.value,
                              },
                            });
                          }}
                        >
                          {group.candidates.map((pluginId) => (
                            <option
                              key={pluginId}
                              value={pluginId}
                              className="bg-popover text-popover-foreground"
                            >
                              {pluginId}
                            </option>
                          ))}
                        </select>
                      </div>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>
          )}

          {(showExtensions || showPacks) && (
            <Card>
              <CardHeader className="border-b border-border pb-4">
                <div className="flex items-center justify-between gap-2">
                  <div className="space-y-0.5">
                    <CardTitle>Disabled Overlays</CardTitle>
                    <CardDescription>
                      Packs, themes, or extensions rejected by signature or
                      policy checks.
                    </CardDescription>
                  </div>
                  <StatusDot
                    status={disabled.length > 0 ? "error" : "ok"}
                    label={
                      disabled.length > 0
                        ? `${disabled.length} disabled`
                        : "All active"
                    }
                  />
                </div>
              </CardHeader>
              <CardContent className="pt-4">
                {disabled.length === 0 ? (
                  <p className="text-sm text-muted-foreground">
                    No disabled packs, plugins, or themes exist.
                  </p>
                ) : (
                  <div className="divide-y divide-border">
                    {disabled.map((entry, idx) => (
                      <div
                        key={`${entry.kind}-${entry.id}-${idx}`}
                        className="space-y-1 py-3 first:pt-0 last:pb-0"
                      >
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <span className="marrow-mono font-mono text-sm font-medium text-foreground">
                            {`${entry.kind}: ${entry.id}`}
                          </span>
                          <StatusDot status="error" label={entry.reason} mono />
                        </div>
                        <p className="text-xs text-muted-foreground">
                          {entry.source}
                        </p>
                      </div>
                    ))}
                  </div>
                )}
              </CardContent>
            </Card>
          )}
        </div>
      )}

      {/* Schema Upgrades */}
      {showPacks && (
        <Card>
          <CardHeader className="border-b border-border pb-4">
            <div className="flex items-center justify-between gap-2">
              <div className="space-y-0.5">
                <CardTitle>Schema Upgrades</CardTitle>
                <CardDescription>
                  Active migration bundle rollouts and constraint check status.
                </CardDescription>
              </div>
              <StatusDot
                status={
                  upgrades.some((u) => u.pending_violations_count > 0)
                    ? "error"
                    : upgrades.length > 0
                      ? "ok"
                      : "muted"
                }
                label={
                  upgrades.length > 0 ? `${upgrades.length} tracked` : "Empty"
                }
              />
            </div>
          </CardHeader>
          <CardContent className="pt-4">
            {upgrades.length === 0 ? (
              <p className="text-sm text-muted-foreground">
                No schema upgrades exist.
              </p>
            ) : (
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead>Upgrade</TableHead>
                    <TableHead>Bundles</TableHead>
                    <TableHead>Status</TableHead>
                    <TableHead>Violations</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {upgrades.map((u) => (
                    <TableRow key={u.upgrade_id}>
                      <TableCell className="marrow-mono font-mono text-xs">
                        {u.upgrade_id}
                      </TableCell>
                      <TableCell className="marrow-mono font-mono text-xs">
                        {`${u.from_bundle_id} -> ${u.to_bundle_id}`}
                      </TableCell>
                      <TableCell>
                        <StatusDot
                          status={
                            u.pending_violations_count > 0
                              ? "error"
                              : u.status === "completed" ||
                                  u.status === "cutover"
                                ? "ok"
                                : "drift"
                          }
                          label={u.status}
                        />
                      </TableCell>
                      <TableCell className="marrow-mono font-mono text-xs">
                        <div>{u.pending_violations_count}</div>
                        {u.violations?.map((v) => (
                          <div
                            key={v.violation_id}
                            className="text-xs text-muted-foreground"
                          >
                            {`${v.entity_id} · ${v.field_or_relation} · ${v.error_code}`}
                          </div>
                        ))}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </CardContent>
        </Card>
      )}
    </section>
  );
}
