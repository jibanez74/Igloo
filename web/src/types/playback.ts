import type { STREAM_MODE_IDS } from "@/lib/constants";
import type {
  AudioStreamType,
  ChapterType,
  SubtitleType,
  VideoStreamType,
} from "@/types/movies";
import type { components } from "@/types/openapi.gen";

export type StreamModeId = (typeof STREAM_MODE_IDS)[number];

export type PlaybackMediaKind = "movie" | "episode";

/** Scopes every URL, key and progress row: a movie and episode share ids. */
export type PlaybackMediaRef = {
  kind: PlaybackMediaKind;
  id: number;
};

export type PlaybackVideoStreamType = Omit<VideoStreamType, "movie_id">;
export type PlaybackAudioStreamType = Omit<AudioStreamType, "movie_id">;
export type PlaybackSubtitleType = Omit<SubtitleType, "movie_id">;
export type PlaybackChapterType = Omit<ChapterType, "movie_id">;

export type WatchProgressType = components["schemas"]["WatchProgress"];

export type TrailerPreferencesData = components["schemas"]["TrailerPreferencesData"];
export type UpdateTrailerPreferencesRequest =
  components["schemas"]["UpdateTrailerPreferencesRequest"];
export type TrailerSource = components["schemas"]["TrailerSource"];
export type PrerollTrailer = components["schemas"]["PrerollTrailer"];
export type MoviePrerollData = components["schemas"]["MoviePrerollData"];

export type PlaybackSettings = {
  mode: StreamModeId;
  audioTrack: number;
  subtitleTrack: number | null;
};

export type DevicePlaybackPreferences = {
  preferredProfile: string | null;
  downloadMbps: number | null;
  preferredAudioLanguage: string | null;
  preferredSubtitleLanguage: string | null;
};

export type PlaybackStatus =
  | { kind: "ready" }
  | { kind: "notFound" }
  | { kind: "loading"; message: string }
  | { kind: "modeUnavailable"; modeLabel: string }
  | { kind: "error"; message: string };

/**
 * The player's state from before an hls.js media recovery, which reloads the
 * element: that pauses it and resets its time. `timeSec` is element time, null
 * when nothing had buffered.
 */
export type PlaybackBeforeRecovery = {
  timeSec: number | null;
  playing: boolean;
};

export type UpNextItem = {
  title: string;
  stillUrl: string | null;
  resume: boolean;
  onPlay: () => void;
};
