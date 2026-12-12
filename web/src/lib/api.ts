import { mediaApiBasePath, movieMediaRef } from "@/lib/media-ref";
import { sessionEndedSince, sessionStamp, type SessionStamp } from "@/lib/session";
import {
  API_REQUEST_TIMEOUT_MS,
  AVATAR_UPLOAD_TIMEOUT_MS,
} from "@/lib/constants";
import type {
  AddMoviesToPlaylistRequest,
  CreateMoviePlaylistRequest,
  MoviePlaylistRowType,
  TmdbSearchResultType,
  TmdbSearchMoviesRequest,
  UpdateMovieMetadataRequest,
  UpdateMoviePlaylistRequest,
} from "@/types/movies";
import type { AdminUserType, AuthUser } from "@/types/user";
import type {
  ApiFailureType,
  ApiResponseType,
  ApiSuccessType,
  SortOrder,
} from "@/types/api";
import type {
  CreateNotificationRequest,
  CreateNotificationResponseType,
} from "@/types/notifications";
import type { QuickConnectLookupType } from "@/types/devices";
import type {
  CreatePlaylistRequest,
  PlaylistMutationResponseType,
  ShuffleTracksResponseType,
  RecordedPlayResponseType,
  TrackLikeToggleResponseType,
  BulkAddResponseType,
  TracksListResponseType,
  UpdatePlaylistRequest,
  AlbumSearchRequest,
  AlbumSearchResponseType,
  MusicMatchRequest,
  MusicianMatchResponseType,
  MusicianMatchSearchRequest,
  SpotifyTrackSearchRequest,
  SpotifyTrackSearchResponseType,
} from "@/types/music";
import type {
  CreateWatchRoomRequestType,
  CreateWatchRoomResponseType,
  JoinWatchRoomResponseType,
  LeaveWatchRoomResponseType,
  UpdateWatchRoomMembersRequestType,
  WatchRoomResponseType,
} from "@/types/watch-rooms";
import type {
  PlaybackSettingsResponseType,
  UpdateGeneralSettingsRequest,
  UpdateGeneralSettingsResponseType,
  UpdateLibrarySettingsRequest,
  UpdateLibrarySettingsResponseType,
  UpdatePlaybackSettingsRequest,
} from "@/types/settings";
import type {
  PlaybackMediaRef,
  TrailerPreferencesData,
  UpdateTrailerPreferencesRequest,
} from "@/types/playback";
import type { MatchShowEpisodeRequest } from "@/types/shows";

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

// A 5xx, so the infinite lists retry it like any transient failure.
const REQUEST_TIMEOUT: ApiFailureType = {
  error: true,
  message: "504 - The server took too long to respond.",
  status: 504,
};

type HttpMethod = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

type ApiRequestOptions = {
  method?: HttpMethod;
  body?: unknown;
  /** Aborting resolves the network-failure envelope; it never throws. */
  signal?: AbortSignal;
  timeoutMs?: number;
  /**
   * The caller answers a 401 itself (wrong credentials, logout). Any other 401
   * means the server ended the session.
   */
  handlesUnauthorized?: boolean;
  failedMessage?: string;
};

const sessionExpiredListeners = new Set<() => void>();

/** Fires on a 401 the caller does not handle itself; returns unsubscribe. */
export function onSessionExpired(listener: () => void) {
  sessionExpiredListeners.add(listener);
  return () => {
    sessionExpiredListeners.delete(listener);
  };
}

// A 401 for a session that has since ended must not sign out the next one.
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

export function withQuery(path: string, params: Record<string, string | number | boolean>) {
  const query = new URLSearchParams();

  for (const [key, value] of Object.entries(params)) {
    query.set(key, String(value));
  }

  return `${path}?${query}`;
}

export function getPage<T extends Record<string, unknown>>(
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

export function getOffsetPage<T extends Record<string, unknown>>(
  path: string,
  limit: number,
  offset: number,
  signal?: AbortSignal,
) {
  return apiRequest<T>(withQuery(path, { limit, offset }), { signal });
}

export async function apiRequest<T extends Record<string, unknown>>(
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
  // The browser writes the multipart Content-Type, boundary included.
  const formData = body instanceof FormData;

  // Joined by hand: AbortSignal.any would raise the browser floor.
  const controller = new AbortController();
  const abortFromCaller = () => controller.abort(signal?.reason);
  if (signal?.aborted) abortFromCaller();
  else signal?.addEventListener("abort", abortFromCaller, { once: true });
  // A flag, not the abort reason: a caller's own AbortSignal.timeout also
  // aborts with a TimeoutError.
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
      if (!signal?.aborted) warnUnlessAborted(endpoint, err);
      return NETWORK_ERROR;
    }

    // Before the body read, so a proxy's non-JSON 401 counts; outside the inner
    // try, so a listener's own failure is not reported as a network error.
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
    // Not when fetch resolves: a proxy can send headers and stall the body.
    clearTimeout(deadline);
    signal?.removeEventListener("abort", abortFromCaller);
  }
}

/** Only the delta-seconds form: the server sends no HTTP date. */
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
 * Success needs a 2xx and `error: false`. Anything else is a failure stamped
 * with the HTTP status (NETWORK_ERROR for an unreadable 2xx body).
 */
async function readEnvelope<T extends Record<string, unknown>>(
  res: Response,
  endpoint: string,
  failedMessage: string,
  // Aborted reads are reported by apiRequest itself.
  signal: AbortSignal,
): Promise<ApiResponseType<T>> {
  let body: unknown;
  try {
    body = await res.json();
  } catch (err) {
    if (!signal.aborted) warnUnlessAborted(endpoint, err);
  }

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

export const renameDevice = (id: number, name: string) =>
  apiRequest(`/api/devices/${id}`, {
    method: "PATCH",
    body: { name },
  });

export const revokeDevice = (id: number) =>
  apiRequest(`/api/devices/${id}`, {
    method: "DELETE",
  });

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
    timeoutMs: AVATAR_UPLOAD_TIMEOUT_MS,
  });
};

export const deleteUserAccount = () =>
  apiRequest("/api/user", {
    method: "DELETE",
  });

export const createNotification = (body: CreateNotificationRequest): Promise<CreateNotificationResponseType | ApiFailureType> =>
  apiRequest("/api/notifications", {
    method: "POST",
    body,
  });

export const markNotificationRead = (id: number) =>
  apiRequest(`/api/notifications/${id}/read`, { method: "POST" });

export const markAllNotificationsRead = () =>
  apiRequest("/api/notifications/read-all", { method: "POST" });

export const deleteNotification = (id: number) =>
  apiRequest(`/api/notifications/${id}`, { method: "DELETE" });

export const searchTmdbMovies = (body: TmdbSearchMoviesRequest) =>
  apiRequest<{ results: TmdbSearchResultType[] }>("/api/tmdb/movies/search", {
    method: "POST",
    body,
  });

export const searchMusicAlbums = (body: AlbumSearchRequest) =>
  apiRequest<AlbumSearchResponseType>("/api/music/album-search", {
    method: "POST",
    body,
  });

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

export const identifyMovie = (movieId: number, tmdbId: number) =>
  apiRequest<Record<string, never>>(`/api/movies/${movieId}/identify`, {
    method: "PUT",
    body: { tmdb_id: tmdbId },
  });

export const matchShowEpisode = (
  episodeId: number,
  body: MatchShowEpisodeRequest,
) =>
  apiRequest<Record<string, never>>(`/api/shows/episodes/${episodeId}/match`, {
    method: "PUT",
    body,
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

export const toggleLikeMovie = (movieId: number) =>
  apiRequest<{ movie_id: number; is_liked: boolean }>(
    `/api/movies/${movieId}/like`,
    { method: "POST" },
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

export const deleteAlbum = (id: number) =>
  apiRequest<Record<string, never>>(`/api/music/albums/${id}`, {
    method: "DELETE",
  });

export const getTracksPaginated = (
  limit: number,
  offset: number,
  signal?: AbortSignal,
) =>
  getOffsetPage<TracksListResponseType>("/api/music/tracks", limit, offset, signal);

// Comma-separated: one entry keeps the URL short.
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

export const updatePlaybackSettings = (data: UpdatePlaybackSettingsRequest) =>
  apiRequest<PlaybackSettingsResponseType>("/api/settings/playback", {
    method: "PUT",
    body: data,
  });

export const updateTrailerPreferences = (data: UpdateTrailerPreferencesRequest) =>
  apiRequest<TrailerPreferencesData>("/api/user/preferences/trailers", {
    method: "PUT",
    body: data,
  });

export const triggerMusicScan = () =>
  apiRequest<{ message: string }>("/api/settings/scan/music", {
    method: "POST",
  });

export const triggerMovieScan = () =>
  apiRequest<{ message: string }>("/api/settings/scan/movies", {
    method: "POST",
  });

export const triggerShowScan = () =>
  apiRequest<{ message: string }>("/api/settings/scan/shows", {
    method: "POST",
  });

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

export const deleteWatchRoom = (id: number) =>
  apiRequest(`/api/watch-rooms/${id}`, { method: "DELETE" });
