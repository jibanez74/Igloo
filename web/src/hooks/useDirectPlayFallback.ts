import { useEffect, useEffectEvent, useRef } from "react";
import type { RefObject } from "react";
import { DIRECT_PLAY_STALL_TIMEOUT_MS } from "@/lib/constants";
import {
  shouldDirectPlayFallback,
  type DirectPlayFallbackTrigger,
} from "@/lib/video-playback";
import type { StreamModeId } from "@/types/playback";

type DirectPlayFallbackOptions = {
  streamWindowKey: string;
  videoRef: RefObject<HTMLVideoElement | null>;
  isHlsPlayback: boolean;
  resolvedMode: StreamModeId;
  techLoaded: boolean;
  directAvailable: boolean;
  playerMounted: boolean;
  onFallback: () => void;
};

/**
 * One attempt per stream window: a re-selected direct after a fallback gets
 * exactly one more. The stall guard covers failures without a MediaError.
 */
export function useDirectPlayFallback({
  streamWindowKey,
  videoRef,
  isHlsPlayback,
  resolvedMode,
  techLoaded,
  directAvailable,
  playerMounted,
  onFallback,
}: DirectPlayFallbackOptions) {
  const attemptedRef = useRef(false);

  useEffect(() => {
    attemptedRef.current = false;
  }, [streamWindowKey]);

  const attemptFallback = (
    trigger: DirectPlayFallbackTrigger | null | undefined,
  ): boolean => {
    const shouldFallback = shouldDirectPlayFallback({
      trigger,
      isHlsPlayback,
      resolvedMode,
      techLoaded,
      directAvailable,
      alreadyAttempted: attemptedRef.current,
    });
    if (!shouldFallback) return false;

    attemptedRef.current = true;
    onFallback();
    return true;
  };

  const fireStallFallback = useEffectEvent(() => {
    attemptFallback("stall");
  });

  const stallGuardArmed =
    playerMounted &&
    !isHlsPlayback &&
    resolvedMode === "direct" &&
    techLoaded &&
    directAvailable;

  // Disarmed on loadedmetadata, not progress: a paused player makes none,
  // and the silent-stall failures never reach metadata.
  useEffect(() => {
    if (!stallGuardArmed) return;
    const video = videoRef.current;
    if (!video) return;
    if (video.readyState >= HTMLMediaElement.HAVE_METADATA) return;

    const timer = window.setTimeout(() => {
      fireStallFallback();
    }, DIRECT_PLAY_STALL_TIMEOUT_MS);
    const disarm = () => window.clearTimeout(timer);

    video.addEventListener("loadedmetadata", disarm, { once: true });
    return () => {
      video.removeEventListener("loadedmetadata", disarm);
      window.clearTimeout(timer);
    };
  }, [stallGuardArmed, streamWindowKey, videoRef]);

  return { handleNativeError: attemptFallback };
}
