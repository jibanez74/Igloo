import { act, cleanup, renderHook } from "@testing-library/react";
import { fireEvent } from "@testing-library/dom";
import { useLayoutEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useStreamWindow } from "@/hooks/useStreamWindow";
import {
  DIRECT_PLAY_STALL_TIMEOUT_MS,
  HLS_SEEK_SETTLE_MS,
  HLS_SESSION_KEEPALIVE_INTERVAL_MS,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
} from "@/lib/constants";
import type { StreamWindowDecision } from "@/lib/stream-window";
import { nextHlsSeekInputOrder } from "@/lib/video-playback";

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
    positionSec: () => 900,
    sessionStartSec: 600,
    resolvedMode: "720p_3mbps",
    techLoaded: true,
    directAvailable: true,
    hevcCopyFallbackMode: undefined,
    ...overrides,
  };
}

const directPlay = (overrides: Partial<Viewer> = {}): Partial<HookProps> => ({
  windowKey: "movie:7:direct:0:session:0",
  streamUrl: "/api/movies/7/stream",
  isHls: false,
  viewer: viewer({ resolvedMode: "direct", sessionStartSec: 0, ...overrides }),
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

  it.each<[string, Partial<HookProps>]>([
    ["HLS playback", {}],
    ["a player that is not up yet", { ...directPlay(), active: false }],
    [
      "direct play that is still undecided",
      directPlay({ techLoaded: false }),
    ],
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
      result.current.seekTo(4000, 610);
    });
    rerender({
      ...initialProps,
      onDecision: (decision) => later.push(decision),
    });
    await advance(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([]);
    expect(later).toEqual([
      { kind: "rebase", atSec: 4000, source: "controls" },
    ]);
  });

  it("drops what was still waiting on unmount", async () => {
    const { result, unmount, decisions } = renderStreamWindow();

    act(() => {
      result.current.seekTo(4000, 610);
      result.current.capacityBusy(1);
    });
    unmount();
    await advance(10_000);

    expect(decisions).toEqual([]);
  });

  it("yields a control seek to a newer seek the player is settling", async () => {
    const { result, decisions } = renderStreamWindow();

    act(() => {
      result.current.seekTo(4000, 610);
    });
    result.current.pendingElementSeekOrderRef.current = nextHlsSeekInputOrder();
    await advance(HLS_SEEK_SETTLE_MS);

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
          duringCommit?.(() =>
            streamWindow.elementSeekSettled(610, 4000, nextHlsSeekInputOrder()),
          );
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
      result.current.elementSeekSettled(610, 4000, nextHlsSeekInputOrder());
    });
    expect(decisions.at(-1)).toEqual({
      kind: "rebase",
      atSec: 4000,
      source: "element",
    });
  });
});

describe("useStreamWindow element seeks", () => {
  it("drops a seek reported through a replaced window's handler", () => {
    const { result, rerender, decisions, initialProps } = renderStreamWindow();
    const replaced = result.current.elementSeekSettled;

    rerender({
      ...initialProps,
      windowKey: "movie:7:720p_3mbps:0:session:1190",
      viewer: viewer({ sessionStartSec: 1190 }),
    });
    act(() => {
      replaced(610, 650, nextHlsSeekInputOrder());
    });
    expect(decisions).toEqual([]);

    act(() => {
      result.current.elementSeekSettled(1200, 650, nextHlsSeekInputOrder());
    });
    expect(decisions).toEqual([
      { kind: "rebase", atSec: 650, source: "element" },
    ]);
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

  it("leaves a watch room's session to the room", async () => {
    const { unmount } = renderStreamWindow({ viewer: undefined });

    unmount();
    await advance(0);

    expect(fetch).not.toHaveBeenCalled();
  });
});
