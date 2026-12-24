import { noop, onlineManager } from "@tanstack/react-query";
import type { QueryClient, QueryExecuteOptions, QueryKey } from "@tanstack/react-query";
import { NETWORK_ERROR } from "@/lib/api";
import { markFailedOffline } from "@/lib/failed-offline";
import { ApiFailureError } from "@/lib/is-api-failure";

type LoaderCause = "enter" | "stay" | "preload";

/**
 * Awaits on enter or preload. When only the deps changed, it does not wait:
 * the URL commits at once and the page's skeleton covers the load (§3.4).
 */
export async function loadOnEntry(cause: LoaderCause, loads: Promise<unknown>[]) {
  if (cause !== "stay") {
    await Promise.all(loads);
    return;
  }

  for (const load of loads) {
    void settle(load);
  }
}

async function settle(load: Promise<unknown>) {
  try {
    await load;
  } catch {
    // Reported by the page's query.
  }
}

/**
 * A loader's read: cached data of any age, a fetch only when there is none.
 * Without a connection that fetch waits for one, and the page with it, so the
 * read throws at once instead, also where the loader does not await it. The
 * load error card says why and reopens the page when the connection is back;
 * the request itself goes out then too.
 */
export function loadStatic<TQueryFnData, TError, TData, TQueryData, TQueryKey extends QueryKey>(
  queryClient: QueryClient,
  options: QueryExecuteOptions<TQueryFnData, TError, TData, TQueryData, TQueryKey>,
) {
  const load = warmStatic(queryClient, options);
  const state = queryClient.getQueryState(options.queryKey);
  // Back online a read can still be held, behind what the reader changed
  // offline: that one is about to go out.
  if (state?.fetchStatus === "paused" && state.data === undefined && !onlineManager.isOnline()) {
    const failure = new ApiFailureError(NETWORK_ERROR);
    markFailedOffline(failure);
    throw failure;
  }
  return load;
}

/**
 * Starts that read without judging it, for a loader that asks ahead of
 * knowing whether its page needs the answer. A loader that fails leaves its
 * other reads behind, so each has a handler for its rejection from the start.
 */
export function warmStatic<TQueryFnData, TError, TData, TQueryData, TQueryKey extends QueryKey>(
  queryClient: QueryClient,
  options: QueryExecuteOptions<TQueryFnData, TError, TData, TQueryData, TQueryKey>,
) {
  const load = queryClient.query({ ...options, staleTime: "static" });
  void load.catch(noop);
  return load;
}
