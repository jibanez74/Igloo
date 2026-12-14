import {
  useState,
  useRef,
  useEffect,
  useLayoutEffect,
  useSyncExternalStore,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import type { AudioPlayerActions } from "@/types/audio-player";
import AudioPlayer from "@/components/playback/AudioPlayer";
import {
  AudioPlayerActionsContext,
  AudioPlayerNowPlayingContext,
} from "@/context/audio-player-contexts";
import {
  getShuffleTracks,
  getTracksPaginated,
  recordPlayEvent,
} from "@/lib/api";
import { resumeMediaElement, toggleMediaPlayback } from "@/lib/audio-utils";
import { onArtworkReset } from "@/lib/library-cache";
import { createMusicQueue } from "@/lib/music-queue";
import { unwrapString } from "@/lib/nullable";
import { albumDetailsQueryOpts } from "@/lib/query-opts";
import { showInfo } from "@/lib/toast-helpers";

const MINIMUM_PLAY_SECONDS = 30;
const COMPLETION_THRESHOLD = 0.8;
const PLAY_CHECK_INTERVAL_MS = 5000;

export function AudioPlayerProvider({
  children,
}: {
  children: React.ReactNode;
}) {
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
        const response = await queryClient.query(
          albumDetailsQueryOpts(albumId),
        );
        return response.error
          ? undefined
          : unwrapString(response.data.album.cover);
      },
    }),
  );
  // The queue reaches AudioPlayer as props, so an endless-queue append
  // re-renders only the player.
  const view = useSyncExternalStore(queue.subscribe, queue.getView);

  const playStartTimeRef = useRef<number | null>(null);
  const hasRecordedPlayRef = useRef(false);
  const currentTrackIdRef = useRef<number | null>(null);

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

  useEffect(() => {
    const trackId = currentTrackId;

    if (trackId !== currentTrackIdRef.current) {
      currentTrackIdRef.current = trackId;
      hasRecordedPlayRef.current = false;
      playStartTimeRef.current = isPlaying && trackId ? Date.now() : null;
    }

    if (isPlaying && trackId && !playStartTimeRef.current) {
      playStartTimeRef.current = Date.now();
    } else if (!isPlaying) {
      playStartTimeRef.current = null;
    }

    if (!isPlaying || !trackId || hasRecordedPlayRef.current) {
      return;
    }

    const interval = setInterval(() => {
      const audio = audioRef.current;
      const startTime = playStartTimeRef.current;

      if (!audio || !trackId || !startTime || hasRecordedPlayRef.current) {
        return;
      }

      const elapsedSeconds = (Date.now() - startTime) / 1000;
      const progress =
        audio.duration > 0 ? audio.currentTime / audio.duration : 0;
      const isCompleted = progress >= COMPLETION_THRESHOLD;

      if (elapsedSeconds >= MINIMUM_PLAY_SECONDS || isCompleted) {
        hasRecordedPlayRef.current = true;

        const sendPlayEvent = async () => {
          try {
            await recordPlayEvent(
              trackId,
              Math.floor(elapsedSeconds),
              isCompleted,
            );
          } catch {
            // Silently fail - don't interrupt playback for stats.
          }
        };

        void sendPlayEvent();
      }
    }, PLAY_CHECK_INTERVAL_MS);

    return () => clearInterval(interval);
  }, [isPlaying, currentTrackId]);

  const pause = () => {
    audioRef.current?.pause();
  };

  const togglePlay = () => {
    toggleMediaPlayback(audioRef.current);
  };

  // Read when the action runs, so the actions never change with the track.
  const isCurrentTrack = (trackId: number) =>
    queue.getView().current?.track.id === trackId;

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

  const extendQueue: AudioPlayerActions["extendQueue"] = (
    rawTracks,
    queueId,
    options,
  ) => {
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

  const nowPlayingValue = {
    currentTrackId,
    isPlaying,
    isExpanded,
  };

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
