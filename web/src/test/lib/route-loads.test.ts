import { MutationObserver, onlineManager, QueryObserver } from "@tanstack/react-query";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import {
  MOVIES_INDEX_DEFAULT_SEARCH,
  MUSIC_INDEX_DEFAULT_SEARCH,
  SHOWS_INDEX_DEFAULT_SEARCH,
} from "@/lib/constants";
import { takeFailedOffline } from "@/lib/failed-offline";
import { ApiFailureError } from "@/lib/is-api-failure";
import { loadOnEntry, loadStatic } from "@/lib/route-loads";
import { authUserQueryOpts, showDetailsQueryOpts, showsGenresQueryOpts } from "@/lib/query-opts";
import { Route as MoviesRoute } from "@/routes/_auth/_session/movies/index";
import { Route as MusicRoute } from "@/routes/_auth/_session/music/index";
import { Route as SearchRoute } from "@/routes/_auth/_session/search/index";
import { Route as ShowDetailsRoute } from "@/routes/_auth/_session/tv-shows/$id/index";
import { Route as TvShowsRoute } from "@/routes/_auth/_session/tv-shows/index";
import { apiSuccess, deferred, deferredResponse, jsonResponse, requestURL } from "../helpers/api";
import { createTestQueryClient } from "../helpers/render";
import { SEASONS, SHOW_ID, showDetails } from "../helpers/show-details";

const NEVER = new Promise<never>(() => {});

// Resolves to whether `promise` fulfilled once the event loop has drained,
// which is all an unawaited load needs, and rethrows a rejection. Timers are
// fake, so a hanging request's own deadline never fires.
async function settles(promise: Promise<unknown>) {
  let settled = false;
  let failure: { error: unknown } | null = null;
  promise.then(
    () => (settled = true),
    (error: unknown) => (failure = { error }),
  );
  await vi.advanceTimersByTimeAsync(0);

  if (failure) throw (failure as { error: unknown }).error;
  return settled;
}

beforeEach(() => {
  vi.useFakeTimers();
});

describe("loadOnEntry", () => {
  it.each(["enter", "preload"] as const)("waits for every load on %s", async cause => {
    expect(await settles(loadOnEntry(cause, [Promise.resolve(), NEVER]))).toBe(false);
  });

  it("starts the loads without waiting when the route stays", async () => {
    expect(await settles(loadOnEntry("stay", [NEVER]))).toBe(true);
  });

  it("swallows a failed in-page load, which the page's query reports", async () => {
    const unhandled = vi.fn();
    process.on("unhandledRejection", unhandled);

    try {
      await loadOnEntry("stay", [Promise.reject(new Error("offline"))]);
      await vi.advanceTimersByTimeAsync(0);

      expect(unhandled).not.toHaveBeenCalled();
    } finally {
      process.off("unhandledRejection", unhandled);
    }
  });
});

// A request made without a connection waits for one, and so would the page
// whose loader reads it.
describe("a loader's read without a connection", () => {
  const details = () => showDetailsQueryOpts(SHOW_ID);

  function goOffline() {
    onTestFinished(() => onlineManager.setOnline(true));
    onlineManager.setOnline(false);
    const fetchMock = vi.fn<(input: RequestInfo | URL) => Promise<Response>>(() =>
      jsonResponse(apiSuccess(showDetails())),
    );
    vi.stubGlobal("fetch", fetchMock);
    return fetchMock;
  }

  const thrownBy = (read: () => unknown) => {
    try {
      read();
    } catch (thrown) {
      return thrown;
    }
    return undefined;
  };

  it("fails at once, marked for the card's retry, when nothing is cached", () => {
    const fetchMock = goOffline();

    const failure = thrownBy(() => loadStatic(createTestQueryClient(), details()));

    expect(failure).toBeInstanceOf(ApiFailureError);
    expect(takeFailedOffline(failure)).toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("leaves the request to go out when the connection is back, and no rejection behind", async () => {
    const unhandled = vi.fn();
    process.on("unhandledRejection", unhandled);
    onTestFinished(() => void process.off("unhandledRejection", unhandled));
    const fetchMock = goOffline();
    const queryClient = createTestQueryClient();
    queryClient.mount();
    onTestFinished(() => queryClient.unmount());
    thrownBy(() => loadStatic(queryClient, details()));

    onlineManager.setOnline(true);
    await vi.advanceTimersByTimeAsync(0);

    expect(fetchMock).toHaveBeenCalledOnce();
    expect(queryClient.getQueryData(details().queryKey)).toEqual(apiSuccess(showDetails()));
    // What a sign-out does to a request still waiting.
    onlineManager.setOnline(false);
    thrownBy(() => loadStatic(queryClient, showDetailsQueryOpts(SHOW_ID + 1)));
    queryClient.clear();
    await vi.advanceTimersByTimeAsync(0);
    expect(unhandled).not.toHaveBeenCalled();
  });

  // A page that leaves cancels its request, and a read that joined it is
  // left behind when a later read of the same loader fails.
  it("leaves no rejection behind for a read that an earlier one joined", async () => {
    const unhandled = vi.fn();
    process.on("unhandledRejection", unhandled);
    onTestFinished(() => void process.off("unhandledRejection", unhandled));
    stubHangingFetch();
    const queryClient = createTestQueryClient();
    void loadStatic(queryClient, details());
    goOffline();
    thrownBy(() => loadStatic(queryClient, showDetailsQueryOpts(SHOW_ID + 1)));

    void queryClient.cancelQueries({ queryKey: details().queryKey });
    await vi.advanceTimersByTimeAsync(0);

    expect(unhandled).not.toHaveBeenCalled();
  });

  // TanStack Query sends what the reader did offline first, and holds the
  // reads back until that is through: the connection is there, and a card
  // that tried again for it would be back at once, over and over.
  it("waits once the connection is back, also behind a change made offline", async () => {
    const fetchMock = goOffline();
    const queryClient = createTestQueryClient();
    queryClient.mount();
    onTestFinished(() => queryClient.unmount());
    const sent = deferred<null>();
    void new MutationObserver(queryClient, { mutationFn: () => sent.promise }).mutate();
    expect(thrownBy(() => loadStatic(queryClient, details()))).toBeInstanceOf(ApiFailureError);

    onlineManager.setOnline(true);
    await vi.advanceTimersByTimeAsync(0);
    expect(queryClient.getQueryState(details().queryKey)?.fetchStatus).toBe("paused");
    const load = loadStatic(queryClient, details());

    expect(fetchMock).not.toHaveBeenCalled();
    sent.resolve(null);
    await vi.advanceTimersByTimeAsync(0);
    await expect(load).resolves.toEqual(apiSuccess(showDetails()));
  });

  it("answers from the cache", async () => {
    const fetchMock = goOffline();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(details().queryKey, apiSuccess(showDetails()));

    await expect(loadStatic(queryClient, details())).resolves.toEqual(apiSuccess(showDetails()));
    expect(fetchMock).not.toHaveBeenCalled();
  });

  // The page's own refetch of what it shows waits for the connection too.
  it("answers from the cache while a refetch of it waits", async () => {
    goOffline();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(details().queryKey, apiSuccess(showDetails()), { updatedAt: 1 });
    const observer = new QueryObserver(queryClient, details());
    onTestFinished(observer.subscribe(() => {}));
    expect(queryClient.getQueryState(details().queryKey)?.fetchStatus).toBe("paused");

    await expect(loadStatic(queryClient, details())).resolves.toEqual(apiSuccess(showDetails()));
  });

  // The session check runs without a connection and reports its own failure.
  it("lets a request through that does not wait for a connection", async () => {
    const fetchMock = goOffline();

    await loadStatic(createTestQueryClient(), authUserQueryOpts());

    expect(fetchMock).toHaveBeenCalledOnce();
  });

  it("is awaited as before with a connection", async () => {
    vi.stubGlobal("fetch", vi.fn(() => jsonResponse(apiSuccess(showDetails()))));

    await expect(loadStatic(createTestQueryClient(), details())).resolves.toEqual(
      apiSuccess(showDetails()),
    );
  });

  // An in-page navigation does not await its loads, and would wait in the
  // page's skeleton instead.
  it.each(["enter", "stay"] as const)("fails the TV shows loader on %s", async cause => {
    goOffline();
    const load = runLoader(TvShowsRoute, {
      context: { queryClient: createTestQueryClient() },
      cause,
      deps: { ...SHOWS_INDEX_DEFAULT_SEARCH },
    });

    await expect(load).rejects.toBeInstanceOf(ApiFailureError);
  });

  // The season is asked for beside the details, before the loader knows
  // that the show has it.
  it("still sends a cached show's missing season to its first one", async () => {
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(details().queryKey, apiSuccess(showDetails()));
    goOffline();

    const load = runLoader(ShowDetailsRoute, {
      context: { queryClient },
      cause: "enter",
      params: { id: String(SHOW_ID) },
      deps: { season: 9 },
    });

    await expect(load).rejects.toMatchObject({
      options: { search: { season: SEASONS[0].season_number } },
    });
  });

  it("fails a cached show's season that is not cached", async () => {
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(details().queryKey, apiSuccess(showDetails()));
    goOffline();

    const load = runLoader(ShowDetailsRoute, {
      context: { queryClient },
      cause: "stay",
      params: { id: String(SHOW_ID) },
      deps: { season: SEASONS[1].season_number },
    });

    await expect(load).rejects.toBeInstanceOf(ApiFailureError);
  });
});

type RouteWithLoader = { options: { loader?: unknown } };

function runLoader(route: RouteWithLoader, ctx: Record<string, unknown>) {
  const loader = route.options.loader as (ctx: never) => Promise<unknown>;

  return loader(ctx as never);
}

// Each fetch hangs, so a loader settles only if it does not wait for one.
function stubHangingFetch() {
  vi.stubGlobal("fetch", vi.fn(() => NEVER));
}

describe("in-page navigations do not wait for the page's queries", () => {
  // Every index and search dep, so the loaders pick the branch that loads the
  // most: a genre, the liked view, a category tab.
  const INDEX_LOADS: [string, RouteWithLoader, Record<string, unknown>][] = [
    [
      "movies",
      MoviesRoute,
      {
        allPage: 2,
        sort: "title",
        tab: "playlists",
        genreId: 0,
        genresPage: 1,
        playlistsView: "liked",
        playlistsPage: 1,
      },
    ],
    [
      "TV shows",
      TvShowsRoute,
      { allPage: 1, sort: "title", tab: "genres", genreId: 3, genresPage: 2 },
    ],
    [
      "music",
      MusicRoute,
      {
        tab: "playlists",
        albumsPage: 2,
        musiciansPage: 1,
        playlistsView: "liked",
        likedTracksPage: 2,
      },
    ],
    ["search, all tab", SearchRoute, { q: "frost", tab: "all", page: 1 }],
    ["search, a category", SearchRoute, { q: "frost", tab: "movies", page: 9 }],
  ];

  it.each(INDEX_LOADS)("the %s loader settles at once on stay", async (_name, route, deps) => {
    stubHangingFetch();
    const queryClient = createTestQueryClient();
    // Where a picked genre's name comes from: on show while it is picked.
    queryClient.setQueryData(showsGenresQueryOpts().queryKey, apiSuccess({ genres: [] }));

    expect(await settles(runLoader(route, { context: { queryClient }, cause: "stay", deps }))).toBe(true);
  });

  it.each(INDEX_LOADS)("the %s loader waits when the page is entered", async (_name, route, deps) => {
    stubHangingFetch();
    const queryClient = createTestQueryClient();

    expect(await settles(runLoader(route, { context: { queryClient }, cause: "enter", deps }))).toBe(false);
  });

  // The list the genre was picked from can have left the cache since.
  it.each([
    ["movies", MoviesRoute, MOVIES_INDEX_DEFAULT_SEARCH, "/api/movies/genres"],
    ["TV shows", TvShowsRoute, SHOWS_INDEX_DEFAULT_SEARCH, "/api/shows/genres"],
  ] as const)("a switch back to a picked genre of %s waits for its name", async (_name, route, search, path) => {
    const genres = deferredResponse();
    vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) =>
      requestURL(input) === path ? genres.promise : new Promise<Response>(() => {}),
    ));
    const load = runLoader(route, {
      context: { queryClient: createTestQueryClient() },
      cause: "stay",
      deps: { ...search, tab: "genres", genreId: 10 },
    });

    expect(await settles(load)).toBe(false);
    genres.resolve(jsonResponse(apiSuccess({ genres: [{ genre_id: 10, genre_tag: "Action" }] })));
    await expect(load).resolves.toEqual({ genre: "Action" });
  });

  // The show's details stay awaited (its head and the season redirect read
  // them); only the selected season's episodes are left to the episode list.
  function showLoad(cause: "enter" | "stay") {
    stubHangingFetch();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData(showDetailsQueryOpts(SHOW_ID).queryKey, apiSuccess(showDetails()));

    return runLoader(ShowDetailsRoute, {
      context: { queryClient },
      cause,
      params: { id: String(SHOW_ID) },
      deps: { season: 2 },
    });
  }

  it("a season switch returns the show's head data without its episodes", async () => {
    const load = showLoad("stay");

    expect(await settles(load)).toBe(true);
    await expect(load).resolves.toEqual({
      show: {
        title: "Frost Harbor",
        year: 2024,
        overview: "A harbor freezes and a town changes with it.",
      },
      season: 2,
    });
  });

  it("entering a show waits for the selected season's episodes", async () => {
    expect(await settles(showLoad("enter"))).toBe(false);
  });
});

describe("index loaders warm only the tab on show", () => {
  async function warmedPaths(route: RouteWithLoader, deps: Record<string, unknown>) {
    const fetchMock = vi.fn<(input: RequestInfo | URL) => Promise<Response>>(
      () => jsonResponse({ error: false, data: {} }),
    );
    vi.stubGlobal("fetch", fetchMock);
    const queryClient = createTestQueryClient();

    await runLoader(route, { context: { queryClient }, cause: "enter", deps });

    return fetchMock.mock.calls.map(([input]) => requestURL(input).split("?")[0]);
  }

  it("skips the movies All list on the Genres tab", async () => {
    const paths = await warmedPaths(MoviesRoute, {
      ...MOVIES_INDEX_DEFAULT_SEARCH,
      tab: "genres",
    });

    expect(paths).toContain("/api/movies/stats");
    expect(paths).toContain("/api/movies/genres");
    expect(paths).not.toContain("/api/movies/library");
  });

  it("warms the liked movies, not the playlists list, in the liked view", async () => {
    const paths = await warmedPaths(MoviesRoute, {
      ...MOVIES_INDEX_DEFAULT_SEARCH,
      tab: "playlists",
      playlistsView: "liked",
    });

    expect(paths).toContain("/api/movies/liked");
    expect(paths).not.toContain("/api/movies/playlists");
    expect(paths).not.toContain("/api/movies/library");
  });

  it("skips the TV shows All list on the Genres tab", async () => {
    const paths = await warmedPaths(TvShowsRoute, {
      ...SHOWS_INDEX_DEFAULT_SEARCH,
      tab: "genres",
    });

    expect(paths).toContain("/api/shows/genres");
    expect(paths).not.toContain("/api/shows/library");
  });

  it("warms the music tab on show instead of the album and musician grids", async () => {
    const paths = await warmedPaths(MusicRoute, {
      ...MUSIC_INDEX_DEFAULT_SEARCH,
      tab: "tracks",
    });

    expect(paths).toContain("/api/music/stats");
    expect(paths).toContain("/api/music/tracks");
    expect(paths).not.toContain("/api/music/albums");
    expect(paths).not.toContain("/api/music/musicians");
  });
});
