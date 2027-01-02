import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { focusManager, onlineManager, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { QueryClient } from "@tanstack/react-query";
import {
  askSession,
  authUserFrom,
  authUserQueryOpts,
  libraryMovieDetailsQueryOpts,
  likedTrackIdsQueryOpts,
  moviePrerollQueryOpts,
  moviesLibraryQueryOpts,
  scanStatusQueryOpts,
  signedInUser,
  tracksInfiniteQueryOpts,
} from "@/lib/query-opts";
import { createQueryClient } from "@/lib/query-client";
import { beginEndingSession, forgetEndedSession } from "@/lib/session";
import {
  LIKED_TRACK_IDS_URL,
  apiFailure,
  apiSuccess,
  deferred,
  jsonResponse,
  likedTrackIds,
  requestURL,
} from "../helpers/api";
import { authUser } from "../helpers/fixtures";
import { trackListItem } from "../helpers/music";
import { createTestQueryClient, queryClientWrapper } from "../helpers/render";

const TRACKS_PAGE = apiSuccess({ tracks: [], total: 0, offset: 0, limit: 50, has_more: false });
const TRACKS_PATH = "/api/music/tracks";

const fetchedPaths = (fetchMock: { mock: { calls: [RequestInfo | URL, ...unknown[]][] } }) =>
  fetchMock.mock.calls.map(([input]) => requestURL(input).split("?")[0]);

const refocusWindow = () => {
  act(() => {
    focusManager.setFocused(false);
    focusManager.setFocused(true);
  });
};

describe("window-focus refetching", () => {
  afterEach(() => {
    focusManager.setFocused(undefined);
  });

  it("skips it for an infinite track list, which would replay every loaded page", async () => {
    const fetchMock = vi.fn((input: RequestInfo | URL) =>
      jsonResponse(
        requestURL(input).startsWith(LIKED_TRACK_IDS_URL) ? likedTrackIds() : TRACKS_PAGE,
      ),
    );
    vi.stubGlobal("fetch", fetchMock);
    const queryClient = createTestQueryClient();
    const options = tracksInfiniteQueryOpts();

    // The liked ids refetch on the same focus event, so their request shows
    // the focus has been handled.
    const { result } = renderHook(
      () => [useInfiniteQuery(options), useQuery(likedTrackIdsQueryOpts())] as const,
      { wrapper: queryClientWrapper(queryClient) },
    );
    await waitFor(() => expect(result.current.every(query => query.isSuccess)).toBe(true));

    await queryClient.invalidateQueries({ refetchType: "none" });
    refocusWindow();

    await waitFor(() =>
      expect(fetchedPaths(fetchMock)).toEqual([
        TRACKS_PATH,
        LIKED_TRACK_IDS_URL,
        LIKED_TRACK_IDS_URL,
      ]),
    );
  });

  it("keeps it for an ordinary stale query", async () => {
    const fetchMock = vi.fn(() => jsonResponse(likedTrackIds()));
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
    refocusWindow();

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
  });
});

describe("the library's track list", () => {
  it("skips and repeats no track when a scan changes the library between pages", async () => {
    let library = Array.from({ length: 120 }, (_, index) => index + 1);
    vi.stubGlobal("fetch", (input: RequestInfo | URL) => {
      const { searchParams } = new URL(requestURL(input), "http://localhost");
      const limit = Number(searchParams.get("limit"));
      const rest = library.filter(id => id > Number(searchParams.get("after")));
      // The server may end a page early, with more to follow.
      const size = limit - 1;
      const tracks = rest.slice(0, size).map(id => trackListItem({ id, title: `Track ${id}` }));
      const hasMore = rest.length > size;
      const total = library.length;
      // The last track of the first page goes too, and one comes in above it.
      library = [0.5, ...library.filter(id => id >= 1 && id !== 49 && (id < 5 || id > 14))];
      return jsonResponse(
        apiSuccess({
          tracks,
          total,
          offset: 0,
          limit,
          has_more: hasMore,
          ...(hasMore ? { next_cursor: String(tracks[size - 1].id) } : {}),
        }),
      );
    });
    const { pages } = await createTestQueryClient().infiniteQuery({
      ...tracksInfiniteQueryOpts(),
      pages: 5,
    });

    const listed = pages.flatMap(page => page.tracks.map(({ id }) => id));
    expect(listed).toEqual(Array.from({ length: 120 }, (_, index) => index + 1));
  });
});

describe("abort signals", () => {
  // One factory of each shape: a fixed path, one with an id in it, a paged
  // list, an infinite list, a scan-status poll and the preroll queue, whose
  // request also has its own deadline.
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

// The app's own client: the test one turns retries off for every query.
describe("the session check", () => {
  const { queryKey } = authUserQueryOpts();
  const cachedUser = (client: QueryClient) => authUserFrom(client.getQueryData(queryKey));

  const noAnswer = [
    ["the server is unreachable", () => Promise.reject(new TypeError("Failed to fetch")), 500],
    ["the server fails", () => jsonResponse(apiFailure("internal error"), 502), 502],
  ] as const;

  it.each(noAnswer)(
    "reports the failure and keeps the signed-in user when %s",
    async (_name, answer, status) => {
      vi.spyOn(console, "warn").mockImplementation(() => {});
      const fetchMock = vi.fn(answer);
      vi.stubGlobal("fetch", fetchMock);
      const queryClient = createQueryClient();
      queryClient.setQueryData(queryKey, authUser({ name: "Ada" }));

      await expect(askSession(queryClient)).resolves.toMatchObject({ error: true, status });

      expect(cachedUser(queryClient)).toMatchObject({ name: "Ada" });
      // One request: a retried check would hold the page it guards.
      expect(fetchMock).toHaveBeenCalledOnce();
    },
  );

  it.each(noAnswer)(
    "keeps the signed-in user when a refetch on window focus finds that %s",
    async (_name, answer) => {
      vi.spyOn(console, "warn").mockImplementation(() => {});
      const fetchMock = vi.fn(answer);
      vi.stubGlobal("fetch", fetchMock);
      const queryClient = createQueryClient();
      queryClient.setQueryData(queryKey, authUser({ name: "Ada" }));
      const { result } = renderHook(() => useQuery(authUserQueryOpts()), {
        wrapper: queryClientWrapper(queryClient),
      });

      await act(() => queryClient.refetchQueries({ queryKey }));

      await waitFor(() => expect(result.current.isError).toBe(true));
      expect(fetchMock).toHaveBeenCalledOnce();
      expect(authUserFrom(result.current.data)).toMatchObject({ name: "Ada" });
    },
  );

  it("forgets the signed-in user when the server says nobody is signed in", async () => {
    vi.stubGlobal("fetch", vi.fn(() => jsonResponse(apiFailure("not authorized"), 401)));
    const queryClient = createQueryClient();
    queryClient.setQueryData(queryKey, authUser());

    await expect(askSession(queryClient)).resolves.toMatchObject({ error: true, status: 401 });

    expect(cachedUser(queryClient)).toBeNull();
    expect(queryClient.getQueryData(queryKey)).toMatchObject({ error: true, status: 401 });
  });

  it("does not keep the user of a session on its way out when the check gets no answer", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("Failed to fetch"))));
    const queryClient = createQueryClient();
    queryClient.setQueryData(queryKey, authUser({ name: "Ada" }));
    beginEndingSession();
    onTestFinished(forgetEndedSession);

    await expect(askSession(queryClient)).resolves.toMatchObject({ error: true, status: 500 });

    expect(queryClient.getQueryData(queryKey)).toMatchObject({ error: true, status: 500 });
  });

  it("caches the failure while nobody is known to be signed in", async () => {
    vi.spyOn(console, "warn").mockImplementation(() => {});
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("Failed to fetch"))));
    const queryClient = createQueryClient();

    await expect(askSession(queryClient)).resolves.toMatchObject({ error: true, status: 500 });

    expect(queryClient.getQueryData(queryKey)).toMatchObject({ error: true, status: 500 });
  });

  describe("while the browser is offline", () => {
    afterEach(() => {
      onlineManager.setOnline(true);
    });

    const soon = () => new Promise(resolve => setTimeout(() => resolve("still waiting"), 200));

    it("fails at once instead of waiting for the connection", async () => {
      vi.spyOn(console, "warn").mockImplementation(() => {});
      const fetchMock = vi.fn(() => Promise.reject(new TypeError("Failed to fetch")));
      vi.stubGlobal("fetch", fetchMock);
      const queryClient = createQueryClient();
      onlineManager.setOnline(false);

      await expect(Promise.race([askSession(queryClient), soon()])).resolves.toMatchObject({
        error: true,
        status: 500,
      });
      expect(fetchMock).toHaveBeenCalledOnce();
    });

    it("checks a stale user again once the connection is back", async () => {
      const fetchMock = vi.fn(() => jsonResponse(authUser()));
      vi.stubGlobal("fetch", fetchMock);
      const queryClient = createQueryClient();
      queryClient.setQueryData(queryKey, authUser());
      renderHook(() => useQuery(authUserQueryOpts()), { wrapper: queryClientWrapper(queryClient) });
      await queryClient.invalidateQueries({ queryKey, refetchType: "none" });

      act(() => {
        onlineManager.setOnline(false);
        onlineManager.setOnline(true);
      });

      await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce());
    });
  });

  // Only an open shell has anything of the first user's to leave behind.
  it("takes another user's answer where no shell is up", async () => {
    vi.stubGlobal("fetch", vi.fn(() => jsonResponse(authUser({ id: 2, name: "Grace" }))));
    const queryClient = createQueryClient();
    queryClient.setQueryData(queryKey, authUser({ id: 1, name: "Ada" }));

    await expect(askSession(queryClient)).resolves.toMatchObject({ error: false });

    expect(cachedUser(queryClient)).toMatchObject({ name: "Grace" });
  });

  it("takes the user of a new answer", async () => {
    vi.stubGlobal("fetch", vi.fn(() => jsonResponse(authUser({ name: "Grace" }))));
    const queryClient = createQueryClient();
    queryClient.setQueryData(queryKey, authUser({ name: "Ada" }));

    await expect(askSession(queryClient)).resolves.toMatchObject({ error: false });

    expect(cachedUser(queryClient)).toMatchObject({ name: "Grace" });
  });

  describe("on a navigation within the open page", () => {
    /** A client whose last answer is `age` ms old, and a check that is held. */
    function heldCheck(age = 2 * 60_000) {
      const check = deferred<Response>();
      const fetchMock = vi.fn(() => check.promise);
      vi.stubGlobal("fetch", fetchMock);
      const queryClient = createQueryClient();
      queryClient.setQueryData(queryKey, authUser({ name: "Ada" }), {
        updatedAt: Date.now() - age,
      });
      return { check, fetchMock, queryClient };
    }
    const nameOf = async (answer: ReturnType<typeof signedInUser>) =>
      authUserFrom(await answer)?.name;

    it("answers from the cache while the server is asked once", async () => {
      const { check, fetchMock, queryClient } = heldCheck();

      await expect(nameOf(signedInUser(queryClient, { inPage: true }))).resolves.toBe("Ada");
      await expect(nameOf(signedInUser(queryClient, { inPage: true }))).resolves.toBe("Ada");
      expect(fetchMock).toHaveBeenCalledOnce();

      check.resolve(await jsonResponse(authUser({ name: "Grace" })));
      await waitFor(() => expect(cachedUser(queryClient)).toMatchObject({ name: "Grace" }));
    });

    it("waits for the server after a check that failed", async () => {
      vi.spyOn(console, "warn").mockImplementation(() => {});
      const { check, fetchMock, queryClient } = heldCheck();
      await signedInUser(queryClient, { inPage: true });
      check.reject(new TypeError("Failed to fetch"));
      await waitFor(() => expect(queryClient.getQueryState(queryKey)?.status).toBe("error"));

      fetchMock.mockImplementation(() => jsonResponse(authUser({ name: "Grace" })));
      await expect(nameOf(signedInUser(queryClient, { inPage: true }))).resolves.toBe("Grace");
      expect(fetchMock).toHaveBeenCalledTimes(2);
    });

    // A rejection nobody handles would fail the run.
    it("leaves nothing unhandled when a sign-out clears the cache meanwhile", async () => {
      const { queryClient } = heldCheck();
      await signedInUser(queryClient, { inPage: true });

      queryClient.clear();
      await new Promise(resolve => setTimeout(resolve, 0));

      expect(cachedUser(queryClient)).toBeNull();
    });
  });
});
