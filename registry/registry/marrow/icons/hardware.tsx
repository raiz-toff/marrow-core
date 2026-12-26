import * as React from "react";
import { cn } from "@/registry/marrow/lib/utils";

const HARDWARE_ICON_SIZES = {
  xs: 12,
  sm: 14,
  md: 16,
} as const;

export type HardwareIconSize = keyof typeof HARDWARE_ICON_SIZES;

export interface HardwareIconProps {
  size?: HardwareIconSize;
  stroke?: number;
  className?: string;
  "aria-label"?: string;
  "aria-hidden"?: boolean | "true" | "false";
}

function createHardwareIcon(
  displayName: string,
  children: React.ReactNode,
) {
  function HardwareIcon({
    size = "md",
    stroke = 1.5,
    className,
    "aria-label": ariaLabel,
    "aria-hidden": ariaHidden,
  }: HardwareIconProps): React.JSX.Element {
    const px = HARDWARE_ICON_SIZES[size];
    return (
      <svg
        width={px}
        height={px}
        viewBox="0 0 24 24"
        fill="none"
        stroke="currentColor"
        strokeWidth={stroke}
        strokeLinecap="square"
        strokeLinejoin="miter"
        className={cn("shrink-0", className)}
        aria-label={ariaLabel}
        aria-hidden={ariaHidden ?? (ariaLabel ? undefined : true)}
        role={ariaLabel ? "img" : undefined}
        focusable="false"
      >
        {children}
      </svg>
    );
  }
  HardwareIcon.displayName = displayName;
  return HardwareIcon;
}

export const Rj45PortIcon = createHardwareIcon(
  "Rj45PortIcon",
  <>
    <path d="M4 7h4V4h8v3h4v13H4V7z" />
    <path d="M8 14v3M10.67 14v3M13.33 14v3M16 14v3" />
  </>,
);

export const SfpPortIcon = createHardwareIcon(
  "SfpPortIcon",
  <>
    <rect x="4" y="6" width="16" height="12" />
    <path d="M7 10h10v4H7z" />
    <path d="M9 18v2h6v-2" />
  </>,
);

export const QsfpPortIcon = createHardwareIcon(
  "QsfpPortIcon",
  <>
    <rect x="2.5" y="6.5" width="19" height="11" />
    <path d="M6 10h5v4H6zM13 10h5v4h-5z" />
    <path d="M8 17.5v2.5h8v-2.5" />
  </>,
);

export const FiberLcIcon = createHardwareIcon(
  "FiberLcIcon",
  <>
    <rect x="4" y="6" width="7" height="12" />
    <rect x="13" y="6" width="7" height="12" />
    <circle cx="7.5" cy="12" r="1.5" />
    <circle cx="16.5" cy="12" r="1.5" />
    <path d="M6 6V4h3v2M15 6V4h3v2" />
  </>,
);

export const RackUnitIcon = createHardwareIcon(
  "RackUnitIcon",
  <>
    <rect x="2.5" y="7" width="19" height="10" />
    <path d="M5.5 7v10M18.5 7v10" />
    <path d="M8.5 11h5M8.5 13h5" />
    <circle cx="16" cy="12" r="0.8" fill="currentColor" stroke="none" />
  </>,
);
