import * as React from "react"
import { CheckIcon } from "lucide-react"
import { Checkbox as CheckboxPrimitive } from "radix-ui"

import { BUSY_CONTROL_CLASS } from "@/lib/constants"
import { cn } from "@/lib/utils"

function Checkbox({
  className,
  busy = false,
  onCheckedChange,
  "aria-disabled": ariaDisabled,
  ...props
}: React.ComponentProps<typeof CheckboxPrimitive.Root> & {
  /** With a controlled `checked`: focusable, `aria-disabled` (§3.7), ignores presses. */
  busy?: boolean
}) {
  return (
    <CheckboxPrimitive.Root
      data-slot="checkbox"
      aria-disabled={busy || ariaDisabled}
      onCheckedChange={busy ? undefined : onCheckedChange}
      className={cn(
        // eslint-disable-next-line shadcn/no-arbitrary-values -- the box is 16px; the radius scale starts at 6px.
        "peer size-4 shrink-0 rounded-[4px] border border-input shadow-xs transition-shadow focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-hidden disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 data-[state=checked]:border-primary data-[state=checked]:bg-primary data-[state=checked]:text-primary-foreground motion-reduce:transition-none dark:bg-input/30 dark:aria-invalid:ring-destructive/40 dark:data-[state=checked]:bg-primary",
        busy && BUSY_CONTROL_CLASS,
        className
      )}
      {...props}
    >
      <CheckboxPrimitive.Indicator
        data-slot="checkbox-indicator"
        className="grid place-content-center text-current transition-none"
      >
        <CheckIcon className="size-3.5" />
      </CheckboxPrimitive.Indicator>
    </CheckboxPrimitive.Root>
  )
}

export { Checkbox }
