import * as React from "react"
import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import { cn } from "cn"

export interface NavMainItem {
  id: string
  title: string
  icon: React.ReactNode
  isActive: boolean
  badge?: number
  badgeTone?: "warn" | "default"
  onSelect: () => void
}

export interface NavMainSection {
  id: string
  label: string
  items: ReadonlyArray<NavMainItem>
}

export function NavMain({
  sections,
}: {
  sections: ReadonlyArray<NavMainSection>
}) {
  return (
    <>
      {sections.map((section) => {
        if (section.items.length === 0) {
          return null
        }
        return (
          <SidebarGroup key={section.id}>
            <SidebarGroupLabel>{section.label}</SidebarGroupLabel>
            <SidebarMenu>
              {section.items.map((item) => (
                <SidebarMenuItem key={item.id}>
                  <SidebarMenuButton
                    type="button"
                    tooltip={item.title}
                    isActive={item.isActive}
                    aria-current={item.isActive ? "page" : undefined}
                    onClick={item.onSelect}
                  >
                    {item.icon}
                    <span>{item.title}</span>
                  </SidebarMenuButton>
                  {item.badge !== undefined && item.badge > 0 ? (
                    <SidebarMenuBadge
                      className={cn(
                        "rounded-full px-1.5 font-mono text-[11px] tabular-nums",
                        item.badgeTone === "warn"
                          ? "bg-amber-500/15 text-amber-700 dark:text-amber-400"
                          : "bg-sidebar-accent text-sidebar-accent-foreground",
                      )}
                    >
                      {item.badge}
                    </SidebarMenuBadge>
                  ) : null}
                </SidebarMenuItem>
              ))}
            </SidebarMenu>
          </SidebarGroup>
        )
      })}
    </>
  )
}
