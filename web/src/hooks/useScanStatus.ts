import { useEffect, useRef, useSyncExternalStore } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { scanStatusQueryOpts } from "@/lib/query-opts";
import { ALBUM_DETAILS_KEY, MOVIES_STATS_KEY, MUSIC_STATS_KEY, SHOWS_STATS_KEY } from "@/lib/constants";
import { invalidateLibraryQueries, notifyArtworkChanged, type Library } from "@/lib/library-cache";
import type { MovieScanStatus, MusicScanStatus, ScanStatuses } from "@/types/settings";

const subscribeVisibility = (onChange: () => void) => {
  document.addEventListener("visibilitychange", onChange);
  return () => document.removeEventListener("visibilitychange", onChange);
};
const isVisible = () => document.visibilityState !== "hidden";

type ScanStatusLike = Pick<
  MovieScanStatus,
  "state" | "phase" | "scope" | "run_id" | "catalog_revision"
>;

type ScanStatusOptions = {
  enabled?: boolean;
  background?: boolean;
};

// 2 s while any scan runs, 10 s otherwise; in the background off the libraries
// page, idle reports once a minute, so scans started elsewhere are noticed.
export function useScanStatus({ enabled = true, background = false }: ScanStatusOptions = {}) {
  const visible = useSyncExternalStore(subscribeVisibility, isVisible);
  const query = useQuery({
    ...scanStatusQueryOpts(),
    enabled: enabled && visible,
    refetchOnMount: "always",
    refetchInterval: query => {
      if (!visible) return false;
      // A failing report keeps its last "running" data; back off rather than
      // retry every two seconds.
      if (query.state.status === "error") return 10_000;
      if (anyRunning(query.state.data)) return 2_000;
      return background ? 60_000 : 10_000;
    },
    refetchIntervalInBackground: false,
  });
  useLibraryScanRefresh(query.data?.movies, "movies", MOVIES_STATS_KEY);
  useLibraryScanRefresh(query.data?.music, "music", MUSIC_STATS_KEY);
  useLibraryScanRefresh(query.data?.shows, "shows", SHOWS_STATS_KEY);
  useMusicLookupsRefresh(query.data?.music, query.dataUpdatedAt);
  return query;
}

function anyRunning(statuses: ScanStatuses | undefined) {
  if (statuses === undefined) return false;
  const scanning = Object.values(statuses).some(status => status.state === "running");
  return scanning || statuses.music.lookups.state === "running";
}

const LOOKUP_REFRESH_MS = 15_000;

// The music worker changes covers after its scan ended, so the scan's refresh
// never sees them. Lists refresh at a pass's end, throttled while it runs, and
// when the revision moved with the worker idle in both polls. The audio queue
// refreshes its cover URLs only once scan and worker are both idle.
function useMusicLookupsRefresh(status: MusicScanStatus | undefined, polledAt: number) {
  const queryClient = useQueryClient();
  const previous = useRef<{ runId: string; scanState: string; lookups: string; revision: number; listedAt: number; listedRevision: number; coveredRevision: number } | null>(null);
  const runId = status?.run_id ?? "";
  const scanState = status?.state ?? "idle";
  const lookups = status?.lookups.state ?? "idle";
  const revision = status?.catalog_revision ?? 0;
  useEffect(() => {
    if (status === undefined) return;
    const last = previous.current;
    const now = Date.now();
    const current = { runId, scanState, lookups, revision, listedAt: last?.listedAt ?? now, listedRevision: last?.listedRevision ?? revision, coveredRevision: last?.coveredRevision ?? revision };
    previous.current = current;
    if (last === null) return;
    const coverDue = lookups === "idle" && scanState !== "running" && revision !== last.coveredRevision;
    if (coverDue) current.coveredRevision = revision;
    const moved = revision !== last.revision;
    const ended = last.lookups !== "idle" && lookups === "idle";
    const due = lookups === "running" && revision !== last.listedRevision && now - last.listedAt >= LOOKUP_REFRESH_MS;
    const passBetweenPolls = runId === last.runId && scanState !== "running" && last.scanState !== "running" && last.lookups === "idle" && lookups === "idle" && moved;
    // Before the queue is told, or it reads the covers the pass deleted.
    if (!ended && !due && !passBetweenPolls) {
      if (coverDue) {
        void queryClient.invalidateQueries({ queryKey: [ALBUM_DETAILS_KEY], refetchType: "none" });
        notifyArtworkChanged();
      }
      return;
    }
    current.listedAt = now;
    current.listedRevision = revision;
    invalidateLibraryQueries(queryClient, "music");
    if (coverDue) notifyArtworkChanged();
    // An unchanged report keeps its reference; the throttle still needs time.
  }, [queryClient, status, runId, scanState, lookups, revision, polledAt]);
}

// Watcher runs are often one file and several can end between polls, so the
// lists refresh once a run ended and the revision moved since the last refresh.
function useLibraryScanRefresh(status: ScanStatusLike | undefined, library: Library, statsKey: string) {
  const queryClient = useQueryClient();
  const revision = status?.catalog_revision ?? 0;
  const phase = status?.phase;
  const state = status?.state;
  const runId = status?.run_id;
  const watcherRun = status?.scope === "changes";
  const settledRevision = watcherRun && state !== "running" ? revision : undefined;

  // The server keeps the last run's id and revision, so the first report only
  // sets the baseline and marks stale without refetching; otherwise every
  // library query would replay right after the pages loaded.
  const seenRevision = useRef<number | null>(null);
  useEffect(() => {
    if (status === undefined) return;
    const previous = seenRevision.current;
    seenRevision.current = revision;
    if (revision > 0 && revision !== previous) {
      void queryClient.invalidateQueries(
        previous === null
          ? { queryKey: [statsKey], refetchType: "none" }
          : { queryKey: [statsKey] },
      );
    }
  }, [queryClient, statsKey, revision, status]);

  const seenRun = useRef<string | null>(null);
  const listedRevision = useRef(0);
  const listedRun = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (status === undefined) return;
    const run = `${runId ?? ""}|${phase ?? ""}|${state ?? ""}|${settledRevision ?? ""}`;
    const first = seenRun.current === null;
    if (run === seenRun.current) return;
    seenRun.current = run;
    if (first) {
      if (settledRevision !== undefined) {
        listedRevision.current = settledRevision;
        listedRun.current = runId;
      }
      if (runId) invalidateLibraryQueries(queryClient, library, { refetchType: "none" });
      return;
    }
    if (!runId) return;
    if (watcherRun) {
      if (settledRevision === undefined || settledRevision === listedRevision.current) return;
      // A finished run's later revision moves are useMusicLookupsRefresh's.
      if (runId === listedRun.current) return;
      listedRevision.current = settledRevision;
      listedRun.current = runId;
    }
    invalidateLibraryQueries(queryClient, library);
  }, [queryClient, library, phase, state, runId, watcherRun, settledRevision, status]);
}
