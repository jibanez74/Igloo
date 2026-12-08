import type { QueryClient } from "@tanstack/react-query";
import {
  CONTINUE_WATCHING_KEY,
  EPISODE_KEY,
  PLAYBACK_EXIT_SYNC_TIMEOUT_MS,
  SHOW_SEASON_EPISODES_KEY,
} from "@/lib/constants";
import { mediaWatchProgressQueryKey } from "@/lib/query-opts";
import type { PlaybackMediaRef } from "@/types/playback";

type PlaybackLocation = {
  routeId: string;
  pathname: string;
};

type PlaybackExitSyncOptions = {
  pausePlayback: () => void;
  flushProgress: () => Promise<void>;
  refreshWatchQueries: () => Promise<unknown>;
  onSaveError: () => void;
};

// Every progress refresh or reset reads this set: one that skipped continue
// watching left an episode resumable on Home.
export function watchListQueryKeys(media: PlaybackMediaRef) {
  return media.kind === "movie"
    ? [[CONTINUE_WATCHING_KEY]]
    : [[CONTINUE_WATCHING_KEY], [SHOW_SEASON_EPISODES_KEY]];
}

// An entry's `next_episode` carries that episode's resume position, so saving
// an episode stales the entry of the one before it, which the caller cannot
// name: every cached episode is marked stale. No refetch: the playing episode
// keeps the entry it shows.
export function markNextEpisodesStale(
  queryClient: QueryClient,
  media: PlaybackMediaRef,
) {
  if (media.kind !== "episode") return Promise.resolve();
  return queryClient.invalidateQueries({
    queryKey: [EPISODE_KEY],
    refetchType: "none",
  });
}

// Exit refetches the lists even while inactive, since the page being returned
// to is not mounted yet; a mounted toggle passes "active".
export function refreshWatchQueries(
  queryClient: QueryClient,
  media: PlaybackMediaRef,
  { refetchType = "all" }: { refetchType?: "all" | "active" } = {},
) {
  return Promise.all([
    ...watchListQueryKeys(media).map(queryKey =>
      queryClient.invalidateQueries({ queryKey, refetchType }),
    ),
    queryClient.invalidateQueries({
      queryKey: mediaWatchProgressQueryKey(media),
    }),
    markNextEpisodesStale(queryClient, media),
  ]);
}

export function staysOnCurrentPlayback(
  current: PlaybackLocation,
  next: PlaybackLocation,
) {
  return current.routeId === next.routeId && current.pathname === next.pathname;
}

export async function synchronizePlaybackExit({
  pausePlayback,
  flushProgress,
  refreshWatchQueries,
  onSaveError,
}: PlaybackExitSyncOptions) {
  pausePlayback();

  const synchronization = (async () => {
    try {
      await flushProgress();
    } catch {
      onSaveError();
    }

    try {
      await refreshWatchQueries();
    } catch {
      // Navigation should not be trapped if refreshing the queries fails.
    }
  })();

  let timeoutId: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<void>((resolve) => {
    timeoutId = setTimeout(resolve, PLAYBACK_EXIT_SYNC_TIMEOUT_MS);
  });

  try {
    await Promise.race([synchronization, timeout]);
  } finally {
    if (timeoutId !== undefined) clearTimeout(timeoutId);
  }
}
