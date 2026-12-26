import { describe, expect, it } from "vitest";
import { artworkSrcSet } from "@/lib/artwork-srcset";

describe("artworkSrcSet", () => {
  it.each([
    [
      "/api/tmdb/images/w500/poster.jpg",
      "/api/tmdb/images/w342/poster.jpg 342w, /api/tmdb/images/w500/poster.jpg 500w",
    ],
    [
      "https://is1-ssl.mzstatic.com/image/thumb/a/b.jpg/640x640bb.jpg",
      "https://is1-ssl.mzstatic.com/image/thumb/a/b.jpg/320x320bb.jpg 320w, https://is1-ssl.mzstatic.com/image/thumb/a/b.jpg/640x640bb.jpg 640w",
    ],
    [
      "https://coverartarchive.org/release/1f/42-500.jpg",
      "https://coverartarchive.org/release/1f/42-250.jpg 250w, https://coverartarchive.org/release/1f/42-500.jpg 500w",
    ],
  ])("offers the smaller copy of %s", (url, srcSet) => {
    expect(artworkSrcSet(url)).toBe(srcSet);
  });

  it.each([
    "",
    "/api/static/movies/11/star_wars_poster.jpg?v=1f",
    "/api/tmdb/images/w1280/backdrop.jpg",
    "https://i.scdn.co/image/ab67616d0000b273",
    "https://coverartarchive.org/release/1f/42.jpg",
    "https://example.com/cover-500.jpg",
  ])("leaves %j at its one size", url => {
    expect(artworkSrcSet(url)).toBeUndefined();
  });
});
