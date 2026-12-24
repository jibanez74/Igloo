import { useState, useRef, useEffect, useLayoutEffect, useSyncExternalStore } from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { AudioPlayerActions } from "@/types/audio-player";
import AudioPlayer from "@/components/playback/AudioPlayer";
import {
  AudioPlayerActionsContext,
  AudioPlayerNowPlayingContext,
} from "@/context/audio-player-contexts";
import { getShuffleTracks, getTracksPaginated, recordPlayEvent } from "@/lib/api";
import { resumeMediaElement, toggleMediaPlayback } from "@/lib/audio-utils";
import { onArtworkReset } from "@/lib/library-cache";
import { createMusicQueue } from "@/lib/music-queue";
import { unwrapString } from "@/lib/nullable";
import { albumDetailsQueryOpts } from "@/lib/query-opts";
import { showInfo } from "@/lib/toast-helpers";

// A track counts as played once this much of it was heard, whichever is less.
const MINIMUM_PLAY_SECONDS = 30;
const MINIMUM_PLAY_FRACTION = 0.8;

// The parts of the track that played, each counted once: the time paused, spent
// loading or skipped over is not in them.
function secondsHeard({ played }: HTMLMediaElement) {
  let seconds = 0;
  for (let i = 0; i < played.length; i++) seconds += played.end(i) - played.start(i);
  return seconds;
}

export function AudioPlayerProvider({ children }: { children: React.ReactNode }) {
  const queryClient = useQueryClient();
  const [isPlaying, setIsPlaying] = useState(false);
  const [isExpanded, setIsExpanded] = useState(false);
  const [keyboardSuspendCount, setKeyboardSuspendCount] = useState(0);
  const audioRef = useRef<HTMLAudioElement>(null);
  const [queue] = useState(() =>
    createMusicQueue({
      getShuffleTracks,
      getTracksPaginated,
      fetchAlbumCover: async albumId => {
        const response = await queryClient.query(albumDetailsQueryOpts(albumId));
        return response.error ? undefined : unwrapString(response.data.album.cover);
      },
    }),
  );
  // The queue reaches AudioPlayer as props, so an endless-queue append
  // re-renders only the player.
  const view = useSyncExternalStore(queue.subscribe, queue.getView);

  // The queue tells these in its own turn: the player expands in the commit
  // that shows the track, and a pause issued after a start still wins. A layout
  // effect, so the listener is there before any passive effect starts a queue.
  useLayoutEffect(
    () =>
      queue.listen(event => {
        if (event.type === "empty-library") {
          showInfo(
            event.mode === "shuffle" ? "Nothing to shuffle" : "Nothing to play",
            "Your library has no tracks yet.",
          );
          return;
        }

        if (event.type === "library-exhausted") {
          showInfo(
            "That's the whole library",
            "Shuffle has played everything it hasn't already queued.",
          );
          return;
        }

        setIsExpanded(true);

        // The same stream URL does not re-fire AudioPlayer's load effect, so
        // rewind here or "Play all" would resume mid-track.
        if (event.keptTrack && audioRef.current) {
          audioRef.current.currentTime = 0;
          void resumeMediaElement(audioRef.current);
        }
      }),
    [queue],
  );

  useEffect(
    () =>
      onArtworkReset(() => {
        void queue.refreshArtwork();
      }),
    [queue],
  );

  const currentTrackId = view.current?.track.id ?? null;

  // Once per track in the queue: AudioPlayer's own effect has loaded the track by
  // now, which empties `played`, and the listener goes with the report.
  useEffect(() => {
    const audio = audioRef.current;
    if (currentTrackId === null || !audio) return;

    const onTimeUpdate = () => {
      const seconds = secondsHeard(audio);
      const isPlay =
        seconds >= MINIMUM_PLAY_SECONDS ||
        (seconds > 0 && seconds >= audio.duration * MINIMUM_PLAY_FRACTION);
      if (!isPlay) return;

      audio.removeEventListener("timeupdate", onTimeUpdate);
      void recordPlayEvent(currentTrackId, Math.floor(seconds));
    };

    audio.addEventListener("timeupdate", onTimeUpdate);
    return () => audio.removeEventListener("timeupdate", onTimeUpdate);
  }, [currentTrackId]);

  const pause = () => {
    audioRef.current?.pause();
  };

  const togglePlay = () => {
    toggleMediaPlayback(audioRef.current);
  };

  // Read when the action runs, so the actions never change with the track.
  const isCurrentTrack = (trackId: number) => queue.getView().current?.track.id === trackId;

  const playTracks: AudioPlayerActions["playTracks"] = (tracks, options) => {
    // The row reads "Pause X" for the current track, so a repeat click toggles
    // instead of rebuilding the queue, from any list.
    const startTrackId = options?.startTrackId;
    if (startTrackId !== undefined && isCurrentTrack(startTrackId)) {
      togglePlay();
      return null;
    }
    return queue.start(tracks, options);
  };

  const extendQueue: AudioPlayerActions["extendQueue"] = (rawTracks, queueId, options) => {
    queue.extend(queueId, rawTracks, options);
  };

  const startShufflePlayback: AudioPlayerActions["startShufflePlayback"] = () =>
    queue.startEndless("shuffle");

  const startPlayAllPlayback: AudioPlayerActions["startPlayAllPlayback"] = () =>
    queue.startEndless("playAll");

  const stop: AudioPlayerActions["stop"] = () => {
    queue.stop();
    setIsPlaying(false);
    setIsExpanded(false);
  };

  const playPrevious = () => {
    queue.step(-1);
  };

  const playNext = () => {
    queue.step(1);
  };

  const suspendKeyboard = () => {
    setKeyboardSuspendCount(count => count + 1);
  };

  const resumeKeyboard = () => {
    setKeyboardSuspendCount(count => Math.max(0, count - 1));
  };

  const expand = () => {
    setIsExpanded(true);
  };

  const minimize = () => {
    setIsExpanded(false);
  };

  const handlePlayStateChange = (playing: boolean) => {
    // Playing the ended track again keeps it; tracks arriving later queue up.
    if (playing) queue.stopWaiting();
    setIsPlaying(playing);
  };

  const isKeyboardSuspended = keyboardSuspendCount > 0;

  const nowPlayingValue = { currentTrackId, isPlaying, isExpanded };

  const actionsValue = {
    playTracks,
    extendQueue,
    isQueueLive: queue.isLive,
    beginStart: queue.beginStart,
    cancelPendingStart: queue.cancelPendingStart,
    startShufflePlayback,
    startPlayAllPlayback,
    stop,
    pause,
    togglePlay,
    expand,
    minimize,
    suspendKeyboard,
    resumeKeyboard,
  };
  return (
    // The React Compiler memoizes both provider values - this component is kept
    // compilable on purpose. Splitting actions from now-playing is already the
    // structural fix for consumer re-renders.
    // react-doctor-disable-next-line react-doctor/context-provider-value-from-unmemoized-local-literal
    <AudioPlayerActionsContext.Provider value={actionsValue}>
      {/* Compiler-memoized, as above. */}
      {/* react-doctor-disable-next-line react-doctor/context-provider-value-from-unmemoized-local-literal */}
      <AudioPlayerNowPlayingContext.Provider value={nowPlayingValue}>
        {children}
        <AudioPlayer
          track={view.current?.track ?? null}
          albumCover={view.current?.cover ?? null}
          albumTitle={view.current?.albumTitle ?? ""}
          musicianName={view.current?.musician ?? null}
          trackPosition={view.position}
          trackTotal={view.total}
          hasPrevious={view.hasPrevious}
          hasNext={view.hasNext}
          onPrevious={playPrevious}
          onNext={playNext}
          onQueueEnd={queue.waitForNext}
          onClose={stop}
          audioRef={audioRef}
          isPlaying={isPlaying}
          onPlayStateChange={handlePlayStateChange}
          isExpanded={isExpanded}
          onMinimize={minimize}
          onExpand={expand}
          isKeyboardSuspended={isKeyboardSuspended}
        />
      </AudioPlayerNowPlayingContext.Provider>
    </AudioPlayerActionsContext.Provider>
  );
}
