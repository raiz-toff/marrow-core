import * as React from "react"
import { IconSelector } from "@tabler/icons-react"
import { cn } from "cn"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import { listNamespaces } from "../api/client"
import { DEFAULT_NAMESPACE_ID, type NamespaceRecord } from "../api/types"

const DEFAULT_NAMESPACE: NamespaceRecord = {
  namespace_id: DEFAULT_NAMESPACE_ID,
  name: "default",
  enforce_4eyes_on_admins: false,
  created_at: "",
}

export interface TeamSwitcherProps {
  activeNamespaceId: string
  onSelectNamespace: (namespaceId: string) => void
  collapsed?: boolean
  refreshTick?: number
}

function formatNamespaceMonogram(name: string): string {
  const trimmed = name.trim()
  if (trimmed.length === 0) {
    return "D"
  }
  return (trimmed[0] ?? "D").toUpperCase()
}

export function TeamSwitcher({
  activeNamespaceId,
  onSelectNamespace,
  collapsed = false,
  refreshTick = 0,
}: TeamSwitcherProps) {
  const [namespaces, setNamespaces] = React.useState<
    ReadonlyArray<NamespaceRecord>
  >(() => [DEFAULT_NAMESPACE])

  React.useEffect(() => {
    let cancelled = false
    const ac = new AbortController()

    async function load(): Promise<void> {
      try {
        const items = await listNamespaces(false, { signal: ac.signal })
        if (cancelled) {
          return
        }
        if (items.length === 0) {
          setNamespaces([DEFAULT_NAMESPACE])
          return
        }
        setNamespaces(items)
        if (!items.some((item) => item.namespace_id === activeNamespaceId)) {
          onSelectNamespace(items[0]!.namespace_id)
        }
      } catch {
        if (!cancelled) {
          setNamespaces([DEFAULT_NAMESPACE])
        }
      }
    }

    void load()
    return () => {
      cancelled = true
      ac.abort()
    }
  }, [refreshTick, activeNamespaceId, onSelectNamespace])

  const activeNamespace =
    namespaces.find((ns) => ns.namespace_id === activeNamespaceId) ??
    namespaces[0] ??
    DEFAULT_NAMESPACE

  const monogram = formatNamespaceMonogram(activeNamespace.name)

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <button
            type="button"
            id="sidebar-switcher"
            aria-label={`Switch namespace (active: ${activeNamespace.name})`}
            title={`Namespace: ${activeNamespace.name}`}
            className={cn(
              "flex items-center rounded-lg text-left text-sidebar-foreground transition-colors hover:bg-sidebar-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring data-open:bg-sidebar-accent",
              collapsed
                ? "size-9 justify-center p-0"
                : "min-h-9 w-full gap-2.5 px-1.5 py-1",
            )}
          />
        }
      >
        <span
          className="inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] bg-sidebar-primary text-xs font-bold text-sidebar-primary-foreground"
          aria-hidden="true"
        >
          {monogram}
        </span>
        {!collapsed ? (
          <>
            <span className="min-w-0 flex-1 truncate text-[13.5px] font-semibold">
              {activeNamespace.name}
            </span>
            <IconSelector
              stroke={1.75}
              className="size-3.5 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
          </>
        ) : null}
      </DropdownMenuTrigger>
      <DropdownMenuContent
        className="min-w-56 rounded-xl border border-border bg-popover p-1.5 shadow-lg"
        align="start"
        side={collapsed ? "right" : "bottom"}
        sideOffset={collapsed ? 10 : 4}
      >
        <DropdownMenuGroup>
          <DropdownMenuLabel className="px-2.5 py-1.5 text-[13px] font-semibold text-foreground">
            Namespaces
          </DropdownMenuLabel>
          <DropdownMenuSeparator className="-mx-1.5 my-1" />
          {namespaces.map((ns) => {
            const isSelected = ns.namespace_id === activeNamespace.namespace_id
            return (
              <DropdownMenuItem
                key={ns.namespace_id}
                onClick={() => onSelectNamespace(ns.namespace_id)}
                className={cn(
                  "flex min-h-[34px] items-center justify-between gap-4 rounded-[7px] px-2.5 py-1.5 text-sm",
                  isSelected
                    ? "bg-accent font-semibold text-accent-foreground"
                    : "font-normal text-foreground",
                )}
              >
                <span className="truncate">{ns.name}</span>
                <span className="shrink-0 font-mono text-xs text-muted-foreground">
                  {ns.enforce_4eyes_on_admins ? "4-eyes" : "env"}
                </span>
              </DropdownMenuItem>
            )
          })}
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
