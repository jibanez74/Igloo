import type { ComponentProps } from "react"

import { MOTION_LOADING_STATE_CLASS } from "@/lib/constants"
import { cn } from "@/lib/utils"

/** Silent: the surrounding `SkeletonStatus` announces the layout (§3.4). */
function Skeleton({
  pulse = false,
  className,
  ...props
}: ComponentProps<"div"> & { pulse?: boolean }) {
  return (
    <div
      data-slot="skeleton"
      className={cn(
        "rounded-sm bg-muted",
        pulse && MOTION_LOADING_STATE_CLASS,
        className
      )}
      {...props}
    />
  )
}

export { Skeleton }
