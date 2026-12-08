import type { components } from "./openapi.gen";

type Schema = components["schemas"];

// Never alias an envelope: JsonSuccess.data's index signature disables
// property checking.
export type SearchAllResponseType = Schema["SearchAllData"];
export type SearchMoviesResponseType = Schema["MovieSearchData"];
export type SearchShowsResponseType = Schema["ShowSearchData"];
export type SearchAlbumsResponseType = Schema["AlbumSearchData"];
export type SearchMusiciansResponseType = Schema["MusicianSearchData"];
export type SearchTracksResponseType = Schema["TrackSearchData"];

export type SearchTab =
  | "all"
  | "movies"
  | "shows"
  | "albums"
  | "musicians"
  | "tracks";

export type PagedSearchTab = Exclude<SearchTab, "all">;

export type SearchCategoryData = {
  movies: SearchMoviesResponseType;
  shows: SearchShowsResponseType;
  albums: SearchAlbumsResponseType;
  musicians: SearchMusiciansResponseType;
  tracks: SearchTracksResponseType;
};
