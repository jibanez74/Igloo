import {
  useEffect,
  useEffectEvent,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import type { Ref, RefObject } from "react";
import type Hls from "hls.js";
import type { ErrorData } from "hls.js";
import type { Events } from "hls.js";
import { Spinner } from "@/components/ui/spinner";
import {
  HLS_ACTUAL_START_HEADER,
  HLS_CAPACITY_RETRY_FALLBACK_SEC,
  HLS_EFFECTIVE_PROFILE_HEADER,
  HLS_JS_BACK_BUFFER_LENGTH_SEC,
  HLS_JS_FRAG_LOAD_TIMEOUT_MS,
  HLS_JS_LOAD_TIMEOUT_MS,
  HLS_NETWORK_RECOVERY_DELAYS_MS,
  HLS_SEEK_SETTLE_MS,
  HLS_SEGMENT_NOT_READY_MAX_RETRIES,
  HLS_SEGMENT_STATUS_HEADER,
  HLS_SEGMENT_STATUS_PAST_END,
  MEDIA_STATUS_OVERLAY_CLASS,
  MOVIE_BUFFERING_SPINNER_DELAY_MS,
  PLAYBACK_FAILED_MESSAGE,
  PLAYER_FRAME_CLASS,
  PLAYER_FRAME_SHELL_CLASS,
} from "@/lib/constants";
import { loadHlsLight } from "@/lib/hls-loader";
import { browserCapabilities } from "@/lib/browser-capabilities";
import {
  hlsManifestUrl,
  opensAtSameStart,
  releaseResponseBody,
  shouldRebaseHlsSession,
  VIDEO_FILE_CHANGED_MESSAGE,
} from "@/lib/video-playback";
import { clearTimeoutRef } from "@/lib/utils";
import type { PlaybackBeforeRecovery } from "@/types/playback";

export type SubtitleTrackInfo = { url: string; label: string; srclang: string };

export type VideoPlayerHandle = {
  /**
   * Moves to `sec`. A target the HLS session cannot serve, or any in a window
   * being left, is held instead: the element stays put, `onSeekOutsideSession`
   * follows and this returns false.
   */
  seek: (sec: number) => boolean;
  /**
   * Where the viewer's seek still under way ends, or in a window being left the
   * latest one the page has not been told of. Null without one.
   */
  seekTargetSec: () => number | null;
  /** A target from `seek` waits for its window. */
  holdsSeek: () => boolean;
  /**
   * The page answers the seeks so far by opening another window. One made from
   * then on replaces the change.
   */
  leaveWindow: () => void;
  /** The page answers the seeks so far in this window, also when it was leaving. */
  stayInWindow: () => void;
  /** Where the loaded source's own clock starts in the title. */
  originSec: () => number;
};

/**
 * Every time in and out is seconds in the title. An HLS element's own clock
 * starts at its session's start, which only the player knows exactly.
 */
type VideoPlayerProps = {
  ref?: Ref<VideoPlayerHandle>;
  videoRef: RefObject<HTMLVideoElement | null>;
  src: string;
  isHlsSource: boolean;
  /**
   * Tearing a source down rejects a pending play with AbortError and leaves
   * the element paused without a `pause` event, so the press would be lost.
   * The player sets this at teardown; the consumer clears it on Pause.
   */
  carriedPlayRef?: RefObject<boolean>;
  title: string;
  posterUrl?: string | null;
  isFullscreen?: boolean;
  onError: (message: string) => void;
  onPlay?: () => void;
  /** `byViewer` is false for a pause in the background, which the browser makes. */
  onPause?: (byViewer: boolean) => void;
  onEnded?: () => void;
  /**
   * `moved`: the source has left the start of its own clock. There it reads
   * the same after a load, a reset or a media recovery as after playing to it.
   */
  onTimeUpdate?: (sec: number, moved: boolean) => void;
  /** Where the loaded stream ends. */
  onDurationChange?: (sec: number) => void;
  onNativeError?: (
    code: number | null | undefined,
    beforeRecovery?: PlaybackBeforeRecovery,
  ) => void;
  /**
   * An hls.js decode failure after its media recovery (the element's own
   * decode errors go to `onNativeError`). True when handled. `beforeRecovery`: the recovery
   * reloads the element, which pauses it and resets its time.
   */
  onDecodeFailure?: (beforeRecovery?: PlaybackBeforeRecovery) => boolean;
  subtitleTrack?: SubtitleTrackInfo | null;
  startSec?: number;
  /** Where the HLS session was asked to start; its manifest says where it did. */
  sessionStartSec?: number;
  onStartApplied?: (sec: number) => void;
  onSessionLost?: (sec: number) => void;
  onCapacityBusy?: (retryAfterSec: number) => void;
  onManifestLoaded?: () => void;
  /** hls.js only: where the playlist ends, `Infinity` while it is still being written. */
  onStreamLength?: (sec: number) => void;
  /** Differs from the request when the remux safety gate forced a transcode. */
  onEffectiveProfile?: (profileId: string) => void;
  onActualStart?: (startSec: number) => void;
  /**
   * A settled run of seeks, from `seek` or the element itself (PiP, native
   * scrubbers), that ended where the HLS session cannot serve. A run reports
   * once after `HLS_SEEK_SETTLE_MS`; the latest seek in it is the target. After
   * `leaveWindow` any target counts: the next window opens somewhere else.
   */
  onSeekOutsideSession?: (sec: number) => void;
  /**
   * The viewer moves the element: not its source's start, a move of hls.js's or
   * a Play after the end.
   */
  onElementSeek?: () => void;
};

// hls.js loads in its own chunk, so its ErrorTypes enum is named here by
// value rather than imported.
/* eslint-disable @typescript-eslint/no-unsafe-enum-assignment */
const HLS_NETWORK_ERROR = "networkError" as ErrorData["type"];
const HLS_MEDIA_ERROR = "mediaError" as ErrorData["type"];
/* eslint-enable @typescript-eslint/no-unsafe-enum-assignment */

/**
 * The server already waited and sent its own Retry-After; left to hls.js,
 * each attempt hid four more (a capacity refusal stayed silent ~90 s).
 */
const HLS_PLAYLIST_SERVER_DECIDED_STATUSES: ReadonlySet<number> = new Set([503]);
/**
 * A segment 500 means FFmpeg died: only a rebase helps. A manifest or level
 * 500 keeps hls.js's retries, since the server replaces a failed session.
 */
const HLS_FRAGMENT_SERVER_DECIDED_STATUSES: ReadonlySet<number> = new Set([500, 503]);

/** The segment long-poll sends nothing until answered, so TTFB = whole load. */
function loadPolicyForTimeout(timeoutMs: number, serverDecidedStatuses: ReadonlySet<number>) {
  return {
    default: {
      maxTimeToFirstByteMs: timeoutMs,
      maxLoadTimeMs: timeoutMs,
      timeoutRetry: { maxNumRetry: 2, retryDelayMs: 0, maxRetryDelayMs: 0 },
      errorRetry: {
        maxNumRetry: 4,
        retryDelayMs: 1000,
        maxRetryDelayMs: 8000,
        shouldRetry: (
          _retryConfig: unknown,
          _retryCount: number,
          _isTimeout: boolean,
          loaderResponse: { code?: number } | undefined,
          retry: boolean,
        ) => retry && !serverDecidedStatuses.has(loaderResponse?.code ?? 0),
      },
    },
  };
}

type ManifestHeaders = { get: (name: string) => string | null };

type ManifestMetadata = { effectiveProfile: string | null; actualStartSec: number | null };

function readManifestHeader(headers: ManifestHeaders | null, name: string): string | null {
  if (!headers) return null;

  try {
    return headers.get(name);
  } catch {
    return null;
  }
}

function manifestHeadersFromNetworkDetails(networkDetails: unknown): ManifestHeaders | null {
  try {
    const xhr = networkDetails as XMLHttpRequest | null | undefined;
    if (typeof xhr?.getResponseHeader !== "function") return null;
    return { get: (name) => xhr.getResponseHeader(name) };
  } catch {
    return null;
  }
}

function parseManifestMetadata(
  headers: ManifestHeaders | null,
  requestedStartSec: number,
): ManifestMetadata {
  const effectiveProfile =
    readManifestHeader(headers, HLS_EFFECTIVE_PROFILE_HEADER)?.trim() || null;
  const rawActualStart = readManifestHeader(headers, HLS_ACTUAL_START_HEADER)?.trim();

  if (!rawActualStart || !Number.isFinite(requestedStartSec) || requestedStartSec < 0) {
    return { effectiveProfile, actualStartSec: null };
  }

  const parsedActualStart = Number(rawActualStart);
  const validActualStart =
    Number.isFinite(parsedActualStart) && parsedActualStart >= 0 &&
    parsedActualStart <= requestedStartSec;
  return {
    effectiveProfile,
    actualStartSec: validActualStart ? Math.max(0, parsedActualStart) : null,
  };
}

function retryAfterSecFromHeaders(headers: ManifestHeaders | null): number {
  const header = readManifestHeader(headers, "Retry-After");
  const parsed = header ? Number.parseInt(header, 10) : NaN;
  if (Number.isFinite(parsed) && parsed > 0) {
    return parsed;
  }
  return HLS_CAPACITY_RETRY_FALLBACK_SEC;
}

/**
 * Only the server's marker counts: a transcode playlist can list a segment
 * or two past FFmpeg's output, and an unmarked 404 is a lost session.
 */
function isPastEndSegment(headers: ManifestHeaders | null): boolean {
  return (
    readManifestHeader(headers, HLS_SEGMENT_STATUS_HEADER)?.trim() === HLS_SEGMENT_STATUS_PAST_END
  );
}

/**
 * A pause pressed on the browser's own controls. One queued before a newer Play
 * is out of date, and in the background the browser pauses by itself, except in
 * picture-in-picture.
 */
function pausedByViewer(video: HTMLVideoElement): boolean {
  const watched =
    document.visibilityState === "visible" || document.pictureInPictureElement === video;
  return video.paused && watched;
}

type SeekRun = {
  targetSec: number;
  /** A target from `seek` the session cannot serve: the element stayed put. */
  held: boolean;
  /** Made since `leaveWindow`: reported wherever it ends. */
  whileLeaving?: boolean;
};

export default function VideoPlayer({
  ref,
  videoRef,
  src,
  isHlsSource,
  carriedPlayRef,
  title,
  posterUrl,
  isFullscreen = false,
  onError,
  onPlay,
  onPause,
  onEnded,
  onTimeUpdate,
  onDurationChange,
  onNativeError,
  onDecodeFailure,
  subtitleTrack = null,
  startSec = 0,
  sessionStartSec = 0,
  onStartApplied,
  onSessionLost,
  onCapacityBusy,
  onManifestLoaded,
  onStreamLength,
  onEffectiveProfile,
  onActualStart,
  onSeekOutsideSession,
  onElementSeek,
}: VideoPlayerProps) {
  const hlsRef = useRef<Hls | null>(null);
  // Nothing buffered since the spent recovery started, so the playhead is still
  // here. A ref so the element's own error can carry it too.
  const mediaRecoverySnapshotRef = useRef<PlaybackBeforeRecovery | undefined>(undefined);
  // Where the loaded source's clock starts in the title: the requested
  // session start until the manifest names the measured one. Kept per source,
  // so the old source's reports during a swap use its own start.
  const sourceOriginRef = useRef(0);
  const titleTime = (elementSec: number) => sourceOriginRef.current + elementSec;
  // Element time. Never set while a seek is pending: during a drag
  // currentTime is the last pending target, and measuring from it let chained
  // seeks walk far past the encoder without tripping the rebase rule.
  const settledTimeRef = useRef<number | null>(null);
  // Reporting every step would rebase once per 120 s of travel, each one a
  // transcode. One run takes the page's seeks and the element's alike, so the
  // viewer's latest seek wins whichever source it came from.
  const seekRunRef = useRef<SeekRun | null>(null);
  const seekRunTimerRef = useRef<number | null>(null);
  // A seek made before the source has opened is where it opens.
  const elementStartSec = useEffectEvent(() => {
    const run = seekRunRef.current;
    const openAtSec = run && !run.held ? run.targetSec : startSec;
    return Math.max(0, openAtSec - sourceOriginRef.current);
  });
  // The element time of a pending seek that is not a newer choice of the
  // viewer's: one older than the run or already reported, or one the player or
  // hls.js made.
  const disownedSeekSecRef = useRef<number | undefined>(undefined);
  const endReachedRef = useRef(false);
  const leavingRef = useRef(false);
  // The timer reads current values.
  const seekReportRef = useRef({ onSeekOutsideSession, startSec });
  useEffect(() => {
    seekReportRef.current = { onSeekOutsideSession, startSec };
  }, [onSeekOutsideSession, startSec]);
  // Loading must be re-armed on the next seek, or a jump back past the back
  // buffer never fetches again.
  const hlsLoadStoppedAtEndRef = useRef(false);

  const resumeHlsLoadAfterEnd = (video: HTMLVideoElement) => {
    const hls = hlsRef.current;
    if (!hls || !hlsLoadStoppedAtEndRef.current) return;
    hlsLoadStoppedAtEndRef.current = false;
    hls.startLoad(video.currentTime);
  };

  const [showBuffering, setShowBuffering] = useState(false);
  const bufferingDelayTimerRef = useRef<number | null>(null);

  const clearBufferingIndicator = () => {
    clearTimeoutRef(bufferingDelayTimerRef);
    setShowBuffering(false);
  };

  const scheduleBufferingIndicator = () => {
    if (bufferingDelayTimerRef.current !== null || showBuffering) return;
    bufferingDelayTimerRef.current = window.setTimeout(() => {
      bufferingDelayTimerRef.current = null;
      setShowBuffering(true);
    }, MOVIE_BUFFERING_SPINNER_DELAY_MS);
  };

  // Before the source settles, the start it was built for is where the
  // viewer is.
  const restingSec = () => {
    const settled = settledTimeRef.current;
    return settled === null ? seekReportRef.current.startSec : titleTime(settled);
  };

  const reportsSeeks = onSeekOutsideSession !== undefined;

  // The browser stops a seek at the end of a playlist still being written, and a
  // new session reaches the place sooner, unless it would open where this one did.
  const pastPublishedEnd = (targetSec: number) => {
    const details = hlsRef.current?.latestLevelDetails;
    return (
      !!details?.live &&
      targetSec > titleTime(details.edge) &&
      !opensAtSameStart(true, targetSec, sessionStartSec)
    );
  };

  const outsideSession = (targetSec: number, fromSec: number) =>
    shouldRebaseHlsSession({
      isHlsPlayback: isHlsSource,
      targetTimeSec: targetSec,
      actualHlsStartSec: sourceOriginRef.current,
      currentVideoTimeSec: fromSec,
    });

  // Where the viewer's own seek takes the element, from the write on: its event
  // comes a task later, and makes it the run.
  const elementSeekSec = () => {
    const video = videoRef.current;
    return video?.seeking && !isDisownedSeek(video) ? titleTime(video.currentTime) : null;
  };

  const reportSeekRun = () => {
    clearTimeoutRef(seekRunTimerRef);
    const run = seekRunRef.current;
    if (!run) return;
    // The element's `seeking` for a newer write has yet to come.
    const elementSec = elementSeekSec();
    if (elementSec !== null && (run.held || elementSec !== run.targetSec)) {
      startSeekRun({ targetSec: elementSec, held: false });
      return;
    }
    // A held target was judged when it was chosen. A run inside the session is
    // kept until the element gets there: a media recovery can empty it first.
    const reported =
      run.held || run.whileLeaving || outsideSession(run.targetSec, restingSec());
    if (!reported) return;
    seekReportRef.current.onSeekOutsideSession?.(run.targetSec);
    // After the report, which can end in giving up at this target.
    seekRunRef.current = null;
  };

  const dropSeekRun = () => {
    clearTimeoutRef(seekRunTimerRef);
    seekRunRef.current = null;
  };

  /** The element is where its seek took it. `timeupdate` says so before `seeked`. */
  const landSeek = (video: HTMLVideoElement) => {
    disownedSeekSecRef.current = undefined;
    if (!video.ended) endReachedRef.current = false;
    const run = seekRunRef.current;
    if (!run?.held && !run?.whileLeaving) dropSeekRun();
  };

  const startSeekRun = (run: SeekRun) => {
    seekRunRef.current = { ...run, whileLeaving: leavingRef.current };
    disownedSeekSecRef.current = undefined;
    clearTimeoutRef(seekRunTimerRef);
    seekRunTimerRef.current = window.setTimeout(reportSeekRun, HLS_SEEK_SETTLE_MS);
  };

  // `seeking` arrives a task after the write behind it, and says neither when
  // that was nor who made it. The element reads the same time at both, so a
  // seek that is not a newer one of the viewer's is known by its position.
  const disownPendingSeek = () => {
    const video = videoRef.current;
    if (!video) return;
    // Before metadata a write waits, with `seeking` still false.
    const pending = video.seeking || video.readyState < HTMLMediaElement.HAVE_METADATA;
    if (pending) disownedSeekSecRef.current = video.currentTime;
  };

  const isDisownedSeek = ({ currentTime, paused, seekable }: HTMLVideoElement) => {
    // Play starts an ended element over at 0. The end had paused it, so a seek
    // of the viewer's to there finds it paused.
    if (endReachedRef.current && currentTime === 0 && !paused) return true;
    const disownedSec = disownedSeekSecRef.current;
    if (disownedSec === undefined) return false;
    if (currentTime === disownedSec) return true;
    // A browser stops a seek past the end of a stream still growing at that end,
    // WebKit only just before the event. The first fragment moves the end a little.
    const seekableEnd = seekable.length > 0 ? seekable.end(seekable.length - 1) : Infinity;
    return disownedSec > seekableEnd && Math.abs(seekableEnd - currentTime) < 0.1;
  };

  const elementSeeking = (video: HTMLVideoElement) => {
    const run = seekRunRef.current;
    // The target a source change kept, whose event has only now come.
    if (run?.held && run.targetSec === titleTime(video.currentTime)) return;
    if (isDisownedSeek(video)) {
      // Where the browser left it: the stream's end grows past it while it seeks.
      disownedSeekSecRef.current = video.currentTime;
      return;
    }
    onElementSeek?.();
    if (reportsSeeks) {
      startSeekRun({ targetSec: titleTime(video.currentTime), held: false });
    }
  };

  // An element emptied since reads 0, with `seeking` false.
  const seekTargetSec = () => elementSeekSec() ?? seekRunRef.current?.targetSec ?? null;

  const moveElement = (sec: number) => {
    const video = videoRef.current;
    if (video) video.currentTime = Math.max(0, sec - sourceOriginRef.current);
  };

  const holdSeek = (targetSec: number) => {
    startSeekRun({ targetSec, held: true });
    disownPendingSeek();
  };

  useImperativeHandle(ref, () => ({
    seek: (sec: number) => {
      const video = videoRef.current;
      if (!video) return false;
      const held =
        reportsSeeks &&
        (leavingRef.current ||
          pastPublishedEnd(sec) ||
          outsideSession(sec, titleTime(video.currentTime)));
      if (held) {
        holdSeek(sec);
        return false;
      }
      // From here on: before metadata an element seek's event waits for the stream.
      if (reportsSeeks) startSeekRun({ targetSec: sec, held });
      moveElement(sec);
      return true;
    },
    seekTargetSec,
    holdsSeek: () => seekRunRef.current?.held === true,
    leaveWindow: () => {
      dropSeekRun();
      disownPendingSeek();
      leavingRef.current = true;
    },
    stayInWindow: () => {
      const run = seekRunRef.current;
      dropSeekRun();
      disownPendingSeek();
      leavingRef.current = false;
      if (run?.held) moveElement(run.targetSec);
    },
    originSec: () => sourceOriginRef.current,
  }));

  const reportHeldSeek = useEffectEvent(() => {
    if (seekRunRef.current?.held) reportSeekRun();
  });

  // The new source answers an element seek, one still without its event too,
  // but for one made since the page left the window.
  const dropAnsweredSeek = useEffectEvent(() => {
    const run = seekRunRef.current;
    const elementSec = elementSeekSec();
    const unanswered = leavingRef.current || (run?.held && elementSec === null);
    const targetSec = unanswered ? seekTargetSec() : null;
    clearTimeoutRef(seekRunTimerRef);
    disownedSeekSecRef.current = undefined;
    leavingRef.current = false;
    seekRunRef.current = targetSec === null ? null : { targetSec, held: true };
  });

  // At commit: a timer firing before the passive effects would reach the next
  // window's inputs.
  useLayoutEffect(() => dropAnsweredSeek, [src]);

  // A held target is still the viewer's latest choice, so a reload reports it
  // at once rather than drop it; a mode switch ignores it, since this runs
  // before the switched-to window is entered.
  // The cleanup also drops a run armed by a `seeking` event the old source
  // fired after the commit.
  useEffect(() => {
    reportHeldSeek();
    return () => {
      clearBufferingIndicator();
      if (!seekRunRef.current?.held) dropSeekRun();
    };
  }, [src]);

  const reportError = useEffectEvent((message: string) => {
    onError(message);
  });

  const handleStartApplied = useEffectEvent((elementSec: number) => {
    onStartApplied?.(titleTime(elementSec));
  });

  // `paused` turns false at play(), so a press still waiting is caught too.
  // Cleared only once applied, so a cancelled rebuild passes it on.
  const carryPlayRequest = useEffectEvent((video: HTMLVideoElement) => {
    if (carriedPlayRef && !video.paused) {
      carriedPlayRef.current = true;
    }
  });

  const resumePlayRequest = useEffectEvent(async (video: HTMLVideoElement) => {
    if (!carriedPlayRef?.current) return;
    carriedPlayRef.current = false;
    try {
      await video.play();
    } catch {
      // Best-effort, like the page's own resume after a rebase.
    }
  });

  const applyStartTime = useEffectEvent((video: HTMLVideoElement) => {
    const duration = Number.isFinite(video.duration) ? video.duration : 0;
    const start = elementStartSec();
    const nextTime = duration > 0 ? Math.min(start, duration) : start;
    video.currentTime = nextTime;
    disownPendingSeek();
    handleStartApplied(nextTime);
  });

  // For a seek made before the playlist had loaded.
  const holdSeekPastPublishedEnd = useEffectEvent(() => {
    const run = seekRunRef.current;
    if (run && !run.held && pastPublishedEnd(run.targetSec)) holdSeek(run.targetSec);
  });

  const hlsMovedPlayhead = useEffectEvent(disownPendingSeek);

  const moveToEarlySeek = useEffectEvent(() => {
    const run = seekRunRef.current;
    if (run && !run.held) moveElement(run.targetSec);
  });

  // To the start it was given, also when the viewer has sought since.
  const hlsWentToStart = useEffectEvent(() => {
    moveToEarlySeek();
    disownPendingSeek();
  });

  const handleCapacityBusy = useEffectEvent(
    (headers: ManifestHeaders | null): boolean => {
      if (!onCapacityBusy) return false;

      onCapacityBusy(retryAfterSecFromHeaders(headers));
      return true;
    },
  );

  const reportManifestMetadata = useEffectEvent(
    (headers: ManifestHeaders | null) => {
      const metadata = parseManifestMetadata(headers, sessionStartSec);
      if (metadata.actualStartSec !== null) {
        sourceOriginRef.current = metadata.actualStartSec;
      }

      if (onManifestLoaded) {
        onManifestLoaded();
      }
      if (metadata.effectiveProfile && onEffectiveProfile) {
        onEffectiveProfile(metadata.effectiveProfile);
      }
      if (metadata.actualStartSec !== null && onActualStart) {
        onActualStart(metadata.actualStartSec);
      }
    },
  );

  const reportStreamLength = useEffectEvent((sec: number) => onStreamLength?.(sec));
  const currentSessionStartSec = useEffectEvent(() => sessionStartSec);
  const manifestUrl = useEffectEvent(() => hlsManifestUrl(src, sessionStartSec, startSec));

  const needsNativeManifestPreflight =
    isHlsSource &&
    (onCapacityBusy !== undefined || onManifestLoaded !== undefined ||
      onEffectiveProfile !== undefined ||
      onActualStart !== undefined ||
      onSessionLost !== undefined);

  // Rate limits and budgets live in lib/stream-window.ts.
  const reportSessionLost = useEffectEvent((sec: number): boolean => {
    if (!onSessionLost) return false;

    onSessionLost(sec);
    return true;
  });

  // Nothing buffered: currentTime reads 0, ten seconds before the target (the
  // resume rewind), so a repeating 404 walked the film backwards.
  const reportSessionLostAtStart = useEffectEvent((): boolean => reportSessionLost(startSec));

  const handleHlsError = useEffectEvent(
    (data: ErrorData, beforeRecovery?: PlaybackBeforeRecovery) => {
      const detail = data.details ?? "unknown error";
      if (data.type === HLS_NETWORK_ERROR) {
        reportError(`Network error loading stream (${detail}).`);
      } else if (data.type === HLS_MEDIA_ERROR) {
        if (onDecodeFailure?.(beforeRecovery)) return;
        reportError(`The browser could not decode this stream (${detail}).`);
      } else {
        reportError(`Stream error: ${detail}`);
      }
    },
  );

  // hls.js source lifecycle. The start stays in the deps deliberately: the
  // playlist URL can stay identical while the resume target changes (any seek
  // inside the rewind buffer keeps start=0 in the URL), and rebuilding is
  // what applies that seek. It is the target in the title, not the element
  // offset: the offset also moves when the first manifest reports the
  // measured actual start, and rebuilding for that aborted the first segment
  // and fetched the manifest, the MediaSource and the segment again.
  // The cleanup calls disposeHls() -> hls.destroy(), which removes every listener
  // registered below; the rule does not model destroy().
  // react-doctor-disable-next-line react-doctor/effect-needs-cleanup
  useEffect(() => {
    const video = videoRef.current;
    if (!video || !src) return;
    if (!isHlsSource || browserCapabilities.nativeHls) return;

    settledTimeRef.current = null;
    sourceOriginRef.current = currentSessionStartSec();
    mediaRecoverySnapshotRef.current = undefined;
    let cancelled = false;
    let disposeHls: (() => void) | null = null;

    void (async () => {
      try {
        const { default: Hls } = await loadHlsLight();
        if (cancelled) return;
        if (!Hls.isSupported()) {
          // Neither MSE nor native HLS: the player would otherwise sit blank.
          reportError(
            "This browser cannot play streamed video (no Media Source Extensions support).",
          );
          return;
        }

        const hls = new Hls({
          xhrSetup(xhr: XMLHttpRequest) {
            xhr.withCredentials = true;
          },
          manifestLoadPolicy: loadPolicyForTimeout(
            HLS_JS_LOAD_TIMEOUT_MS,
            HLS_PLAYLIST_SERVER_DECIDED_STATUSES,
          ),
          playlistLoadPolicy: loadPolicyForTimeout(
            HLS_JS_LOAD_TIMEOUT_MS,
            HLS_PLAYLIST_SERVER_DECIDED_STATUSES,
          ),
          fragLoadPolicy: loadPolicyForTimeout(
            HLS_JS_FRAG_LOAD_TIMEOUT_MS,
            HLS_FRAGMENT_SERVER_DECIDED_STATUSES,
          ),
          backBufferLength: HLS_JS_BACK_BUFFER_LENGTH_SEC,
          // Started once the manifest is read and parsed, so it knows the real
          // start.
          autoStartLoad: false,
          // Always explicit: hls.js's -1 joins a live EVENT playlist (a copy
          // session until FFmpeg finishes) at its edge, tens of seconds in.
          startPosition: elementStartSec(),
        });
        hlsRef.current = hls;
        hlsLoadStoppedAtEndRef.current = false;
        let networkRecoveryTimer: number | undefined;
        disposeHls = () => {
          window.clearTimeout(networkRecoveryTimer);
          hls.destroy();
          // A late dispose must not clobber a newer instance or its snapshot.
          if (hlsRef.current === hls) {
            hlsRef.current = null;
            mediaRecoverySnapshotRef.current = undefined;
          }
        };

        hls.loadSource(manifestUrl());
        hls.attachMedia(video);
        // Not earlier: attaching (ManagedMediaSource calls load()) aborts a
        // pending play.
        hls.once(Hls.Events.MEDIA_ATTACHED, () => {
          void resumePlayRequest(video);
        });

        // The manifest names the profile the server ran and the measured start.
        // Loading waits for both events in either order: hls.js fires
        // MANIFEST_PARSED before our header read, which placed resumes wrong.
        let loadStarted = false;
        let manifestRead = false;
        let levelsParsed = false;
        const startLoadWhenReady = () => {
          if (!manifestRead || !levelsParsed) return;
          manifestRead = false;
          levelsParsed = false;
          const loadStart = elementStartSec();
          loadStarted = true;
          // Written before the manifest named the session's measured start.
          moveToEarlySeek();
          hls.startLoad(loadStart);
          if (loadStart > 0) handleStartApplied(loadStart);
        };
        hls.on(Hls.Events.MANIFEST_LOADED, (_event, data) => {
          reportManifestMetadata(manifestHeadersFromNetworkDetails(data.networkDetails));
          manifestRead = true;
          startLoadWhenReady();
        });
        hls.on(Hls.Events.LEVEL_UPDATED, (_event, { details }) => {
          reportStreamLength(details.live ? Infinity : details.edge);
          holdSeekPastPublishedEnd();
        });
        hls.on(Hls.Events.MANIFEST_PARSED, () => {
          levelsParsed = true;
          startLoadWhenReady();
        });

        // The server 404s the playlist handler too, which hls.js reports as
        // manifest/level errors.
        const sessionLostDetails: ErrorData["details"][] = [
          Hls.ErrorDetails.FRAG_LOAD_ERROR,
          Hls.ErrorDetails.MANIFEST_LOAD_ERROR,
          Hls.ErrorDetails.LEVEL_LOAD_ERROR,
        ];
        const playlistDetails: ErrorData["details"][] = [
          Hls.ErrorDetails.MANIFEST_LOAD_ERROR,
          Hls.ErrorDetails.LEVEL_LOAD_ERROR,
        ];
        // A failed level playlist can be retried by startLoad(); these cannot.
        const manifestDetails: ErrorData["details"][] = [
          Hls.ErrorDetails.MANIFEST_LOAD_ERROR,
          Hls.ErrorDetails.MANIFEST_LOAD_TIMEOUT,
        ];

        let mediaRecoveryAttempted = false;
        let networkRecoveryAttempts = 0;
        let segmentNotReadyRetries = 0;
        let fragmentBuffered = false;
        let startSeekDue = true;
        // Before anything buffered a bare startLoad() joins the live edge, so
        // restart at this source's start.
        const restartLoad = () => {
          hls.startLoad(fragmentBuffered ? -1 : elementStartSec());
        };
        // One report per instance: requests still in flight fail too, and each
        // report used to spend the recovery budget.
        let sessionLostReported = false;
        const reportLost = (): boolean => {
          if (sessionLostReported) return true;
          const reported = fragmentBuffered
            ? reportSessionLost(titleTime(video.currentTime))
            : reportSessionLostAtStart();
          sessionLostReported = reported;
          return reported;
        };

        // Budgets are for consecutive failures, so an hourly stall recovers
        // each time.
        hls.on(Hls.Events.FRAG_BUFFERED, () => {
          // hls.js seeks to its start position as the first fragment after a
          // load or a media recovery buffers. Browsers round what they store.
          if (startSeekDue && Math.abs(video.currentTime - hls.startPosition) < 0.001) {
            startSeekDue = false;
            hlsWentToStart();
          }
          fragmentBuffered = true;
          mediaRecoveryAttempted = false;
          mediaRecoverySnapshotRef.current = undefined;
          networkRecoveryAttempts = 0;
          segmentNotReadyRetries = 0;
        });

        // Raised right after hls.js moves the playhead past a stall or a gap.
        const playheadMovedDetails: ErrorData["details"][] = [
          Hls.ErrorDetails.BUFFER_NUDGE_ON_STALL,
          Hls.ErrorDetails.BUFFER_SEEK_OVER_HOLE,
        ];

        hls.on(Hls.Events.ERROR, (_event: Events.ERROR, data: ErrorData) => {
          if (!data.fatal && playheadMovedDetails.includes(data.details)) hlsMovedPlayhead();

          const responseCode = data.response?.code;

          // Before the session-lost rule, which would rebase three times over a
          // segment that cannot exist. hls.js only ends the stream after the
          // last segment.
          if (
            responseCode === 404 && data.details === Hls.ErrorDetails.FRAG_LOAD_ERROR &&
            isPastEndSegment(manifestHeadersFromNetworkDetails(data.networkDetails))
          ) {
            hlsLoadStoppedAtEndRef.current = true;
            hls.stopLoad();
            hls.trigger(Hls.Events.BUFFER_EOS, { type: null });
            return;
          }

          if (responseCode === 404 && sessionLostDetails.includes(data.details) && reportLost()) {
            return;
          }

          if (
            data.fatal && responseCode === 503 && playlistDetails.includes(data.details) &&
            handleCapacityBusy(manifestHeadersFromNetworkDetails(data.networkDetails))
          ) {
            return;
          }

          if (!data.fatal) return;

          if (responseCode === 409) {
            reportError(VIDEO_FILE_CHANGED_MESSAGE);
            return;
          }

          // A fragment 503 is the long-poll timing out before the encoder got
          // there.
          if (responseCode === 503 && data.details === Hls.ErrorDetails.FRAG_LOAD_ERROR) {
            if (segmentNotReadyRetries < HLS_SEGMENT_NOT_READY_MAX_RETRIES) {
              segmentNotReadyRetries += 1;
              restartLoad();
              return;
            }
            reportError(
              "The server is still preparing this part of the video. Try again in a moment.",
            );
            return;
          }

          // FFmpeg died: the next manifest request gets a fresh session.
          if (
            responseCode === 500 && data.details === Hls.ErrorDetails.FRAG_LOAD_ERROR &&
            reportLost()
          ) {
            return;
          }

          if (data.type === HLS_MEDIA_ERROR && !mediaRecoveryAttempted) {
            mediaRecoveryAttempted = true;
            // With autoStartLoad off nothing restarts loading after the
            // reattach. Read the playhead before the detach resets it.
            const resumeAt = video.currentTime;
            // An element still at its clock's start has no position to give,
            // as for `timeupdate`.
            mediaRecoverySnapshotRef.current = {
              timeSec: fragmentBuffered && resumeAt > 0 ? titleTime(resumeAt) : null,
              playing: !video.paused && !video.ended,
            };
            // The reattach pauses the element without a `pause` event, so the
            // controls would keep showing Pause over a stopped video. Carried
            // like a source swap: a Pause before the reattach withdraws it,
            // and a teardown first hands it to the next source.
            carryPlayRequest(video);
            hls.once(Hls.Events.MEDIA_ATTACHED, () => {
              void resumePlayRequest(video);
            });
            startSeekDue = true;
            hls.recoverMediaError();
            if (loadStarted) {
              hls.startLoad(resumeAt > 0 ? resumeAt : elementStartSec());
            }
            return;
          }

          // Only requests that got no answer (timeout, status 0): a status
          // means the server decided. hls.js never retries a 0 while online, so
          // a server restart hit the error screen; the backoff lets it come
          // back.
          if (
            data.type === HLS_NETWORK_ERROR && (responseCode === undefined || responseCode === 0) &&
            networkRecoveryAttempts < HLS_NETWORK_RECOVERY_DELAYS_MS.length
          ) {
            const delayMs = HLS_NETWORK_RECOVERY_DELAYS_MS[networkRecoveryAttempts];
            networkRecoveryAttempts += 1;
            window.clearTimeout(networkRecoveryTimer);
            networkRecoveryTimer = window.setTimeout(() => {
              // Without a manifest startLoad() has nothing to resume.
              if (manifestDetails.includes(data.details)) {
                hls.loadSource(manifestUrl());
              } else {
                restartLoad();
              }
            }, delayMs);
            return;
          }

          handleHlsError(data, mediaRecoverySnapshotRef.current);
        });
      } catch {
        if (!cancelled) {
          reportError("Failed to load the video playback engine.");
        }
      }
    })();
    return () => {
      cancelled = true;
      // Before the dispose: detaching is what pauses the element.
      carryPlayRequest(video);
      disposeHls?.();
    };
  }, [isHlsSource, src, startSec, videoRef]);

  // No `startSec` dep: the direct URL is constant, so a start change seeks
  // rather than refetching from byte 0. Native HLS gets a new `src`.
  useEffect(() => {
    const video = videoRef.current;
    if (!video || !src) return;
    if (isHlsSource && !browserCapabilities.nativeHls) return;

    settledTimeRef.current = null;
    sourceOriginRef.current = isHlsSource ? currentSessionStartSec() : 0;
    const assignSource = () => {
      video.src = src;
      void resumePlayRequest(video);
    };
    const clearSource = () => {
      carryPlayRequest(video);
      video.removeAttribute("src");
      video.load();
    };
    if (!needsNativeManifestPreflight) {
      assignSource();
      return clearSource;
    }

    let cancelled = false;
    const controller = new AbortController();
    // Cleared in both exits: `finally` would bail React Compiler out.
    let timeoutId: number | undefined;

    void (async () => {
      try {
        // Let Strict Mode's probe mount cancel first: no duplicate preflight.
        await Promise.resolve();
        if (cancelled) return;

        // A stalled manifest connection would leave native playback sourceless.
        timeoutId = window.setTimeout(() => controller.abort(), HLS_JS_LOAD_TIMEOUT_MS);
        const response = await fetch(manifestUrl(), {
          credentials: "include",
          signal: controller.signal,
        });
        window.clearTimeout(timeoutId);
        await releaseResponseBody(response);
        if (cancelled) return;

        const handledCapacityFailure =
          response.status === 503 && handleCapacityBusy(response.headers);
        if (handledCapacityFailure) return;

        // The native player would surface only a generic media error.
        const handledLostSession = response.status === 404 && reportSessionLostAtStart();
        if (handledLostSession) return;

        if (response.status === 409) {
          reportError(VIDEO_FILE_CHANGED_MESSAGE);
          return;
        }

        reportManifestMetadata(response.ok ? response.headers : null);
        if (!cancelled) {
          assignSource();
        }
      } catch {
        window.clearTimeout(timeoutId);
        if (!cancelled) {
          // Metadata is advisory, but a wait for the server ends here too.
          reportManifestMetadata(null);
          assignSource();
        }
      }
    })();
    return () => {
      cancelled = true;
      controller.abort();
      clearSource();
    };
  }, [isHlsSource, needsNativeManifestPreflight, src, videoRef]);

  useEffect(() => {
    const video = videoRef.current;
    if (!video || startSec <= 0) return;
    // hls.js owns the initial seek. Gated on source type: hlsRef is still null
    // on a fresh hls.js mount.
    if (isHlsSource && !browserCapabilities.nativeHls) return;
    if (hlsRef.current) return;

    if (video.readyState >= 1) {
      applyStartTime(video);
      return;
    }

    const handleLoadedMetadata = () => {
      applyStartTime(video);
    };

    video.addEventListener("loadedmetadata", handleLoadedMetadata, { once: true });
    return () => {
      video.removeEventListener("loadedmetadata", handleLoadedMetadata);
    };
  }, [isHlsSource, startSec, src, videoRef]);

  // The track object changes every render; the URL identifies it.
  const subtitleUrl = subtitleTrack?.url ?? null;
  const subtitleTrackRef = useRef(subtitleTrack);
  useEffect(() => {
    subtitleTrackRef.current = subtitleTrack;
  }, [subtitleTrack]);

  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;

    const existing = video.querySelector("track[data-subtitle]");
    if (existing) {
      video.removeChild(existing);
    }

    const sub = subtitleTrackRef.current;
    if (!sub) return;

    const track = document.createElement("track");
    track.kind = "subtitles";
    track.src = sub.url;
    track.srclang = sub.srclang;
    track.label = sub.label;
    track.setAttribute("data-subtitle", "");
    video.appendChild(track);
    track.track.mode = "showing";
    return () => {
      if (video.contains(track)) {
        video.removeChild(track);
      }
    };
  }, [subtitleUrl, videoRef]);
  return (
    <div
      className={
        isFullscreen
          ? "relative flex min-h-0 w-full flex-1 items-center justify-center bg-black"
          : PLAYER_FRAME_SHELL_CLASS
      }
    >
      <div className={isFullscreen ? "size-full min-h-0 min-w-0" : PLAYER_FRAME_CLASS}>
        {/* Subtitle tracks are attached imperatively below, keyed on subtitleUrl. */}
        {/* react-doctor-disable-next-line react-doctor/media-has-caption */}
        <video
          ref={videoRef}
          className={`size-full bg-black object-contain ${isFullscreen ? "rounded-none" : "rounded-lg"}`}
          poster={posterUrl || undefined}
          playsInline
          aria-label={`Video player for ${title}`}
          onPlay={(e) => {
            // A Pause can overtake the event, and fires its own.
            if (!e.currentTarget.paused && mediaRecoverySnapshotRef.current) {
              mediaRecoverySnapshotRef.current.playing = true;
            }
            onPlay?.();
          }}
          onPause={(e) => {
            clearBufferingIndicator();
            const byViewer = pausedByViewer(e.currentTarget);
            if (byViewer && mediaRecoverySnapshotRef.current) {
              mediaRecoverySnapshotRef.current.playing = false;
            }
            onPause?.(byViewer);
          }}
          onEnded={() => {
            clearBufferingIndicator();
            endReachedRef.current = true;
            onEnded?.();
          }}
          onWaiting={scheduleBufferingIndicator}
          onStalled={scheduleBufferingIndicator}
          onSeeking={(e) => {
            const video = e.currentTarget;
            scheduleBufferingIndicator();
            resumeHlsLoadAfterEnd(video);
            elementSeeking(video);
          }}
          onPlaying={clearBufferingIndicator}
          onCanPlay={clearBufferingIndicator}
          onSeeked={(e) => {
            // Complete only with data at the target, so a run that already
            // played does not rebase.
            const video = e.currentTarget;
            settledTimeRef.current = video.currentTime;
            clearBufferingIndicator();
            // A seek is a chosen position even at the clock's start, which
            // `timeupdate` cannot tell from a source that has not moved.
            if (!video.seeking) landSeek(video);
            if (seekRunRef.current?.held) return;
            onTimeUpdate?.(titleTime(video.currentTime), true);
          }}
          onTimeUpdate={(e) => {
            const video = e.currentTarget;
            if (!video.seeking) {
              settledTimeRef.current = video.currentTime;
            }
            // The old session's time must not move a held target back.
            if (seekRunRef.current?.held) return;
            // An emptied element can also play again without repeating the seek.
            if (!video.seeking && video.currentTime > 0) landSeek(video);
            onTimeUpdate?.(titleTime(video.currentTime), video.currentTime > 0);
          }}
          onDurationChange={
            onDurationChange
              ? (e) => onDurationChange(titleTime(e.currentTarget.duration))
              : undefined
          }
          onError={(e) => {
            clearBufferingIndicator();

            const errorCode = e.currentTarget.error?.code;

            onNativeError?.(errorCode, mediaRecoverySnapshotRef.current);

            switch (errorCode) {
              case MediaError.MEDIA_ERR_ABORTED:
                onError("Playback was interrupted before the stream finished loading.");
                return;
              case MediaError.MEDIA_ERR_NETWORK: {
                // Native HLS (iPhone Safari) reports a segment 404 only as a
                // network error.
                const video = e.currentTarget;
                const nativeHls = isHlsSource && browserCapabilities.nativeHls;
                if (nativeHls && onSessionLost) {
                  const position =
                    video.readyState >= HTMLMediaElement.HAVE_METADATA
                      ? titleTime(video.currentTime)
                      : startSec;
                  onSessionLost(position);
                  return;
                }
                onError("A network error interrupted video playback.");
                return;
              }
              case MediaError.MEDIA_ERR_DECODE:
                onError("The browser could not decode this video stream.");
                return;
              case MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED:
                onError("This video format or stream is not supported by the browser.");
                return;
              default:
                onError(PLAYBACK_FAILED_MESSAGE);
            }
          }}
        />
      </div>
      {showBuffering && (
        <div className={MEDIA_STATUS_OVERLAY_CLASS}>
          <div className="flex size-16 items-center justify-center rounded-full bg-background/80 backdrop-blur-sm">
            <Spinner size="xl" tone="primary" aria-label="Buffering" />
          </div>
        </div>
      )}
    </div>
  );
}
