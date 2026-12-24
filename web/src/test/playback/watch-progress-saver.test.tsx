import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useWatchProgressSaver } from "@/hooks/useWatchProgressSaver";
import { WATCH_PROGRESS_SAVE_TIMEOUT_MS } from "@/lib/constants";
import { episodeMediaRef, movieMediaRef } from "@/lib/media-ref";
import { apiFailure, apiSuccess, jsonResponse } from "../helpers/api";

const updateMediaWatchProgress = vi.hoisted(() => vi.fn());

vi.mock("@/lib/api", () => ({
  updateMediaWatchProgress,
}));

function deferred<T>() {
  let resolve!: (value: T | PromiseLike<T>) => void;
  const promise = new Promise<T>(resolvePromise => {
    resolve = resolvePromise;
  });
  return { promise, resolve };
}

function requestBody(fetchMock: ReturnType<typeof vi.fn>) {
  const options = fetchMock.mock.calls[0]?.[1] as RequestInit;
  return JSON.parse(options.body as string) as Record<string, unknown>;
}

const successfulUpdate = apiSuccess({ watched: false });

type SaverOptions = Parameters<typeof useWatchProgressSaver>[0];
type SaverProps = Partial<
  Pick<SaverOptions, "enabled" | "playing" | "fallbackDurationSec">
>;

// Movie 7, playing, at 300 s of 1000 s unless the options say otherwise.
// `media` builds the ref on every render, as a page reading it from props
// would hand over a new object each time.
function renderSaver({
  time = 300,
  duration = 1000,
  media = () => movieMediaRef(7),
  ...initialProps
}: SaverProps & {
  time?: number;
  duration?: number;
  media?: () => SaverOptions["media"];
} = {}) {
  const currentTimeRef = { current: time };
  const durationRef = { current: duration };
  const view = renderHook(
    (props: SaverProps) =>
      useWatchProgressSaver({
        media: media(),
        playing: true,
        currentTimeRef,
        durationRef,
        ...props,
      }),
    { initialProps: initialProps },
  );
  return { ...view, currentTimeRef, durationRef };
}

type Saver = ReturnType<typeof renderSaver>["result"];

// Starts a pause save and waits until its request is out.
async function startPauseSave(result: Saver) {
  let pauseSave!: Promise<void>;
  act(() => {
    pauseSave = result.current.handlePauseSave();
  });
  await waitFor(() => expect(updateMediaWatchProgress).toHaveBeenCalledOnce());
  // Wrapped, so awaiting this helper does not wait for the save itself.
  return { pauseSave };
}

function startFlush(result: Saver) {
  let exitSave!: Promise<void>;
  act(() => {
    exitSave = result.current.flushProgress();
  });
  return exitSave;
}

function stubKeepalive() {
  const fetchMock = vi.fn().mockResolvedValue(new Response("{}"));
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function pagehide() {
  act(() => {
    window.dispatchEvent(new Event("pagehide"));
  });
}

function hideTab({ thenPagehide = false } = {}) {
  const visibilitySpy = vi
    .spyOn(document, "visibilityState", "get")
    .mockReturnValue("hidden");
  act(() => {
    document.dispatchEvent(new Event("visibilitychange"));
    if (thenPagehide) window.dispatchEvent(new Event("pagehide"));
  });
  visibilitySpy.mockRestore();
}

// The arguments of an ordinary save of movie 7.
function saveOf(
  progressSec: number,
  sequence: number,
  { durationSec = 1000, sessionId = expect.any(String) as unknown } = {},
) {
  return [
    { kind: "movie", id: 7 },
    progressSec,
    durationSec,
    sessionId,
    sequence,
    expect.any(AbortSignal),
  ];
}

// The body of a keepalive save.
function keepaliveOf(
  progressSec: number,
  sequence: number,
  { durationSec = 1000, sessionId = expect.any(String) as unknown } = {},
) {
  return {
    progress_sec: progressSec,
    duration_sec: durationSec,
    save_session_id: sessionId,
    save_sequence: sequence,
  };
}

const keepaliveRequest = (path = "/api/movies/7/watch-progress") => [
  path,
  expect.objectContaining({
    method: "PUT",
    keepalive: true,
    headers: { "X-Igloo-Web-Client": "1", "Content-Type": "application/json" },
  }),
];

describe("watch progress saver", () => {
  it("saves nothing while disabled, not even on exit or tab hide", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn(() => jsonResponse(successfulUpdate));
    vi.stubGlobal("fetch", fetchMock);
    const { result } = renderSaver({ enabled: false });

    await act(async () => {
      vi.advanceTimersByTime(60_000);
    });
    await act(async () => {
      await result.current.handlePauseSave();
      await result.current.handleEndedSave();
      await result.current.flushProgress();
    });
    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
      window.dispatchEvent(new Event("pagehide"));
    });

    expect(updateMediaWatchProgress).not.toHaveBeenCalled();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("queues the exit snapshot after an in-flight save", async () => {
    const firstSave = deferred<typeof successfulUpdate>();
    updateMediaWatchProgress
      .mockReturnValueOnce(firstSave.promise)
      .mockResolvedValueOnce(successfulUpdate);
    const { result, currentTimeRef } = renderSaver();

    const { pauseSave } = await startPauseSave(result);
    currentTimeRef.current = 450;
    const exitSave = startFlush(result);
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();

    firstSave.resolve(successfulUpdate);
    await pauseSave;
    await waitFor(() =>
      expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2),
    );
    await exitSave;

    const sessionId = updateMediaWatchProgress.mock.calls[0]?.[3];
    expect(sessionId).toEqual(expect.any(String));
    expect(updateMediaWatchProgress).toHaveBeenNthCalledWith(
      1,
      ...saveOf(300, 1, { sessionId }),
    );
    expect(updateMediaWatchProgress).toHaveBeenNthCalledWith(
      2,
      ...saveOf(450, 2, { sessionId }),
    );
  });

  it("gives up on a save the server never answers, so the next one goes out", async () => {
    const deadline = new AbortController();
    const timeoutSpy = vi
      .spyOn(AbortSignal, "timeout")
      .mockReturnValue(deadline.signal);
    // The request settles only when its deadline aborts it, as apiRequest
    // resolves an aborted fetch as a failure envelope.
    updateMediaWatchProgress
      .mockImplementationOnce(
        (...args: unknown[]) =>
          new Promise((resolve) => {
            (args[5] as AbortSignal).addEventListener("abort", () =>
              resolve(apiFailure("timed out")),
            );
          }),
      )
      .mockResolvedValueOnce(successfulUpdate);
    const { result, currentTimeRef } = renderSaver();

    await startPauseSave(result);
    expect(timeoutSpy).toHaveBeenCalledWith(WATCH_PROGRESS_SAVE_TIMEOUT_MS);

    currentTimeRef.current = 450;
    const exitSave = startFlush(result);
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();

    deadline.abort();
    await exitSave;
    expect(updateMediaWatchProgress).toHaveBeenLastCalledWith(...saveOf(450, 2));
  });

  it("addresses an episode's own watch-progress route", async () => {
    updateMediaWatchProgress.mockResolvedValueOnce(successfulUpdate);
    const fetchMock = stubKeepalive();
    const { result, currentTimeRef } = renderSaver({
      media: () => episodeMediaRef(70103),
    });

    await act(async () => {
      await result.current.handlePauseSave();
    });
    expect(updateMediaWatchProgress).toHaveBeenCalledWith(
      episodeMediaRef(70103),
      300,
      1000,
      expect.any(String),
      1,
      expect.any(AbortSignal),
    );

    currentTimeRef.current = 320;
    pagehide();
    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        ...keepaliveRequest("/api/shows/episodes/70103/watch-progress"),
      ),
    );
    expect(requestBody(fetchMock).save_sequence).toBe(2);
  });

  it("uses a keepalive request on pagehide without saving again on unmount", async () => {
    const fetchMock = stubKeepalive();
    const { unmount } = renderSaver();

    pagehide();

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(...keepaliveRequest()),
    );
    expect(requestBody(fetchMock)).toEqual(keepaliveOf(300, 1));

    unmount();
    expect(fetchMock).toHaveBeenCalledOnce();
    expect(updateMediaWatchProgress).not.toHaveBeenCalled();
  });

  it.each([
    [
      "saves with a keepalive request when the tab is hidden",
      {},
      () => hideTab(),
      1000,
    ],
    [
      "falls back to the tech-details duration when the video has none yet",
      { duration: 0, fallbackDurationSec: 5400 },
      pagehide,
      5400,
    ],
  ] as const)("%s", async (_name, options, leave, durationSec) => {
    const fetchMock = stubKeepalive();
    renderSaver(options);

    leave();

    await waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(...keepaliveRequest()),
    );
    expect(requestBody(fetchMock)).toEqual(
      keepaliveOf(300, 1, { durationSec }),
    );
  });

  it("dedupes hidden-then-pagehide into a single keepalive save", async () => {
    const fetchMock = stubKeepalive();
    renderSaver();

    hideTab({ thenPagehide: true });

    await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce());
  });

  it("dispatches a captured lifecycle snapshot while an ordinary save is unresolved", async () => {
    const firstSave = deferred<typeof successfulUpdate>();
    updateMediaWatchProgress.mockReturnValueOnce(firstSave.promise);
    const fetchMock = stubKeepalive();
    const { result, currentTimeRef } = renderSaver();

    const { pauseSave } = await startPauseSave(result);
    currentTimeRef.current = 450;
    pagehide();
    currentTimeRef.current = 600;
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(
      "/api/movies/7/watch-progress",
      expect.objectContaining({ keepalive: true }),
    );
    const sessionId = updateMediaWatchProgress.mock.calls[0]?.[3];
    expect(updateMediaWatchProgress).toHaveBeenCalledWith(
      ...saveOf(300, 1, { sessionId }),
    );
    expect(requestBody(fetchMock)).toEqual(keepaliveOf(450, 2, { sessionId }));

    firstSave.resolve(successfulUpdate);
    await pauseSave;
  });

  it("waits for a pending save of the same position before the exit resolves", async () => {
    const pauseRequest = deferred<typeof successfulUpdate>();
    updateMediaWatchProgress.mockReturnValueOnce(pauseRequest.promise);
    const { result } = renderSaver();

    const { pauseSave } = await startPauseSave(result);
    let exitResolved = false;
    const exitSave = startFlush(result).then(() => {
      exitResolved = true;
    });
    await act(async () => {});
    expect(exitResolved).toBe(false);

    pauseRequest.resolve(successfulUpdate);
    await pauseSave;
    await exitSave;

    expect(exitResolved).toBe(true);
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();
  });

  it("retries on exit when the pending save of the same position fails", async () => {
    const pauseRequest = deferred<{ error: true; message: string }>();
    updateMediaWatchProgress
      .mockReturnValueOnce(pauseRequest.promise)
      .mockResolvedValueOnce(successfulUpdate);
    const { result } = renderSaver();

    const { pauseSave } = await startPauseSave(result);
    const exitSave = startFlush(result);
    pauseRequest.resolve(apiFailure("offline"));
    await pauseSave;
    await exitSave;

    expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2);
    expect(updateMediaWatchProgress).toHaveBeenLastCalledWith(...saveOf(300, 2));
  });

  it("sends one keepalive for a position whose ordinary save is unfinished", async () => {
    const pauseRequest = deferred<typeof successfulUpdate>();
    updateMediaWatchProgress.mockReturnValueOnce(pauseRequest.promise);
    const fetchMock = stubKeepalive();
    const { result } = renderSaver();

    const { pauseSave } = await startPauseSave(result);
    hideTab({ thenPagehide: true });

    expect(fetchMock).toHaveBeenCalledOnce();
    expect(requestBody(fetchMock)).toEqual(keepaliveOf(300, 2));

    pauseRequest.resolve(successfulUpdate);
    await pauseSave;
  });

  it("keeps a keepalive's report when an older save of that position fails", async () => {
    const pauseRequest = deferred<{ error: true; message: string }>();
    updateMediaWatchProgress.mockReturnValueOnce(pauseRequest.promise);
    const fetchMock = stubKeepalive();
    const { result } = renderSaver();

    const { pauseSave } = await startPauseSave(result);
    pagehide();
    expect(fetchMock).toHaveBeenCalledOnce();

    pauseRequest.resolve(apiFailure("offline"));
    await pauseSave;
    await act(async () => {
      await result.current.flushProgress();
    });

    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();
  });

  it("does not count a save skipped for an unknown duration as reported", async () => {
    updateMediaWatchProgress.mockResolvedValue(successfulUpdate);
    const { result, durationRef } = renderSaver({ duration: 0 });

    await act(async () => {
      await result.current.handlePauseSave();
    });
    expect(updateMediaWatchProgress).not.toHaveBeenCalled();

    durationRef.current = 1000;
    await act(async () => {
      await result.current.flushProgress();
    });

    expect(updateMediaWatchProgress).toHaveBeenCalledExactlyOnceWith(
      ...saveOf(300, 1),
    );
  });

  it("does not count a keepalive skipped for an unknown duration as reported", async () => {
    const fetchMock = stubKeepalive();
    const { durationRef } = renderSaver({ duration: 0 });

    await act(async () => {
      window.dispatchEvent(new Event("pagehide"));
    });
    expect(fetchMock).not.toHaveBeenCalled();

    durationRef.current = 1000;
    await act(async () => {
      window.dispatchEvent(new Event("pagehide"));
    });

    expect(fetchMock).toHaveBeenCalledOnce();
    expect(requestBody(fetchMock)).toEqual(keepaliveOf(300, 1));
  });

  it("saves progress above the 30-second floor", async () => {
    updateMediaWatchProgress.mockResolvedValueOnce(successfulUpdate);
    const { result } = renderSaver({ time: 45 });

    await act(async () => {
      await result.current.handlePauseSave();
    });

    expect(updateMediaWatchProgress).toHaveBeenCalledWith(...saveOf(45, 1));
  });

  it("reports nothing from a page that never played", async () => {
    const fetchMock = stubKeepalive();
    const { result } = renderSaver({ playing: false });

    const visibilitySpy = vi
      .spyOn(document, "visibilityState", "get")
      .mockReturnValue("hidden");
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
      window.dispatchEvent(new Event("pagehide"));
      await result.current.handlePauseSave();
      await result.current.flushProgress();
    });
    visibilitySpy.mockRestore();

    expect(fetchMock).not.toHaveBeenCalled();
    expect(updateMediaWatchProgress).not.toHaveBeenCalled();
  });

  it("does not report a position again on close or exit", async () => {
    // A paused tab left open while the viewer went on watching elsewhere: its
    // stale position must not overwrite the newer progress.
    updateMediaWatchProgress.mockResolvedValue(successfulUpdate);
    const fetchMock = stubKeepalive();
    const { result, currentTimeRef } = renderSaver();

    await act(async () => {
      await result.current.handlePauseSave();
    });
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();

    currentTimeRef.current = 300.4;
    const visibilitySpy = vi
      .spyOn(document, "visibilityState", "get")
      .mockReturnValue("hidden");
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
      window.dispatchEvent(new Event("pagehide"));
      await result.current.flushProgress();
      await result.current.handlePauseSave();
    });
    visibilitySpy.mockRestore();

    expect(fetchMock).not.toHaveBeenCalled();
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();
  });

  it("reports a position moved since the last save, even while paused", async () => {
    updateMediaWatchProgress.mockResolvedValue(successfulUpdate);
    const { result, currentTimeRef } = renderSaver({ playing: false });

    // The end is reported even without a play seen here, which gives the
    // page a last reported position to measure the next one from.
    await act(async () => {
      await result.current.handleEndedSave();
    });
    currentTimeRef.current = 450;
    await act(async () => {
      await result.current.flushProgress();
    });

    expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2);
    expect(updateMediaWatchProgress).toHaveBeenLastCalledWith(...saveOf(450, 2));
  });

  it("retries a position whose save failed", async () => {
    updateMediaWatchProgress
      .mockResolvedValueOnce(apiFailure("offline"))
      .mockResolvedValueOnce(successfulUpdate);
    const { result } = renderSaver();

    await act(async () => {
      await result.current.handlePauseSave();
    });
    await act(async () => {
      await result.current.flushProgress();
    });

    expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2);
    expect(updateMediaWatchProgress).toHaveBeenLastCalledWith(...saveOf(300, 2));
  });

  it("retries a position whose keepalive save failed", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response("{}", { status: 500 }))
      .mockResolvedValueOnce(new Response("{}"));
    vi.stubGlobal("fetch", fetchMock);
    renderSaver();

    pagehide();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce());
    // Let the failed response settle before the next lifecycle event.
    await act(async () => {});
    pagehide();

    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(2));
  });

  it("always saves the end, even right after a pause save", async () => {
    updateMediaWatchProgress.mockResolvedValue(apiSuccess({ watched: true }));
    const { result } = renderSaver({ time: 999.8 });

    await act(async () => {
      await result.current.handlePauseSave();
      await result.current.handleEndedSave();
    });

    expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2);
    expect(updateMediaWatchProgress).toHaveBeenLastCalledWith(...saveOf(1000, 2));
  });

  // The stream of a cut file ends well before the stored duration.
  it.each([
    ["movie", () => movieMediaRef(7)],
    ["episode", () => episodeMediaRef(7)],
  ])("leaves the %s watched when its stream ended early", async (_name, media) => {
    updateMediaWatchProgress.mockResolvedValue(successfulUpdate);
    const fetchMock = stubKeepalive();
    const { result, currentTimeRef } = renderSaver({ time: 940, media });

    await act(async () => {
      await result.current.handlePauseSave();
      await result.current.handleEndedSave();
      await result.current.flushProgress();
    });
    pagehide();

    expect(updateMediaWatchProgress.mock.calls.map(([, sec]) => sec as number)).toEqual([940, 1000]);
    expect(fetchMock).not.toHaveBeenCalled();

    // Watched again.
    currentTimeRef.current = 50;
    await act(async () => {
      await result.current.flushProgress();
    });
    expect(updateMediaWatchProgress.mock.calls.at(-1)?.[1]).toBe(50);
  });

  it("keeps the completion when the pause at the end waited for a save", async () => {
    let answer!: (result: typeof successfulUpdate) => void;
    updateMediaWatchProgress
      .mockReturnValueOnce(new Promise((resolve) => (answer = resolve)))
      .mockResolvedValue(successfulUpdate);
    const { result } = renderSaver({ time: 940 });

    await act(async () => {
      const saves = [
        result.current.handlePauseSave(),
        result.current.handlePauseSave(),
        result.current.handleEndedSave(),
      ];
      answer(successfulUpdate);
      await Promise.all(saves);
    });

    expect(updateMediaWatchProgress.mock.calls.map(([, sec]) => sec as number)).toEqual([940, 1000]);
  });

  it("leaves only after the completion that came while an earlier save was out", async () => {
    const pause = deferred<typeof successfulUpdate>();
    const completion = deferred<typeof successfulUpdate>();
    updateMediaWatchProgress
      .mockReturnValueOnce(pause.promise)
      .mockReturnValueOnce(completion.promise);
    const { result } = renderSaver({ time: 940 });
    const left = vi.fn();
    await startPauseSave(result);
    void startFlush(result).then(left);

    await act(async () => {
      void result.current.handleEndedSave();
      pause.resolve(successfulUpdate);
      await vi.waitFor(() => expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2));
    });
    expect(left).not.toHaveBeenCalled();

    completion.resolve(successfulUpdate);
    await waitFor(() => expect(left).toHaveBeenCalledOnce());
    expect(updateMediaWatchProgress.mock.calls.map(([, sec]) => sec as number)).toEqual([940, 1000]);
  });

  it("saves the end again on the way out when its save failed", async () => {
    updateMediaWatchProgress
      .mockResolvedValueOnce(apiFailure("offline"))
      .mockResolvedValueOnce(successfulUpdate);
    const { result } = renderSaver({ time: 940 });

    await act(async () => {
      await result.current.handleEndedSave();
      await result.current.flushProgress();
    });

    expect(updateMediaWatchProgress).toHaveBeenLastCalledWith(...saveOf(1000, 2));
  });

  async function advance(ms: number) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(ms);
    });
  }

  it("skips interval saves while the position has not moved", async () => {
    vi.useFakeTimers();
    updateMediaWatchProgress.mockResolvedValue(successfulUpdate);
    const { currentTimeRef } = renderSaver();

    await advance(15_000);
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();

    // Buffering: still playing, no time has passed in the media.
    await advance(30_000);
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();

    currentTimeRef.current = 315;
    await advance(15_000);
    expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2);
  });

  it("stops the interval save once saving is turned off", async () => {
    vi.useFakeTimers();
    updateMediaWatchProgress.mockResolvedValue(successfulUpdate);
    const { rerender, currentTimeRef } = renderSaver({ enabled: true });
    await advance(15_000);
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();

    rerender({ enabled: false });
    currentTimeRef.current = 400;
    await advance(60_000);
    expect(updateMediaWatchProgress).toHaveBeenCalledOnce();
  });

  // The trailer pre-roll plays while saving is off; that playback is not the
  // viewer watching the movie, so a page that only showed the trailer
  // reports nothing on exit.
  it("does not count playback while saving was off as having played", async () => {
    updateMediaWatchProgress.mockResolvedValue(successfulUpdate);
    const { result, rerender } = renderSaver({ enabled: false, playing: true });

    rerender({ enabled: true, playing: false });
    await act(async () => {
      await result.current.flushProgress();
    });

    expect(updateMediaWatchProgress).not.toHaveBeenCalled();
  });

  it("uses a tech-details duration that arrives after mount", async () => {
    const fetchMock = stubKeepalive();
    const { rerender } = renderSaver({ duration: 0 });

    rerender({ fallbackDurationSec: 5400 });
    pagehide();

    await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce());
    expect(requestBody(fetchMock)).toMatchObject({ duration_sec: 5400 });
  });

  it("reports a position one second past the last save", async () => {
    updateMediaWatchProgress.mockResolvedValue(successfulUpdate);
    const { result, currentTimeRef } = renderSaver();

    await act(async () => {
      await result.current.flushProgress();
    });
    currentTimeRef.current = 301;
    await act(async () => {
      await result.current.flushProgress();
    });

    expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2);
    expect(updateMediaWatchProgress.mock.calls[1]?.[1]).toBe(301);
  });

  // An older save finishing must not mark a newer, still-queued position as
  // delivered, or the page close would skip the keepalive that carries it.
  it("still sends a keepalive for a queued position after an older save settles", async () => {
    const firstSave = deferred<typeof successfulUpdate>();
    const secondSave = deferred<typeof successfulUpdate>();
    updateMediaWatchProgress
      .mockReturnValueOnce(firstSave.promise)
      .mockReturnValueOnce(secondSave.promise);
    const fetchMock = stubKeepalive();
    const { result, currentTimeRef } = renderSaver();

    const { pauseSave } = await startPauseSave(result);
    currentTimeRef.current = 400;
    const exitSave = startFlush(result);
    firstSave.resolve(successfulUpdate);
    await pauseSave;
    await waitFor(() => expect(updateMediaWatchProgress).toHaveBeenCalledTimes(2));

    pagehide();
    await waitFor(() => expect(fetchMock).toHaveBeenCalledOnce());
    expect(requestBody(fetchMock)).toMatchObject({ progress_sec: 400 });

    secondSave.resolve(successfulUpdate);
    await exitSave;
  });
});
