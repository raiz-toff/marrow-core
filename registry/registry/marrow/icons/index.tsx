import {
  IconAdjustmentsHorizontal,
  IconAlertCircle,
  IconAlertTriangle,
  IconCheck,
  IconChevronDown,
  IconChevronRight,
  IconCopy,
  IconEyeOff,
  IconGitBranch,
  IconLock,
  IconNetwork,
  IconPlug,
  IconPlugConnected,
  IconSearch,
  IconServer,
  IconX,
  type Icon,
} from "@tabler/icons-react";
import * as React from "react";
import { cn } from "@/registry/marrow/lib/utils";

export const ICON_SIZES = {
  xs: 12,
  sm: 14,
  md: 16,
} as const;

export type IconSize = keyof typeof ICON_SIZES;

export const DEFAULT_ICON_STROKE = 1.5;

export interface MarrowIconProps {
  size?: IconSize;
  stroke?: number;
  className?: string;
  "aria-label"?: string;
  "aria-hidden"?: boolean | "true" | "false";
}

function createMarrowIcon(TablerIcon: Icon, displayName: string) {
  function MarrowIcon({
    size = "sm",
    stroke = DEFAULT_ICON_STROKE,
    className,
    "aria-label": ariaLabel,
    "aria-hidden": ariaHidden,
  }: MarrowIconProps): React.JSX.Element {
    const px = ICON_SIZES[size];
    return (
      <TablerIcon
        size={px}
        stroke={stroke}
        className={cn("shrink-0", className)}
        aria-label={ariaLabel}
        aria-hidden={ariaHidden ?? (ariaLabel ? undefined : true)}
        role={ariaLabel ? "img" : undefined}
        focusable="false"
      />
    );
  }
  MarrowIcon.displayName = displayName;
  return MarrowIcon;
}

export const CloseIcon = createMarrowIcon(IconX, "CloseIcon");
export const SearchIcon = createMarrowIcon(IconSearch, "SearchIcon");
export const LockIcon = createMarrowIcon(IconLock, "LockIcon");
export const BranchIcon = createMarrowIcon(IconGitBranch, "BranchIcon");
export const DriftIcon = createMarrowIcon(IconAlertTriangle, "DriftIcon");
export const CheckIcon = createMarrowIcon(IconCheck, "CheckIcon");
export const AlertIcon = createMarrowIcon(IconAlertCircle, "AlertIcon");
export const ServerIcon = createMarrowIcon(IconServer, "ServerIcon");
export const NetworkIcon = createMarrowIcon(IconNetwork, "NetworkIcon");
export const CableIcon = createMarrowIcon(IconPlugConnected, "CableIcon");
export const PlugIcon = createMarrowIcon(IconPlug, "PlugIcon");
export const CopyIcon = createMarrowIcon(IconCopy, "CopyIcon");
export const ChevronRightIcon = createMarrowIcon(
  IconChevronRight,
  "ChevronRightIcon",
);
export const ChevronDownIcon = createMarrowIcon(
  IconChevronDown,
  "ChevronDownIcon",
);
export const SlidersIcon = createMarrowIcon(
  IconAdjustmentsHorizontal,
  "SlidersIcon",
);
export const EyeOffIcon = createMarrowIcon(IconEyeOff, "EyeOffIcon");
