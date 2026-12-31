import { personReturnTo } from "@/lib/person-profile";
import { STREAM_MODE_IDS, SUBTITLE_OFF_VALUE } from "@/lib/constants";
import { getSafeRedirect } from "@/lib/redirect-utils";
import {
  choiceParam,
  isIndex,
  isPosition,
  isPositiveInt,
  looseNumberParam,
  numberParam,
  searchSchema,
  textParam,
  type SearchOf,
} from "@/lib/search-schema";
import type { PlaybackSettings } from "@/types/playback";

const pageParam = numberParam(isPositiveInt, 1);
const optionalId = numberParam(isPositiveInt, undefined);
const sortParam = choiceParam(["asc", "desc"], "asc");
const redirectTarget = (url: string) => getSafeRedirect(url, "/");
const subtitleIndex = looseNumberParam(isIndex, undefined);

export const loginSearchSchema = searchSchema({ redirect: textParam("/", redirectTarget) });

// A hand-edited link opens the "No Trailer Available" state, not an error.
export const trailerSearchSchema = searchSchema({
  mediaType: choiceParam(["movie", "tv"], undefined),
  tmdbId: looseNumberParam(isPositiveInt, undefined),
  videoKey: textParam(undefined),
  returnTo: textParam(undefined, redirectTarget),
});

export const searchSearchSchema = searchSchema({
  q: textParam(""),
  tab: choiceParam(["all", "movies", "shows", "albums", "musicians", "tracks"], "all"),
  page: pageParam,
});

export type SearchParams = SearchOf<typeof searchSearchSchema>;

export const moviesSearchSchema = searchSchema({
  tab: choiceParam(["all", "genres", "playlists"], "all"),
  allPage: pageParam,
  sort: sortParam,
  genresPage: pageParam,
  genreId: optionalId,
  playlistsPage: pageParam,
  playlistsView: choiceParam(["liked"], undefined),
});

export type MoviesSearchParams = SearchOf<typeof moviesSearchSchema>;

export const moviePlaylistSearchSchema = searchSchema({ page: pageParam, sort: sortParam });

export const showsSearchSchema = searchSchema({
  tab: choiceParam(["all", "genres"], "all"),
  allPage: pageParam,
  sort: sortParam,
  genresPage: pageParam,
  genreId: optionalId,
});

export type ShowsSearchParams = SearchOf<typeof showsSearchSchema>;

// Specials are season zero, so the bound is >= 0.
export const showDetailsSearchSchema = searchSchema({
  season: looseNumberParam(isIndex, undefined),
});

export const musicSearchSchema = searchSchema({
  tab: choiceParam(["musicians", "albums", "tracks", "playlists"], "albums"),
  albumsPage: pageParam,
  musiciansPage: pageParam,
  playlistsView: choiceParam(["playlists", "liked"], "playlists"),
  likedTracksPage: pageParam,
});

export type MusicSearchParams = SearchOf<typeof musicSearchSchema>;

type LibrarySearch = {
  "/movies": MoviesSearchParams;
  "/tv-shows": ShowsSearchParams;
  "/music": MusicSearchParams;
  "/search": SearchParams;
};

type SearchNavigate<To, S> = (options: {
  to: To;
  search: (prev: S) => S;
  replace: true;
  resetScroll?: boolean;
}) => Promise<void>;

/**
 * Replaces the history entry. A function patch reads the latest params, as
 * a toggle must. Usage: `searchPatcher(Route.useNavigate(), "/movies")`.
 * The router sends the window to the top after every navigation; a control
 * that sits further down the page passes `resetScroll: false`.
 */
export function searchPatcher<To extends keyof LibrarySearch>(
  navigate: SearchNavigate<NoInfer<To>, LibrarySearch[NoInfer<To>]>,
  to: To,
) {
  type S = LibrarySearch[To];
  return (
    patch: Partial<S> | ((prev: S) => Partial<S>),
    { resetScroll }: { resetScroll?: boolean } = {},
  ) =>
    navigate({
      to,
      search: prev => ({ ...prev, ...(typeof patch === "function" ? patch(prev) : patch) }),
      replace: true,
      resetScroll,
    });
}

export const playSearchSchema = searchSchema({
  mode: choiceParam(STREAM_MODE_IDS, undefined),
  audio_track: looseNumberParam(isIndex, 0),
  subtitle_track: value =>
    value === SUBTITLE_OFF_VALUE ? SUBTITLE_OFF_VALUE : subtitleIndex(value),
  start: looseNumberParam(isPosition, 0),
  autoplay: value => (typeof value === "boolean" ? value : undefined),
});

export type PlaySearchParams = SearchOf<typeof playSearchSchema>;

export function subtitleTrackFromPlaySearch(
  subtitleTrack: PlaySearchParams["subtitle_track"],
): PlaybackSettings["subtitleTrack"] | undefined {
  return subtitleTrack === SUBTITLE_OFF_VALUE ? null : subtitleTrack;
}

type PlaybackSettingsPlaySearch = {
  mode: PlaybackSettings["mode"];
  audio_track: number;
  subtitle_track: number | typeof SUBTITLE_OFF_VALUE;
};

export function playbackSettingsToPlaySearch(
  settings: PlaybackSettings,
): PlaybackSettingsPlaySearch {
  return {
    mode: settings.mode,
    audio_track: settings.audioTrack,
    subtitle_track: settings.subtitleTrack ?? SUBTITLE_OFF_VALUE,
  };
}

export const personSearchSchema = searchSchema({
  media: choiceParam(["all", "movie", "tv"], "all"),
  work: choiceParam(["all", "acting", "crew"], "all"),
  library: choiceParam(["all", "available", "unavailable"], "all"),
  page: pageParam,
  returnTo: personReturnTo,
});
