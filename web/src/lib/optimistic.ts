import type { DataTag, QueryClient, QueryKey } from "@tanstack/react-query";
import type { MutationSession } from "@/hooks/useSessionMutation";

export type OptimisticSnapshot<TData> = { previous: TData | undefined };

/**
 * Cancels the entry's fetch in flight first (it would land over the write).
 * Resolves undefined, writing nothing, when the session ended meanwhile.
 * For an entry several mutations edit at once, restore the one row instead:
 * the whole snapshot would undo the others.
 */
export async function writeOptimistically<TData, TError>(
  queryClient: QueryClient,
  queryKey: DataTag<QueryKey, TData, TError>,
  session: MutationSession,
  next: (previous: TData | undefined) => TData | undefined,
): Promise<OptimisticSnapshot<TData> | undefined> {
  await queryClient.cancelQueries({ queryKey });
  if (session.ended()) return undefined;
  const previous = queryClient.getQueryData(queryKey);
  const written = next(previous);
  if (written !== undefined) queryClient.setQueryData(queryKey, written);
  return { previous };
}

/** With nothing cached before the write, the entry refetches. */
export function restoreOptimistic<TData, TError>(
  queryClient: QueryClient,
  queryKey: DataTag<QueryKey, TData, TError>,
  snapshot: OptimisticSnapshot<TData> | undefined,
) {
  if (snapshot === undefined) return;
  if (snapshot.previous === undefined) {
    void queryClient.invalidateQueries({ queryKey });
    return;
  }
  queryClient.setQueryData(queryKey, snapshot.previous);
}
