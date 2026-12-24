import { useEffect, useEffectEvent, useSyncExternalStore } from "react";
import type { RefObject } from "react";
import { AUDIO_SEEK_STEP_SECONDS } from "@/lib/constants";
import { resumeMediaElement } from "@/lib/audio-utils";
import {
  absoluteArtworkUrl,
  claimMediaSession,
  clearMediaSessionPosition,
  getMediaSessionOwner,
  mediaSessionSupported,
  ownsMediaSession,
  releaseMediaSession,
  subscribeMediaSessionOwner,
} from "@/lib/media-session";

const MUSIC_SESSION = Symbol("music");

function trackMetadata(
  trackTitle: string | null,
  albumTitle: string,
  albumCover: string | null,
  musicianName: string | null,
) {
  if (trackTitle === null || typeof MediaMetadata === "undefined") {
    return null;
  }

  const artworkUrl = absoluteArtworkUrl(albumCover);
  return new MediaMetadata({
    title: trackTitle,
    artist: musicianName ?? albumTitle,
    album: albumTitle,
    artwork: artworkUrl ? [{ src: artworkUrl }] : [],
  });
}

function positionStateSupported() {
  return (
    mediaSessionSupported() && typeof navigator.mediaSession?.setPositionState === "function"
  );
}

type AudioMediaSessionOptions = {
  audioRef: RefObject<HTMLAudioElement | null>;

  // Primitives only: queue rebuilds allocate fresh track objects, which would
  // re-register the OS handlers for nothing.
  currentTrackId: number | null;
  trackTitle: string | null;
  albumTitle: string;
  albumCover: string | null;
  musicianName: string | null;
  isPlaying: boolean;

  onStop: () => void;
  onPrevious: () => void;
  onNext: () => void;
  onSeekBy: (offsetSeconds: number) => void;
};

export function useAudioMediaSession({
  audioRef,
  currentTrackId,
  trackTitle,
  albumTitle,
  albumCover,
  musicianName,
  isPlaying,
  onStop,
  onPrevious,
  onNext,
  onSeekBy,
}: AudioMediaSessionOptions) {
  const handlePlay = useEffectEvent(() => {
    void resumeMediaElement(audioRef.current);
  });

  const handlePause = useEffectEvent(() => {
    audioRef.current?.pause();
  });

  const handleStop = useEffectEvent(() => {
    onStop();
  });

  const handlePrevious = useEffectEvent(() => {
    onPrevious();
  });

  const handleNext = useEffectEvent(() => {
    onNext();
  });

  const handleSeekBackward = useEffectEvent(
    ({ seekOffset }: { seekOffset?: number }) => {
      onSeekBy(-(seekOffset ?? AUDIO_SEEK_STEP_SECONDS));
    },
  );

  const handleSeekForward = useEffectEvent(
    ({ seekOffset }: { seekOffset?: number }) => {
      onSeekBy(seekOffset ?? AUDIO_SEEK_STEP_SECONDS);
    },
  );

  const handleSeekTo = useEffectEvent(({ seekTime }: { seekTime?: number }) => {
    const audio = audioRef.current;
    if (!audio || seekTime == null) return;

    audio.currentTime = seekTime;
  });

  const claimSession = useEffectEvent(() => {
    claimMediaSession(
      MUSIC_SESSION,
      trackMetadata(trackTitle, albumTitle, albumCover, musicianName),
      {
        play: handlePlay,
        pause: handlePause,
        stop: handleStop,
        previoustrack: handlePrevious,
        nexttrack: handleNext,
        seekbackward: handleSeekBackward,
        seekforward: handleSeekForward,
        seekto: handleSeekTo,
      },
    );
    // A paused track fires no timeupdate, so publish its timeline now.
    if (audioRef.current) syncMediaSessionPosition(audioRef.current);
  });

  // A video page claims the controls; music reclaims them when the owner turns
  // null, paused or playing, since nothing about the track changes then.
  const sessionOwner = useSyncExternalStore(
    subscribeMediaSessionOwner,
    getMediaSessionOwner,
    getMediaSessionOwner,
  );
  const heldByMusicOrFree = sessionOwner === null || sessionOwner === MUSIC_SESSION;

  useEffect(() => {
    if (!mediaSessionSupported()) return;

    // Otherwise the last track keeps showing after the player closes.
    if (currentTrackId === null) {
      releaseMediaSession(MUSIC_SESSION);
      return;
    }
    if (heldByMusicOrFree) claimSession();
  }, [currentTrackId, trackTitle, albumCover, albumTitle, musicianName, heldByMusicOrFree]);

  // Keyed on the play transition: a video claims the controls while music's own
  // pause is still on its way, and must not lose them back then.
  useEffect(() => {
    if (!mediaSessionSupported()) return;
    if (isPlaying && currentTrackId !== null) claimSession();
  }, [isPlaying, currentTrackId]);

  useEffect(() => {
    if (!ownsMediaSession(MUSIC_SESSION)) return;

    navigator.mediaSession.playbackState = isPlaying ? "playing" : "paused";
  }, [isPlaying, currentTrackId, sessionOwner]);

  useEffect(() => () => releaseMediaSession(MUSIC_SESSION), []);
}

export function syncMediaSessionPosition(audio: HTMLAudioElement) {
  if (!positionStateSupported() || !ownsMediaSession(MUSIC_SESSION)) {
    return;
  }

  // None while a track loads, or once it failed to: the last one's must not stay.
  const audioDuration = audio.duration;
  if (!Number.isFinite(audioDuration) || audioDuration <= 0) {
    clearMediaSessionPosition();
    return;
  }

  const currentPosition = Number.isFinite(audio.currentTime) ? audio.currentTime : 0;
  const playbackRate =
    Number.isFinite(audio.playbackRate) && audio.playbackRate > 0 ? audio.playbackRate : 1;

  // Optional chaining inside a try stops the React Compiler compiling this.
  if (typeof navigator.mediaSession.setPositionState !== "function") {
    return;
  }
  const position = Math.max(0, Math.min(currentPosition, audioDuration));

  try {
    navigator.mediaSession.setPositionState({ duration: audioDuration, playbackRate, position });
  } catch {
    // Some browsers expose Media Session but reject position updates.
  }
}

