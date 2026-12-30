import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  SHOW_DETAILS_KEY,
  SHOWS_PER_PAGE,
  SHOWS_STATS_KEY,
} from "@/lib/constants";
import { apiFailure, apiSuccess, countFetchRequests, jsonResponse, stubApi } from "../helpers/api";
import { restoreMatchMedia } from "../helpers/dom";
import { nullableInt64, nullableString } from "../helpers/fixtures";
import { describeLibraryRouteMotion } from "../helpers/library-route";
import { renderRoute } from "../helpers/render-route";

const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showSuccess: vi.fn(),
}));

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  ...toastMocks,
}));

function show(id: number, name: string, year: number) {
  return {
    id,
    name,
    poster_path: nullableString(),
    premiere_year: nullableInt64(year),
    certification: nullableString("TV-14"),
  };
}

function mockShowsFetch(options?: { statsRefreshFailure?: boolean }) {
  const libraryShows = [
    show(401, "Frost Harbor", 2026),
    show(402, "Halcyon Drift", 2024),
  ];
  let statsRequestCount = 0;

  return stubApi(
    {
      "/api/shows/stats": () => {
        statsRequestCount += 1;

        if (options?.statsRefreshFailure && statsRequestCount > 1) {
          return jsonResponse(apiFailure("Show stats are unavailable."));
        }

        return {
          total_shows: 3,
          total_seasons: 7,
          total_episodes: 42,
        };
      },
      [`/api/shows/library?page=1&per_page=${SHOWS_PER_PAGE}&sort=asc`]: {
        shows: libraryShows,
        total: libraryShows.length,
        page: 1,
        per_page: SHOWS_PER_PAGE,
        total_pages: 1,
        sort: "asc",
      },
      "/api/shows/genres": {
        genres: [
          {
            genre_id: 10,
            genre_tag: "Drama",
            show_count: 2,
            backdrop_path: nullableString("/drama-backdrop.jpg"),
          },
          {
            genre_id: 20,
            genre_tag: "Comedy",
            show_count: 1,
            backdrop_path: nullableString(),
          },
        ],
      },
      [`/api/shows/genres/10/shows?page=1&per_page=${SHOWS_PER_PAGE}&sort=asc`]: {
        shows: [show(403, "Northern Lights", 2019)],
        total: 1,
        page: 1,
        per_page: SHOWS_PER_PAGE,
        total_pages: 1,
        sort: "asc",
      },
    },
    { user: { name: "Show User", email: "shows@example.com" } },
  );
}

async function renderShowsRoute(
  initialEntry: string,
  options?: { statsRefreshFailure?: boolean },
) {
  const fetchMock = mockShowsFetch(options);

  return {
    fetchMock,
    ...(await renderRoute(initialEntry)),
  };
}

afterEach(() => {
  vi.clearAllTimers();
  restoreMatchMedia();
});

describe("tv shows route cards", () => {
  it("links each show to its details page without a play control", async () => {
    await renderShowsRoute("/tv-shows/");

    const frostHarbor = await screen.findByRole("link", {
      name: "Frost Harbor 2026",
    });

    expect(frostHarbor).toHaveAttribute("href", "/tv-shows/401");
    expect(
      screen.getByRole("link", { name: "Halcyon Drift 2024" }),
    ).toHaveAttribute("href", "/tv-shows/402");
    expect(screen.queryByRole("link", { name: /^Play / })).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Sorted A to Z, click to sort Z to A" }),
    ).toBeInTheDocument();
  });
});

describeLibraryRouteMotion({
  name: "tv shows",
  render: () => renderShowsRoute("/tv-shows/"),
  heading: "TV Show Library",
  stats: "Library statistics: 3 shows",
  firstTab: "All Shows",
  firstTabText: "Frost Harbor",
  otherTab: "Genres",
  otherTabContent: () => screen.getByRole("button", { name: /Drama/i }),
});

describe("tv shows route library refresh", () => {
  it("refreshes active show library queries without starting a scan", async () => {
    const user = userEvent.setup();

    const { fetchMock, queryClient } = await renderShowsRoute("/tv-shows/");

    const statsUrl = "/api/shows/stats";
    const libraryUrl = `/api/shows/library?page=1&per_page=${SHOWS_PER_PAGE}&sort=asc`;
    const scanUrl = "/api/settings/scan/shows";
    const inactiveDetailsKey = [SHOW_DETAILS_KEY, 999] as const;

    queryClient.setQueryData(
      inactiveDetailsKey,
      apiSuccess({ show: { id: 999, name: "Cached detail" } }),
    );

    const initialStatsCalls = countFetchRequests(fetchMock, statsUrl);
    const initialLibraryCalls = countFetchRequests(fetchMock, libraryUrl);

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
    expect(countFetchRequests(fetchMock, scanUrl)).toBe(0);
    expect(toastMocks.showSuccess).toHaveBeenCalledWith(
      "Library refreshed",
      "Show library data is up to date.",
    );
  });

  it("reports refresh failure when an active show query returns an API error envelope", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const user = userEvent.setup();

    const { queryClient } = await renderShowsRoute("/tv-shows/", {
      statsRefreshFailure: true,
    });

    await screen.findByRole("region", {
      name: "Library statistics: 3 shows",
    });

    await user.click(screen.getByRole("button", { name: "More options" }));
    await user.click(
      await screen.findByRole("menuitem", { name: "Refresh Library" }),
    );

    await waitFor(() => {
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
        "refresh the show library",
      );
    });

    expect(toastMocks.showSuccess).not.toHaveBeenCalled();
    expect(queryClient.getQueryData([SHOWS_STATS_KEY])).toMatchObject({
      error: true,
      message: "Show stats are unavailable.",
    });
    expect(error).toHaveBeenCalledExactlyOnceWith(
      "Failed to refresh show library:",
      expect.objectContaining({ message: "Show stats are unavailable." }),
    );
  });
});

describe("tv shows route genres", () => {
  it("filters by the selected genre and restores focus to its button after clearing", async () => {
    const user = userEvent.setup();

    await renderShowsRoute("/tv-shows/?tab=genres&genreId=10");

    expect(
      await screen.findByRole("link", { name: "Northern Lights 2019" }),
    ).toHaveAttribute("href", "/tv-shows/403");
    expect(screen.getByRole("list", { name: "TV show genres" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Drama/ })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByRole("button", { name: /Comedy/ })).toHaveAttribute(
      "aria-pressed",
      "false",
    );
    // The row beside Clear counts the list response (1), not the chip (2).
    const clearButton = screen.getByRole("button", { name: "Clear genre filter" });
    expect(
      within(clearButton.parentElement as HTMLElement).getByText("1 show"),
    ).toBeInTheDocument();

    await user.click(clearButton);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: /Drama/ })).toHaveFocus();
    });
    expect(
      screen.queryByRole("link", { name: "Northern Lights 2019" }),
    ).not.toBeInTheDocument();
  });

  it("offers View results for the selected genre", async () => {
    await renderShowsRoute("/tv-shows/?tab=genres&genreId=10");

    const heading = await screen.findByRole("heading", { level: 2, name: "Drama" });
    const viewResults = screen.getByRole("link", { name: "View results for Drama" });
    expect(viewResults).toHaveAttribute("href", `#${heading.id}`);
    expect(viewResults.parentElement).toBe(
      screen.getByRole("button", { name: /^Drama/ }).closest("li"),
    );
  });

  it("fills a genre's tile with its backdrop and leaves a genre without one bare", async () => {
    await renderShowsRoute("/tv-shows/?tab=genres");

    const drama = await screen.findByRole("button", { name: /Drama/ });
    expect(drama.querySelector("img")).toHaveAttribute(
      "src",
      "/api/tmdb/images/w500/drama-backdrop.jpg",
    );
    expect(drama).toHaveTextContent("Drama2 shows");

    const comedy = screen.getByRole("button", { name: /Comedy/ });
    expect(comedy.querySelector("img")).toBeNull();
    expect(comedy).toHaveTextContent("Comedy1 show");
  });
});
