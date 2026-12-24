import { useEffect, useEffectEvent, useRef, useState, useSyncExternalStore } from "react";
import type { RefObject } from "react";
import {
  absoluteArtworkUrl,
  claimMediaSession,
  getMediaSessionOwner,
  mediaSessionSupported,
  releaseMediaSession,
  subscribeMediaSessionOwner,
  updateMediaSessionMetadata,
} from "@/lib/media-session";

type VideoMediaSessionOptions = {
  videoRef?: RefObject<HTMLVideoElement | null>;
  title: string;
  artist?: string;
  artworkUrl?: string | null;
  currentTime: number;
  duration: number;
  playing: boolean;
  enabled?: boolean;
  seekStepSec?: number;
  onPlay: () => void | Promise<void>;
  onPause: () => void;
  onSeek: (time: number) => void;
  /** For a surface whose `currentTime` can be older than its real position. */
  onSeekBy?: (offsetSec: number) => void;
};

const DEFAULT_SEEK_STEP_SEC = 10;

/**
 * The OS extrapolates from the last report: resend on drift, or when
 * duration, rate or play state change.
 */
const MEDIA_SESSION_POSITION_MIN_DELTA_SEC = 5;

function videoMetadata(
  title: string,
  artist: string | undefined,
  artworkUrl: string | null | undefined,
) {
  if (typeof MediaMetadata === "undefined") return null;

  const artwork = absoluteArtworkUrl(artworkUrl);
  return new MediaMetadata({ title, artist, artwork: artwork ? [{ src: artwork }] : [] });
}

function safePositionState(duration: number, position: number, playbackRate: number) {
  if (!(duration > 0) || !Number.isFinite(duration)) return null;
  return {
    duration,
    playbackRate: playbackRate > 0 ? playbackRate : 1,
    position: Math.max(0, Math.min(position, duration)),
  };
}

export function useVideoMediaSession({
  videoRef,
  title,
  artist,
  artworkUrl,
  currentTime,
  duration,
  playing,
  enabled = true,
  seekStepSec = DEFAULT_SEEK_STEP_SEC,
  onPlay,
  onPause,
  onSeek,
  onSeekBy,
}: VideoMediaSessionOptions) {
  const handlePlay = useEffectEvent(() => {
    void onPlay();
  });

  const handlePause = useEffectEvent(() => {
    onPause();
  });

  const handleSeekBackward = useEffectEvent(
    ({ seekOffset }: MediaSessionActionDetails) => {
      const offsetSec = seekOffset ?? seekStepSec;
      if (onSeekBy) {
        onSeekBy(-offsetSec);
        return;
      }
      onSeek(Math.max(0, currentTime - offsetSec));
    },
  );

  const handleSeekForward = useEffectEvent(
    ({ seekOffset }: MediaSessionActionDetails) => {
      const offsetSec = seekOffset ?? seekStepSec;
      if (onSeekBy) {
        onSeekBy(offsetSec);
        return;
      }
      const targetTime = currentTime + offsetSec;
      onSeek(duration > 0 ? Math.min(targetTime, duration) : targetTime);
    },
  );

  const handleSeekTo = useEffectEvent(
    ({ seekTime }: MediaSessionActionDetails) => {
      if (seekTime == null) return;
      onSeek(duration > 0 ? Math.min(Math.max(0, seekTime), duration) : seekTime);
    },
  );

  // Held while the surface is enabled: a metadata change only replaces the
  // metadata, so the play state and timeline stay published.
  const [sessionToken] = useState(() => Symbol("video"));
  const sessionOwner = useSyncExternalStore(
    subscribeMediaSessionOwner,
    getMediaSessionOwner,
    getMediaSessionOwner,
  );
  const ownsSession = sessionOwner === sessionToken;
  const sessionFree = sessionOwner === null;

  const claimSession = useEffectEvent(() => {
    claimMediaSession(
      sessionToken,
      videoMetadata(title, artist, artworkUrl),
      {
        play: handlePlay,
        pause: handlePause,
        seekbackward: handleSeekBackward,
        seekforward: handleSeekForward,
        seekto: handleSeekTo,
      },
    );
  });

  useEffect(() => {
    if (!enabled || !mediaSessionSupported()) return;

    claimSession();
    return () => releaseMediaSession(sessionToken);
  }, [enabled, sessionToken]);

  // Music played over this video and closed: take the controls back.
  useEffect(() => {
    if (enabled && sessionFree && mediaSessionSupported()) claimSession();
  }, [enabled, sessionFree]);

  useEffect(() => {
    if (!enabled) return;

    updateMediaSessionMetadata(sessionToken, videoMetadata(title, artist, artworkUrl));
  }, [artist, artworkUrl, enabled, sessionToken, title]);

  useEffect(() => {
    if (!enabled || !ownsSession) return;

    navigator.mediaSession.playbackState = playing ? "playing" : "paused";
  }, [enabled, ownsSession, playing]);

  const lastReportedPositionRef = useRef<{
    position: number;
    duration: number;
    playbackRate: number;
    playing: boolean;
  } | null>(null);

  useEffect(() => {
    // A claim cleared the previous owner's timeline, so the next report must
    // not be skipped as redundant.
    if (!enabled || !ownsSession) {
      lastReportedPositionRef.current = null;
      return;
    }

    const video = videoRef?.current;
    const state = safePositionState(duration, currentTime, video?.playbackRate ?? 1);
    if (!state) return;

    const last = lastReportedPositionRef.current;
    const isRedundantUpdate =
      last !== null && last.duration === state.duration &&
      last.playbackRate === state.playbackRate &&
      last.playing === playing &&
      Math.abs(state.position - last.position) < MEDIA_SESSION_POSITION_MIN_DELTA_SEC;
    if (isRedundantUpdate) return;

    try {
      navigator.mediaSession.setPositionState?.(state);
      lastReportedPositionRef.current = { ...state, playing };
    } catch {
      // Some mobile browsers expose Media Session but reject position updates.
    }
  }, [currentTime, duration, enabled, ownsSession, playing, videoRef]);
}
