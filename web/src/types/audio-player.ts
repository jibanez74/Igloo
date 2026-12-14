import type { TrackType } from "./music";
import type { NullableInt64, NullableString } from "./nullable";

// What the player reads of a queued track; list rows lack the rest of an
// AlbumTrack.
export type QueueTrack = Pick<
  TrackType,
  "id" | "title" | "mime_type" | "album_id"
>;

export type PlayableTrackData = {
  id: number;
  title: string;
  duration: number;
  codec: string;
  bit_rate: number;
  album_id: NullableInt64;
  musician_id: NullableInt64;
  album_cover: NullableString;
  musician_name: NullableString;

  album_title?: NullableString;
  // The player hands it to <source type> and names it when it cannot play.
  mime_type: string;
};

// Primitives that change only on real playback events.
export type AudioPlayerNowPlaying = {
  currentTrackId: number | null;
  isPlaying: boolean;
  isExpanded: boolean;
};

export type AudioPlayerActions = {
  // startTrackId names a row's track: when it already plays, the click toggles
  // instead of restarting. Without it the queue restarts from its first track.
  // Returns the id extendQueue needs, or null when nothing started.
  // libraryTotal: the library's track count; the tracks are the head of its
  // list, and the queue goes on from where they end as Play all does.
  playTracks: (
    tracks: PlayableTrackData[],
    options?: { startTrackId?: number; shuffle?: boolean; libraryTotal?: number }
  ) => number | null;

  // Discards tracks for a replaced queue and ids already queued. reshuffleTail:
  // a shuffled batch appended to a shuffled queue is not a shuffle of it all.
  extendQueue: (
    rawTracks: PlayableTrackData[],
    queueId: number,
    options?: { reshuffleTail?: boolean }
  ) => void;

  isQueueLive: (queueId: number) => boolean;

  // For a caller that must await before playTracks: the check turns false once
  // a newer start, Stop or sign-out supersedes it.
  beginStart: () => () => boolean;

  // A page that must not be played over (video) drops a start still awaiting
  // its tracks, and an ended queue's wait for more.
  cancelPendingStart: () => void;

  startShufflePlayback: () => Promise<void>;

  startPlayAllPlayback: () => Promise<void>;

  stop: () => void;

  pause: () => void;

  togglePlay: () => void;

  expand: () => void;

  minimize: () => void;

  suspendKeyboard: () => void;
  resumeKeyboard: () => void;
};
