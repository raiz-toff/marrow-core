import { useEffect, useId, useMemo, useState } from "react";
import { Button, OwnerLock, StatusDot } from "@marrow/ui-primitives";
import { exportUserPreferences, listSchemaUpgrades } from "../api/client";
import { MarrowApiError } from "../api/errors";
import type {
  BranchRecord,
  ColorScheme,
  SchemaUpgradeRecord,
  ThemeDensity,
  UIBootstrapPayload,
  UserPreferencesPayload,
} from "../api/types";
import { StatusBanner } from "../shell/StatusBanner";

export interface SystemControlViewProps {
  branch: BranchRecord;
  bootstrap: UIBootstrapPayload | null;
  preferences: UserPreferencesPayload;
  activeNamespaceId: string;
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

export function SystemControlView({
  branch,
  bootstrap,
  preferences,
  activeNamespaceId,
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

  const themeLocked = Boolean(
    bootstrap?.locked_views?.theme || bootstrap?.theme.locked,
  );
  const themes = bootstrap?.themes ?? [];
  const packs = bootstrap?.packs ?? [];
  const plugins = bootstrap?.plugins ?? [];
  const disabled = bootstrap?.disabled ?? [];
  const lockedKinds = Object.entries(bootstrap?.locked_views?.kinds ?? {}).filter(
    ([, locked]) => locked,
  );
  const slotTies = useMemo(() => collectSlotTies(bootstrap), [bootstrap]);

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
      className="marrow-view-pane"
      aria-label="System and Extensions Control View"
    >
      <div className="marrow-view-header">
        <div className="marrow-view-title-group">
          <h1 className="marrow-view-title">System and Extensions</h1>
          <span className="marrow-view-meta">
            {`/@${branch.name}/system · ${activeNamespaceId}`}
          </span>
        </div>
        <div className="marrow-inline-chips">
          <Button variant="secondary" compact onClick={onOpenAclDrawer}>
            Effective ACL
          </Button>
          <Button variant="ghost" compact onClick={onBack}>
            Back to Entities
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

      <div className="marrow-system-grid">
        <div className="marrow-plane-card">
          <div className="marrow-plane-header">
            <span className="marrow-field-name">
              Appearance and 3-Layer UI Cascade
            </span>
            {themeLocked ? (
              <OwnerLock principalId="policy (locked)" />
            ) : (
              <StatusDot status="ok" label="Personal layer active" />
            )}
          </div>
          <div className="marrow-field-list">
            <div className="marrow-field-row">
              <span className="marrow-field-name">Cascade Order</span>
              <span className="marrow-field-value">
                pack.yaml ui_hints -&gt; workspace theme/views.yaml -&gt; /v1/me/preferences
              </span>
            </div>
            <div className="marrow-system-controls">
              <div className="marrow-form-row">
                <label className="marrow-branch-label" htmlFor={themeSelectId}>
                  Theme Pack
                </label>
                <select
                  id={themeSelectId}
                  className="marrow-select"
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
                  <option value="">Workspace Default</option>
                  {themes.map((t) => (
                    <option key={`${t.id}:${t.name}`} value={t.id}>
                      {`${t.name} (${t.id}@${t.version})`}
                    </option>
                  ))}
                </select>
              </div>
              <div className="marrow-form-row">
                <label className="marrow-branch-label" htmlFor={schemeSelectId}>
                  Color Scheme
                </label>
                <select
                  id={schemeSelectId}
                  className="marrow-select"
                  disabled={themeLocked}
                  value={
                    preferences.color_scheme ??
                    (bootstrap?.theme.color_scheme === "dark" ? "dark" : "light")
                  }
                  onChange={(event) => {
                    void onUpdatePreferences({
                      ...preferences,
                      color_scheme: event.target.value as ColorScheme,
                    });
                  }}
                >
                  <option value="light">Light</option>
                  <option value="dark">Dark</option>
                </select>
              </div>
              <div className="marrow-form-row">
                <label
                  className="marrow-branch-label"
                  htmlFor={densitySelectId}
                >
                  Density
                </label>
                <select
                  id={densitySelectId}
                  className="marrow-select"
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
                  <option value="default">Default</option>
                  <option value="compact">Compact</option>
                </select>
              </div>
            </div>
            <div className="marrow-field-row">
              <div className="marrow-inline-chips">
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
              <div className="marrow-field-row">
                <div className="marrow-field-top">
                  <span className="marrow-field-name">
                    {exportPreview.filename}
                  </span>
                  <Button
                    type="button"
                    variant="secondary"
                    compact
                    onClick={handleDownloadYaml}
                  >
                    Download YAML
                  </Button>
                </div>
                <pre className="marrow-bulk-preview marrow-mono">
                  {exportPreview.body}
                </pre>
              </div>
            )}
            {lockedKinds.length > 0 && (
              <div className="marrow-field-row">
                <span className="marrow-field-name">Locked Views</span>
                <span className="marrow-field-value">
                  {lockedKinds.map(([kindId]) => kindId).join(", ")}
                </span>
              </div>
            )}
          </div>
        </div>

        <div className="marrow-plane-card">
          <div className="marrow-plane-header">
            <span className="marrow-field-name">
              Tier A Slot Tie-Breakers
            </span>
            <span className="marrow-kbd-hint">{slotTies.length} ties</span>
          </div>
          <div className="marrow-field-list">
            {slotTies.length === 0 ? (
              <div className="marrow-field-row">
                <span className="marrow-muted-meta">
                  No competing Tier A plugins share a slot target.
                </span>
              </div>
            ) : (
              slotTies.map((group) => (
                <div key={group.key} className="marrow-field-row">
                  <label className="marrow-field-name" htmlFor={group.key}>
                    {`${group.slotId} · ${group.targetKind}`}
                  </label>
                  <select
                    id={group.key}
                    className="marrow-select"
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
                      <option key={pluginId} value={pluginId}>
                        {pluginId}
                      </option>
                    ))}
                  </select>
                </div>
              ))
            )}
          </div>
        </div>

        <div className="marrow-plane-card">
          <div className="marrow-plane-header">
            <span className="marrow-field-name">Active Schema Packs</span>
            <span className="marrow-kbd-hint">{packs.length}</span>
          </div>
          <div className="marrow-field-list">
            {packs.length === 0 ? (
              <div className="marrow-field-row">
                <span className="marrow-muted-meta">
                  No active Schema Packs are registered.
                </span>
              </div>
            ) : (
              packs.map((pack) => (
                <div
                  key={`${pack.id}@${pack.version}`}
                  className="marrow-field-row"
                >
                  <div className="marrow-field-top">
                    <span className="marrow-field-value">
                      {`${pack.id}@${pack.version}`}
                    </span>
                    <span className="marrow-kbd-hint">{pack.source}</span>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>

        <div className="marrow-plane-card">
          <div className="marrow-plane-header">
            <span className="marrow-field-name">Installed UI Plugins</span>
            <span className="marrow-kbd-hint">{plugins.length}</span>
          </div>
          <div className="marrow-field-list">
            {plugins.length === 0 ? (
              <div className="marrow-field-row">
                <span className="marrow-muted-meta">
                  No UI Plugins are active. Host views run standalone.
                </span>
              </div>
            ) : (
              plugins.map((plugin) => (
                <div
                  key={`${plugin.id}@${plugin.version}`}
                  className="marrow-field-row"
                >
                  <div className="marrow-field-top">
                    <span className="marrow-field-value">
                      {`${plugin.id}@${plugin.version}`}
                    </span>
                    <span className="marrow-kbd-hint">
                      {`${plugin.tier} · ${plugin.profile}`}
                    </span>
                  </div>
                  <span className="marrow-muted-meta">
                    {plugin.slots.map((s) => s.slot_id).join(", ") || "No slots"}
                  </span>
                </div>
              ))
            )}
          </div>
        </div>

        <div className="marrow-plane-card">
          <div className="marrow-plane-header">
            <span className="marrow-field-name">Disabled Overlays</span>
            <StatusDot
              status={disabled.length > 0 ? "error" : "ok"}
              label={disabled.length > 0 ? `${disabled.length} disabled` : "All active"}
            />
          </div>
          <div className="marrow-field-list">
            {disabled.length === 0 ? (
              <div className="marrow-field-row">
                <span className="marrow-muted-meta">
                  No disabled packs, plugins, or themes exist.
                </span>
              </div>
            ) : (
              disabled.map((entry, idx) => (
                <div
                  key={`${entry.kind}-${entry.id}-${idx}`}
                  className="marrow-field-row"
                >
                  <div className="marrow-field-top">
                    <span className="marrow-field-value">
                      {`${entry.kind}: ${entry.id}`}
                    </span>
                    <StatusDot status="error" label={entry.reason} mono />
                  </div>
                  <span className="marrow-muted-meta">{entry.source}</span>
                </div>
              ))
            )}
          </div>
        </div>

        <div className="marrow-plane-card">
          <div className="marrow-plane-header">
            <span className="marrow-field-name">Schema Upgrades</span>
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
          <div className="marrow-field-list">
            {upgrades.length === 0 ? (
              <div className="marrow-field-row">
                <span className="marrow-muted-meta">
                  No schema upgrades exist.
                </span>
              </div>
            ) : (
              <table className="marrow-kv-table">
                <thead>
                  <tr>
                    <th scope="col">Upgrade</th>
                    <th scope="col">Bundles</th>
                    <th scope="col">Status</th>
                    <th scope="col">Violations</th>
                  </tr>
                </thead>
                <tbody>
                  {upgrades.map((u) => (
                    <tr key={u.upgrade_id}>
                      <td className="marrow-mono">{u.upgrade_id}</td>
                      <td className="marrow-mono">
                        {`${u.from_bundle_id} -> ${u.to_bundle_id}`}
                      </td>
                      <td>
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
                      </td>
                      <td className="marrow-mono">
                        <div>{u.pending_violations_count}</div>
                        {u.violations?.map((v) => (
                          <div
                            key={v.violation_id}
                            className="marrow-muted-meta"
                          >
                            {`${v.entity_id} · ${v.field_or_relation} · ${v.error_code}`}
                          </div>
                        ))}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>
    </section>
  );
}
