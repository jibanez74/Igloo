import * as React from "react"

import { FIELD_VARIANTS, type FieldVariant } from "@/components/ui/field-variants"
import { BUSY_CONTROL_CLASS } from "@/lib/constants"
import { cn } from "@/lib/utils"

type NativeSelectProps = React.ComponentProps<"select"> & {
  variant?: FieldVariant
  /** Focusable, `aria-disabled` (§3.7), and the value does not change. */
  busy?: boolean
}

function keepValue(event: React.KeyboardEvent<HTMLSelectElement>) {
  if (event.key !== "Tab" && event.key !== "Escape") event.preventDefault()
}

function keepClosed(event: React.MouseEvent<HTMLSelectElement>) {
  event.preventDefault()
}

// For touch devices (the system picker) and short filter lists.
function NativeSelect({
  className,
  variant = "filled",
  busy = false,
  "aria-disabled": ariaDisabled,
  onChange,
  onKeyDown,
  onMouseDown,
  ...props
}: NativeSelectProps) {
  return (
    <select
      data-slot="native-select"
      data-variant={variant}
      aria-disabled={busy || ariaDisabled}
      // A change nobody records: React puts the controlled value back.
      onChange={busy ? () => {} : onChange}
      onKeyDown={busy ? keepValue : onKeyDown}
      onMouseDown={busy ? keepClosed : onMouseDown}
      className={cn(
        "w-full rounded-md border border-input px-3 py-2 text-sm disabled:opacity-50",
        "focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-hidden",
        FIELD_VARIANTS[variant],
        busy && BUSY_CONTROL_CLASS,
        className
      )}
      {...props}
    />
  )
}

export { NativeSelect }
