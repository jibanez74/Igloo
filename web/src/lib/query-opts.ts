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
  ScanStatuses,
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
  ShowEpisodeTmdbCandidatesDataType,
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
  EPISODE_TMDB_CANDIDATES_KEY,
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
import { isSessionEnding } from "@/lib/session";

/** `revalidate` for the login page and the guard without a signed-in user. */
export function authUserQueryOpts(options?: { revalidate?: boolean }) {
  return queryOptions({
    queryKey: [AUTH_USER_KEY],
    queryFn: ({ signal }) => apiRequest<{ user: AuthUser }>("/api/auth/user", { signal }),
    staleTime: options?.revalidate ? 0 : freshFor(STALE_1M),
  });
}

/**
 * The `_auth` guard's session check. Cached for a minute (STALE_1M) so
 * navigations do not wait on the session; past that the server check fails
 * first and shows AppLoadError before an unloadable chunk. A failure is always
 * asked again, and a session that is ending always asks: if the way to /login
 * is superseded, the cached user would keep the shell while the expiry handler
 * ignores 401s.
 */
export async function signedInUser(queryClient: QueryClient) {
  const options = authUserQueryOpts();
  const query = queryClient
    .getQueryCache()
    .find<ApiResponseType<{ user: AuthUser }>>({
      queryKey: options.queryKey,
      exact: true,
    });
  const cached = query?.state.data;
  if (
    cached?.error === false &&
    !query?.isStaleByTime(STALE_1M) &&
    !isSessionEnding()
  ) {
    return cached;
  }
  return queryClient.query(authUserQueryOpts({ revalidate: true }));
}

export function authUserFrom(
  res: ApiResponseType<{ user: AuthUser }> | undefined,
): AuthUser | null {
  return res?.error === false ? (res.data?.user ?? null) : null;
}

/** The admin user list shows the same row, so it goes stale too. */
export function setSignedInUser(queryClient: QueryClient, user: AuthUser) {
  queryClient.setQueryData(authUserQueryOpts().queryKey, {
    error: false,
    data: { user },
  });
  void queryClient.invalidateQueries({
    queryKey: adminUsersQueryOpts().queryKey,
  });
}

/** Always refetched and never kept, so a stale PIN is never shown. */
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

export function devicesQueryOpts() {
  return queryOptions({
    queryKey: [DEVICES_KEY],
    queryFn: ({ signal }) =>
      apiRequest<DevicesListResponseType>("/api/devices", { signal }),
    staleTime: freshFor(STALE_30S),
  });
}

export function notificationsQueryOpts() {
  return queryOptions({
    queryKey: [NOTIFICATIONS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<NotificationsListResponseType>("/api/notifications", { signal }),
    staleTime: 0,
  });
}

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
    refetchInterval: 30_000,
  });
}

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

// A TMDB in-theater movie, not a library one.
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
 * Never retried (a failure means "no trailers"), static while the play lasts
 * so nothing swaps the queue mid-trailer, never kept so each play draws anew.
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

export function showDetailsQueryOpts(id: number) {
  return queryOptions({
    queryKey: [SHOW_DETAILS_KEY, id],
    queryFn: ({ signal }) =>
      apiRequest<ShowDetailsDataType>(`/api/shows/details/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_LIST),
  });
}

// Not embedded in the details: episodes carry the reader's progress, so the
// details would turn per-user. Specials are season zero, hence >= 0.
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

/** Admin only: every episode TMDB lists for the episode's show. */
export function showEpisodeTmdbCandidatesQueryOpts(episodeId: number) {
  return queryOptions({
    queryKey: [EPISODE_TMDB_CANDIDATES_KEY, episodeId],
    queryFn: ({ signal }) =>
      apiRequest<ShowEpisodeTmdbCandidatesDataType>(
        `/api/shows/episodes/${episodeId}/tmdb-candidates`, { signal },
      ),
    enabled: episodeId > 0,
    staleTime: freshFor(STALE_TECH),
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

type PlaybackTechnicalDetailsType =
  | MovieTechnicalDetailsResponse
  | ShowEpisodeTechnicalDetailsDataType;

export function playbackTechnicalFile(data: PlaybackTechnicalDetailsType) {
  return "movie" in data ? data.movie : data.file;
}

/** Shares the movie key, so a details page that fetched it warms the player. */
export function mediaTechnicalDetailsQueryOpts(media: PlaybackMediaRef) {
  return queryOptions<ApiResponseType<PlaybackTechnicalDetailsType>>({
    queryKey:
      media.kind === "movie"
        ? [MOVIE_TECHNICAL_DETAILS_KEY, media.id]
        : [EPISODE_TECHNICAL_DETAILS_KEY, media.id],
    queryFn: ({ signal }) =>
      apiRequest<PlaybackTechnicalDetailsType>(
        `${mediaApiBasePath(media)}/technical-details`,
        { signal },
      ),
    enabled: media.id > 0,
    staleTime: freshFor(STALE_TECH),
    gcTime: GC_LONG,
  });
}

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

// A refetch replays every page held, so no focus refetch (scans and edits
// invalidate). Pages cannot hold a failure envelope, so they throw instead.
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

// Shares the library Playlists tab's cache. A failed load selects null, so
// the picker can tell it from a library with no playlists.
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

export function personQueryOpts(id: number) {
  return queryOptions({
    queryKey: [PERSON_KEY, id],
    queryFn: ({ signal }) => apiRequest<PersonData>(`/api/people/${id}`, { signal }),
    enabled: id > 0,
    staleTime: freshFor(STALE_CATALOG),
  });
}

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

// Per-device preferences live in playback-preferences.ts.
export function playbackSettingsQueryOpts() {
  return queryOptions({
    queryKey: [PLAYBACK_SETTINGS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<PlaybackSettingsResponseType>("/api/settings/playback", { signal }),
    staleTime: freshFor(STALE_CATALOG),
    gcTime: GC_LONG,
  });
}

export function playbackSettingsFromResponse(
  res: ApiResponseType<PlaybackSettingsResponseType> | undefined,
): PlaybackSettingsType | null {
  return res?.error === false ? (res.data?.settings ?? null) : null;
}

export function adminUsersQueryOpts() {
  return queryOptions({
    queryKey: [ADMIN_USERS_KEY],
    queryFn: ({ signal }) =>
      apiRequest<{ users: AdminUserType[] }>("/api/admin/users", { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

// Search factories disable themselves for empty queries.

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
    // A momentary refetch failure keeps the room in progress; only 404/403 from
    // the server replace it.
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
 * Out of the rooms list first, then its own entry; `leaveRoomPage` runs in
 * between, since removing the entry makes an open page refetch the room.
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

// Throws the failure envelope, so a failed poll keeps the last reports on
// screen instead of replacing them.

export const scanStatusQueryOpts = () =>
  queryOptions({
    queryKey: [SCAN_STATUS_KEY],
    queryFn: async ({ signal }) =>
      unwrapApiData(await apiRequest<ScanStatuses>("/api/settings/scan", { signal })),
    retry: false,
  });
