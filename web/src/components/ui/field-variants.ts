import { lightInputClassName } from "@/lib/input-styles"

// Shared by Input, Textarea, NativeSelect and SelectTrigger so a form mixing
// them reads as one set (§1.6, §3.7).
export const FIELD_VARIANTS = {
  filled: "border-border bg-muted text-foreground",
  inset: "border-border bg-background/60 text-foreground",
  glass: lightInputClassName,
  outline: "",
} as const

export type FieldVariant = keyof typeof FIELD_VARIANTS

export const FIELD_SIZES = {
  sm: "h-8",
  default: "",
  lg: "h-10",
} as const

export type FieldSize = keyof typeof FIELD_SIZES
