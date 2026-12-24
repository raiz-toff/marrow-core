import { maskSecretsInText } from "../api/secretMask";
import type { BootstrapPlugin, PluginSlot } from "../api/types";

export type TierASlotId =
  | "entity.badge"
  | "entity.header_action"
  | "entity.summary_card"
  | "field.renderer"
  | "table.column_cell"
  | "command.palette_action";

export type TierBSlotId =
  | "entity.tab"
  | "branch.diff_view"
  | "topology.canvas"
  | "app.full_page";

export interface ResolvedSlotMount<TSlotId extends string = string> {
  plugin: BootstrapPlugin;
  slot: PluginSlot & { slot_id: TSlotId | string };
  isDefaultSelected: boolean;
}

const TIER_A_SLOTS = new Set<string>([
  "entity.badge",
  "entity.header_action",
  "entity.summary_card",
  "field.renderer",
  "table.column_cell",
  "command.palette_action",
]);

const TIER_B_SLOTS = new Set<string>([
  "entity.tab",
  "branch.diff_view",
  "topology.canvas",
  "app.full_page",
]);

const MAX_ADDITIVE_BADGES_OR_ACTIONS = 3;

function slotMatchesTargetKind(
  slot: PluginSlot,
  kindId?: string | null,
): boolean {
  const targets = slot.target_kinds;
  if (!Array.isArray(targets) || targets.length === 0) {
    return true;
  }
  if (targets.includes("*")) {
    return true;
  }
  if (typeof kindId !== "string" || kindId.trim().length === 0) {
    return false;
  }
  return targets.includes(kindId.trim());
}

function compareLexicalPluginId(
  a: ResolvedSlotMount<string>,
  b: ResolvedSlotMount<string>,
): number {
  if (a.plugin.id < b.plugin.id) {
    return -1;
  }
  if (a.plugin.id > b.plugin.id) {
    return 1;
  }
  const labelA = a.slot.label ?? "";
  const labelB = b.slot.label ?? "";
  if (labelA < labelB) {
    return -1;
  }
  if (labelA > labelB) {
    return 1;
  }
  return 0;
}

export function resolveTierASlotMounts(
  plugins: ReadonlyArray<BootstrapPlugin> | null | undefined,
  slotId: TierASlotId,
  kindId?: string | null,
  defaultPluginId?: string | null,
): ResolvedSlotMount<TierASlotId>[] {
  if (!Array.isArray(plugins) || !TIER_A_SLOTS.has(slotId)) {
    return [];
  }

  const normalizedDefault =
    typeof defaultPluginId === "string" && defaultPluginId.trim().length > 0
      ? defaultPluginId.trim()
      : null;

  const candidates: ResolvedSlotMount<TierASlotId>[] = [];
  for (const plugin of plugins) {
    if (plugin.tier !== "declarative_worker" || !Array.isArray(plugin.slots)) {
      continue;
    }
    for (const slot of plugin.slots) {
      if (slot.slot_id !== slotId) {
        continue;
      }
      if (!slotMatchesTargetKind(slot, kindId)) {
        continue;
      }
      candidates.push({
        plugin,
        slot: { ...slot, slot_id: slotId },
        isDefaultSelected:
          normalizedDefault !== null && plugin.id === normalizedDefault,
      });
    }
  }

  candidates.sort(compareLexicalPluginId);

  if (slotId === "table.column_cell" || slotId === "field.renderer") {
    if (candidates.length === 0) {
      return [];
    }
    const preferred =
      normalizedDefault !== null
        ? candidates.find((entry) => entry.plugin.id === normalizedDefault)
        : undefined;
    return [preferred ?? candidates[0]!];
  }

  if (slotId === "entity.badge" || slotId === "entity.header_action") {
    if (candidates.length <= MAX_ADDITIVE_BADGES_OR_ACTIONS) {
      return candidates;
    }
    if (normalizedDefault !== null) {
      const preferredIdx = candidates.findIndex(
        (entry) => entry.plugin.id === normalizedDefault,
      );
      if (preferredIdx >= MAX_ADDITIVE_BADGES_OR_ACTIONS) {
        const preferred = candidates[preferredIdx]!;
        return [
          preferred,
          ...candidates.slice(0, MAX_ADDITIVE_BADGES_OR_ACTIONS - 1),
        ];
      }
    }
    return candidates.slice(0, MAX_ADDITIVE_BADGES_OR_ACTIONS);
  }

  return candidates;
}

export function resolveTierBSlotMounts(
  plugins: ReadonlyArray<BootstrapPlugin> | null | undefined,
  slotId: TierBSlotId,
  kindId?: string | null,
  defaultPluginId?: string | null,
): ResolvedSlotMount<TierBSlotId>[] {
  if (!Array.isArray(plugins) || !TIER_B_SLOTS.has(slotId)) {
    return [];
  }

  const normalizedDefault =
    typeof defaultPluginId === "string" && defaultPluginId.trim().length > 0
      ? defaultPluginId.trim()
      : null;

  const candidates: ResolvedSlotMount<TierBSlotId>[] = [];
  for (const plugin of plugins) {
    if (plugin.tier !== "webview_iframe" || !Array.isArray(plugin.slots)) {
      continue;
    }
    for (const slot of plugin.slots) {
      if (slot.slot_id !== slotId) {
        continue;
      }
      if (!slotMatchesTargetKind(slot, kindId)) {
        continue;
      }
      candidates.push({
        plugin,
        slot: { ...slot, slot_id: slotId },
        isDefaultSelected:
          normalizedDefault !== null && plugin.id === normalizedDefault,
      });
    }
  }

  candidates.sort(compareLexicalPluginId);
  return candidates;
}

export function formatExtensionStoppedBanner(extensionId: string): string {
  const cleanId =
    maskSecretsInText(extensionId).trim().slice(0, 128) || "unknown";
  return `UI Extension ${cleanId} stopped after repeated errors. The host view stays active.`;
}
