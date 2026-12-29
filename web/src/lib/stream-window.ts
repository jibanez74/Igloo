import {
  HLS_CAPACITY_RETRY_MAX_ATTEMPTS,
  HLS_SESSION_LOST_INCIDENT_WINDOW_MS,
  HLS_SESSION_LOST_MAX_ATTEMPTS,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
  MEDIA_ERR_DECODE,
  MEDIA_ERR_SRC_NOT_SUPPORTED,
} from "@/lib/constants";
import { shouldDirectPlayFallback, type DirectPlayFallbackTrigger } from "@/lib/video-playback";
import type { PlaybackBeforeRecovery, StreamModeId } from "@/types/playback";

/** What the caller does next. Times are absolute seconds in the title. */
export type StreamWindowDecision =
  /**
   * This mode cannot play the file. `before` is the player's own report from
   * before an hls.js recovery reset the element.
   */
  | {
      kind: "switch-mode";
      mode: StreamModeId;
      cause: "direct-play" | "hevc-copy";
      before?: PlaybackBeforeRecovery;
    }
  /**
   * Request the stream again: at `atSec` when its session was lost there, else
   * where the viewer is.
   */
  | { kind: "reload"; atSec: number | null }
  /**
   * Open a window at `atSec`: the seek left what this session can serve. A lost
   * session, or a stream the server was too busy for, needs a new one even where
   * the window already starts.
   */
  | { kind: "rebase"; atSec: number; sessionLost: boolean }
  /** `atSec` is a seek that came with it, for the next try. */
  | {
      kind: "give-up";
      cause: "player" | "session-lost" | "capacity";
      message: string;
      atSec?: number;
    };

/** A viewer's own stream; a watch room's stream has none of this. */
export type ViewerStreamInputs = {
  isHls: boolean;
  resolvedMode: StreamModeId;
  techLoaded: boolean;
  directAvailable: boolean;
  /** Set only for a stream that declared an HEVC copy. */
  hevcCopyFallbackMode: StreamModeId | undefined;
  /** The next window was asked for, and the old one still reports. */
  changingWindow: () => boolean;
  /** Whether a seek to `atSec` stays with the source that plays now. */
  keepsWindow: (atSec: number) => boolean;
  /** The viewer's seek the player has yet to serve or, in a changing window, to report. */
  pendingSeekSec: () => number | null;
  /** Where the viewer is, or is seeking to. */
  positionSec: () => number;
};

/** The committed render's facts; `enterWindow` moves the window itself. */
export type StreamWindowInputs = {
  /** Mode, tracks, session and start: a change is a new stream window. */
  windowKey: string;
  onDecision: (decision: StreamWindowDecision) => void;
  viewer?: ViewerStreamInputs;
};

export type StreamWindowView = {
  /** Stays true across the retry request: the server parks it up to 15 s. */
  waitingForCapacity: boolean;
  /** Never reset, so it can key an announcement per attempt. */
  recoveryAttempt: number;
};

/**
 * Decides what happens to one stream when its player reports trouble or a
 * seek it cannot serve. Fallback, session recovery, capacity retry and rebase
 * pre-empt each other here.
 */
export function createStreamWindowController() {
  let inputs: StreamWindowInputs | null = null;
  let view: StreamWindowView = { waitingForCapacity: false, recoveryAttempt: 0 };
  const listeners = new Set<() => void>();

  // The window whose player is live. It trails `inputs.windowKey` from a
  // commit until the old player is torn down.
  let enteredKey: string | null = null;
  // Of a watch room, whose key stays the same from one window to the next.
  let enteredRoomWindow: number | undefined;
  // Until the switched-to window is entered, the failed stream's late reports
  // would rebase or recover it in the failed mode.
  let switchedFromKey: string | null = null;
  // The player's error follows its native error synchronously; one a fallback
  // took must not raise the error screen.
  let errorConsumed = false;
  let directFallbackAttempted = false;
  let hevcFallbackAttempted = false;

  let capacityAttempts = 0;
  let capacityTimer: number | null = null;
  // From a retry until its source is entered, which can be in another window.
  let capacityRetrying = false;

  // The budget belongs to an incident, not a stream window: a recovery changes
  // the window key itself, so a per-window budget never ran out (hundreds of
  // manifest requests).
  let recoveryAttempts = 0;
  let lastRecoveryAt = 0;
  let lastRecoveryWasRebase = false;
  // Counted, though the room can have moved on and nothing be reloaded.
  let unsettledRecoveries = 0;
  let settledRecoveryAt = 0;
  let recoveryTimer: number | null = null;
  // Until the next source is entered: one reports its loss once, and a newer
  // seek can come back to it.
  let sourceLost = false;
  let lossCounted = false;
  // The whole second, as the URL has it, where the next source for a lost one
  // opens. The player still reports the seek this was taken from.
  let recoveringAtSec: number | null = null;

  const setView = (next: Partial<StreamWindowView>) => {
    const merged = { ...view, ...next };
    if (
      merged.waitingForCapacity === view.waitingForCapacity &&
      merged.recoveryAttempt === view.recoveryAttempt
    ) {
      return;
    }
    view = merged;
    for (const listener of listeners) listener();
  };

  const decide = (decision: StreamWindowDecision) => {
    inputs?.onDecision(decision);
  };

  /** Try again asks anew; a retry still waiting would reload behind the error. */
  const giveUp = (decision: Omit<Extract<StreamWindowDecision, { kind: "give-up" }>, "kind">) => {
    cancelCapacityRetry();
    cancelRecoveryRetry();
    setView({ waitingForCapacity: false });
    decide({ kind: "give-up", ...decision });
  };

  const switchedAway = () => switchedFromKey !== null;

  // The next source answers what this one still reports, but for a newer seek.
  const replacingLostSource = () => sourceLost && !!inputs?.viewer?.changingWindow();

  const cancelCapacityRetry = () => {
    if (capacityTimer === null) return;
    window.clearTimeout(capacityTimer);
    capacityTimer = null;
  };

  const cancelRecoveryRetry = () => {
    if (recoveryTimer === null) return;
    window.clearTimeout(recoveryTimer);
    recoveryTimer = null;
  };

  const countRecovery = (rebase: boolean) => {
    lossCounted = true;
    recoveryAttempts += 1;
    lastRecoveryAt = Date.now();
    lastRecoveryWasRebase = rebase;
    // The recovery asks for the stream again itself.
    cancelCapacityRetry();
  };

  const renewBudget = () => {
    if (Date.now() - lastRecoveryAt < HLS_SESSION_LOST_INCIDENT_WINDOW_MS) return;
    recoveryAttempts = 0;
    unsettledRecoveries = 0;
  };

  const budgetSpent = () => recoveryAttempts >= HLS_SESSION_LOST_MAX_ATTEMPTS;

  /**
   * The session was over because the room had moved on: nothing was reloaded.
   * Entering its next window says so too, and can come first.
   */
  const uncountRecoveries = () => {
    if (unsettledRecoveries === 0) return;
    recoveryAttempts -= unsettledRecoveries;
    lastRecoveryAt = settledRecoveryAt;
    unsettledRecoveries = 0;
  };

  const roomMovedOn = (roomWindow: number) => {
    if (enteredRoomWindow !== roomWindow) return;
    uncountRecoveries();
    // Nothing answers this loss, so the next report asks again.
    sourceLost = false;
  };

  const forgetLoss = () => {
    cancelRecoveryRetry();
    sourceLost = false;
    lossCounted = false;
    recoveringAtSec = null;
  };

  const resetRecovery = () => {
    recoveryAttempts = 0;
    unsettledRecoveries = 0;
    lastRecoveryAt = 0;
    forgetLoss();
  };

  const sync = (next: StreamWindowInputs) => {
    inputs = next;
  };

  /** The player for `windowKey` is now the live one, on a source of its own. */
  const enterWindow = (windowKey: string, roomWindow?: number) => {
    // The old source's keepalive can report the loss after a rebase.
    forgetLoss();
    const sameWait = capacityRetrying;
    capacityRetrying = false;
    if (enteredRoomWindow !== roomWindow) uncountRecoveries();
    unsettledRecoveries = 0;
    enteredRoomWindow = roomWindow;
    if (enteredKey === windowKey) return;
    enteredKey = windowKey;

    if (switchedFromKey !== windowKey) switchedFromKey = null;
    directFallbackAttempted = false;
    hevcFallbackAttempted = false;
    capacityAttempts = 0;
    cancelCapacityRetry();
    if (!sameWait || !inputs?.viewer?.isHls) setView({ waitingForCapacity: false });
  };

  const switchMode = (
    mode: StreamModeId,
    cause: "direct-play" | "hevc-copy",
    before?: PlaybackBeforeRecovery,
  ) => {
    switchedFromKey = inputs?.windowKey ?? null;
    // A waiting retry would navigate back to the failed mode.
    resetRecovery();
    cancelCapacityRetry();
    decide({ kind: "switch-mode", mode, cause, before });
  };

  const tryDirectPlayFallback = (
    trigger: DirectPlayFallbackTrigger | null | undefined,
  ): boolean => {
    const viewer = inputs?.viewer;
    if (!viewer) return false;
    const shouldFallback = shouldDirectPlayFallback({
      trigger,
      isHlsPlayback: viewer.isHls,
      resolvedMode: viewer.resolvedMode,
      techLoaded: viewer.techLoaded,
      directAvailable: viewer.directAvailable,
      alreadyAttempted: directFallbackAttempted,
    });
    if (!shouldFallback) return false;

    directFallbackAttempted = true;
    switchMode("remux", "direct-play");
    return true;
  };

  /**
   * An hls.js decode failure after its media recovery. True when taken: the
   * probe can say yes for a decoder that then refuses the stream. Later
   * failures in the same window (hls.js and the element both report) are
   * swallowed while the switch is under way.
   */
  const decodeFailure = (before?: PlaybackBeforeRecovery): boolean => {
    // First: the switched-to render, which declares no copy, can commit while
    // the failed player still reports.
    if (hevcFallbackAttempted) return true;
    if (replacingLostSource()) return false;
    const mode = inputs?.viewer?.hevcCopyFallbackMode;
    if (!mode) return false;
    hevcFallbackAttempted = true;
    switchMode(mode, "hevc-copy", before);
    return true;
  };

  /** The element's error code; `playerError` follows with its message. */
  const nativeError = (code: number | null | undefined, before?: PlaybackBeforeRecovery) => {
    const decodeIncompatible = code === MEDIA_ERR_DECODE || code === MEDIA_ERR_SRC_NOT_SUPPORTED;
    if (tryDirectPlayFallback(code) || (decodeIncompatible && decodeFailure(before))) {
      errorConsumed = true;
    }
  };

  const playerError = (message: string) => {
    if (errorConsumed) {
      errorConsumed = false;
      return;
    }
    giveUp({ cause: "player", message });
  };

  /** Direct play reached no metadata in time: a failure with no MediaError. */
  const directPlayStalled = () => {
    tryDirectPlayFallback("stall");
  };

  const giveUpRecovery = (atSec?: number) => {
    // The same source can be played again in a room, and fail again.
    if (!inputs?.viewer) sourceLost = false;
    giveUp({
      cause: "session-lost",
      atSec,
      message:
        "Playback session could not be recovered. Try reloading the page or choosing another quality.",
    });
  };

  const recover = (atSec: number) => {
    // Here, since a device that slept can fire a waiting retry's timer late.
    renewBudget();
    if (budgetSpent()) {
      giveUpRecovery();
      return;
    }
    if (!inputs?.viewer) {
      if (unsettledRecoveries === 0) settledRecoveryAt = lastRecoveryAt;
      unsettledRecoveries += 1;
    }
    countRecovery(false);
    recoveringAtSec = Math.floor(atSec);
    setView({ recoveryAttempt: view.recoveryAttempt + 1 });
    decide({ kind: "reload", atSec });
  };

  const sessionLost = (atSec: number) => {
    if (switchedAway()) return;
    // A room is asked for its window first, and can take longer than the interval.
    if (sourceLost && !inputs?.viewer) return;
    sourceLost = true;
    const sinceLastAttemptMs = Date.now() - lastRecoveryAt;
    const viewer = inputs?.viewer;
    if (viewer?.changingWindow()) {
      // The next source answers the loss, but not a seek newer than itself.
      const seekSec = viewer.pendingSeekSec();
      if (seekSec !== null) seekOutsideSession(seekSec);
      return;
    }
    if (recoveryTimer !== null) return;

    // Spaced, not dropped: a report that arrives too soon is the next failure,
    // and dropping it left the player stalled. Giving up waits only behind a
    // rebase: the report can be the old source's, which entering the next drops.
    const waitMs = recoveryAttempts > 0 ? HLS_SESSION_LOST_MIN_INTERVAL_MS - sinceLastAttemptMs : 0;
    if (waitMs > 0 && (!budgetSpent() || lastRecoveryWasRebase)) {
      cancelCapacityRetry();
      recoveryTimer = window.setTimeout(() => {
        recoveryTimer = null;
        // The viewer can have moved on during the wait.
        recover(inputs?.viewer?.positionSec() ?? atSec);
      }, waitMs);
      return;
    }

    // Before the source has loaded, only the seek says where the viewer went.
    recover(viewer?.pendingSeekSec() ?? atSec);
  };

  const capacityBusy = (retryAfterSec: number) => {
    // A waiting recovery asks for the stream itself, where the viewer is.
    if (capacityTimer !== null || recoveryTimer !== null || replacingLostSource()) return;
    if (switchedAway()) return;

    if (capacityAttempts >= HLS_CAPACITY_RETRY_MAX_ATTEMPTS) {
      giveUp({
        cause: "capacity",
        message: "The server is running at its transcoding limit. Try again in a few minutes.",
      });
      return;
    }

    setView({ waitingForCapacity: true });
    capacityTimer = window.setTimeout(() => {
      capacityTimer = null;
      capacityAttempts += 1;
      capacityRetrying = true;
      decide({ kind: "reload", atSec: null });
    }, retryAfterSec * 1000);
  };

  // The budget survives: it is scoped to the stream window.
  const manifestLoaded = () => {
    setView({ waitingForCapacity: false });
  };

  /** A settled seek the player's HLS session cannot serve. */
  const seekOutsideSession = (atSec: number) => {
    if (!inputs?.viewer || switchedAway()) return;
    const startSec = Math.floor(atSec);
    if (startSec === recoveringAtSec) return;
    recoveringAtSec = sourceLost ? startSec : null;
    const sessionLost =
      recoveryTimer !== null || (sourceLost && inputs.viewer.keepsWindow(atSec));
    cancelRecoveryRetry();
    if (sessionLost && !lossCounted) {
      renewBudget();
      if (budgetSpent()) {
        giveUpRecovery(atSec);
        return;
      }
      countRecovery(true);
    }
    const refused = capacityRetrying && inputs.viewer.keepsWindow(atSec);
    decide({ kind: "rebase", atSec, sessionLost: sessionLost || refused });
  };

  const subscribe = (listener: () => void) => {
    listeners.add(listener);
    return () => {
      listeners.delete(listener);
    };
  };

  const getView = () => view;

  const dispose = () => {
    cancelCapacityRetry();
    cancelRecoveryRetry();
  };
  return {
    sync,
    enterWindow,
    nativeError,
    playerError,
    decodeFailure,
    directPlayStalled,
    sessionLost,
    capacityBusy,
    cancelCapacityRetry,
    manifestLoaded,
    seekOutsideSession,
    roomMovedOn,
    resetRecovery,
    subscribe,
    getView,
    dispose,
  };
}
