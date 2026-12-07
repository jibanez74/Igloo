import {
  useState,
  useRef,
  useEffect,
  useEffectEvent,
} from "react";
import { useQueryClient } from "@tanstack/react-query";
import type {
  AudioPlayerActions,
  AudioPlayerQueueState,
  PlayableTrackData,
} from "@/types/audio-player";
import type { TrackType } from "@/types/music";
import AudioPlayer from "@/components/playback/AudioPlayer";
import {
  AudioPlayerActionsContext,
  AudioPlayerNowPlayingContext,
} from "@/context/audio-player-contexts";
import { useEndlessQueueRefill } from "@/hooks/useEndlessQueueRefill";
import {
  getShuffleTracks,
  getTracksPaginated,
  recordPlayEvent,
} from "@/lib/api";
import {
  convertToAudioTrack,
  dedupeById,
  extractTrackMetadata,
  playMediaElement,
  shuffleArray,
  toggleMediaPlayback,
  trimQueueHistory,
} from "@/lib/audio-utils";
import {
  SHUFFLE_EXCLUDE_LIMIT,
  SHUFFLE_TRACKS_LIMIT,
  TRACKS_INFINITE_PAGE_SIZE,
} from "@/lib/constants";
import { onArtworkReset } from "@/lib/library-cache";
import { unwrapString } from "@/lib/nullable";
import { albumDetailsQueryOpts } from "@/lib/query-opts";
import { showInfo } from "@/lib/toast-helpers";

const MINIMUM_PLAY_SECONDS = 30;
const COMPLETION_THRESHOLD = 0.8;
const PLAY_CHECK_INTERVAL_MS = 5000;
const ENDLESS_QUEUE_LOAD_AHEAD_TRACKS = 10;
// Played tracks kept for previous-track navigation when a batch is appended.
const MAX_TRACKS_BEHIND = 50;

function createInitialQueueState(): AudioPlayerQueueState {
  return {
    queueId: 0,
    currentTrack: null,
    tracks: [],
    albumCover: null,
    albumTitle: "",
    musicianName: null,
    isShuffleMode: false,
    isPlayAllMode: false,
    trimmedCount: 0,
  };
}

export function AudioPlayerProvider({
  children,
}: {
  children: React.ReactNode;
}) {
  const queryClient = useQueryClient();
  const [queueState, setQueueState] = useState<AudioPlayerQueueState>(() =>
    createInitialQueueState(),
  );
  const [isPlaying, setIsPlaying] = useState(false);
  const [isExpanded, setIsExpanded] = useState(false);
  const [keyboardSuspendCount, setKeyboardSuspendCount] = useState(0);
  const audioRef = useRef<HTMLAudioElement>(null);

  const playStartTimeRef = useRef<number | null>(null);
  const hasRecordedPlayRef = useRef(false);
  const currentTrackIdRef = useRef<number | null>(null);

  const trackCoversRef = useRef<Map<number, string | null> | null>(null);
  const trackMusiciansRef = useRef<Map<number, string | null> | null>(null);
  const trackAlbumTitlesRef = useRef<Map<number, string> | null>(null);

  const playAllOffsetRef = useRef(0);
  const playAllTotalRef = useRef(0);

  // Mirrors the queue's identity so code after an await can ask "is the queue I
  // fetched for still playing?", which a state snapshot cannot answer.
  const liveQueueIdRef = useRef(0);

  // Without this latch the refill re-asks an exhausted library and re-toasts on
  // every advance. startQueue mints a new id, which clears it.
  const exhaustedQueueIdRef = useRef<number | null>(null);

  // Shuffle all / Play all await their tracks before a queue exists, so they
  // cannot use liveQueueIdRef (bumping it early orphans the playing queue on
  // failure). A start that is no longer the latest drops its answer silently.
  const startIntentRef = useRef(0);

  const populateTrackMetadata = (tracks: PlayableTrackData[]) => {
    if (trackCoversRef.current === null) {
      trackCoversRef.current = new Map();
    }
    if (trackMusiciansRef.current === null) {
      trackMusiciansRef.current = new Map();
    }
    if (trackAlbumTitlesRef.current === null) {
      trackAlbumTitlesRef.current = new Map();
    }

    for (const track of tracks) {
      const { cover, musician, albumTitle } = extractTrackMetadata(track);
      trackCoversRef.current.set(track.id, cover);
      trackMusiciansRef.current.set(track.id, musician);
      trackAlbumTitlesRef.current.set(track.id, albumTitle);
    }
  };

  // The updater stays pure; the effect below prunes metadata. A stale batch is
  // dropped here, not in an effect cleanup: only here is the live queue known,
  // so a batch "cancelled" by a mere track advance is kept.
  const appendToQueue = (appended: TrackType[], queueId: number) => {
    setQueueState(prev => {
      if (prev.queueId !== queueId) {
        return prev;
      }

      const { tracks: kept, dropped } = trimQueueHistory(
        prev.tracks,
        prev.currentTrack?.id ?? null,
        MAX_TRACKS_BEHIND,
      );

      return {
        ...prev,
        tracks: [...kept, ...appended],
        trimmedCount: prev.trimmedCount + dropped.length,
      };
    });
  };

  // Keyed on the committed queue, not done in the updater: React may run an
  // updater for a discarded render, and these deletions are permanent.
  useEffect(() => {
    const liveIds = new Set(queueState.tracks.map(track => track.id));
    if (queueState.currentTrack) {
      liveIds.add(queueState.currentTrack.id);
    }

    const maps = [
      trackCoversRef.current,
      trackMusiciansRef.current,
      trackAlbumTitlesRef.current,
    ];

    for (const map of maps) {
      if (!map) continue;

      for (const id of [...map.keys()]) {
        if (!liveIds.has(id)) {
          map.delete(id);
        }
      }
    }
  }, [queueState.tracks, queueState.currentTrack]);

  // A track can map to null (no cover), so "unmapped" and "mapped to null" are
  // told apart via has(). Album queues rely on the queue-wide fallback.
  const resolveTrackDisplay = (
    trackId: number,
    fallback: { cover: string | null; title: string; musician: string | null },
  ) => {
    const covers = trackCoversRef.current;
    const musicians = trackMusiciansRef.current;
    const albumTitles = trackAlbumTitlesRef.current;

    return {
      albumCover: covers?.has(trackId)
        ? (covers.get(trackId) ?? null)
        : fallback.cover,
      musicianName: musicians?.has(trackId)
        ? (musicians.get(trackId) ?? null)
        : fallback.musician,
      albumTitle: albumTitles?.has(trackId)
        ? (albumTitles.get(trackId) ?? "")
        : fallback.title,
    };
  };

  // Artwork changes leave the queue holding dead URLs outside the query cache;
  // each cover is replaced by its album's current one, playing track first.
  const refreshQueueArtwork = useEffectEvent(async () => {
    const covers = trackCoversRef.current;
    const queued = queueState.currentTrack
      ? [queueState.currentTrack, ...queueState.tracks]
      : queueState.tracks;
    const albumByStaleCover = new Map<string, number>();
    for (const track of queued) {
      const cover = covers?.has(track.id)
        ? (covers.get(track.id) ?? null)
        : queueState.albumCover;
      const isCopy = cover?.startsWith("/api/static/") ?? false;
      if (cover && isCopy && track.album_id.Valid && !albumByStaleCover.has(cover)) {
        albumByStaleCover.set(cover, track.album_id.Int64);
      }
    }

    const queueId = liveQueueIdRef.current;
    for (const [staleCover, albumId] of albumByStaleCover) {
      const response = await queryClient.query(
        albumDetailsQueryOpts(albumId),
      );
      if (liveQueueIdRef.current !== queueId) return;
      if (response.error) continue;

      const freshCover = unwrapString(response.data.album.cover);
      for (const [trackId, cover] of trackCoversRef.current ?? []) {
        if (cover === staleCover) {
          trackCoversRef.current?.set(trackId, freshCover);
        }
      }
      setQueueState(prev =>
        prev.albumCover === staleCover
          ? { ...prev, albumCover: freshCover }
          : prev,
      );
    }
  });

  useEffect(
    () =>
      onArtworkReset(() => {
        void refreshQueueArtwork();
      }),
    [],
  );

  const clearMetadataRefs = () => {
    trackCoversRef.current?.clear();
    trackMusiciansRef.current?.clear();
    trackAlbumTitlesRef.current?.clear();
    playAllOffsetRef.current = 0;
    playAllTotalRef.current = 0;
  };

  const currentTrackIndex = queueState.currentTrack
    ? queueState.tracks.findIndex(track => track.id === queueState.currentTrack?.id)
    : -1;

  // Negative when the current track is not in the queue: no refill.
  const tracksAhead = currentTrackIndex >= 0
    ? queueState.tracks.length - currentTrackIndex
    : -1;

  // Everything after the await belongs to fetchedForQueueId's queue; a
  // replacement started meanwhile must not inherit any of it.
  const fetchShuffleBatch = async (fetchedForQueueId: number) => {
    if (liveQueueIdRef.current !== fetchedForQueueId) {
      return [];
    }
    // Checked here, not in `enabled`, so the ref is not read during render.
    if (exhaustedQueueIdRef.current === fetchedForQueueId) {
      return [];
    }

    const knownIds = [...new Set(queueState.tracks.map(track => track.id))];

    const response = await getShuffleTracks(
      SHUFFLE_TRACKS_LIMIT,
      knownIds.slice(-SHUFFLE_EXCLUDE_LIMIT),
    );
    if (response.error || liveQueueIdRef.current !== fetchedForQueueId) {
      return [];
    }

    // Exclusions cover everything left. Latched to this queue, or every advance
    // would re-ask and re-toast.
    if (response.data.tracks.length === 0) {
      exhaustedQueueIdRef.current = fetchedForQueueId;
      showInfo(
        "That's the whole library",
        "Shuffle has played everything it hasn't already queued.",
      );
      return [];
    }

    // The server honours only the first SHUFFLE_EXCLUDE_LIMIT ids, and a
    // repeated id breaks findIndex navigation.
    const excluded = new Set(knownIds);
    const rawTracks = response.data.tracks.filter(
      track => !excluded.has(track.id),
    );

    populateTrackMetadata(rawTracks);

    return rawTracks.map(convertToAudioTrack);
  };

  const fetchPlayAllBatch = async (fetchedForQueueId: number) => {
    if (liveQueueIdRef.current !== fetchedForQueueId) {
      return [];
    }

    // Checked here, not in `enabled`, so the refs are not read during render.
    if (playAllOffsetRef.current >= playAllTotalRef.current) {
      return [];
    }

    // Read before the await, never after: a restart resets it, and a later `+=`
    // would skip a page the new queue never fetched.
    const offset = playAllOffsetRef.current;

    const response = await getTracksPaginated(TRACKS_INFINITE_PAGE_SIZE, offset);
    if (response.error) {
      return [];
    }

    if (liveQueueIdRef.current !== fetchedForQueueId) {
      return [];
    }

    // The library shrank under us: treat the cursor as the end.
    if (response.data.tracks.length === 0) {
      playAllTotalRef.current = offset;
      return [];
    }

    const rawTracks = response.data.tracks;
    populateTrackMetadata(rawTracks);
    playAllOffsetRef.current = offset + rawTracks.length;

    return rawTracks.map(convertToAudioTrack);
  };

  useEndlessQueueRefill({
    enabled: queueState.isShuffleMode,
    queueId: queueState.queueId,
    tracksAhead,
    lookahead: ENDLESS_QUEUE_LOAD_AHEAD_TRACKS,
    fetchBatch: fetchShuffleBatch,
    onAppend: appendToQueue,
  });

  useEndlessQueueRefill({
    enabled: queueState.isPlayAllMode,
    queueId: queueState.queueId,
    tracksAhead,
    lookahead: ENDLESS_QUEUE_LOAD_AHEAD_TRACKS,
    fetchBatch: fetchPlayAllBatch,
    onAppend: appendToQueue,
  });

  useEffect(() => {
    const trackId = queueState.currentTrack?.id ?? null;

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
  }, [isPlaying, queueState.currentTrack?.id]);

  // Mixed-list flows pass rawTracks for per-track metadata; album flows leave
  // the maps empty so the queue-wide albumInfo carries over.
  const startQueue = ({
    currentTrack,
    tracks,
    albumInfo,
    rawTracks,
    isShuffleMode = false,
    isPlayAllMode = false,
  }: {
    currentTrack: TrackType;
    tracks: TrackType[];
    albumInfo: { cover: string | null; title: string; musician: string | null };
    rawTracks?: PlayableTrackData[];
    isShuffleMode?: boolean;
    isPlayAllMode?: boolean;
  }) => {
    clearMetadataRefs();
    if (rawTracks) {
      populateTrackMetadata(rawTracks);
    }
    // The same stream URL does not re-fire AudioPlayer's load effect, so rewind
    // here or "Play all" would resume mid-track.
    const isSameTrack = currentTrack.id === queueState.currentTrack?.id;

    // Or a mixed queue would show the queue-wide albumInfo for track 1.
    const display = resolveTrackDisplay(currentTrack.id, albumInfo);

    // appendToQueue drops a batch still in flight for the previous queue.
    // Minted from the ref so callers can name this queue before a commit.
    const queueId = ++liveQueueIdRef.current;
    startIntentRef.current += 1;

    setQueueState({
      queueId,
      currentTrack,
      tracks,
      albumCover: display.albumCover,
      albumTitle: display.albumTitle,
      musicianName: display.musicianName,
      isShuffleMode,
      isPlayAllMode,
      trimmedCount: 0,
    });
    setIsExpanded(true);

    if (isSameTrack && audioRef.current) {
      audioRef.current.currentTime = 0;
      void playMediaElement(audioRef.current);
    }

    return queueId;
  };

  // Seeded from the opening track's own album: rawTracks resolve details only
  // from the next track on, so a placeholder would show for one track.
  const startQueueFromRaw = (
    rawTracks: PlayableTrackData[],
    startIndex: number,
    mode?: "shuffle" | "playAll",
  ) => {
    const tracks = rawTracks.map(convertToAudioTrack);
    const { cover, musician, albumTitle } = extractTrackMetadata(
      rawTracks[startIndex],
    );

    return startQueue({
      currentTrack: tracks[startIndex],
      tracks,
      albumInfo: { cover, title: albumTitle, musician },
      rawTracks,
      isShuffleMode: mode === "shuffle",
      isPlayAllMode: mode === "playAll",
    });
  };

  const playTrack: AudioPlayerActions["playTrack"] = (track, playlist, albumInfo) => {
    // The row reads "Pause X" for the current track, so a repeat click toggles
    // instead of rebuilding the queue, from any list.
    if (track.id === queueState.currentTrack?.id) {
      togglePlay();
      return;
    }

    startQueue({ currentTrack: track, tracks: playlist, albumInfo });
  };

  const playTrackFromList: AudioPlayerActions["playTrackFromList"] = (
    rawTracks,
    startTrackId,
  ) => {
    if (startTrackId === queueState.currentTrack?.id) {
      togglePlay();
      return;
    }

    const uniqueRawTracks = dedupeById(rawTracks);

    const startIndex = uniqueRawTracks.findIndex(
      track => track.id === startTrackId,
    );
    if (startIndex === -1) return;

    startQueueFromRaw(uniqueRawTracks, startIndex);
  };

  const playQueue: AudioPlayerActions["playQueue"] = (
    tracks,
    albumInfo,
    rawTracks,
  ) => {
    if (tracks.length === 0) return null;

    return startQueue({
      currentTrack: tracks[0],
      tracks,
      albumInfo,
      rawTracks,
    });
  };

  const shuffleQueue: AudioPlayerActions["shuffleQueue"] = (
    tracks,
    albumInfo,
    rawTracks,
  ) => {
    if (tracks.length === 0) return null;

    // rawTracks only seeds the id-keyed maps, so it keeps its order.
    const shuffled = shuffleArray(tracks);

    return startQueue({
      currentTrack: shuffled[0],
      tracks: shuffled,
      albumInfo,
      rawTracks,
    });
  };

  // For a playlist whose later pages arrive while it plays. A load that lands
  // after the user started something else is dropped.
  const extendQueue: AudioPlayerActions["extendQueue"] = (
    rawTracks,
    queueId,
    options,
  ) => {
    if (rawTracks.length === 0 || liveQueueIdRef.current !== queueId) return;

    populateTrackMetadata(rawTracks);

    setQueueState(prev => {
      if (prev.queueId !== queueId) return prev;

      const present = new Set(prev.tracks.map(track => track.id));
      const appended = rawTracks
        .filter(track => !present.has(track.id))
        .map(convertToAudioTrack);

      if (appended.length === 0) return prev;

      const currentIndex = prev.currentTrack
        ? prev.tracks.findIndex(track => track.id === prev.currentTrack?.id)
        : -1;

      if (!options?.reshuffleTail || currentIndex < 0) {
        return { ...prev, tracks: [...prev.tracks, ...appended] };
      }

      // The button promised a shuffle of the whole playlist, so the unplayed
      // rest is re-shuffled. Impure but safe: a rerun yields another order.
      return {
        ...prev,
        tracks: [
          ...prev.tracks.slice(0, currentIndex + 1),
          ...shuffleArray([
            ...prev.tracks.slice(currentIndex + 1),
            ...appended,
          ]),
        ],
      };
    });
  };

  const isQueueLive: AudioPlayerActions["isQueueLive"] = queueId =>
    liveQueueIdRef.current === queueId;

  // Claimed before the caller's await, so anything meanwhile outranks it.
  const beginStart: AudioPlayerActions["beginStart"] = () => {
    const intent = ++startIntentRef.current;
    return () => startIntentRef.current === intent;
  };

  const startShufflePlayback: AudioPlayerActions["startShufflePlayback"] =
    async () => {
      const isCurrent = beginStart();
      const response = await getShuffleTracks(SHUFFLE_TRACKS_LIMIT);
      // Before the error too, so a stale failure does not toast.
      if (!isCurrent()) {
        return;
      }
      // apiRequest resolves an error envelope: throw, or the caller's catch
      // never runs.
      if (response.error) {
        throw new Error(response.message || "Failed to fetch shuffle tracks");
      }
      if (response.data.tracks.length === 0) {
        showInfo("Nothing to shuffle", "Your library has no tracks yet.");
        return;
      }

      // Later batches exclude queued ids; this covers repeats within the first.
      startQueueFromRaw(dedupeById(response.data.tracks), 0, "shuffle");
    };

  const startPlayAllPlayback: AudioPlayerActions["startPlayAllPlayback"] =
    async () => {
      const isCurrent = beginStart();
      const response = await getTracksPaginated(TRACKS_INFINITE_PAGE_SIZE, 0);
      if (!isCurrent()) {
        return;
      }
      if (response.error) {
        throw new Error(response.message || "Failed to fetch tracks");
      }
      if (response.data.tracks.length === 0) {
        showInfo("Nothing to play", "Your library has no tracks yet.");
        return;
      }

      const rawTracks = response.data.tracks;
      startQueueFromRaw(rawTracks, 0, "playAll");

      // After startQueue, which zeroes these counters.
      playAllOffsetRef.current = rawTracks.length;
      playAllTotalRef.current = response.data.total;
    };

  const setTrack: AudioPlayerActions["setTrack"] = track => {
    setQueueState(prev => ({
      ...prev,
      currentTrack: track,
      ...resolveTrackDisplay(track.id, {
        cover: prev.albumCover,
        title: prev.albumTitle,
        musician: prev.musicianName,
      }),
    }));
  };

  const stop: AudioPlayerActions["stop"] = () => {
    clearMetadataRefs();
    // So a batch still in flight is not appended into the cleared queue.
    const queueId = ++liveQueueIdRef.current;
    // Drops a Shuffle all / Play all still waiting for its first page.
    startIntentRef.current += 1;
    setQueueState({
      ...createInitialQueueState(),
      queueId,
    });
    setIsPlaying(false);
    setIsExpanded(false);
  };

  const pause = () => {
    audioRef.current?.pause();
  };

  const togglePlay = () => {
    toggleMediaPlayback(audioRef.current);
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
    currentTrackId: queueState.currentTrack?.id ?? null,
    isPlaying,
    isExpanded,
  };

  const actionsValue = {
    playTrack,
    playTrackFromList,
    playQueue,
    shuffleQueue,
    extendQueue,
    isQueueLive,
    beginStart,
    startShufflePlayback,
    startPlayAllPlayback,
    setTrack,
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
    // compilable on purpose (see the try-block comments above). Splitting actions
    // from now-playing is already the structural fix for consumer re-renders.
    // react-doctor-disable-next-line react-doctor/context-provider-value-from-unmemoized-local-literal
    <AudioPlayerActionsContext.Provider value={actionsValue}>
      {/* Compiler-memoized, as above. */}
      {/* react-doctor-disable-next-line react-doctor/context-provider-value-from-unmemoized-local-literal */}
      <AudioPlayerNowPlayingContext.Provider value={nowPlayingValue}>
        {children}
        <AudioPlayer
          track={queueState.currentTrack}
          tracks={queueState.tracks}
          trimmedCount={queueState.trimmedCount}
          albumCover={queueState.albumCover}
          albumTitle={queueState.albumTitle}
          musicianName={queueState.musicianName}
          onTrackChange={setTrack}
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

