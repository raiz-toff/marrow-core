import * as React from "react"
import {
  IconChevronRight,
  IconLayoutSidebarLeftCollapse,
  IconLayoutSidebarLeftExpand,
} from "@tabler/icons-react"
import { cn } from "cn"

import { TeamSwitcher, type TeamSwitcherProps } from "@/components/team-switcher"

export interface PajamasNavSubItem {
  id: string
  title: string
  isActive: boolean
  count?: string | number
  sectionHeader?: string
  onSelect: () => void
}

export interface PajamasNavGroup {
  id: string
  label: string
  icon: React.ReactNode
  items: ReadonlyArray<PajamasNavSubItem>
  pinnedToBottom?: boolean
}

export interface AppSidebarProps {
  collapsed: boolean
  onToggleCollapse: () => void
  namespaceProps: TeamSwitcherProps
  groups: ReadonlyArray<PajamasNavGroup>
}

export function AppSidebar({
  collapsed,
  onToggleCollapse,
  namespaceProps,
  groups,
}: AppSidebarProps) {
  const sidebarRef = React.useRef<HTMLElement | null>(null)
  const flyoutRef = React.useRef<HTMLDivElement | null>(null)
  const closeTimerRef = React.useRef<ReturnType<typeof setTimeout> | null>(null)
  const triggerByIdRef = React.useRef<Map<string, HTMLButtonElement>>(new Map())

  const [expandedGroups, setExpandedGroups] = React.useState<
    Readonly<Record<string, boolean>>
  >(() => ({}))
  const [flyoutGroupId, setFlyoutGroupId] = React.useState<string | null>(null)

  const clearCloseTimer = React.useCallback(() => {
    if (closeTimerRef.current !== null) {
      clearTimeout(closeTimerRef.current)
      closeTimerRef.current = null
    }
  }, [])

  const closeFlyout = React.useCallback(() => {
    clearCloseTimer()
    setFlyoutGroupId(null)
  }, [clearCloseTimer])

  const scheduleCloseFlyout = React.useCallback(() => {
    clearCloseTimer()
    closeTimerRef.current = setTimeout(() => {
      setFlyoutGroupId(null)
    }, 150)
  }, [clearCloseTimer])

  React.useEffect(() => {
    closeFlyout()
  }, [collapsed, closeFlyout])

  React.useEffect(() => {
    return () => clearCloseTimer()
  }, [clearCloseTimer])

  React.useLayoutEffect(() => {
    const flyoutEl = flyoutRef.current
    const sidebarEl = sidebarRef.current
    if (flyoutGroupId === null || flyoutEl === null || sidebarEl === null) {
      return
    }
    const triggerEl = triggerByIdRef.current.get(flyoutGroupId)
    if (!triggerEl) {
      return
    }
    const triggerRect = triggerEl.getBoundingClientRect()
    const sidebarRect = sidebarEl.getBoundingClientRect()
    const flyoutHeight = flyoutEl.offsetHeight
    const viewportH =
      typeof window !== "undefined" && window.innerHeight > 0
        ? window.innerHeight
        : 900
    const maxTop = Math.max(52, viewportH - flyoutHeight - 12)
    const clampedTop = Math.max(52, Math.min(triggerRect.top - 4, maxTop))
    const leftPx = Math.round(sidebarRect.right + 2)

    flyoutEl.style.setProperty("--flyout-top", `${Math.round(clampedTop)}px`)
    flyoutEl.style.setProperty("--flyout-left", `${leftPx}px`)
  }, [flyoutGroupId, collapsed, groups])

  const handleGroupMouseEnter = React.useCallback(
    (group: PajamasNavGroup) => {
      if (!collapsed && Boolean(expandedGroups[group.id])) {
        closeFlyout()
        return
      }
      clearCloseTimer()
      setFlyoutGroupId(group.id)
    },
    [collapsed, expandedGroups, closeFlyout, clearCloseTimer],
  )

  const handleGroupClick = React.useCallback(
    (group: PajamasNavGroup) => {
      if (collapsed) {
        clearCloseTimer()
        setFlyoutGroupId((prev) => (prev === group.id ? null : group.id))
        return
      }
      setExpandedGroups((prev) => {
        const nextOpen = !prev[group.id]
        if (nextOpen) {
          closeFlyout()
        }
        return {
          ...prev,
          [group.id]: nextOpen,
        }
      })
    },
    [collapsed, clearCloseTimer, closeFlyout],
  )

  const topGroups = React.useMemo(
    () => groups.filter((g) => !g.pinnedToBottom && g.items.length > 0),
    [groups],
  )
  const bottomGroups = React.useMemo(
    () => groups.filter((g) => Boolean(g.pinnedToBottom) && g.items.length > 0),
    [groups],
  )

  const activeFlyoutGroup = React.useMemo(
    () => groups.find((g) => g.id === flyoutGroupId) ?? null,
    [groups, flyoutGroupId],
  )

  function renderGroup(group: PajamasNavGroup) {
    const isExpanded = !collapsed && Boolean(expandedGroups[group.id])
    const hasActiveChild = group.items.some((item) => item.isActive)
    const isFlyoutOpen = flyoutGroupId === group.id

    return (
      <div key={group.id} className="flex flex-col">
        <button
          ref={(el) => {
            if (el !== null) {
              triggerByIdRef.current.set(group.id, el)
            } else {
              triggerByIdRef.current.delete(group.id)
            }
          }}
          type="button"
          aria-expanded={collapsed ? isFlyoutOpen : isExpanded}
          aria-label={group.label}
          title={collapsed ? group.label : undefined}
          onMouseEnter={() => handleGroupMouseEnter(group)}
          onMouseLeave={scheduleCloseFlyout}
          onClick={() => handleGroupClick(group)}
          className={cn(
            "flex items-center rounded-lg text-left text-sm transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring",
            collapsed
              ? "size-9 justify-center p-0"
              : "min-h-[34px] w-full gap-2.5 px-2.5",
            hasActiveChild && collapsed
              ? "bg-sidebar-accent font-semibold text-sidebar-accent-foreground"
              : isFlyoutOpen
                ? "bg-sidebar-accent/80 text-sidebar-foreground"
                : hasActiveChild
                  ? "font-semibold text-sidebar-foreground hover:bg-sidebar-accent/70"
                  : "font-normal text-sidebar-foreground hover:bg-sidebar-accent/70",
          )}
        >
          <span
            className="inline-flex size-[18px] shrink-0 items-center justify-center text-sidebar-foreground [&_svg]:size-4"
            aria-hidden="true"
          >
            {group.icon}
          </span>
          {!collapsed ? (
            <>
              <span className="min-w-0 flex-1 truncate">{group.label}</span>
              <IconChevronRight
                stroke={1.8}
                className={cn(
                  "size-3.5 shrink-0 text-muted-foreground transition-transform duration-150",
                  isExpanded && "rotate-90",
                )}
                aria-hidden="true"
              />
            </>
          ) : null}
        </button>

        {/* Keep subitems in DOM using hidden when collapsed so text search & tests stay fast and accurate while axe skips hidden nodes */}
        <div
          hidden={!isExpanded}
          className={cn(
            "mt-0.5 mb-1 flex-col gap-0.5 pl-6",
            isExpanded ? "flex" : "hidden",
          )}
        >
          {group.items.map((sub) => (
            <React.Fragment key={sub.id}>
              {sub.sectionHeader ? (
                <div className="px-2.5 pt-2 pb-0.5 text-[11px] font-semibold text-muted-foreground">
                  {sub.sectionHeader}
                </div>
              ) : null}
              <button
                type="button"
                aria-current={sub.isActive ? "page" : undefined}
                onClick={() => {
                  closeFlyout()
                  sub.onSelect()
                }}
                className={cn(
                  "flex min-h-8 w-full items-center justify-between gap-2 rounded-lg px-2.5 text-left text-[13.5px] transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring",
                  sub.isActive
                    ? "bg-sidebar-accent font-semibold text-sidebar-accent-foreground"
                    : "font-normal text-sidebar-foreground hover:bg-sidebar-accent/70",
                )}
              >
                <span className="truncate">{sub.title}</span>
                {sub.count !== undefined ? (
                  <span className="shrink-0 font-mono text-xs tabular-nums text-muted-foreground">
                    {sub.count}
                  </span>
                ) : null}
              </button>
            </React.Fragment>
          ))}
        </div>
      </div>
    )
  }

  return (
    <>
      <aside
        ref={sidebarRef}
        data-workbench-region="nav"
        aria-label="Left sidebar"
        className={cn(
          "relative z-20 flex h-full shrink-0 flex-col justify-between overflow-hidden bg-sidebar px-2 pb-2 pt-0.5 text-sidebar-foreground transition-[width] duration-180 ease-out",
          collapsed ? "w-[52px]" : "w-[240px]",
        )}
      >
        <div
          className="mb-1.5 shrink-0"
          onMouseEnter={closeFlyout}
        >
          <TeamSwitcher {...namespaceProps} collapsed={collapsed} />
        </div>

        <nav
          aria-label="Namespace navigation"
          className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto overflow-x-hidden"
        >
          {topGroups.map((group) => renderGroup(group))}

          <div className="min-h-2 flex-1" aria-hidden="true" />

          {bottomGroups.length > 0 ? (
            <>
              <div
                className={cn(
                  "mx-auto my-1.5 h-px shrink-0 bg-sidebar-border",
                  collapsed ? "w-4" : "w-[calc(100%-12px)]",
                )}
                aria-hidden="true"
              />
              {bottomGroups.map((group) => renderGroup(group))}
            </>
          ) : null}
        </nav>

        <div
          className="mt-1 shrink-0 border-t border-sidebar-border pt-1.5"
          onMouseEnter={closeFlyout}
        >
          <button
            type="button"
            onClick={onToggleCollapse}
            aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
            title={
              collapsed
                ? "Expand left sidebar (Ctrl+B)"
                : "Collapse left sidebar (Ctrl+B)"
            }
            className={cn(
              "flex items-center rounded-lg text-[13px] text-muted-foreground transition-colors hover:bg-sidebar-accent/80 hover:text-sidebar-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring",
              collapsed
                ? "size-9 justify-center p-0"
                : "min-h-[34px] w-full gap-2.5 px-2.5",
            )}
          >
            {collapsed ? (
              <IconLayoutSidebarLeftExpand
                stroke={1.75}
                className="size-[17px] shrink-0"
                aria-hidden="true"
              />
            ) : (
              <>
                <IconLayoutSidebarLeftCollapse
                  stroke={1.75}
                  className="size-[17px] shrink-0"
                  aria-hidden="true"
                />
                <span className="truncate">Collapse sidebar</span>
              </>
            )}
          </button>
        </div>
      </aside>

      {/* Pajamas Hover Flyout Menu (works in BOTH expanded 240px and collapsed 52px rail modes) */}
      {activeFlyoutGroup !== null ? (
        <div
          ref={flyoutRef}
          role="menu"
          aria-label={`${activeFlyoutGroup.label} submenu`}
          onMouseEnter={clearCloseTimer}
          onMouseLeave={scheduleCloseFlyout}
          className="fixed top-[var(--flyout-top,52px)] left-[var(--flyout-left,242px)] z-50 flex min-w-[220px] flex-col rounded-xl border border-border bg-popover text-popover-foreground shadow-lg before:absolute before:inset-y-0 before:-left-4 before:w-4 before:content-['']"
        >
          {collapsed ? (
            <div className="border-b border-border px-4 py-2.5 text-[13px] font-semibold text-foreground">
              {activeFlyoutGroup.label}
            </div>
          ) : null}
          <div className="flex flex-col gap-0.5 p-1.5">
            {activeFlyoutGroup.items.map((item) => (
              <React.Fragment key={item.id}>
                {item.sectionHeader ? (
                  <>
                    <div
                      className="-mx-1.5 my-1 h-px bg-border"
                      aria-hidden="true"
                    />
                    <div className="px-2.5 pt-1 pb-0.5 text-[11px] font-semibold text-muted-foreground">
                      {item.sectionHeader}
                    </div>
                  </>
                ) : null}
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    closeFlyout()
                    item.onSelect()
                  }}
                  className={cn(
                    "flex min-h-[34px] w-full items-center justify-between gap-4 rounded-[7px] px-3 py-1.5 text-left text-sm whitespace-nowrap transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                    item.isActive
                      ? "bg-accent font-semibold text-accent-foreground"
                      : "font-normal text-popover-foreground hover:bg-muted",
                  )}
                >
                  <span>{item.title}</span>
                  {item.count !== undefined ? (
                    <span className="shrink-0 font-mono text-xs tabular-nums text-muted-foreground">
                      {item.count}
                    </span>
                  ) : null}
                </button>
              </React.Fragment>
            ))}
          </div>
        </div>
      ) : null}
    </>
  )
}
