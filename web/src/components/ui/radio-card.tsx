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
        // Forced colors replace the border's and the fill's colors, so there
        // the pick is a frame three times as thick, in the system's selection color.
        // eslint-disable-next-line shadcn/no-arbitrary-values -- a system color, which forced colors keep; the theme has none.
        checked && "forced-colors:outline-3 forced-colors:-outline-offset-3 forced-colors:outline-[Highlight]",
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
          // The margin keeps the ring clear of the border, which shows the
          // pick; ::after, behind the content, gives those 2px back to a click.
          "relative isolate m-0.5 flex gap-3 rounded-md p-1.5 after:absolute after:-inset-0.5 after:-z-10",
          busy ? "cursor-progress" : "cursor-pointer",
          PEER_FOCUS_VISIBLE_RING_CLASS,
          // Inside the card, whose overflow-hidden would clip the ring. The
          // forced-colors outline sits a pixel inside the pick's frame.
          "peer-focus-visible:-outline-offset-3 peer-focus-visible:ring-inset",
          // The ring's color, not the label's: at half strength it fades
          // into the card, and no border shows focus instead (§1.7).
          // eslint-disable-next-line shadcn/no-restyle
          "peer-focus-visible:ring-primary"
        )}
      >
        {children}
      </Label>
      {footer}
    </Wrapper>
  )
}

export { RadioCard }
