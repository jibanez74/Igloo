import type { QueryClient } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { authUserQueryOpts } from "@/lib/query-opts";
import { apiFailure, deferred, jsonResponse, stubApi, type StubApiRequest } from "../helpers/api";
import { stubMediaElement } from "../helpers/dom";
import { authUser } from "../helpers/fixtures";
import { queueTrack, trackListItem } from "../helpers/music";
import { renderRoute } from "../helpers/render-route";

/** The music library with its shuffle playing. */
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
      "/api/music/tracks/shuffle": { tracks: [queueTrack(1, { title: "Alabaster" })] },
    },
    // The pages the tests move to are not what they check.
    { shell: true, onUnhandled: () => {} },
  );
  const server: { answer?: () => Promise<Response> } = {};
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) =>
    server.answer ? server.answer() : api(input, init),
  );
  const view = await renderRoute("/music?tab=tracks");
  fireEvent.click(await screen.findByRole("button", { name: "Shuffle all tracks" }));
  const audio = await waitFor(() => {
    const element = document.querySelector("audio");
    expect(element).not.toBeNull();
    return element!;
  });
  return { ...view, server, audio };
}

/** Past the minute in which the guard answers from the cache. */
function ageSessionCheck(queryClient: QueryClient) {
  queryClient
    .getQueryCache()
    .find({ queryKey: authUserQueryOpts().queryKey, exact: true })
    ?.setState({ dataUpdatedAt: Date.now() - 2 * 60_000 });
}

describe("music while the shell's session check fails", () => {
  beforeEach(() => {
    stubMediaElement();
    vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.spyOn(console, "error").mockImplementation(() => {});
  });

  it("keeps the player, and Try again opens the page", async () => {
    const { router, queryClient, server, audio } = await playMusic();
    ageSessionCheck(queryClient);
    server.answer = () => Promise.reject(new TypeError("Failed to fetch"));

    await act(() => router.navigate({ to: "/" }));

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Couldn’t load Igloo.");
    expect(document.querySelector("audio")).toBe(audio);

    // The failure is cached over the user by now.
    await act(() => router.navigate({ to: "/movies" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load Igloo.");
    expect(document.querySelector("audio")).toBe(audio);

    server.answer = undefined;
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.queryByText("Couldn’t load Igloo.")).toBeNull());
    expect(document.querySelector("audio")).toBe(audio);
  });

  it("keeps the player while the check waits for a slow server", async () => {
    const { router, queryClient, server, audio } = await playMusic();
    ageSessionCheck(queryClient);
    const response = deferred<Response>();
    server.answer = () => response.promise;
    vi.useFakeTimers({ shouldAdvanceTime: true });

    let navigation: Promise<void> | undefined;
    act(() => {
      navigation = router.navigate({ to: "/" });
    });
    await act(() => vi.advanceTimersByTimeAsync(3000));

    expect(document.querySelector("audio")).toBe(audio);
    response.resolve(await jsonResponse(authUser()));
    server.answer = undefined;
    await act(() => navigation!);
  });

  it("still signs out on a 401", async () => {
    const { router, queryClient, server } = await playMusic();
    ageSessionCheck(queryClient);
    server.answer = () => jsonResponse(apiFailure("not authorized"), 401);

    await act(() => router.navigate({ to: "/" }));

    await waitFor(() => expect(router.state.location.pathname).toBe("/login"));
    expect(document.querySelector("audio")).toBeNull();
  });
});
