import { act, cleanup, renderHook } from "@testing-library/react";
import { fireEvent } from "@testing-library/dom";
import { useLayoutEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useStreamWindow } from "@/hooks/useStreamWindow";
import {
  DIRECT_PLAY_STALL_TIMEOUT_MS,
  HLS_SESSION_KEEPALIVE_INTERVAL_MS,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
} from "@/lib/constants";
import type { StreamWindowDecision } from "@/lib/stream-window";

type HookProps = Parameters<typeof useStreamWindow>[0];
type Viewer = NonNullable<HookProps["viewer"]>;

const SESSION_ID = "0b8f9a52-3c1d-4e6f-8a7b-9c0d1e2f3a4b";
const HLS_URL = `/api/movies/7/hls/720p/playlist.m3u8?playback_session=${SESSION_ID}&start=600`;

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("#EXTM3U")));
});

// Unmounting defers the session stop a task. Unmounted here, on the fake clock,
// it cannot fire inside the next test.
afterEach(() => {
  cleanup();
  vi.clearAllTimers();
});

function viewer(overrides: Partial<Viewer> = {}): Viewer {
  return {
    media: { kind: "movie", id: 7 },
    playbackSessionId: SESSION_ID,
    videoRef: { current: document.createElement("video") },
    changingWindow: () => false,
    keepsWindow: () => true,
    pendingSeekSec: () => null,
    positionSec: () => 900,
    resolvedMode: "720p_3mbps",
    techLoaded: true,
    directAvailable: true,
    hevcCopyFallbackMode: undefined,
    ...overrides,
  };
}

function videoWithMetadata() {
  const video = document.createElement("video");
  Object.defineProperty(video, "readyState", { value: HTMLMediaElement.HAVE_METADATA });
  return video;
}

const directPlay = (overrides: Partial<Viewer> = {}): Partial<HookProps> => ({
  windowKey: "movie:7:direct:0:session:0",
  streamUrl: "/api/movies/7/stream",
  isHls: false,
  viewer: viewer({ resolvedMode: "direct", ...overrides }),
});

function renderStreamWindow(overrides: Partial<HookProps> = {}) {
  const decisions: StreamWindowDecision[] = [];
  const initialProps: HookProps = {
    windowKey: "movie:7:720p:0:session:600",
    streamUrl: HLS_URL,
    isHls: true,
    active: true,
    onDecision: (decision) => decisions.push(decision),
    viewer: viewer(),
    ...overrides,
  };
  const rendered = renderHook((props: HookProps) => useStreamWindow(props), {
    initialProps,
  });
  return { ...rendered, decisions, initialProps };
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

const fetchedUrls = () =>
  vi.mocked(fetch).mock.calls.map(([url]) => String(url));

describe("useStreamWindow direct-play stall guard", () => {
  it("switches mode exactly once when no metadata arrives in time", async () => {
    const { decisions } = renderStreamWindow(directPlay());

    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS - 1);
    expect(decisions).toEqual([]);

    await advance(1);
    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS * 2);
    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "remux", cause: "direct-play" },
    ]);
  });

  it("stands down once metadata loads", async () => {
    const video = document.createElement("video");
    const { decisions } = renderStreamWindow(
      directPlay({ videoRef: { current: video } }),
    );

    fireEvent(video, new Event("loadedmetadata"));
    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS * 2);

    expect(decisions).toEqual([]);
  });

  function setVisibility(state: DocumentVisibilityState) {
    vi.spyOn(document, "visibilityState", "get").mockReturnValue(state);
    fireEvent(document, new Event("visibilitychange"));
  }

  it("waits for a hidden tab to be shown, then gives the load its full time", async () => {
    setVisibility("hidden");
    const { decisions } = renderStreamWindow(directPlay());

    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS * 2);
    setVisibility("visible");
    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS - 1);
    setVisibility("hidden");
    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS * 2);
    setVisibility("visible");
    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS - 1);
    expect(decisions).toEqual([]);

    await advance(1);
    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "remux", cause: "direct-play" },
    ]);
  });

  it("stays stood down when a loaded tab is hidden and shown again", async () => {
    const video = document.createElement("video");
    const { decisions } = renderStreamWindow(directPlay({ videoRef: { current: video } }));

    fireEvent(video, new Event("loadedmetadata"));
    setVisibility("hidden");
    setVisibility("visible");
    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS * 2);

    expect(decisions).toEqual([]);
  });

  it("leaves nothing behind from a title replaced while the tab is hidden", async () => {
    setVisibility("hidden");
    const { decisions, initialProps, rerender } = renderStreamWindow(directPlay());

    rerender({ ...initialProps, windowKey: "movie:8:direct:0:session:0", active: false });
    setVisibility("visible");
    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS * 2);

    expect(decisions).toEqual([]);
  });

  it.each<[string, Partial<HookProps>]>([
    ["HLS playback", {}],
    ["a player that is not up yet", { ...directPlay(), active: false }],
    [
      "direct play that is still undecided",
      directPlay({ techLoaded: false }),
    ],
    ["a player with no video element yet", directPlay({ videoRef: { current: null } })],
    ["a video that already has its metadata", directPlay({ videoRef: { current: videoWithMetadata() } })],
  ])("stays disarmed for %s", async (_name, overrides) => {
    const { decisions } = renderStreamWindow(overrides);

    await advance(DIRECT_PLAY_STALL_TIMEOUT_MS * 2);

    expect(decisions).toEqual([]);
  });
});

describe("useStreamWindow view", () => {
  it("shows the capacity wait until the manifest loads", () => {
    const { result } = renderStreamWindow();

    act(() => {
      result.current.capacityBusy(5);
    });
    expect(result.current.waitingForCapacity).toBe(true);

    act(() => {
      result.current.manifestLoaded();
    });
    expect(result.current.waitingForCapacity).toBe(false);
  });

  it("drops the capacity wait and its retry when the stream window changes", async () => {
    const { result, rerender, decisions, initialProps } = renderStreamWindow();

    act(() => {
      result.current.capacityBusy(5);
    });
    rerender({ ...initialProps, windowKey: "movie:7:1080p:0:session:600" });

    expect(result.current.waitingForCapacity).toBe(false);
    await advance(10_000);
    expect(decisions).toEqual([]);
  });

  // A rebase to the window's own start changes the stream's URL alone.
  it("drops the old source's late loss report once the same window reloads", async () => {
    const { result, rerender, decisions, initialProps } = renderStreamWindow();
    act(() => {
      result.current.sessionLost(900);
      result.current.sessionLost(900);
      result.current.seekOutsideSession(600);
      result.current.sessionLost(900);
    });

    rerender({ ...initialProps, streamUrl: `${HLS_URL}&reload=2` });
    await advance(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions.at(-1)).toEqual({ kind: "rebase", atSec: 600, sessionLost: true });
  });

  it("counts every recovery attempt", () => {
    const { result, decisions } = renderStreamWindow();

    act(() => {
      result.current.sessionLost(900);
    });

    expect(result.current.recoveryAttempt).toBe(1);
    expect(decisions).toEqual([{ kind: "reload", atSec: 900 }]);
  });

  it("decides through the handler of the latest render", async () => {
    const { result, rerender, decisions, initialProps } = renderStreamWindow();
    const later: StreamWindowDecision[] = [];

    act(() => {
      result.current.capacityBusy(1);
    });
    rerender({
      ...initialProps,
      onDecision: (decision) => later.push(decision),
    });
    await advance(1000);

    expect(decisions).toEqual([]);
    expect(later).toEqual([{ kind: "reload", atSec: null }]);
  });

  it("drops what was still waiting on unmount", async () => {
    const { result, unmount, decisions } = renderStreamWindow();

    act(() => {
      result.current.capacityBusy(1);
    });
    unmount();
    await advance(10_000);

    expect(decisions).toEqual([]);
  });
});

describe("useStreamWindow window change", () => {
  // The old player lives until the passive effects run. A seek it was still
  // settling used to reach the switched-to window and rebase it again.
  it("judges a report made before the old player is torn down against the old window", () => {
    const decisions: StreamWindowDecision[] = [];
    let duringCommit: ((report: () => void) => void) | undefined;
    const failed: HookProps = {
      windowKey: "movie:7:remux:0:session:600:hevc",
      streamUrl: HLS_URL,
      isHls: true,
      active: true,
      onDecision: (decision) => decisions.push(decision),
      viewer: viewer({
        resolvedMode: "remux",
        hevcCopyFallbackMode: "1080p_6mbps",
      }),
    };
    const { result, rerender } = renderHook(
      (props: HookProps) => {
        const streamWindow = useStreamWindow(props);
        // Runs in the commit, before any passive effect.
        useLayoutEffect(() => {
          duringCommit?.(() => streamWindow.seekOutsideSession(4000));
        });
        return streamWindow;
      },
      { initialProps: failed },
    );

    act(() => {
      result.current.decodeFailure();
    });
    duringCommit = (report) => report();
    rerender({
      ...failed,
      windowKey: "movie:7:1080p_6mbps:0:session:600",
      viewer: viewer({ resolvedMode: "1080p_6mbps" }),
    });
    duringCommit = undefined;

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);

    // Once the old player is gone, the new stream's seeks count again.
    act(() => {
      result.current.seekOutsideSession(4000);
    });
    expect(decisions.at(-1)).toEqual({ kind: "rebase", atSec: 4000, sessionLost: false });
  });
});

describe("useStreamWindow timers during a commit", () => {
  // A timer can fire after a render commits and before its passive effects.
  const renderWithCommitHook = (initialProps: HookProps) => {
    const duringCommit: { run?: () => void } = {};
    const rendered = renderHook(
      (props: HookProps) => {
        const streamWindow = useStreamWindow(props);
        useLayoutEffect(() => {
          duringCommit.run?.();
        });
        return streamWindow;
      },
      { initialProps },
    );
    return { ...rendered, duringCommit };
  };

  it("never falls back from direct play once the viewer chose an HLS mode", () => {
    const decisions: StreamWindowDecision[] = [];
    const direct: HookProps = {
      windowKey: "",
      streamUrl: "",
      isHls: false,
      active: true,
      onDecision: (decision) => decisions.push(decision),
      ...directPlay(),
    };
    const { rerender, duringCommit } = renderWithCommitHook(direct);

    duringCommit.run = () => {
      vi.advanceTimersByTime(DIRECT_PLAY_STALL_TIMEOUT_MS);
    };
    rerender({
      ...direct,
      windowKey: "movie:7:720p_3mbps:0:session:0",
      streamUrl: HLS_URL,
      isHls: true,
      viewer: viewer(),
    });

    expect(decisions).toEqual([]);
  });

  it("runs a spaced session retry through the render just committed", () => {
    const earlier: StreamWindowDecision[] = [];
    const later: StreamWindowDecision[] = [];
    const props: HookProps = {
      windowKey: "movie:7:720p_3mbps:0:session:600",
      streamUrl: HLS_URL,
      isHls: true,
      active: true,
      onDecision: (decision) => earlier.push(decision),
      viewer: viewer(),
    };
    const { result, rerender, duringCommit } = renderWithCommitHook(props);

    act(() => {
      result.current.sessionLost(900);
      result.current.sessionLost(900);
    });
    duringCommit.run = () => {
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    };
    rerender({ ...props, onDecision: (decision) => later.push(decision) });

    expect(earlier).toEqual([{ kind: "reload", atSec: 900 }]);
    expect(later).toEqual([{ kind: "reload", atSec: 900 }]);
  });
});

describe("useStreamWindow keepalive", () => {
  // A personal stream must not have an evicted session recreated at the
  // window start: after a long sleep the playhead can be far past it.
  it("pings a viewer's session refresh-only and reloads a lost one where the viewer is", async () => {
    vi.mocked(fetch).mockImplementation(
      async () => new Response("gone", { status: 404 }),
    );
    const { decisions } = renderStreamWindow();

    await advance(HLS_SESSION_KEEPALIVE_INTERVAL_MS);

    expect(fetchedUrls()).toEqual([`${HLS_URL}&keepalive=1`]);
    expect(decisions).toEqual([{ kind: "reload", atSec: 900 }]);
  });

  it("pings a watch room's stream as it is", async () => {
    const roomUrl = "/api/watch-rooms/3/hls/720p/playlist.m3u8";
    renderStreamWindow({
      windowKey: "3:720p",
      streamUrl: roomUrl,
      viewer: undefined,
    });

    await advance(HLS_SESSION_KEEPALIVE_INTERVAL_MS);

    expect(fetchedUrls()).toEqual([roomUrl]);
  });

  // A refresh-only ping would read the session the server has not seated yet
  // as lost.
  it("pauses while waiting for capacity", async () => {
    const { result } = renderStreamWindow();

    act(() => {
      result.current.capacityBusy(600);
    });
    await advance(HLS_SESSION_KEEPALIVE_INTERVAL_MS * 2);
    expect(fetch).not.toHaveBeenCalled();

    act(() => {
      result.current.manifestLoaded();
    });
    await advance(HLS_SESSION_KEEPALIVE_INTERVAL_MS);
    expect(fetch).toHaveBeenCalledOnce();
  });

  it.each<[string, Partial<HookProps>]>([
    ["direct play", directPlay({ techLoaded: false })],
    ["a player that is not up", { active: false }],
  ])("never pings for %s", async (_name, overrides) => {
    renderStreamWindow(overrides);

    await advance(HLS_SESSION_KEEPALIVE_INTERVAL_MS * 2);

    expect(fetch).not.toHaveBeenCalled();
  });
});

describe("useStreamWindow session stop", () => {
  it("stops a viewer's HLS session once the stream is gone", async () => {
    const { unmount } = renderStreamWindow();

    unmount();
    await advance(0);

    expect(fetchedUrls()).toEqual([
      `/api/movies/7/hls/session/stop?playback_session=${SESSION_ID}`,
    ]);
    expect(fetch).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ method: "POST", keepalive: false }),
    );
  });

  it("stops the session with keepalive when the page goes away, and only once", async () => {
    const { unmount } = renderStreamWindow();

    window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: false }));
    unmount();
    await advance(0);

    expect(fetchedUrls()).toEqual([
      `/api/movies/7/hls/session/stop?playback_session=${SESSION_ID}`,
    ]);
    expect(fetch).toHaveBeenCalledWith(
      expect.any(String),
      expect.objectContaining({ keepalive: true }),
    );
  });

  // A page kept in the back-forward cache comes back still playing.
  it("keeps the session when the page is only cached", async () => {
    renderStreamWindow();

    window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true }));
    await advance(0);

    expect(fetch).not.toHaveBeenCalled();
  });

  it("leaves a watch room's session to the room", async () => {
    const { unmount } = renderStreamWindow({ viewer: undefined });

    unmount();
    await advance(0);

    expect(fetch).not.toHaveBeenCalled();
  });
});
