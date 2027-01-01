import { MOTION_DURATIONS_MS } from "@/lib/theme-tokens";

export const APP_NAME = "Igloo";

export const APP_DESCRIPTION =
  "Igloo is your personal media center for movies, TV Shows, music, personal videos and so much more. Stream and organize your entire media library.";

// TanStack Query keys: use these constants everywhere, tests included.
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
  STREAM_CHANGED: "stream_changed",
  MEMBER_JOINED: "member_joined",
  MEMBER_LEFT: "member_left",
  MEMBERS_CHANGED: "members_changed",
  SETTINGS_CHANGED: "settings_changed",
  MOVIE_FILE_CHANGED: "movie_file_changed",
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
// Joins local titles, so a library change can change it.
export const PERSON_KEY = "person";
export const MOVIES_LIKED_KEY = "movies-liked";
export const MOVIE_LIKE_STATUS_KEY = "movie-like-status";
export const MOVIE_WATCH_PROGRESS_KEY = "movie-watch-progress";
export const MOVIE_PREROLL_KEY = "movie-preroll";
export const EPISODE_KEY = "episode";
export const EPISODE_TECHNICAL_DETAILS_KEY = "episode-technical-details";
export const EPISODE_TMDB_CANDIDATES_KEY = "episode-tmdb-candidates";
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

// The server counts Unicode code points: validate with Array.from(v).length,
// not .length, for fields that accept astral characters.
export const USER_NAME_MAX_LENGTH = 100;
export const USER_EMAIL_MAX_LENGTH = 255;
export const USER_PASSWORD_MIN_LENGTH = 9;
export const USER_PASSWORD_MAX_BYTES = 72;
export const USER_PIN_LENGTH = 4;
export const PLAYLIST_NAME_MAX_LENGTH = 255;
export const PLAYLIST_DESCRIPTION_MAX_LENGTH = 1000;

// The splash CSS transition and AppBoot removal share this window.
export const SPLASH_REMOVE_DELAY_MS = 260;

export const SEARCH_PER_PAGE = 24;
export const ALBUMS_PER_PAGE = 24;
export const MUSICIANS_PER_PAGE = 24;
export const MOVIES_PER_PAGE = 24;
export const SHOWS_PER_PAGE = 24;
export const TRACKS_INFINITE_PAGE_SIZE = 50;
export const PLAYLIST_TRACKS_PAGE_SIZE = 50;
export const LIKED_TRACKS_PER_PAGE = 50;
export const SHUFFLE_TRACKS_LIMIT = 50;
// Matches the server's cap.
export const SHUFFLE_EXCLUDE_LIMIT = 200;

export const LIBRARY_NOUNS = {
  movie: { singular: "movie", plural: "movies" },
  show: { singular: "show", plural: "shows" },
  album: { singular: "album", plural: "albums" },
  musician: { singular: "musician", plural: "musicians" },
  track: { singular: "track", plural: "tracks" },
} as const;

// What each route schema fills in and stripSearchParams removes again, so a
// URL spells out only what differs.
export const MOVIES_INDEX_DEFAULT_SEARCH = {
  tab: "all" as const,
  allPage: 1,
  sort: "asc" as const,
  genresPage: 1,
  playlistsPage: 1,
};

export const MOVIE_PLAYLIST_DEFAULT_SEARCH = { page: 1, sort: "asc" as const };

export const MOVIES_PLAYLISTS_TAB_SEARCH = { tab: "playlists" as const };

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

export const SEARCH_INDEX_DEFAULT_SEARCH = { q: "", tab: "all" as const, page: 1 };

// Responses carry paths only; the client builds same-origin proxy URLs.
export const TMDB_IMAGE_BASE = "/api/tmdb/images";
export const YOUTUBE_THUMBNAIL_BASE = "/api/youtube/thumbnails";
export const TMDB_BACKDROP_SIZE = "w1280";
export const TMDB_POSTER_SIZE = "w500";
export const TMDB_PROFILE_SIZE = "w185";
// The proxy allows only original, w1280, w500, w342, w185 and w92.
export const TMDB_STILL_SIZE = "w500";
export const TMDB_TILE_BACKDROP_SIZE = "w500";
export const TMDB_LOGO_SIZE = "w92";

// Must match the rendered TrackItem and LetterHeader heights: an undersized
// estimate makes the absolutely positioned rows overlap.
export const VIRTUAL_LIST_LETTER_HEIGHT = 57;
export const VIRTUAL_LIST_TRACK_HEIGHT = 68;

export const TRACK_LIST_CONTAINER_CLASS =
  "overflow-hidden rounded-xl border border-border bg-card/50";

export const DETAIL_TRACK_LIST_CONTAINER_CLASS =
  "overflow-hidden rounded-xl border border-primary/10 bg-muted/30";

export const STREAM_MODES = [
  { id: "direct", label: "Original file — plays as-is", type: "direct", maxHeight: 0 },
  { id: "remux", label: "Original video, adjusted audio", type: "remux", maxHeight: 0 },
  { id: "2160p_16mbps", label: "4K — highest quality", type: "transcode", maxHeight: 2160 },
  { id: "1080p_8mbps", label: "1080p — best quality", type: "transcode", maxHeight: 1080 },
  { id: "1080p_6mbps", label: "1080p — high quality", type: "transcode", maxHeight: 1080 },
  { id: "1080p_4mbps", label: "1080p — balanced", type: "transcode", maxHeight: 1080 },
  { id: "720p_3mbps", label: "720p — lower bandwidth", type: "transcode", maxHeight: 720 },
] as const;

function streamModeIds<T extends readonly { id: string }[]>(modes: T) {
  return modes.map((mode) => mode.id) as {
    readonly [K in keyof T]: T[K] extends { readonly id: infer Id } ? Id : never;
  };
}

export const STREAM_MODE_IDS = streamModeIds(STREAM_MODES);

/**
 * Every request that changes something needs it: the server refuses the rest
 * over plain http (fromAnotherOrigin in server/cmd/api/middleware.go).
 */
export const WEB_CLIENT_HEADERS = { "X-Igloo-Web-Client": "1" } as const;

export const HLS_PLAYBACK_SESSION_QUERY_PARAM = "playback_session";
export const HLS_VIDEO_CODECS_QUERY_PARAM = "video_codecs";
export const HLS_KEEPALIVE_QUERY_PARAM = "keepalive";
export const MOVIE_SEEK_STEP_SEC = 10;
export const AUDIO_SEEK_STEP_SECONDS = 10;
export const MOVIE_VOLUME_STEP = 0.1;
export const AUDIO_VOLUME_STEP = 0.1;
export const MOVIE_CONTROLS_IDLE_MS = 3000;
export const WATCH_PROGRESS_SAVE_INTERVAL_MS = 15_000;
/**
 * Saves run one after another: giving up before the next interval save keeps
 * a request that never answers from holding back the rest.
 */
export const WATCH_PROGRESS_SAVE_TIMEOUT_MS = 10_000;
export const PLAYBACK_EXIT_SYNC_TIMEOUT_MS = 2_000;
/**
 * Above the slowest provider chain: one TMDB call makes up to three 10 s tries,
 * a movie search can make two, and Spotify adds a token fetch and waits.
 */
export const API_REQUEST_TIMEOUT_MS = 90_000;
/** Up to 20 MB, possibly over a slow uplink. */
export const AVATAR_UPLOAD_TIMEOUT_MS = 120_000;
export const UP_NEXT_COUNTDOWN_SEC = 10;

// The pre-roll queue request is bounded so a slow server never delays the
// movie; the movie stream mounts only in the last trailer's final seconds.
export const PREROLL_FETCH_TIMEOUT_MS = 8_000;
export const PREROLL_MOVIE_WARMUP_SEC = 20;
export const TRAILER_COUNT_OPTIONS = [1, 2, 3, 4, 5] as const;
export const TRAILER_SOURCE_OPTIONS = [
  { value: "library", label: "My library" },
  { value: "theaters", label: "In theaters" },
  { value: "both", label: "Both" },
] as const satisfies ReadonlyArray<{ value: string; label: string }>;
/** The server's continue-watching query uses the same floor. */
export const WATCH_PROGRESS_MIN_SECONDS = 30;
/**
 * A play URL keeps the last seek, not the last position; progress is saved
 * every 15 s, so a smaller lead is just the save cadence.
 */
export const RESUME_AHEAD_THRESHOLD_SEC = 30;
/** Where the server marks an item watched. */
export const WATCH_PROGRESS_COMPLETION_THRESHOLD = 0.95;
export const HLS_FORWARD_REBASE_THRESHOLD_SEC = 120;
export const HLS_SEEK_SETTLE_MS = 250;
export const MOVIE_BUFFERING_SPINNER_DELAY_MS = 300;
export const MEDIA_ERR_DECODE = 3;
export const MEDIA_ERR_SRC_NOT_SUPPORTED = 4;

/**
 * Container failures such as MKV in Chromium stall at 0 without a MediaError;
 * then playback falls back to remux. Generous for a slow first byte.
 */
export const DIRECT_PLAY_STALL_TIMEOUT_MS = 10_000;

export const HLS_SESSION_LOST_MAX_ATTEMPTS = 3;
/** So a 404 that comes back at once cannot loop tightly. */
export const HLS_SESSION_LOST_MIN_INTERVAL_MS = 2000;
/**
 * Must exceed one failed rebase cycle, or a failure that repeats at the same
 * point gets a fresh budget every cycle.
 */
export const HLS_SESSION_LOST_INCIDENT_WINDOW_MS = 60_000;

export const HLS_CAPACITY_RETRY_MAX_ATTEMPTS = 6;
export const HLS_CAPACITY_RETRY_FALLBACK_SEC = 5;

/**
 * The profile the server ran: a remux that fails its safety gate is
 * transcoded but still served under /hls/remux/.
 */
export const HLS_EFFECTIVE_PROFILE_HEADER = "X-Igloo-Effective-Profile";
export const HLS_ACTUAL_START_HEADER = "X-Igloo-Actual-Start";
/**
 * Set only when FFmpeg exited cleanly without writing the file: end of media.
 * An unmarked segment 404 is a lost session.
 */
export const HLS_SEGMENT_STATUS_HEADER = "X-Igloo-Segment";
export const HLS_SEGMENT_STATUS_PAST_END = "past-end";

/** Refreshes the server session's 5 min idle TTL. */
export const HLS_SESSION_KEEPALIVE_INTERVAL_MS = 120_000;
export const HLS_JS_LOAD_TIMEOUT_MS = 120_000;
/**
 * Must stay above the server's 120 s segment long-poll (hlsSegmentWait in
 * server/cmd/api/hls_handler.go), which sends no bytes while it waits.
 */
export const HLS_JS_FRAG_LOAD_TIMEOUT_MS = 150_000;
export const HLS_SEGMENT_NOT_READY_MAX_RETRIES = 3;

/** Long enough in total for a restarting server (status 0) to come back. */
export const HLS_NETWORK_RECOVERY_DELAYS_MS = [2_000, 4_000, 8_000] as const;
/** So short rewinds work without rebasing. */
export const HLS_RESUME_REWIND_BUFFER_SEC = 10;
export const HLS_JS_BACK_BUFFER_LENGTH_SEC = 120;

export const PLAYBACK_SETTINGS_SUMMARY_LOADING = "Loading playback options…";
export const SUBTITLE_OFF_VALUE = "off";
export const DOWNLOAD_SPEED_MAX_MBPS = 10_000;
export const LANGUAGE_CODE_PATTERN = /^[a-z]{2,3}$/;
export const AUDIO_TRACK_SELECT_DEFAULT_VALUE = "0";
export const AUDIO_TRACK_DEFAULT_LABEL = "Default";
export const SUBTITLES_NONE_LABEL = "None";
export const AUDIO_TRACK_MODE_NOTE_ID = "audio-track-mode-note";
export const AUDIO_TRACK_MODE_NOTE =
  "Direct play always uses the first audio track, so playback switched to “Original video, adjusted audio.” The picture is untouched.";
/** The one focus ring (§1.7); pinned by constants-contracts.test.ts. */
export const FOCUS_VISIBLE_RING_CLASS =
  "focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50 focus-visible:outline-hidden";

/**
 * For a control drawn by a fill or by its icon alone: forced-colors mode takes
 * the fill away, and a border is what still gives it an edge (§1.7).
 */
export const FORCED_COLORS_EDGE_CLASS = "forced-colors:border";

/** The ring of a label whose `peer` input is out of sight (radio cards, file picker). */
export const PEER_FOCUS_VISIBLE_RING_CLASS =
  "peer-focus-visible:border-ring peer-focus-visible:ring-[3px] peer-focus-visible:ring-ring/50 peer-focus-visible:outline-hidden";

/** A busy control stays focusable (§3.7), so this shows it is busy. */
export const BUSY_CONTROL_CLASS = "cursor-progress opacity-70";

/** So a dialog does not close on a click in a portaled select. */
export const SELECT_CONTENT_SLOT_SELECTOR = "[data-slot='select-content']";

/**
 * Spotify brand accent (the recognizable Spotify green). This is a deliberate
 * *brand* color, not a semantic design token — it identifies Spotify-sourced data
 * (the Spotify glyph) and intentionally sits outside the OKLCH token system.
 * The light-theme shades are darkened so the green stays readable on light surfaces.
 */
// eslint-disable-next-line no-restricted-syntax -- deliberate Spotify brand green (see docstring above)
export const SPOTIFY_BRAND_ICON_CLASS = "text-green-600 dark:text-green-500";

// Matches server/cmd/internal/helpers/subtitles.go: the WebVTT route answers
// 415 for these.
export const BITMAP_SUBTITLE_CODECS = [
  "hdmv_pgs_subtitle",
  "dvd_subtitle",
  "dvb_subtitle",
  "xsub",
] as const;

// Matches server/cmd/internal/helpers/subtitles.go: Igloo's FFmpeg has no
// decoder for these, so both subtitle routes answer 415.
export const UNDECODABLE_SUBTITLE_CODECS = [
  "hdmv_text_subtitle",
  "dvb_teletext",
  "arib_caption",
] as const;

/** ffprobe emits 639-2 codes; the language picker uses 639-1. */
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

// The durations live in theme-tokens.ts, which also makes the duration-*
// utilities.
export const MOTION_DURATION_STANDARD_MS = MOTION_DURATIONS_MS.standard;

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
/** A status over the picture: centred, and no target for the pointer. */
export const MEDIA_STATUS_OVERLAY_CLASS = `${MOTION_MEDIA_OVERLAY_ENTER_CLASS} pointer-events-none absolute inset-0 z-10 flex items-center justify-center`;
export const MOTION_PLAYER_CHROME_ENTER_CLASS =
  "animate-in duration-standard ease-out fill-mode-both fade-in slide-in-from-bottom motion-reduce:translate-y-0 motion-reduce:animate-none motion-reduce:opacity-100";
export const MOTION_PLAYER_CHROME_BUTTON_CLASS = MOTION_MICRO_CONTROL_CLASS;
/** Shared with VideoPlaybackPage's poster placeholder (§3.5). */
export const PLAYER_FRAME_SHELL_CLASS =
  "relative flex min-h-0 w-full flex-1 items-center justify-center p-4";
export const PLAYER_FRAME_CLASS = "aspect-video w-full max-w-6xl";
export const MOTION_PAGE_ENTER_CLASS =
  "animate-in duration-page ease-out fill-mode-both fade-in slide-in-from-bottom-2 motion-reduce:translate-y-0 motion-reduce:animate-none motion-reduce:opacity-100";
export const MOTION_SECTION_ENTER_CLASS =
  "animate-in duration-standard ease-out fade-in-0 fill-mode-both motion-reduce:animate-none motion-reduce:opacity-100";
export const MOTION_SECTION_ENTER_DELAYED_CLASS =
  "animate-in delay-75 duration-standard ease-out fade-in-0 fill-mode-both motion-reduce:animate-none motion-reduce:opacity-100 motion-reduce:delay-0";
export const MOTION_LOADING_STATE_CLASS = "animate-pulse motion-reduce:animate-none";
export const MOTION_SPINNER_STATE_CLASS = "animate-spin motion-reduce:animate-none";
export const DETAIL_PAGE_CONTENT_ENTER_CLASS = MOTION_PAGE_ENTER_CLASS;
/** Over-media exception (§1.2): literal black scrims over the backdrop. */
export const DETAIL_HERO_SCRIM_SIDE_CLASS =
  "absolute inset-0 hidden bg-linear-to-r from-black/70 via-black/35 to-transparent lg:block";
// Below `lg` the text stacks over the whole picture, so the scrim covers it.
export const DETAIL_HERO_SCRIM_BOTTOM_CLASS =
  "absolute inset-x-0 bottom-0 h-full bg-linear-to-t from-black/95 via-black/70 via-45% to-black/30 lg:h-3/5 lg:from-black/90 lg:via-black/50 lg:via-50% lg:to-transparent";
export const DETAIL_HERO_SCRIM_FADE_CLASS =
  "absolute inset-x-0 bottom-0 h-24 bg-linear-to-t from-background to-transparent";
/** Shared with DetailSkeleton, so the skeleton matches exactly (§3.4). */
export const DETAIL_HERO_SHELL_CLASS =
  "relative -mx-4 -mt-6 flex min-h-104 flex-col justify-end overflow-hidden sm:-mx-6 sm:min-h-120 lg:-mx-8 lg:min-h-[min(60svh,44rem)]";
export const DETAIL_HERO_CONTENT_CLASS =
  "relative z-10 w-full px-4 pt-40 pb-6 text-center sm:px-6 sm:pb-8 lg:max-w-4xl lg:px-8 lg:pb-12 lg:text-left";
/** Shared with MusicDetailSkeleton, so the skeleton matches exactly. */
export const MUSIC_DETAIL_SHELL_CLASS = "relative z-10 -mt-20 sm:-mt-24 md:-mt-28 lg:-mt-32";
export const MUSIC_DETAIL_HERO_ROW_CLASS =
  "mb-10 flex min-w-0 flex-col gap-6 sm:gap-8 lg:flex-row lg:items-start lg:gap-10";
export const MUSIC_DETAIL_ACTIONS_CLASS =
  "mt-6 flex flex-col gap-3 sm:flex-row sm:flex-wrap sm:justify-center lg:justify-start";
/** Keeps the last text line clear of the h-24 fade, near-white in light. */
export const DETAIL_HERO_CONTENT_NO_ACTIONS_CLASS = "pb-24 sm:pb-24 lg:pb-24";
/**
 * Navy in both themes (§1.2): `bg-muted` is near-white in light and smears
 * the white titles and black scrims on it.
 */
export const MEDIA_FALLBACK_SURFACE_CLASS = "bg-media-fallback text-media-fallback-foreground";
export const CARD_INTERACTIVE_SURFACE_CLASS =
  "transition-[border-color,box-shadow,transform] duration-standard ease-out motion-reduce:transition-colors motion-reduce:hover:translate-y-0";
export const CARD_SURFACE_CLASS = `${CARD_INTERACTIVE_SURFACE_CLASS} group relative overflow-hidden rounded-xl border border-border bg-card hover:-translate-y-1 hover:border-primary/50 hover:shadow-xl hover:shadow-primary/20`;
export const CARD_MEDIA_HOVER_CLASS =
  "transition-transform duration-standard ease-out group-hover:scale-105 motion-reduce:transition-none motion-reduce:group-hover:scale-100";
export const CARD_OVERLAY_REVEAL_CLASS =
  "transition-opacity duration-standard ease-out motion-reduce:transition-none";
export const CARD_ACTION_REVEAL_CLASS =
  "transition-[background-color,opacity,transform] duration-standard ease-out motion-reduce:scale-100 motion-reduce:transition-colors";
/**
 * For a play control that only shows on hover: on a touch screen it leaves the
 * artwork to the card's link, and shows when the keyboard reaches it. Not
 * `pointer-events-none`: a VoiceOver bug, fixed in Safari 27.3, then presses
 * the link.
 */
export const CARD_PLAY_TOUCH_CLASS = "pointer-coarse:not-focus-visible:sr-only";
export const CARD_FOCUS_WITHIN_RING_CLASS =
  "focus-within:ring-2 focus-within:ring-ring focus-within:ring-offset-2 focus-within:ring-offset-background focus-within:outline-hidden";
/** Albums are square, so a little wider to stand as tall as the posters. */
export const HOME_RAIL_POSTER_ITEM_CLASS = "w-32 sm:w-36 lg:w-40";
export const HOME_RAIL_ALBUM_ITEM_CLASS = "w-36 sm:w-40 lg:w-44";
export const LIBRARY_POSTER_GRID_CLASS =
  "grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-6";
export const MUSIC_CARD_GRID_CLASS =
  "grid grid-cols-2 gap-4 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5";
/** By the width of the page, which is the `@container`. */
export const MUSICIAN_CARD_GRID_CLASS =
  "grid grid-cols-2 gap-4 @md:grid-cols-3 @2xl:grid-cols-4 @4xl:grid-cols-5";
/** Skip-link targets (`tabIndex={-1}`), so they carry the focus ring. */
export const DETAIL_SECTION_HEADING_CLASS = `mb-3 rounded-sm text-lg font-semibold text-foreground sm:text-xl ${FOCUS_VISIBLE_RING_CLASS}`;
export const DETAIL_RAIL_HEADING_CLASS = `mb-4 rounded-sm text-xl font-semibold text-foreground sm:text-2xl ${FOCUS_VISIBLE_RING_CLASS}`;
export const SKIP_LINK_CLASS = `rounded-sm px-2 py-1 text-primary underline ${FOCUS_VISIBLE_RING_CLASS}`;

/** Pair with the body class: only the body scrolls, the close button stays. */
export const DIALOG_SCROLL_CONTENT_CLASS = "flex max-h-[calc(100svh-2rem)] flex-col gap-0 p-0";
export const DIALOG_SCROLL_HEADER_CLASS = "shrink-0 border-b border-border px-6 py-4 pr-12";
export const DIALOG_SCROLL_BODY_CLASS = "min-h-0 flex-1 overflow-y-auto px-6 py-4";

export const PLAYER_ICON_BUTTON_CLASS = `${MOTION_PLAYER_CHROME_BUTTON_CLASS} flex items-center justify-center rounded-full text-muted-foreground hover:text-foreground ${FORCED_COLORS_EDGE_CLASS} ${FOCUS_VISIBLE_RING_CLASS}`;
/**
 * Dims through `aria-disabled`, never `disabled`, which breaks VoiceOver
 * focus on transport controls.
 */
export const PLAYER_PRIMARY_BUTTON_CLASS = `${MOTION_PLAYER_CHROME_BUTTON_CLASS} flex items-center justify-center rounded-full bg-primary text-primary-foreground hover:bg-primary/90 aria-disabled:opacity-50 ${FORCED_COLORS_EDGE_CLASS} ${FOCUS_VISIBLE_RING_CLASS}`;
export const PLAYER_TRANSPORT_INERT_CLASS =
  "aria-disabled:cursor-not-allowed aria-disabled:opacity-30";

/** The wrapper bleeds to the viewport edge; the scroller restores padding. */
export const SCROLL_RAIL_BLEED_CLASS = "group/rail relative -mx-4 sm:-mx-6 lg:-mx-8";
export const SCROLL_RAIL_SCROLLER_CLASS =
  "flex scroll-px-4 scrollbar-thin scrollbar-thumb-primary/50 overflow-x-auto px-4 sm:scroll-px-6 sm:px-6 lg:scroll-px-8 lg:px-8";
export const SCROLL_RAIL_EDGE_CLASS =
  "pointer-events-none absolute top-0 z-10 flex w-12 items-center from-background to-transparent sm:w-14";
/**
 * A Button already transitions opacity; a transition here would replace it
 * and stop the hover background and focus ring from animating.
 */
export const SCROLL_RAIL_ARROW_CLASS = `pointer-events-auto rounded-full opacity-0 shadow-md group-focus-within/rail:opacity-100 group-hover/rail:opacity-100 aria-disabled:cursor-not-allowed aria-disabled:group-focus-within/rail:opacity-30 aria-disabled:group-hover/rail:opacity-30`;

/** Layout only: the look lives in `ui/tabs.tsx`. Pair with `grid-cols-*`. */
export const LIBRARY_TABS_LIST_CLASS = "grid! h-auto w-full max-w-full sm:w-fit sm:max-w-none";
export const LIBRARY_TAB_TRIGGER_CLASS = "min-h-10 min-w-0 p-2 sm:px-4";

/** The shell's page padding, for a page of an immersive route to add back. */
export const SHELL_CONTENT_PADDING_CLASS = "px-4 py-6 sm:px-6 lg:px-8";

/** Both values encode the mini player's height and must change together. */
export const MINI_PLAYER_CLEARANCE_PADDING_CLASS = "pb-28 md:pb-24";
export const MINI_PLAYER_CLEARANCE_BOTTOM_CLASS = "bottom-28 md:bottom-24";

export const CONTENT_FADE_TRANSITION_MS = MOTION_DURATION_STANDARD_MS;
export const CONTENT_FADE_ENTER_CLASS = MOTION_SECTION_ENTER_CLASS;
export const CONTENT_FADE_EXIT_CLASS =
  "animate-out duration-standard ease-in fade-out-0 fill-mode-both motion-reduce:animate-none motion-reduce:opacity-100";

// A playing member is moved only past the drift threshold, since every hard
// seek stutters; a paused one is put on the room's position.
export const WATCH_ROOM_SYNC_DRIFT_THRESHOLD_SEC = 1.5;
export const PLAYBACK_FAILED_MESSAGE = "Playback failed — the browser could not play this stream.";
export const PLAYBACK_BLOCKED_MESSAGE = "Press Play to start. Your browser blocked playback.";
export const WATCH_ROOM_PAUSED_SYNC_TOLERANCE_SEC = 0.05;
// The server stops a room at the film's stored length, which can be a little
// off the player's: this close to the end, the film is over.
export const WATCH_ROOM_END_TOLERANCE_SEC = 0.1;
// Well inside the server's idle timeout. A ping with no answer by the next one
// closes the socket.
export const WATCH_ROOM_HEARTBEAT_INTERVAL_MS = 25_000;
// Resets the reconnect backoff, so a socket that drops at once keeps backing
// off.
export const WATCH_ROOM_STABLE_CONNECTION_MS = 10_000;
// A hung handshake never ends on its own.
export const WATCH_ROOM_CONNECT_TIMEOUT_MS = 10_000;
export const WATCH_ROOM_SYNC_ANNOUNCE_DEBOUNCE_MS = 1200;
// A run of seeks goes to the room as one, this long after the last. IglooTV
// coalesces the same way.
export const WATCH_ROOM_SEEK_COALESCE_MS = 400;
// A press the room had not answered when the link broke is sent again after a
// reconnect, unless it is older than this: the others have long moved on.
export const WATCH_ROOM_PRESS_RESEND_MS = 30_000;
// A wait for the room's stream is said only once it has lasted this long, so
// one that is over at once does not flash its notice.
export const WATCH_ROOM_CATCH_UP_NOTICE_DELAY_MS = 1000;

// So the live region is in the DOM first. Tests advance past it to prove a
// message was never spoken.
export const LIVE_ANNOUNCE_DELAY_MS = 100;

export const SCAN_STATUS_KEY = "scan-status";
