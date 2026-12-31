import { onlineManager } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  FOCUS_VISIBLE_RING_CLASS,
  LIBRARY_MOVIE_DETAILS_KEY,
  MOVIES_PER_PAGE,
  MOVIES_STATS_KEY,
} from "@/lib/constants";
import { moviesLibraryQueryOpts, moviesStatsQueryOpts } from "@/lib/query-opts";
import type { MoviePlaylistSummaryType } from "@/types/movies";
import {
  apiFailure,
  apiSuccess,
  countFetchRequests,
  jsonResponse,
  stubApi,
  type StubApiRoute,
} from "../helpers/api";
import { runContentFadeTransitionTimeout } from "../helpers/content-fade-transition";
import {
  restoreMatchMedia,
  nextAnimationFrame,
  setReducedMotionPreference,
  waitOutLiveAnnounceDelay,
} from "../helpers/dom";
import { nullableInt64, nullableString, userSummary } from "../helpers/fixtures";
import { describeLibraryRouteMotion } from "../helpers/library-route";
import { goOffline } from "../helpers/offline";
import { createTestQueryClient } from "../helpers/render";
import { readDocumentHead, renderRoute } from "../helpers/render-route";

const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showSuccess: vi.fn(),
}));

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  ...toastMocks,
}));

function movie(id: number, title: string, year: number) {
  return {
    id,
    title,
    poster_path: nullableString(),
    year: nullableInt64(year),
  };
}

function playlist(
  id: number,
  name: string,
  movieCount: number,
): MoviePlaylistSummaryType {
  return {
    id,
    user_id: 1,
    name,
    description: nullableString(),
    cover_image: nullableString(),
    is_public: false,
    movie_id: nullableInt64(),
    content_type: "movie",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    movie_count: movieCount,
    is_owner: true,
    can_edit: true,
    artwork: [],
    owner: userSummary(),
  };
}

function mockMoviesFetch(options?: {
  statsRefreshFailure?: boolean;
  tmdbAvailable?: boolean;
  /** Routes that replace or add to the ones below. */
  routes?: Record<string, StubApiRoute>;
}) {
  const libraryMovies = [movie(1, "Arrival", 2016), movie(2, "Heat", 1995)];
  const likedMovies = [movie(3, "Moonlight", 2016)];
  const playlists = [playlist(11, "Weekend Picks", 2)];
  const tmdbAvailable = options?.tmdbAvailable ?? true;
  let statsRequestCount = 0;

  const libraryPage = {
    movies: libraryMovies,
    total: libraryMovies.length,
    page: 1,
    per_page: MOVIES_PER_PAGE,
    total_pages: 1,
  };

  return stubApi(
    {
      "/api/movies/stats": () => {
        statsRequestCount += 1;

        if (options?.statsRefreshFailure && statsRequestCount > 1) {
          return jsonResponse(apiFailure("Movie stats are unavailable."));
        }

        return { total_movies: 42 };
      },
      // Both sort orders answer the same page: the grid hands `sort` to the
      // API and renders what comes back, so the order itself is not under test.
      [`/api/movies/library?page=1&per_page=${MOVIES_PER_PAGE}&sort=asc`]: libraryPage,
      [`/api/movies/library?page=1&per_page=${MOVIES_PER_PAGE}&sort=desc`]: libraryPage,
      "/api/movies/genres": {
        genres: [
          {
            genre_id: 10,
            genre_tag: "Action",
            movie_count: 2,
            backdrop_path: nullableString("/action-backdrop.jpg"),
          },
          {
            genre_id: 20,
            genre_tag: "Drama",
            movie_count: 1,
            backdrop_path: nullableString(),
          },
        ],
      },
      [`/api/movies/genres/10/movies?page=1&per_page=${MOVIES_PER_PAGE}&sort=asc`]: {
        movies: [movie(4, "Die Hard", 1988)],
        total: 1,
        page: 1,
        per_page: MOVIES_PER_PAGE,
        total_pages: 1,
      },
      // Genre 11's list fails, for the genre-failure case.
      [`/api/movies/genres/11/movies?page=1&per_page=${MOVIES_PER_PAGE}&sort=asc`]: () =>
        jsonResponse({ error: true, message: "Genre 11 is unavailable." }, 500),
      "/api/movies/playlists": { playlists },
      // The API does not clamp: a page past the end answers empty, with the
      // real total still in the envelope.
      "/api/movies/liked": ({ search }) => {
        const likedPage = Number(search.get("page"));

        return {
          movies: likedPage === 1 ? likedMovies : [],
          total: likedMovies.length,
          page: likedPage,
          per_page: MOVIES_PER_PAGE,
          total_pages: 1,
        };
      },
      "/api/tmdb/status": { available: tmdbAvailable },
      ...options?.routes,
    },
    { user: { name: "Movie User", email: "movies@example.com" } },
  );
}

async function renderMoviesRoute(
  initialEntry: string,
  options?: Parameters<typeof mockMoviesFetch>[0],
) {
  const fetchMock = mockMoviesFetch(options);

  return {
    fetchMock,
    ...(await renderRoute(initialEntry)),
  };
}

afterEach(() => {
  vi.clearAllTimers();
  restoreMatchMedia();
});

describe("movies route tab transitions", () => {
  it("delays swapping from all movies to genres until the fade-out completes", async () => {
    const user = userEvent.setup();
    const setTimeoutSpy = vi.spyOn(window, "setTimeout");

    await renderMoviesRoute("/movies/");

    expect(screen.getByText("Arrival")).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Genres" }));

    expect(screen.getByText("Arrival")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Action/i }),
    ).not.toBeInTheDocument();

    await runContentFadeTransitionTimeout(setTimeoutSpy);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /Action/i })).toBeInTheDocument();
    });
  });

  it("delays swapping from genres to playlists until the fade-out completes", async () => {
    const user = userEvent.setup();
    const setTimeoutSpy = vi.spyOn(window, "setTimeout");

    await renderMoviesRoute("/movies/?tab=genres");

    expect(screen.getByRole("button", { name: /Action/i })).toBeInTheDocument();

    await user.click(screen.getByRole("tab", { name: "Playlists" }));

    expect(screen.getByRole("button", { name: /Action/i })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Liked movies" }),
    ).not.toBeInTheDocument();

    await runContentFadeTransitionTimeout(setTimeoutSpy);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Liked movies" })).toBeInTheDocument();
    });
  });
});

describeLibraryRouteMotion({
  name: "movies",
  render: () => renderMoviesRoute("/movies/"),
  heading: "Movie Library",
  stats: "Library statistics: 42 movies",
  firstTab: "All Movies",
  firstTabText: "Arrival",
  otherTab: "Genres",
  otherTabContent: () => screen.getByRole("button", { name: /Action/i }),
});

describe("movies route library refresh", () => {
  it("refreshes active movie library queries without starting a scan", async () => {
    const user = userEvent.setup();

    const { fetchMock, queryClient } = await renderMoviesRoute("/movies/");

    const statsUrl = "/api/movies/stats";
    const libraryUrl = `/api/movies/library?page=1&per_page=${MOVIES_PER_PAGE}&sort=asc`;
    const tmdbStatusUrl = "/api/tmdb/status";
    const scanUrl = "/api/settings/scan/movies";
    const inactiveDetailsKey = [LIBRARY_MOVIE_DETAILS_KEY, 999] as const;

    queryClient.setQueryData(
      inactiveDetailsKey,
      apiSuccess({ movie: { id: 999, title: "Cached detail" } }),
    );

    const initialStatsCalls = countFetchRequests(fetchMock, statsUrl);
    const initialLibraryCalls = countFetchRequests(fetchMock, libraryUrl);
    const initialTmdbStatusCalls = countFetchRequests(fetchMock, tmdbStatusUrl);

    await user.click(screen.getByRole("button", { name: "More options" }));
    await user.click(
      await screen.findByRole("menuitem", { name: "Refresh Library" }),
    );

    await waitFor(() => {
      expect(countFetchRequests(fetchMock, statsUrl)).toBeGreaterThan(
        initialStatsCalls,
      );
      expect(countFetchRequests(fetchMock, libraryUrl)).toBeGreaterThan(
        initialLibraryCalls,
      );
    });

    expect(queryClient.getQueryData(inactiveDetailsKey)).toBeUndefined();
    expect(countFetchRequests(fetchMock, tmdbStatusUrl)).toBe(
      initialTmdbStatusCalls,
    );
    expect(countFetchRequests(fetchMock, scanUrl)).toBe(0);
  });

  it("reports refresh failure when an active movie query returns an API error envelope", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const user = userEvent.setup();

    const { queryClient } = await renderMoviesRoute("/movies/", {
      statsRefreshFailure: true,
    });

    await screen.findByRole("region", {
      name: "Library statistics: 42 movies",
    });

    await user.click(screen.getByRole("button", { name: "More options" }));
    await user.click(
      await screen.findByRole("menuitem", { name: "Refresh Library" }),
    );

    await waitFor(() => {
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
        "refresh the movie library",
      );
    });

    expect(toastMocks.showSuccess).not.toHaveBeenCalled();
    expect(queryClient.getQueryData([MOVIES_STATS_KEY])).toMatchObject({
      error: true,
      message: "Movie stats are unavailable.",
    });
    expect(error).toHaveBeenCalledExactlyOnceWith(
      "Failed to refresh movie library:",
      expect.objectContaining({ message: "Movie stats are unavailable." }),
    );
  });
});

describe("movies route genres", () => {
  it("titles the page with the genre as it is picked and cleared", async () => {
    const user = userEvent.setup();
    await renderMoviesRoute("/movies/?tab=genres");
    expect(readDocumentHead().title).toBe("Movie Genres - Igloo");

    await user.click(await screen.findByRole("button", { name: /^Action/ }));
    await waitFor(() => expect(readDocumentHead().title).toBe("Action Movies - Igloo"));

    await user.click(await screen.findByRole("button", { name: "Clear genre filter" }));
    await waitFor(() => expect(readDocumentHead().title).toBe("Movie Genres - Igloo"));
  });

  it("titles a link to a genre with its name", async () => {
    await renderMoviesRoute("/movies/?tab=genres&genreId=10");

    expect(readDocumentHead().title).toBe("Action Movies - Igloo");
  });

  it("counts the selected genre's movies from the list response", async () => {
    await renderMoviesRoute("/movies/?tab=genres&genreId=10");

    // The row beside Clear counts the list response (1), not the chip (2).
    const clearButton = await screen.findByRole("button", { name: "Clear genre filter" });
    expect(
      await within(clearButton.parentElement as HTMLElement).findByText("1 movie"),
    ).toBeInTheDocument();
  });

  it("fills a genre's tile with its backdrop and leaves a genre without one bare", async () => {
    await renderMoviesRoute("/movies/?tab=genres");

    const action = await screen.findByRole("button", { name: /Action/ });
    const backdrop = action.querySelector("img");
    expect(backdrop).toHaveAttribute("src", "/api/tmdb/images/w500/action-backdrop.jpg");
    // Decorative: the tile's name is its genre and count.
    expect(backdrop).toHaveAttribute("alt", "");
    expect(action).toHaveTextContent("Action2 movies");
    expect(action).toHaveAttribute("aria-pressed", "false");

    const drama = screen.getByRole("button", { name: /Drama/ });
    expect(drama.querySelector("img")).toBeNull();
    expect(drama).toHaveTextContent("Drama1 movie");
  });

  it("drops a backdrop that fails to load and keeps the tile", async () => {
    await renderMoviesRoute("/movies/?tab=genres");

    const action = await screen.findByRole("button", { name: /Action/ });
    fireEvent.error(action.querySelector("img")!);

    expect(action.querySelector("img")).toBeNull();
    expect(action).toHaveTextContent("Action2 movies");
  });

  it("keeps the selected tile's count readable on the primary band (AA in both themes)", async () => {
    await renderMoviesRoute("/movies/?tab=genres&genreId=10");

    await screen.findByRole("button", { name: "Clear genre filter" });
    const selected = screen
      .getAllByRole("button", { pressed: true })
      .find(button => /movies?$/.test(button.textContent ?? ""));
    expect(selected).toBeDefined();
    expect(selected?.querySelector(".text-primary-foreground\\/85")).not.toBeNull();
    expect(selected?.querySelector(".text-primary-foreground\\/70")).toBeNull();
    // A pressed tile is a primary control: its glow is the token.
    expect(selected).toHaveClass("shadow-glow");
    expect(selected).not.toHaveClass("shadow-lg");
  });
});

describe("movies route genre results link", () => {
  it("offers View results beside the selected tile, and only while a genre is selected", async () => {
    const user = userEvent.setup();
    const scrollIntoView = vi.mocked(HTMLElement.prototype.scrollIntoView);
    await renderMoviesRoute("/movies/?tab=genres");

    const action = await screen.findByRole("button", { name: /^Action/ });
    expect(screen.queryByRole("link", { name: /^View results/ })).not.toBeInTheDocument();
    scrollIntoView.mockClear();

    await user.click(action);

    const viewResults = await screen.findByRole("link", { name: "View results for Action" });
    expect(screen.getAllByRole("link", { name: /^View results/ })).toHaveLength(1);
    // The name opens with the words written on the control.
    expect(viewResults).toHaveTextContent(/^View results$/);
    // The tile's sibling in its list item, after it, so it is the next Tab
    // stop; nothing interactive sits inside the tile button.
    expect(viewResults.parentElement).toBe(action.closest("li"));
    expect(action.nextElementSibling).toBe(viewResults);
    expect(action.querySelector("a, button, [tabindex]")).toBeNull();
    // Choosing a genre leaves focus on its tile and the page where it was.
    expect(action).toHaveFocus();
    expect(scrollIntoView).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Clear genre filter" }));

    await waitFor(() => {
      expect(screen.queryByRole("link", { name: /^View results/ })).not.toBeInTheDocument();
    });
  });

  it("moves focus to the results heading and scrolls it into view", async () => {
    const user = userEvent.setup();
    const scrollIntoView = vi.mocked(HTMLElement.prototype.scrollIntoView);
    const { router } = await renderMoviesRoute("/movies/?tab=genres&genreId=10");

    const heading = await screen.findByRole("heading", { level: 2, name: "Action" });
    const viewResults = screen.getByRole("link", { name: "View results for Action" });
    expect(heading.id).not.toBe("");
    expect(viewResults).toHaveAttribute("href", `#${heading.id}`);
    // A target the user jumps to shows where the jump landed (§1.7).
    expect(heading).toHaveAttribute("tabindex", "-1");
    expect(heading).toHaveClass(...FOCUS_VISIBLE_RING_CLASS.split(" "));
    scrollIntoView.mockClear();

    await user.click(viewResults);

    expect(heading).toHaveFocus();
    expect(scrollIntoView).toHaveBeenCalledExactlyOnceWith({ behavior: "smooth", block: "start" });
    expect(scrollIntoView.mock.contexts[0]).toBe(heading);
    // The address keeps its search and gains no fragment.
    expect(router.state.location.search).toEqual({ tab: "genres", genreId: 10 });
    expect(router.state.location.hash).toBe("");

    // Clear still hands focus back to the tile.
    await user.click(screen.getByRole("button", { name: "Clear genre filter" }));

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /^Action/ })).toHaveFocus();
    });
  });

  it("jumps to the results without a smooth scroll under reduced motion", async () => {
    const user = userEvent.setup();
    const scrollIntoView = vi.mocked(HTMLElement.prototype.scrollIntoView);
    setReducedMotionPreference(true);
    await renderMoviesRoute("/movies/?tab=genres&genreId=10");

    const viewResults = await screen.findByRole("link", { name: "View results for Action" });
    scrollIntoView.mockClear();
    await user.click(viewResults);

    expect(screen.getByRole("heading", { level: 2, name: "Action" })).toHaveFocus();
    expect(scrollIntoView).toHaveBeenCalledExactlyOnceWith({ behavior: "auto", block: "start" });
  });
});

describe("movies route genre paging", () => {
  const genrePage = (page: number, name: string) => ({
    [`/api/movies/genres/10/movies?page=${page}&per_page=${MOVIES_PER_PAGE}&sort=asc`]: {
      movies: [movie(page, name, 1988)],
      total: 25,
      page,
      per_page: MOVIES_PER_PAGE,
      total_pages: 2,
    },
  });

  it("takes focus and the window to the results heading, not to the top of the page", async () => {
    const user = userEvent.setup();
    const scrollIntoView = vi.mocked(HTMLElement.prototype.scrollIntoView);
    const scrollTo = vi.mocked(window.scrollTo);
    await renderMoviesRoute("/movies/?tab=genres&genreId=10", {
      routes: { ...genrePage(1, "Die Hard"), ...genrePage(2, "Point Break") },
    });
    await screen.findByText("Die Hard");
    scrollIntoView.mockClear();
    scrollTo.mockClear();

    await user.click(screen.getByRole("button", { name: "Go to next page" }));

    expect(await screen.findByText("Point Break")).toBeInTheDocument();
    const heading = screen.getByRole("heading", { level: 2, name: "Action" });
    expect(heading).toHaveFocus();
    expect(scrollIntoView).toHaveBeenCalledExactlyOnceWith({ behavior: "smooth", block: "start" });
    expect(scrollIntoView.mock.contexts[0]).toBe(heading);
    expect(scrollTo).not.toHaveBeenCalled();
  });
});

describe("movies route genre failures", () => {
  it("offers to retry genres that failed to load", async () => {
    let fail = true;
    const user = userEvent.setup();
    await renderMoviesRoute("/movies/?tab=genres", {
      routes: {
        "/api/movies/genres": () =>
          fail
            ? jsonResponse({ error: true, message: "internal_error" }, 500)
            : { genres: [{ genre_id: 20, genre_tag: "Drama", movie_count: 1, backdrop_path: nullableString() }] },
      },
    });

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load genres.");
    fail = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByRole("button", { name: /Drama/ })).toBeInTheDocument();
  });

  it("says when no genre has movies yet", async () => {
    await renderMoviesRoute("/movies/?tab=genres", {
      routes: { "/api/movies/genres": { genres: [] } },
    });

    expect(
      await screen.findByText("No genres with movies in your library yet."),
    ).toBeInTheDocument();
  });

  // The API does not clamp the page: past the end it answers an empty page
  // with the real page count.
  it("moves a page past the end of a genre back to its last page", async () => {
    const genrePage = (page: number) =>
      `/api/movies/genres/10/movies?page=${page}&per_page=${MOVIES_PER_PAGE}&sort=asc`;
    const { router } = await renderMoviesRoute("/movies/?tab=genres&genreId=10&genresPage=5", {
      routes: {
        [genrePage(5)]: { movies: [], total: 25, page: 5, per_page: MOVIES_PER_PAGE, total_pages: 2 },
        [genrePage(2)]: {
          movies: [movie(4, "Die Hard", 1988)],
          total: 25,
          page: 2,
          per_page: MOVIES_PER_PAGE,
          total_pages: 2,
        },
      },
    });

    expect(await screen.findByText("Die Hard")).toBeInTheDocument();
    expect(router.state.location.search).toMatchObject({ genreId: 10, genresPage: 2 });
  });

  it("leaves a failed genre list to its alert instead of announcing it empty", async () => {
    // Genre 11's list request fails with a 500.
    await renderMoviesRoute("/movies/?tab=genres&genreId=11");

    expect(
      await screen.findByText("Couldn’t load movies for this genre."),
    ).toBeInTheDocument();
    await waitOutLiveAnnounceDelay();
    expect(screen.queryByText("No movies in this genre")).not.toBeInTheDocument();
  });
});

describe("movies route focus restoration", () => {
  it("restores focus to the selected genre button after clearing the filter", async () => {
    const user = userEvent.setup();

    await renderMoviesRoute("/movies/?tab=genres&genreId=10");

    await screen.findByRole("button", { name: "Clear genre filter" });
    await user.click(screen.getByRole("button", { name: "Clear genre filter" }));

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /Action/i })).toHaveFocus();
    });
  });

  it("moves focus to Back to playlists when liked movies is opened from the playlists toolbar", async () => {
    const user = userEvent.setup();

    await renderMoviesRoute("/movies/?tab=playlists");

    await user.click(screen.getByRole("button", { name: "Liked movies" }));

    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Back to playlists" }),
      ).toHaveFocus();
    });
  });

  it("restores focus to the playlists toolbar liked movies button after returning", async () => {
    const user = userEvent.setup();

    await renderMoviesRoute("/movies/?tab=playlists&playlistsView=liked");

    await user.click(
      await screen.findByRole("button", { name: "Back to playlists" }),
    );

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Liked movies" })).toHaveFocus();
    });
  });

  it("walks an out-of-range liked movies page back to the last real page", async () => {
    const { router } = await renderMoviesRoute(
      "/movies/?tab=playlists&playlistsView=liked&playlistsPage=99",
    );

    // The clamp walks back to page one, which the route strips as a default.
    await waitFor(() => {
      expect(router.state.location.search).toEqual({
        tab: "playlists",
        playlistsView: "liked",
      });
    });

    expect(await screen.findByText("Moonlight")).toBeInTheDocument();
    expect(screen.getByText("1 movie", { exact: true })).toBeInTheDocument();
  });

  it("spells out only what differs from the default search", async () => {
    const user = userEvent.setup();
    const { router } = await renderMoviesRoute("/movies/");

    expect(router.state.location.search).toEqual({});

    await user.click(
      await screen.findByRole("button", { name: "Sorted A to Z, click to sort Z to A" }),
    );
    await waitFor(() => {
      expect(router.state.location.search).toEqual({ sort: "desc" });
    });

    await user.click(
      screen.getByRole("button", { name: "Sorted Z to A, click to sort A to Z" }),
    );
    await waitFor(() => {
      expect(router.state.location.search).toEqual({});
    });

    await user.click(screen.getByRole("tab", { name: "Genres" }));
    await waitFor(() => {
      expect(router.state.location.search).toEqual({ tab: "genres" });
    });
  });

  it("does not override dropdown focus behavior when liked movies is opened from More options", async () => {
    const user = userEvent.setup();
    const setTimeoutSpy = vi.spyOn(window, "setTimeout");

    await renderMoviesRoute("/movies/");

    await user.click(screen.getByRole("button", { name: "More options" }));
    await user.click(
      await screen.findByRole("menuitem", { name: "Liked movies" }),
    );

    expect(
      screen.queryByRole("button", { name: "Back to playlists" }),
    ).not.toBeInTheDocument();

    await runContentFadeTransitionTimeout(setTimeoutSpy);

    await waitFor(() => {
      expect(
        screen.getByRole("button", { name: "Back to playlists" }),
      ).toBeInTheDocument();
    });

    // The page's own focus move waits for the liked list and then a frame, so
    // let both pass before checking that focus stayed on the menu trigger.
    expect(
      await screen.findByText("1 movie", { exact: true }),
    ).toBeInTheDocument();
    await nextAnimationFrame();
    expect(screen.getByRole("button", { name: "More options" })).toHaveFocus();
  });

  it("disables Request Movie when TMDB search is unavailable", async () => {
    const user = userEvent.setup();

    await renderMoviesRoute("/movies/", { tmdbAvailable: false });

    await user.click(screen.getByRole("button", { name: "More options" }));

    const requestMovieItem = await screen.findByRole("menuitem", {
      name: /Request Movie unavailable/i,
    });

    expect(requestMovieItem).toHaveAttribute("aria-disabled", "true");
  });

  it("does not call the search unavailable while its status waits for the connection", async () => {
    const user = userEvent.setup();
    mockMoviesFetch();
    const queryClient = createTestQueryClient();
    await queryClient.query(moviesStatsQueryOpts());
    await queryClient.query(moviesLibraryQueryOpts(1));
    goOffline();
    await renderRoute("/movies/", { queryClient });

    await user.click(screen.getByRole("button", { name: "More options" }));
    expect(
      await screen.findByRole("menuitem", {
        name: "Request Movie unavailable. TMDB search status is still loading.",
      }),
    ).toBeInTheDocument();

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByRole("menuitem", { name: "Request Movie" })).toBeInTheDocument();
  });
});
