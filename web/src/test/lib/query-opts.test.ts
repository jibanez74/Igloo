import { afterEach, describe, expect, it, vi } from "vitest";
import { focusManager, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { QueryClient } from "@tanstack/react-query";
import {
  authUserQueryOpts,
  libraryMovieDetailsQueryOpts,
  likedTrackIdsQueryOpts,
  moviePrerollQueryOpts,
  moviesLibraryQueryOpts,
  scanStatusQueryOpts,
  tracksInfiniteQueryOpts,
} from "@/lib/query-opts";
import { jsonResponse } from "../helpers/api";
import { createTestQueryClient, queryClientWrapper } from "../helpers/render";

const TRACKS_PAGE = {
  error: false,
  data: { tracks: [], total: 0, offset: 0, limit: 50, has_more: false },
};

const LIKED_IDS = { error: false, data: { liked_track_ids: [] } };

const refocusWindow = async () => {
  act(() => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
  await new Promise(resolve => setTimeout(resolve, 20));
};

describe("window-focus refetching", () => {
  afterEach(() => {
    focusManager.setFocused(undefined);
  });

  it("skips it for an infinite track list, which would replay every loaded page", async () => {
    const fetchMock = vi.fn(() => jsonResponse(TRACKS_PAGE));
    vi.stubGlobal("fetch", fetchMock);
    const queryClient = createTestQueryClient();
    const options = tracksInfiniteQueryOpts();

    const { result } = renderHook(() => useInfiniteQuery(options), {
      wrapper: queryClientWrapper(queryClient),
    });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    await queryClient.invalidateQueries({
      queryKey: options.queryKey,
      refetchType: "none",
    });
    await refocusWindow();

    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("keeps it for an ordinary stale query", async () => {
    const fetchMock = vi.fn(() => jsonResponse(LIKED_IDS));
    vi.stubGlobal("fetch", fetchMock);
    const queryClient = createTestQueryClient();
    const options = likedTrackIdsQueryOpts();

    const { result } = renderHook(() => useQuery(options), {
      wrapper: queryClientWrapper(queryClient),
    });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));

    await queryClient.invalidateQueries({
      queryKey: options.queryKey,
      refetchType: "none",
    });
    await refocusWindow();

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
  });
});

describe("abort signals", () => {
  // One factory of each shape: a helper with no arguments, one with
  // arguments, a paged list, an infinite list, a scan-status poll and the
  // preroll queue, whose request also has its own deadline.
  it.each([
    ["the signed-in user", (client: QueryClient) => client.query(authUserQueryOpts())],
    ["a movie's details", (client: QueryClient) => client.query(libraryMovieDetailsQueryOpts(7))],
    ["a library page", (client: QueryClient) => client.query(moviesLibraryQueryOpts(2))],
    ["an infinite list", (client: QueryClient) => client.infiniteQuery(tracksInfiniteQueryOpts())],
    ["a scan status poll", (client: QueryClient) => client.query(scanStatusQueryOpts())],
    ["the preroll queue", (client: QueryClient) => client.query(moviePrerollQueryOpts(7))],
  ])("aborts the request for %s when its query is cancelled", async (_name, start) => {
    const signals: (AbortSignal | null | undefined)[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
        signals.push(init?.signal);
        return new Promise<Response>(() => {});
      }),
    );
    const queryClient = createTestQueryClient();

    const pending = start(queryClient).catch(() => undefined);
    await waitFor(() => expect(signals).toHaveLength(1));
    expect(signals[0]).toBeInstanceOf(AbortSignal);
    expect(signals[0]?.aborted).toBe(false);

    await queryClient.cancelQueries();

    expect(signals[0]?.aborted).toBe(true);
    await pending;
  });
});
