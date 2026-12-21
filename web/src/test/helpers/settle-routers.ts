/**
 * Route loads a full-router test leaves running.
 *
 * A test may end as soon as a navigation's URL changes, while the destination
 * route still loads. Left running, that load can land after the file's jsdom
 * is torn down, an unhandled error that only shows on a loaded machine.
 *
 * `renderRoute` adds each router it creates to `trackedRouters`, and the test
 * setup calls `settleRouters` after each test, before it unmounts the tree, so
 * the load can still commit and the strict harness sees the destination's
 * requests. A router is settled when it is idle and no match reloads in the
 * background: a cached route goes idle first and reruns its loader afterwards.
 *
 * Kept apart from render-route.tsx so the setup can import it without
 * evaluating the route tree.
 */
import type { AnyRouter } from "@tanstack/react-router";
import { act, waitFor } from "@testing-library/react";
import { expect, vi } from "vitest";

export const trackedRouters = new Set<AnyRouter>();

const realSetTimeout = globalThis.setTimeout;

function isSettled({ state }: AnyRouter) {
  return state.status === "idle" && !state.matches.some((match) => match.isFetching);
}

/** Waits for every tracked router to settle. Leaves real timers on. */
export async function settleRouters() {
  const routers = [...trackedRouters];
  trackedRouters.clear();

  if (vi.isFakeTimers()) {
    // A load may wait on a timer the fake clock holds. Restoring real timers
    // drops that timer, and waitFor stalls on a paused clock, so the clock
    // runs first, no faster than real time: a load that waits on real work
    // must not run the test's other timers far ahead. A clock that advances
    // on its own has already moved during the real wait.
    for (let ms = 0; ms < 5000 && !routers.every(isSettled); ms += 50) {
      const before = Date.now();
      await new Promise((resolve) => realSetTimeout(resolve, 50));
      const behind = 50 - (Date.now() - before);
      if (behind > 0) await act(() => vi.advanceTimersByTimeAsync(behind));
    }
    vi.useRealTimers();
  }

  await waitFor(() => {
    for (const router of routers) {
      const at = router.state.location.pathname;
      expect(isSettled(router), `the route at ${at} still loads`).toBe(true);
    }
  });
}
