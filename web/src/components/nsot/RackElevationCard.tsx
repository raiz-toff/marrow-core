import { useEffect, useMemo, useState } from "react";
import { IconServer2 } from "@tabler/icons-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { cn } from "cn";
import { listEntities } from "../../api/client";
import type { EntityRecord, KindDescriptor } from "../../api/types";
import { resolveEntityHumanLabel } from "../../lib/nsotCatalog";

interface MountedSlot {
  readonly allocationId: string;
  readonly deviceId: string;
  readonly deviceLabel: string;
  readonly deviceRole?: string;
  readonly face: "front" | "rear";
  readonly lowerU: number;
  readonly upperU: number; // inclusive
}

function parseUSpan(raw: unknown): { lowerU: number; upperU: number } | null {
  if (typeof raw !== "string") {
    return null;
  }
  const match = /^([[(])\s*(\d+)\s*,\s*(\d+)\s*([\])])$/.exec(raw.trim());
  if (!match) {
    return null;
  }
  let lo = Number(match[2]);
  let hi = Number(match[3]);
  if (match[1] === "(") {
    lo += 1;
  }
  if (match[4] === ")") {
    hi -= 1;
  }
  if (!Number.isFinite(lo) || !Number.isFinite(hi) || hi < lo) {
    return null;
  }
  return { lowerU: lo, upperU: hi };
}

export function RackElevationCard({
  branchId,
  rackEntity,
  allKinds,
  refreshTick,
  onInspectEntity,
}: {
  branchId: number;
  rackEntity: EntityRecord;
  allKinds: ReadonlyArray<KindDescriptor>;
  refreshTick: number;
  onInspectEntity?: (kindId: string, entityId: string) => void;
}) {
  const [face, setFace] = useState<"front" | "rear">("front");
  const [showAllUnits, setShowAllUnits] = useState<boolean>(false);
  const [allocations, setAllocations] = useState<ReadonlyArray<EntityRecord>>(
    [],
  );
  const [devices, setDevices] = useState<ReadonlyArray<EntityRecord>>([]);

  const allocKind = useMemo(
    () =>
      allKinds.find(
        (k) =>
          k.name === "RackUnitAllocation" ||
          k.kind_id.endsWith(".RackUnitAllocation"),
      ) ?? null,
    [allKinds],
  );

  const deviceKind = useMemo(
    () =>
      allKinds.find(
        (k) => k.name === "Device" || k.kind_id.endsWith(".Device"),
      ) ?? null,
    [allKinds],
  );

  const rawHeight = rackEntity.intended?.["u_height"];
  const totalU =
    typeof rawHeight === "number" && rawHeight >= 1 && rawHeight <= 60
      ? rawHeight
      : Number(rawHeight) >= 1 && Number(rawHeight) <= 60
        ? Number(rawHeight)
        : 42;

  useEffect(() => {
    if (!allocKind) {
      return;
    }
    let cancelled = false;
    const ac = new AbortController();

    async function loadElevation(): Promise<void> {
      try {
        const [allocPage, devPage] = await Promise.all([
          listEntities(branchId, {
            kind: allocKind!.kind_id,
            equals: { rack_id: rackEntity.entity_id },
            limit: 100,
            includeIntended: true,
          }),
          deviceKind
            ? listEntities(branchId, {
                kind: deviceKind.kind_id,
                limit: 200,
                includeIntended: true,
              })
            : Promise.resolve({ items: [] as EntityRecord[] }),
        ]);
        if (!cancelled) {
          setAllocations(allocPage.items);
          setDevices(devPage.items);
        }
      } catch {
        if (!cancelled) {
          setAllocations([]);
        }
      }
    }

    void loadElevation();
    return () => {
      cancelled = true;
      ac.abort();
    };
  }, [branchId, rackEntity.entity_id, allocKind, deviceKind, refreshTick]);

  const mountedSlots = useMemo<ReadonlyArray<MountedSlot>>(() => {
    const devMap = new Map<string, EntityRecord>();
    for (const d of devices) {
      devMap.set(d.entity_id, d);
    }

    const parsed: MountedSlot[] = [];
    for (const alloc of allocations) {
      const span = parseUSpan(alloc.intended?.["u_span"]);
      if (!span) {
        continue;
      }
      const rawDevId = String(alloc.intended?.["device_id"] ?? "");
      const devRecord = devMap.get(rawDevId);
      const rawFace =
        alloc.intended?.["face"] === "rear" ? "rear" : ("front" as const);
      parsed.push({
        allocationId: alloc.entity_id,
        deviceId: rawDevId,
        deviceLabel: devRecord
          ? resolveEntityHumanLabel(devRecord, deviceKind, null)
          : rawDevId.slice(-6) || "Device",
        deviceRole:
          typeof devRecord?.intended?.["role"] === "string"
            ? devRecord.intended["role"]
            : undefined,
        face: rawFace,
        lowerU: span.lowerU,
        upperU: span.upperU,
      });
    }
    return parsed.sort((a, b) => b.upperU - a.upperU);
  }, [allocations, devices, deviceKind]);

  const faceSlots = useMemo(
    () => mountedSlots.filter((s) => s.face === face),
    [mountedSlots, face],
  );

  const occupiedUnitsCount = useMemo(() => {
    const used = new Set<number>();
    for (const s of mountedSlots) {
      for (let u = s.lowerU; u <= s.upperU; u += 1) {
        if (u >= 1 && u <= totalU) {
          used.add(u);
        }
      }
    }
    return used.size;
  }, [mountedSlots, totalU]);

  const elevationRows = useMemo(() => {
    const byTopU = new Map<number, MountedSlot>();
    const covered = new Set<number>();
    for (const slot of faceSlots) {
      byTopU.set(slot.upperU, slot);
      for (let u = slot.lowerU; u < slot.upperU; u += 1) {
        covered.add(u);
      }
    }

    type RowEntry =
      | { kind: "mounted"; slot: MountedSlot }
      | { kind: "free"; fromU: number; toU: number };

    const rows: RowEntry[] = [];
    let u = totalU;
    while (u >= 1) {
      if (covered.has(u)) {
        u -= 1;
        continue;
      }
      const mounted = byTopU.get(u);
      if (mounted !== undefined) {
        rows.push({ kind: "mounted", slot: mounted });
        u = mounted.lowerU - 1;
        continue;
      }
      if (showAllUnits) {
        rows.push({ kind: "free", fromU: u, toU: u });
        u -= 1;
      } else {
        const topFree = u;
        while (u >= 1 && !byTopU.has(u) && !covered.has(u)) {
          u -= 1;
        }
        rows.push({ kind: "free", fromU: u + 1, toU: topFree });
      }
    }
    return rows;
  }, [faceSlots, totalU, showAllUnits]);

  return (
    <Card className="shadow-2xs">
      <CardHeader className="flex flex-row items-center justify-between gap-3 space-y-0 border-b border-border pb-3">
        <div>
          <CardTitle className="text-sm font-semibold">
            {`${totalU}U Rack Elevation`}
          </CardTitle>
          <CardDescription className="text-xs">
            {`${occupiedUnitsCount} of ${totalU} U occupied · non-overlapping slots enforced`}
          </CardDescription>
        </div>
        <div className="flex items-center gap-1.5">
          <div className="inline-flex rounded-md border border-border bg-muted/40 p-0.5">
            <button
              type="button"
              onClick={() => setFace("front")}
              className={cn(
                "rounded px-2.5 py-1 text-xs font-medium transition-colors",
                face === "front"
                  ? "bg-background text-foreground shadow-2xs"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              Front
            </button>
            <button
              type="button"
              onClick={() => setFace("rear")}
              className={cn(
                "rounded px-2.5 py-1 text-xs font-medium transition-colors",
                face === "rear"
                  ? "bg-background text-foreground shadow-2xs"
                  : "text-muted-foreground hover:text-foreground",
              )}
            >
              Rear
            </button>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-7 px-2 text-xs text-muted-foreground"
            onClick={() => setShowAllUnits((v) => !v)}
          >
            {showAllUnits ? "Compact Free U" : `All ${totalU}U`}
          </Button>
        </div>
      </CardHeader>

      <CardContent className="pt-4">
        <div className="space-y-1.5 rounded-lg border border-border bg-muted/30 p-2.5">
          {elevationRows.map((entry) => {
            if (entry.kind === "mounted") {
              const { slot } = entry;
              const uHeight = slot.upperU - slot.lowerU + 1;
              const uLabel =
                uHeight > 1
                  ? `U${slot.lowerU}–${slot.upperU}`
                  : `U${slot.upperU}`;
              return (
                <div
                  key={slot.allocationId}
                  className="grid grid-cols-[64px_1fr] items-center gap-2"
                >
                  <span className="text-right font-mono text-xs font-medium text-muted-foreground">
                    {uLabel}
                  </span>
                  <button
                    type="button"
                    disabled={!deviceKind || !onInspectEntity}
                    onClick={() => {
                      if (deviceKind && onInspectEntity && slot.deviceId) {
                        onInspectEntity(deviceKind.kind_id, slot.deviceId);
                      }
                    }}
                    className="flex min-h-9 w-full items-center justify-between gap-2 rounded-md border border-border bg-card px-3 py-1.5 text-left text-xs font-medium text-foreground shadow-2xs transition-colors hover:bg-accent/60 disabled:cursor-default"
                  >
                    <span className="flex items-center gap-2 truncate">
                      <IconServer2
                        stroke={1.6}
                        className="size-3.5 shrink-0 text-muted-foreground"
                        aria-hidden="true"
                      />
                      <span className="font-semibold">{slot.deviceLabel}</span>
                      <span className="font-mono text-[11px] text-muted-foreground">
                        {`(${uHeight}U)`}
                      </span>
                    </span>
                    {slot.deviceRole ? (
                      <Badge
                        variant="outline"
                        className="text-[11px] capitalize"
                      >
                        {slot.deviceRole}
                      </Badge>
                    ) : null}
                  </button>
                </div>
              );
            }

            const spanCount = entry.toU - entry.fromU + 1;
            const freeLabel =
              spanCount > 1
                ? `U${entry.fromU}–${entry.toU}`
                : `U${entry.toU}`;
            return (
              <div
                key={`free-${entry.fromU}-${entry.toU}`}
                className="grid grid-cols-[64px_1fr] items-center gap-2"
              >
                <span className="text-right font-mono text-[11px] text-muted-foreground">
                  {freeLabel}
                </span>
                <div className="flex min-h-7 items-center justify-between rounded-md border border-dashed border-border/80 px-3 py-1 text-xs text-muted-foreground">
                  <span>
                    {spanCount > 1
                      ? `${spanCount} U available`
                      : "Available slot"}
                  </span>
                </div>
              </div>
            );
          })}
        </div>
      </CardContent>
    </Card>
  );
}
