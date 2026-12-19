/**
 * Timers a test file leaves pending.
 *
 * A test can end while a timer it started is still waiting: the router's
 * pending-UI timer for a loader that never settles, the theme switch's
 * cross-fade. Vitest tears the jsdom globals down when the file ends, but the
 * worker can live a little longer, and a timer that fires in between touches
 * `window` or `document` that are no longer there. That fails the whole run
 * with an unhandled error although every test passed.
 *
 * `trackTimers` wraps `setTimeout` and `setInterval` on the given scope and
 * returns `clearLeftovers`, which cancels every timer that has not fired yet
 * and every interval. The test setup calls it after each file.
 */
type TimerScope = Pick<
  typeof globalThis,
  "setTimeout" | "clearTimeout" | "setInterval" | "clearInterval"
>;

export function trackTimers(scope: TimerScope = globalThis) {
  const pending = new Set<ReturnType<typeof setTimeout>>();
  const intervals = new Set<ReturnType<typeof setInterval>>();
  const { setTimeout: originalTimeout, setInterval: originalInterval } = scope;

  const tracked = (
    handler: (...args: unknown[]) => void,
    delay?: number,
    ...args: unknown[]
  ) => {
    const id = originalTimeout(
      () => {
        pending.delete(id);
        handler(...args);
      },
      delay,
    );
    pending.add(id);
    return id;
  };
  scope.setTimeout = Object.assign(tracked, originalTimeout) as typeof setTimeout;

  const trackedInterval = (
    handler: (...args: unknown[]) => void,
    delay?: number,
    ...args: unknown[]
  ) => {
    const id = originalInterval(handler, delay, ...args);
    intervals.add(id);
    return id;
  };
  scope.setInterval = Object.assign(
    trackedInterval,
    originalInterval,
  ) as typeof setInterval;

  return {
    /** How many timers and intervals are still tracked. */
    pendingCount: () => pending.size + intervals.size,
    /**
     * Cancels every timer that has not fired and every interval; returns how
     * many there were. An interval the caller cleared is still counted, since
     * clearing it again is harmless.
     */
    clearLeftovers() {
      const count = pending.size + intervals.size;
      for (const id of pending) scope.clearTimeout(id);
      for (const id of intervals) scope.clearInterval(id);
      pending.clear();
      intervals.clear();
      return count;
    },
    /** Puts the original `setTimeout` and `setInterval` back. */
    restore() {
      scope.setTimeout = originalTimeout;
      scope.setInterval = originalInterval;
    },
  };
}
