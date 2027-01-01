import { infiniteQueryOptions, noop, queryOptions, replaceEqualDeep } from "@tanstack/react-query";
import type { InfiniteData, QueryClient } from "@tanstack/react-query";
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
import { watchRoomSettingsOf, withNewestWatchRoomSettings } from "@/lib/watch-room";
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
import type { PagedSearchTab, SearchAllResponseType, SearchCategoryData } from "@/types/search";
import type {
  WatchRoomInviteUsersResponseType,
  WatchRoomMemberType,
  WatchRoomSettingsType,
  WatchRoomDetailType,
  WatchRoomStreamType,
  WatchRoomType,
} from "@/types/watch-rooms";
import type { PersonData } from "@/types/people";
import { ApiFailureError, unwrapApiData } from "@/lib/is-api-failure";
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
import { isSessionEnding, startsOverFor } from "@/lib/session";

/** A GET that caches its envelope, fresh for `staleMs` (a failure for 10 s). */
function apiQuery<T extends Record<string, unknown>>(
  queryKey: readonly unknown[],
  path: string,
  staleMs: number,
  rest?: { enabled?: boolean; gcTime?: number; refetchInterval?: number },
) {
  return queryOptions({
    queryKey,
    queryFn: ({ signal }) => apiRequest<T>(path, { signal }),
    staleTime: freshFor(staleMs),
    ...rest,
  });
}

type AuthUserResponse = ApiResponseType<{ user: AuthUser }>;

/**
 * Only a 401 says nobody is signed in. Any other failure is thrown once a user
 * is known, which keeps that user in the cache, unless the session is on its
 * way out. It runs offline too: a paused check would hold the page it guards
 * without a word.
 */
export function authUserQueryOpts() {
  return queryOptions({
    queryKey: [AUTH_USER_KEY],
    queryFn: async ({ client, queryKey, signal }): Promise<AuthUserResponse> => {
      const res = await apiRequest<{ user: AuthUser }>("/api/auth/user", { signal });
      const known =
        !isSessionEnding() && authUserFrom(client.getQueryData<AuthUserResponse>(queryKey));
      if (res.error && res.status !== 401 && known) throw new ApiFailureError(res);
      // Kept out of the cache, where the first user's page would show the new
      // one. No answer for whoever waits: it all belongs to the first user.
      if (startsOverFor(authUserFrom(res)?.id)) return new Promise(() => {});
      return res;
    },
    staleTime: freshFor(STALE_1M),
    retry: false,
    networkMode: "always",
    // Off by default for a query that runs offline.
    refetchOnReconnect: true,
  });
}

/** The server's answer about the session, for the login page and the guard. */
export async function askSession(queryClient: QueryClient): Promise<AuthUserResponse> {
  try {
    return await queryClient.query({ ...authUserQueryOpts(), staleTime: 0 });
  } catch (error) {
    if (error instanceof ApiFailureError) return error.failure;
    throw error;
  }
}

/**
 * The session check of `requireSession`. Cached for a minute (STALE_1M) so
 * navigations do not wait on the session; past that the server check fails
 * first and shows the load error before an unloadable chunk. A failure is always
 * asked again.
 *
 * `inPage`: the page is open and its chunk loaded, so the last answer will do
 * while the server is asked. A wait would let the router hide the page, and
 * focus would be lost with it. The shell hears a 401 by itself
 * (`onSessionExpired`).
 */
export async function signedInUser(queryClient: QueryClient, { inPage = false } = {}) {
  const options = authUserQueryOpts();
  const query = queryClient.getQueryCache().find<AuthUserResponse>({
      queryKey: options.queryKey,
      exact: true,
    });
  const cached = query?.state.data;
  const fresh = cached?.error === false && !query?.isStaleByTime(STALE_1M);
  if (fresh) return cached;
  // Read before asking. After a failed check the next navigation waits.
  const failed = query?.state.status === "error";
  const answer = askSession(queryClient);
  if (!inPage || cached?.error !== false || failed) return answer;
  void answer.catch(noop);
  return cached;
}

export function authUserFrom(res: AuthUserResponse | undefined): AuthUser | null {
  return res?.error === false ? (res.data?.user ?? null) : null;
}

/** The admin user list shows the same row, so it goes stale too. */
export function setSignedInUser(queryClient: QueryClient, user: AuthUser) {
  if (startsOverFor(user.id)) return;
  queryClient.setQueryData(authUserQueryOpts().queryKey, { error: false, data: { user } });
  void queryClient.invalidateQueries({ queryKey: adminUsersQueryOpts().queryKey });
}

/** Always refetched and never kept, so a stale PIN is never shown. */
export function userPinQueryOpts() {
  return queryOptions({
    queryKey: [USER_PIN_KEY],
    queryFn: ({ signal }) => apiRequest<{ pin: string | null }>("/api/user/pin", { signal }),
    staleTime: 0,
    gcTime: 0,
  });
}

export function trailerPreferencesQueryOpts() {
  return apiQuery<TrailerPreferencesData>(
    [TRAILER_PREFERENCES_KEY], "/api/user/preferences/trailers", STALE_CATALOG, { gcTime: GC_LONG },
  );
}

export function devicesQueryOpts() {
  return apiQuery<DevicesListResponseType>([DEVICES_KEY], "/api/devices", STALE_30S);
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
  void queryClient.invalidateQueries({ queryKey: notificationsQueryOpts().queryKey });
  void queryClient.invalidateQueries({ queryKey: unreadNotificationCountQueryOpts().queryKey });
}

export function unreadNotificationCountQueryOpts() {
  return apiQuery<UnreadNotificationCountResponseType>(
    [NOTIFICATIONS_UNREAD_COUNT_KEY],
    "/api/notifications/unread-count",
    STALE_30S,
    { refetchInterval: 30_000 },
  );
}

export function latestMoviesQueryOpts() {
  return apiQuery<{ movies: LatestMovieType[] }>(
    [LATEST_MOVIES_KEY], "/api/movies/latest", STALE_CATALOG, { gcTime: GC_LONG },
  );
}

export function latestShowsQueryOpts() {
  return apiQuery<LatestShowsDataType>(
    [LATEST_SHOWS_KEY], "/api/shows/latest", STALE_CATALOG, { gcTime: GC_LONG },
  );
}

export function latestAlbumsQueryOpts() {
  return apiQuery<LatestAlbumsResponseType>(
    [LATEST_ALBUMS_KEY], "/api/music/albums/latest", STALE_CATALOG, { gcTime: GC_LONG },
  );
}

export function continueWatchingQueryOpts() {
  return apiQuery<ContinueWatchingDataType>(
    [CONTINUE_WATCHING_KEY], "/api/continue-watching", STALE_30S,
  );
}

export function inTheatersQueryOpts() {
  return apiQuery<{ movies: TheaterMovieType[] }>(
    [MOVIES_IN_THEATERS_KEY], "/api/tmdb/movies/in-theaters", STALE_THEATERS, { gcTime: GC_LONG },
  );
}

// A TMDB in-theater movie, not a library one.
export function movieDetailsQueryOpts(id: number) {
  return apiQuery<{ movie: MovieDetailsType }>(
    [MOVIE_DETAILS_KEY, id],
    `/api/tmdb/movies/${id}`,
    STALE_CATALOG,
    { enabled: id > 0, gcTime: GC_LONG },
  );
}

export function tmdbStatusQueryOpts() {
  return apiQuery<TmdbStatusType>([TMDB_STATUS_KEY], "/api/tmdb/status", STALE_CATALOG);
}

export function albumSearchStatusQueryOpts() {
  return apiQuery<AlbumSearchStatusType>(
    [ALBUM_SEARCH_STATUS_KEY], "/api/music/album-search/status", STALE_CATALOG,
  );
}

export function spotifyStatusQueryOpts() {
  return apiQuery<SpotifyStatusType>([SPOTIFY_STATUS_KEY], "/api/spotify/status", STALE_CATALOG);
}

export function libraryMovieDetailsQueryOpts(id: number) {
  return apiQuery<LibraryMovieDetailsResponse>(
    [LIBRARY_MOVIE_DETAILS_KEY, id], `/api/movies/details/${id}`, STALE_LIST, { enabled: id > 0 },
  );
}

export function movieTechnicalDetailsQueryOpts(id: number) {
  return apiQuery<MovieTechnicalDetailsResponse>(
    [MOVIE_TECHNICAL_DETAILS_KEY, id],
    `/api/movies/${id}/technical-details`,
    STALE_TECH,
    { enabled: id > 0, gcTime: GC_LONG },
  );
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
  return apiQuery<MovieGenresDataType>([MOVIES_GENRES_KEY], "/api/movies/genres", STALE_LIST);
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
  return apiQuery<MoviesStatsDataType>([MOVIES_STATS_KEY], "/api/movies/stats", STALE_LIST);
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
  return apiQuery<{ is_liked: boolean }>(
    [MOVIE_LIKE_STATUS_KEY, movieId],
    `/api/movies/${movieId}/like-status`,
    STALE_1M,
    { enabled: movieId > 0 },
  );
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
  return apiQuery<ShowDetailsDataType>(
    [SHOW_DETAILS_KEY, id], `/api/shows/details/${id}`, STALE_LIST, { enabled: id > 0 },
  );
}

// Not embedded in the details: episodes carry the reader's progress, so the
// details would turn per-user. Specials are season zero, hence >= 0.
export function showSeasonEpisodesQueryOpts(showId: number, seasonNumber: number) {
  return apiQuery<ShowSeasonEpisodesDataType>(
    [SHOW_SEASON_EPISODES_KEY, showId, seasonNumber],
    `/api/shows/${showId}/seasons/${seasonNumber}/episodes`,
    STALE_LIST,
    { enabled: showId > 0 && seasonNumber >= 0 },
  );
}

/** Admin only: every episode TMDB lists for the episode's show. */
export function showEpisodeTmdbCandidatesQueryOpts(episodeId: number) {
  return apiQuery<ShowEpisodeTmdbCandidatesDataType>(
    [EPISODE_TMDB_CANDIDATES_KEY, episodeId],
    `/api/shows/episodes/${episodeId}/tmdb-candidates`,
    STALE_TECH,
    { enabled: episodeId > 0 },
  );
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
  return apiQuery<ShowGenresDataType>([SHOWS_GENRES_KEY], "/api/shows/genres", STALE_LIST);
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
  return apiQuery<ShowsStatsDataType>([SHOWS_STATS_KEY], "/api/shows/stats", STALE_LIST);
}

export function showEpisodeQueryOpts(episodeId: number) {
  return apiQuery<ShowEpisodePlaybackDataType>(
    [EPISODE_KEY, episodeId],
    `/api/shows/episodes/${episodeId}`,
    STALE_LIST,
    { enabled: episodeId > 0 },
  );
}

type PlaybackTechnicalDetailsType =
  | MovieTechnicalDetailsResponse
  | ShowEpisodeTechnicalDetailsDataType;

export function playbackTechnicalFile(data: PlaybackTechnicalDetailsType) {
  return "movie" in data ? data.movie : data.file;
}

/** Shares the movie key, so a details page that fetched it warms the player. */
export function mediaTechnicalDetailsQueryOpts(media: PlaybackMediaRef) {
  return apiQuery<PlaybackTechnicalDetailsType>(
    [media.kind === "movie" ? MOVIE_TECHNICAL_DETAILS_KEY : EPISODE_TECHNICAL_DETAILS_KEY, media.id],
    `${mediaApiBasePath(media)}/technical-details`,
    STALE_TECH,
    { enabled: media.id > 0, gcTime: GC_LONG },
  );
}

export function mediaWatchProgressQueryOpts(media: PlaybackMediaRef) {
  return apiQuery<WatchProgressType>(
    mediaWatchProgressQueryKey(media),
    `${mediaApiBasePath(media)}/watch-progress`,
    STALE_30S,
    { enabled: media.id > 0 },
  );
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
  return apiQuery<AlbumDetailsResponseType>(
    [ALBUM_DETAILS_KEY, id], `/api/music/albums/details/${id}`, STALE_LIST, { enabled: id > 0 },
  );
}

export function albumsPaginatedQueryOpts(page: number, perPage: number = ALBUMS_PER_PAGE) {
  return queryOptions({
    queryKey: [ALBUMS_PAGINATED_KEY, page, perPage],
    queryFn: ({ signal }) =>
      getPage<AlbumsListResponseType>("/api/music/albums", page, perPage, { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

// A refetch replays every page held, so no focus refetch (scans and edits
// invalidate). Pages cannot hold a failure envelope, so they throw instead.
const INFINITE_LIST_CACHE = { staleTime: STALE_LIST, refetchOnWindowFocus: false } as const;

export function tracksInfiniteQueryOpts(pageSize = TRACKS_INFINITE_PAGE_SIZE) {
  return infiniteQueryOptions({
    queryKey: [TRACKS_INFINITE_KEY, pageSize],
    queryFn: async ({ pageParam, signal }) =>
      unwrapApiData(await getTracksPaginated(pageSize, pageParam, signal)),
    initialPageParam: "",
    getNextPageParam: lastPage => lastPage.next_cursor,
    ...INFINITE_LIST_CACHE,
  });
}

export function likedTrackIdsQueryOpts() {
  return apiQuery<LikedTrackIdsResponseType>(
    [LIKED_TRACK_IDS_KEY], "/api/music/tracks/liked-ids", STALE_1M,
  );
}

export function warmLikedTrackIds(queryClient: QueryClient) {
  void queryClient.query(likedTrackIdsQueryOpts()).catch(noop);
}

export function likedTracksQueryOpts(page: number, perPage: number = LIKED_TRACKS_PER_PAGE) {
  return queryOptions({
    queryKey: [LIKED_TRACKS_KEY, page, perPage],
    queryFn: ({ signal }) =>
      getPage<LikedTracksResponseType>("/api/music/tracks/liked", page, perPage, { signal }),
    staleTime: freshFor(STALE_1M),
  });
}

export function musiciansPaginatedQueryOpts(page: number, perPage: number = MUSICIANS_PER_PAGE) {
  return queryOptions({
    queryKey: [MUSICIANS_PAGINATED_KEY, page, perPage],
    queryFn: ({ signal }) =>
      getPage<MusiciansListResponseType>("/api/music/musicians", page, perPage, { signal }),
    staleTime: freshFor(STALE_LIST),
  });
}

export function musicianDetailsQueryOpts(id: number) {
  return apiQuery<MusicianDetailsResponseType>(
    [MUSICIAN_DETAILS_KEY, id], `/api/music/musicians/${id}`, STALE_LIST, { enabled: id > 0 },
  );
}

export function musicStatsQueryOpts() {
  return apiQuery<MusicStatsType>([MUSIC_STATS_KEY], "/api/music/stats", STALE_LIST);
}

export function playlistsQueryOpts() {
  return apiQuery<PlaylistsListResponseType>([PLAYLISTS_KEY], "/api/music/playlists", STALE_LIST);
}

export function playlistDetailsQueryOpts(id: number) {
  return apiQuery<PlaylistDetailResponseType>(
    [PLAYLIST_DETAILS_KEY, id], `/api/music/playlists/${id}`, STALE_LIST, { enabled: id > 0 },
  );
}

type PlaylistTracksPageParam = PlaylistTracksResponseType | null;

// Each restart takes another edit, so this only stops an endless run of them.
const PLAYLIST_TRACKS_MAX_RESTARTS = 9;

// The total too: a track deleted from the library leaves updated_at alone.
function isSamePlaylistRevision(a: PlaylistTracksResponseType, b: PlaylistTracksResponseType) {
  return a.updated_at === b.updated_at && a.total === b.total;
}

function currentPlaylistPages(
  data: InfiniteData<PlaylistTracksResponseType, PlaylistTracksPageParam>,
) {
  const latest = data.pages[data.pages.length - 1];
  const isCurrent = data.pages.map(page => isSamePlaylistRevision(page, latest));
  return {
    pages: data.pages.filter((_, index) => isCurrent[index]),
    pageParams: data.pageParams.filter((_, index) => isCurrent[index]),
  };
}

/**
 * Pages go by offset, so an edit between two of them would skip or repeat
 * tracks. The page that finds the playlist changed holds every row from the
 * start instead, and `select` drops the pages before it.
 */
export function playlistTracksInfiniteQueryOpts(
  playlistId: number,
  pageSize = PLAYLIST_TRACKS_PAGE_SIZE,
) {
  return infiniteQueryOptions({
    queryKey: [PLAYLIST_TRACKS_KEY, playlistId, pageSize],
    queryFn: async ({ pageParam, signal }) => {
      const reached = pageParam?.next_offset ?? 0;
      let previous = pageParam;
      let tracks: PlaylistTracksResponseType["tracks"] = [];
      let restarts = 0;

      while (true) {
        const page: PlaylistTracksResponseType = unwrapApiData(
          await getOffsetPage<PlaylistTracksResponseType>(
            `/api/music/playlists/${playlistId}/tracks`,
            pageSize,
            previous?.next_offset ?? 0,
            signal,
          ),
        );

        if (previous && !isSamePlaylistRevision(previous, page)) {
          if (restarts === PLAYLIST_TRACKS_MAX_RESTARTS) {
            throw new Error("The playlist kept changing while it loaded.");
          }
          restarts += 1;
          previous = null;
          tracks = [];
          continue;
        }

        previous = page;
        tracks = [...tracks, ...page.tracks];
        if (!page.has_more || page.next_offset > reached) return { ...page, tracks };
      }
    },
    initialPageParam: null as PlaylistTracksPageParam,
    getNextPageParam: lastPage => lastPage.has_more ? lastPage : undefined,
    select: currentPlaylistPages,
    enabled: playlistId > 0,
    ...INFINITE_LIST_CACHE,
  });
}

export function moviePlaylistsQueryOpts() {
  return apiQuery<MoviePlaylistsListResponseType>(
    [MOVIE_PLAYLISTS_KEY], "/api/movies/playlists", STALE_LIST,
  );
}

// Shares the library Playlists tab's cache. A failed load selects null, so
// the picker can tell it from a library with no playlists.
export function playlistPickerQueryOpts(kind: PlaylistKind) {
  return queryOptions({
    queryKey: [kind === "music" ? PLAYLISTS_KEY : MOVIE_PLAYLISTS_KEY],
    queryFn: ({ signal }): Promise<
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
    item_count: "movie_count" in playlist ? playlist.movie_count : playlist.track_count,
  };
}

export function moviePlaylistDetailsQueryOpts(id: number) {
  return apiQuery<MoviePlaylistDetailResponseType>(
    [MOVIE_PLAYLIST_DETAILS_KEY, id],
    `/api/movies/playlists/${id}`,
    STALE_LIST,
    { enabled: id > 0 },
  );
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
  return apiQuery<PersonData>(
    [PERSON_KEY, id], `/api/people/${id}`, STALE_CATALOG, { enabled: id > 0 },
  );
}

export function settingsQueryOpts() {
  return apiQuery<SettingsType>(
    [SETTINGS_KEY], "/api/settings", STALE_CATALOG, { gcTime: GC_LONG },
  );
}

export function generalSettingsQueryOpts() {
  return apiQuery<GeneralSettingsResponseType>(
    [GENERAL_SETTINGS_KEY], "/api/settings/general", STALE_LIST,
  );
}

// Per-device preferences live in playback-preferences.ts.
export function playbackSettingsQueryOpts() {
  return apiQuery<PlaybackSettingsResponseType>(
    [PLAYBACK_SETTINGS_KEY], "/api/settings/playback", STALE_CATALOG, { gcTime: GC_LONG },
  );
}

export function playbackSettingsFromResponse(
  res: ApiResponseType<PlaybackSettingsResponseType> | undefined,
): PlaybackSettingsType | null {
  return res?.error === false ? (res.data?.settings ?? null) : null;
}

export function adminUsersQueryOpts() {
  return apiQuery<{ users: AdminUserType[] }>([ADMIN_USERS_KEY], "/api/admin/users", STALE_LIST);
}

// Search factories disable themselves for empty queries.

export function searchAllQueryOpts(q: string) {
  const trimmed = q.trim();
  return apiQuery<SearchAllResponseType>(
    [SEARCH_ALL_KEY, trimmed],
    withQuery("/api/search", { q: trimmed }),
    STALE_LIST,
    { enabled: trimmed.length > 0 },
  );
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
  return apiQuery<{ rooms: WatchRoomType[] }>([WATCH_ROOMS_KEY], "/api/watch-rooms", STALE_30S);
}

type RoomAnswer = Awaited<ReturnType<typeof getWatchRoom>>;

function keepNewestSettings(known: RoomAnswer | undefined, read: RoomAnswer): RoomAnswer {
  if (known?.error !== false || read.error) return read;
  const room = withNewestWatchRoomSettings(known.data.room, read.data.room);
  return { ...read, data: { ...read.data, room } };
}

export function watchRoomQueryOpts(id: number) {
  return queryOptions({
    queryKey: [WATCH_ROOM_KEY, id],
    // A momentary refetch failure keeps the room in progress; only 404/403 from
    // the server replace it.
    queryFn: async ({ signal, client, queryKey }) => {
      const res = await getWatchRoom(id, signal);
      if (!res.error || res.status === 403 || res.status === 404) return res;
      const cached = client.getQueryData<RoomAnswer>(queryKey);
      return cached && !cached.error ? cached : res;
    },
    // A read can be older than a change of the settings that an event brought.
    structuralSharing: (known, read) =>
      replaceEqualDeep(known, keepNewestSettings(known as RoomAnswer, read as RoomAnswer)),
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
      data: { ...rooms.data, rooms: rooms.data.rooms.filter(room => room.id !== roomId) },
    });
  }
  void queryClient.invalidateQueries({ queryKey: roomsKey });

  try {
    await leaveRoomPage?.();
  } finally {
    queryClient.removeQueries({ queryKey: watchRoomQueryOpts(roomId).queryKey, exact: true });
  }
}

/** What is not named with them stays as it was. Null for settings older than the known ones. */
export function setWatchRoomSettings(
  queryClient: QueryClient,
  roomId: number,
  { version, playback_mode, audio_track, subtitle_track }: WatchRoomSettingsType,
  { stream }: Partial<Pick<WatchRoomDetailType, "stream">>,
) {
  const roomKey = watchRoomQueryOpts(roomId).queryKey;
  const cached = queryClient.getQueryData(roomKey);
  if (cached?.error !== false) return null;
  const { room } = cached.data;
  if (version < room.settings_version) return null;
  const changed = withNewestWatchRoomSettings(room, {
    ...room,
    playback_mode,
    audio_track,
    subtitle_track,
    settings_version: version,
    stream: playback_mode === "direct" ? null : stream ?? room.stream,
  });
  queryClient.setQueryData(roomKey, { ...cached, data: { ...cached.data, room: changed } });
  return changed;
}

/** So that the page opened next does not begin with a window that the room has left. */
export function setWatchRoomStream(
  queryClient: QueryClient,
  roomId: number,
  stream: WatchRoomStreamType,
) {
  const cached = queryClient.getQueryData(watchRoomQueryOpts(roomId).queryKey);
  if (cached?.error !== false) return;
  setWatchRoomSettings(queryClient, roomId, watchRoomSettingsOf(cached.data.room), { stream });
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
        rooms: rooms.data.rooms.map(item => item.id === roomId ? { ...item, members } : item),
      },
    });
  }
}

export function watchRoomInviteUsersQueryOpts(enabled: boolean = true) {
  return apiQuery<WatchRoomInviteUsersResponseType>(
    [WATCH_ROOM_INVITE_USERS_KEY], "/api/users", STALE_30S, { enabled },
  );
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
