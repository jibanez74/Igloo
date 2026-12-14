import type { getShuffleTracks, getTracksPaginated } from "@/lib/api";
import {
  dedupeById,
  extractTrackMetadata,
  shuffleArray,
} from "@/lib/audio-utils";
import {
  SHUFFLE_EXCLUDE_LIMIT,
  SHUFFLE_TRACKS_LIMIT,
  TRACKS_INFINITE_PAGE_SIZE,
} from "@/lib/constants";
import type { PlayableTrackData, QueueTrack } from "@/types/audio-player";

const LOAD_AHEAD_TRACKS = 10;
// Played tracks kept for previous-track navigation when a batch is appended.
const MAX_TRACKS_BEHIND = 50;

/** A queued track with what the player shows for it. */
export type QueueEntry = {
  track: QueueTrack;
  cover: string | null;
  albumTitle: string;
  musician: string | null;
};

export type MusicQueueView = {
  current: QueueEntry | null;
  /** 1-based, counting tracks trimmed from the history; 0 when idle. */
  position: number;
  total: number;
  hasPrevious: boolean;
  hasNext: boolean;
};

/** Told to listeners in the queue's own turn, once the view shows the change. */
export type MusicQueueEvent =
  /**
   * A queue opened. `keptTrack`: on the track already playing, whose stream
   * does not reload.
   */
  | { type: "start"; keptTrack: boolean }
  /** Shuffle all / Play all found no tracks; nothing opened. */
  | { type: "empty-library"; mode: EndlessMode }
  /** An endless shuffle asked for more and the library had nothing left. */
  | { type: "library-exhausted" };

type EndlessMode = "shuffle" | "playAll";

export type MusicQueueDeps = {
  getShuffleTracks: typeof getShuffleTracks;
  getTracksPaginated: typeof getTracksPaginated;
  /** The album's current cover; undefined when the lookup failed. */
  fetchAlbumCover: (albumId: number) => Promise<string | null | undefined>;
};

type QueueMode = "fixed" | EndlessMode;

// Every track shows its own cover, artist and album.
function toQueueEntries(rawTracks: PlayableTrackData[]): QueueEntry[] {
  return rawTracks.map(raw => ({
    track: {
      id: raw.id,
      title: raw.title,
      mime_type: raw.mime_type,
      album_id: raw.album_id,
    },
    ...extractTrackMetadata(raw),
  }));
}

/**
 * The tracks the player moves through. A start or Stop ends the queue, and
 * work still in flight for an ended queue is dropped. Shuffle all and Play all
 * refill themselves as the listener nears the end.
 */
export function createMusicQueue(deps: MusicQueueDeps) {
  let entries: QueueEntry[] = [];
  let currentIndex = -1;
  let mode: QueueMode = "fixed";
  let trimmedCount = 0;
  let queueId = 0;

  // Shuffle all / Play all await their first page before a queue exists, so
  // queueId cannot fence them (bumping it early orphans the playing queue on
  // failure). A start that is no longer the latest drops its answer silently.
  let startIntent = 0;

  // Without this latch the refill re-asks an exhausted library and re-notifies
  // on every advance. A new queue has a new id, which clears it.
  let exhaustedQueueId: number | null = null;

  let playAllOffset = 0;
  let playAllTotal = 0;

  // Keyed by queue, so a refill for a replaced queue does not lock out the new
  // one.
  let refillingQueueId: number | null = null;

  // The last track ended before more arrived: the queue's next append moves on
  // to its first new track. Keyed by queue, so a start or Stop ends the wait.
  let waitingQueueId: number | null = null;

  const listeners = new Set<() => void>();
  const eventListeners = new Set<(event: MusicQueueEvent) => void>();

  const emit = (event: MusicQueueEvent) => {
    for (const listener of eventListeners) {
      listener(event);
    }
  };

  const buildView = (): MusicQueueView => ({
    current: entries[currentIndex] ?? null,
    position: currentIndex < 0 ? 0 : trimmedCount + currentIndex + 1,
    total: trimmedCount + entries.length,
    hasPrevious: currentIndex > 0,
    hasNext: currentIndex >= 0 && currentIndex < entries.length - 1,
  });

  let view = buildView();

  const publish = () => {
    view = buildView();
    for (const listener of listeners) {
      listener();
    }
  };

  const fetchShuffleBatch = async (forQueueId: number) => {
    if (exhaustedQueueId === forQueueId) {
      return [];
    }

    const knownIds = [...new Set(entries.map(entry => entry.track.id))];

    const response = await deps.getShuffleTracks(
      SHUFFLE_TRACKS_LIMIT,
      knownIds.slice(-SHUFFLE_EXCLUDE_LIMIT),
    );
    // Everything after the await belongs to forQueueId's queue; a replacement
    // started meanwhile must not inherit any of it.
    if (response.error || queueId !== forQueueId) {
      return [];
    }

    // Exclusions cover everything left.
    if (response.data.tracks.length === 0) {
      exhaustedQueueId = forQueueId;
      emit({ type: "library-exhausted" });
      return [];
    }

    // The server honours only the first SHUFFLE_EXCLUDE_LIMIT ids.
    const excluded = new Set(knownIds);

    return toQueueEntries(
      response.data.tracks.filter(track => !excluded.has(track.id)),
    );
  };

  const fetchPlayAllBatch = async (forQueueId: number) => {
    // More than one page when a page only repeats queued tracks: a listener on
    // the last track has nowhere to step, so nothing would ask again.
    while (playAllOffset < playAllTotal) {
      const offset = playAllOffset;

      const response = await deps.getTracksPaginated(
        TRACKS_INFINITE_PAGE_SIZE,
        offset,
      );
      // Before the cursor moves: a restart reset it, and moving it now would
      // skip a page the new queue never fetched.
      if (response.error || queueId !== forQueueId) {
        return [];
      }

      // The library shrank under us: treat the cursor as the end.
      if (response.data.tracks.length === 0) {
        playAllTotal = offset;
        return [];
      }

      playAllOffset = offset + response.data.tracks.length;
      // The total the queue opened with is a count from before it started.
      playAllTotal = response.data.total;

      // A track added to the library behind the cursor shifts the offsets, and
      // the page repeats tracks the last one ended on.
      const queued = new Set(entries.map(entry => entry.track.id));
      const fresh = response.data.tracks.filter(
        track => !queued.has(track.id),
      );
      if (fresh.length > 0) {
        return toQueueEntries(fresh);
      }
    }

    return [];
  };

  const refill = async (forQueueId: number, forMode: EndlessMode) => {
    refillingQueueId = forQueueId;

    let batch: QueueEntry[] = [];
    try {
      batch =
        forMode === "shuffle"
          ? await fetchShuffleBatch(forQueueId)
          : await fetchPlayAllBatch(forQueueId);
    } catch {
      // The listener keeps the queue they have.
    }

    // A straggler from a replaced queue must not unlock a live fetch.
    if (refillingQueueId === forQueueId) {
      refillingQueueId = null;
    }

    // An empty answer is not asked again until the next advance. The fetch
    // checked the queue, but a start or Stop can run before this resumes.
    if (batch.length === 0 || queueId !== forQueueId) {
      return;
    }

    const dropCount = Math.max(0, currentIndex - MAX_TRACKS_BEHIND);
    entries = [...entries.slice(dropCount), ...batch];
    currentIndex -= dropCount;
    trimmedCount += dropCount;
    appended();
  };

  const appended = () => {
    if (waitingQueueId === queueId) {
      waitingQueueId = null;
      currentIndex += 1;
    }
    queueChanged();
  };

  const queueChanged = () => {
    publish();

    const isLow =
      currentIndex >= 0 && entries.length - currentIndex < LOAD_AHEAD_TRACKS;
    if (mode !== "fixed" && isLow && refillingQueueId !== queueId) {
      void refill(queueId, mode);
    }
  };

  const open = (
    opened: QueueEntry[],
    startIndex: number,
    openedMode: QueueMode,
    playAll = { offset: 0, total: 0 },
  ) => {
    const keptTrack = view.current?.track.id === opened[startIndex].track.id;

    const openedId = ++queueId;
    startIntent += 1;
    entries = opened;
    currentIndex = startIndex;
    mode = openedMode;
    trimmedCount = 0;
    playAllOffset = playAll.offset;
    playAllTotal = playAll.total;
    queueChanged();

    // A subscriber may have started another queue while it heard of this one.
    if (queueId === openedId) {
      emit({ type: "start", keptTrack });
    }

    return openedId;
  };

  // Claimed before the caller's await, so anything meanwhile outranks it.
  const beginStart = () => {
    const intent = ++startIntent;
    return () => startIntent === intent;
  };

  return {
    subscribe: (listener: () => void) => {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },

    getView: () => view,

    listen: (listener: (event: MusicQueueEvent) => void) => {
      eventListeners.add(listener);
      return () => {
        eventListeners.delete(listener);
      };
    },

    /**
     * Replaces the queue and returns its id, which later work names so it is
     * dropped once the queue ended; null when `startTrackId` is not among
     * `tracks` or there are none. A repeated id plays once. libraryTotal: the
     * library's track count; `tracks` are the head of its list, and the queue
     * goes on from where they end as Play all does.
     */
    start: (
      tracks: PlayableTrackData[],
      options?: {
        startTrackId?: number;
        shuffle?: boolean;
        libraryTotal?: number;
      },
    ) => {
      const unique = dedupeById(tracks);
      const ordered = options?.shuffle ? shuffleArray(unique) : unique;
      const startIndex =
        options?.startTrackId === undefined
          ? 0
          : ordered.findIndex(track => track.id === options.startTrackId);
      if (ordered.length === 0 || startIndex < 0) return null;

      if (options?.libraryTotal !== undefined && !options.shuffle) {
        // The cursor counts what the list loaded, repeats included.
        return open(toQueueEntries(ordered), startIndex, "playAll", {
          offset: tracks.length,
          total: options.libraryTotal,
        });
      }

      return open(toQueueEntries(ordered), startIndex, "fixed");
    },

    /**
     * Shuffle all / Play all. Rejects when the first page fails; an answer
     * that lands after a newer start or Stop is dropped without a word.
     */
    startEndless: async (endlessMode: EndlessMode) => {
      const isCurrent = beginStart();

      if (endlessMode === "shuffle") {
        const response = await deps.getShuffleTracks(SHUFFLE_TRACKS_LIMIT);
        // Before the error too, so a stale failure reaches no one.
        if (!isCurrent()) return;
        // apiRequest resolves an error envelope: throw, or the caller's catch
        // never runs.
        if (response.error) {
          throw new Error(response.message || "Failed to fetch shuffle tracks");
        }
        if (response.data.tracks.length === 0) {
          emit({ type: "empty-library", mode: endlessMode });
          return;
        }

        // Later batches exclude queued ids; this covers repeats within the
        // first.
        open(toQueueEntries(dedupeById(response.data.tracks)), 0, "shuffle");
        return;
      }

      const response = await deps.getTracksPaginated(
        TRACKS_INFINITE_PAGE_SIZE,
        0,
      );
      if (!isCurrent()) return;
      if (response.error) {
        throw new Error(response.message || "Failed to fetch tracks");
      }
      if (response.data.tracks.length === 0) {
        emit({ type: "empty-library", mode: endlessMode });
        return;
      }

      open(toQueueEntries(response.data.tracks), 0, "playAll", {
        offset: response.data.tracks.length,
        total: response.data.total,
      });
    },

    /**
     * For a playlist whose later pages arrive while it plays. Tracks for a
     * replaced queue and ids already queued are dropped. reshuffleTail: a
     * shuffled batch appended to a shuffled queue is not a shuffle of it all.
     */
    extend: (
      forQueueId: number,
      tracks: PlayableTrackData[],
      options?: { reshuffleTail?: boolean },
    ) => {
      if (queueId !== forQueueId) return;

      const present = new Set(entries.map(entry => entry.track.id));
      const added = toQueueEntries(
        dedupeById(tracks).filter(track => !present.has(track.id)),
      );
      if (added.length === 0) return;

      // The button promised a shuffle of the whole playlist, so the unplayed
      // rest is re-shuffled; the played part keeps the current track's place.
      entries =
        options?.reshuffleTail && currentIndex >= 0
          ? [
              ...entries.slice(0, currentIndex + 1),
              ...shuffleArray([
                ...entries.slice(currentIndex + 1),
                ...added,
              ]),
            ]
          : [...entries, ...added];
      appended();
    },

    /** Moves to the next or previous track; a no-op at either end. */
    step: (direction: -1 | 1) => {
      waitingQueueId = null;
      const target = currentIndex + direction;
      if (currentIndex < 0 || target < 0 || target >= entries.length) return;

      currentIndex = target;
      queueChanged();
    },

    /**
     * The last track ended. A refill that failed or came back empty is asked
     * again, and the next append plays on.
     */
    waitForNext: () => {
      if (currentIndex < 0 || currentIndex < entries.length - 1) return;

      waitingQueueId = queueId;
      if (mode !== "fixed" && refillingQueueId !== queueId) {
        void refill(queueId, mode);
      }
    },

    /** The listener played on, or something else took the player. */
    stopWaiting: () => {
      waitingQueueId = null;
    },

    /** Drops a Shuffle all / Play all still waiting for its first page. */
    cancelPendingStart: () => {
      startIntent += 1;
      waitingQueueId = null;
    },

    stop: () => {
      // The new id drops a batch in flight; the intent drops a Shuffle all /
      // Play all still waiting for its first page.
      queueId += 1;
      startIntent += 1;
      entries = [];
      currentIndex = -1;
      mode = "fixed";
      trimmedCount = 0;
      playAllOffset = 0;
      playAllTotal = 0;
      publish();
    },

    isLive: (forQueueId: number) => queueId === forQueueId,

    beginStart,

    /**
     * Artwork changes leave the queue holding dead URLs outside the query
     * cache; each downloaded cover is replaced by its album's current one,
     * playing track first.
     */
    refreshArtwork: async () => {
      const albumByStaleCover = new Map<string, number>();
      const playingFirst =
        currentIndex >= 0 ? [entries[currentIndex], ...entries] : entries;
      for (const { track, cover } of playingFirst) {
        const isCopy = cover?.startsWith("/api/static/") ?? false;
        if (
          cover &&
          isCopy &&
          track.album_id.Valid &&
          !albumByStaleCover.has(cover)
        ) {
          albumByStaleCover.set(cover, track.album_id.Int64);
        }
      }

      const forQueueId = queueId;
      for (const [staleCover, albumId] of albumByStaleCover) {
        const freshCover = await deps.fetchAlbumCover(albumId);
        if (queueId !== forQueueId) return;
        if (freshCover === undefined || freshCover === staleCover) continue;

        const playing = entries[currentIndex];
        entries = entries.map(entry =>
          entry.cover === staleCover ? { ...entry, cover: freshCover } : entry,
        );
        // A cover the player is not showing changes nothing in the view.
        if (entries[currentIndex] !== playing) {
          publish();
        }
      }
    },
  };
}
