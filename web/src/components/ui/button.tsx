import * as React from "react"
import { Slot } from "radix-ui"

import { BUSY_CONTROL_CLASS } from "@/lib/constants"
import { cn } from "@/lib/utils"

// Keep the base literal: the motion contract test reads its transition and
// motion-reduce escape from this string.
const BUTTON_BASE_CLASS =
  "inline-flex shrink-0 items-center justify-center gap-2 rounded-md text-sm font-medium whitespace-nowrap transition-[background-color,border-color,color,box-shadow,opacity] duration-micro focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-hidden disabled:pointer-events-none disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-destructive/20 motion-reduce:transition-none dark:aria-invalid:ring-destructive/40 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4"

// Every variant but the links has a border in forced colors (§1.7): its own, or
// `forced-colors:border` where the fill is all that draws it.
const BUTTON_VARIANTS = {
  default:
    "bg-primary text-primary-foreground hover:bg-primary/90 disabled:bg-muted disabled:text-muted-foreground disabled:opacity-100 forced-colors:border",
  destructive:
    "bg-destructive text-destructive-foreground hover:bg-destructive/90 focus-visible:ring-destructive/20 dark:focus-visible:ring-destructive/40 forced-colors:border",
  outline:
    "border bg-background text-foreground shadow-xs hover:bg-accent hover:text-accent-foreground dark:border-border dark:bg-muted/90 dark:text-foreground dark:shadow-none dark:hover:bg-accent dark:hover:text-foreground [&_svg]:text-current",
  "outline-destructive":
    "border border-destructive/50 bg-background text-destructive shadow-xs hover:bg-destructive/10 hover:text-destructive dark:bg-transparent dark:shadow-none dark:hover:bg-destructive/20 [&_svg]:text-current",
  ghost: "hover:bg-accent hover:text-accent-foreground dark:hover:bg-accent/50 forced-colors:border",
  "ghost-muted":
    "text-muted-foreground hover:bg-accent hover:text-foreground dark:hover:bg-accent/50 forced-colors:border",
  "ghost-destructive":
    "text-muted-foreground hover:bg-accent hover:text-destructive dark:hover:bg-accent/50 forced-colors:border",
  accent:
    "bg-primary text-primary-foreground shadow-md hover:bg-primary/90 disabled:bg-muted disabled:text-muted-foreground disabled:opacity-100 disabled:shadow-none forced-colors:border",
  link: "text-primary underline-offset-4 hover:underline",
  "link-muted": "font-normal text-muted-foreground hover:text-primary",
} as const

// No radius here: only the pill shape overrides the base's.
const BUTTON_SIZES = {
  default: "h-9 px-4 py-2 has-[>svg]:px-3",
  sm: "h-8 gap-1.5 px-3 has-[>svg]:px-2.5",
  lg: "h-10 px-6 has-[>svg]:px-4",
  // 44 px, the touch-target minimum.
  xl: "h-11 px-6 has-[>svg]:px-4",
  icon: "size-9",
  "icon-sm": "size-8",
  inline: "p-0",
} as const

const BUTTON_SHAPES = { default: "", pill: "rounded-full" } as const

type ButtonVariant = keyof typeof BUTTON_VARIANTS
type ButtonSize = keyof typeof BUTTON_SIZES
type ButtonShape = keyof typeof BUTTON_SHAPES

type ButtonVariantOptions = {
  variant?: ButtonVariant
  size?: ButtonSize
  shape?: ButtonShape
  className?: string
}

/** Later classes win: shape over size over variant over base. */
function buttonVariants({
  variant = "default",
  size = "default",
  shape = "default",
  className,
}: ButtonVariantOptions = {}) {
  return cn(
    BUTTON_BASE_CLASS,
    BUTTON_VARIANTS[variant],
    BUTTON_SIZES[size],
    BUTTON_SHAPES[shape],
    className
  )
}

function Button({
  className,
  variant = "default",
  size = "default",
  shape = "default",
  asChild = false,
  busy = false,
  "aria-disabled": ariaDisabled,
  onClick,
  ...props
}: React.ComponentProps<"button"> &
  Omit<ButtonVariantOptions, "className"> & {
    asChild?: boolean
    /**
     * Stays focusable, `aria-disabled` (§3.7), and ignores presses. Not with
     * `asChild`, where the child's own handler would still run.
     */
    busy?: boolean
  }) {
  const Comp = asChild ? Slot.Root : "button"
  return (
    <Comp
      data-slot="button"
      data-variant={variant}
      data-size={size}
      data-shape={shape}
      aria-disabled={busy || ariaDisabled}
      className={buttonVariants({
        variant,
        size,
        shape,
        className: cn(busy && BUSY_CONTROL_CLASS, className),
      })}
      // Also what stops Enter in a field from submitting the form again.
      onClick={busy ? event => event.preventDefault() : onClick}
      // A native button submits its form unless told otherwise.
      {...(asChild ? {} : { type: "button" as const })}
      {...props}
    />
  )
}

export { Button, buttonVariants }
