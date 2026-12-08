import {
  HLS_CAPACITY_RETRY_MAX_ATTEMPTS,
  HLS_SEEK_SETTLE_MS,
  HLS_SESSION_LOST_INCIDENT_WINDOW_MS,
  HLS_SESSION_LOST_MAX_ATTEMPTS,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
  MEDIA_ERR_DECODE,
  MEDIA_ERR_SRC_NOT_SUPPORTED,
} from "@/lib/constants";
import {
  nextHlsSeekInputOrder,
  shouldDirectPlayFallback,
  shouldRebaseHlsSession,
  type DirectPlayFallbackTrigger,
} from "@/lib/video-playback";
import type { PlaybackBeforeRecovery, StreamModeId } from "@/types/playback";

/** What the caller does next. Times are absolute seconds in the title. */
export type StreamWindowDecision =
  /**
   * This mode cannot play the file. `before` is the player's own report (in
   * element time) from before an hls.js recovery reset the element.
   */
  | {
      kind: "switch-mode";
      mode: StreamModeId;
      cause: "direct-play" | "hevc-copy";
      before?: PlaybackBeforeRecovery;
    }
  /** Request the stream again; at `atSec` when its session was lost there. */
  | { kind: "reload"; atSec: number | null }
  /** Open a window at `atSec`: the seek left what this session can serve. */
  | { kind: "rebase"; atSec: number; source: "controls" | "element" }
  | {
      kind: "give-up";
      cause: "player" | "session-lost" | "capacity";
      message: string;
    };

/** A viewer's own stream; a watch room's stream has none of this. */
export type ViewerStreamInputs = {
  isHls: boolean;
  /** Where the HLS session's timeline starts in the title. */
  sessionStartSec: number;
  resolvedMode: StreamModeId;
  techLoaded: boolean;
  directAvailable: boolean;
  /** Set only for a stream that declared an HEVC copy. */
  hevcCopyFallbackMode: StreamModeId | undefined;
  /** True while the element settles a viewer seek newer than `order`. */
  newerElementSeekPending: (order: number) => boolean;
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

export type StreamWindowController = ReturnType<
  typeof createStreamWindowController
>;

/**
 * Decides what happens to one stream when its player reports trouble or the
 * viewer seeks. Fallback, session recovery, capacity retry and rebase
 * pre-empt each other here.
 */
export function createStreamWindowController() {
  let inputs: StreamWindowInputs | null = null;
  let view: StreamWindowView = { waitingForCapacity: false, recoveryAttempt: 0 };
  const listeners = new Set<() => void>();

  // The window whose player is live. It trails `inputs.windowKey` from a
  // commit until the old player is torn down.
  let enteredKey: string | null = null;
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

  // The budget belongs to an incident, not a stream window: a recovery changes
  // the window key itself, so a per-window budget never ran out (hundreds of
  // manifest requests).
  let recoveryAttempts = 0;
  let lastRecoveryAt = 0;
  let recoveryTimer: number | null = null;

  // A control seek waits until quiet for HLS_SEEK_SETTLE_MS: a drag used to
  // rebase (and start a transcode) on every step. The latest input wins, not
  // the first timer, since this and the player's settle window overlap.
  let rebaseTimer: number | null = null;
  let rebaseTargetSec = 0;
  let rebaseOrder = 0;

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

  const switchedAway = () => switchedFromKey !== null;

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

  const cancelRebase = () => {
    if (rebaseTimer === null) return;
    window.clearTimeout(rebaseTimer);
    rebaseTimer = null;
  };

  const resetRecovery = () => {
    recoveryAttempts = 0;
    lastRecoveryAt = 0;
    cancelRecoveryRetry();
  };

  const sync = (next: StreamWindowInputs) => {
    inputs = next;
  };

  /** The player for `windowKey` is now the live one. */
  const enterWindow = (windowKey: string) => {
    if (enteredKey === windowKey) return;
    enteredKey = windowKey;

    if (switchedFromKey !== windowKey) switchedFromKey = null;
    directFallbackAttempted = false;
    hevcFallbackAttempted = false;
    capacityAttempts = 0;
    cancelCapacityRetry();
    cancelRebase();
    setView({ waitingForCapacity: false });
  };

  const switchMode = (
    mode: StreamModeId,
    cause: "direct-play" | "hevc-copy",
    before?: PlaybackBeforeRecovery,
  ) => {
    switchedFromKey = inputs?.windowKey ?? null;
    // A waiting session retry would navigate back to the failed mode.
    resetRecovery();
    cancelRebase();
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
    const mode = inputs?.viewer?.hevcCopyFallbackMode;
    if (!mode) return false;
    hevcFallbackAttempted = true;
    switchMode(mode, "hevc-copy", before);
    return true;
  };

  /** The element's error code; `playerError` follows with its message. */
  const nativeError = (
    code: number | null | undefined,
    before?: PlaybackBeforeRecovery,
  ) => {
    const decodeIncompatible =
      code === MEDIA_ERR_DECODE || code === MEDIA_ERR_SRC_NOT_SUPPORTED;
    if (
      tryDirectPlayFallback(code) ||
      (decodeIncompatible && decodeFailure(before))
    ) {
      errorConsumed = true;
    }
  };

  const playerError = (message: string) => {
    if (errorConsumed) {
      errorConsumed = false;
      return;
    }
    decide({ kind: "give-up", cause: "player", message });
  };

  /** Direct play reached no metadata in time: a failure with no MediaError. */
  const directPlayStalled = () => {
    tryDirectPlayFallback("stall");
  };

  const recover = (atSec: number) => {
    recoveryAttempts += 1;
    lastRecoveryAt = Date.now();
    setView({ recoveryAttempt: view.recoveryAttempt + 1 });
    decide({ kind: "reload", atSec });
  };

  const sessionLost = (atSec: number) => {
    if (switchedAway()) return;
    if (recoveryTimer !== null) return;

    const sinceLastAttemptMs = Date.now() - lastRecoveryAt;
    if (
      recoveryAttempts > 0 &&
      sinceLastAttemptMs >= HLS_SESSION_LOST_INCIDENT_WINDOW_MS
    ) {
      recoveryAttempts = 0;
    }

    if (recoveryAttempts >= HLS_SESSION_LOST_MAX_ATTEMPTS) {
      decide({
        kind: "give-up",
        cause: "session-lost",
        message:
          "Playback session could not be recovered. Try reloading the page or choosing another quality.",
      });
      return;
    }

    // Spaced, not dropped: a report that arrives too soon is the next failure,
    // and dropping it left the player stalled.
    const waitMs =
      recoveryAttempts > 0
        ? HLS_SESSION_LOST_MIN_INTERVAL_MS - sinceLastAttemptMs
        : 0;
    if (waitMs > 0) {
      recoveryTimer = window.setTimeout(() => {
        recoveryTimer = null;
        recover(atSec);
      }, waitMs);
      return;
    }

    recover(atSec);
  };

  const capacityBusy = (retryAfterSec: number) => {
    if (capacityTimer !== null) return;

    if (capacityAttempts >= HLS_CAPACITY_RETRY_MAX_ATTEMPTS) {
      setView({ waitingForCapacity: false });
      decide({
        kind: "give-up",
        cause: "capacity",
        message:
          "The server is running at its transcoding limit. Try again in a few minutes.",
      });
      return;
    }

    capacityAttempts += 1;
    setView({ waitingForCapacity: true });
    capacityTimer = window.setTimeout(() => {
      capacityTimer = null;
      decide({ kind: "reload", atSec: null });
    }, retryAfterSec * 1000);
  };

  // The budget survives: it is scoped to the stream window.
  const manifestLoaded = () => {
    setView({ waitingForCapacity: false });
  };

  const outsideSession = (targetSec: number, currentSec: number) => {
    const viewer = inputs?.viewer;
    return (
      !!viewer &&
      shouldRebaseHlsSession({
        isHlsPlayback: viewer.isHls,
        targetTimeSec: targetSec,
        actualHlsStartSec: viewer.sessionStartSec,
        currentVideoTimeSec: currentSec,
      })
    );
  };

  /**
   * A seek from the page's controls. True when the session cannot serve the
   * target: the element stays put and a rebase follows once the controls
   * settle. False drops a far target the same drag passed through.
   */
  const seekTo = (targetSec: number, currentSec: number): boolean => {
    cancelRebase();
    if (!outsideSession(targetSec, currentSec)) return false;

    rebaseTargetSec = targetSec;
    rebaseOrder = nextHlsSeekInputOrder();
    rebaseTimer = window.setTimeout(() => {
      rebaseTimer = null;
      // The element's own report decides.
      if (inputs?.viewer?.newerElementSeekPending(rebaseOrder)) return;
      if (switchedAway()) return;
      decide({ kind: "rebase", atSec: rebaseTargetSec, source: "controls" });
    }, HLS_SEEK_SETTLE_MS);
    return true;
  };

  /**
   * A settled run of seeks on the element itself (PiP, native scrubbers),
   * which would wait minutes for a segment far past the encoder. A newer
   * control seek wins. `windowKey` is the reporting render's: the player
   * reports through the handler it was last given, and one from a replaced
   * window measured its times against that window's start.
   */
  const elementSeekSettled = (
    windowKey: string,
    fromSec: number,
    toSec: number,
    order: number,
  ) => {
    if (windowKey !== inputs?.windowKey) return;
    if (switchedAway()) return;
    if (rebaseTimer !== null && rebaseOrder > order) return;
    if (!outsideSession(toSec, fromSec)) return;

    cancelRebase();
    decide({ kind: "rebase", atSec: toSec, source: "element" });
  };

  /** A rebase is settling: the old session's time must not move the playhead. */
  const rebasePending = () => rebaseTimer !== null;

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
    cancelRebase();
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
    manifestLoaded,
    seekTo,
    elementSeekSettled,
    rebasePending,
    resetRecovery,
    subscribe,
    getView,
    dispose,
  };
}
