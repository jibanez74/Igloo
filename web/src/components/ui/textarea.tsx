import * as React from "react"

import { FIELD_VARIANTS, type FieldVariant } from "@/components/ui/field-variants"
import { BUSY_CONTROL_CLASS } from "@/lib/constants"
import { cn } from "@/lib/utils"

type TextareaProps = React.ComponentProps<"textarea"> & {
  variant?: FieldVariant
  /** Read-only, not disabled, like a busy `Input` (§3.7). */
  busy?: boolean
}

function Textarea({
  className,
  variant = "filled",
  busy = false,
  readOnly,
  ...props
}: TextareaProps) {
  return (
    <textarea
      readOnly={busy || readOnly}
      data-slot="textarea"
      data-variant={variant}
      className={cn(
        "w-full rounded-md border border-input px-3 py-2 text-sm transition-[color,box-shadow] duration-micro placeholder:text-muted-foreground disabled:cursor-not-allowed disabled:opacity-50 motion-reduce:transition-none",
        "focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-hidden",
        "aria-invalid:border-destructive aria-invalid:ring-destructive/20 dark:aria-invalid:ring-destructive/40",
        FIELD_VARIANTS[variant],
        busy && BUSY_CONTROL_CLASS,
        className
      )}
      {...props}
    />
  )
}

export { Textarea }
