import { personReturnTo } from "@/lib/person-profile";
import { z } from "zod/mini";
import { STREAM_MODE_IDS, SUBTITLE_OFF_VALUE } from "@/lib/constants";
import { getSafeRedirect } from "@/lib/redirect-utils";
import type { PlaybackSettings } from "@/types/playback";

export const loginSearchSchema = z.object({
  redirect: z.pipe(
    z._default(z.catch(z.string(), "/"), "/"),
    z.transform((url: string) => getSafeRedirect(url, "/")),
  ),
});

// Each field falls back to undefined, so a hand-edited link opens the dialog
// in its "No Trailer Available" state instead of failing the route.
export const trailerSearchSchema = z.object({
  mediaType: z.catch(z.optional(z.enum(["movie", "tv"])), undefined),
  tmdbId: z.catch(
    z.optional(z.coerce.number().check(z.int(), z.positive())),
    undefined,
  ),
  videoKey: z.catch(z.optional(z.string()), undefined),
  returnTo: z.catch(
    z.optional(
      z.pipe(
        z.string(),
        z.transform((url: string) => getSafeRedirect(url, "/")),
      ),
    ),
    undefined,
  ),
});

export const searchSearchSchema = z.object({
  q: z._default(z.catch(z.string(), ""), ""),
  tab: z._default(
    z.catch(
      z.enum(["all", "movies", "shows", "albums", "musicians", "tracks"]),
      "all",
    ),
    "all",
  ),
  page: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
});

export type SearchParams = z.infer<typeof searchSearchSchema>;

export const moviesSearchSchema = z.object({
  tab: z._default(
    z.catch(z.enum(["all", "genres", "playlists"]), "all"),
    "all",
  ),
  allPage: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
  sort: z._default(z.catch(z.enum(["asc", "desc"]), "asc"), "asc"),
  genresPage: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
  genreId: z.catch(
    z.optional(z.number().check(z.int(), z.positive())),
    undefined,
  ),
  playlistsPage: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
  playlistsView: z.catch(z.optional(z.enum(["liked"])), undefined),
});

export type MoviesSearchParams = z.infer<typeof moviesSearchSchema>;

// The TV show library mirrors the movie one minus playlists: two tabs, a page
// per tab, one shared sort, and the selected genre.
export const moviePlaylistSearchSchema = z.object({
  page: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
  sort: z._default(z.catch(z.enum(["asc", "desc"]), "asc"), "asc"),
});

export const showsSearchSchema = z.object({
  tab: z._default(z.catch(z.enum(["all", "genres"]), "all"), "all"),
  allPage: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
  sort: z._default(z.catch(z.enum(["asc", "desc"]), "asc"), "asc"),
  genresPage: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
  genreId: z.catch(
    z.optional(z.number().check(z.int(), z.positive())),
    undefined,
  ),
});

export type ShowsSearchParams = z.infer<typeof showsSearchSchema>;

// The selected season on a show details page is URL state, never component
// state. Wrapped in z.catch so a malformed season in the URL degrades to the
// default season instead of failing the route. Specials are season zero, so the
// bound is >= 0 rather than positive.
export const showDetailsSearchSchema = z.object({
  season: z.catch(
    z.optional(z.coerce.number().check(z.int(), z.minimum(0))),
    undefined,
  ),
});

export const musicSearchSchema = z.object({
  tab: z._default(
    z.catch(z.enum(["musicians", "albums", "tracks", "playlists"]), "albums"),
    "albums",
  ),
  albumsPage: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
  musiciansPage: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
  playlistsView: z._default(
    z.catch(z.enum(["playlists", "liked"]), "playlists"),
    "playlists",
  ),
  likedTracksPage: z._default(
    z.catch(z.number().check(z.int(), z.positive()), 1),
    1,
  ),
});

export type MusicSearchParams = z.infer<typeof musicSearchSchema>;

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
}) => Promise<void>;

/**
 * Merges a patch into a library page's search params, in place of the
 * current history entry. A function patch reads the latest params, as a
 * toggle must. Takes the route's own navigate: `searchPatcher(Route.useNavigate(), "/movies")`.
 */
export function searchPatcher<To extends keyof LibrarySearch>(
  navigate: SearchNavigate<NoInfer<To>, LibrarySearch[NoInfer<To>]>,
  to: To,
) {
  type S = LibrarySearch[To];
  return (patch: Partial<S> | ((prev: S) => Partial<S>)) =>
    navigate({
      to,
      search: prev => ({
        ...prev,
        ...(typeof patch === "function" ? patch(prev) : patch),
      }),
      replace: true,
    });
}

export const playSearchSchema = z.object({
  mode: z.catch(z.optional(z.enum(STREAM_MODE_IDS)), undefined),
  audio_track: z._default(
    z.catch(z.coerce.number().check(z.int(), z.minimum(0)), 0),
    0,
  ),
  subtitle_track: z.catch(
    z.optional(
      z.union([
        z.literal(SUBTITLE_OFF_VALUE),
        z.coerce.number().check(z.int(), z.minimum(0)),
      ]),
    ),
    undefined,
  ),
  start: z._default(
    z.catch(z.coerce.number().check(z.minimum(0)), 0),
    0,
  ),
  /**
   * Set by the up-next hand-off between episodes: the player starts as soon
   * as the stream can play, without a click.
   */
  autoplay: z.catch(z.optional(z.boolean()), undefined),
});

export type PlaySearchParams = z.infer<typeof playSearchSchema>;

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

export const personSearchSchema = z.object({
  media: z._default(z.catch(z.enum(["all", "movie", "tv"]), "all"), "all"),
  work: z._default(z.catch(z.enum(["all", "acting", "crew"]), "all"), "all"),
  library: z._default(z.catch(z.enum(["all", "available", "unavailable"]), "all"), "all"),
  page: z._default(z.catch(z.number().check(z.int(), z.positive(), z.maximum(Number.MAX_SAFE_INTEGER)), 1), 1),
  returnTo: z._default(z.catch(z.pipe(z.string(), z.transform((value: string) => personReturnTo(value))), "/"), "/"),
});
