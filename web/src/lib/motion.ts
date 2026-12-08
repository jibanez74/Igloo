export const REDUCED_MOTION_QUERY = "(prefers-reduced-motion: reduce)";

export function getPrefersReducedMotion(): boolean {
  if (typeof window === "undefined") {
    return false;
  }

  return window.matchMedia?.(REDUCED_MOTION_QUERY).matches ?? false;
}

export function scrollWindowToTop(): void {
  window.scrollTo({
    top: 0,
    behavior: getPrefersReducedMotion() ? "auto" : "smooth",
  });
}
