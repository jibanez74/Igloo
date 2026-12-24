import { useMatches } from "@tanstack/react-router";

/**
 * True while the shell draws an immersive page: the `main` landmark alone,
 * with no sidebar, header or padding (design-system §3.1).
 */
export function useImmersiveLayout() {
  return useMatches({
    select: matches => {
      const page = matches.findIndex(match => match.staticData.immersive === true);
      // Behind a failed session check, or its retry, the error card shows
      // instead of it.
      return page !== -1 && matches.slice(0, page).every(match => match.status === "success");
    },
  });
}
