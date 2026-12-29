import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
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
type ViewerStream = Omit<ViewerStreamInputs, "isHls"> & {
  media: PlaybackMediaRef;
  playbackSessionId: string;
  videoRef: RefObject<HTMLVideoElement | null>;
};

type StreamWindowOptions = {
  /** Mode, tracks, session and start: a change is a new stream window. */
  windowKey: string;
  streamUrl: string;
  /** A watch room's window of its stream. */
  roomWindow?: number;
  isHls: boolean;
  /** A player is loading or playing the stream. */
  active: boolean;
  onDecision: (decision: StreamWindowDecision) => void;
  /**
   * Omitted in a watch room: the server moves its stream, the room sync
   * restores the position, and the session belongs to the room.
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
  roomWindow,
  isHls,
  active,
  onDecision,
  viewer,
}: StreamWindowOptions) {
  const [controller] = useState(createStreamWindowController);
  const view = useSyncExternalStore(controller.subscribe, controller.getView);

  // At commit, as an effect event would be: a stall or retry timer that fires
  // before the passive effects must see the mode the viewer just chose.
  useLayoutEffect(() => {
    controller.sync({ windowKey, onDecision, viewer: viewer && { ...viewer, isHls } });
  });

  // Passive, so the window changes in the flush that tears the old player
  // down: until then its reports, a settling seek among them, are still the
  // failed stream's. A reload changes the URL alone.
  useEffect(() => {
    controller.enterWindow(windowKey, roomWindow);
    // The next source asks for itself: a room can move to one during the wait.
    return controller.cancelCapacityRetry;
  }, [controller, windowKey, roomWindow, streamUrl]);

  useEffect(() => {
    return () => {
      controller.dispose();
    };
  }, [controller]);

  const videoRef = viewer?.videoRef;
  const stallGuardArmed =
    active && !isHls && viewer?.resolvedMode === "direct" && viewer.techLoaded &&
    viewer.directAvailable;

  // Disarmed on loadedmetadata, not progress: a paused player makes none,
  // and the silent-stall failures never reach metadata.
  useEffect(() => {
    if (!stallGuardArmed) return;
    const video = videoRef?.current;
    if (!video) return;
    if (video.readyState >= HTMLMediaElement.HAVE_METADATA) return;

    let timer: number | undefined;
    // Browsers hold a hidden tab's load back until it is shown.
    const arm = () => {
      window.clearTimeout(timer);
      if (document.visibilityState === "hidden") return;
      timer = window.setTimeout(() => {
        controller.directPlayStalled();
      }, DIRECT_PLAY_STALL_TIMEOUT_MS);
    };
    const disarm = () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", arm);
      video.removeEventListener("loadedmetadata", disarm);
    };

    arm();
    document.addEventListener("visibilitychange", arm);
    video.addEventListener("loadedmetadata", disarm);
    return disarm;
  }, [stallGuardArmed, windowKey, videoRef, controller]);

  const stopTimerRef = useRef<number | null>(null);
  const stopKind = viewer?.media.kind;
  const stopId = viewer?.media.id;
  const playbackSessionId = viewer?.playbackSessionId;

  useEffect(() => {
    if (
      !isHls || stopKind === undefined || stopId === undefined || playbackSessionId === undefined
    ) {
      return;
    }

    clearTimeoutRef(stopTimerRef);

    let stopped = false;
    const stopSession = (keepalive: boolean) => {
      if (stopped) return;
      stopped = true;
      void stopHlsPlaybackSession({ kind: stopKind, id: stopId }, playbackSessionId, { keepalive });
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
    onSessionLost: positionSec ? () => controller.sessionLost(positionSec()) : undefined,
  });
  return {
    waitingForCapacity: view.waitingForCapacity,
    recoveryAttempt: view.recoveryAttempt,
    nativeError: controller.nativeError,
    playerError: controller.playerError,
    decodeFailure: controller.decodeFailure,
    sessionLost: controller.sessionLost,
    capacityBusy: controller.capacityBusy,
    manifestLoaded: controller.manifestLoaded,
    seekOutsideSession: controller.seekOutsideSession,
    roomMovedOn: controller.roomMovedOn,
    resetRecovery: controller.resetRecovery,
  };
}
