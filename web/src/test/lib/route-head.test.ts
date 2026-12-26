import { describe, expect, it } from "vitest";
import {
  fallbackHead,
  genreName,
  listenHead,
  missingHeadData,
  movieHead,
  pagedTitle,
  routeHead,
  showHead,
} from "@/lib/route-head";

describe("routeHead", () => {
  it("suffixes the title with the app name", () => {
    expect(routeHead("Movies")).toEqual({
      meta: [{ title: "Movies - Igloo" }],
    });
  });

  it("adds the description only when there is one", () => {
    expect(routeHead("Movies", "Your movies.").meta).toEqual([
      { title: "Movies - Igloo" },
      { name: "description", content: "Your movies." },
    ]);
    expect(routeHead("Movies", "").meta).toHaveLength(1);
    expect(routeHead("Movies", null).meta).toHaveLength(1);
  });

  const describedAs = (text: string) => routeHead("Movies", text).meta[1];

  it("cuts a long description between words, within 160 characters", () => {
    // 32 words and their spaces are 159, which leaves room for the ellipsis.
    expect(describedAs("word ".repeat(40))).toEqual({
      name: "description",
      content: `${"word ".repeat(32).trimEnd()}…`,
    });
    // The last word ends exactly at the cut, so it stays.
    expect(describedAs(`${"x".repeat(150)} whole999 more`)).toEqual({
      name: "description",
      content: `${"x".repeat(150)} whole999…`,
    });
    // One word longer than the limit has no better place to cut.
    expect(describedAs("x".repeat(200))).toEqual({
      name: "description",
      content: `${"x".repeat(159)}…`,
    });
  });

  it("never cuts a character in half", () => {
    expect(describedAs("𠮷".repeat(85))).toEqual({
      name: "description",
      content: `${"𠮷".repeat(79)}…`,
    });
  });

  it("leaves a description of exactly 160 characters whole", () => {
    expect(describedAs("x".repeat(160))).toEqual({
      name: "description",
      content: "x".repeat(160),
    });
  });

  it("puts a description that runs to paragraphs on one line", () => {
    expect(describedAs("Born in Reykjavik.\n\nLives  in Oslo.\n")).toEqual({
      name: "description",
      content: "Born in Reykjavik. Lives in Oslo.",
    });
    expect(routeHead("Movies", " \n ").meta).toHaveLength(1);
  });
});

describe("pagedTitle", () => {
  it("names every page but the first", () => {
    expect(pagedTitle("Movies", 1)).toBe("Movies");
    expect(pagedTitle("Movies", 3)).toBe("Movies, page 3");
  });
});

describe("genreName", () => {
  const list = {
    error: false as const,
    data: { genres: [{ genre_id: 10, genre_tag: "Action" }] },
  };

  it("names only a genre the loaded list holds", () => {
    expect(genreName(list, 10)).toBe("Action");
    expect(genreName(list, 11)).toBeUndefined();
    expect(genreName({ error: true, message: "failed" }, 10)).toBeUndefined();
  });
});

describe("fallbackHead", () => {
  it("says not found only when the server did", () => {
    expect(fallbackHead("Album", missingHeadData({ status: 404 })).meta).toEqual([
      { title: "Album not found - Igloo" },
    ]);
    for (const status of [403, 500, undefined]) {
      expect(fallbackHead("Album", missingHeadData({ status })).meta).toEqual([
        { title: "Album - Igloo" },
      ]);
    }
  });
});

describe("movieHead", () => {
  it("titles a movie with its year and describes it with its overview", () => {
    expect(
      movieHead({ title: "Heat", year: 1995, overview: "A heist in Los Angeles." })
        .meta,
    ).toEqual([
      { title: "Heat (1995) - Igloo" },
      { name: "description", content: "A heist in Los Angeles." },
    ]);
  });

  it("leaves the year out when it is unknown and falls back to a stock description", () => {
    expect(movieHead({ title: "Heat", year: null, overview: null }).meta).toEqual([
      { title: "Heat - Igloo" },
      { name: "description", content: "Watch Heat in your Igloo media library." },
    ]);
  });

  it("says a missing movie is not found and titles an unknown one generically", () => {
    expect(movieHead(null).meta).toEqual([{ title: "Movie not found - Igloo" }]);
    expect(movieHead(undefined).meta).toEqual([{ title: "Movie - Igloo" }]);
  });
});

describe("showHead", () => {
  it("titles a show with its premiere year and describes it with its overview", () => {
    expect(
      showHead({ title: "Frost Harbor", year: 2024, overview: "A harbor freezes." })
        .meta,
    ).toEqual([
      { title: "Frost Harbor (2024) - Igloo" },
      { name: "description", content: "A harbor freezes." },
    ]);
  });

  it("falls back to a browse description and a generic title", () => {
    expect(
      showHead({ title: "Frost Harbor", year: null, overview: null }).meta,
    ).toEqual([
      { title: "Frost Harbor - Igloo" },
      {
        name: "description",
        content: "Browse Frost Harbor in your Igloo media library.",
      },
    ]);
    expect(showHead(undefined).meta).toEqual([{ title: "TV Show - Igloo" }]);
    expect(showHead(null).meta).toEqual([{ title: "TV Show not found - Igloo" }]);
  });

  it("adds the season the address names", () => {
    const show = { title: "Frost Harbor", year: 2024, overview: null };

    expect(showHead(show, 2).meta[0]).toEqual({ title: "Frost Harbor (2024), Season 2 - Igloo" });
    expect(showHead(show, 0).meta[0]).toEqual({ title: "Frost Harbor (2024), Specials - Igloo" });
  });
});

describe("listenHead", () => {
  it("describes a music page with its summary, in the music library by default", () => {
    expect(listenHead("Blue Record", "1 track")).toEqual({
      meta: [
        { title: "Blue Record - Igloo" },
        {
          name: "description",
          content: "Listen to Blue Record - 1 track in your Igloo music library.",
        },
      ],
    });
  });

  it("names another place when given one", () => {
    expect(listenHead("Road Trip", "12 tracks", "playlist").meta[1]).toEqual({
      name: "description",
      content: "Listen to Road Trip - 12 tracks in your Igloo playlist.",
    });
  });
});
