import { infiniteQueryOptions, noop, queryOptions } from "@tanstack/react-query";
import type { QueryClient } from "@tanstack/react-query";
import type { AdminUserType, AuthUser } from "@/types/user";
import type {
  AlbumDetailsResponseType,
  AlbumSearchStatusType,
  AlbumsListResponseType,
  LatestAlbumsResponseType,
  LikedTrackIdsResponseType,
  LikedTracksResponseType,
  MusicianDetailsResponseType,
  MusiciansListResponseType,
  MusicStatsType,
  PlaylistDetailResponseType,
  PlaylistsListResponseType,
  PlaylistSummaryType,
  PlaylistTracksResponseType,
  SpotifyStatusType,
} from "@/types/music";
import type { ApiResponseType, SortOrder } from "@/types/api";
import type { ContinueWatchingDataType } from "@/types/home";
import type { DevicesListResponseType } from "@/types/devices";
import type {
  GeneralSettingsResponseType,
  PlaybackSettingsResponseType,
  PlaybackSettingsType,
  SettingsType,
} from "@/types/settings";
import type {
  LatestMovieType,
  LibraryMovieDetailsResponse,
  MovieDetailsType,
  MovieGenresDataType,
  MoviePlaylistDetailResponseType,
  MoviePlaylistsListResponseType,
  MoviePlaylistSummaryType,
  MoviesLibraryPaginatedDataType,
  MoviesStatsDataType,
  MovieTechnicalDetailsResponse,
  TheaterMovieType,
  TmdbStatusType,
} from "@/types/movies";
import type {
  LatestShowsDataType,
  ShowDetailsDataType,
  ShowEpisodePlaybackDataType,
  ShowEpisodeTechnicalDetailsDataType,
  ShowGenresDataType,
  ShowSeasonEpisodesDataType,
  ShowsLibraryDataType,
  ShowsStatsDataType,
} from "@/types/shows";
import type {
  MoviePrerollData,
  PlaybackMediaRef,
  TrailerPreferencesData,
  WatchProgressType,
} from "@/types/playback";
import type {
  NotificationsListResponseType,
  UnreadNotificationCountResponseType,
} from "@/types/notifications";
import type {
  PagedSearchTab,
  SearchAllResponseType,
  SearchCategoryData,
} from "@/types/search";
import type {
  WatchRoomInviteUsersResponseType,
  WatchRoomMemberType,
  WatchRoomType,
} from "@/types/watch-rooms";
import type { PersonData } from "@/types/people";
import type { ScanStatuses } from "@/types/settings";
import { unwrapApiData } from "@/lib/is-api-failure";
import { mediaApiBasePath, movieMediaRef } from "@/lib/media-ref";
import type { PlaylistKind, PlaylistPickerRow } from "@/lib/playlist-kinds";
import {
  apiRequest,
  getOffsetPage,
  getPage,
  getTracksPaginated,
  getWatchRoom,
  withQuery,
} from "@/lib/api";
import {
  ADMIN_USERS_KEY,
  NOTIFICATIONS_KEY,
  NOTIFICATIONS_UNREAD_COUNT_KEY,
  ALBUM_DETAILS_KEY,
  ALBUMS_PAGINATED_KEY,
  ALBUMS_PER_PAGE,
  AUTH_USER_KEY,
  DEVICES_KEY,
  USER_PIN_KEY,
  GENERAL_SETTINGS_KEY,
  PLAYBACK_SETTINGS_KEY,
  LATEST_ALBUMS_KEY,
  LATEST_MOVIES_KEY,
  LATEST_SHOWS_KEY,
  SHOW_DETAILS_KEY,
  SHOW_SEASON_EPISODES_KEY,
  SHOWS_LIBRARY_KEY,
  SHOWS_GENRES_KEY,
  SHOWS_BY_GENRE_KEY,
  SHOWS_STATS_KEY,
  CONTINUE_WATCHING_KEY,
  ALBUM_SEARCH_STATUS_KEY,
  SPOTIFY_STATUS_KEY,
  TMDB_STATUS_KEY,
  LIBRARY_MOVIE_DETAILS_KEY,
  MOVIE_PLAYLIST_DETAILS_KEY,
  MOVIE_PLAYLIST_MOVIES_KEY,
  MOVIE_PLAYLISTS_KEY,
  MOVIE_TECHNICAL_DETAILS_KEY,
  MOVIE_WATCH_PROGRESS_KEY,
  EPISODE_KEY,
  EPISODE_TECHNICAL_DETAILS_KEY,
  EPISODE_WATCH_PROGRESS_KEY,
  MOVIE_DETAILS_KEY,
  MOVIES_IN_THEATERS_KEY,
  MOVIES_BY_GENRE_KEY,
  MOVIES_GENRES_KEY,
  MOVIES_LIBRARY_KEY,
  MOVIES_LIKED_KEY,
  MOVIE_LIKE_STATUS_KEY,
  MOVIES_PER_PAGE,
  SHOWS_PER_PAGE,
  MOVIES_STATS_KEY,
  PERSON_KEY,
  SCAN_STATUS_KEY,
  MUSICIAN_DETAILS_KEY,
  MUSICIANS_PAGINATED_KEY,
  MUSIC_STATS_KEY,
  LIKED_TRACK_IDS_KEY,
  LIKED_TRACKS_KEY,
  LIKED_TRACKS_PER_PAGE,
  PLAYLIST_DETAILS_KEY,
  PLAYLIST_TRACKS_KEY,
  PLAYLIST_TRACKS_PAGE_SIZE,
  PLAYLISTS_KEY,
  SETTINGS_KEY,
  TRACKS_INFINITE_KEY,
  TRACKS_INFINITE_PAGE_SIZE,
  WATCH_ROOM_KEY,
  WATCH_ROOM_INVITE_USERS_KEY,
  WATCH_ROOMS_KEY,
  SEARCH_ALL_KEY,
  SEARCH_CATEGORY_KEYS,
  SEARCH_PER_PAGE,
  MUSICIANS_PER_PAGE,
  TRAILER_PREFERENCES_KEY,
  MOVIE_PREROLL_KEY,
  PREROLL_FETCH_TIMEOUT_MS,
} from "@/lib/constants";
import {
  freshFor,
  GC_LONG,
  STALE_1M,
  STALE_30S,
  STALE_CATALOG,
  STALE_LIST,
  STALE_TECH,
  STALE_THEATERS,
} from "@/lib/query-client";

// ============================================================================
// Auth & user
// ============================================================================

/**
 * Current authenticated user. Both route guards and components read this from
 * the shared AUTH_USER_KEY cache entry.
 *
 * Pass `{ revalidate: true }` where the answer must come from the network
 * (staleTime 0): the login page, and the shell's guard when it holds no
 * signed-in user. Everything else, the guard's later navigations included,
 * reuses the entry while it is fresh (60 s).
 */
export function authUserQueryOpts(options?: { revalidate?: boolean }) {
  return queryOptions({
    queryKey: [AUTH_USER_KEY],
    queryFn: ({ signal }) => apiRequest<{ user: AuthUser }>("/api/auth/user", { signal }),
    staleTime: options?.revalidate ? 0 : freshFor(STALE_1M),
  });
}

/** The signed-in user, or null while the query loads or when it failed. */
export function authUserFrom(
  res: ApiResponseType<{ user: AuthUser }> | undefined,
): AuthUser | null {
  return res?.error === false ? (res.data?.user ?? null) : null;
}

/**
 * Writes the user an account mutation returned into the shared auth entry,
 * and marks the admin user list stale, which shows the same row.
 */
export function setSignedInUser(queryClient: QueryClient, user: AuthUser) {
  queryClient.setQueryData(authUserQueryOpts().queryKey, {
    error: false,
    data: { user },
  });
  void queryClient.invalidateQueries({
    queryKey: adminUsersQueryOpts().queryKey,
  });
}

/**
 * The current user's plaintext profile PIN (session-only endpoint). Fetched on
 * demand when the user reveals the PIN in account settings — always refetch so
 * a stale PIN is never shown, and never kept once nothing shows it.
 */
export function userPinQueryOpts() {
  return queryOptions({
    queryKey: [USER_PIN_KEY],
    queryFn: ({ signal }) =>
      apiRequest<{ pin: string | null }>("/api/user/pin", { signal }),
    staleTime: 0,
    gcTime: 0,
  });
}

export function trailerPreferencesQueryOpts() {
  return queryOptions({
    queryKey: [TRAILER_PREFERENCES_KEY],
    queryFn: ({ signal }) =>
      apiRequest<TrailerPreferencesData>("/api/user/preferences/trailers", { signal }),
    staleTime: freshFor(STALE_CATALOG),
    gcTime: GC_LONG,
  });
}

// ============================================================================
// Devices (Quick Connect)
// ============================================================================

export function devicesQueryOpts() {
  return queryOptions({
    queryKey: [DEVICES_KEY],
    queryFn: ({ signal }) =>
      apiRequest<DevicesListResponseType>("/api/devices", { signal }),
    staleTime: freshFor(STALE_30S),
  });
}

// ============================================================================
// Notifications
// ============================================================================

export function notificationsQueryOpts() {
  return queryOptions({
    queryKey: [NOTIFICATIONS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<NotificationsListResponseType>("/api/notifications", { signal }),
    staleTime: 0,
  });
}

/** Marks the notification list and the bell's unread count stale. */
export function invalidateNotifications(queryClient: QueryClient) {
  void queryClient.invalidateQueries({
    queryKey: notificationsQueryOpts().queryKey,
  });
  void queryClient.invalidateQueries({
    queryKey: unreadNotificationCountQueryOpts().queryKey,
  });
}

export function unreadNotificationCountQueryOpts() {
  return queryOptions({
    queryKey: [NOTIFICATIONS_UNREAD_COUNT_KEY],
    queryFn: ({ signal }) =>
      apiRequest<UnreadNotificationCountResponseType>("/api/notifications/unread-count", { signal }),
    staleTime: freshFor(STALE_30S),
    // Poll so the bell badge reflects new requests without a manual refresh.
    refetchInterval: 30_000,
  });
}

// ============================================================================
// Home & external catalogs (latest, continue watching, TMDB, Spotify)
// ============================================================================

export function latestMoviesQueryOpts() {
  return queryOptions({
    queryKey: [LATEST_MOVIES_KEY],
    queryFn: ({ signal }) =>
      apiRequest<{ movies: LatestMovieType[] }>("/api/movies/latest", { signal }),
    staleTime: freshFor(STALE_CATALOG),
    gcTime: GC_LONG,
  });
}

export function latestShowsQueryOpts() {
  return queryOptions({
    queryKey: [LATEST_SHOWS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<LatestShowsDataType>("/api/shows/latest", { signal }),
    staleTime: freshFor(STALE_CATALOG),
    gcTime: GC_LONG,
  });
}

export function latestAlbumsQueryOpts() {
  return queryOptions({
    queryKey: [LATEST_ALBUMS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<LatestAlbumsResponseType>("/api/music/albums/latest", { signal }),
    staleTime: freshFor(STALE_CATALOG),
    gcTime: GC_LONG,
  });
}

// Progress changes with every playback session, so keep this as fresh as the
// per-movie watch-progress query (STALE_30S). Movies and episodes arrive
// together, already merged and ordered by the server.
export function continueWatchingQueryOpts() {
  return queryOptions({
    queryKey: [CONTINUE_WATCHING_KEY],
    queryFn: ({ signal }) =>
      apiRequest<ContinueWatchingDataType>("/api/continue-watching", { signal }),
    staleTime: freshFor(STALE_30S),
  });
}

export function inTheatersQueryOpts() {
  return queryOptions({
    queryKey: [MOVIES_IN_THEATERS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<{ movies: TheaterMovieType[] }>("/api/tmdb/movies/in-theaters", { signal }),
    staleTime: freshFor(STALE_THEATERS),
    gcTime: GC_LONG,
  });
}

// A TMDB in-theater movie, not a library one (libraryMovieDetailsQueryOpts).
export function movieDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [MOVIE_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<{ movie: MovieDetailsType }>(`/api/tmdb/movies/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_CATALOG),
    gcTime: GC_LONG,
  });
}

export function tmdbStatusQueryOpts() {
  return queryOptions({
    queryKey: [TMDB_STATUS_KEY],
    queryFn: ({ signal }) => apiRequest<TmdbStatusType>("/api/tmdb/status", { signal }),
    staleTime: freshFor(STALE_CATALOG),
  });
}

export function albumSearchStatusQueryOpts() {
  return queryOptions({
    queryKey: [ALBUM_SEARCH_STATUS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<AlbumSearchStatusType>("/api/music/album-search/status", { signal }),
    staleTime: freshFor(STALE_CATALOG),
  });
}

export function spotifyStatusQueryOpts() {
  return queryOptions({
    queryKey: [SPOTIFY_STATUS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<SpotifyStatusType>("/api/spotify/status", { signal }),
    staleTime: freshFor(STALE_CATALOG),
  });
}

// ============================================================================
// Movies library
// ============================================================================

export function libraryMovieDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [LIBRARY_MOVIE_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<LibraryMovieDetailsResponse>(`/api/movies/details/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function movieTechnicalDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [MOVIE_TECHNICAL_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<MovieTechnicalDetailsResponse>(`/api/movies/${id}/technical-details`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_TECH),
    gcTime: GC_LONG,
  });
}

export function moviesLibraryQueryOpts(
  page: number,
  perPage: number = MOVIES_PER_PAGE,
  sort: SortOrder = "asc",
) {
  return queryOptions({
    queryKey: [MOVIES_LIBRARY_KEY, page, perPage, sort],
    queryFn: ({ signal }) =>
      getPage<MoviesLibraryPaginatedDataType>("/api/movies/library", page, perPage, { sort, signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function moviesGenresQueryOpts() {
  return queryOptions({
    queryKey: [MOVIES_GENRES_KEY],
    queryFn: ({ signal }) =>
      apiRequest<MovieGenresDataType>("/api/movies/genres", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function moviesByGenreQueryOpts(
  genreId: number,
  page: number,
  perPage: number = MOVIES_PER_PAGE,
  sort: SortOrder = "asc",
) {
  return queryOptions({
    queryKey: [MOVIES_BY_GENRE_KEY, genreId, page, perPage, sort],
    queryFn: ({ signal }) =>
      getPage<MoviesLibraryPaginatedDataType>(
        `/api/movies/genres/${genreId}/movies`, page, perPage, { sort, signal },
      ),
    enabled: genreId > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function moviesStatsQueryOpts() {
  return queryOptions({
    queryKey: [MOVIES_STATS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<MoviesStatsDataType>("/api/movies/stats", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function likedMoviesQueryOpts(
  page: number,
  perPage: number = MOVIES_PER_PAGE,
  sort: SortOrder = "asc",
) {
  return queryOptions({
    queryKey: [MOVIES_LIKED_KEY, page, perPage, sort],
    queryFn: ({ signal }) =>
      getPage<MoviesLibraryPaginatedDataType>("/api/movies/liked", page, perPage, { sort, signal }),
    staleTime: freshFor(STALE_1M),
  });
}

export function movieLikeStatusQueryOpts(movieId: number) {
  return queryOptions({
    queryKey: [MOVIE_LIKE_STATUS_KEY, movieId],
    queryFn: ({ signal }) =>
      apiRequest<{ is_liked: boolean }>(`/api/movies/${movieId}/like-status`, { signal }),
    enabled: movieId > 0,
    staleTime: freshFor(STALE_1M),
  });
}

/**
 * The trailer queue for one play. Never retried: a failed or slow request
 * resolves to an error envelope the player treats as "no trailers". Static
 * while the play lasts, so a window focus, reconnect or invalidation cannot
 * swap the queue under the trailer playing; never kept once the play
 * unmounts, so the next play draws a fresh random queue.
 */
export function moviePrerollQueryOpts(movieId: number) {
  return queryOptions({
    queryKey: [MOVIE_PREROLL_KEY, movieId],
    queryFn: ({ signal }) =>
      apiRequest<MoviePrerollData>(`/api/movies/${movieId}/preroll`, {
        signal,
        timeoutMs: PREROLL_FETCH_TIMEOUT_MS,
      }),
    enabled: movieId > 0,
    retry: false,
    staleTime: "static",
    gcTime: 0,
  });
}

// ============================================================================
// TV shows library
// ============================================================================

export function showDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [SHOW_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<ShowDetailsDataType>(`/api/shows/details/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

// Season episodes are fetched per selection rather than embedded in the details
// payload: a long-running show holds hundreds of episodes with overview text,
// and the page renders one season at a time. Embedding only the default season
// was considered and declined: episodes carry the reader's watch progress, so
// the details would turn per-user and go stale on every watch change, and the
// round trip it saves happens only on a cold load, since intent preloading
// runs both requests before the click. Specials are season zero, so the guard
// is >= 0.
export function showSeasonEpisodesQueryOpts(
  showId: number,
  seasonNumber: number,
) {
  return queryOptions({
    queryKey: [SHOW_SEASON_EPISODES_KEY, showId, seasonNumber],
    queryFn: ({ signal }) =>
      apiRequest<ShowSeasonEpisodesDataType>(
        `/api/shows/${showId}/seasons/${seasonNumber}/episodes`, { signal },
      ),
    enabled: showId > 0 && seasonNumber >= 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function showsLibraryQueryOpts(
  page: number,
  perPage: number = SHOWS_PER_PAGE,
  sort: SortOrder = "asc",
) {
  return queryOptions({
    queryKey: [SHOWS_LIBRARY_KEY, page, perPage, sort],
    queryFn: ({ signal }) =>
      getPage<ShowsLibraryDataType>("/api/shows/library", page, perPage, { sort, signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function showsGenresQueryOpts() {
  return queryOptions({
    queryKey: [SHOWS_GENRES_KEY],
    queryFn: ({ signal }) =>
      apiRequest<ShowGenresDataType>("/api/shows/genres", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function showsByGenreQueryOpts(
  genreId: number,
  page: number,
  perPage: number = SHOWS_PER_PAGE,
  sort: SortOrder = "asc",
) {
  return queryOptions({
    queryKey: [SHOWS_BY_GENRE_KEY, genreId, page, perPage, sort],
    queryFn: ({ signal }) =>
      getPage<ShowsLibraryDataType>(
        `/api/shows/genres/${genreId}/shows`, page, perPage, { sort, signal },
      ),
    enabled: genreId > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function showsStatsQueryOpts() {
  return queryOptions({
    queryKey: [SHOWS_STATS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<ShowsStatsDataType>("/api/shows/stats", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function showEpisodeQueryOpts(episodeId: number) {
  return queryOptions({
    queryKey: [EPISODE_KEY, episodeId],
    queryFn: ({ signal }) =>
      apiRequest<ShowEpisodePlaybackDataType>(`/api/shows/episodes/${episodeId}`, { signal }),
    enabled: episodeId > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

// ============================================================================
// Playback (movies and episodes share one pipeline)
// ============================================================================

/**
 * Either technical-details payload: the player reads the streams and the file
 * through playbackTechnicalFile, so the two shapes share one query.
 */
type PlaybackTechnicalDetailsType =
  | MovieTechnicalDetailsResponse
  | ShowEpisodeTechnicalDetailsDataType;

/** The file half of either technical-details payload. */
export function playbackTechnicalFile(data: PlaybackTechnicalDetailsType) {
  return "movie" in data ? data.movie : data.file;
}

/**
 * Technical details for whatever the player is playing. The movie branch
 * shares movieTechnicalDetailsQueryOpts' key so a details page that already
 * fetched the streams warms the player.
 */
export function mediaTechnicalDetailsQueryOpts(media: PlaybackMediaRef) {
  return queryOptions<ApiResponseType<PlaybackTechnicalDetailsType>>({
    queryKey:
      media.kind === "movie"
        ? [MOVIE_TECHNICAL_DETAILS_KEY, media.id]
        : [EPISODE_TECHNICAL_DETAILS_KEY, media.id],
    queryFn: ({ signal }) =>
      apiRequest<PlaybackTechnicalDetailsType>(
        media.kind === "movie"
          ? `/api/movies/${media.id}/technical-details`
          : `/api/shows/episodes/${media.id}/technical-details`,
        { signal },
      ),
    enabled: media.id > 0,
    staleTime: freshFor(STALE_TECH),
    gcTime: GC_LONG,
  });
}

// Progress changes with every playback session, so keep it as fresh as the
// resume dialog needs; the exit sync invalidates it explicitly.
export function mediaWatchProgressQueryOpts(media: PlaybackMediaRef) {
  return queryOptions<ApiResponseType<WatchProgressType>>({
    queryKey: mediaWatchProgressQueryKey(media),
    queryFn: ({ signal }) =>
      apiRequest<WatchProgressType>(`${mediaApiBasePath(media)}/watch-progress`, { signal }),
    enabled: media.id > 0,
    staleTime: freshFor(STALE_30S),
  });
}

export function mediaWatchProgressQueryKey(media: PlaybackMediaRef) {
  return media.kind === "movie"
    ? ([MOVIE_WATCH_PROGRESS_KEY, media.id] as const)
    : ([EPISODE_WATCH_PROGRESS_KEY, media.id] as const);
}

export function movieWatchProgressQueryOpts(id: number) {
  return mediaWatchProgressQueryOpts(movieMediaRef(id));
}

// ============================================================================
// Music (albums, tracks, musicians, stats)
// ============================================================================

export function albumDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [ALBUM_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<AlbumDetailsResponseType>(`/api/music/albums/details/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function albumsPaginatedQueryOpts(
  page: number,
  perPage: number = ALBUMS_PER_PAGE,
) {
  return queryOptions({
    queryKey: [ALBUMS_PAGINATED_KEY, page, perPage],
    queryFn: ({ signal }) =>
      getPage<AlbumsListResponseType>("/api/music/albums", page, perPage, { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

// Refetching an infinite list replays every page it holds, one request after
// another: after scrolling a large library, dozens per window focus. These
// lists change through scans and playlist edits, which invalidate them, so
// they skip the focus refetch. A page cannot hold a failure envelope, so their
// pages unwrap it and throw ApiFailureError: a failed page is a query error
// (retried, then offered again) and never ends the list early. With no
// envelope cached they take a plain staleTime.
const INFINITE_LIST_CACHE = {
  staleTime: STALE_LIST,
  refetchOnWindowFocus: false,
} as const;

export function tracksInfiniteQueryOpts(pageSize = TRACKS_INFINITE_PAGE_SIZE) {
  return infiniteQueryOptions({
    queryKey: [TRACKS_INFINITE_KEY, pageSize],
    queryFn: async ({ pageParam, signal }) =>
      unwrapApiData(await getTracksPaginated(pageSize, pageParam, signal)),
    initialPageParam: 0,
    getNextPageParam: lastPage =>
      lastPage.has_more ? lastPage.offset + lastPage.limit : undefined,
    ...INFINITE_LIST_CACHE,
  });
}

export function likedTrackIdsQueryOpts() {
  return queryOptions({
    queryKey: [LIKED_TRACK_IDS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<LikedTrackIdsResponseType>("/api/music/tracks/liked-ids", { signal }),
    staleTime: freshFor(STALE_1M),
  });
}

/**
 * Starts the liked-ids query beside a page that lists tracks, so each row's
 * heart is ready when the page paints instead of a round trip later. Nothing
 * waits on it: a failure leaves the hearts disabled, as before.
 */
export function warmLikedTrackIds(queryClient: QueryClient) {
  void queryClient.query(likedTrackIdsQueryOpts()).catch(noop);
}

export function likedTracksQueryOpts(
  page: number,
  perPage: number = LIKED_TRACKS_PER_PAGE,
) {
  return queryOptions({
    queryKey: [LIKED_TRACKS_KEY, page, perPage],
    queryFn: ({ signal }) =>
      getPage<LikedTracksResponseType>("/api/music/tracks/liked", page, perPage, { signal }),
    staleTime: freshFor(STALE_1M),
  });
}

export function musiciansPaginatedQueryOpts(
  page: number,
  perPage: number = MUSICIANS_PER_PAGE,
) {
  return queryOptions({
    queryKey: [MUSICIANS_PAGINATED_KEY, page, perPage],
    queryFn: ({ signal }) =>
      getPage<MusiciansListResponseType>("/api/music/musicians", page, perPage, { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function musicianDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [MUSICIAN_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<MusicianDetailsResponseType>(`/api/music/musicians/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function musicStatsQueryOpts() {
  return queryOptions({
    queryKey: [MUSIC_STATS_KEY],
    queryFn: ({ signal }) => apiRequest<MusicStatsType>("/api/music/stats", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

// ============================================================================
// Playlists (music + movie)
// ============================================================================

export function playlistsQueryOpts() {
  return queryOptions({
    queryKey: [PLAYLISTS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<PlaylistsListResponseType>("/api/music/playlists", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function playlistDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [PLAYLIST_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<PlaylistDetailResponseType>(`/api/music/playlists/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function playlistTracksInfiniteQueryOpts(
  playlistId: number,
  pageSize = PLAYLIST_TRACKS_PAGE_SIZE,
) {
  return infiniteQueryOptions({
    queryKey: [PLAYLIST_TRACKS_KEY, playlistId, pageSize],
    queryFn: async ({ pageParam, signal }) =>
      unwrapApiData(
        await getOffsetPage<PlaylistTracksResponseType>(
          `/api/music/playlists/${playlistId}/tracks`, pageSize, pageParam, signal,
        ),
      ),
    initialPageParam: 0,
    getNextPageParam: lastPage =>
      lastPage.has_more ? lastPage.next_offset : undefined,
    enabled: playlistId > 0,
    ...INFINITE_LIST_CACHE,
  });
}

export function moviePlaylistsQueryOpts() {
  return queryOptions({
    queryKey: [MOVIE_PLAYLISTS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<MoviePlaylistsListResponseType>("/api/movies/playlists", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

// The picker in AddToPlaylistDialog reads the library's own playlists list
// under its own key, so it shares the cache with that library's Playlists tab,
// and keeps only what it shows: the name, whether the viewer may add to it,
// and how many items it holds. A failed load selects null, so the picker can
// tell it from a library with no playlists.
export function playlistPickerQueryOpts(kind: PlaylistKind) {
  return queryOptions({
    queryKey: [kind === "music" ? PLAYLISTS_KEY : MOVIE_PLAYLISTS_KEY],
    queryFn: ({
      signal,
    }): Promise<
      | ApiResponseType<PlaylistsListResponseType>
      | ApiResponseType<MoviePlaylistsListResponseType>
    > =>
      kind === "music"
        ? apiRequest<PlaylistsListResponseType>("/api/music/playlists", { signal })
        : apiRequest<MoviePlaylistsListResponseType>("/api/movies/playlists", { signal }),
    select: (data): PlaylistPickerRow[] | null =>
      data.error ? null : data.data.playlists.map(toPlaylistPickerRow),
    staleTime: freshFor(STALE_LIST),
  });
}

function toPlaylistPickerRow(
  playlist: PlaylistSummaryType | MoviePlaylistSummaryType,
): PlaylistPickerRow {
  return {
    id: playlist.id,
    name: playlist.name,
    can_edit: playlist.can_edit,
    item_count:
      "movie_count" in playlist ? playlist.movie_count : playlist.track_count,
  };
}

export function moviePlaylistDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [MOVIE_PLAYLIST_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<MoviePlaylistDetailResponseType>(`/api/movies/playlists/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function moviePlaylistMoviesQueryOpts(
  playlistId: number,
  page: number,
  perPage: number = MOVIES_PER_PAGE,
  sort: SortOrder = "asc",
) {
  return queryOptions({
    queryKey: [MOVIE_PLAYLIST_MOVIES_KEY, playlistId, page, perPage, sort],
    queryFn: ({ signal }) =>
      getPage<MoviesLibraryPaginatedDataType>(
        `/api/movies/playlists/${playlistId}/movies`, page, perPage, { sort, signal },
      ),
    enabled: playlistId > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

// ============================================================================
// People (cast and crew, with their credits in the libraries)
// ============================================================================

export function personQueryOpts(id: number) {
  return queryOptions({
    queryKey: [PERSON_KEY, id],
    queryFn: ({ signal }) => apiRequest<PersonData>(`/api/people/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_CATALOG),
  });
}

// ============================================================================
// Settings
// ============================================================================

export function settingsQueryOpts() {
  return queryOptions({
    queryKey: [SETTINGS_KEY],
    queryFn: ({ signal }) => apiRequest<SettingsType>("/api/settings", { signal }),
    staleTime: freshFor(STALE_CATALOG),
    gcTime: GC_LONG,
  });
}

export function generalSettingsQueryOpts() {
  return queryOptions({
    queryKey: [GENERAL_SETTINGS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<GeneralSettingsResponseType>("/api/settings/general", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

// Server-owned playback data (transcode catalog + admin settings). Per-device
// preferences are not fetched -- see src/lib/playback-preferences.ts.
export function playbackSettingsQueryOpts() {
  return queryOptions({
    queryKey: [PLAYBACK_SETTINGS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<PlaybackSettingsResponseType>("/api/settings/playback", { signal }),
    staleTime: freshFor(STALE_CATALOG),
    gcTime: GC_LONG,
  });
}

/** The settings a playbackSettingsQueryOpts result carries; null while loading or after a failure. */
export function playbackSettingsFromResponse(
  res: ApiResponseType<PlaybackSettingsResponseType> | undefined,
): PlaybackSettingsType | null {
  return res?.error === false ? (res.data?.settings ?? null) : null;
}

// ============================================================================
// Admin
// ============================================================================

export function adminUsersQueryOpts() {
  return queryOptions({
    queryKey: [ADMIN_USERS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<{ users: AdminUserType[] }>("/api/admin/users", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

// ============================================================================
// Search (FTS5-backed). All factories disable themselves for empty queries so
// the loader/component can call them unconditionally.
// ============================================================================

export function searchAllQueryOpts(q: string) {
  const trimmed = q.trim();
  return queryOptions({
    queryKey: [SEARCH_ALL_KEY, trimmed],
    queryFn: ({ signal }) =>
      apiRequest<SearchAllResponseType>(withQuery("/api/search", { q: trimmed }), { signal }),
    enabled: trimmed.length > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

export function searchCategoryQueryOpts<K extends PagedSearchTab>(
  kind: K,
  q: string,
  page: number,
  perPage: number = SEARCH_PER_PAGE,
) {
  const trimmed = q.trim();
  return queryOptions({
    queryKey: [SEARCH_CATEGORY_KEYS[kind], trimmed, page, perPage],
    queryFn: ({ signal }) =>
      getPage<SearchCategoryData[K]>(`/api/search/${kind}`, page, perPage, {
        params: { q: trimmed },
        signal,
      }),
    enabled: trimmed.length > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

// ============================================================================
// Watch rooms
// ============================================================================

export function watchRoomsQueryOpts() {
  return queryOptions({
    queryKey: [WATCH_ROOMS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<{ rooms: WatchRoomType[] }>("/api/watch-rooms", { signal }),
    staleTime: freshFor(STALE_30S),
  });
}

export function watchRoomQueryOpts(id: number) {
  return queryOptions({
    queryKey: [WATCH_ROOM_KEY, id],
    // A refetch that fails for a moment (a window focus while the server
    // restarts) keeps the room it already has: cached as data, the failure
    // tore down a room in progress, and the members updates written into the
    // cache had no room to land in. Only the server saying the room is gone
    // or not this viewer's (404, 403) replaces it.
    queryFn: async ({ signal, client, queryKey }) => {
      const res = await getWatchRoom(id, signal);
      if (!res.error || res.status === 403 || res.status === 404) return res;
      const cached =
        client.getQueryData<Awaited<ReturnType<typeof getWatchRoom>>>(queryKey);
      return cached && !cached.error ? cached : res;
    },
    enabled: id > 0,
    staleTime: freshFor(STALE_30S),
  });
}

/**
 * Drops a closed watch room from the cache: out of the rooms list at once,
 * then its own entry, so the room's loader can never serve it again. The
 * room's page observes that entry, and removing it there makes the page
 * refetch the deleted room, so `leaveRoomPage` (when the page is open) runs
 * in between.
 */
export async function forgetWatchRoom(
  queryClient: QueryClient,
  roomId: number,
  leaveRoomPage?: () => unknown,
) {
  const roomsKey = watchRoomsQueryOpts().queryKey;
  const rooms = queryClient.getQueryData(roomsKey);
  if (rooms?.error === false) {
    queryClient.setQueryData(roomsKey, {
      ...rooms,
      data: {
        ...rooms.data,
        rooms: rooms.data.rooms.filter(room => room.id !== roomId),
      },
    });
  }
  void queryClient.invalidateQueries({ queryKey: roomsKey });

  try {
    await leaveRoomPage?.();
  } finally {
    queryClient.removeQueries({
      queryKey: watchRoomQueryOpts(roomId).queryKey,
      exact: true,
    });
  }
}

/**
 * Writes a room's new member list into its cached detail and its row in the
 * rooms list, after the owner changed it (here or on another device).
 */
export function setWatchRoomMembers(
  queryClient: QueryClient,
  roomId: number,
  members: WatchRoomMemberType[],
) {
  const roomKey = watchRoomQueryOpts(roomId).queryKey;
  const room = queryClient.getQueryData(roomKey);
  if (room?.error === false) {
    queryClient.setQueryData(roomKey, {
      ...room,
      data: { ...room.data, room: { ...room.data.room, members } },
    });
  }

  const roomsKey = watchRoomsQueryOpts().queryKey;
  const rooms = queryClient.getQueryData(roomsKey);
  if (rooms?.error === false) {
    queryClient.setQueryData(roomsKey, {
      ...rooms,
      data: {
        ...rooms.data,
        rooms: rooms.data.rooms.map(item =>
          item.id === roomId ? { ...item, members } : item,
        ),
      },
    });
  }
}

export function watchRoomInviteUsersQueryOpts(enabled: boolean = true) {
  return queryOptions({
    queryKey: [WATCH_ROOM_INVITE_USERS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<WatchRoomInviteUsersResponseType>("/api/users", { signal }),
    enabled,
    staleTime: freshFor(STALE_30S),
  });
}

// ============================================================================
// Library scan status: one report per library in one response. Unlike the
// queries above this throws a failure envelope (ApiFailureError), so a failed
// poll is a query error that keeps the last reports on screen rather than
// cached data that replaces them.
// ============================================================================

export const scanStatusQueryOpts = () =>
  queryOptions({
    queryKey: [SCAN_STATUS_KEY],
    queryFn: async ({ signal }) =>
      unwrapApiData(await apiRequest<ScanStatuses>("/api/settings/scan", { signal })),
    retry: false,
  });
