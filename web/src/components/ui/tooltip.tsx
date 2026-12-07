import { createContext, use } from "react"
import type { ComponentProps, ReactElement, ReactNode } from "react"
import { Slot, Tooltip as TooltipPrimitive } from "radix-ui"

import { cn } from "@/lib/utils"

const InsideTooltipProvider = createContext(false)

function TooltipProvider({
  delayDuration = 500,
  ...props
}: ComponentProps<typeof TooltipPrimitive.Provider>) {
  return (
    <InsideTooltipProvider value={true}>
      <TooltipPrimitive.Provider delayDuration={delayDuration} {...props} />
    </InsideTooltipProvider>
  )
}

// Radix describes the trigger with the tooltip; for one that only repeats the
// name, that reads it twice.
function Undescribed(props: ComponentProps<typeof Slot.Root>) {
  const rest = { ...props }
  delete rest["aria-describedby"]

  return <Slot.Root {...rest} />
}

type TooltipProps = {
  label: ReactNode
  children: ReactElement
  /** Announced as the description when it adds to the name (a reason). */
  describes?: boolean
  side?: ComponentProps<typeof TooltipPrimitive.Content>["side"]
  align?: ComponentProps<typeof TooltipPrimitive.Content>["align"]
  container?: ComponentProps<typeof TooltipPrimitive.Portal>["container"]
  open?: boolean
  /** Keeps the control in the tree, so it does not remount and drop focus. */
  disabled?: boolean
  className?: string
}

/** Never opens on touch: the control keeps its own `aria-label`. */
function Tooltip({
  label,
  children,
  describes = false,
  side = "top",
  align = "center",
  container,
  open,
  disabled = false,
  className,
}: TooltipProps) {
  const insideProvider = use(InsideTooltipProvider)

  const tooltip = (
    <TooltipPrimitive.Root open={open}>
      <TooltipPrimitive.Trigger asChild data-slot="tooltip-trigger">
        {describes ? children : <Undescribed>{children}</Undescribed>}
      </TooltipPrimitive.Trigger>
      {!disabled && (
        <TooltipPrimitive.Portal container={container}>
          <TooltipPrimitive.Content
            data-slot="tooltip-content"
            side={side}
            align={align}
            sideOffset={6}
            collisionPadding={8}
            className={cn(
              "z-popover w-fit max-w-64 origin-(--radix-tooltip-content-transform-origin) animate-in rounded-md bg-foreground px-2.5 py-1.5 text-xs font-medium text-balance text-background shadow-md duration-micro fade-in-0 zoom-in-95 data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=closed]:zoom-out-95 motion-reduce:animate-none",
              className
            )}
          >
            {label}
          </TooltipPrimitive.Content>
        </TooltipPrimitive.Portal>
      )}
    </TooltipPrimitive.Root>
  )

  return insideProvider ? tooltip : <TooltipProvider>{tooltip}</TooltipProvider>
}

export { Tooltip, TooltipProvider }
