import { useEffect } from "react";
import { useMatch, useRouter } from "@tanstack/react-router";

/**
 * Reruns the head of the route around it once the page holds what the loader
 * did not wait for, so a reloaded player is named after what it plays. The
 * loader reads that from the cache by then, and the page stays mounted.
 */
export function useLateHead(isLate: boolean) {
  const router = useRouter();
  const routeId = useMatch({ strict: false, select: match => match.routeId });

  useEffect(() => {
    if (isLate) void router.invalidate({ filter: match => match.routeId === routeId });
  }, [isLate, routeId, router]);
}
