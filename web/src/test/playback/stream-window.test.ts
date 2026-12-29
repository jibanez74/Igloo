import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  HLS_CAPACITY_RETRY_MAX_ATTEMPTS,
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

beforeEach(() => {
  vi.useFakeTimers();
});

const HLS_WINDOW = "movie:1:720p:0:session:600";

const hlsViewer: ViewerStreamInputs = {
  isHls: true,
  resolvedMode: "720p_3mbps",
  techLoaded: true,
  directAvailable: true,
  hevcCopyFallbackMode: undefined,
  changingWindow: () => false,
  keepsWindow: () => true,
  pendingSeekSec: () => null,
  positionSec: () => 42,
};

const directViewer: ViewerStreamInputs = {
  ...hlsViewer,
  isHls: false,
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

  it("reloads at the seek under way rather than where the loss was reported", () => {
    const { controller, decisions } = openWindow({ ...hlsViewer, pendingSeekSec: () => 60 });

    controller.sessionLost(42);

    expect(decisions).toEqual([{ kind: "reload", atSec: 60 }]);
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
    controller.sessionLost(42);
    controller.sessionLost(42);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(reloads(decisions)).toHaveLength(2);
  });

  it("reloads where the viewer is once a waiting retry comes due", () => {
    let positionSec = 42;
    const { controller, decisions } = openWindow({ ...hlsViewer, positionSec: () => positionSec });

    controller.sessionLost(42);
    controller.sessionLost(42);
    positionSec = 60;
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions).toEqual([
      { kind: "reload", atSec: 42 },
      { kind: "reload", atSec: 60 },
    ]);
  });

  it("drops a waiting retry once a seek opens another window", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(42);
    controller.sessionLost(42);
    controller.seekOutsideSession(4_000);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions).toEqual([
      { kind: "reload", atSec: 42 },
      { kind: "rebase", atSec: 4_000, sessionLost: true },
    ]);
  });

  it("counts a rebase that replaces a lost session as its retry", () => {
    const { controller, decisions, move } = openWindow({ ...hlsViewer, keepsWindow: () => false });

    controller.sessionLost(42);
    controller.enterWindow(HLS_WINDOW);
    for (let attempt = 1; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt += 1) {
      const target = 4_000 * attempt;
      controller.sessionLost(42);
      controller.seekOutsideSession(target);
      move({ windowKey: `movie:1:720p:0:session:${target}` });
    }
    controller.sessionLost(4_000);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions.at(-1)).toMatchObject({ kind: "give-up", cause: "session-lost" });
  });

  it("tries again when the wait to give up outlasts the incident", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(42);
    controller.enterWindow(HLS_WINDOW);
    for (let attempt = 1; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt += 1) {
      controller.sessionLost(42);
      controller.seekOutsideSession(4_000);
      controller.enterWindow(HLS_WINDOW);
    }
    controller.sessionLost(42);
    vi.setSystemTime(Date.now() + HLS_SESSION_LOST_INCIDENT_WINDOW_MS);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions.at(-1)).toMatchObject({ kind: "reload" });
  });

  it("lets the last attempt's window play when the old one reports late", () => {
    const { controller, decisions, move } = openWindow();

    controller.sessionLost(42);
    controller.enterWindow(HLS_WINDOW);
    for (let attempt = 1; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt += 1) {
      controller.sessionLost(42);
      controller.seekOutsideSession(4_000);
      controller.enterWindow(HLS_WINDOW);
    }
    controller.sessionLost(42);
    move({ windowKey: "movie:1:720p:0:session:4000" });
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions.at(-1)).toMatchObject({ kind: "rebase" });
  });

  it.each([
    ["a player page", hlsViewer],
    ["a watch room", null],
  ])("gives up at once when the last reload fails in %s", (_name, viewer) => {
    const { controller, decisions } = openWindow(viewer);

    controller.sessionLost(42);
    for (let attempt = 1; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt += 1) {
      controller.enterWindow(HLS_WINDOW);
      controller.sessionLost(42);
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    }
    controller.enterWindow(HLS_WINDOW);
    controller.sessionLost(42);

    expect(decisions.at(-1)).toMatchObject({ kind: "give-up", cause: "session-lost" });
  });

  it("opens no more windows for a seek once the budget is spent", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(42);
    controller.enterWindow(HLS_WINDOW);
    for (let attempt = 1; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt += 1) {
      controller.sessionLost(42);
      controller.seekOutsideSession(4_000);
      controller.enterWindow(HLS_WINDOW);
    }
    controller.sessionLost(4_000);
    controller.seekOutsideSession(8_000);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions.at(-1)).toMatchObject({ kind: "give-up", cause: "session-lost" });
    expect(decisions.filter(({ kind }) => kind !== "give-up")).toHaveLength(
      HLS_SESSION_LOST_MAX_ATTEMPTS,
    );
  });

  it("spaces the next retry from a rebase that replaced a lost session", () => {
    const { controller, decisions, move } = openWindow();

    controller.sessionLost(42);
    controller.enterWindow(HLS_WINDOW);
    controller.sessionLost(42);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS - 500);
    controller.seekOutsideSession(4_000);
    move({ windowKey: "movie:1:720p:0:session:4000" });
    controller.sessionLost(4_000);

    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS - 1);
    expect(reloads(decisions)).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(reloads(decisions)).toHaveLength(2);
  });

  it("drops the old window's late loss report once another window is entered", () => {
    const { controller, decisions, move } = openWindow();

    controller.sessionLost(42);
    controller.sessionLost(42);
    controller.seekOutsideSession(4_000);
    controller.sessionLost(42);
    move({ windowKey: "movie:1:720p:0:session:4000" });
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(reloads(decisions)).toHaveLength(1);
  });

  it("schedules the next spaced retry after a spaced one has run", () => {
    const { controller, decisions } = openWindow();

    controller.sessionLost(10);
    controller.sessionLost(20);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    controller.sessionLost(30);
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(reloads(decisions).map(({ atSec }) => atSec)).toEqual([10, 42, 42]);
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

  it("opens the new incident exactly one incident window after the last attempt", () => {
    const exhausted = () => {
      const opened = openWindow();
      for (let attempt = 0; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt++) {
        if (attempt > 0) vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
        opened.controller.sessionLost(42);
      }
      return opened;
    };

    const early = exhausted();
    vi.advanceTimersByTime(HLS_SESSION_LOST_INCIDENT_WINDOW_MS - 1);
    early.controller.sessionLost(3_600);
    expect(early.decisions.at(-1)).toMatchObject({ kind: "give-up" });

    const onTime = exhausted();
    vi.advanceTimersByTime(HLS_SESSION_LOST_INCIDENT_WINDOW_MS);
    onTime.controller.sessionLost(3_600);
    expect(onTime.decisions.at(-1)).toEqual({ kind: "reload", atSec: 3_600 });
  });

  it("does not prolong the incident by an attempt that the room's next window gives back", () => {
    const { controller, decisions } = openWindow(null);
    controller.enterWindow("room:200", 200);
    for (let reload = 1; reload < HLS_SESSION_LOST_MAX_ATTEMPTS; reload++) {
      if (reload > 1) vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
      controller.sessionLost(42);
      controller.enterWindow(`room:200:${reload}`, 200);
    }
    vi.advanceTimersByTime(HLS_SESSION_LOST_INCIDENT_WINDOW_MS - 1);
    controller.sessionLost(42);
    controller.enterWindow("room:201", 201);
    vi.advanceTimersByTime(1);

    decisions.length = 0;
    for (let attempt = 0; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt++) {
      if (attempt > 0) vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
      controller.sessionLost(42);
      controller.enterWindow(`room:201:${attempt}`, 201);
    }
    expect(reloads(decisions)).toHaveLength(HLS_SESSION_LOST_MAX_ATTEMPTS);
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

  it("recovers a watch room's stream once until the next one is there", () => {
    const { controller, decisions } = openWindow(null);
    const lose = () => {
      controller.sessionLost(42);
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    };

    for (let report = 0; report <= HLS_SESSION_LOST_MAX_ATTEMPTS; report += 1) lose();
    expect(decisions).toEqual([{ kind: "reload", atSec: 42 }]);

    controller.enterWindow(HLS_WINDOW);
    lose();
    expect(reloads(decisions)).toHaveLength(2);
  });

  it("gives up again in a watch room when the same source is played again and fails", () => {
    const { controller, decisions } = openWindow(null);
    for (let attempt = 1; attempt <= HLS_SESSION_LOST_MAX_ATTEMPTS; attempt += 1) {
      controller.sessionLost(42);
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
      controller.enterWindow(HLS_WINDOW);
    }

    controller.sessionLost(42);
    controller.sessionLost(42);

    expect(decisions.slice(-2).map(({ kind }) => kind)).toEqual(["give-up", "give-up"]);
  });

  it("asks a watch room again when its next window does not come", () => {
    const { controller, decisions } = openWindow(null);
    controller.enterWindow("room:200", 200);

    controller.sessionLost(42);
    controller.roomMovedOn(200);
    controller.sessionLost(42);

    expect(reloads(decisions)).toHaveLength(2);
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

  // A re-render enters the window it is already in; that must not restart it.
  it("keeps a pending capacity retry when the same window is entered again", () => {
    const { controller, decisions, move } = openWindow();

    controller.capacityBusy(7);
    move({});

    expect(controller.getView().waitingForCapacity).toBe(true);
    vi.advanceTimersByTime(7_000);
    expect(decisions).toEqual([{ kind: "reload", atSec: null }]);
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

  it("keeps the notice when a retry opens another window, but not for the viewer's own", () => {
    const { controller, move } = openWindow();

    controller.capacityBusy(5);
    vi.advanceTimersByTime(5_000);
    move({ windowKey: "movie:1:720p:0:session:1200" });
    expect(controller.getView().waitingForCapacity).toBe(true);

    move({ windowKey: "movie:1:720p:0:session:2400" });
    expect(controller.getView().waitingForCapacity).toBe(false);
  });

  it("still asks for the stream again when a seek back overtakes the retry", () => {
    const { controller, decisions } = openWindow();

    controller.capacityBusy(5);
    vi.advanceTimersByTime(5_000);
    controller.seekOutsideSession(42);

    expect(decisions.at(-1)).toEqual({ kind: "rebase", atSec: 42, sessionLost: true });
  });

  it("drops the notice when the viewer leaves a retry for direct play", () => {
    const { controller, move } = openWindow();

    controller.capacityBusy(5);
    vi.advanceTimersByTime(5_000);
    move({ windowKey: "movie:1:direct:0", viewer: { ...hlsViewer, isHls: false } });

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

  it("ignores a busy server's answer to a lost source on its way out", () => {
    let leaving = false;
    const { controller, decisions } = openWindow({ ...hlsViewer, changingWindow: () => leaving });
    for (let attempt = 0; attempt < HLS_CAPACITY_RETRY_MAX_ATTEMPTS; attempt += 1) {
      controller.capacityBusy(1);
      vi.advanceTimersByTime(1000);
    }
    controller.manifestLoaded();
    decisions.length = 0;
    controller.sessionLost(42);
    leaving = true;

    controller.capacityBusy(1);
    vi.advanceTimersByTime(1000);

    expect(decisions).toEqual([{ kind: "reload", atSec: 42 }]);
    expect(controller.getView().waitingForCapacity).toBe(false);
  });

  it.each(["before", "after"])(
    "leaves the stream and the last retry to a waiting recovery when the limit is reported %s the loss",
    (order) => {
      const { controller, decisions } = openWindow({ ...hlsViewer, positionSec: () => 910 });
      for (let i = 1; i < HLS_CAPACITY_RETRY_MAX_ATTEMPTS; i++) {
        controller.capacityBusy(1);
        vi.advanceTimersByTime(1_000);
      }
      controller.sessionLost(900);
      controller.enterWindow(HLS_WINDOW);
      decisions.length = 0;

      if (order === "before") controller.capacityBusy(1);
      controller.sessionLost(906);
      if (order === "after") controller.capacityBusy(1);
      vi.advanceTimersByTime(60_000);
      expect(decisions).toEqual([{ kind: "reload", atSec: 910 }]);

      controller.enterWindow(HLS_WINDOW);
      controller.capacityBusy(1);
      vi.advanceTimersByTime(1_000);
      expect(decisions.at(-1)).toEqual({ kind: "reload", atSec: null });
    },
  );

  it("drops a waiting retry when a seek comes back to the window whose session was lost", () => {
    let leaving = false;
    const { controller, decisions } = openWindow({
      ...hlsViewer,
      changingWindow: () => leaving,
      keepsWindow: () => true,
    });
    controller.capacityBusy(5);
    leaving = true;
    controller.sessionLost(42);

    controller.seekOutsideSession(600);
    vi.advanceTimersByTime(5_000);

    expect(decisions).toEqual([{ kind: "rebase", atSec: 600, sessionLost: true }]);
  });

  it("drops a waiting retry when the session's recovery reloads", () => {
    const { controller, decisions } = openWindow();
    controller.capacityBusy(5);

    controller.sessionLost(42);
    vi.advanceTimersByTime(5000);

    expect(decisions).toEqual([{ kind: "reload", atSec: 42 }]);
  });
});

describe("stream window giving up", () => {
  it.each([
    ["a busy server", () => {}],
    [
      "a lost session",
      ({ sessionLost }: ReturnType<typeof createStreamWindowController>) => {
        sessionLost(42);
        sessionLost(42);
      },
    ],
  ])("leaves no retry for %s behind the error screen", (_name, lose) => {
    const { controller, decisions } = openWindow();
    controller.capacityBusy(5);
    lose(controller);
    decisions.length = 0;

    controller.playerError("Stream error");
    vi.advanceTimersByTime(60_000);

    expect(decisions).toEqual([{ kind: "give-up", cause: "player", message: "Stream error" }]);
    expect(controller.getView().waitingForCapacity).toBe(false);
  });
});

describe("stream window dispose", () => {
  it("drops its timers", () => {
    const { controller, decisions } = openWindow();

    controller.capacityBusy(1);
    controller.sessionLost(42);
    controller.sessionLost(42);
    controller.dispose();
    vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);

    expect(decisions).toEqual([{ kind: "reload", atSec: 42 }]);
  });
});

// The player settles a run of seeks (from the controls or the element) and
// reports one the session cannot serve; the window decides whether it rebases.
describe("stream window seeks outside the session", () => {
  it("rebases at the seek's target", () => {
    const { controller, decisions } = openWindow();

    controller.seekOutsideSession(4000);

    expect(decisions).toEqual([{ kind: "rebase", atSec: 4000, sessionLost: false }]);
  });

  // A source reports its loss once, and the newer seek can keep that source.
  it("carries a loss reported while an earlier seek was leaving", () => {
    let leaving = false;
    const { controller, decisions } = openWindow({
      ...hlsViewer,
      changingWindow: () => leaving,
    });

    controller.seekOutsideSession(4000);
    leaving = true;
    controller.sessionLost(42);
    controller.seekOutsideSession(900);
    controller.enterWindow("next");
    controller.seekOutsideSession(5000);

    expect(decisions).toEqual([
      { kind: "rebase", atSec: 4000, sessionLost: false },
      { kind: "rebase", atSec: 900, sessionLost: true },
      { kind: "rebase", atSec: 5000, sessionLost: false },
    ]);
  });

  // The next window is on its way, and the old source still reports.
  it("answers its loss once, and at once for a seek newer than the change", () => {
    let leaving = false;
    let pendingSeekSec: number | null = null;
    const { controller, decisions } = openWindow({
      ...hlsViewer,
      changingWindow: () => leaving,
      pendingSeekSec: () => pendingSeekSec,
      keepsWindow: () => false,
    });
    const reportRepeatedly = () => {
      for (let report = 0; report <= HLS_SESSION_LOST_MAX_ATTEMPTS; report++) {
        controller.sessionLost(42);
      }
    };

    controller.sessionLost(800.9);
    leaving = true;
    // The browser clamped the seek, within the second the URL names.
    pendingSeekSec = 800.8;
    reportRepeatedly();
    expect(decisions).toEqual([{ kind: "reload", atSec: 800.9 }]);

    pendingSeekSec = 750;
    reportRepeatedly();
    expect(decisions.slice(1)).toEqual([{ kind: "rebase", atSec: 750, sessionLost: false }]);
  });

  it("opens another window without spending the recoveries of the lost one", () => {
    const { controller, decisions } = openWindow({
      ...hlsViewer,
      changingWindow: () => true,
      keepsWindow: () => false,
    });
    controller.sessionLost(42);

    const targets = Array.from({ length: HLS_SESSION_LOST_MAX_ATTEMPTS + 2 }, (_, i) => 4000 + i);
    for (const target of targets) controller.seekOutsideSession(target);

    expect(decisions).toEqual(
      targets.map((atSec) => ({ kind: "rebase", atSec, sessionLost: false })),
    );
  });

  it("gives up at the seek when the lost window's recoveries are spent", () => {
    vi.useFakeTimers();
    let leaving = false;
    const { controller, decisions } = openWindow({
      ...hlsViewer,
      changingWindow: () => leaving,
    });
    const spendRecoveries = () => {
      leaving = false;
      for (let attempt = 0; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt++) {
        controller.sessionLost(42);
        controller.enterWindow(HLS_WINDOW);
        vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
      }
      leaving = true;
    };
    spendRecoveries();
    controller.sessionLost(42);
    controller.seekOutsideSession(900);
    expect(decisions.at(-1)).toMatchObject({ kind: "give-up", cause: "session-lost", atSec: 900 });

    // A loss long after them is a new incident.
    controller.enterWindow(HLS_WINDOW);
    vi.advanceTimersByTime(HLS_SESSION_LOST_INCIDENT_WINDOW_MS);
    controller.sessionLost(42);
    controller.seekOutsideSession(900);
    expect(decisions.at(-1)).toEqual({ kind: "rebase", atSec: 900, sessionLost: true });

    // So is one whose seek comes that late.
    controller.resetRecovery();
    spendRecoveries();
    controller.sessionLost(42);
    vi.advanceTimersByTime(HLS_SESSION_LOST_INCIDENT_WINDOW_MS);
    controller.seekOutsideSession(950);
    expect(decisions.at(-1)).toEqual({ kind: "rebase", atSec: 950, sessionLost: true });
  });

  it("counts a loss once, however many seeks its recovery is replaced by", () => {
    const { controller, decisions } = openWindow();
    controller.sessionLost(42);

    for (let seek = 0; seek <= HLS_SESSION_LOST_MAX_ATTEMPTS; seek++) {
      controller.seekOutsideSession(900 + seek);
    }

    expect(decisions.slice(1).map((decision) => decision.kind)).toEqual(
      Array(HLS_SESSION_LOST_MAX_ATTEMPTS + 1).fill("rebase"),
    );
    expect(decisions.at(-1)).toMatchObject({ sessionLost: true });
  });

  it("forgets a loss it gave up on when the viewer tries again", () => {
    vi.useFakeTimers();
    const { controller, decisions } = openWindow();
    for (let attempt = 0; attempt < HLS_SESSION_LOST_MAX_ATTEMPTS; attempt++) {
      controller.sessionLost(42);
      controller.enterWindow(HLS_WINDOW);
      vi.advanceTimersByTime(HLS_SESSION_LOST_MIN_INTERVAL_MS);
    }
    controller.sessionLost(42);
    expect(decisions.at(-1)).toMatchObject({ kind: "give-up" });

    // The same window can open again under the same URL.
    controller.resetRecovery();
    controller.seekOutsideSession(900);

    expect(decisions.at(-1)).toEqual({ kind: "rebase", atSec: 900, sessionLost: false });
  });

  it("leaves a watch room's stream where the room put it", () => {
    const { controller, decisions } = openWindow(null);

    controller.seekOutsideSession(4000);

    expect(decisions).toEqual([]);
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

  it.each(["before", "after"])(
    "drops a retry for a busy server reported %s the switch",
    (moment) => {
      const { controller, decisions } = openWindow(hevcCopyViewer);

      if (moment === "before") controller.capacityBusy(5);
      controller.decodeFailure();
      if (moment === "after") controller.capacityBusy(5);
      vi.advanceTimersByTime(60_000);

      expect(decisions).toEqual([
        { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
      ]);
    },
  );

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

  it("switches the mode of a source that fails while a seek leaves it", () => {
    const { controller, decisions } = openWindow({ ...hevcCopyViewer, changingWindow: () => true });

    controller.decodeFailure();

    expect(decisions).toEqual([
      { kind: "switch-mode", mode: "1080p_6mbps", cause: "hevc-copy" },
    ]);
  });

  it("keeps the mode when a lost source fails on its way out", () => {
    let leaving = false;
    const { controller, decisions } = openWindow({ ...hevcCopyViewer, changingWindow: () => leaving });
    controller.sessionLost(42);
    leaving = true;

    controller.nativeError(MEDIA_ERR_DECODE);
    controller.playerError("decode");

    expect(decisions).toEqual([
      { kind: "reload", atSec: 42 },
      { kind: "give-up", cause: "player", message: "decode" },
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

  it("ignores the failed stream's lost sessions and seeks", () => {
    const { controller, decisions } = openWindow(hevcCopyViewer);

    controller.decodeFailure();
    controller.sessionLost(700);
    controller.seekOutsideSession(4000);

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
    controller.seekOutsideSession(4000);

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
    controller.seekOutsideSession(4000);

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
