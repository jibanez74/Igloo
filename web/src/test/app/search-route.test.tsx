import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  CONTENT_FADE_TRANSITION_MS,
  MOTION_SECTION_ENTER_CLASS,
  MOTION_SECTION_ENTER_DELAYED_CLASS,
  SEARCH_PER_PAGE,
} from "@/lib/constants";
import { jsonResponse, LIKED_TRACK_IDS_URL, requestURL, stubApi } from "../helpers/api";
import { audioPlayerActionsMock } from "../helpers/audio-player";
import { simpleMusician, trackListItem } from "../helpers/music";
import { readDocumentHead, renderRoute } from "../helpers/render-route";
import { restoreMatchMedia, setReducedMotionPreference } from "../helpers/dom";

vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));
vi.mock("@/hooks/useAudioPlayerNowPlaying", () => import("../helpers/audio-player"));

function mockSearchFetch() {
  return stubApi(
    {
      "/api/search?q=Casino": {
        query: "Casino",
        movies: {
          results: [
            {
              id: 7,
              title: "Casino Royale",
              poster_path: { String: "", Valid: false },
              year: { Int64: 2006, Valid: true },
              certification: { String: "PG-13", Valid: true },
            },
          ],
          total: 1,
        },
        shows: {
          results: [
            {
              id: 55,
              name: "Casino Nights",
              poster_path: { String: "", Valid: false },
              premiere_year: { Int64: 2001, Valid: true },
              certification: { String: "TV-MA", Valid: true },
            },
          ],
          total: 1,
        },
        albums: {
          results: [],
          total: 0,
        },
        musicians: {
          results: [],
          total: 0,
        },
        tracks: {
          results: [],
          total: 0,
        },
      },
      // Every page of the movies tab answers with the server-clamped page 3.
      "/api/search/movies": {
        query: "Casino",
        results: [
          {
            id: 7,
            title: "Casino Royale",
            poster_path: { String: "", Valid: false },
            year: { Int64: 2006, Valid: true },
            certification: { String: "PG-13", Valid: true },
          },
        ],
        total: 50,
        page: 3,
        per_page: SEARCH_PER_PAGE,
        total_pages: 3,
      },
      [`/api/search/shows?q=Casino&page=1&per_page=${SEARCH_PER_PAGE}`]: {
        query: "Casino",
        results: [
          {
            id: 55,
            name: "Casino Nights",
            poster_path: { String: "", Valid: false },
            premiere_year: { Int64: 2001, Valid: true },
            certification: { String: "TV-MA", Valid: true },
          },
        ],
        total: 1,
        page: 1,
        per_page: SEARCH_PER_PAGE,
        total_pages: 1,
      },
      [`/api/search/albums?q=Casino&page=1&per_page=${SEARCH_PER_PAGE}`]: {
        query: "Casino",
        results: [
          {
            id: 12,
            title: "Casino Original Soundtrack",
            cover: { String: "", Valid: false },
            musician: { String: "Various Artists", Valid: true },
            year: { Int64: 1995, Valid: true },
          },
        ],
        total: 1,
        page: 1,
        per_page: SEARCH_PER_PAGE,
        total_pages: 1,
      },
    },
    { user: { name: "Search User", email: "search@example.com" } },
  );
}

function emptySearch(query: string) {
  const none = { results: [], total: 0 };
  return { query, movies: none, shows: none, albums: none, musicians: none, tracks: none };
}

async function renderSearchRoute(initialEntry: string) {
  const fetchMock = mockSearchFetch();

  return { fetchMock, ...(await renderRoute(initialEntry)) };
}

afterEach(() => {
  vi.clearAllTimers();
  restoreMatchMedia();
});

describe("search route", () => {
  it("applies the base section entrance contract to the empty-search header", async () => {
    await renderSearchRoute("/search/");

    const heading = await screen.findByRole("heading", { name: "Search" });

    expect(heading.closest("header")?.className).toContain(
      MOTION_SECTION_ENTER_CLASS,
    );
    // No query of its own: the root description stays.
    expect(readDocumentHead()).toMatchObject({
      title: "Search - Igloo",
      description: expect.stringMatching(/^Igloo is your personal media center/),
      descriptionCount: 1,
    });
  });

  it("titles the page with the trimmed query", async () => {
    await renderSearchRoute("/search/?q=%20Casino%20&tab=all");

    await screen.findByRole("heading", { name: /Search results for/i });
    expect(readDocumentHead()).toMatchObject({
      title: "Search: Casino - Igloo",
      description: 'Search results in your Igloo library for "Casino".',
      descriptionCount: 1,
    });
  });

  it("adds the kind of result and its page to the title", async () => {
    await renderSearchRoute("/search/?q=Casino&tab=movies&page=3");

    await screen.findByRole("heading", { name: /Search results for/i });
    expect(readDocumentHead().title).toBe("Search: Casino in Movies, page 3 - Igloo");
  });

  it("applies section entrance contracts to the results header and stable tabs root", async () => {
    await renderSearchRoute("/search/?q=Casino&tab=all");

    const heading = await screen.findByRole("heading", {
      name: /Search results for/i,
    });
    const tabsRoot = screen.getByRole("tablist").closest('[data-slot="tabs"]');

    expect(heading.closest("header")?.className).toContain(
      MOTION_SECTION_ENTER_CLASS,
    );
    expect(tabsRoot?.className).toContain(MOTION_SECTION_ENTER_DELAYED_CLASS);
    expect(
      screen.getByRole("tabpanel", { name: "All" }).firstElementChild
        ?.className,
    ).toContain(MOTION_SECTION_ENTER_CLASS);
  });

  it("shows the server-clamped page for overlarge requested pages", async () => {
    const { fetchMock, router } = await renderSearchRoute(
      "/search/?q=Casino&tab=movies&page=999",
    );

    expect(await screen.findByText("Casino Royale")).toBeInTheDocument();
    expect(screen.getByText("50 movies")).toBeInTheDocument();
    expect(screen.getByText("Page 3 of 3")).toBeInTheDocument();

    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        `/api/search/movies?q=Casino&page=999&per_page=${SEARCH_PER_PAGE}`,
        expect.objectContaining({
          credentials: "include",
          method: "GET",
        }),
      );
    });

    await waitFor(() => {
      expect(router.state.location.search).toMatchObject({
        q: "Casino",
        tab: "movies",
        page: 3,
      });
    });
  });

  // The query a new search leaves behind has no observer, so its request is
  // aborted instead of finishing for nobody.
  it("aborts a search that a newer one replaces before it answers", async () => {
    const { router } = await renderSearchRoute("/search/?q=Casino&tab=all");
    await screen.findByText("Casino Royale");

    let slowSignal: AbortSignal | null | undefined;
    const suiteFetch = globalThis.fetch;
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = requestURL(input);
        if (url === "/api/search?q=Slow") {
          slowSignal = init?.signal;
          return new Promise<Response>(() => {});
        }
        if (url !== "/api/search?q=Fast") {
          return suiteFetch(input, init);
        }
        return jsonResponse({ error: false, data: emptySearch("Fast") });
      }),
    );

    await router.navigate({ to: "/search", search: { q: "Slow", tab: "all" } });
    await waitFor(() => expect(slowSignal).toBeInstanceOf(AbortSignal));
    expect(slowSignal?.aborted).toBe(false);

    await router.navigate({ to: "/search", search: { q: "Fast", tab: "all" } });

    await waitFor(() => expect(slowSignal?.aborted).toBe(true));
  });

  it("links show results to the show details route", async () => {
    await renderSearchRoute("/search/?q=Casino&tab=shows");

    const showLink = await screen.findByRole("link", {
      name: "Casino Nights 2001",
    });

    expect(showLink).toHaveAttribute("href", "/tv-shows/55");
    expect(screen.getByText("1 show")).toBeInTheDocument();
  });

  it("switches tabs without waiting when reduced motion is enabled", async () => {
    setReducedMotionPreference(true);
    const user = userEvent.setup();
    const setTimeoutSpy = vi.spyOn(window, "setTimeout");

    await renderSearchRoute("/search/?q=Casino&tab=all");

    await user.click(screen.getByRole("tab", { name: "Albums" }));

    await waitFor(() => {
      expect(screen.getByText("Casino Original Soundtrack")).toBeInTheDocument();
    });
    expect(
      setTimeoutSpy.mock.calls.some(
        ([, delay]) => delay === CONTENT_FADE_TRANSITION_MS,
      ),
    ).toBe(false);
  });
});

function categoryPage<T>(results: T[], { page = 1, total = results.length, totalPages = 1 } = {}) {
  return { query: "Casino", results, total, page, per_page: SEARCH_PER_PAGE, total_pages: totalPages };
}

const categoryURL = (kind: string, page = 1) =>
  `/api/search/${kind}?q=Casino&page=${page}&per_page=${SEARCH_PER_PAGE}`;

describe("search route category tabs", () => {
  it("plays a track result with the results around it as the queue", async () => {
    const tracks = [
      trackListItem({ id: 1, title: "Casino Theme" }),
      trackListItem({ id: 2, title: "Casino Reprise" }),
    ];
    stubApi({
      [categoryURL("tracks")]: categoryPage(tracks),
      [LIKED_TRACK_IDS_URL]: { liked_track_ids: [] },
    });
    const user = userEvent.setup();
    await renderRoute("/search/?q=Casino&tab=tracks");

    const list = await screen.findByRole("list", { name: "Track results" });
    await user.click(within(list).getByRole("button", { name: "Play Casino Reprise" }));

    expect(audioPlayerActionsMock.playTracks).toHaveBeenCalledExactlyOnceWith(tracks, {
      startTrackId: 2,
    });
  });

  it("says when a category has no matches", async () => {
    stubApi({ [categoryURL("musicians")]: categoryPage([]) });
    await renderRoute("/search/?q=Casino&tab=musicians");

    expect(await screen.findByText("No musicians match ‘Casino’.")).toBeInTheDocument();
  });

  it("moves to the next page of a category", async () => {
    stubApi({
      [categoryURL("musicians")]: categoryPage(
        [simpleMusician({ id: 3, name: "Casino Band" })],
        { total: 2, totalPages: 2 },
      ),
      [categoryURL("musicians", 2)]: categoryPage(
        [simpleMusician({ id: 4, name: "Casino Quartet" })],
        { page: 2, total: 2, totalPages: 2 },
      ),
    });
    const user = userEvent.setup();
    const { router } = await renderRoute("/search/?q=Casino&tab=musicians");

    expect(await screen.findByText("Casino Band")).toBeInTheDocument();
    expect(screen.getByText("Page 1 of 2")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Go to next page" }));

    expect(await screen.findByText("Casino Quartet")).toBeInTheDocument();
    expect(screen.getByText("Page 2 of 2")).toBeInTheDocument();
    expect(router.state.location.search).toMatchObject({ tab: "musicians", page: 2 });
  });

  it("moves focus to the results heading while the next page loads and after", async () => {
    let release: () => void = () => {};
    const held = new Promise<void>(resolve => {
      release = resolve;
    });
    stubApi({
      [categoryURL("musicians")]: categoryPage(
        [simpleMusician({ id: 3, name: "Casino Band" })],
        { total: 2, totalPages: 2 },
      ),
      [categoryURL("musicians", 2)]: async () => {
        await held;
        return categoryPage([simpleMusician({ id: 4, name: "Casino Quartet" })], {
          page: 2,
          total: 2,
          totalPages: 2,
        });
      },
    });
    const user = userEvent.setup();
    await renderRoute("/search/?q=Casino&tab=musicians");

    await user.click(await screen.findByRole("button", { name: "Go to next page" }));

    expect(
      await screen.findByRole("status", { name: /Loading search results/ }),
    ).toBeInTheDocument();
    const heading = screen.getByRole("heading", { level: 2, name: "Musicians" });
    expect(heading).toHaveFocus();

    release();
    expect(await screen.findByText("Casino Quartet")).toBeInTheDocument();
    expect(heading).toHaveFocus();
    expect(heading).toHaveTextContent("2 musicians");
  });

  it("keeps focus on the results heading when the next page fails", async () => {
    stubApi({
      [categoryURL("musicians")]: categoryPage(
        [simpleMusician({ id: 3, name: "Casino Band" })],
        { total: 2, totalPages: 2 },
      ),
      [categoryURL("musicians", 2)]: () =>
        jsonResponse({ error: true, message: "search index busy" }, 503),
    });
    const user = userEvent.setup();
    await renderRoute("/search/?q=Casino&tab=musicians");
    await screen.findByText(/^Showing 1 musician, page 1 of 2/);

    await user.click(await screen.findByRole("button", { name: "Go to next page" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load musicians.");
    expect(screen.getByRole("heading", { level: 2, name: "Musicians" })).toHaveFocus();
    // The live region does not keep the last page's results over the failure.
    expect(screen.queryByText(/^Showing 1 musician/)).not.toBeInTheDocument();
  });

  it("offers to retry a category that failed to load", async () => {
    let fail = true;
    stubApi({
      [categoryURL("albums")]: () =>
        fail
          ? jsonResponse({ error: true, message: "search index busy" }, 503)
          : categoryPage([{
              id: 12,
              title: "Casino Original Soundtrack",
              cover: { String: "", Valid: false },
              musician: { String: "Various Artists", Valid: true },
              year: { Int64: 1995, Valid: true },
            }]),
    });
    const user = userEvent.setup();
    await renderRoute("/search/?q=Casino&tab=albums");

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load albums.");
    fail = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByText("Casino Original Soundtrack")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("offers to retry a search that failed", async () => {
    let fail = true;
    stubApi({
      "/api/search?q=Casino": () =>
        fail
          ? jsonResponse({ error: true, message: "search index busy" }, 503)
          : emptySearch("Casino"),
    });
    const user = userEvent.setup();
    await renderRoute("/search/?q=Casino");

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t run that search.");
    fail = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(
      await screen.findByText("No results found for ‘Casino’. Try a different search term."),
    ).toBeInTheDocument();
  });
});
