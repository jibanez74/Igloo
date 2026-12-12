import type { components } from "./openapi.gen";

type Schema = components["schemas"];

export type LatestShowType = Schema["LatestShow"];

export type LatestShowsDataType = Schema["LatestShowsData"];

// Never alias an envelope: JsonSuccess.data's index signature disables
// property checking.
export type ShowDetailsDataType = Schema["ShowDetailsData"];

export type ShowSeasonEpisodesDataType = Schema["ShowSeasonEpisodesData"];

export type ShowSeasonSummaryType = Schema["ShowSeasonSummary"];
export type ShowEpisodeType = Schema["ShowEpisode"];

export type ShowEpisodePlaybackDataType = Schema["ShowEpisodePlaybackData"];
export type ShowEpisodeUpNextType = Schema["ShowEpisodeUpNext"];

export type ShowEpisodeTechnicalDetailsDataType =
  Schema["ShowEpisodeTechnicalDetailsData"];
export type ShowEpisodeTmdbCandidatesDataType =
  Schema["ShowEpisodeTmdbCandidatesData"];
export type MatchShowEpisodeRequest = Schema["MatchShowEpisodeRequest"];
export type ShowCrewCreditType = Schema["ShowCrewCredit"];
export type ShowPersonType = Schema["ShowPerson"];
export type ShowNetworkType = Schema["ShowNetwork"];
export type ShowProductionCompanyType = Schema["ShowProductionCompany"];

// A structural superset of LatestShow, so ShowCard renders both.
export type ShowLibraryItemType = Schema["ShowLibraryItem"];
export type ShowsLibraryDataType = Schema["ShowsLibraryData"];

export type ShowsStatsDataType = Schema["ShowsStatsData"];

export type ShowGenreWithCountType = Schema["ShowGenreWithCount"];
export type ShowGenresDataType = Schema["ShowGenresData"];
