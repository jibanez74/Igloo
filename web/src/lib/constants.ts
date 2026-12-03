import { MOTION_DURATIONS_MS } from "@/lib/theme-tokens";

/** Product name used in document titles and head metadata. */
export const APP_NAME = "Igloo";

/** Default page description (root route head) and the web manifest's. */
export const APP_DESCRIPTION =
  "Igloo is your personal media center for movies, TV Shows, music, personal videos and so much more. Stream and organize your entire media library.";

// TanStack Query keys. Keep these values stable and use the exported constants
// for query options, cache reads/writes, invalidation, and tests.
export const ADMIN_USERS_KEY = "admin-users";
export const AUTH_USER_KEY = "auth-user";
export const SETTINGS_KEY = "settings";
export const GENERAL_SETTINGS_KEY = "general-settings";
export const PLAYBACK_SETTINGS_KEY = "playback-settings";

export const DEVICES_KEY = "devices";
export const USER_PIN_KEY = "user-pin";
export const TRAILER_PREFERENCES_KEY = "trailer-preferences";

export const NOTIFICATIONS_KEY = "notifications";
export const NOTIFICATIONS_UNREAD_COUNT_KEY = "notifications-unread-count";

export const NOTIFICATION_TITLES = {
  MOVIE_REQUEST: "movie_request",
  ALBUM_REQUEST: "album_request",
  TRACK_REQUEST: "track_request",
  OTHER: "other",
} as const;

export const WATCH_ROOMS_KEY = "watch-rooms";
export const WATCH_ROOM_KEY = "watch-room";
export const WATCH_ROOM_INVITE_USERS_KEY = "watch-room-invite-users";

export const WATCH_ROOM_EVENT_TYPES = {
  ROOM_SNAPSHOT: "room_snapshot",
  PLAYBACK_CHANGED: "playback_changed",
  MEMBER_JOINED: "member_joined",
  MEMBER_LEFT: "member_left",
  MEMBERS_CHANGED: "members_changed",
  ROOM_DELETED: "room_deleted",
  ROOM_ACCESS_REVOKED: "room_access_revoked",
  PONG: "pong",
} as const;

export const WATCH_ROOM_CLIENT_EVENT_TYPES = {
  PLAY: "play",
  PAUSE: "pause",
  SEEK: "seek",
  PING: "ping",
} as const;

export const TMDB_STATUS_KEY = "tmdb-status";
export const SPOTIFY_STATUS_KEY = "spotify-status";
export const ALBUM_SEARCH_STATUS_KEY = "album-search-status";

export const MOVIES_IN_THEATERS_KEY = "movies-in-theaters";
export const LATEST_MOVIES_KEY = "latest-movies";
export const LATEST_SHOWS_KEY = "latest-shows";
export const SHOW_DETAILS_KEY = "show-details";
export const SHOW_SEASON_EPISODES_KEY = "show-season-episodes";
export const SHOWS_LIBRARY_KEY = "shows-library";
export const SHOWS_GENRES_KEY = "shows-genres";
export const SHOWS_BY_GENRE_KEY = "shows-by-genre";
export const SHOWS_STATS_KEY = "shows-stats";
export const CONTINUE_WATCHING_KEY = "continue-watching";
export const MOVIE_DETAILS_KEY = "movie-details";
export const LIBRARY_MOVIE_DETAILS_KEY = "library-movie-details";
export const MOVIE_TECHNICAL_DETAILS_KEY = "movie-technical-details";
export const MOVIES_LIBRARY_KEY = "movies-library";
export const MOVIES_GENRES_KEY = "movies-genres";
export const MOVIES_BY_GENRE_KEY = "movies-by-genre";
export const MOVIES_STATS_KEY = "movies-stats";
// A person page: TMDB credits joined with the local movies and shows they
// link to, so a library change can change it.
export const PERSON_KEY = "person";
export const MOVIES_LIKED_KEY = "movies-liked";
export const MOVIE_LIKE_STATUS_KEY = "movie-like-status";
export const MOVIE_WATCH_PROGRESS_KEY = "movie-watch-progress";
export const MOVIE_PREROLL_KEY = "movie-preroll";
export const EPISODE_KEY = "episode";
export const EPISODE_TECHNICAL_DETAILS_KEY = "episode-technical-details";
export const EPISODE_WATCH_PROGRESS_KEY = "episode-watch-progress";
export const MOVIE_PLAYLISTS_KEY = "movie-playlists";
export const MOVIE_PLAYLIST_DETAILS_KEY = "movie-playlist-details";
export const MOVIE_PLAYLIST_MOVIES_KEY = "movie-playlist-movies";

export const LATEST_ALBUMS_KEY = "latest-albums";
export const ALBUM_DETAILS_KEY = "album-details";
export const MUSICIAN_DETAILS_KEY = "musician-details";
export const TRACKS_INFINITE_KEY = "tracks-infinite";
export const ALBUMS_PAGINATED_KEY = "albums-paginated";
export const MUSICIANS_PAGINATED_KEY = "musicians-paginated";
export const MUSIC_STATS_KEY = "music-stats";
export const PLAYLISTS_KEY = "playlists";
export const PLAYLIST_DETAILS_KEY = "playlist-details";
export const PLAYLIST_TRACKS_KEY = "playlist-tracks";
export const LIKED_TRACKS_KEY = "liked-tracks";
export const LIKED_TRACK_IDS_KEY = "liked-track-ids";

export const SEARCH_ALL_KEY = "search-all";
export const SEARCH_CATEGORY_KEYS = {
  movies: "search-movies",
  shows: "search-shows",
  albums: "search-albums",
  musicians: "search-musicians",
  tracks: "search-tracks",
} as const;

// Shared API validation limits. Keep form validation and user-facing limit
// messages derived from these values so they cannot drift apart. The limits
// are enforced server-side in server/cmd/api/user_handler.go (name, email,
// password) and server/cmd/api/playlist_handler.go (playlist name,
// description), which count Unicode code points — validate with code points
// (e.g. Array.from(value).length), not .length, for fields that accept
// astral characters.
export const USER_NAME_MAX_LENGTH = 100;
export const USER_EMAIL_MAX_LENGTH = 255;
export const USER_PASSWORD_MIN_LENGTH = 9;
export const USER_PASSWORD_MAX_BYTES = 72;
/** Profile PIN is exactly 4 ASCII digits (server/cmd/api/user_pin_handler.go). */
export const USER_PIN_LENGTH = 4;
export const PLAYLIST_NAME_MAX_LENGTH = 255;
export const PLAYLIST_DESCRIPTION_MAX_LENGTH = 1000;

// App bootstrap timing. The splash CSS transition and AppBoot removal use the
// same post-hydration window.
export const SPLASH_REMOVE_DELAY_MS = 260;

// Pagination and list-size defaults. These values mirror server defaults where
// noted and should be used by API wrappers, query options, routes, and tests.
export const SEARCH_PER_PAGE = 24;
export const ALBUMS_PER_PAGE = 24;
export const MUSICIANS_PER_PAGE = 24;
export const MOVIES_PER_PAGE = 24;
export const SHOWS_PER_PAGE = 24;
export const TRACKS_INFINITE_PAGE_SIZE = 50;
export const PLAYLIST_TRACKS_PAGE_SIZE = 50;
export const LIKED_TRACKS_PER_PAGE = 50;
export const SHUFFLE_TRACKS_LIMIT = 50;
// How many already-queued track ids a shuffle refill sends back so the server
// samples around them. Matches the server's own cap.
export const SHUFFLE_EXCLUDE_LIMIT = 200;

// Singular/plural forms of each library's item noun, for counts and headings
// ("1 show", "24 shows") across the library, playlist and search pages.
export const LIBRARY_NOUNS = {
  movie: { singular: "movie", plural: "movies" },
  show: { singular: "show", plural: "shows" },
  album: { singular: "album", plural: "albums" },
  musician: { singular: "musician", plural: "musicians" },
  track: { singular: "track", plural: "tracks" },
} as const;

// Route search defaults: what each paged route's schema fills in when the URL
// says nothing, and what its `stripSearchParams` middleware removes again on
// navigation, so a URL spells out only what differs from the default. Links
// and loaders read the same objects, and test/lib/route-search.test.ts pins
// them to the schemas.
export const MOVIES_INDEX_DEFAULT_SEARCH = {
  tab: "all" as const,
  allPage: 1,
  sort: "asc" as const,
  genresPage: 1,
  playlistsPage: 1,
};

export const MOVIE_PLAYLIST_DEFAULT_SEARCH = {
  page: 1,
  sort: "asc" as const,
};

/** Search when opening /movies on the Playlists tab (e.g. back link from a movie playlist). */
export const MOVIES_PLAYLISTS_TAB_SEARCH = { tab: "playlists" as const };

/** Search when opening /music on the Playlists tab (e.g. after deleting a playlist). */
export const MUSIC_PLAYLISTS_TAB_SEARCH = { tab: "playlists" as const };

export const SHOWS_INDEX_DEFAULT_SEARCH = {
  tab: "all" as const,
  allPage: 1,
  sort: "asc" as const,
  genresPage: 1,
};

export const MUSIC_INDEX_DEFAULT_SEARCH = {
  tab: "albums" as const,
  albumsPage: 1,
  musiciansPage: 1,
  playlistsView: "playlists" as const,
  likedTracksPage: 1,
};

export const SEARCH_INDEX_DEFAULT_SEARCH = {
  q: "",
  tab: "all" as const,
  page: 1,
};

// TMDB image proxy settings. API responses provide paths only; the frontend
// builds same-origin proxy URLs with these sizes.
export const TMDB_IMAGE_BASE = "/api/tmdb/images";
export const YOUTUBE_THUMBNAIL_BASE = "/api/youtube/thumbnails";
export const TMDB_BACKDROP_SIZE = "w1280";
export const TMDB_POSTER_SIZE = "w500";
export const TMDB_PROFILE_SIZE = "w185";
// Episode stills are 16:9, so they take the wide poster size rather than a
// profile size; network logos are small and take the narrowest size the proxy
// accepts. The proxy allows only original, w1280, w500, w185, and w92.
export const TMDB_STILL_SIZE = "w500";
// A genre tile shows its backdrop at well under 300 px wide.
export const TMDB_TILE_BACKDROP_SIZE = "w500";
export const TMDB_LOGO_SIZE = "w92";

// Virtual-list measurements in pixels. These keep virtualized rows stable and
// must match the rendered heights of TrackItem (p-3 row + two text lines) and
// LetterHeader (py-3 + text-2xl + 1px border); an undersized estimate makes the
// absolutely-positioned rows overlap their neighbors.
export const VIRTUAL_LIST_LETTER_HEIGHT = 57;
export const VIRTUAL_LIST_TRACK_HEIGHT = 68;

// Shared surface for library and search track lists. Keeps list frames visually
// identical: card radius plus standard surface and border tokens.
export const TRACK_LIST_CONTAINER_CLASS =
  "overflow-hidden rounded-xl border border-border bg-card/50";

// Shared surface for the track lists on the album and musician detail pages —
// a softer glacier-tinted frame, deliberately distinct from the library look.
export const DETAIL_TRACK_LIST_CONTAINER_CLASS =
  "overflow-hidden rounded-xl border border-primary/10 bg-muted/30";

// Playback and HLS constants. Stream modes are the source of truth for IDs,
// labels, and profile metadata used by route validation and playback UI.
export const STREAM_MODES = [
  {
    id: "direct",
    label: "Original file — plays as-is",
    type: "direct",
    maxHeight: 0,
  },
  {
    id: "remux",
    label: "Original video, adjusted audio",
    type: "remux",
    maxHeight: 0,
  },
  {
    id: "2160p_16mbps",
    label: "4K — highest quality",
    type: "transcode",
    maxHeight: 2160,
  },
  {
    id: "1080p_8mbps",
    label: "1080p — best quality",
    type: "transcode",
    maxHeight: 1080,
  },
  {
    id: "1080p_6mbps",
    label: "1080p — high quality",
    type: "transcode",
    maxHeight: 1080,
  },
  {
    id: "1080p_4mbps",
    label: "1080p — balanced",
    type: "transcode",
    maxHeight: 1080,
  },
  {
    id: "720p_3mbps",
    label: "720p — lower bandwidth",
    type: "transcode",
    maxHeight: 720,
  },
] as const;

function streamModeIds<T extends readonly { id: string }[]>(modes: T) {
  return modes.map((mode) => mode.id) as {
    readonly [K in keyof T]: T[K] extends { readonly id: infer Id }
      ? Id
      : never;
  };
}

export const STREAM_MODE_IDS = streamModeIds(STREAM_MODES);

export const HLS_PLAYBACK_SESSION_QUERY_PARAM = "playback_session";
/** Declares the codecs besides H.264 a remux may copy (see hlsVideoCodecsFor). */
export const HLS_VIDEO_CODECS_QUERY_PARAM = "video_codecs";
/** Marks a manifest request as a refresh-only keepalive ping (see useHlsSessionKeepalive). */
export const HLS_KEEPALIVE_QUERY_PARAM = "keepalive";
export const MOVIE_SEEK_STEP_SEC = 10;
export const AUDIO_SEEK_STEP_SECONDS = 10;
export const MOVIE_VOLUME_STEP = 0.1;
export const AUDIO_VOLUME_STEP = 0.1;
export const MOVIE_CONTROLS_IDLE_MS = 3000;
export const WATCH_PROGRESS_SAVE_INTERVAL_MS = 15_000;
/**
 * How long an ordinary watch-progress save may take. Saves run one after
 * another, so a request the server never answers would hold back every later
 * one; giving up before the next interval save lets that save go out.
 */
export const WATCH_PROGRESS_SAVE_TIMEOUT_MS = 10_000;
export const PLAYBACK_EXIT_SYNC_TIMEOUT_MS = 2_000;
/**
 * The deadline of every API request unless its helper sets its own. Some
 * routes wait on a provider: one TMDB call makes up to three 10 s attempts
 * (about 31 s), a movie search can make two, and Spotify adds a token fetch
 * and short rate-limit waits. The deadline sits above that chain, so only a
 * request nobody will answer reaches it.
 */
export const API_REQUEST_TIMEOUT_MS = 90_000;
/** An avatar upload's deadline: up to 20 MB, possibly over a slow uplink. */
export const AVATAR_UPLOAD_TIMEOUT_MS = 120_000;
/** Seconds the up-next card counts down before starting the next episode. */
export const UP_NEXT_COUNTDOWN_SEC = 10;

// Trailer pre-roll. The queue request is bounded so a slow server never
// delays the movie, and the movie stream is prepared (mounting the player
// starts the HLS session) only in the final seconds of the last trailer so
// no transcode slot is held for the whole pre-roll.
export const PREROLL_FETCH_TIMEOUT_MS = 8_000;
export const PREROLL_MOVIE_WARMUP_SEC = 20;
export const TRAILER_COUNT_OPTIONS = [1, 2, 3, 4, 5] as const;
export const TRAILER_SOURCE_OPTIONS = [
  { value: "library", label: "My library" },
  { value: "theaters", label: "In theaters" },
  { value: "both", label: "Both" },
] as const satisfies ReadonlyArray<{ value: string; label: string }>;
/** Floor for persisting/offering resume; the server's continue-watching query uses the same 30s floor. */
export const WATCH_PROGRESS_MIN_SECONDS = 30;
/**
 * How far saved progress must be past a play URL's `start` before the page
 * offers it. The URL keeps the last seek, not the last position, so a
 * restored tab or a reload can open well behind where the viewer stopped;
 * progress is saved every 15 s, so a small lead is just the save cadence.
 */
export const RESUME_AHEAD_THRESHOLD_SEC = 30;
/** Share of the runtime at which the server marks an item watched; resume stops being offered there. */
export const WATCH_PROGRESS_COMPLETION_THRESHOLD = 0.95;
export const HLS_FORWARD_REBASE_THRESHOLD_SEC = 120;
/** Quiet time after the last seek event before the player reports where a run of seeks ended. */
export const HLS_SEEK_SETTLE_MS = 250;
/**
 * An element seek this close to where playback rested is hls.js nudging past
 * a stall or a buffer gap, not the viewer, so it never outranks the viewer's
 * own last seek.
 */
export const HLS_SEEK_NUDGE_TOLERANCE_SEC = 1;
/** Delay before the mid-playback buffering spinner appears, to avoid flicker on sub-perceptual stalls. */
export const MOVIE_BUFFERING_SPINNER_DELAY_MS = 300;
export const MEDIA_ERR_DECODE = 3;
export const MEDIA_ERR_SRC_NOT_SUPPORTED = 4;

/**
 * Direct play that produced no metadata and no progress within this window is
 * treated as silently failed and falls back to remux: the important container
 * failures (e.g. MKV in Chromium) stall at 0ms without ever raising a
 * MediaError. Generous enough for a slow first byte on a large file.
 */
export const DIRECT_PLAY_STALL_TIMEOUT_MS = 10_000;

/** Max session-lost recoveries per incident (enforced in `useHlsSessionRecovery`). */
export const HLS_SESSION_LOST_MAX_ATTEMPTS = 3;
/** Min ms between recovery attempts, so a 404 that comes back at once cannot loop tightly. */
export const HLS_SESSION_LOST_MIN_INTERVAL_MS = 2000;
/**
 * A session loss this long after the previous recovery attempt starts a new
 * incident with a full budget. Must be longer than one failed rebase cycle
 * (startup plus a buffer's worth of playback), or a failure that repeats at
 * the same point would get a fresh budget on every cycle.
 */
export const HLS_SESSION_LOST_INCIDENT_WINDOW_MS = 60_000;

/** Max manifest retries per stream window while the server is at transcode capacity (503). */
export const HLS_CAPACITY_RETRY_MAX_ATTEMPTS = 6;
/** Retry delay when the server's 503 response carries no usable Retry-After header. */
export const HLS_CAPACITY_RETRY_FALLBACK_SEC = 5;

/**
 * Manifest response header naming the profile the server actually ran. A remux
 * request that fails the server's safety gate is still served from the
 * /hls/remux/ path, so the URL alone cannot tell the client what it is getting.
 */
export const HLS_EFFECTIVE_PROFILE_HEADER = "X-Igloo-Effective-Profile";
/** Manifest response header reporting where rebased HLS media actually begins. */
export const HLS_ACTUAL_START_HEADER = "X-Igloo-Actual-Start";
/**
 * Segment 404 response header the server sets only when FFmpeg exited cleanly
 * without ever writing the requested file: that 404 is the end of the media,
 * while an unmarked one is a lost session to rebase.
 */
export const HLS_SEGMENT_STATUS_HEADER = "X-Igloo-Segment";
export const HLS_SEGMENT_STATUS_PAST_END = "past-end";

/** Manifest refetch cadence that keeps the server HLS session's idle TTL (5 min) refreshed while the ready player is mounted and not waiting for capacity. */
export const HLS_SESSION_KEEPALIVE_INTERVAL_MS = 120_000;
/** hls.js: manifest / level request timeout (ms). */
export const HLS_JS_LOAD_TIMEOUT_MS = 120_000;
/**
 * hls.js: fragment request timeout (ms). The server long-polls a segment
 * request for up to 120s before answering 503, and it sends no bytes at all
 * while it waits, so this budget covers time-to-first-byte as well. It must
 * stay above the server's deadline: matching it turns every slow segment into
 * a race between an unrecoverable client timeout and a 503 the client can act
 * on. Keep in sync with hlsSegmentWait in server/cmd/api/hls_handler.go.
 */
export const HLS_JS_FRAG_LOAD_TIMEOUT_MS = 150_000;
/** Retries of a segment the server reports as not yet produced (503). */
export const HLS_SEGMENT_NOT_READY_MAX_RETRIES = 3;

/**
 * Delays before each retry of a load that got no answer at all: a timeout, or
 * a dropped connection (status 0), which is also what a restarting server
 * looks like. Long enough in total for a restart to finish.
 */
export const HLS_NETWORK_RECOVERY_DELAYS_MS = [2_000, 4_000, 8_000] as const;
/** Resume HLS sessions this far before the target so short rewinds work without rebasing. */
export const HLS_RESUME_REWIND_BUFFER_SEC = 10;
/** hls.js: seconds of already-played buffer to keep behind the playhead. */
export const HLS_JS_BACK_BUFFER_LENGTH_SEC = 120;

// Playback settings dialog UI values and class contracts.
export const PLAYBACK_SETTINGS_SUMMARY_LOADING = "Loading playback options…";
/** Subtitle preference and track-select value when subtitles are off. */
export const SUBTITLE_OFF_VALUE = "off";
/** Upper bound (exclusive) for a device's reported download speed, in Mbps. */
export const DOWNLOAD_SPEED_MAX_MBPS = 10_000;
/** ISO 639-1/639-2 language code accepted for audio and subtitle preferences. */
export const LANGUAGE_CODE_PATTERN = /^[a-z]{2,3}$/;
/** Single audio stream placeholder option value/index. */
export const AUDIO_TRACK_SELECT_DEFAULT_VALUE = "0";
export const AUDIO_TRACK_DEFAULT_LABEL = "Default";
export const SUBTITLES_NONE_LABEL = "None";
/** Explains why choosing a non-first audio track switches away from direct play. */
export const AUDIO_TRACK_MODE_NOTE_ID = "audio-track-mode-note";
export const AUDIO_TRACK_MODE_NOTE =
  "Direct play always uses the first audio track, so playback switched to “Original video, adjusted audio.” The picture is untouched.";
/**
 * The one focus ring, per design-system §1.7 — the shadcn
 * `ring-[3px] ring-ring/50` recipe, so inline (non-shadcn) controls match the
 * primitives exactly. Only shows for keyboard users (`focus-visible`, not
 * `focus`). Pinned by src/test/lib/constants-contracts.test.ts.
 */
export const FOCUS_VISIBLE_RING_CLASS =
  "focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-hidden";

/**
 * The same ring, driven by a `peer` input rather than the element itself
 * (design-system §1.7). Used where a visually rich `<Label>` stands in for an
 * `sr-only` radio — the TMDB and Spotify pickers — so the label shows the
 * focus the radio actually holds.
 */
export const PEER_FOCUS_VISIBLE_RING_CLASS =
  "peer-focus-visible:border-ring peer-focus-visible:ring-[3px] peer-focus-visible:ring-ring/50";

/**
 * A control whose save is in flight (design-system §3.7): it stays focusable
 * (`aria-disabled` or `readOnly`, never `disabled`), so this is what shows it
 * is busy. Lighter than the disabled dim, with a progress cursor.
 */
export const BUSY_CONTROL_CLASS = "cursor-progress opacity-70";

/**
 * Radix Select content uses `data-slot="select-content"` in components/ui/select.tsx.
 * Used to avoid closing a dialog when interacting with a portaled select.
 */
export const SELECT_CONTENT_SLOT_SELECTOR = "[data-slot='select-content']";

/**
 * Spotify brand accent (the recognizable Spotify green). This is a deliberate
 * *brand* color, not a semantic design token — it identifies Spotify-sourced data
 * (the Spotify glyph) and intentionally sits outside the OKLCH token system.
 * The light-theme shades are darkened so the green stays readable on light surfaces.
 */
// eslint-disable-next-line no-restricted-syntax -- deliberate Spotify brand green (see docstring above)
export const SPOTIFY_BRAND_ICON_CLASS = "text-green-600 dark:text-green-500";

// Subtitle and language constants used to choose supported subtitle behavior
// and format audio/subtitle labels.
// Matches the server's list (server/cmd/internal/helpers/subtitles.go): the
// WebVTT route answers 415 for these codecs.
export const BITMAP_SUBTITLE_CODECS = [
  "hdmv_pgs_subtitle",
  "dvd_subtitle",
  "dvb_subtitle",
  "xsub",
] as const;

/** ISO 639-2 three-letter codes → ISO 639-1 two-letter codes for the supported languages.
 * ffprobe often emits 3-letter codes; the user-facing language picker uses 2-letter codes. */
export const ISO_639_2_TO_1: Record<string, string> = {
  ara: "ar",
  ces: "cs",
  cze: "cs",
  dan: "da",
  deu: "de",
  ger: "de",
  ell: "el",
  gre: "el",
  eng: "en",
  spa: "es",
  fin: "fi",
  fra: "fr",
  fre: "fr",
  heb: "he",
  hin: "hi",
  hun: "hu",
  ita: "it",
  jpn: "ja",
  kor: "ko",
  nld: "nl",
  dut: "nl",
  nor: "no",
  pol: "pl",
  por: "pt",
  ron: "ro",
  rum: "ro",
  rus: "ru",
  swe: "sv",
  tha: "th",
  tur: "tr",
  ukr: "uk",
  vie: "vi",
  zho: "zh",
  chi: "zh",
};

/** ISO 639-1 two-letter codes → English display names (audio + subtitle labels). */
export const LANGUAGE_NAMES: Record<string, string> = {
  ar: "Arabic",
  cs: "Czech",
  da: "Danish",
  de: "German",
  el: "Greek",
  en: "English",
  es: "Spanish",
  fi: "Finnish",
  fr: "French",
  he: "Hebrew",
  hi: "Hindi",
  hu: "Hungarian",
  it: "Italian",
  ja: "Japanese",
  ko: "Korean",
  nl: "Dutch",
  no: "Norwegian",
  pl: "Polish",
  pt: "Portuguese",
  ro: "Romanian",
  ru: "Russian",
  sv: "Swedish",
  th: "Thai",
  tr: "Turkish",
  uk: "Ukrainian",
  vi: "Vietnamese",
  zh: "Chinese",
};

// Shared motion tokens and class contracts. Keep reduced-motion behavior in
// these constants so components stay consistent.
//
// The numbers live in src/lib/theme-tokens.ts, which also makes them the
// `duration-micro` / `duration-standard` / `duration-page` utilities.
// MICRO and PAGE have no direct importer: they are the declared duration scale
// that the class strings below are checked against (motion-contracts.test.ts
// derives `duration-micro` / `duration-page` from them). They are load-bearing, not
// dead — deleting them silently removes that agreement check.
export const MOTION_DURATION_MICRO_MS = MOTION_DURATIONS_MS.micro;
export const MOTION_DURATION_STANDARD_MS = MOTION_DURATIONS_MS.standard;
export const MOTION_DURATION_PAGE_MS = MOTION_DURATIONS_MS.page;

export const MOTION_MICRO_CONTROL_CLASS =
  "transition-[background-color,border-color,color,box-shadow,opacity] duration-micro ease-out motion-reduce:transition-none";
export const MOTION_MICRO_OPACITY_CLASS =
  "transition-opacity duration-micro motion-reduce:transition-none";
export const MOTION_MICRO_COLORS_CLASS =
  "transition-colors duration-micro motion-reduce:transition-none";
export const MOTION_PROGRESS_FILL_CLASS =
  "transition-[width] duration-micro ease-out motion-reduce:transition-none";
export const MOTION_PROGRESS_THUMB_REVEAL_CLASS = MOTION_MICRO_OPACITY_CLASS;
export const MOTION_CONTROL_THUMB_TRANSFORM_CLASS =
  "transition-transform duration-standard motion-reduce:transition-none";
export const MOTION_SETTINGS_SURFACE_CLASS =
  "transition-colors duration-standard motion-reduce:transition-none";
export const MOTION_TRACK_ROW_CLASS =
  "transition-[background-color,opacity,box-shadow] duration-micro motion-reduce:transition-none";
export const MOTION_TRACK_PLAY_BUTTON_CLASS =
  "transition-[background-color,color,opacity] duration-micro motion-reduce:transition-none";
export const MOTION_PLAYER_CHROME_PANEL_CLASS =
  "transition-[opacity,transform] duration-standard ease-out motion-reduce:transform-none motion-reduce:transition-none";
export const MOTION_MEDIA_OVERLAY_ENTER_CLASS =
  "animate-in duration-standard ease-out fill-mode-both zoom-in-95 fade-in slide-in-from-bottom-2 motion-reduce:translate-y-0 motion-reduce:scale-100 motion-reduce:animate-none motion-reduce:opacity-100";
export const MOTION_PLAYER_CHROME_ENTER_CLASS =
  "animate-in duration-standard ease-out fill-mode-both fade-in slide-in-from-bottom motion-reduce:translate-y-0 motion-reduce:animate-none motion-reduce:opacity-100";
export const MOTION_PLAYER_CHROME_BUTTON_CLASS = MOTION_MICRO_CONTROL_CLASS;
/**
 * The windowed player's frame: the centred shell and the 16:9 box inside it,
 * shared by VideoPlayer and the poster placeholder VideoPlaybackPage shows
 * while neither the movie nor the pre-roll is mounted (design-system §3.5).
 */
export const PLAYER_FRAME_SHELL_CLASS =
  "relative flex min-h-0 w-full flex-1 items-center justify-center p-4";
export const PLAYER_FRAME_CLASS = "aspect-video w-full max-w-6xl";
export const MOTION_PAGE_ENTER_CLASS =
  "animate-in duration-page ease-out fill-mode-both fade-in slide-in-from-bottom-2 motion-reduce:translate-y-0 motion-reduce:animate-none motion-reduce:opacity-100";
export const MOTION_SECTION_ENTER_CLASS =
  "animate-in duration-standard ease-out fade-in-0 fill-mode-both motion-reduce:animate-none motion-reduce:opacity-100";
export const MOTION_SECTION_ENTER_DELAYED_CLASS =
  "animate-in delay-75 duration-standard ease-out fade-in-0 fill-mode-both motion-reduce:animate-none motion-reduce:opacity-100 motion-reduce:delay-0";
export const MOTION_LOADING_STATE_CLASS =
  "animate-pulse motion-reduce:animate-none";
export const MOTION_SPINNER_STATE_CLASS =
  "animate-spin motion-reduce:animate-none";
export const DETAIL_PAGE_CONTENT_ENTER_CLASS = MOTION_PAGE_ENTER_CLASS;
/**
 * Detail-page hero scrims (design-system §1.2 over-media exception: literal
 * black for text legibility on the backdrop; the fade tracks the theme so the
 * hero blends into the page canvas). Shared by DetailBackdrop and
 * DetailSkeleton. Static gradients — no motion involved.
 */
export const DETAIL_HERO_SCRIM_SIDE_CLASS =
  "absolute inset-0 hidden bg-linear-to-r from-black/70 via-black/35 to-transparent lg:block";
// Below `lg` the poster, title, chips and actions stack over the whole
// picture, so the scrim covers all of it there and is darker; from `lg` the
// words keep to the lower left and the side scrim carries them.
export const DETAIL_HERO_SCRIM_BOTTOM_CLASS =
  "absolute inset-x-0 bottom-0 h-full bg-linear-to-t from-black/95 via-black/70 via-45% to-black/30 lg:h-3/5 lg:from-black/90 lg:via-black/50 lg:via-50% lg:to-transparent";
export const DETAIL_HERO_SCRIM_FADE_CLASS =
  "absolute inset-x-0 bottom-0 h-24 bg-linear-to-t from-background to-transparent";
/**
 * Detail-page hero geometry, shared by DetailHero and DetailSkeleton so the
 * skeleton matches the real layout exactly
 * (design-system §3.4). Full-bleed backdrop shell + bottom-anchored content.
 */
export const DETAIL_HERO_SHELL_CLASS =
  "relative -mx-4 -mt-6 flex min-h-104 flex-col justify-end overflow-hidden sm:-mx-6 sm:min-h-120 lg:-mx-8 lg:min-h-[min(60svh,44rem)]";
export const DETAIL_HERO_CONTENT_CLASS =
  "relative z-10 w-full px-4 pt-40 pb-6 text-center sm:px-6 sm:pb-8 lg:max-w-4xl lg:px-8 lg:pb-12 lg:text-left";
/**
 * Music detail-page geometry (album, musician, playlist), shared with
 * MusicDetailSkeleton so the skeleton matches the real layout exactly
 * (design-system §3.2/§3.4). The shell pulls the album and musician heroes up
 * over their MusicDetailBackdrop band; the hero row puts the art beside the
 * text column; the actions row holds the Play/Shuffle pair.
 */
export const MUSIC_DETAIL_SHELL_CLASS =
  "relative z-10 -mt-20 sm:-mt-24 md:-mt-28 lg:-mt-32";
export const MUSIC_DETAIL_HERO_ROW_CLASS =
  "mb-10 flex min-w-0 flex-col gap-6 sm:gap-8 lg:flex-row lg:items-start lg:gap-10";
export const MUSIC_DETAIL_ACTIONS_CLASS =
  "mt-6 flex flex-col gap-3 sm:flex-row sm:flex-wrap sm:justify-center lg:justify-start";
/**
 * Extra bottom padding for heroes without an actions slot: keeps the
 * bottom-most text line clear of the DETAIL_HERO_SCRIM_FADE_CLASS gradient
 * (h-24), whose from-background stop is near-white in the light theme.
 */
export const DETAIL_HERO_CONTENT_NO_ACTIONS_CLASS =
  "pb-24 sm:pb-24 lg:pb-24";
/**
 * The box under over-media chrome when the media itself is missing: a navy
 * tile that is the same in both themes (design-system §1.2), so the literal
 * black scrims and white titles that sit on it read the same way they do on a
 * poster. `bg-muted` is near-white in light and turned them into a smear.
 * Shared by PosterCard, DetailBackdrop and DetailHero's poster figure; the
 * icon inside inherits the tile's foreground.
 */
export const MEDIA_FALLBACK_SURFACE_CLASS =
  "bg-media-fallback text-media-fallback-foreground";
export const CARD_INTERACTIVE_SURFACE_CLASS =
  "transition-[border-color,box-shadow,transform] duration-standard ease-out motion-reduce:transition-colors motion-reduce:hover:translate-y-0";
/**
 * Shared media-card chrome: tokenized surface + glacier hover glow. Embeds
 * CARD_INTERACTIVE_SURFACE_CLASS so the hover effects always animate, even
 * when the surface is used on its own.
 */
export const CARD_SURFACE_CLASS = `${CARD_INTERACTIVE_SURFACE_CLASS} group relative overflow-hidden rounded-xl border border-border bg-card hover:-translate-y-1 hover:border-primary/50 hover:shadow-xl hover:shadow-primary/20`;
export const CARD_MEDIA_HOVER_CLASS =
  "transition-transform duration-standard ease-out group-hover:scale-105 motion-reduce:transition-none motion-reduce:group-hover:scale-100";
export const CARD_OVERLAY_REVEAL_CLASS =
  "transition-opacity duration-standard ease-out motion-reduce:transition-none";
export const CARD_ACTION_REVEAL_CLASS =
  "transition-[background-color,opacity,transform] duration-standard ease-out motion-reduce:scale-100 motion-reduce:transition-colors";
/**
 * Whole-card focus ring for media cards (design-system §1.7) — the intentional
 * focus-within variant of the single ring recipe, shown on the `<article>` so
 * the card indicates focus wherever it lands inside.
 */
export const CARD_FOCUS_WITHIN_RING_CLASS =
  "focus-within:ring-2 focus-within:ring-ring focus-within:ring-offset-2 focus-within:ring-offset-background";
/**
 * The width of one card in a home rail (design-system §3.2). A rail scrolls
 * sideways, so its cards keep one width however many there are; these step up
 * with the viewport. Posters are 2:3 and albums square, so an album is a
 * little wider to stand as tall as its neighbours' titles need.
 */
export const HOME_RAIL_POSTER_ITEM_CLASS = "w-32 sm:w-36 lg:w-40";
export const HOME_RAIL_ALBUM_ITEM_CLASS = "w-36 sm:w-40 lg:w-44";
/**
 * The canonical library poster grid (design-system §3.2): fixed columns per
 * breakpoint so a full page of cards lines up, unlike the auto-fill Home rows.
 */
export const LIBRARY_POSTER_GRID_CLASS =
  "grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-6";
/**
 * Five columns on large screens for square-art cards - musician thumbs and
 * playlist covers read better with a little more room than the poster grid.
 */
export const MUSIC_CARD_GRID_CLASS =
  "grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5";
/**
 * Detail-page section headings (design-system §1.4, §1.7). They are skip-link
 * targets (`tabIndex={-1}`), so they carry the shared focus ring rather than a
 * bare `outline-hidden`: a keyboard user who follows a skip link must see
 * where focus landed. The rail variant is the larger heading used above the
 * cast, extras, and seasons rails.
 */
export const DETAIL_SECTION_HEADING_CLASS = `mb-3 rounded-sm text-lg font-semibold text-foreground sm:text-xl ${FOCUS_VISIBLE_RING_CLASS}`;
export const DETAIL_RAIL_HEADING_CLASS = `mb-4 rounded-sm text-xl font-semibold text-foreground sm:text-2xl ${FOCUS_VISIBLE_RING_CLASS}`;
/** Per-page section skip links (`DetailSkipLinks`), on the same ring recipe. */
export const SKIP_LINK_CLASS = `rounded-sm px-2 py-1 text-primary underline ${FOCUS_VISIBLE_RING_CLASS}`;

/**
 * A dialog whose body may outgrow the viewport (Technical Details, Edit
 * Movie): the content box is a capped flex column, the header stays put and
 * only the body scrolls, so the close button never rides the scrollbar track
 * or scrolls out of reach. Pair the two on DialogContent and its body.
 */
export const DIALOG_SCROLL_CONTENT_CLASS =
  "flex max-h-[calc(100svh-2rem)] flex-col gap-0 p-0";
export const DIALOG_SCROLL_HEADER_CLASS =
  "shrink-0 border-b border-border px-6 py-4 pr-12";
export const DIALOG_SCROLL_BODY_CLASS =
  "min-h-0 flex-1 overflow-y-auto px-6 py-4";

/**
 * Circular icon button in the audio player chrome (design-system §1.7, §2.3).
 * Call sites add the size (`size-10`, `size-14`, …) and hover surface
 * (`hover:bg-accent/50` in the expanded dialog, `hover:bg-accent` in the mini
 * bar and volume panel).
 */
export const PLAYER_ICON_BUTTON_CLASS = `${MOTION_PLAYER_CHROME_BUTTON_CLASS} flex items-center justify-center rounded-full text-muted-foreground hover:text-foreground ${FOCUS_VISIBLE_RING_CLASS}`;
/**
 * Primary play/pause transport button. Dimming while loading comes from
 * `aria-disabled` — never `disabled`, which breaks VoiceOver focus on media
 * transport controls (design-system §1.7). Call sites add size + shadow.
 */
export const PLAYER_PRIMARY_BUTTON_CLASS = `${MOTION_PLAYER_CHROME_BUTTON_CLASS} flex items-center justify-center rounded-full bg-primary text-primary-foreground hover:bg-primary/90 aria-disabled:opacity-50 ${FOCUS_VISIBLE_RING_CLASS}`;
/** Inert-but-focusable transport control (e.g. next on the last track). */
export const PLAYER_TRANSPORT_INERT_CLASS =
  "aria-disabled:cursor-not-allowed aria-disabled:opacity-30";

/**
 * Horizontal rails (design-system §3.2): the wrapper owns the bleed to the
 * shell's content padding at each breakpoint, and the scroller restores it as
 * padding, so `ScrollRail`'s edge fades and arrows sit at the viewport edge.
 * Shared by the cast, chapters and extras rails and the seasons tab strip.
 */
export const SCROLL_RAIL_BLEED_CLASS = "group/rail relative -mx-4 sm:-mx-6 lg:-mx-8";
export const SCROLL_RAIL_SCROLLER_CLASS =
  "flex scroll-px-4 scrollbar-thin scrollbar-thumb-primary/50 overflow-x-auto px-4 sm:scroll-px-6 sm:px-6 lg:scroll-px-8 lg:px-8";
/** One edge of a rail: the fade while that side overflows, and the arrow slot. */
export const SCROLL_RAIL_EDGE_CLASS =
  "pointer-events-none absolute top-0 z-10 flex w-12 items-center from-background to-transparent sm:w-14";
/**
 * A rail arrow shows on hover and on focus-within (hover/focus parity, §1.7);
 * the exhausted side stays rendered and focusable but inert. It is a Button,
 * whose own transition already fades opacity; a transition here would replace
 * it and stop the hover background and focus ring from animating.
 */
export const SCROLL_RAIL_ARROW_CLASS = `pointer-events-auto rounded-full opacity-0 shadow-md group-focus-within/rail:opacity-100 group-hover/rail:opacity-100 aria-disabled:cursor-not-allowed aria-disabled:group-focus-within/rail:opacity-30 aria-disabled:group-hover/rail:opacity-30`;

/**
 * Layout-only shell for the full-width library/settings tab bars (movies /
 * music / search / settings). The shared *look* (glacier primary-fill active
 * pill, bordered `bg-muted/50` container) lives in the base `ui/tabs.tsx`;
 * these just switch it to a responsive full-width grid. Pair the list class
 * with a per-page `grid-cols-*` via `cn(...)`.
 */
export const LIBRARY_TABS_LIST_CLASS =
  "grid! h-auto w-full max-w-full sm:w-fit sm:max-w-none";
export const LIBRARY_TAB_TRIGGER_CLASS = "min-h-10 min-w-0 p-2 sm:px-4";

/**
 * Clearance for the fixed audio mini player (AudioPlayer.tsx). Both values
 * encode the same player-bar height and must change together: the shell pads
 * its content so pages scroll clear of the bar, the desktop sidebar pads its
 * column so the footer's Logout sits above it, and in-page sticky bottom
 * elements offset above it.
 */
export const MINI_PLAYER_CLEARANCE_PADDING_CLASS = "pb-28 sm:pb-24";
export const MINI_PLAYER_CLEARANCE_BOTTOM_CLASS = "bottom-28 sm:bottom-24";

// Shared content fade transitions
export const CONTENT_FADE_TRANSITION_MS = MOTION_DURATION_STANDARD_MS;
export const CONTENT_FADE_ENTER_CLASS = MOTION_SECTION_ENTER_CLASS;
export const CONTENT_FADE_EXIT_CLASS =
  "animate-out duration-standard ease-in fade-out-0 fill-mode-both motion-reduce:animate-none motion-reduce:opacity-100";

// Watch-room playback and synchronization behavior. A playing member is
// moved only past the drift threshold, since every hard seek stutters; a
// paused one is put on the room's position, within the paused tolerance, so
// its next Play starts the room from where everyone is.
export const WATCH_ROOM_SYNC_DRIFT_THRESHOLD_SEC = 1.5;
/** A play() the browser refused outright, on any video surface. */
export const PLAYBACK_FAILED_MESSAGE =
  "Playback failed — the browser could not play this stream.";
export const WATCH_ROOM_PAUSED_SYNC_TOLERANCE_SEC = 0.05;
// The socket ping, well inside the server's idle timeout.
export const WATCH_ROOM_HEARTBEAT_INTERVAL_MS = 25_000;
// A connection that stays open this long resets the reconnect backoff; one
// that opens and drops at once keeps backing off instead of retrying every
// second.
export const WATCH_ROOM_STABLE_CONNECTION_MS = 10_000;
// A socket still not open this long after it was created is closed and
// tried again: a hung handshake never ends on its own.
export const WATCH_ROOM_CONNECT_TIMEOUT_MS = 10_000;
export const WATCH_ROOM_SYNC_ANNOUNCE_DEBOUNCE_MS = 1200;
// A run of seeks (scrubbing, held arrow keys) goes to the room as one, this
// long after the last; the player itself moves at once. IglooTV coalesces
// its held seeks the same way.
export const WATCH_ROOM_SEEK_COALESCE_MS = 400;
// The server sends each command back to everyone, its sender included. An
// echo is the same play or pause within this of the position sent, and one
// that has not come back in this long never will.
export const WATCH_ROOM_ECHO_POSITION_TOLERANCE_SEC = 0.5;
export const WATCH_ROOM_ECHO_TIMEOUT_MS = 5_000;

// How long LiveAnnouncer waits before speaking a message, so the region is in
// the DOM first. Tests advance past it to prove a message was never spoken.
export const LIVE_ANNOUNCE_DELAY_MS = 100;

export const SCAN_STATUS_KEY = "scan-status";
