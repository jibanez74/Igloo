import type { components } from "./openapi.gen";

export type LatestMovieType = components["schemas"]["LatestMovie"];

export type MoviesLibraryListItemType = components["schemas"]["MovieLibraryItem"];

export type MoviesLibraryPaginatedDataType =
  components["schemas"]["MoviesLibraryData"];

export type MoviesStatsDataType = components["schemas"]["MoviesStatsData"];

export type MovieGenreWithCountType =
  components["schemas"]["MovieGenreWithCount"];

export type MovieGenresDataType = components["schemas"]["MovieGenresData"];

export type MoviePlaylistRowType = components["schemas"]["MoviePlaylist"];

export type MoviePlaylistSummaryType =
  components["schemas"]["MoviePlaylistSummary"];

export type MoviePlaylistsListResponseType =
  components["schemas"]["MoviePlaylistsData"];

export type MoviePlaylistDetailResponseType =
  components["schemas"]["MoviePlaylistDetailData"];

export type CreateMoviePlaylistRequest =
  components["schemas"]["CreateMoviePlaylistRequest"];

export type UpdateMoviePlaylistRequest =
  components["schemas"]["UpdateMoviePlaylistRequest"];

export type AddMoviesToPlaylistRequest =
  components["schemas"]["AddMoviesRequest"];

export type MovieDetailsType = components["schemas"]["TmdbMovie"];
export type CrewMemberType = NonNullable<
  MovieDetailsType["credits"]["crew"]
>[number];
export type TheaterMovieType = components["schemas"]["TheaterMovie"];

export type LibraryMovieDetailsMovieType = components["schemas"]["Movie"];

export type LibraryMovieCrewType = components["schemas"]["MovieCrewCredit"];

export type LibraryMovieProductionCompanyType =
  components["schemas"]["MovieProductionCompany"];

export type LibraryMovieDetailsResponse =
  components["schemas"]["MovieDetailsData"];

export type MovieTechnicalDetailsResponse =
  components["schemas"]["MovieTechnicalDetailsData"];

export type VideoStreamType = components["schemas"]["VideoStream"];

export type AudioStreamType = components["schemas"]["AudioStream"];

export type SubtitleType = components["schemas"]["Subtitle"];

export type MediaCapabilityBadge = {
  label: string;
  description: string;
};

export type ChapterType = components["schemas"]["Chapter"];

export type TmdbSearchResultType = components["schemas"]["TmdbSearchResult"];

export type TmdbSearchMoviesRequest =
  components["schemas"]["TmdbSearchMoviesRequest"];

export type TmdbStatusType = components["schemas"]["TmdbStatusData"];

export type UpdateMovieMetadataRequest =
  components["schemas"]["UpdateMovieMetadataRequest"];
