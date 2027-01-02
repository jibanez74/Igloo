import { MutationObserver, onlineManager, type QueryClient } from "@tanstack/react-query";
import { lazyRouteComponent } from "@tanstack/react-router";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { authUserQueryOpts, showsStatsQueryOpts } from "@/lib/query-opts";
import { Route as MoviePlayRoute } from "@/routes/_auth/_session/movies/$id/play";
import { Route as TrailerRoute } from "@/routes/_auth/_session/trailer";
import { Route as EpisodePlayRoute } from "@/routes/_auth/_session/tv-shows/$id/episodes/$episodeId/play";
import { Route as TvShowsRoute } from "@/routes/_auth/_session/tv-shows/index";
import { Route as WatchRoomRoute } from "@/routes/_auth/_session/watch-rooms/$id";
import {
  apiFailure,
  deferred,
  jsonResponse,
  requestURL,
  stubApi,
  type StubApiRequest,
} from "../helpers/api";
import { stubMediaElement } from "../helpers/dom";
import { authUser, nullableInt64, nullableString } from "../helpers/fixtures";
import { queueTrack, trackListItem } from "../helpers/music";
import { renderRoute } from "../helpers/render-route";

/** The music library's Tracks tab, with a server that can be taken away. */
async function openMusicLibrary() {
  const api = stubApi(
    {
      "/api/spotify/status": { available: false },
      "/api/music/album-search/status": { available: false },
      "/api/music/stats": { total_albums: 1, total_tracks: 1, total_musicians: 1 },
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
      "/api/music/tracks": ({ search }: StubApiRequest) => ({
        tracks: [trackListItem({ id: 1, title: "Alabaster" })],
        total: 1,
        offset: 0,
        limit: Number(search.get("limit")),
        has_more: false,
      }),
      "/api/music/albums": {
        albums: [
          { id: 9, title: "Glacier Sessions", musician: nullableString("The Band"), cover: nullableString(), year: nullableInt64(2020) },
        ],
        total: 1,
        page: 1,
        per_page: 24,
        total_pages: 1,
      },
      "/api/music/tracks/shuffle": {
        tracks: [queueTrack(1, { title: "Alabaster" }), queueTrack(2, { title: "Basalt" })],
      },
      "/api/shows/stats": { total_shows: 1, total_seasons: 1, total_episodes: 1 },
      "/api/shows/library": {
        shows: [
          {
            id: 5,
            name: "Harbor Lights",
            poster_path: nullableString(),
            premiere_year: nullableInt64(2020),
            certification: nullableString(),
          },
        ],
        total: 1,
        page: 1,
        per_page: 24,
        total_pages: 1,
      },
    },
    // The pages the tests move to are not what they check.
    { shell: true, onUnhandled: () => {} },
  );
  const server: { answer?: (input: RequestInfo | URL) => Promise<Response> } = {};
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) =>
    server.answer ? server.answer(input) : api(input, init),
  );
  const view = await renderRoute("/music?tab=tracks");
  return { ...view, server, api };
}

/** The music library with its shuffle playing in the mini bar. */
async function playMusic() {
  const view = await openMusicLibrary();
  fireEvent.click(await screen.findByRole("button", { name: "Shuffle all tracks" }));
  const audio = await waitFor(() => {
    const element = document.querySelector("audio");
    expect(element).not.toBeNull();
    return element!;
  });
  fireEvent.click(screen.getByRole("button", { name: /^Minimize player/ }));
  return { ...view, audio };
}

/** Minimizing hands focus to the mini bar a moment later. */
async function playMusicFocused() {
  const view = await playMusic();
  await waitFor(() => expect(screen.getByRole("button", { name: /^Expand player/ })).toHaveFocus());
  return view;
}

/** Past the minute in which the guard answers from the cache. */
function ageSessionCheck(queryClient: QueryClient) {
  queryClient
    .getQueryCache()
    .find({ queryKey: authUserQueryOpts().queryKey, exact: true })
    ?.setState({ dataUpdatedAt: Date.now() - 2 * 60_000 });
}

// What the failures under test log; anything else still fails the test.
const EXPECTED_LOGS = /apiRequest failed: \/api\/auth\/user|ApiFailureError: 500|Error in route match|Error: crash/;

describe("music while the shell's session check fails", () => {
  beforeEach(() => {
    stubMediaElement();
    for (const level of ["error", "warn"] as const) {
      const report = console[level];
      vi.spyOn(console, level).mockImplementation((...args) => {
        if (!args.some(arg => EXPECTED_LOGS.test(String(arg)))) report(...args);
      });
    }
  });

  it.each([
    ["Try again", () => fireEvent.click(screen.getByRole("button", { name: "Try again" }))],
    [
      "the sidebar",
      () => fireEvent.click(screen.getAllByRole("link", { name: "TV Shows" })[0]),
    ],
  ])("keeps the player, and %s opens the page once the server is back", async (_name, reopen) => {
    const { router, queryClient, server, audio } = await playMusic();
    ageSessionCheck(queryClient);
    server.answer = () => Promise.reject(new TypeError("Failed to fetch"));

    await act(() => router.navigate({ to: "/" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Couldn’t load Igloo.");
    expect(document.querySelector("audio")).toBe(audio);

    // The last check has failed by now.
    await act(() => router.navigate({ to: "/tv-shows" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
    expect(document.querySelector("audio")).toBe(audio);

    server.answer = undefined;
    reopen();
    expect(await screen.findByRole("link", { name: /Harbor Lights/ })).toBeInTheDocument();
    expect(screen.queryByText("Couldn’t load Igloo.")).toBeNull();
    expect(document.querySelector("audio")).toBe(audio);
    fireEvent.click(screen.getByRole("button", { name: "Next track" }));
    expect(await screen.findAllByRole("button", { name: /Basalt/ })).not.toHaveLength(0);
  });

  it("says so at once when the browser is offline, and opens the page when the connection is back", async () => {
    onTestFinished(() => onlineManager.setOnline(true));
    const { router, queryClient, server, audio } = await playMusic();
    ageSessionCheck(queryClient);
    onlineManager.setOnline(false);
    server.answer = () => Promise.reject(new TypeError("Failed to fetch"));

    act(() => void router.navigate({ to: "/tv-shows" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
    expect(document.querySelector("audio")).toBe(audio);

    server.answer = undefined;
    act(() => onlineManager.setOnline(true));
    expect(await screen.findByRole("link", { name: /Harbor Lights/ })).toBeInTheDocument();
    expect(screen.queryByText("Couldn’t load Igloo.")).toBeNull();
    expect(document.querySelector("audio")).toBe(audio);
  });

  // The card cannot hear a connection that came back before it was shown.
  it("checks again once when the connection came back while the offline check failed", async () => {
    onTestFinished(() => onlineManager.setOnline(true));
    const { router, queryClient, server } = await playMusic();
    const invalidate = vi.spyOn(router, "invalidate");
    ageSessionCheck(queryClient);
    onlineManager.setOnline(false);
    let asked = 0;
    // The browser is back online and the server is still away.
    server.answer = () => {
      asked += 1;
      onlineManager.setOnline(true);
      return Promise.reject(new TypeError("Failed to fetch"));
    };

    await act(() => router.navigate({ to: "/tv-shows" }));

    await waitFor(() => expect(invalidate).toHaveBeenCalled());
    // The retry's own check fails with the browser online: no third one.
    await waitFor(() => expect(asked).toBeGreaterThan(1));
    await waitFor(() => expect(router.state.status).toBe("idle"));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
    expect(invalidate).toHaveBeenCalledOnce();
  });

  it("shows the failure without waiting for the page's own requests", async () => {
    const { router, queryClient, server } = await playMusic();
    ageSessionCheck(queryClient);
    const asked: string[] = [];
    server.answer = input => {
      asked.push(requestURL(input));
      return asked.length === 1
        ? Promise.reject(new TypeError("Failed to fetch"))
        : new Promise(() => {});
    };

    await act(() => router.navigate({ to: "/tv-shows" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
    expect(asked).toEqual(["/api/auth/user"]);
  });

  it("keeps the sidebar and header when the page has none of its own", async () => {
    const { router, queryClient, server } = await playMusic();
    ageSessionCheck(queryClient);
    server.answer = () => Promise.reject(new TypeError("Failed to fetch"));

    await act(() => router.navigate({ to: "/watch-rooms/$id", params: { id: 7 } }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
    expect(document.querySelector("[data-immersive]")).toBeNull();
    expect(screen.getByRole("search")).toBeInTheDocument();

    // Nor while the retry is under way.
    let fail = () => {};
    server.answer = () =>
      new Promise((_resolve, reject) => {
        fail = () => reject(new TypeError("Failed to fetch"));
      });
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Loading...")).toBeVisible();
    expect(document.querySelector("[data-immersive]")).toBeNull();
    expect(screen.getByRole("search")).toBeInTheDocument();

    fail();
    expect(await screen.findByRole("alert")).toBeVisible();
  });

  describe("focus on Try again", () => {
    // What the reader's next press does: the hold outlives a test.
    afterEach(() => {
      fireEvent.keyDown(document.body);
    });

    const failingGuard = async () => {
      const view = await playMusicFocused();
      ageSessionCheck(view.queryClient);
      let attempts = 0;
      view.server.answer = () => {
        attempts += 1;
        return Promise.reject(new TypeError("Failed to fetch"));
      };
      await act(() => view.router.navigate({ to: "/tv-shows" }));
      await screen.findByRole("alert");
      return { ...view, attempts: () => attempts };
    };

    const crashingPage = async () => {
      const view = await playMusicFocused();
      const { component } = TvShowsRoute.options;
      onTestFinished(() => void TvShowsRoute.update({ component }));
      let attempts = 0;
      TvShowsRoute.update({
        component: () => {
          attempts += 1;
          throw new Error("crash");
        },
      });
      await act(() => view.router.navigate({ to: "/tv-shows" }));
      await screen.findByRole("alert");
      return { ...view, attempts: () => attempts };
    };

    const blur = () => act(() => (document.activeElement as HTMLElement).blur());

    // The card may come back as a new one, more than once, or stay.
    const retried = async ({ router, attempts }: Awaited<ReturnType<typeof failingGuard>>, from: number) => {
      await waitFor(() => expect(attempts()).toBeGreaterThan(from));
      await waitFor(() => expect(router.state.status).toBe("idle"));
      return screen.findByRole("button", { name: "Try again" });
    };

    it.each([
      ["the server is still away", failingGuard],
      ["the page crashes again", crashingPage],
    ])("comes back to the button when %s", async (_name, open) => {
      const user = userEvent.setup();
      const view = await open();
      const from = view.attempts();
      screen.getByRole("button", { name: "Try again" }).focus();

      await user.keyboard("{Enter}");

      await retried(view, from);
      await waitFor(() => expect(screen.getByRole("button", { name: "Try again" })).toHaveFocus());
    });

    // A screen reader moves focus without a key the page hears.
    it("stays where the reader has moved it while the retry ran", async () => {
      const user = userEvent.setup();
      const view = await failingGuard();
      let fail = () => {};
      let asked = 0;
      view.server.answer = () =>
        new Promise((_resolve, reject) => {
          asked += 1;
          fail = () => reject(new TypeError("Failed to fetch"));
        });
      screen.getByRole("button", { name: "Try again" }).focus();
      await user.keyboard("{Enter}");
      await waitFor(() => expect(asked).toBe(1));

      const search = screen.getByRole("searchbox");
      act(() => search.focus());
      fail();

      await waitFor(() => expect(view.router.state.status).toBe("idle"));
      await screen.findByRole("button", { name: "Try again" });
      expect(search).toHaveFocus();
    });

    it.each([
      ["pressed something else", () => fireEvent.keyDown(document.body, { key: "Shift" })],
      // A screen reader can click a link without a key or pointer press.
      ["clicked something else", () => fireEvent.click(document.body)],
      // Back and Forward in the browser's toolbar send the page no press.
      ["stepped through the browser's history", () => fireEvent.popState(window)],
    ])("is not taken again once the reader has %s", async (_name, move) => {
      const user = userEvent.setup();
      const view = await failingGuard();
      screen.getByRole("button", { name: "Try again" }).focus();
      await user.keyboard("{Enter}");
      const again = await retried(view, 1);
      await waitFor(() => expect(again).toHaveFocus());

      move();
      blur();
      await act(() => view.router.invalidate());

      expect(await retried(view, 2)).not.toHaveFocus();
    });

    // The page takes the card's place, and with it the focus its button held.
    describe("after a retry that worked", () => {
      const page = () => screen.findByRole("link", { name: /Harbor Lights/ });
      const main = () => document.getElementById("main");

      it("goes to the page", async () => {
        const user = userEvent.setup();
        const view = await failingGuard();
        view.server.answer = undefined;
        screen.getByRole("button", { name: "Try again" }).focus();

        await user.keyboard("{Enter}");

        await page();
        await waitFor(() => expect(main()).toHaveFocus());
      });

      // The card listens for the connection only while it shows.
      it("goes to the page when the card tried again by itself", async () => {
        onTestFinished(() => onlineManager.setOnline(true));
        const view = await failingGuard();
        act(() => onlineManager.setOnline(false));
        screen.getByRole("button", { name: "Try again" }).focus();
        view.server.answer = undefined;

        act(() => onlineManager.setOnline(true));

        await page();
        await waitFor(() => expect(main()).toHaveFocus());
      });

      /** Presses Try again from the keyboard; the check answers on `release`. */
      const retryHeld = async () => {
        const user = userEvent.setup();
        const view = await failingGuard();
        const gate = deferred<void>();
        view.server.answer = async () => {
          await gate.promise;
          return jsonResponse(authUser());
        };
        screen.getByRole("button", { name: "Try again" }).focus();
        await user.keyboard("{Enter}");
        const release = async () => {
          view.server.answer = undefined;
          gate.resolve();
          await page();
          await waitFor(() => expect(view.router.state.status).toBe("idle"));
        };
        return { ...view, release };
      };

      it("stays where the reader has moved it while the retry ran", async () => {
        const { release } = await retryHeld();
        const search = screen.getByRole("searchbox");
        act(() => search.focus());

        await release();

        expect(search).toHaveFocus();
      });

      it.each([
        ["pressed something else", () => fireEvent.keyDown(document.body, { key: "Shift" })],
        ["clicked something else", () => fireEvent.click(document.body)],
        ["stepped through the browser's history", () => fireEvent.popState(window)],
      ])("is not taken once the reader has %s", async (_name, move) => {
        const { release } = await retryHeld();

        move();
        await release();

        expect(document.body).toHaveFocus();
      });

      it("is not taken when the pressed button did not hold it", async () => {
        const view = await failingGuard();
        view.server.answer = undefined;
        blur();

        fireEvent.click(screen.getByRole("button", { name: "Try again" }));

        await page();
        await waitFor(() => expect(view.router.state.status).toBe("idle"));
        expect(document.body).toHaveFocus();
      });
    });

    it("is not taken by a card that comes without a press", async () => {
      const view = await failingGuard();
      blur();

      await act(() => view.router.invalidate());

      expect(await retried(view, 1)).not.toHaveFocus();
    });

    it("is not taken when the pressed button did not hold it", async () => {
      const view = await failingGuard();
      blur();

      fireEvent.click(screen.getByRole("button", { name: "Try again" }));

      expect(await retried(view, 1)).not.toHaveFocus();
    });
  });

  // The guard answers from its cache for a minute, and the page's own
  // requests would then wait for the connection without a word.
  describe("without a connection, shortly after a check", () => {
    const offline = async () => {
      onTestFinished(() => onlineManager.setOnline(true));
      const view = await playMusic();
      const asked: string[] = [];
      const goOffline = () => {
        onlineManager.setOnline(false);
        view.server.answer = input => {
          asked.push(requestURL(input));
          return Promise.reject(new TypeError("Failed to fetch"));
        };
      };
      const reconnect = () => {
        view.server.answer = undefined;
        act(() => onlineManager.setOnline(true));
      };
      return { ...view, asked, goOffline, reconnect };
    };

    it("says so at once, and opens the page when the connection is back", async () => {
      const { router, audio, asked, goOffline, reconnect } = await offline();
      goOffline();

      act(() => void router.navigate({ to: "/tv-shows" }));

      expect(await screen.findByRole("alert")).toHaveTextContent(
        /^Couldn’t load Igloo\. You’re offline\.$/,
      );
      expect(asked).toEqual([]);
      expect(document.querySelector("audio")).toBe(audio);
      expect(screen.getByRole("search")).toBeInTheDocument();

      reconnect();
      expect(await screen.findByRole("link", { name: /Harbor Lights/ })).toBeInTheDocument();
      expect(screen.queryByRole("alert")).toBeNull();
      expect(document.querySelector("audio")).toBe(audio);
    });

    // The router runs a retry as it does a change inside a page, which
    // does not wait for its requests.
    it("keeps the card through a Try again without a connection", async () => {
      const user = userEvent.setup();
      const { router, asked, goOffline, reconnect } = await offline();
      await waitFor(() => expect(screen.getByRole("button", { name: /^Expand player/ })).toHaveFocus());
      goOffline();
      act(() => void router.navigate({ to: "/tv-shows" }));
      const retry = await screen.findByRole("button", { name: "Try again" });

      retry.focus();
      await user.keyboard("{Enter}");
      await waitFor(() => expect(router.state.status).toBe("idle"));

      expect(await screen.findByRole("alert")).toHaveTextContent(
        /^Couldn’t load Igloo\. You’re offline\.$/,
      );
      expect(screen.queryByRole("heading", { level: 1, name: "TV Show Library" })).toBeNull();
      await waitFor(() => expect(screen.getByRole("button", { name: "Try again" })).toHaveFocus());
      expect(asked).toEqual([]);

      reconnect();
      expect(await screen.findByRole("link", { name: /Harbor Lights/ })).toBeInTheDocument();
    });

    // An in-page navigation does not wait for its requests: the page's
    // skeleton would stand for the wait instead.
    it("says so for a tab of the page on show", async () => {
      const user = userEvent.setup();
      const { goOffline, reconnect } = await offline();
      goOffline();

      await user.click(screen.getByRole("tab", { name: "Albums" }));

      expect(await screen.findByRole("alert")).toHaveTextContent("You’re offline.");

      reconnect();
      expect(await screen.findByRole("link", { name: /Glacier Sessions/ })).toBeInTheDocument();
      expect(screen.getByRole("tab", { name: "Albums", selected: true })).toBeInTheDocument();
      expect(screen.queryByText(/Couldn’t load Igloo/)).toBeNull();
    });

    // TanStack Query sends what the reader did offline first, and holds the
    // page's requests until that is through.
    it("does not call the library empty while a change made offline is still going out", async () => {
      const { router, queryClient, goOffline, reconnect } = await offline();
      await queryClient.query(showsStatsQueryOpts());
      goOffline();
      const sent = deferred<null>();
      void new MutationObserver(queryClient, { mutationFn: () => sent.promise }).mutate();
      act(() => void router.navigate({ to: "/tv-shows" }));
      await screen.findByRole("alert");

      reconnect();

      expect(await screen.findByRole("heading", { level: 1, name: "TV Show Library" })).toBeInTheDocument();
      expect(screen.getByRole("status", { name: "Loading shows" })).toBeInTheDocument();
      expect(screen.queryByText(/No shows found/)).toBeNull();

      sent.resolve(null);
      expect(await screen.findByRole("link", { name: /Harbor Lights/ })).toBeInTheDocument();
    });

    it("still opens a page it has cached", async () => {
      const { router, asked, goOffline } = await offline();
      await act(() => router.navigate({ to: "/tv-shows" }));
      await screen.findByRole("link", { name: /Harbor Lights/ });
      await act(() => router.navigate({ to: "/music", search: { tab: "tracks" } }));
      await screen.findByRole("button", { name: "Shuffle all tracks" });
      goOffline();

      await act(() => router.navigate({ to: "/tv-shows" }));

      expect(await screen.findByRole("link", { name: /Harbor Lights/ })).toBeInTheDocument();
      expect(screen.queryByRole("alert")).toBeNull();
      expect(asked).toEqual([]);
    });

    // The pointer over a link loads that link's page ahead of the click.
    it("opens a page later that a pointer warmed in vain", async () => {
      const { router, goOffline, reconnect } = await offline();
      goOffline();

      await act(() => router.preloadRoute({ to: "/tv-shows" }));
      expect(screen.queryByRole("alert")).toBeNull();
      expect(screen.getByRole("button", { name: "Shuffle all tracks" })).toBeInTheDocument();

      reconnect();
      await act(() => router.navigate({ to: "/tv-shows" }));
      expect(await screen.findByRole("link", { name: /Harbor Lights/ })).toBeInTheDocument();
      expect(screen.queryByRole("alert")).toBeNull();
    });
  });

  it("keeps the player when a page crashes", async () => {
    const { router, audio } = await playMusic();
    const { component } = TvShowsRoute.options;
    onTestFinished(() => void TvShowsRoute.update({ component }));
    TvShowsRoute.update({
      component: () => {
        throw new Error("crash");
      },
    });

    await act(() => router.navigate({ to: "/tv-shows" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load this page.");
    expect(document.querySelector("audio")).toBe(audio);
  });

  it("waits for the check behind the card of a page that crashed", async () => {
    const { router, queryClient, server } = await playMusic();
    const { component } = TvShowsRoute.options;
    onTestFinished(() => void TvShowsRoute.update({ component }));
    TvShowsRoute.update({
      component: () => {
        throw new Error("crash");
      },
    });
    await act(() => router.navigate({ to: "/tv-shows" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load this page.");
    ageSessionCheck(queryClient);
    server.answer = () => Promise.reject(new TypeError("Failed to fetch"));

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    await waitFor(() =>
      expect(screen.getByRole("alert")).toHaveTextContent("Couldn’t load Igloo."),
    );
  });

  it("still signs out on a 401", async () => {
    const { router, queryClient, server } = await playMusic();
    ageSessionCheck(queryClient);
    server.answer = input =>
      requestURL(input) === "/api/auth/user"
        ? jsonResponse(apiFailure("not authorized"), 401)
        : new Promise(() => {});

    await act(() => router.navigate({ to: "/" }));

    await waitFor(() => expect(router.state.location.pathname).toBe("/login"));
    expect(document.querySelector("audio")).toBeNull();
  });

  // The page is open, so a change within it goes ahead: a second into the wait
  // the router would hide the page, and lose the focus with it.
  describe("for a tab of the open page", () => {
    /** Opens the Albums tab while the server holds its answer to the check. */
    async function openAlbums() {
      const view = await openMusicLibrary();
      await screen.findByRole("button", { name: "Shuffle all tracks" });
      const check = { asked: 0, answer: deferred<Response>() };
      view.server.answer = input => {
        if (requestURL(input) !== "/api/auth/user") return view.api(input);
        check.asked += 1;
        return check.answer.promise;
      };
      ageSessionCheck(view.queryClient);
      await userEvent.click(screen.getByRole("tab", { name: "Albums" }));
      expect(await screen.findByRole("link", { name: /Glacier Sessions/ })).toBeInTheDocument();
      await waitFor(() => expect(view.router.state.status).toBe("idle"));
      expect(check.asked).toBe(1);
      return { ...view, check };
    }

    it("signs out when the answer is a 401", async () => {
      const { router, check } = await openAlbums();

      check.answer.resolve(await jsonResponse(apiFailure("not authorized"), 401));

      await waitFor(() => expect(router.state.location.pathname).toBe("/login"));
      // Albums is the default tab: the way back is to the new one.
      expect(router.state.location.search).toEqual({ redirect: "/music" });
    });

    it("keeps the page when the check fails, and waits for the next one", async () => {
      const { router, queryClient, check } = await openAlbums();

      check.answer.reject(new TypeError("Failed to fetch"));
      await waitFor(() =>
        expect(queryClient.getQueryState(authUserQueryOpts().queryKey)?.status).toBe("error"),
      );
      expect(screen.getByRole("link", { name: /Glacier Sessions/ })).toBeInTheDocument();
      expect(screen.queryByRole("alert")).toBeNull();

      check.answer = deferred();
      await userEvent.click(screen.getByRole("tab", { name: "Tracks" }));
      await waitFor(() => expect(check.asked).toBe(2));
      expect(router.state.status).toBe("pending");
      check.answer.reject(new TypeError("Failed to fetch"));
      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");

      check.answer = deferred();
      fireEvent.click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(check.asked).toBe(3));
      expect(router.state.status).toBe("pending");
      check.answer.resolve(await jsonResponse(authUser()));
      expect(await screen.findByRole("button", { name: "Shuffle all tracks" })).toBeInTheDocument();
      expect(screen.queryByRole("alert")).toBeNull();
    });
  });
});

describe("music while a page's script is missing", () => {
  const MISSING = "Failed to fetch dynamically imported module: http://igloo.test/assets/tv-shows-1.js";

  beforeEach(() => {
    stubMediaElement();
    for (const level of ["error", "warn"] as const) {
      const report = console[level];
      vi.spyOn(console, level).mockImplementation((...args) => {
        const expected = (arg: unknown) =>
          String(arg).includes(MISSING) || EXPECTED_LOGS.test(String(arg));
        if (!args.some(expected)) report(...args);
      });
    }
  });

  afterEach(() => {
    sessionStorage.clear();
  });

  type PageRoute = { options: { component?: unknown }; update: (options: never) => unknown };

  /** A page with a script the server no longer has. */
  function loseScript(route: PageRoute) {
    const { component } = route.options;
    onTestFinished(() => void route.update({ component } as never));
    route.update({
      component: lazyRouteComponent(() => {
        const error = new TypeError(MISSING);
        // What the build's import helper does with a failed `import()`.
        const event = new Event("vite:preloadError", { cancelable: true }) as VitePreloadErrorEvent;
        event.payload = error;
        window.dispatchEvent(event);
        return Promise.reject(error);
      }),
    } as never);
  }

  const loseTvShowsScript = () => loseScript(TvShowsRoute);

  // The router's own answer is to reload the document.
  it("keeps the player and offers to reload Igloo", async () => {
    const reload = vi.fn();
    vi.stubGlobal("location", { ...window.location, reload });
    const { router, audio } = await playMusic();
    loseTvShowsScript();

    await act(() => router.navigate({ to: "/tv-shows" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load this page.");
    expect(screen.getByRole("button", { name: "Reload Igloo" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
    expect(document.querySelector("audio")).toBe(audio);
    expect(reload).not.toHaveBeenCalled();
    expect(screen.getByRole("search")).toBeInTheDocument();
  });

  // The page behind the card never loaded, and a reload without a server would
  // lose the music.
  it.each([
    ["the page's link", () => fireEvent.click(screen.getAllByRole("link", { name: "TV Shows" })[0])],
    [
      "the connection coming back",
      () => {
        act(() => onlineManager.setOnline(false));
        act(() => onlineManager.setOnline(true));
      },
    ],
  ])("offers Try again once the server is gone too, after %s", async (_name, retry) => {
    onTestFinished(() => onlineManager.setOnline(true));
    const { router, queryClient, server, audio } = await playMusic();
    loseTvShowsScript();
    await act(() => router.navigate({ to: "/tv-shows" }));
    await screen.findByRole("button", { name: "Reload Igloo" });
    ageSessionCheck(queryClient);
    server.answer = () => Promise.reject(new TypeError("Failed to fetch"));

    retry();

    expect(await screen.findByRole("button", { name: "Try again" })).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
    expect(screen.queryByRole("button", { name: "Reload Igloo" })).toBeNull();
    expect(document.querySelector("audio")).toBe(audio);
  });

  // An immersive page has no sidebar or header, and neither has its card:
  // the mini player under it is the way to the music.
  it.each([
    ["a movie's player", MoviePlayRoute, "/movies/5/play?mode=direct"],
    ["an episode's player", EpisodePlayRoute, "/tv-shows/3/episodes/9/play?mode=direct"],
    ["a watch room", WatchRoomRoute, "/watch-rooms/7"],
    ["a trailer", TrailerRoute, "/trailer?videoKey=abc"],
  ])("keeps the mini player in reach under the card of %s", async (_name, route, href) => {
    const { router, audio } = await playMusic();
    loseScript(route);

    act(() => router.history.push(href));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load this page.");
    expect(screen.getByRole("button", { name: "Reload Igloo" })).toBeInTheDocument();
    expect(document.querySelector("audio")).toBe(audio);
    expect(screen.getByRole("button", { name: /^Expand player/ })).toBeInTheDocument();
  });

  // That layout has no padding of its own, and keeps no room for the mini
  // player.
  describe("the card of an immersive page", () => {
    const PAGE_PADDING = ["px-4", "py-6", "sm:px-6", "lg:px-8"];
    const MINI_PLAYER_ROOM = ["pb-28", "md:pb-24"];
    const frame = async () => {
      const alert = await screen.findByRole("alert");
      return alert.closest("main > div")!;
    };

    it("gets the page padding, and room for the mini player under it", async () => {
      const { router } = await playMusic();
      loseScript(WatchRoomRoute);

      act(() => router.history.push("/watch-rooms/7"));

      expect(await frame()).toHaveClass(...PAGE_PADDING, ...MINI_PLAYER_ROOM);
      expect((await frame()).parentElement).toHaveAttribute("data-immersive");
    });

    it("keeps no room for a mini player that is not there", async () => {
      const { router } = await openMusicLibrary();
      loseScript(WatchRoomRoute);

      act(() => router.history.push("/watch-rooms/7"));

      expect(await frame()).toHaveClass(...PAGE_PADDING);
      expect((await frame()).className).toBe(PAGE_PADDING.join(" "));
    });

    it("leaves the padding to the shell when the shell draws it", async () => {
      const { router } = await playMusic();
      loseTvShowsScript();

      await act(() => router.navigate({ to: "/tv-shows" }));

      expect((await frame()).className).toBe("");
      expect((await frame()).parentElement).toHaveClass(...PAGE_PADDING, ...MINI_PLAYER_ROOM);
    });
  });

  // A server update: no answer while it restarts, and another build after.
  it("gives Reload Igloo the focus Try again held when the retry finds the script gone", async () => {
    const user = userEvent.setup();
    const { router, queryClient, server } = await playMusicFocused();
    // What the reader's next press does: the hold outlives a test.
    onTestFinished(() => void fireEvent.keyDown(document.body));
    ageSessionCheck(queryClient);
    server.answer = () => Promise.reject(new TypeError("Failed to fetch"));
    await act(() => router.navigate({ to: "/tv-shows" }));
    (await screen.findByRole("button", { name: "Try again" })).focus();
    server.answer = undefined;
    loseTvShowsScript();

    await user.keyboard("{Enter}");

    await waitFor(() => expect(screen.getByRole("button", { name: "Reload Igloo" })).toHaveFocus());
  });
});
