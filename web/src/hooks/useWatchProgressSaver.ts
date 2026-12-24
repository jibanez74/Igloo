import { useEffect, useEffectEvent, useRef } from "react";
import type { RefObject } from "react";
import {
  createPlaybackSessionId,
  persistWatchProgress,
  shouldPersistWatchProgress,
} from "@/lib/video-playback";
import { WATCH_PROGRESS_SAVE_INTERVAL_MS } from "@/lib/constants";
import { showActionFailed } from "@/lib/toast-helpers";
import type { PlaybackMediaRef } from "@/types/playback";

type WatchProgressSaverOptions = {
  media: PlaybackMediaRef;
  playing: boolean;
  currentTimeRef: RefObject<number>;
  durationRef: RefObject<number>;
  /** HLS reports its duration late; without this, early exit saves drop. */
  fallbackDurationSec?: number;
  /** False during the pre-roll: no save of any kind may run. */
  enabled?: boolean;
};

export function useWatchProgressSaver({
  media,
  playing,
  currentTimeRef,
  durationRef,
  fallbackDurationSec,
  enabled = true,
}: WatchProgressSaverOptions) {
  const pendingSaveRef = useRef<Promise<void> | null>(null);
  const fallbackDurationRef = useRef(fallbackDurationSec ?? 0);
  const saveSessionIdRef = useRef<string | null>(null);
  const saveSequenceRef = useRef(0);
  // Each page load is a new save session and the server takes its writes, so
  // re-reporting an old position (a paused tab closed after watching on the
  // TV) would roll progress back. Only a moved position is reported, and the
  // first only once the media has played; `seq` lets a failure clear its own.
  const lastReportRef = useRef<{ sec: number; seq: number; settled: boolean } | null>(null);
  const playedRef = useRef(false);
  const { kind, id } = media;

  if (saveSessionIdRef.current === null) {
    saveSessionIdRef.current = createPlaybackSessionId();
  }

  useEffect(() => {
    fallbackDurationRef.current = fallbackDurationSec ?? 0;
  }, [fallbackDurationSec]);

  useEffect(() => {
    if (playing && enabled) playedRef.current = true;
  }, [playing, enabled]);

  const effectiveDurationSec = () => {
    if (durationRef.current > 0) return durationRef.current;
    return fallbackDurationRef.current;
  };

  const hasNewProgress = (progressSec: number) => {
    const report = lastReportRef.current;
    if (report === null) return playedRef.current;
    return Math.abs(progressSec - report.sec) >= 1;
  };

  const forgetFailedReport = (saveSequence: number) => {
    if (lastReportRef.current?.seq === saveSequence) {
      lastReportRef.current = null;
    }
  };

  // Reports nothing when not sent, so the position is saved once it can be.
  const queueProgressSave = (progressSec: number, durationSec: number) => {
    if (!shouldPersistWatchProgress(progressSec, durationSec)) {
      return Promise.resolve();
    }
    const saveSequence = ++saveSequenceRef.current;
    const previous = pendingSaveRef.current;
    lastReportRef.current = { sec: progressSec, seq: saveSequence, settled: false };
    const save = (async () => {
      await previous;
      try {
        await persistWatchProgress(
          { kind, id },
          progressSec,
          durationSec,
          saveSessionIdRef.current!,
          saveSequence,
        );
      } catch (error) {
        forgetFailedReport(saveSequence);
        throw error;
      }
      const report = lastReportRef.current;
      if (report?.seq === saveSequence) report.settled = true;
    })();
    pendingSaveRef.current = (async () => {
      try {
        await save;
      } catch {
        // The chain only orders saves; each caller handles its own failure.
      }
    })();
    return save;
  };

  // The exit refreshes the watch queries once this resolves, so wait for the
  // pending save and retry if it failed.
  const saveIfNewProgress = async () => {
    // The title can end meanwhile, which moves the position and queues a save.
    let awaited: typeof pendingSaveRef.current | undefined;
    while (!hasNewProgress(currentTimeRef.current)) {
      if (awaited === pendingSaveRef.current) return;
      awaited = pendingSaveRef.current;
      await awaited;
    }
    await queueProgressSave(currentTimeRef.current, effectiveDurationSec());
  };

  const saveOnInterval = useEffectEvent(async () => {
    try {
      await saveIfNewProgress();
    } catch {
      // Silent background save failure; pause/end handlers surface failures when needed.
    }
  });

  useEffect(() => {
    if (!playing || !enabled) return;
    const interval = window.setInterval(() => {
      void saveOnInterval();
    }, WATCH_PROGRESS_SAVE_INTERVAL_MS);
    return () => {
      window.clearInterval(interval);
    };
  }, [playing, enabled]);

  // visibilitychange and pagehide usually both fire; some platforms deliver
  // only one. An ordinary save in flight does not count: unload can cancel it.
  const flushKeepalive = useEffectEvent(async () => {
    const progressSec = currentTimeRef.current;
    const report = lastReportRef.current;
    if (
      report === null
        ? !playedRef.current
        : report.settled && Math.abs(progressSec - report.sec) < 1
    ) {
      return;
    }
    const durationSec = effectiveDurationSec();
    if (!shouldPersistWatchProgress(progressSec, durationSec)) return;

    const saveSequence = ++saveSequenceRef.current;
    lastReportRef.current = { sec: progressSec, seq: saveSequence, settled: true };
    const sent = await persistWatchProgress(
      { kind, id },
      progressSec,
      durationSec,
      saveSessionIdRef.current!,
      saveSequence,
      { keepalive: true },
    );
    if (!sent) forgetFailedReport(saveSequence);
  });

  useEffect(() => {
    if (!enabled) return;

    const handleVisibilityChange = () => {
      if (document.visibilityState !== "hidden") return;
      void flushKeepalive();
    };
    const handlePageHide = () => {
      void flushKeepalive();
    };

    document.addEventListener("visibilitychange", handleVisibilityChange);
    window.addEventListener("pagehide", handlePageHide);
    return () => {
      document.removeEventListener("visibilitychange", handleVisibilityChange);
      window.removeEventListener("pagehide", handlePageHide);
    };
  }, [enabled]);

  const handlePauseSave = async () => {
    if (!enabled) return;
    try {
      await saveIfNewProgress();
    } catch {
      // Best effort on pause; avoid interrupting playback UI with repeated toasts.
    }
  };

  // Completion must not depend on an earlier save succeeding.
  const handleEndedSave = async () => {
    if (!enabled) return;
    const durationSec = effectiveDurationSec();
    // The stream can end well before the stored duration. A save on the way out
    // must not put that earlier position over the completion.
    currentTimeRef.current = durationSec;
    try {
      await queueProgressSave(durationSec, durationSec);
    } catch {
      showActionFailed("save watch progress", `Unable to mark this ${kind} as watched.`);
    }
  };

  const flushProgress = () => {
    if (!enabled) return Promise.resolve();
    return saveIfNewProgress();
  };
  return { handlePauseSave, handleEndedSave, flushProgress };
}
