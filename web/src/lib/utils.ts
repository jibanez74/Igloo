import { clsx, type ClassValue } from "clsx"
import { extendTailwindMerge } from "tailwind-merge"

import { MOTION_DURATIONS_MS, SHADOW_SCALE, Z_INDEX_SCALE } from "@/lib/theme-tokens"

// tailwind-merge only knows Tailwind's own scales; without these it keeps
// both of `z-50 z-popover` and reads `shadow-glow` as a colour.
const twMerge = extendTailwindMerge({
  extend: {
    theme: { shadow: Object.keys(SHADOW_SCALE) },
    classGroups: {
      z: [{ z: Object.keys(Z_INDEX_SCALE) }],
      duration: [{ duration: Object.keys(MOTION_DURATIONS_MS) }],
    },
  },
})

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

// Matches the server's rune-based limits; .length overcounts emoji.
export function codePointLength(value: string) {
  return Array.from(value).length
}

// Undefined when empty, so the attribute is omitted rather than "".
export function describedBy(...ids: Array<string | false | null | undefined>) {
  const value = ids.filter(Boolean).join(" ")
  return value || undefined
}

/**
 * A ref for what can leave the page while focus is inside it: `focusNext`
 * says where focus goes then. The cleanup runs while the element is still in
 * the page.
 */
export function handFocusOn(focusNext: (leaving: HTMLElement) => void) {
  return (element: HTMLElement | null) => () => {
    if (element?.contains(document.activeElement)) focusNext(element)
  }
}

// Compared with null, since 0 is a valid timer id.
export function clearTimeoutRef(ref: { current: number | null }) {
  if (ref.current === null) return
  window.clearTimeout(ref.current)
  ref.current = null
}

// Includes a native select's type-ahead.
export function isEditableTarget(target: HTMLElement) {
  return (
    target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.tagName === "SELECT" ||
    // jsdom leaves isContentEditable undefined, so the caller would get
    // undefined back instead of false.
    // eslint-disable-next-line @typescript-eslint/no-unnecessary-boolean-literal-compare
    target.isContentEditable === true
  )
}

export function getInitials(name: string, fallback = "U"): string {
  const parts = name.trim().split(/\s+/).filter(Boolean)
  if (parts.length === 0) return fallback
  if (parts.length === 1) return parts[0][0].toUpperCase()
  return `${parts[0][0]}${parts[parts.length - 1][0]}`.toUpperCase()
}
