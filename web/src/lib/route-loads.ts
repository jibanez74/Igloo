import type { QueryClient, QueryExecuteOptions, QueryKey } from "@tanstack/react-query";
import { ApiFailureError, isApiFailure } from "@/lib/is-api-failure";
import { authUserQueryOpts } from "@/lib/query-opts";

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
 * With the session unchecked the shell shows its error card in the page's
 * place: the loads would delay the card, and cache failures for the page.
 */
export async function loadStatic<TQueryFnData, TError, TData, TQueryData, TQueryKey extends QueryKey>(
  queryClient: QueryClient,
  options: QueryExecuteOptions<TQueryFnData, TError, TData, TQueryData, TQueryKey>,
) {
  const session = queryClient.getQueryData(authUserQueryOpts().queryKey);
  if (isApiFailure(session)) throw new ApiFailureError(session);
  return queryClient.query({ ...options, staleTime: "static" });
}
