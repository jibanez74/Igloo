import type { PersonData } from "@/types/people";
import type { ScanStatuses } from "@/types/settings";
import { mediaApiBasePath, movieMediaRef } from "@/lib/media-ref";
import { sessionEndedSince, sessionStamp, type SessionStamp } from "@/lib/session";
import {
  API_REQUEST_TIMEOUT_MS,
  AVATAR_UPLOAD_TIMEOUT_MS,
  PREROLL_FETCH_TIMEOUT_MS,
} from "@/lib/constants";
import type {
  AddMoviesToPlaylistRequest,
  AlbumDetailsResponseType,
  AlbumsListResponseType,
  AdminUserType,
  ApiFailureType,
  ApiResponseType,
  ApiSuccessType,
  AuthUser,
  CreateMoviePlaylistRequest,
  CreateNotificationRequest,
  CreateNotificationResponseType,
  DevicesListResponseType,
  QuickConnectLookupType,
  NotificationsListResponseType,
  UnreadNotificationCountResponseType,
  CreatePlaylistRequest,
  CreateWatchRoomRequestType,
  CreateWatchRoomResponseType,
  JoinWatchRoomResponseType,
  LeaveWatchRoomResponseType,
  UpdateWatchRoomMembersRequestType,
  ContinueWatchingDataType,
  LatestMovieType,
  LatestShowsDataType,
  ShowsLibraryDataType,
  ShowsStatsDataType,
  ShowGenresDataType,
  ShowDetailsDataType,
  ShowSeasonEpisodesDataType,
  LibraryMovieDetailsResponse,
  GeneralSettingsResponseType,
  PlaybackSettingsResponseType,
  MovieDetailsType,
  MoviePlaylistDetailResponseType,
  MoviePlaylistRowType,
  MoviePlaylistsListResponseType,
  MovieTechnicalDetailsResponse,
  PlaybackMediaRef,
  ShowEpisodePlaybackDataType,
  ShowEpisodeTechnicalDetailsDataType,
  WatchProgressType,
  MovieGenresDataType,
  MoviesLibraryPaginatedDataType,
  MoviesStatsDataType,
  TmdbSearchResultType,
  MusicianDetailsResponseType,
  MusicStatsType,
  MusiciansListResponseType,
  PlaylistDetailResponseType,
  PlaylistsListResponseType,
  PlaylistMutationResponseType,
  PlaylistTracksResponseType,
  LikedTracksResponseType,
  ShuffleTracksResponseType,
  SettingsType,
  LatestAlbumsResponseType,
  LikedTrackIdsResponseType,
  RecordedPlayResponseType,
  TrackLikeToggleResponseType,
  BulkAddResponseType,
  TheaterMovieType,
  TmdbStatusType,
  TmdbSearchMoviesRequest,
  TracksListResponseType,
  UpdateMovieMetadataRequest,
  UpdateGeneralSettingsRequest,
  UpdateGeneralSettingsResponseType,
  UpdateLibrarySettingsRequest,
  UpdateLibrarySettingsResponseType,
  UpdatePlaybackSettingsRequest,
  UpdatePlaylistRequest,
  UpdateMoviePlaylistRequest,
  WatchRoomInviteUsersResponseType,
  WatchRoomResponseType,
  WatchRoomType,
  PagedSearchTab,
  SearchAllResponseType,
  SearchCategoryData,
  AlbumSearchRequest,
  AlbumSearchResponseType,
  AlbumSearchStatusType,
  MusicMatchRequest,
  MusicianMatchResponseType,
  MusicianMatchSearchRequest,
  SpotifyTrackSearchRequest,
  SpotifyTrackSearchResponseType,
  SpotifyStatusType,
  TrailerPreferencesData,
  UpdateTrailerPreferencesRequest,
  MoviePrerollData,
  SortOrder,
} from "@/types";

// ============================================================================
// Request handling (shared)
// ============================================================================

const ERROR_NOTFOUND: ApiFailureType = {
  error: true,
  message: "404 - The resource you requested was not found.",
  status: 404,
};

const NETWORK_ERROR: ApiFailureType = {
  error: true,
  message: "500 - A network error occurred while processing your request.",
  status: 500,
};

// Synthesized when a request outlives its deadline: no answer, or a body that
// stopped arriving. A 5xx, so the infinite lists retry it like any other
// transient failure.
const REQUEST_TIMEOUT: ApiFailureType = {
  error: true,
  message: "504 - The server took too long to respond.",
  status: 504,
};

type HttpMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

type ApiRequestOptions = {
  method?: HttpMethod;
  /** Sent as JSON, or as multipart form data when it is a FormData. */
  body?: unknown;
  /**
   * Aborting resolves the usual network-failure envelope; it never throws.
   * Each query factory passes its query's signal through the GET helpers, so
   * a request nobody observes any more is aborted, and React Query, which has
   * already settled that query, discards the envelope.
   */
  signal?: AbortSignal;
  /**
   * How long the whole request, body included, may take before it resolves
   * the REQUEST_TIMEOUT envelope. Every request is bounded, so a server or
   * proxy that never answers cannot leave a save pending for good.
   */
  timeoutMs?: number;
  /**
   * The caller answers a 401 itself: the credentials the request carried
   * were wrong (login, the current password or PIN), or, for logout, the
   * session had already ended. Any other 401 means the server ended the
   * session, which onSessionExpired reports.
   */
  handlesUnauthorized?: boolean;
  /** The failure message when the response is not an API envelope. */
  failedMessage?: string;
};

const sessionExpiredListeners = new Set<() => void>();

/**
 * Calls `listener` whenever the server answers a request with a 401 the
 * caller does not handle itself: the session has expired, was revoked, or
 * its user is gone. Returns the unsubscribe function.
 */
export function onSessionExpired(listener: () => void) {
  sessionExpiredListeners.add(listener);
  return () => {
    sessionExpiredListeners.delete(listener);
  };
}

// `session` is the session the request was sent in. A 401 that answers a
// request from a session that has since ended (or is ending) speaks for that
// one: the next reader signed in meanwhile, and must not be signed out by it.
function notifySessionExpired(session: SessionStamp) {
  if (sessionEndedSince(session)) return;
  for (const listener of sessionExpiredListeners) {
    listener();
  }
}

function warnUnlessAborted(endpoint: string, err: unknown) {
  if (!(err instanceof DOMException && err.name === "AbortError")) {
    console.warn(`apiRequest failed: ${endpoint}`, err);
  }
}

function withQuery(path: string, params: Record<string, string | number | boolean>) {
  const query = new URLSearchParams();

  for (const [key, value] of Object.entries(params)) {
    query.set(key, String(value));
  }

  return `${path}?${query}`;
}

/**
 * One page of a paged list: `page`/`per_page`, plus `sort` where the list
 * takes one and any other `params` it filters by.
 */
function getPage<T extends Record<string, unknown>>(
  path: string,
  page: number,
  perPage: number,
  {
    sort,
    params = {},
    signal,
  }: {
    sort?: SortOrder;
    params?: Record<string, string>;
    signal?: AbortSignal;
  } = {},
) {
  return apiRequest<T>(
    withQuery(path, {
      ...params,
      page,
      per_page: perPage,
      ...(sort === undefined ? {} : { sort }),
    }),
    { signal },
  );
}

/** One slice of a list paged by `limit`/`offset` (the infinite track lists). */
function getOffsetPage<T extends Record<string, unknown>>(
  path: string,
  limit: number,
  offset: number,
  signal?: AbortSignal,
) {
  return apiRequest<T>(withQuery(path, { limit, offset }), { signal });
}

/**
 * Generic API request handler that consolidates error handling and fetch configuration.
 * All API functions should use this to avoid repetition.
 */
async function apiRequest<T extends Record<string, unknown>>(
  endpoint: string,
  options: ApiRequestOptions = {},
): Promise<ApiResponseType<T>> {
  const {
    method = "GET",
    body,
    signal,
    timeoutMs = API_REQUEST_TIMEOUT_MS,
    handlesUnauthorized = false,
    failedMessage = "The request could not be completed.",
  } = options;
  // The browser writes a FormData's multipart Content-Type, boundary
  // included, itself.
  const formData = body instanceof FormData;

  // One controller carries both the caller's abort and the deadline, joined
  // by hand: AbortSignal.any would raise the browser floor.
  const controller = new AbortController();
  const abortFromCaller = () => controller.abort(signal?.reason);
  if (signal?.aborted) abortFromCaller();
  else signal?.addEventListener("abort", abortFromCaller, { once: true });
  // A flag, not the abort reason: a caller's own AbortSignal.timeout aborts
  // with a TimeoutError too, and that is the caller giving up.
  let timedOut = false;
  const deadline = setTimeout(() => {
    timedOut = true;
    controller.abort(new DOMException("Request deadline passed.", "TimeoutError"));
  }, timeoutMs);

  try {
    const session = sessionStamp();
    let res: Response;
    try {
      res = await fetch(endpoint, {
        method,
        credentials: "include",
        headers: body && !formData ? { "Content-Type": "application/json" } : undefined,
        body: formData ? body : body ? JSON.stringify(body) : undefined,
        signal: controller.signal,
      });
    } catch (err) {
      if (timedOut) {
        console.warn(`apiRequest timed out: ${endpoint}`);
        return REQUEST_TIMEOUT;
      }
      // The caller gave up: nothing to report.
      if (!signal?.aborted) warnUnlessAborted(endpoint, err);
      return NETWORK_ERROR;
    }

    // Before the body is read, so a 401 a proxy answered without JSON still
    // counts, and outside the inner try, so a listener's own failure is not
    // reported as a network error.
    if (res.status === 401 && !handlesUnauthorized) {
      notifySessionExpired(session);
    }

    if (res.status === 404) {
      return ERROR_NOTFOUND;
    }

    const envelope = await readEnvelope<T>(
      res,
      endpoint,
      failedMessage,
      controller.signal,
    );
    if (envelope.error && timedOut) {
      console.warn(`apiRequest timed out: ${endpoint}`);
      return REQUEST_TIMEOUT;
    }
    return envelope;
  } finally {
    clearTimeout(deadline);
    signal?.removeEventListener("abort", abortFromCaller);
  }
}

/**
 * A 429's Retry-After in whole seconds, as `{ retryAfterSec }`, or nothing.
 * Only the delta-seconds form counts: the server sends no HTTP date, and a
 * value that is neither leaves the wait unknown rather than guessed.
 */
function retryAfter(res: Response): { retryAfterSec?: number } {
  if (res.status !== 429) return {};
  const value = res.headers.get("Retry-After")?.trim() ?? "";
  if (!/^\d+$/.test(value)) return {};
  const seconds = Number(value);
  return seconds > 0 ? { retryAfterSec: seconds } : {};
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

/**
 * Reads a response body as the shared JSON envelope, trusting neither the
 * status nor the body alone:
 * - success needs a 2xx status and `error: false` (`data` is optional: many
 *   routes answer with a message only);
 * - `error: true` with a string message is the server's failure, kept as is;
 * - anything else (a proxy's HTML page, a JSON body without the envelope, a
 *   non-2xx claiming success) becomes a failure carrying the real status, or
 *   NETWORK_ERROR for a 2xx whose body is unreadable or not an envelope.
 * Every failure is stamped with the HTTP status, so a surface can word it by
 * what happened (401 on login, 403 on a room) and fall back on the message.
 */
async function readEnvelope<T extends Record<string, unknown>>(
  res: Response,
  endpoint: string,
  failedMessage: string,
  // Aborted: apiRequest's deadline or caller ended the read, and apiRequest
  // reports that itself.
  signal: AbortSignal,
): Promise<ApiResponseType<T>> {
  let body: unknown;
  try {
    body = await res.json();
  } catch (err) {
    if (!signal.aborted) warnUnlessAborted(endpoint, err);
  }

  // A rate limit says how long it lasts; whoever words the failure says it.
  const stamp = { status: res.status, ...retryAfter(res) };
  const failed: ApiFailureType = {
    error: true,
    message: `${res.status} - ${failedMessage}`,
    ...stamp,
  };

  if (!isRecord(body)) {
    return res.ok ? NETWORK_ERROR : failed;
  }
  if (body.error === true) {
    return typeof body.message === "string"
      ? { error: true, message: body.message, ...stamp }
      : failed;
  }
  if (!res.ok) {
    return failed;
  }
  if (body.error !== false) {
    return NETWORK_ERROR;
  }
  return body as ApiSuccessType<T>;
}

// ============================================================================
// Auth
// ============================================================================

export const login = (email: string, password: string) =>
  apiRequest("/api/auth/login", {
    method: "POST",
    body: { email, password },
    handlesUnauthorized: true,
  });

export const logout = () =>
  apiRequest("/api/auth/logout", {
    method: "DELETE",
    handlesUnauthorized: true,
  });

export const getAuthUser = (signal?: AbortSignal) =>
  apiRequest<{ user: AuthUser }>("/api/auth/user", { signal });

// ============================================================================
// Devices (Quick Connect)
// ============================================================================

export const lookupQuickConnect = (code: string) =>
  apiRequest<QuickConnectLookupType>("/api/quick-connect/lookup", {
    method: "POST",
    body: { code },
  });

export const approveQuickConnect = (code: string) =>
  apiRequest("/api/quick-connect/approve", {
    method: "POST",
    body: { code },
  });

export const getDevices = (signal?: AbortSignal) =>
  apiRequest<DevicesListResponseType>("/api/devices", { signal });

export const renameDevice = (id: number, name: string) =>
  apiRequest(`/api/devices/${id}`, {
    method: "PATCH",
    body: { name },
  });

export const revokeDevice = (id: number) =>
  apiRequest(`/api/devices/${id}`, {
    method: "DELETE",
  });

// ============================================================================
// User settings
// ============================================================================

export const updateUserName = (name: string) =>
  apiRequest<{ user: AuthUser }>("/api/user/name", {
    method: "PUT",
    body: { name },
  });

export const updateUserEmail = (email: string) =>
  apiRequest<{ user: AuthUser }>("/api/user/email", {
    method: "PUT",
    body: { email },
  });

export const updateUserPassword = (
  currentPassword: string,
  newPassword: string,
) =>
  apiRequest("/api/user/password", {
    method: "PUT",
    body: { current_password: currentPassword, new_password: newPassword },
    handlesUnauthorized: true,
  });

export const getUserPin = (signal?: AbortSignal) =>
  apiRequest<{ pin: string | null }>("/api/user/pin", { signal });

export const updateUserPin = (pin: string, currentPin?: string) =>
  apiRequest<{ user: AuthUser }>("/api/user/pin", {
    method: "PUT",
    body:
      currentPin === undefined ? { pin } : { pin, current_pin: currentPin },
    // Only a wrong current PIN is the caller's 401; setting a first PIN sends
    // none, so a 401 there means the session ended.
    handlesUnauthorized: currentPin !== undefined,
  });

export const updateUserAvatar = (avatar: string) =>
  apiRequest<{ user: AuthUser }>("/api/user/avatar", {
    method: "PUT",
    body: { avatar },
  });

export const uploadUserAvatar = (file: File) => {
  const formData = new FormData();
  formData.append("avatar", file);

  return apiRequest<{ user: AuthUser }>("/api/user/avatar/upload", {
    method: "POST",
    body: formData,
    failedMessage: "The avatar could not be uploaded.",
    // Up to the server's 20 MB limit, possibly over a slow uplink.
    timeoutMs: AVATAR_UPLOAD_TIMEOUT_MS,
  });
};

export const deleteUserAccount = () =>
  apiRequest("/api/user", {
    method: "DELETE",
  });

// ============================================================================
// Notifications
// ============================================================================

export const createNotification = (body: CreateNotificationRequest): Promise<CreateNotificationResponseType | ApiFailureType> =>
  apiRequest("/api/notifications", {
    method: "POST",
    body,
  });

export const getNotifications = (signal?: AbortSignal) =>
  apiRequest<NotificationsListResponseType>("/api/notifications", { signal });

export const getUnreadNotificationCount = (signal?: AbortSignal) =>
  apiRequest<UnreadNotificationCountResponseType>(
    "/api/notifications/unread-count",
    { signal },
  );

export const markNotificationRead = (id: number) =>
  apiRequest(`/api/notifications/${id}/read`, { method: "POST" });

export const markAllNotificationsRead = () =>
  apiRequest("/api/notifications/read-all", { method: "POST" });

export const deleteNotification = (id: number) =>
  apiRequest(`/api/notifications/${id}`, { method: "DELETE" });

// ============================================================================
// Home / catalog + external metadata (TMDB / Spotify)
// ============================================================================

export const getLatestAlbums = (signal?: AbortSignal) =>
  apiRequest<LatestAlbumsResponseType>("/api/music/albums/latest", { signal });

export const getLatestMovies = (signal?: AbortSignal) =>
  apiRequest<{ movies: LatestMovieType[] }>("/api/movies/latest", { signal });

export const getLatestShows = (signal?: AbortSignal) =>
  apiRequest<LatestShowsDataType>("/api/shows/latest", { signal });

export const getShowDetails = (id: number, signal?: AbortSignal) =>
  apiRequest<ShowDetailsDataType>(`/api/shows/details/${id}`, { signal });

export const getShowSeasonEpisodes = (
  showId: number,
  seasonNumber: number,
  signal?: AbortSignal,
) =>
  apiRequest<ShowSeasonEpisodesDataType>(
    `/api/shows/${showId}/seasons/${seasonNumber}/episodes`,
    { signal },
  );

export const getShowEpisode = (episodeId: number, signal?: AbortSignal) =>
  apiRequest<ShowEpisodePlaybackDataType>(
    `/api/shows/episodes/${episodeId}`,
    { signal },
  );

export const getShowEpisodeTechnicalDetails = (
  episodeId: number,
  signal?: AbortSignal,
) =>
  apiRequest<ShowEpisodeTechnicalDetailsDataType>(
    `/api/shows/episodes/${episodeId}/technical-details`,
    { signal },
  );

export const getShowsLibrary = (
  page: number,
  perPage: number,
  sort: SortOrder,
  signal?: AbortSignal,
) =>
  getPage<ShowsLibraryDataType>(
    "/api/shows/library",
    page,
    perPage,
    { sort, signal },
  );

export const getShowGenresWithCounts = (signal?: AbortSignal) =>
  apiRequest<ShowGenresDataType>("/api/shows/genres", { signal });

export const getShowsByGenre = (
  genreId: number,
  page: number,
  perPage: number,
  sort: SortOrder,
  signal?: AbortSignal,
) =>
  getPage<ShowsLibraryDataType>(
    `/api/shows/genres/${genreId}/shows`,
    page,
    perPage,
    { sort, signal },
  );

export const getShowsStats = (signal?: AbortSignal) =>
  apiRequest<ShowsStatsDataType>("/api/shows/stats", { signal });

export const getContinueWatching = (signal?: AbortSignal) =>
  apiRequest<ContinueWatchingDataType>("/api/continue-watching", { signal });

export const getMoviesInTheaters = (signal?: AbortSignal) =>
  apiRequest<{ movies: TheaterMovieType[] }>(
    "/api/tmdb/movies/in-theaters",
    { signal },
  );

export const getMovieInTheaterDetails = (id: number, signal?: AbortSignal) =>
  apiRequest<{ movie: MovieDetailsType }>(`/api/tmdb/movies/${id}`, { signal });

export const getTmdbStatus = (signal?: AbortSignal) =>
  apiRequest<TmdbStatusType>("/api/tmdb/status", { signal });

export const getSpotifyStatus = (signal?: AbortSignal) =>
  apiRequest<SpotifyStatusType>("/api/spotify/status", { signal });

export const searchTmdbMovies = (body: TmdbSearchMoviesRequest) =>
  apiRequest<{ results: TmdbSearchResultType[] }>("/api/tmdb/movies/search", {
    method: "POST",
    body,
  });

export const getAlbumSearchStatus = (signal?: AbortSignal) =>
  apiRequest<AlbumSearchStatusType>("/api/music/album-search/status", {
    signal,
  });

// MusicBrainz first, then Spotify when MusicBrainz finds none.
export const searchMusicAlbums = (body: AlbumSearchRequest) =>
  apiRequest<AlbumSearchResponseType>("/api/music/album-search", {
    method: "POST",
    body,
  });

// Fix match (admin): both providers answer a search, side by side.
export const searchAlbumMatches = (id: number, body: AlbumSearchRequest) =>
  apiRequest<AlbumSearchResponseType>(`/api/music/albums/${id}/match/search`, {
    method: "POST",
    body,
  });

export const fixAlbumMatch = (id: number, body: MusicMatchRequest) =>
  apiRequest<Record<string, never>>(`/api/music/albums/${id}/match`, {
    method: "POST",
    body,
  });

export const resetAlbumMatch = (id: number) =>
  apiRequest<Record<string, never>>(`/api/music/albums/${id}/match`, {
    method: "DELETE",
  });

export const refreshAlbum = (id: number) =>
  apiRequest<Record<string, never>>(`/api/music/albums/${id}/refresh`, {
    method: "POST",
  });

export const searchMusicianMatches = (
  id: number,
  body: MusicianMatchSearchRequest,
) =>
  apiRequest<MusicianMatchResponseType>(
    `/api/music/musicians/${id}/match/search`,
    {
      method: "POST",
      body,
    },
  );

export const fixMusicianMatch = (id: number, body: MusicMatchRequest) =>
  apiRequest<Record<string, never>>(`/api/music/musicians/${id}/match`, {
    method: "POST",
    body,
  });

export const resetMusicianMatch = (id: number) =>
  apiRequest<Record<string, never>>(`/api/music/musicians/${id}/match`, {
    method: "DELETE",
  });

export const refreshMusician = (id: number) =>
  apiRequest<Record<string, never>>(`/api/music/musicians/${id}/refresh`, {
    method: "POST",
  });

export const searchSpotifyTracks = (body: SpotifyTrackSearchRequest) =>
  apiRequest<SpotifyTrackSearchResponseType>(
    "/api/spotify/tracks/search",
    {
      method: "POST",
      body,
    },
  );

// ============================================================================
// Movies library (details, metadata editing, browsing, likes, watch progress)
// ============================================================================

export const getMovieDetails = (id: number, signal?: AbortSignal) =>
  apiRequest<LibraryMovieDetailsResponse>(
    `/api/movies/details/${id}`,
    { signal },
  );

export const getMovieTechnicalDetails = (id: number, signal?: AbortSignal) =>
  apiRequest<MovieTechnicalDetailsResponse>(
    `/api/movies/${id}/technical-details`,
    { signal },
  );

export const identifyMovie = (movieId: number, tmdbId: number) =>
  apiRequest<Record<string, never>>(`/api/movies/${movieId}/identify`, {
    method: "PUT",
    body: { tmdb_id: tmdbId },
  });

export const updateMovieMetadata = (
  movieId: number,
  body: UpdateMovieMetadataRequest,
) =>
  apiRequest<Record<string, never>>(`/api/movies/${movieId}`, {
    method: "PATCH",
    body,
  });

export const deleteMovie = (movieId: number, deleteFile: boolean) =>
  apiRequest<Record<string, never>>(`/api/movies/${movieId}`, {
    method: "DELETE",
    body: { delete_file: deleteFile },
  });

export const getMoviesLibrary = (
  page: number,
  perPage: number,
  sort: SortOrder,
  signal?: AbortSignal,
) =>
  getPage<MoviesLibraryPaginatedDataType>(
    "/api/movies/library",
    page,
    perPage,
    { sort, signal },
  );

export const getMovieGenresWithCounts = (signal?: AbortSignal) =>
  apiRequest<MovieGenresDataType>(
    "/api/movies/genres",
    { signal },
  );

export const getMoviesByGenre = (
  genreId: number,
  page: number,
  perPage: number,
  sort: SortOrder,
  signal?: AbortSignal,
) =>
  getPage<MoviesLibraryPaginatedDataType>(
    `/api/movies/genres/${genreId}/movies`,
    page,
    perPage,
    { sort, signal },
  );

export const getMoviesStats = (signal?: AbortSignal) =>
  apiRequest<MoviesStatsDataType>("/api/movies/stats", { signal });

export const getLikedMovies = (
  page: number,
  perPage: number,
  sort: SortOrder,
  signal?: AbortSignal,
) =>
  getPage<MoviesLibraryPaginatedDataType>(
    "/api/movies/liked",
    page,
    perPage,
    { sort, signal },
  );

export const getMovieLikeStatus = (movieId: number, signal?: AbortSignal) =>
  apiRequest<{ is_liked: boolean }>(
    `/api/movies/${movieId}/like-status`,
    { signal },
  );

export const toggleLikeMovie = (movieId: number) =>
  apiRequest<{ movie_id: number; is_liked: boolean }>(
    `/api/movies/${movieId}/like`,
    { method: "POST" },
  );

// Watch progress is one contract for movies and TV episodes; only the route
// prefix differs (see mediaApiBasePath). The movie-named wrappers below keep
// the movie call sites readable.

export const getMediaWatchProgress = (
  media: PlaybackMediaRef,
  signal?: AbortSignal,
) =>
  apiRequest<WatchProgressType>(
    `${mediaApiBasePath(media)}/watch-progress`,
    { signal },
  );

export const updateMediaWatchProgress = (
  media: PlaybackMediaRef,
  progressSec: number,
  durationSec: number,
  saveSessionId: string,
  saveSequence: number,
  signal?: AbortSignal,
) =>
  apiRequest<{ watched: boolean }>(
    `${mediaApiBasePath(media)}/watch-progress`,
    {
      method: "PUT",
      body: {
        progress_sec: progressSec,
        duration_sec: durationSec,
        save_session_id: saveSessionId,
        save_sequence: saveSequence,
      },
      signal,
    },
  );

export const deleteMediaWatchProgress = (media: PlaybackMediaRef) =>
  apiRequest<{ cleared: boolean }>(
    `${mediaApiBasePath(media)}/watch-progress`,
    { method: "DELETE" },
  );

export const setMediaWatched = (media: PlaybackMediaRef, watched: boolean) =>
  apiRequest<{ watched: boolean }>(
    `${mediaApiBasePath(media)}/watch-progress/watched`,
    {
      method: "PUT",
      body: { watched },
    },
  );

export const setMovieWatched = (movieId: number, watched: boolean) =>
  setMediaWatched(movieMediaRef(movieId), watched);

// ============================================================================
// Music (albums, tracks, musicians, stats, play events)
// ============================================================================

export const getAlbumDetails = (id: number, signal?: AbortSignal) =>
  apiRequest<AlbumDetailsResponseType>(
    `/api/music/albums/details/${id}`,
    { signal },
  );

export const deleteAlbum = (id: number) =>
  apiRequest<Record<string, never>>(`/api/music/albums/${id}`, {
    method: "DELETE",
  });

export const getAlbumsPaginated = (
  page: number,
  perPage: number,
  signal?: AbortSignal,
) =>
  getPage<AlbumsListResponseType>(
    "/api/music/albums",
    page,
    perPage,
    { signal },
  );

export const getTracksPaginated = (
  limit: number,
  offset: number,
  signal?: AbortSignal,
) =>
  getOffsetPage<TracksListResponseType>("/api/music/tracks", limit, offset, signal);

// excludeTrackIds tells the server what the caller already holds so the random
// sample is drawn around it. Sent comma-separated rather than as repeated
// params - the server accepts either and one entry keeps the URL short.
export const getShuffleTracks = (
  limit: number,
  excludeTrackIds: number[] = [],
) =>
  apiRequest<ShuffleTracksResponseType>(
    withQuery("/api/music/tracks/shuffle", {
      limit,
      ...(excludeTrackIds.length > 0
        ? { exclude: excludeTrackIds.join(",") }
        : {}),
    }),
  );

export const toggleLikeTrack = (trackId: number) =>
  apiRequest<TrackLikeToggleResponseType>(
    `/api/music/tracks/${trackId}/like`,
    { method: "POST" },
  );

export const getLikedTracks = (
  page: number,
  perPage: number,
  signal?: AbortSignal,
) =>
  getPage<LikedTracksResponseType>(
    "/api/music/tracks/liked",
    page,
    perPage,
    { signal },
  );

export const getLikedTrackIds = (signal?: AbortSignal) =>
  apiRequest<LikedTrackIdsResponseType>(
    "/api/music/tracks/liked-ids",
    { signal },
  );

export const getMusiciansPaginated = (
  page: number,
  perPage: number,
  signal?: AbortSignal,
) =>
  getPage<MusiciansListResponseType>(
    "/api/music/musicians",
    page,
    perPage,
    { signal },
  );

export const getMusicianDetails = (id: number, signal?: AbortSignal) =>
  apiRequest<MusicianDetailsResponseType>(
    `/api/music/musicians/${id}`,
    { signal },
  );

export const getMusicStats = (signal?: AbortSignal) =>
  apiRequest<MusicStatsType>("/api/music/stats", { signal });

export const recordPlayEvent = (
  trackId: number,
  durationPlayed: number,
  completed: boolean,
) =>
  apiRequest<RecordedPlayResponseType>("/api/music/user-stats/play", {
    method: "POST",
    body: {
      track_id: trackId,
      duration_played: durationPlayed,
      completed,
    },
  });

// ============================================================================
// Playlists (music + movie)
// ============================================================================

export const getPlaylists = (signal?: AbortSignal) =>
  apiRequest<PlaylistsListResponseType>("/api/music/playlists", { signal });

export const getPlaylistDetails = (id: number, signal?: AbortSignal) =>
  apiRequest<PlaylistDetailResponseType>(
    `/api/music/playlists/${id}`,
    { signal },
  );

export const getPlaylistTracks = (
  id: number,
  limit: number,
  offset: number,
  signal?: AbortSignal,
) =>
  getOffsetPage<PlaylistTracksResponseType>(
    `/api/music/playlists/${id}/tracks`,
    limit,
    offset,
    signal,
  );

export const createPlaylist = (data: CreatePlaylistRequest) =>
  apiRequest<PlaylistMutationResponseType>("/api/music/playlists", {
    method: "POST",
    body: data,
  });

export const updatePlaylist = (
  id: number,
  data: UpdatePlaylistRequest,
) =>
  apiRequest<PlaylistMutationResponseType>(`/api/music/playlists/${id}`, {
    method: "PUT",
    body: data,
  });

export const deletePlaylist = (id: number) =>
  apiRequest<Record<string, never>>(`/api/music/playlists/${id}`, {
    method: "DELETE",
  });

export const addTracksToPlaylist = (playlistId: number, trackIds: number[]) =>
  apiRequest<BulkAddResponseType>(
    `/api/music/playlists/${playlistId}/tracks`,
    {
      method: "POST",
      body: { track_ids: trackIds },
    },
  );

export const removeTrackFromPlaylist = (playlistId: number, trackId: number) =>
  apiRequest<Record<string, never>>(
    `/api/music/playlists/${playlistId}/tracks/${trackId}`,
    { method: "DELETE" },
  );

export const reorderPlaylistTracks = (playlistId: number, trackIds: number[]) =>
  apiRequest<Record<string, never>>(
    `/api/music/playlists/${playlistId}/tracks/reorder`,
    {
      method: "PUT",
      body: { track_ids: trackIds },
    },
  );

export const getMoviePlaylists = (signal?: AbortSignal) =>
  apiRequest<MoviePlaylistsListResponseType>(
    "/api/movies/playlists",
    { signal },
  );

export const getMoviePlaylistDetails = (id: number, signal?: AbortSignal) =>
  apiRequest<MoviePlaylistDetailResponseType>(
    `/api/movies/playlists/${id}`,
    { signal },
  );

export const getMoviePlaylistMovies = (
  playlistId: number,
  page: number,
  perPage: number,
  sort: SortOrder,
  signal?: AbortSignal,
) =>
  getPage<MoviesLibraryPaginatedDataType>(
    `/api/movies/playlists/${playlistId}/movies`,
    page,
    perPage,
    { sort, signal },
  );

export const createMoviePlaylist = (data: CreateMoviePlaylistRequest) =>
  apiRequest<{ playlist: MoviePlaylistRowType }>("/api/movies/playlists", {
    method: "POST",
    body: data,
  });

export const updateMoviePlaylist = (
  id: number,
  data: UpdateMoviePlaylistRequest,
) =>
  apiRequest<{ playlist: MoviePlaylistRowType }>(
    `/api/movies/playlists/${id}`,
    { method: "PUT", body: data },
  );

export const deleteMoviePlaylist = (id: number) =>
  apiRequest<Record<string, never>>(`/api/movies/playlists/${id}`, {
    method: "DELETE",
  });

export const addMoviesToMoviePlaylist = (
  playlistId: number,
  movieIds: number[],
) =>
  apiRequest<BulkAddResponseType>(
    `/api/movies/playlists/${playlistId}/movies`,
    {
      method: "POST",
      body: { movie_ids: movieIds } satisfies AddMoviesToPlaylistRequest,
    },
  );

export const removeMovieFromMoviePlaylist = (
  playlistId: number,
  movieId: number,
) =>
  apiRequest<Record<string, never>>(
    `/api/movies/playlists/${playlistId}/movies/${movieId}`,
    { method: "DELETE" },
  );

// ============================================================================
// Settings
// ============================================================================

export const getSettings = (signal?: AbortSignal) =>
  apiRequest<SettingsType>("/api/settings", { signal });

export const getGeneralSettings = (signal?: AbortSignal) =>
  apiRequest<GeneralSettingsResponseType>("/api/settings/general", { signal });

export const updateGeneralSettings = (data: UpdateGeneralSettingsRequest) =>
  apiRequest<UpdateGeneralSettingsResponseType>("/api/settings/general", {
    method: "PUT",
    body: data,
  });

export const updateLibrarySettings = (data: UpdateLibrarySettingsRequest) =>
  apiRequest<UpdateLibrarySettingsResponseType>("/api/settings/libraries", {
    method: "PUT",
    body: data,
  });

export const getPlaybackSettings = (signal?: AbortSignal) =>
  apiRequest<PlaybackSettingsResponseType>(
    "/api/settings/playback",
    { signal },
  );

export const updatePlaybackSettings = (data: UpdatePlaybackSettingsRequest) =>
  apiRequest<PlaybackSettingsResponseType>("/api/settings/playback", {
    method: "PUT",
    body: data,
  });

// ============================================================================
// Trailer pre-roll
// ============================================================================

export const getTrailerPreferences = (signal?: AbortSignal) =>
  apiRequest<TrailerPreferencesData>(
    "/api/user/preferences/trailers",
    { signal },
  );

export const updateTrailerPreferences = (data: UpdateTrailerPreferencesRequest) =>
  apiRequest<TrailerPreferencesData>("/api/user/preferences/trailers", {
    method: "PUT",
    body: data,
  });

// Bounded tighter than the default, so a slow server never delays the movie.
export const getMoviePreroll = (movieId: number, signal?: AbortSignal) =>
  apiRequest<MoviePrerollData>(`/api/movies/${movieId}/preroll`, {
    signal,
    timeoutMs: PREROLL_FETCH_TIMEOUT_MS,
  });

export const triggerMusicScan = () =>
  apiRequest<{ message: string }>("/api/settings/scan/music", {
    method: "POST",
  });

// Every library's scan report in one response, so one poll covers all three.
export const getScanStatus = (signal?: AbortSignal) =>
  apiRequest<ScanStatuses>("/api/settings/scan", { signal });

export const triggerMovieScan = () =>
  apiRequest<{ message: string }>("/api/settings/scan/movies", {
    method: "POST",
  });

export const triggerShowScan = () =>
  apiRequest<{ message: string }>("/api/settings/scan/shows", {
    method: "POST",
  });

// ============================================================================
// Admin user management
// ============================================================================

export const adminGetUsers = (signal?: AbortSignal) =>
  apiRequest<{ users: AdminUserType[] }>("/api/admin/users", { signal });

export const adminCreateUser = (data: {
  name: string;
  email: string;
  password: string;
  is_admin: boolean;
}) =>
  apiRequest<{ user: AdminUserType }>("/api/admin/users", {
    method: "POST",
    body: data,
  });

export const adminUpdateUser = (
  id: number,
  data: { name: string; email: string; is_admin: boolean },
) =>
  apiRequest<{ user: AdminUserType }>(`/api/admin/users/${id}`, {
    method: "PATCH",
    body: data,
  });

export const adminDeleteUser = (id: number) =>
  apiRequest<Record<string, never>>(`/api/admin/users/${id}`, {
    method: "DELETE",
  });

export const adminResetUserPassword = (id: number, password: string) =>
  apiRequest<Record<string, never>>(`/api/admin/users/${id}/password`, {
    method: "PUT",
    body: { password },
  });

// ============================================================================
// Search (FTS5-backed library search across movies, shows, albums, musicians,
// tracks)
// ============================================================================

export const searchAll = (q: string, signal?: AbortSignal) =>
  apiRequest<SearchAllResponseType>(
    withQuery("/api/search", { q }),
    { signal },
  );

export const searchCategory = <K extends PagedSearchTab>(
  kind: K,
  q: string,
  page: number,
  perPage: number,
  signal?: AbortSignal,
) =>
  getPage<SearchCategoryData[K]>(`/api/search/${kind}`, page, perPage, {
    params: { q },
    signal,
  });

// ============================================================================
// Watch rooms
// ============================================================================

export const getWatchRoomInviteUsers = (signal?: AbortSignal) =>
  apiRequest<WatchRoomInviteUsersResponseType>("/api/users", { signal });

export const createWatchRoom = (
  body: CreateWatchRoomRequestType,
) =>
  apiRequest<CreateWatchRoomResponseType>("/api/watch-rooms", {
    method: "POST",
    body,
  });

export const getWatchRoom = (id: number, signal?: AbortSignal) =>
  apiRequest<WatchRoomResponseType>(`/api/watch-rooms/${id}`, { signal });

export const joinWatchRoom = (id: number) =>
  apiRequest<JoinWatchRoomResponseType>(
    `/api/watch-rooms/${id}/join`,
    { method: "POST" },
  );

export const updateWatchRoomMembers = (
  id: number,
  body: UpdateWatchRoomMembersRequestType,
) =>
  apiRequest<WatchRoomResponseType>(`/api/watch-rooms/${id}/members`, {
    method: "PUT",
    body,
  });

export const leaveWatchRoom = (id: number) =>
  apiRequest<LeaveWatchRoomResponseType>(`/api/watch-rooms/${id}/leave`, {
    method: "POST",
  });

export const getWatchRooms = (signal?: AbortSignal) =>
  apiRequest<{ rooms: WatchRoomType[] }>("/api/watch-rooms", { signal });

export const deleteWatchRoom = (id: number) =>
  apiRequest(`/api/watch-rooms/${id}`, { method: "DELETE" });

export const getPerson = (id: number, signal?: AbortSignal) =>
  apiRequest<PersonData>(`/api/people/${id}`, { signal });
