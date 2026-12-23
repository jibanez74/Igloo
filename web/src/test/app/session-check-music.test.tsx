import { onlineManager, type QueryClient } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { authUserQueryOpts } from "@/lib/query-opts";
import { Route as TvShowsRoute } from "@/routes/_auth/_session/tv-shows/index";
import { apiFailure, jsonResponse, requestURL, stubApi, type StubApiRequest } from "../helpers/api";
import { stubMediaElement } from "../helpers/dom";
import { nullableInt64, nullableString } from "../helpers/fixtures";
import { queueTrack, trackListItem } from "../helpers/music";
import { renderRoute } from "../helpers/render-route";

/** The music library with its shuffle playing in the mini bar. */
async function playMusic() {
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
  fireEvent.click(await screen.findByRole("button", { name: "Shuffle all tracks" }));
  const audio = await waitFor(() => {
    const element = document.querySelector("audio");
    expect(element).not.toBeNull();
    return element!;
  });
  fireEvent.click(screen.getByRole("button", { name: /^Minimize player/ }));
  return { ...view, server, audio };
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
});
