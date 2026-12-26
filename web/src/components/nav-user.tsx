import {
  IconAdjustmentsHorizontal,
  IconFileImport,
  IconLogout,
  IconMoon,
  IconSettings,
  IconShieldLock,
  IconSun,
} from "@tabler/icons-react"

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu"
import type { ColorScheme, ThemeDensity } from "../api/types"

export interface NavUserProps {
  principalId: string
  principalType?: string
  colorScheme: ColorScheme
  density: ThemeDensity
  onToggleColorScheme: () => void
  onToggleDensity: () => void
  onOpenBulkData: () => void
  onOpenSystemView: () => void
  onOpenAcl: () => void
  onSignOut: () => void
}

function formatPrincipalInitials(principalId: string): string {
  const cleaned = principalId.replace(/^usr_|^svc_|^agt_/i, "").trim()
  if (cleaned.length === 0) {
    return "OP"
  }
  const parts = cleaned.split(/[-_.\s]+/).filter((p) => p.length > 0)
  if (parts.length >= 2) {
    return `${parts[0]![0] ?? ""}${parts[1]![0] ?? ""}`.toUpperCase()
  }
  return cleaned.slice(0, 2).toUpperCase()
}

export function NavUser({
  principalId,
  principalType = "operator",
  colorScheme,
  density,
  onToggleColorScheme,
  onToggleDensity,
  onOpenBulkData,
  onOpenSystemView,
  onOpenAcl,
  onSignOut,
}: NavUserProps) {
  const initials = formatPrincipalInitials(principalId)
  const schemeLabel = colorScheme === "dark" ? "Dark" : "Light"
  const densityLabel = density === "compact" ? "Compact" : "Default"

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={
          <button
            type="button"
            aria-label={`Operator menu (${principalId})`}
            title={`${principalId} (${principalType})`}
            className="inline-flex size-7 shrink-0 items-center justify-center rounded-full border border-border bg-card text-[11px] font-semibold text-foreground transition-colors hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
        }
      >
        <span>{initials}</span>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        className="min-w-56 rounded-xl border border-border bg-popover p-1.5 shadow-lg"
        side="bottom"
        align="end"
        sideOffset={6}
      >
        <DropdownMenuGroup>
          <DropdownMenuLabel className="px-2.5 py-1.5 font-normal">
            <div className="flex flex-col text-left leading-tight">
              <span className="truncate text-sm font-semibold text-foreground">
                {principalId}
              </span>
              <span className="truncate text-xs text-muted-foreground">
                {`${principalType} · ${schemeLabel} · ${densityLabel}`}
              </span>
            </div>
          </DropdownMenuLabel>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuItem onClick={onToggleColorScheme}>
            {colorScheme === "dark" ? (
              <IconSun stroke={1.6} aria-hidden="true" />
            ) : (
              <IconMoon stroke={1.6} aria-hidden="true" />
            )}
            <span>
              {colorScheme === "dark"
                ? "Switch to Light Mode"
                : "Switch to Dark Mode"}
            </span>
          </DropdownMenuItem>
          <DropdownMenuItem onClick={onToggleDensity}>
            <IconAdjustmentsHorizontal stroke={1.6} aria-hidden="true" />
            <span>
              {density === "compact"
                ? "Switch to Default Density"
                : "Switch to Compact Density"}
            </span>
          </DropdownMenuItem>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuItem onClick={onOpenSystemView}>
            <IconSettings stroke={1.6} aria-hidden="true" />
            <span>Settings</span>
          </DropdownMenuItem>
          <DropdownMenuItem onClick={onOpenBulkData}>
            <IconFileImport stroke={1.6} aria-hidden="true" />
            <span>Bulk Import / Export</span>
          </DropdownMenuItem>
          <DropdownMenuItem onClick={onOpenAcl}>
            <IconShieldLock stroke={1.6} aria-hidden="true" />
            <span>Effective Access Policy</span>
          </DropdownMenuItem>
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuItem variant="destructive" onClick={onSignOut}>
          <IconLogout stroke={1.6} aria-hidden="true" />
          <span>Sign Out</span>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  )
}
