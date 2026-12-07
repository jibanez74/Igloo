import { QueryClient } from "@tanstack/react-query";
import type { DefaultOptions } from "@tanstack/react-query";
import { ApiFailureError, isApiFailure } from "@/lib/is-api-failure";

const MIN = 60_000;
export const STALE_1M = MIN;
export const STALE_LIST = 2 * MIN;
export const STALE_CATALOG = 5 * MIN;
export const STALE_THEATERS = 10 * MIN;
export const STALE_TECH = 10 * MIN;
export const STALE_30S = 30_000;

const GC_DEFAULT = 10 * MIN;
export const GC_LONG = 30 * MIN;

/**
 * apiRequest resolves failures as cached data, so a failure stays fresh only
 * this long: enough that observers mounting together do not each refetch it.
 */
const FAILURE_STALE_MS = 10_000;

export function freshFor(ms: number) {
  return (query: { state: { data: unknown } }) =>
    isApiFailure(query.state.data) ? Math.min(ms, FAILURE_STALE_MS) : ms;
}

/**
 * Only thrown errors reach retry; most queries cache their failure envelope
 * instead. A thrown ApiFailureError is retried twice on a 5xx or network
 * failure, never on a 4xx.
 */
function retryServerFailures(failureCount: number, error: unknown) {
  return (
    failureCount < 2 &&
    error instanceof ApiFailureError &&
    (error.failure.status ?? 500) >= 500
  );
}

export function createQueryClient(overrides: DefaultOptions = {}) {
  return new QueryClient({
    defaultOptions: {
      ...overrides,
      queries: {
        gcTime: GC_DEFAULT,
        retry: retryServerFailures,
        ...overrides.queries,
      },
    },
  });
}
