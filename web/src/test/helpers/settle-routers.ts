/**
 * Route loads a full-router test leaves running.
 *
 * A test may end as soon as a navigation's URL changes, while the destination
 * route still loads. Left running, that load can land after the file's jsdom
 * is torn down, an unhandled error that only shows on a loaded machine.
 *
 * `renderRoute` tracks each router it creates, and the test setup calls
 * `settleRouters` after each test, before it unmounts the tree, so the load
 * can still commit and the strict harness sees the destination's requests. A
 * router is settled when it is idle and no match reloads in the background:
 * a cached route goes idle first and reruns its loader afterwards.
 *
 * Kept apart from render-route.tsx so the setup can import it without
 * evaluating the route tree.
 */
import type { AnyRouter } from "@tanstack/react-router";
import { waitFor } from "@testing-library/react";
import { expect } from "vitest";

const routers = new Set<AnyRouter>();

export function trackRouter(router: AnyRouter) {
  routers.add(router);
}

export async function settleRouters() {
  if (routers.size === 0) return;
  const pending = [...routers];
  routers.clear();
  await waitFor(
    () => {
      for (const { state } of pending) {
        const at = state.location.pathname;
        expect(state.status, `the router still loads ${at}`).toBe("idle");
        expect(
          state.matches.some((match) => match.isFetching),
          `a route at ${at} still reloads in the background`,
        ).toBe(false);
      }
    },
    { timeout: 5000 },
  );
}
