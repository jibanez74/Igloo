import { useState, useRef, useEffect, useSyncExternalStore } from "react";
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
import {
  dedupeById,
  playMediaElement,
  shuffleArray,
  toggleMediaPlayback,
} from "@/lib/audio-utils";
import { onArtworkReset } from "@/lib/library-cache";
import {
  createMusicQueue,
  listQueueEntries,
  toQueueEntries,
  type QueueStart,
} from "@/lib/music-queue";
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
      onLibraryExhausted: () => {
        showInfo(
          "That's the whole library",
          "Shuffle has played everything it hasn't already queued.",
        );
      },
    }),
  );
  // The queue reaches AudioPlayer as props, so an endless-queue append
  // re-renders only the player.
  const view = useSyncExternalStore(queue.subscribe, queue.getView);
  const [isPlaying, setIsPlaying] = useState(false);
  const [isExpanded, setIsExpanded] = useState(false);
  const [keyboardSuspendCount, setKeyboardSuspendCount] = useState(0);
  const audioRef = useRef<HTMLAudioElement>(null);

  const playStartTimeRef = useRef<number | null>(null);
  const hasRecordedPlayRef = useRef(false);
  const currentTrackIdRef = useRef<number | null>(null);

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

  const showStartedQueue = ({ queueId, keptTrack }: QueueStart) => {
    setIsExpanded(true);

    // The same stream URL does not re-fire AudioPlayer's load effect, so rewind
    // here or "Play all" would resume mid-track.
    if (keptTrack && audioRef.current) {
      audioRef.current.currentTime = 0;
      void playMediaElement(audioRef.current);
    }

    return queueId;
  };

  // Read when the action runs, so the actions never change with the track.
  const isCurrentTrack = (trackId: number) =>
    queue.getView().current?.track.id === trackId;

  const playTrack: AudioPlayerActions["playTrack"] = (track, playlist, albumInfo) => {
    // The row reads "Pause X" for the current track, so a repeat click toggles
    // instead of rebuilding the queue, from any list.
    if (isCurrentTrack(track.id)) {
      togglePlay();
      return;
    }

    const startIndex = playlist.findIndex(queued => queued.id === track.id);
    if (startIndex === -1) return;

    showStartedQueue(queue.start(toQueueEntries(playlist, albumInfo), startIndex));
  };

  const playTrackFromList: AudioPlayerActions["playTrackFromList"] = (
    rawTracks,
    startTrackId,
  ) => {
    if (isCurrentTrack(startTrackId)) {
      togglePlay();
      return;
    }

    const uniqueRawTracks = dedupeById(rawTracks);

    const startIndex = uniqueRawTracks.findIndex(
      track => track.id === startTrackId,
    );
    if (startIndex === -1) return;

    showStartedQueue(queue.start(listQueueEntries(uniqueRawTracks), startIndex));
  };

  const playQueue: AudioPlayerActions["playQueue"] = (
    tracks,
    albumInfo,
    rawTracks,
  ) => {
    if (tracks.length === 0) return null;

    return showStartedQueue(
      queue.start(toQueueEntries(tracks, albumInfo, rawTracks), 0),
    );
  };

  const shuffleQueue: AudioPlayerActions["shuffleQueue"] = (
    tracks,
    albumInfo,
    rawTracks,
  ) => {
    if (tracks.length === 0) return null;

    return showStartedQueue(
      queue.start(toQueueEntries(shuffleArray(tracks), albumInfo, rawTracks), 0),
    );
  };

  const extendQueue: AudioPlayerActions["extendQueue"] = (
    rawTracks,
    queueId,
    options,
  ) => {
    queue.extend(queueId, listQueueEntries(rawTracks), options);
  };

  const startShufflePlayback: AudioPlayerActions["startShufflePlayback"] =
    async () => {
      const started = await queue.startEndless("shuffle");

      if (started === "empty") {
        showInfo("Nothing to shuffle", "Your library has no tracks yet.");
      } else if (started !== "superseded") {
        showStartedQueue(started);
      }
    };

  const startPlayAllPlayback: AudioPlayerActions["startPlayAllPlayback"] =
    async () => {
      const started = await queue.startEndless("playAll");

      if (started === "empty") {
        showInfo("Nothing to play", "Your library has no tracks yet.");
      } else if (started !== "superseded") {
        showStartedQueue(started);
      }
    };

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
    setIsPlaying(playing);
  };

  const isKeyboardSuspended = keyboardSuspendCount > 0;

  const nowPlayingValue = {
    currentTrackId,
    isPlaying,
    isExpanded,
  };

  const actionsValue = {
    playTrack,
    playTrackFromList,
    playQueue,
    shuffleQueue,
    extendQueue,
    isQueueLive: queue.isLive,
    beginStart: queue.beginStart,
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
