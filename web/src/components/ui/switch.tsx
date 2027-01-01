import type { ComponentProps } from "react"

import {
  BUSY_CONTROL_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  MOTION_CONTROL_THUMB_TRANSFORM_CLASS,
  MOTION_SETTINGS_SURFACE_CLASS,
} from "@/lib/constants"
import { cn } from "@/lib/utils"

type SwitchProps = Omit<
  ComponentProps<"button">,
  "children" | "onChange" | "onClick" | "role" | "type"
> & {
  checked: boolean
  onCheckedChange: (checked: boolean) => void
  /** Stays focusable, `aria-disabled` (§3.7); the caller ignores presses. */
  busy?: boolean
}

/** Has no label of its own: name it with `aria-labelledby` or `aria-label`. */
function Switch({
  checked,
  onCheckedChange,
  busy = false,
  "aria-disabled": ariaDisabled,
  className,
  ...props
}: SwitchProps) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-disabled={busy || ariaDisabled || undefined}
      data-slot="switch"
      data-state={checked ? "checked" : "unchecked"}
      onClick={() => onCheckedChange(!checked)}
      className={cn(
        "relative h-6 w-11 shrink-0 rounded-full border disabled:cursor-not-allowed disabled:opacity-60",
        FOCUS_VISIBLE_RING_CLASS,
        MOTION_SETTINGS_SURFACE_CLASS,
        // bg-accent is near-white in light and hid the white thumb (§3.7).
        checked ? "border-primary bg-primary" : "border-border bg-muted-foreground/25",
        busy && BUSY_CONTROL_CLASS,
        className
      )}
      {...props}
    >
      <span
        aria-hidden="true"
        className={cn(
          "absolute top-1/2 left-0 size-4 -translate-y-1/2 rounded-full bg-white shadow-sm",
          // eslint-disable-next-line shadcn/no-arbitrary-values -- a system color, which forced colors keep; they would paint the thumb like the page.
          "forced-colors:bg-[ButtonText]",
          MOTION_CONTROL_THUMB_TRANSFORM_CLASS,
          checked ? "translate-x-5" : "translate-x-1"
        )}
      />
    </button>
  )
}

export { Switch }
