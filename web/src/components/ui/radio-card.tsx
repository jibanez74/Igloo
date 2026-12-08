import type { ComponentProps, ReactNode } from "react"

import {
  MOTION_MICRO_COLORS_CLASS,
  PEER_FOCUS_VISIBLE_RING_CLASS,
} from "@/lib/constants"
import { cn } from "@/lib/utils"

import { Label } from "./label"

type RadioCardProps = Omit<
  ComponentProps<"input">,
  "aria-labelledby" | "checked" | "children" | "className" | "id" | "type"
> & {
  id: string
  checked: boolean
  as?: "div" | "li"
  children: ReactNode
  footer?: ReactNode
  className?: string
}

/** The native input stays (out of sight) for the browser's arrow keys. */
function RadioCard({
  id,
  checked,
  as: Wrapper = "div",
  children,
  footer,
  className,
  ...props
}: RadioCardProps) {
  const labelId = `${id}-label`

  return (
    <Wrapper
      data-slot="radio-card"
      data-state={checked ? "checked" : "unchecked"}
      className={cn(
        MOTION_MICRO_COLORS_CLASS,
        "overflow-hidden rounded-lg border",
        checked
          ? "border-primary bg-primary/10"
          : "border-border bg-muted/60 hover:border-border",
        className
      )}
    >
      <input
        id={id}
        type="radio"
        checked={checked}
        aria-labelledby={labelId}
        className="peer sr-only"
        {...props}
      />
      <Label
        id={labelId}
        htmlFor={id}
        className={cn(
          "mb-0 flex cursor-pointer gap-3 rounded-lg p-2",
          PEER_FOCUS_VISIBLE_RING_CLASS
        )}
      >
        {children}
      </Label>
      {footer}
    </Wrapper>
  )
}

export { RadioCard }
