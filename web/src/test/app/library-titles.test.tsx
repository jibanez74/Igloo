import { describe, expect, it } from "vitest";
import { Route as MoviesRoute } from "@/routes/_auth/_session/movies/index";
import { Route as MusicRoute } from "@/routes/_auth/_session/music/index";
import { Route as TvShowsRoute } from "@/routes/_auth/_session/tv-shows/index";
import {
  moviesSearchSchema,
  musicSearchSchema,
  showsSearchSchema,
} from "@/lib/route-search";

// Tabs, genres, liked lists and pages share one route each, so the address
// alone has to tell their browser tabs, bookmarks and history entries apart.
function titleOf(
  route: { options: object },
  search: object,
  genre?: string,
) {
  const { head } = route.options as {
    head: (args: unknown) => { meta: { title?: string }[] };
  };
  return head({ match: { search }, loaderData: { genre } }).meta[0].title;
}

describe("library page titles", () => {
  it.each([
    [{}, undefined, "Movies - Igloo"],
    [{ allPage: 3 }, undefined, "Movies, page 3 - Igloo"],
    [{ tab: "genres" }, undefined, "Movie Genres - Igloo"],
    [{ tab: "genres", genreId: 10 }, "Action", "Action Movies - Igloo"],
    [{ tab: "genres", genreId: 10, genresPage: 2 }, "Action", "Action Movies, page 2 - Igloo"],
    [{ tab: "playlists" }, undefined, "Movie Playlists - Igloo"],
    [
      { tab: "playlists", playlistsView: "liked", playlistsPage: 2 },
      undefined,
      "Liked Movies, page 2 - Igloo",
    ],
    // Another tab's page stays in the address and says nothing about this one.
    [{ tab: "playlists", allPage: 3 }, undefined, "Movie Playlists - Igloo"],
  ])("movies %j", (search, genre, title) => {
    expect(titleOf(MoviesRoute, moviesSearchSchema.parse(search), genre)).toBe(title);
  });

  it.each([
    [{}, undefined, "TV Shows - Igloo"],
    [{ allPage: 2 }, undefined, "TV Shows, page 2 - Igloo"],
    [{ tab: "genres" }, undefined, "TV Show Genres - Igloo"],
    [{ tab: "genres", genreId: 18, genresPage: 2 }, "Drama", "Drama TV Shows, page 2 - Igloo"],
  ])("TV shows %j", (search, genre, title) => {
    expect(titleOf(TvShowsRoute, showsSearchSchema.parse(search), genre)).toBe(title);
  });

  it.each([
    [{}, "Music Library - Igloo"],
    [{ albumsPage: 2 }, "Music Library, page 2 - Igloo"],
    [{ tab: "musicians", musiciansPage: 4 }, "Musicians, page 4 - Igloo"],
    [{ tab: "tracks" }, "Tracks - Igloo"],
    [{ tab: "playlists" }, "Music Playlists - Igloo"],
    [
      { tab: "playlists", playlistsView: "liked", likedTracksPage: 2 },
      "Liked Tracks, page 2 - Igloo",
    ],
  ])("music %j", (search, title) => {
    expect(titleOf(MusicRoute, musicSearchSchema.parse(search))).toBe(title);
  });
});
