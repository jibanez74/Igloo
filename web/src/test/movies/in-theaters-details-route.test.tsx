import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { requestURL, stubApi } from "../helpers/api";
import { readDocumentHead, renderRoute } from "../helpers/render-route";

function mockInTheatersFetch(movie: unknown) {
  return stubApi({ "/api/tmdb/movies/550": { movie } });
}

describe("in-theaters details head", () => {
  it("titles the page from the TMDB movie the loader fetched", async () => {
    mockInTheatersFetch({
      id: 550,
      title: "Fight Club",
      release_date: "1999-10-15",
      overview: "An insomniac office worker forms an underground club.",
    });

    await renderRoute("/movies/in-theaters/550");

    await waitFor(() => {
      expect(readDocumentHead()).toMatchObject({
        title: "Fight Club (1999) - Igloo",
        description: "An insomniac office worker forms an underground club.",
        descriptionCount: 1,
      });
    });
  });

  it("says the movie is not found when TMDB answers without one", async () => {
    mockInTheatersFetch(null);

    await renderRoute("/movies/in-theaters/550");

    await screen.findByRole("alert");
    expect(readDocumentHead().title).toBe("Movie not found - Igloo");
  });
});

describe("in-theaters details guards", () => {
  // This branch used to render a bare heading with no link out.
  it("offers a way back when TMDB answers without a movie", async () => {
    mockInTheatersFetch(null);

    await renderRoute("/movies/in-theaters/550");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Movie not found" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("We couldn't find that movie.");
    expect(screen.getByRole("link", { name: "Back to Home" })).toHaveAttribute(
      "href",
      "/",
    );
  });

  it("rejects a malformed movie id without asking TMDB", async () => {
    const fetchMock = mockInTheatersFetch(null);

    await renderRoute("/movies/in-theaters/abc");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("That movie link is not valid.");
    expect(
      fetchMock.mock.calls.some(([input]) =>
        requestURL(input).startsWith("/api/tmdb/movies/"),
      ),
    ).toBe(false);
  });
});

describe("in-theaters person links", () => {
  it("links cast and every crew role by person identity while keeping role keys distinct", async () => {
    mockInTheatersFetch({ id: 550, title: "Movie", credits: {
      cast: [{ id: 7, name: "Actor", character: "Hero", profile_path: "", order: 0 }],
      crew: [{ id: 8, name: "Filmmaker", job: "Director", department: "Directing" }, { id: 8, name: "Filmmaker", job: "Producer", department: "Production" }],
    } });
    await renderRoute("/movies/in-theaters/550");
    expect(await screen.findByRole("link", { name: "Actor as Hero" })).toHaveAttribute("href", expect.stringContaining("/people/7?returnTo="));
    expect(screen.getByRole("link", { name: "Filmmaker" })).toHaveAttribute("href", expect.stringContaining("/people/8?returnTo="));
    await (await import("@testing-library/user-event")).default.click(screen.getByRole("button", { name: "Show all crew" }));
    expect(screen.getAllByRole("link", { name: "Filmmaker" })).toHaveLength(2);
  });
});

describe("in-theaters videos", () => {
  it("lists the movie's YouTube videos, trailers first, and links the trailer", async () => {
    mockInTheatersFetch({
      id: 550,
      title: "Fight Club",
      videos: {
        results: [
          { key: "vimeo", name: "Vimeo Trailer", site: "Vimeo", type: "Trailer" },
          { key: "clip", name: "A Clip", site: "YouTube", type: "Clip" },
          { key: "official", name: "Official Trailer", site: "YouTube", type: "Trailer" },
        ],
      },
    });

    const { router } = await renderRoute("/movies/in-theaters/550");

    const list = await screen.findByRole("list", { name: "Extra videos, 2 clips" });
    expect(within(list).getAllByRole("link").map(link => link.textContent)).toEqual([
      expect.stringContaining("Official Trailer"),
      expect.stringContaining("A Clip"),
    ]);
    // The trailer opens over the page, so its address stays the page's.
    expect(screen.getByRole("link", { name: "Play Trailer" })).toHaveAttribute(
      "href",
      "/movies/in-theaters/550",
    );
    // A ready API keeps the trailer's iframe_api script, and its pending load,
    // out of the later tests.
    const videoIds: string[] = [];
    vi.stubGlobal("YT", {
      Player: class {
        constructor(_id: string, options: YT.PlayerOptions) {
          videoIds.push(options.videoId ?? "");
        }
        destroy() {}
      },
    });
    await userEvent.setup().click(screen.getByRole("link", { name: "Play Trailer" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/trailer"));
    expect(router.state.location.search).toMatchObject({ mediaType: "movie", tmdbId: 550 });
    await waitFor(() => expect(videoIds).toEqual(["official"]));
    expect(document.querySelector('script[src="https://www.youtube.com/iframe_api"]')).toBeNull();
  });

  it("offers no trailer when TMDB has none on YouTube", async () => {
    mockInTheatersFetch({
      id: 550,
      title: "Fight Club",
      videos: {
        results: [{ key: "vimeo", name: "Vimeo Trailer", site: "Vimeo", type: "Trailer" }],
      },
    });

    await renderRoute("/movies/in-theaters/550");

    await screen.findByRole("heading", { name: "Fight Club" });
    expect(screen.queryByRole("link", { name: /Trailer/ })).toBeNull();
    expect(screen.queryByRole("list", { name: /^Extra videos/ })).toBeNull();
  });
});
