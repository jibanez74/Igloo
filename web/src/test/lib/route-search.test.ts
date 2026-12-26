import { describe, expect, it } from "vitest";
import {
  MOVIE_PLAYLIST_DEFAULT_SEARCH,
  MOVIES_INDEX_DEFAULT_SEARCH,
  MUSIC_INDEX_DEFAULT_SEARCH,
  SEARCH_INDEX_DEFAULT_SEARCH,
  SHOWS_INDEX_DEFAULT_SEARCH,
} from "@/lib/constants";
import {
  moviePlaylistSearchSchema,
  moviesSearchSchema,
  musicSearchSchema,
  playSearchSchema,
  searchSearchSchema,
  showDetailsSearchSchema,
  showsSearchSchema,
  trailerSearchSchema,
} from "@/lib/route-search";

// Each paged route strips its defaults on navigation with the same object its
// schema fills in, so the two must agree or a default would stay in the URL
// (or a non-default be stripped).
describe("route search defaults", () => {
  it.each([
    ["movies", moviesSearchSchema, MOVIES_INDEX_DEFAULT_SEARCH],
    ["TV shows", showsSearchSchema, SHOWS_INDEX_DEFAULT_SEARCH],
    ["music", musicSearchSchema, MUSIC_INDEX_DEFAULT_SEARCH],
    ["search", searchSearchSchema, SEARCH_INDEX_DEFAULT_SEARCH],
    ["movie playlist", moviePlaylistSearchSchema, MOVIE_PLAYLIST_DEFAULT_SEARCH],
  ])("%s: the schema fills in exactly the stripped defaults", (_name, schema, defaults) => {
    expect(schema.parse({})).toEqual(defaults);
  });
});

// The router JSON-parses search values, so a hand-typed all-digit key or
// return path arrives as a number.
describe("trailer search", () => {
  it.each([
    ["mediaType", { mediaType: "podcast" }],
    ["tmdbId", { tmdbId: "abc" }],
    ["tmdbId", { tmdbId: -4 }],
    ["videoKey", { videoKey: 12345 }],
    ["returnTo", { returnTo: 123 }],
  ])("drops an invalid %s instead of failing", (field, search) => {
    expect(trailerSearchSchema.parse(search)).toEqual({ [field]: undefined });
  });

  it("keeps valid values and still sanitizes the return path", () => {
    expect(
      trailerSearchSchema.parse({
        mediaType: "movie",
        tmdbId: "19",
        videoKey: "signal-fire-trailer",
        returnTo: "https://evil.example/",
      }),
    ).toEqual({
      mediaType: "movie",
      tmdbId: 19,
      videoKey: "signal-fire-trailer",
      returnTo: "/",
    });
  });
});

// Links written by hand, and values the router has parsed to another type.
describe("search parameters", () => {
  it("falls back on every kind of bad value and drops unknown parameters", () => {
    expect(
      moviesSearchSchema.parse({ tab: "tracks", allPage: 0, sort: 1, genresPage: "2", junk: 1 }),
    ).toEqual(MOVIES_INDEX_DEFAULT_SEARCH);
  });

  it("keeps good values", () => {
    const search = { ...MOVIES_INDEX_DEFAULT_SEARCH, tab: "genres", genreId: 3, sort: "desc" };
    expect(moviesSearchSchema.parse(search)).toEqual(search);
  });

  it.each([
    ["0", 0],
    [2, 2],
    [-1, undefined],
    [1.5, undefined],
    ["two", undefined],
    [{ toString: 0 }, undefined],
  ])("reads season %j as %j", (season, expected) => {
    expect(showDetailsSearchSchema.parse({ season }).season).toBe(expected);
  });

  it("takes a fractional start, not a negative or endless one", () => {
    expect(playSearchSchema.parse({ start: "61.5" }).start).toBe(61.5);
    expect(playSearchSchema.parse({ start: -1 }).start).toBe(0);
    expect(playSearchSchema.parse({ start: "Infinity" }).start).toBe(0);
  });
});
