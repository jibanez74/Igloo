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
 * Without a connection that fetch waits for one, and a page that awaits it
 * waits too, so the read fails at once instead. The load error card says why
 * and reopens the page when the connection is back; the request itself goes
 * out then too. An in-page change does not await its reads (`loadOnEntry`),
 * and stays with the page as before.
 */
export function loadStatic<TQueryFnData, TError, TData, TQueryData, TQueryKey extends QueryKey>(
  queryClient: QueryClient,
  options: QueryExecuteOptions<TQueryFnData, TError, TData, TQueryData, TQueryKey>,
) {
  const load = queryClient.query({ ...options, staleTime: "static" });
  const state = queryClient.getQueryState(options.queryKey);
  // Back online a read can still be held, behind what the reader changed
  // offline: that one is about to go out.
  if (state?.fetchStatus !== "paused" || state.data !== undefined || onlineManager.isOnline()) {
    return load;
  }

  const failure = new ApiFailureError(NETWORK_ERROR);
  markFailedOffline(failure);
  const failed: typeof load = Promise.reject(failure);
  // Not every loader awaits its read, and none awaits the held one now.
  void failed.catch(noop);
  void load.catch(noop);
  return failed;
}
