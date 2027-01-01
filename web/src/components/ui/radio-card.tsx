import type { ComponentProps, KeyboardEvent, ReactNode } from "react"

import { BUSY_CONTROL_CLASS, MOTION_MICRO_COLORS_CLASS, PEER_FOCUS_VISIBLE_RING_CLASS } from "@/lib/constants"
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
  /** Focusable, `aria-disabled` (§3.7), and the choice does not change. */
  busy?: boolean
}

// The browser would move focus to another card, away from the choice being sent.
function keepChoice(event: KeyboardEvent<HTMLInputElement>) {
  if (event.key === " " || event.key.startsWith("Arrow")) event.preventDefault()
}

/** The native input stays (out of sight) for the browser's arrow keys. */
function RadioCard({
  id,
  checked,
  as: Wrapper = "div",
  children,
  footer,
  className,
  busy = false,
  onChange,
  onKeyDown,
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
        checked ? "border-primary bg-primary/10" : "border-border bg-muted/60 hover:border-border",
        busy && BUSY_CONTROL_CLASS,
        className
      )}
    >
      <input
        id={id}
        type="radio"
        checked={checked}
        aria-labelledby={labelId}
        aria-disabled={busy || undefined}
        // A change nobody records: React puts the controlled choice back.
        onChange={busy ? () => {} : onChange}
        onKeyDown={busy ? keepChoice : onKeyDown}
        className="peer sr-only"
        {...props}
      />
      <Label
        id={labelId}
        htmlFor={id}
        className={cn(
          "mb-0 flex gap-3 rounded-lg p-2",
          busy ? "cursor-progress" : "cursor-pointer",
          PEER_FOCUS_VISIBLE_RING_CLASS,
          // Inside the card, whose overflow-hidden would clip the ring.
          "peer-focus-visible:-outline-offset-4 peer-focus-visible:ring-inset"
        )}
      >
        {children}
      </Label>
      {footer}
    </Wrapper>
  )
}

export { RadioCard }
