import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  HLS_CAPACITY_RETRY_MAX_ATTEMPTS,
  HLS_FORWARD_REBASE_THRESHOLD_SEC,
  HLS_SEEK_SETTLE_MS,
  HLS_SESSION_LOST_INCIDENT_WINDOW_MS,
  HLS_SESSION_LOST_MAX_ATTEMPTS,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
  MEDIA_ERR_DECODE,
  MEDIA_ERR_SRC_NOT_SUPPORTED,
} from "@/lib/constants";
import {
  createStreamWindowController,
  type StreamWindowDecision,
  type StreamWindowInputs,
  type ViewerStreamInputs,
} from "@/lib/stream-window";
import { nextHlsSeekInputOrder } from "@/lib/video-playback";

beforeEach(() => {
  vi.useFakeTimers();
});

const HLS_WINDOW = "movie:1:720p:0:session:600";
const FAR_SEC = 600 + HLS_FORWARD_REBASE_THRESHOLD_SEC + 1;

const hlsViewer: ViewerStreamInputs = {
  isHls: true,
  sessionStartSec: 600,
  resolvedMode: "720p_3mbps",
  techLoaded: true,
  directAvailable: true,
  hevcCopyFallbackMode: undefined,
  newerElementSeekPending: () => false,
};

const directViewer: ViewerStreamInputs = {
  ...hlsViewer,
  isHls: false,
  sessionStartSec: 0,
  resolvedMode: "direct",
};

const hevcCopyViewer: ViewerStreamInputs = {
  ...hlsViewer,
  resolvedMode: "remux",
  hevcCopyFallbackMode: "1080p_6mbps",
};

/** `null` opens a stream with no viewer, as a watch room does. */
function openWindow(viewer: ViewerStreamInputs | null = hlsViewer) {
  const decisions: StreamWindowDecision[] = [];
  const controller = createStreamWindowController();
  let inputs: StreamWindowInputs = {
    windowKey: HLS_WINDOW,
    onDecision: (decision) => decisions.push(decision),
    viewer: viewer ?? undefined,
  };
  controller.sync(inputs);
  controller.enterWindow(inputs.windowKey);
  /** A render commits its facts; the window follows with the old player. */
  const commit = (next: Partial<StreamWindowInputs>) => {
    inputs = { ...inputs, ...next };
    controller.sync(inputs);
  };
  const move = (next: Partial<StreamWindowInputs>) => {
    commit(next);
    controller.enterWindow(inputs.windowKey);
  };
  return { controller, decisions, commit, move };
}

const reloads = (decisions: StreamWindowDecision[]) =>
  decisions.filter((decision) => decision.kind === "reload");

describe("stream window session recovery", () => {
  it("reloads at once on the first lost session", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(42);

    expect(decisions).toEqual([{ kind: "reload", atSec: 42 }]);
    expect(controller.getView().recoveryAttempt).toBe(1);
  });

  // The player reports each lost session once, so a report that arrives too
  // soon is the next failure. Dropping it left the player stalled with
  // nothing scheduled.
  it("spaces a loss that follows too soon instead of dropping it", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(42);
    vi.advanceTimersByTime(500);
    controller.sessionLost(42);
    expect(decisions).toHaveLength(1);

    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS - 500 - 1);
    expect(decisions).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(decisions).toHaveLength(2);
  });

  it("keeps one retry for a loss reported again while it waits", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(42);
    vi.advanceTimersByTime(500);
    controller.sessionLost(50);
    controller.sessionLost(51);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions).toEqual([
      { kind: "reload", atSec: 42 },
      { kind: "reload", atSec: 50 },
    ]);
  });

  it("schedules the next spaced retry after a spaced one has run", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(10);
    controller.sessionLost(20);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    controller.sessionLost(30);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions.map((decision) => "atSec" in decision && decision.atSec))
      .toEqual([10, 20, 30]);
  });

  // The budget used to reset on every stream-window change, and a recovery
  // changes the window itself, so a 404 that kept coming back never ran out.
  it("gives up after the attempt budget, across the windows a recovery opens", () => {
    const { controller, decisions, move } = openWindow();

    for (let attempt = 0; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt++) {
      controller.sessionLost(42);
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
      move({ windowKey: `${HLS_WINDOW}:reload:${attempt}` });
    }
    expect(reloads(decisions)).toHaveLength(HLS_SESSION_LOST_MAX_ATTEMPTS);

    controller.sessionLost(42);

    expect(reloads(decisions)).toHaveLength(HLS_SESSION_LOST_MAX_ATTEMPTS);
    expect(decisions.at(-1)).toEqual({
      kind: "give-up",
      cause: "session-lost",
      message: expect.stringContaining("could not be recovered"),
    });
  });

  it("starts a new incident with a full budget after a quiet period", () => {
    const { controller, decisions } = openWindow();

    for (let attempt = 0; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt++) {
      controller.sessionLost(42);
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    }
    vi.advanceTimersByTime(HLS_SESSION_LOST_INCIDENT_WINDOW_MS);

    controller.sessionLost(3_600);

    expect(decisions.at(-1)).toEqual({ kind: "reload", atSec: 3_600 });
    // Keeps counting across incidents so every attempt is announced.
    expect(controller.getView().recoveryAttempt).toBe(
      HLS_SESSION_LOST_MAX_ATTEMPTS + 1,
    );
  });

  it("restores the budget and drops a pending retry on reset", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(42);
    controller.sessionLost(42);
    controller.resetRecovery();
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    expect(decisions).toHaveLength(1);

    for (let attempt = 0; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt++) {
      controller.sessionLost(42);
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    }
    expect(reloads(decisions)).toHaveLength(HLS_SESSION_LOST_MAX_ATTEMPTS + 1);
  });

  it("recovers a watch room's stream, which has no viewer of its own", () => {
    const { controller, decisions } = openWindow(null);

    controller.sessionLost(42);

    expect(decisions).toEqual([{ kind: "reload", atSec: 42 }]);
  });
});

describe("stream window capacity retry", () => {
  it("waits for the Retry-After delay before reloading", () => {
    const { controller, decisions } = openWindow();

    controller.capacityBusy(7);

    expect(controller.getView().waitingForCapacity).toBe(true);
    vi.advanceTimersByTime(6_999);
    expect(decisions).toEqual([]);

    vi.advanceTimersByTime(1);
    expect(decisions).toEqual([{ kind: "reload", atSec: null }]);
    // The retry request itself can park server-side for up to 15s waiting for
    // a transcode permit, so the explanation must stay up across it.
    expect(controller.getView().waitingForCapacity).toBe(true);
  });

  it("keeps the capacity notice up until a manifest arrives", () => {
    const { controller } = openWindow();

    controller.capacityBusy(5);
    // A queued request parked for the server's full budget before being seated.
    vi.advanceTimersByTime(5_000 + 15_000);
    expect(controller.getView().waitingForCapacity).toBe(true);

    controller.manifestLoaded();
    expect(controller.getView().waitingForCapacity).toBe(false);
  });

  it("ignores duplicate busy signals while a retry is scheduled", () => {
    const { controller, decisions } = openWindow();

    controller.capacityBusy(5);
    controller.capacityBusy(5);
    vi.advanceTimersByTime(5_000);

    expect(decisions).toHaveLength(1);
  });

  it("gives up once the budget is exhausted", () => {
    const { controller, decisions } = openWindow();

    for (let i = 0; i < HLS_CAPACITY_RETRY_MAX_ATTEMPTS; i++) {
      controller.capacityBusy(1);
      vi.advanceTimersByTime(1_000);
    }
    expect(reloads(decisions)).toHaveLength(HLS_CAPACITY_RETRY_MAX_ATTEMPTS);

    controller.capacityBusy(1);

    expect(decisions.at(-1)).toEqual({
      kind: "give-up",
      cause: "capacity",
      message: expect.stringContaining("transcoding limit"),
    });
    expect(controller.getView().waitingForCapacity).toBe(false);
    vi.advanceTimersByTime(10_000);
    expect(reloads(decisions)).toHaveLength(HLS_CAPACITY_RETRY_MAX_ATTEMPTS);
  });

  it("resets the attempt budget when the stream window changes", () => {
    const { controller, decisions, move } = openWindow();

    for (let i = 0; i < HLS_CAPACITY_RETRY_MAX_ATTEMPTS; i++) {
      controller.capacityBusy(1);
      vi.advanceTimersByTime(1_000);
    }
    move({ windowKey: "movie:1:720p:0:session:1200" });

    controller.capacityBusy(1);

    expect(controller.getView().waitingForCapacity).toBe(true);
    vi.advanceTimersByTime(1_000);
    expect(decisions).toHaveLength(HLS_CAPACITY_RETRY_MAX_ATTEMPTS + 1);
    expect(decisions.every((decision) => decision.kind === "reload")).toBe(
      true,
    );
  });

  it("cancels a scheduled retry when the stream window changes", () => {
    const { controller, decisions, move } = openWindow();

    controller.capacityBusy(5);
    move({ windowKey: "movie:2:720p:0:session:0" });

    expect(controller.getView().waitingForCapacity).toBe(false);
    vi.advanceTimersByTime(10_000);
    expect(decisions).toEqual([]);
  });

  it("tells subscribers when the view changes, and only then", () => {
    const { controller } = openWindow();
    const listener = vi.fn();
    const unsubscribe = controller.subscribe(listener);

    controller.manifestLoaded();
    expect(listener).not.toHaveBeenCalled();

    controller.capacityBusy(5);
    expect(listener).toHaveBeenCalledOnce();

    unsubscribe();
    controller.manifestLoaded();
    expect(listener).toHaveBeenCalledOnce();
  });
});

// The seek bar seeks on every pointer move, so a rebase that went out at once
// rebased (and started a transcode) mid-drag, and on every ~10 s of travel
// back past the new session's start.
describe("stream window control seeks", () => {
  it("leaves a seek the session can serve to the element", () => {
    const { controller, decisions } = openWindow();

    expect(controller.seekTo(660, 610)).toBe(false);
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(controller.rebasePending()).toBe(false);
    expect(decisions).toEqual([]);
  });

  it.each([
    ["before the session's start", 599, 610],
    ["far past the playhead", FAR_SEC + 10, 610],
  ])("rebases a seek %s once the controls settle", (_name, target, current) => {
    const { controller, decisions } = openWindow();

    expect(controller.seekTo(target, current)).toBe(true);
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS - 1);
    expect(decisions).toEqual([]);
    expect(controller.rebasePending()).toBe(true);

    vi.advanceTimersByTime(1);
    expect(decisions).toEqual([
      { kind: "rebase", atSec: target, source: "controls" },
    ]);
    expect(controller.rebasePending()).toBe(false);
  });

  it("never rebases direct play", () => {
    const { controller, decisions } = openWindow(directViewer);

    expect(controller.seekTo(4000, 10)).toBe(false);
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([]);
  });

  it("rebases a run of seeks once, to where the run ended", () => {
    const { controller, decisions } = openWindow();

    for (const target of [3980, 3970, 3960, 3950]) {
      controller.seekTo(target, 610);
      vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS - 1);
    }
    vi.advanceTimersByTime(1);

    expect(decisions).toEqual([
      { kind: "rebase", atSec: 3950, source: "controls" },
    ]);
  });

  it("drops a far target the same drag came back from", () => {
    const { controller, decisions } = openWindow();

    controller.seekTo(4000, 610);
    controller.seekTo(620, 610);
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([]);
    expect(controller.rebasePending()).toBe(false);
  });

  it("drops a pending rebase when the stream window changes", () => {
    const { controller, decisions, move } = openWindow();

    controller.seekTo(4000, 610);
    move({ windowKey: "movie:1:1080p:0:session:600" });
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([]);
    expect(controller.rebasePending()).toBe(false);
  });

  it("drops its timers on dispose", () => {
    const { controller, decisions } = openWindow();

    controller.seekTo(4000, 610);
    controller.capacityBusy(1);
    controller.sessionLost(42);
    controller.sessionLost(42);
    controller.dispose();
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions).toEqual([{ kind: "reload", atSec: 42 }]);
  });

  it("decides with the inputs current when the timer fires", () => {
    const { controller, decisions, move } = openWindow();
    const later: StreamWindowDecision[] = [];

    controller.seekTo(4000, 610);
    move({ onDecision: (decision) => later.push(decision) });
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([]);
    expect(later).toEqual([
      { kind: "rebase", atSec: 4000, source: "controls" },
    ]);
  });
});

// The page's controls and the element's own seeks settle in overlapping
// windows. The first timer to fire used to decide: a far click followed by a
// picture-in-picture scrub rebased to the click, and a drag's settled report
// cancelled a far click made after it.
describe("stream window element seeks", () => {
  it("rebases a settled element seek the session cannot serve", () => {
    const { controller, decisions } = openWindow();

    controller.elementSeekSettled(HLS_WINDOW, 610, 4000, nextHlsSeekInputOrder());

    expect(decisions).toEqual([
      { kind: "rebase", atSec: 4000, source: "element" },
    ]);
  });

  it("leaves an element seek the session can serve alone", () => {
    const { controller, decisions } = openWindow();

    controller.elementSeekSettled(HLS_WINDOW, 610, 660, nextHlsSeekInputOrder());

    expect(decisions).toEqual([]);
  });

  it("yields a control seek to an element seek the viewer made after it", () => {
    let elementOrder = 0;
    const { controller, decisions } = openWindow({
      ...hlsViewer,
      newerElementSeekPending: (order) => elementOrder > order,
    });

    controller.seekTo(4000, 610);
    elementOrder = nextHlsSeekInputOrder();
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([]);
    expect(controller.rebasePending()).toBe(false);
  });

  it("rebases a control seek over an element seek made before it", () => {
    const elementOrder = nextHlsSeekInputOrder();
    const { controller, decisions } = openWindow({
      ...hlsViewer,
      newerElementSeekPending: (order) => elementOrder > order,
    });

    controller.seekTo(4000, 610);
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([
      { kind: "rebase", atSec: 4000, source: "controls" },
    ]);
  });

  it("ignores an element report older than a control seek still settling", () => {
    const { controller, decisions } = openWindow();
    const elementOrder = nextHlsSeekInputOrder();

    controller.seekTo(4000, 610);
    controller.elementSeekSettled(HLS_WINDOW, 610, 3000, elementOrder);
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([
      { kind: "rebase", atSec: 4000, source: "controls" },
    ]);
  });

  // The player reports through the handler of the render before: its times
  // were converted with that window's start. 610 to 650 fits the old session
  // but lies before the new one, and used to rebase the new window back.
  it("drops an element report made for a window that has been replaced", () => {
    const { controller, decisions, commit } = openWindow();

    commit({
      windowKey: "movie:1:720p_3mbps:0:session:1190",
      viewer: { ...hlsViewer, sessionStartSec: 1190 },
    });
    controller.elementSeekSettled(HLS_WINDOW, 610, 650, nextHlsSeekInputOrder());

    expect(decisions).toEqual([]);
  });

  it("lets an element report newer than a settling control seek replace it", () => {
    const { controller, decisions } = openWindow();

    controller.seekTo(4000, 610);
    controller.elementSeekSettled(HLS_WINDOW, 610, 3000, nextHlsSeekInputOrder());
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([
      { kind: "rebase", atSec: 3000, source: "element" },
    ]);
  });
});

describe("stream window direct-play fallback", () => {
  it.each([
    ["a decode error", MEDIA_ERR_DECODE],
    ["an unsupported source", MEDIA_ERR_SRC_NOT_SUPPORTED],
  ])("switches to remux on %s and takes the player's error", (_name, code) => {
    const { controller, decisions } = openWindow(directViewer);

    controller.nativeError(code);
    controller.playerError("The browser could not decode this video stream.");

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "remux", cause: "direct-play" },
    ]);
  });

  it("switches when direct play stalls before metadata", () => {
    const { controller, decisions } = openWindow(directViewer);

    controller.directPlayStalled();
    controller.directPlayStalled();

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "remux", cause: "direct-play" },
    ]);
  });

  it("reports an error it has no fallback for", () => {
    const { controller, decisions } = openWindow(directViewer);

    controller.nativeError(2);
    controller.playerError("A network error interrupted video playback.");

    expect(decisions).toEqual([
      {
        kind: "give-up",
        cause: "player",
        message: "A network error interrupted video playback.",
      },
    ]);
  });

  it("falls back once per window: a second error is reported", () => {
    const { controller, decisions } = openWindow(directViewer);

    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("first");
    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("second");

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "remux", cause: "direct-play" },
      { kind: "give-up", cause: "player", message: "second" },
    ]);
  });

  it("re-arms when the stream window changes", () => {
    const { controller, decisions, move } = openWindow(directViewer);

    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("first");
    move({ windowKey: "movie:1:direct:0:session:120" });
    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("second");

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "remux", cause: "direct-play" },
      { kind: "switch-mode", mode: "remux", cause: "direct-play" },
    ]);
  });

  // The stall timer can fire between the commit and the old player's teardown.
  it("never falls back once the viewer's own mode change is committed", () => {
    const { controller, decisions, commit } = openWindow(directViewer);

    commit({ windowKey: "movie:1:720p_3mbps:0:session:0", viewer: hlsViewer });
    controller.directPlayStalled();

    expect(decisions).toEqual([]);
  });

  it("never falls back before direct play was decided", () => {
    const { controller, decisions } = openWindow({
      ...directViewer,
      techLoaded: false,
    });

    controller.nativeError(MEDIA_ERR_DECODE);
    controller.directPlayStalled();

    expect(decisions).toEqual([]);
  });

  it("never falls back for a stream with no viewer of its own", () => {
    const { controller, decisions } = openWindow(null);

    controller.nativeError(MEDIA_ERR_DECODE);
    expect(controller.decodeFailure()).toBe(false);
    controller.playerError("The browser could not decode this video stream.");

    expect(decisions).toEqual([
      {
        kind: "give-up",
        cause: "player",
        message: "The browser could not decode this video stream.",
      },
    ]);
  });
});

describe("stream window HEVC copy fallback", () => {
  it("switches once and swallows the same window's later reports", () => {
    const { controller, decisions } = openWindow(hevcCopyViewer);

    expect(controller.decodeFailure()).toBe(true);
    expect(controller.decodeFailure()).toBe(true);
    // hls.js and the element both report the one failure.
    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("The browser could not decode this video stream.");

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);
  });

  // The transcode's render can commit while the failed player still reports.
  it("swallows the failed player's later reports once the fallback is committed", () => {
    const { controller, decisions, commit, move } = openWindow(hevcCopyViewer);
    const fallback = {
      windowKey: "movie:1:1080p_6mbps:0:session:600",
      viewer: { ...hlsViewer, resolvedMode: "1080p_6mbps" as const },
    };

    controller.decodeFailure();
    commit(fallback);
    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("The browser could not decode this video stream.");

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);

    // The transcode's own decode error is a real one.
    move(fallback);
    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("The browser could not decode this video stream.");
    expect(decisions.at(-1)).toMatchObject({ kind: "give-up", cause: "player" });
  });

  it("passes on where the viewer was before an hls.js recovery", () => {
    const { controller, decisions } = openWindow(hevcCopyViewer);

    controller.decodeFailure({ timeSec: 600, playing: true });

    expect(decisions).toEqual([
      {
        kind: "switch-mode",
        mode: "1080p_6mbps",
        cause: "hevc-copy",
        before: { timeSec: 600, playing: true },
      },
    ]);
  });

  it("takes the element's own decode error too, with its snapshot", () => {
    const { controller, decisions } = openWindow(hevcCopyViewer);

    controller.nativeError(MEDIA_ERR_SRC_NOT_SUPPORTED, {
      timeSec: null,
      playing: true,
    });
    controller.playerError("unsupported");

    expect(decisions).toEqual([
      {
        kind: "switch-mode",
        mode: "1080p_6mbps",
        cause: "hevc-copy",
        before: { timeSec: null, playing: true },
      },
    ]);
  });

  it("leaves a stream that declared no HEVC to the normal error", () => {
    const { controller, decisions } = openWindow();

    expect(controller.decodeFailure()).toBe(false);
    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("decode");

    expect(decisions).toEqual([
      { kind: "give-up", cause: "player", message: "decode" },
    ]);
  });

  it("leaves a network error of a declared stream to the normal error", () => {
    const { controller, decisions } = openWindow(hevcCopyViewer);

    controller.nativeError(2);
    controller.playerError("network");

    expect(decisions).toEqual([
      { kind: "give-up", cause: "player", message: "network" },
    ]);
  });

  it("re-arms when the stream window changes", () => {
    const { controller, decisions, move } = openWindow(hevcCopyViewer);

    controller.decodeFailure();
    move({ windowKey: "movie:1:remux:0:session:1200:hevc" });
    controller.decodeFailure();

    expect(decisions).toHaveLength(2);
  });
});

// Until the switched-to window renders, the failed stream keeps reporting.
// Acting on those reports reopened the stream in the mode that just failed.
describe("stream window after a mode switch", () => {
  it("cancels a session retry still waiting", () => {
    const { controller, decisions } = openWindow(hevcCopyViewer);

    controller.sessionLost(700);
    controller.sessionLost(700);
    controller.decodeFailure();
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions).toEqual([
      { kind: "reload", atSec: 700 },
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);
  });

  it("cancels a control seek still settling", () => {
    const { controller, decisions } = openWindow(hevcCopyViewer);

    controller.seekTo(4000, 610);
    controller.decodeFailure();

    // At once: the playhead follows the element again while the switch loads.
    expect(controller.rebasePending()).toBe(false);
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);
    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);
  });

  it("ignores the failed stream's lost sessions and seeks", () => {
    const { controller, decisions } = openWindow(hevcCopyViewer);

    controller.decodeFailure();
    controller.sessionLost(700);
    controller.elementSeekSettled(HLS_WINDOW, 610, 4000, nextHlsSeekInputOrder());
    controller.seekTo(4000, 610);
    vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);
  });

  // The old player lives from the commit until the passive effects run.
  it("still ignores the failed stream once the next window is committed but not entered", () => {
    const { controller, decisions, commit } = openWindow(hevcCopyViewer);

    controller.decodeFailure();
    commit({
      windowKey: "movie:1:1080p_6mbps:0:session:600",
      viewer: { ...hlsViewer, resolvedMode: "1080p_6mbps" },
    });
    controller.sessionLost(700);
    controller.elementSeekSettled(HLS_WINDOW, 610, 4000, nextHlsSeekInputOrder());

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);
  });

  // A decode failure can land after an unrelated window change commits and
  // before its player is torn down: the guard belongs to the committed window.
  it("guards the window that was committed when the stream failed", () => {
    const { controller, decisions, commit, move } = openWindow(hevcCopyViewer);
    const committed = "movie:1:remux:1:session:600:hevc";

    commit({ windowKey: committed });
    controller.decodeFailure();
    controller.enterWindow(committed);
    controller.sessionLost(700);
    controller.elementSeekSettled(committed, 610, 4000, nextHlsSeekInputOrder());

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);

    move({
      windowKey: "movie:1:1080p_6mbps:1:session:600",
      viewer: { ...hlsViewer, resolvedMode: "1080p_6mbps" },
    });
    controller.sessionLost(700);
    expect(decisions.at(-1)).toEqual({ kind: "reload", atSec: 700 });
  });

  it("listens again once the switched-to window opens", () => {
    const { controller, decisions, move } = openWindow(hevcCopyViewer);

    controller.decodeFailure();
    move({
      windowKey: "movie:1:1080p:0:session:600",
      viewer: { ...hlsViewer, resolvedMode: "1080p_6mbps" },
    });
    controller.sessionLost(700);

    expect(decisions.at(-1)).toEqual({ kind: "reload", atSec: 700 });
  });

  it("recovers with a full budget on coming back to the failed window", () => {
    const { controller, decisions, move } = openWindow(hevcCopyViewer);

    for (let attempt = 0; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt++) {
      controller.sessionLost(700);
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    }
    controller.decodeFailure();
    move({
      windowKey: "movie:1:1080p:0:session:600",
      viewer: { ...hlsViewer, resolvedMode: "1080p_6mbps" },
    });
    move({ windowKey: HLS_WINDOW, viewer: hevcCopyViewer });

    controller.sessionLost(700);

    expect(decisions.at(-1)).toEqual({ kind: "reload", atSec: 700 });
  });
});
