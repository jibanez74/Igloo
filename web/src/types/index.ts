// Types barrel file - re-exports all types for convenient imports
// Usage: import { TrackType, MovieDetailsType } from "@/types"

// Music library types
export type {
  NullableString,
  NullableInt64,
  NullableFloat64,
} from "./nullable";

export type {
  SimpleAlbumType,
  TrackType,
  ArtistType,
  TrackGenreType,
  AlbumDetailsResponseType,
  TrackListItemType,
  TracksListResponseType,
  LikedTracksResponseType,
  MusicStatsType,
  ShuffleTracksResponseType,
  AlbumsListResponseType,
  LatestAlbumsResponseType,
  TrackLikeToggleResponseType,
  LikedTrackIdsResponseType,
  RecordedPlayResponseType,
  SpotifyStatusType,
  AlbumSearchStatusType,
  AlbumSearchRequest,
  AlbumSearchResultType,
  AlbumSearchResponseType,
  MusicMatchRequest,
  MusicMatchProvider,
  MusicianMatchSearchRequest,
  MusicianMatchResultType,
  MusicianMatchResponseType,
  SpotifyTrackSearchRequest,
  SpotifyTrackSearchResultType,
  SpotifyTrackSearchResponseType,
  SimpleMusicianType,
  MusiciansListResponseType,
  VirtualItem,
  MusicianAlbumType,
  MusicianTrackType,
  MusicianDetailsResponseType,
  // Playlist types
  PlaylistSummaryType,
  PlaylistsListResponseType,
  PlaylistTrackType,
  PlaylistTracksResponseType,
  PlaylistCollaboratorType,
  PlaylistDetailResponseType,
  PlaylistMutationResponseType,
  BulkAddResponseType,
  CreatePlaylistRequest,
  UpdatePlaylistRequest,
} from "./music";

// Home types
export type {
  ContinueWatchingDataType,
  ContinueWatchingItemType,
  ContinueWatchingEpisodeItemType,
} from "./home";

// Movie types
export type {
  LatestMovieType,
  CrewMemberType,
  TheaterMovieType,
  MovieDetailsType,
  LibraryMovieDetailsMovieType,
  LibraryMovieDetailsResponse,
  LibraryMovieCastType,
  LibraryMovieCrewType,
  LibraryMovieGenreType,
  LibraryMovieProductionCompanyType,
  LibraryMovieExtraVideoType,
  MediaCapabilityBadge,
  MovieTechnicalDetailsResponse,
  TmdbSearchResultType,
  VideoStreamType,
  AudioStreamType,
  SubtitleType,
  ChapterType,
  MoviesLibraryListItemType,
  MoviesLibraryPaginatedDataType,
  MoviesStatsDataType,
  MovieGenreWithCountType,
  MovieGenresDataType,
  MoviePlaylistRowType,
  MoviePlaylistSummaryType,
  MoviePlaylistsListResponseType,
  MoviePlaylistDetailResponseType,
  CreateMoviePlaylistRequest,
  UpdateMoviePlaylistRequest,
  AddMoviesToPlaylistRequest,
  TmdbStatusType,
  TmdbSearchMoviesRequest,
  UpdateMovieMetadataRequest,
} from "./movies";

// TV show types
export type {
  LatestShowType,
  LatestShowsDataType,
  ShowDetailsDataType,
  ShowSeasonEpisodesDataType,
  ShowSeasonSummaryType,
  ShowEpisodePlaybackDataType,
  ShowEpisodeTechnicalDetailsDataType,
  ShowEpisodeType,
  ShowCrewCreditType,
  ShowPersonType,
  ShowNetworkType,
  ShowProductionCompanyType,
  ShowLibraryItemType,
  ShowsLibraryDataType,
  ShowsStatsDataType,
  ShowGenreWithCountType,
  ShowGenresDataType,
} from "./shows";

// Audio player types
export type {
  AlbumInfoType,
  AudioPlayerQueueState,
  AudioPlayerActions,
  AudioPlayerNowPlaying,
  PlayableTrackData,
} from "./audio-player";

// API types
export type {
  ApiSuccessType,
  ApiFailureType,
  ApiResponseType,
  SortOrder,
} from "./api";

// User types
export type { AuthUser, AdminUserType, UserSummaryType } from "./user";

export type {
  DeviceType,
  DevicesListResponseType,
  QuickConnectLookupType,
} from "./devices";

// Notification types
export type {
  NotificationTitle,
  CreateNotificationRequest,
  CreateNotificationResponseType,
  NotificationListItemType,
  NotificationsListResponseType,
  UnreadNotificationCountResponseType,
} from "./notifications";

// Settings types
export type {
  GeneralSettingsResponseType,
  GeneralSettingsType,
  HardwareAccelerationDevice,
  PlaybackProfileType,
  PlaybackSettingsResponseType,
  PlaybackSettingsType,
  SettingsType,
  UpdateGeneralSettingsRequest,
  UpdateGeneralSettingsResponseType,
  UpdateLibrarySettingsRequest,
  UpdateLibrarySettingsResponseType,
  UpdatePlaybackSettingsRequest,
} from "./settings";

// Playback types
export type {
  DevicePlaybackPreferences,
  PlaybackStatus,
  PlaybackMediaKind,
  PlaybackMediaRef,
  PlaybackVideoStreamType,
  PlaybackAudioStreamType,
  PlaybackSubtitleType,
  PlaybackChapterType,
  WatchProgressType,
  PlaybackSettings,
  StreamModeId,
  TrailerPreferencesData,
  UpdateTrailerPreferencesRequest,
  TrailerSource,
  PrerollTrailer,
  MoviePrerollData,
} from "./playback";

// Search types
export type {
  PagedSearchTab,
  SearchAllResponseType,
  SearchCategoryData,
  SearchMoviesResponseType,
  SearchShowsResponseType,
  SearchAlbumsResponseType,
  SearchMusiciansResponseType,
  SearchTracksResponseType,
  SearchTab,
} from "./search";

export type { TrackItemVariant } from "./music";

// Watch room types
export type {
  WatchRoomMemberType,
  WatchRoomType,
  WatchRoomDetailType,
  WatchRoomInviteUsersResponseType,
  CreateWatchRoomRequestType,
  CreateWatchRoomResponseType,
  UpdateWatchRoomMembersRequestType,
  LeaveWatchRoomResponseType,
  WatchRoomResponseType,
  JoinWatchRoomResponseType,
  WatchRoomPlaybackStateType,
  WatchRoomServerEventType,
} from "./watch-rooms";
