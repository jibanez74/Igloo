import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import type { RefObject } from "react";
import { DIRECT_PLAY_STALL_TIMEOUT_MS } from "@/lib/constants";
import {
  createStreamWindowController,
  type StreamWindowDecision,
  type ViewerStreamInputs,
} from "@/lib/stream-window";
import { clearTimeoutRef } from "@/lib/utils";
import { stopHlsPlaybackSession } from "@/lib/video-playback";
import { useHlsSessionKeepalive } from "@/hooks/useHlsSessionKeepalive";
import type { PlaybackMediaRef } from "@/types/playback";

/**
 * A viewer's own stream: it can fall back to another mode, rebase on a far
 * seek, and its HLS session is stopped when the viewer leaves.
 */
type ViewerStream = Omit<
  ViewerStreamInputs,
  "isHls" | "newerElementSeekPending"
> & {
  media: PlaybackMediaRef;
  playbackSessionId: string;
  videoRef: RefObject<HTMLVideoElement | null>;
  /** Where the viewer is, for a session the keepalive finds lost. */
  positionSec: () => number;
};

type StreamWindowOptions = {
  /** Mode, tracks, session and start: a change is a new stream window. */
  windowKey: string;
  streamUrl: string;
  isHls: boolean;
  /** A player is loading or playing the stream. */
  active: boolean;
  onDecision: (decision: StreamWindowDecision) => void;
  /**
   * Omitted in a watch room: its stream keeps the room's mode and start, the
   * room sync restores the position, and the session belongs to the room.
   */
  viewer?: ViewerStream;
};

/**
 * One stream window's failure handling: the player's reports and the viewer's
 * seeks go in, and `onDecision` says what to do. See `lib/stream-window.ts`.
 */
export function useStreamWindow({
  windowKey,
  streamUrl,
  isHls,
  active,
  onDecision,
  viewer,
}: StreamWindowOptions) {
  const [controller] = useState(createStreamWindowController);
  const view = useSyncExternalStore(controller.subscribe, controller.getView);
  // Written by the player while its element settles a viewer seek.
  const pendingElementSeekOrderRef = useRef<number | null>(null);

  // At commit, as an effect event would be: a stall or retry timer that fires
  // before the passive effects must see the mode the viewer just chose.
  useLayoutEffect(() => {
    controller.sync({
      windowKey,
      onDecision,
      viewer: viewer && {
        ...viewer,
        isHls,
        newerElementSeekPending: (order) =>
          (pendingElementSeekOrderRef.current ?? 0) > order,
      },
    });
  });

  // Passive, so the window changes in the flush that tears the old player
  // down: until then its reports, a settling element seek among them, are
  // still the failed stream's.
  useEffect(() => {
    controller.enterWindow(windowKey);
  }, [controller, windowKey]);

  useEffect(() => {
    return () => {
      controller.dispose();
    };
  }, [controller]);

  const videoRef = viewer?.videoRef;
  const stallGuardArmed =
    active &&
    !isHls &&
    viewer?.resolvedMode === "direct" &&
    viewer.techLoaded &&
    viewer.directAvailable;

  // Disarmed on loadedmetadata, not progress: a paused player makes none,
  // and the silent-stall failures never reach metadata.
  useEffect(() => {
    if (!stallGuardArmed) return;
    const video = videoRef?.current;
    if (!video) return;
    if (video.readyState >= HTMLMediaElement.HAVE_METADATA) return;

    const timer = window.setTimeout(() => {
      controller.directPlayStalled();
    }, DIRECT_PLAY_STALL_TIMEOUT_MS);
    const disarm = () => window.clearTimeout(timer);

    video.addEventListener("loadedmetadata", disarm, { once: true });
    return () => {
      video.removeEventListener("loadedmetadata", disarm);
      window.clearTimeout(timer);
    };
  }, [stallGuardArmed, windowKey, videoRef, controller]);

  const stopTimerRef = useRef<number | null>(null);
  const stopKind = viewer?.media.kind;
  const stopId = viewer?.media.id;
  const playbackSessionId = viewer?.playbackSessionId;

  useEffect(() => {
    if (
      !isHls ||
      stopKind === undefined ||
      stopId === undefined ||
      playbackSessionId === undefined
    ) {
      return;
    }

    clearTimeoutRef(stopTimerRef);

    let stopped = false;
    const stopSession = (keepalive: boolean) => {
      if (stopped) return;
      stopped = true;
      void stopHlsPlaybackSession(
        { kind: stopKind, id: stopId },
        playbackSessionId,
        { keepalive },
      );
    };

    const handlePageHide = (event: PageTransitionEvent) => {
      if (event.persisted) return;
      stopSession(true);
    };

    window.addEventListener("pagehide", handlePageHide);
    return () => {
      window.removeEventListener("pagehide", handlePageHide);
      if (stopped || stopTimerRef.current !== null) return;
      // Deferred a task, so Strict Mode's remount can cancel it.
      stopTimerRef.current = window.setTimeout(() => {
        stopTimerRef.current = null;
        stopSession(false);
      }, 0);
    };
  }, [isHls, stopKind, stopId, playbackSessionId]);

  const positionSec = viewer?.positionSec;
  // Paused while waiting for capacity: a refresh-only ping would read the
  // missing session as lost.
  useHlsSessionKeepalive({
    enabled: isHls && active && !view.waitingForCapacity,
    streamUrl,
    onSessionLost: positionSec
      ? () => controller.sessionLost(positionSec())
      : undefined,
  });

  return {
    waitingForCapacity: view.waitingForCapacity,
    recoveryAttempt: view.recoveryAttempt,
    pendingElementSeekOrderRef,
    nativeError: controller.nativeError,
    playerError: controller.playerError,
    decodeFailure: controller.decodeFailure,
    sessionLost: controller.sessionLost,
    capacityBusy: controller.capacityBusy,
    manifestLoaded: controller.manifestLoaded,
    seekTo: controller.seekTo,
    elementSeekSettled: (fromSec: number, toSec: number, order: number) =>
      controller.elementSeekSettled(windowKey, fromSec, toSec, order),
    rebasePending: controller.rebasePending,
    resetRecovery: controller.resetRecovery,
  };
}
