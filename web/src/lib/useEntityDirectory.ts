import { useEffect, useMemo, useState } from "react";
import { listEntities } from "../api/client";
import type { EntityRecord, KindDescriptor } from "../api/types";
import { resolveEntityHumanLabel } from "./nsotCatalog";

export interface ResolvedEntityRef {
  readonly entityId: string;
  readonly kindId: string;
  readonly label: string;
  readonly record: EntityRecord;
}

export interface EntityDirectory {
  readonly byId: ReadonlyMap<string, ResolvedEntityRef>;
  readonly byKind: ReadonlyMap<string, ReadonlyArray<ResolvedEntityRef>>;
  resolveLabel: (entityId: unknown, fallback?: string) => string;
  resolveRef: (entityId: unknown) => ResolvedEntityRef | undefined;
}

/**
 * Loads human labels for referenced target Schema Kinds on the active Branch
 * so foreign-key columns (device_id, rack_id, vrf_id) and form pickers show
 * human network object names instead of raw 36-character UUIDs.
 */
export function useEntityDirectory(
  branchId: number,
  targetKindIds: ReadonlyArray<string>,
  kindById: ReadonlyMap<string, KindDescriptor>,
  refreshTick: number,
): EntityDirectory {
  const sortedKey = useMemo(() => {
    const unique = Array.from(
      new Set(targetKindIds.map((k) => k.trim()).filter((k) => k.length > 0)),
    ).sort();
    return unique.join("|");
  }, [targetKindIds]);

  const [records, setRecords] = useState<ReadonlyArray<EntityRecord>>([]);

  useEffect(() => {
    const kindsToLoad = sortedKey.length > 0 ? sortedKey.split("|") : [];
    if (kindsToLoad.length === 0) {
      setRecords([]);
      return;
    }

    let cancelled = false;
    const ac = new AbortController();

    async function loadAll(): Promise<void> {
      const results = await Promise.all(
        kindsToLoad.map(async (kindId) => {
          try {
            const page = await listEntities(branchId, {
              kind: kindId,
              limit: 200,
              includeIntended: true,
              includeObserved: true,
            });
            return page.items;
          } catch {
            return [] as EntityRecord[];
          }
        }),
      );
      if (!cancelled) {
        setRecords(results.flat());
      }
    }

    void loadAll();
    return () => {
      cancelled = true;
      ac.abort();
    };
  }, [branchId, sortedKey, refreshTick]);

  return useMemo<EntityDirectory>(() => {
    const byId = new Map<string, ResolvedEntityRef>();
    const byKind = new Map<string, ResolvedEntityRef[]>();

    for (const rec of records) {
      const kd = kindById.get(rec.kind_id) ?? null;
      const entry: ResolvedEntityRef = {
        entityId: rec.entity_id,
        kindId: rec.kind_id,
        label: resolveEntityHumanLabel(rec, kd, null),
        record: rec,
      };
      byId.set(rec.entity_id, entry);
      const list = byKind.get(rec.kind_id);
      if (list !== undefined) {
        list.push(entry);
      } else {
        byKind.set(rec.kind_id, [entry]);
      }
    }

    for (const list of byKind.values()) {
      list.sort((a, b) => a.label.localeCompare(b.label));
    }

    return {
      byId,
      byKind,
      resolveLabel(entityId: unknown, fallback?: string): string {
        if (typeof entityId !== "string" || entityId.trim().length === 0) {
          return fallback ?? "—";
        }
        const hit = byId.get(entityId.trim());
        if (hit !== undefined) {
          return hit.label;
        }
        return fallback ?? entityId.trim();
      },
      resolveRef(entityId: unknown): ResolvedEntityRef | undefined {
        if (typeof entityId !== "string" || entityId.trim().length === 0) {
          return undefined;
        }
        return byId.get(entityId.trim());
      },
    };
  }, [records, kindById]);
}
