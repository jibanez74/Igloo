import type { TrackType } from "./music";
import type { NullableInt64, NullableString } from "./nullable";

export type AlbumInfoType = {
  cover: string | null;
  title: string;
  musician: string | null;
};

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
};

// Not a context, so a queue append never re-renders the shell or a list.
export type AudioPlayerQueueState = {
  // A late endless-queue batch appends only if its queueId is still live.
  queueId: number;

  currentTrack: TrackType | null;
  tracks: TrackType[];
  albumCover: string | null;
  albumTitle: string;
  musicianName: string | null;

  isShuffleMode: boolean;

  isPlayAllMode: boolean;

  // Keeps the "Track N of M" counter monotonic.
  trimmedCount: number;
};

// Primitives that change only on real playback events.
export type AudioPlayerNowPlaying = {
  currentTrackId: number | null;
  isPlaying: boolean;
  isExpanded: boolean;
};

export type AudioPlayerActions = {
  playTrack: (
    track: TrackType,
    playlist: TrackType[],
    albumInfo: AlbumInfoType
  ) => void;

  playTrackFromList: (
    rawTracks: PlayableTrackData[],
    startTrackId: number
  ) => void;

  // Always restarts. Pass rawTracks for a mixed queue, or albumInfo shows for
  // every track. Returns the id extendQueue needs, or null.
  playQueue: (
    tracks: TrackType[],
    albumInfo: AlbumInfoType,
    rawTracks?: PlayableTrackData[]
  ) => number | null;

  shuffleQueue: (
    tracks: TrackType[],
    albumInfo: AlbumInfoType,
    rawTracks?: PlayableTrackData[]
  ) => number | null;

  // Discards tracks for a replaced queue and ids already queued. reshuffleTail:
  // a shuffled batch appended to a shuffled queue is not a shuffle of it all.
  extendQueue: (
    rawTracks: PlayableTrackData[],
    queueId: number,
    options?: { reshuffleTail?: boolean }
  ) => void;

  isQueueLive: (queueId: number) => boolean;

  // For a caller that must await before playQueue: the check turns false once
  // a newer start, Stop or sign-out supersedes it.
  beginStart: () => () => boolean;

  startShufflePlayback: () => Promise<void>;

  startPlayAllPlayback: () => Promise<void>;

  setTrack: (track: TrackType) => void;

  stop: () => void;

  pause: () => void;

  togglePlay: () => void;

  expand: () => void;

  minimize: () => void;

  suspendKeyboard: () => void;
  resumeKeyboard: () => void;
};
