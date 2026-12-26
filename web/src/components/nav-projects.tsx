import * as React from "react"
import {
  SidebarGroup,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"

export interface NavPlatformItem {
  id: string
  name: string
  icon: React.ReactNode
  isActive?: boolean
  onSelect: () => void
}

export function NavProjects({
  extensions,
  platformItems,
}: {
  extensions: ReadonlyArray<NavPlatformItem>
  platformItems: ReadonlyArray<NavPlatformItem>
}) {
  return (
    <>
      {extensions.length > 0 ? (
        <SidebarGroup>
          <SidebarGroupLabel>Extensions</SidebarGroupLabel>
          <SidebarMenu>
            {extensions.map((item) => (
              <SidebarMenuItem key={item.id}>
                <SidebarMenuButton
                  type="button"
                  tooltip={item.name}
                  isActive={item.isActive}
                  aria-current={item.isActive ? "page" : undefined}
                  onClick={item.onSelect}
                >
                  {item.icon}
                  <span>{item.name}</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            ))}
          </SidebarMenu>
        </SidebarGroup>
      ) : null}

      <SidebarGroup>
        <SidebarGroupLabel>Platform</SidebarGroupLabel>
        <SidebarMenu>
          {platformItems.map((item) => (
            <SidebarMenuItem key={item.id}>
              <SidebarMenuButton
                type="button"
                tooltip={item.name}
                isActive={item.isActive}
                aria-current={item.isActive ? "page" : undefined}
                onClick={item.onSelect}
              >
                {item.icon}
                <span>{item.name}</span>
              </SidebarMenuButton>
            </SidebarMenuItem>
          ))}
        </SidebarMenu>
      </SidebarGroup>
    </>
  )
}
