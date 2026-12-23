import { useRef, useState, useEffect, useEffectEvent, useLayoutEffect } from "react";
import type { QueueTrack } from "@/types/audio-player";
import MiniPlayerBar from "@/components/playback/MiniPlayerBar";
import NowPlayingDialog from "@/components/playback/NowPlayingDialog";
import { syncMediaSessionPosition, useAudioMediaSession } from "@/hooks/useAudioMediaSession";
import { useAudioPlaybackKeyboard } from "@/hooks/useAudioPlaybackKeyboard";
import {
  PLAY_BLOCKED_EVENT,
  playMediaElement,
  toggleMediaPlayback,
  unplayableTrackMessage,
} from "@/lib/audio-utils";
import { PLAYBACK_BLOCKED_MESSAGE } from "@/lib/constants";
import { readMusicVolume, storeMusicVolume } from "@/lib/music-volume";

type AudioPlayerProps = {
  track: QueueTrack | null;
  albumCover: string | null;
  albumTitle: string;
  musicianName: string | null;
  // "Track N of M".
  trackPosition: number;
  trackTotal: number;
  hasPrevious: boolean;
  hasNext: boolean;
  onPrevious: () => void;
  onNext: () => void;
  // The last track ended: the queue moves on if more tracks arrive.
  onQueueEnd?: () => void;
  onClose?: () => void;
  audioRef: React.RefObject<HTMLAudioElement | null>;
  isPlaying: boolean;
  onPlayStateChange: (playing: boolean) => void;
  isExpanded: boolean;
  onMinimize: () => void;
  onExpand: () => void;
  isKeyboardSuspended?: boolean;
};

const RESTART_THRESHOLD_SECONDS = 3;
const PREVIOUS_TRACK_ARIA_LABEL = "Previous track";

export default function AudioPlayer({
  track,
  albumCover,
  albumTitle,
  musicianName,
  trackPosition,
  trackTotal,
  hasPrevious,
  hasNext,
  onPrevious,
  onNext,
  onQueueEnd,
  onClose,
  audioRef,
  isPlaying,
  onPlayStateChange,
  isExpanded,
  onMinimize,
  onExpand,
  isKeyboardSuspended = false,
}: AudioPlayerProps) {
  const playPauseButtonRef = useRef<HTMLButtonElement>(null);
  const expandButtonRef = useRef<HTMLButtonElement>(null);
  const shouldRestoreExpandFocusRef = useRef(false);

  const [currentTime, setCurrentTime] = useState(0);
  const [duration, setDuration] = useState(0);
  // Driven by the <audio> element's loadstart/canplay/error events, not by a
  // state transition, so useTransition does not apply.
  // react-doctor-disable-next-line react-doctor/rendering-usetransition-loading
  const [isSourceLoading, setIsSourceLoading] = useState(false);
  // Cleared by the next load, of this track or another.
  const [sourceError, setSourceError] = useState<string | null>(null);
  // The refusal comes before the refused load's `loadstart`, and Safari can hold
  // the load itself back until the press, which a loading player ignores.
  const [isStartBlocked, setIsStartBlocked] = useState(false);
  const isLoading = isSourceLoading && !isStartBlocked;
  const playbackError = sourceError ?? (isStartBlocked ? PLAYBACK_BLOCKED_MESSAGE : null);

  const artist = musicianName || albumTitle;

  // The dialog's name already announces the track on open, so the live region
  // speaks only on later changes.
  const [announcement, setAnnouncement] = useState("");
  const [lastState, setLastState] = useState<{
    trackId: QueueTrack["id"] | null;
    isPlaying: boolean;
  }>({ trackId: track?.id ?? null, isPlaying });

  const currentTrackId = track?.id ?? null;
  if (currentTrackId !== lastState.trackId || isPlaying !== lastState.isPlaying) {
    const trackChanged = currentTrackId !== lastState.trackId;
    if (trackChanged) {
      // The <audio> persists, so the old position would show until new events.
      setCurrentTime(0);
      setDuration(0);
      setSourceError(null);
      setIsStartBlocked(false);
    }
    if (!track) {
      setAnnouncement("");
    } else if (trackChanged) {
      if (lastState.trackId !== null) {
        setAnnouncement(`Now playing: ${track.title} by ${artist}`);
      }
    } else if (isPlaying) {
      setAnnouncement("Playing");
    } else if (!playbackError) {
      // A failure stops playback too; its own announcement stays.
      setAnnouncement("Paused");
    }
    setLastState({ trackId: currentTrackId, isPlaying });
  }

  const nextAriaLabel = hasNext ? "Next track" : "No next track";
  const previousAriaLabel =
    hasPrevious && currentTime <= RESTART_THRESHOLD_SECONDS
      ? PREVIOUS_TRACK_ARIA_LABEL
      : "Restart track";
  const playPauseAriaLabel = isPlaying ? "Pause" : "Play";
  const streamUrl = track ? `/api/music/tracks/${track.id}/stream` : null;

  const seekBy = (offsetSeconds: number) => {
    const audio = audioRef.current;
    if (!audio) return;

    const totalDuration = audio.duration || duration;
    audio.currentTime = Math.min(totalDuration, Math.max(0, audio.currentTime + offsetSeconds));
  };

  // Restarts past the threshold, so the button never needs to be disabled.
  const playPrevious = () => {
    const audio = audioRef.current;

    if (hasPrevious && (audio?.currentTime ?? 0) <= RESTART_THRESHOLD_SECONDS) {
      onPrevious();
      return;
    }

    if (audio) {
      audio.currentTime = 0;
      setCurrentTime(0);
    }
  };

  const handleMinimize = () => {
    shouldRestoreExpandFocusRef.current = true;
    onMinimize();
  };

  useEffect(() => {
    if (isExpanded || !shouldRestoreExpandFocusRef.current) {
      return;
    }

    shouldRestoreExpandFocusRef.current = false;

    const focusExpandButton = () => {
      expandButtonRef.current?.focus({ preventScroll: true });
    };

    if (typeof window.requestAnimationFrame === "function") {
      const frame = window.requestAnimationFrame(focusExpandButton);
      return () => window.cancelAnimationFrame(frame);
    }

    const timer = window.setTimeout(focusExpandButton, 0);
    return () => window.clearTimeout(timer);
  }, [isExpanded]);

  // Effects key on primitives: queue rebuilds allocate fresh track objects.
  const trackTitle = track?.title ?? null;

  useAudioMediaSession({
    audioRef,
    currentTrackId,
    trackTitle,
    albumTitle,
    albumCover,
    musicianName,
    isPlaying,
    onStop: () => onClose?.(),
    onPrevious: () => playPrevious(),
    onNext: () => playNext(),
    onSeekBy: seekBy,
  });

  const handleAudioPlay = useEffectEvent(() => {
    setIsStartBlocked(false);
    onPlayStateChange(true);
  });

  const handleAudioPause = useEffectEvent(() => {
    onPlayStateChange(false);
  });

  const handleAudioTimeUpdate = useEffectEvent((audio: HTMLAudioElement) => {
    setCurrentTime(audio.currentTime);
    syncMediaSessionPosition(audio);
  });

  const handleAudioDurationChange = useEffectEvent((audio: HTMLAudioElement) => {
    setDuration(audio.duration || 0);
    syncMediaSessionPosition(audio);
  });

  const handleAudioLoadStart = useEffectEvent(() => {
    setIsSourceLoading(true);
    setSourceError(null);
  });

  const handleAudioCanPlay = useEffectEvent(() => {
    setIsSourceLoading(false);
  });

  const announceNotPlaying = (message: string) => {
    if (!track) return;
    setAnnouncement(`Can't play ${track.title}. ${message}`);
    onPlayStateChange(false);
  };

  // A rejected <source> fires `error` on the source, not on the <audio>,
  // which only reports a failure after its source was chosen.
  const handlePlaybackFailure = () => {
    const audio = audioRef.current;
    setIsSourceLoading(false);
    // The failure is what to say now, also once its retry's `loadstart` clears it.
    setIsStartBlocked(false);
    if (!audio || !track) return;
    const message = unplayableTrackMessage(audio, track.mime_type || undefined);
    setSourceError(message);
    announceNotPlaying(message);
  };

  const handleAudioError = useEffectEvent(() => {
    handlePlaybackFailure();
  });

  const handlePlaybackBlocked = useEffectEvent(() => {
    setIsStartBlocked(true);
    announceNotPlaying(PLAYBACK_BLOCKED_MESSAGE);
  });

  const handleAudioEnded = useEffectEvent(() => {
    if (hasNext) {
      onNext();
    } else {
      onPlayStateChange(false);
      setCurrentTime(0);
      onQueueEnd?.();
    }
  });

  // A layout effect, so VolumeControl's first read sees the stored level.
  const hasTrack = currentTrackId !== null;
  useLayoutEffect(() => {
    const audio = audioRef.current;
    if (!hasTrack || !audio) return;

    const stored = readMusicVolume();
    audio.volume = stored.volume;
    audio.muted = stored.muted;

    const onVolumeChange = () => storeMusicVolume({ volume: audio.volume, muted: audio.muted });
    audio.addEventListener("volumechange", onVolumeChange);
    return () => audio.removeEventListener("volumechange", onVolumeChange);
  }, [audioRef, hasTrack]);

  useEffect(() => {
    const audio = audioRef.current;
    if (currentTrackId === null || !audio) return;

    const onPlay = () => handleAudioPlay();
    const onPause = () => handleAudioPause();
    const onTimeUpdate = () => handleAudioTimeUpdate(audio);
    const onDurationChange = () => handleAudioDurationChange(audio);
    const onLoadStart = () => handleAudioLoadStart();
    const onCanPlay = () => handleAudioCanPlay();
    const onError = () => handleAudioError();
    const onEnded = () => handleAudioEnded();
    const onPlayBlocked = () => handlePlaybackBlocked();

    audio.addEventListener("play", onPlay);
    audio.addEventListener("pause", onPause);
    audio.addEventListener("timeupdate", onTimeUpdate);
    audio.addEventListener("durationchange", onDurationChange);
    audio.addEventListener("loadstart", onLoadStart);
    audio.addEventListener("canplay", onCanPlay);
    audio.addEventListener("error", onError);
    audio.addEventListener("ended", onEnded);
    audio.addEventListener(PLAY_BLOCKED_EVENT, onPlayBlocked);
    return () => {
      audio.removeEventListener("play", onPlay);
      audio.removeEventListener("pause", onPause);
      audio.removeEventListener("timeupdate", onTimeUpdate);
      audio.removeEventListener("durationchange", onDurationChange);
      audio.removeEventListener("loadstart", onLoadStart);
      audio.removeEventListener("canplay", onCanPlay);
      audio.removeEventListener("error", onError);
      audio.removeEventListener("ended", onEnded);
      audio.removeEventListener(PLAY_BLOCKED_EVENT, onPlayBlocked);
    };
  }, [audioRef, currentTrackId]);

  const handleTogglePlay = () => {
    // aria-disabled while loading (never `disabled`, which VoiceOver skips).
    if (isLoading) return;
    toggleMediaPlayback(audioRef.current);
  };

  const playNext = () => {
    if (hasNext) {
      onNext();
    }
  };

  const handleSeek = (newTime: number) => {
    if (!audioRef.current) return;

    audioRef.current.currentTime = newTime;
    setCurrentTime(newTime);
  };

  useAudioPlaybackKeyboard({
    audioRef,
    enabled: currentTrackId !== null && !isKeyboardSuspended,
    onTogglePlay: handleTogglePlay,
    onSeekBy: seekBy,
    onNextTrack: () => playNext(),
    onPreviousTrack: () => playPrevious(),
    onRestart: () => handleSeek(0),
  });

  useEffect(() => {
    if (!audioRef.current || !streamUrl) return;

    const audio = audioRef.current;
    audio.load();
    void playMediaElement(audio);
  }, [audioRef, streamUrl]);

  const transport = {
    isPlaying,
    isLoading,
    hasNext,
    previousAriaLabel,
    nextAriaLabel,
    playPauseAriaLabel,
    onPrevious: playPrevious,
    onTogglePlay: handleTogglePlay,
    onNext: playNext,
  };

  if (!track) return null;
  return (
    <>
      {/* Audio-only music playback; captions do not apply. */}
      {/* react-doctor-disable-next-line react-doctor/media-has-caption */}
      <audio ref={audioRef} preload="metadata" className="hidden">
        {streamUrl && (
          <source
            src={streamUrl}
            type={track.mime_type || undefined}
            onError={handlePlaybackFailure}
          />
        )}
      </audio>
      {/* Outside the dialog, so changes are announced while minimized. */}
      <div className="sr-only" aria-live="polite" aria-atomic="true">{announcement}</div>
      <NowPlayingDialog
        track={track}
        artist={artist}
        albumTitle={albumTitle}
        albumCover={albumCover}
        isExpanded={isExpanded}
        onMinimize={handleMinimize}
        onClose={onClose}
        currentTime={currentTime}
        duration={duration}
        onSeek={handleSeek}
        audioRef={audioRef}
        trackPosition={trackPosition}
        trackTotal={trackTotal}
        playbackError={playbackError}
        transport={{ ...transport, playPauseButtonRef }}
      />
      {!isExpanded && (
        <MiniPlayerBar
          track={track}
          artist={artist}
          albumCover={albumCover}
          onExpand={onExpand}
          onClose={onClose}
          expandButtonRef={expandButtonRef}
          playbackError={playbackError}
          currentTime={currentTime}
          duration={duration}
          onSeek={handleSeek}
          audioRef={audioRef}
          transport={transport}
        />
      )}
    </>
  );
}
