import { usePrefersCoarsePointer } from "@/hooks/use-coarse-pointer";

/** Dropped on touch-first devices; the shortcuts stay bound for a keyboard. */
export function useShortcutHints() {
  const showShortcutHints = !usePrefersCoarsePointer();
  const withShortcut = (label: string, keys: string) =>
    showShortcutHints ? `${label} (${keys})` : label;

  return { showShortcutHints, withShortcut };
}
