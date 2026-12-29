import { updateMediaWatchProgress } from "@/lib/api";
import {
  HLS_PLAYBACK_SESSION_QUERY_PARAM,
  HLS_VIDEO_CODECS_QUERY_PARAM,
  HLS_RESUME_REWIND_BUFFER_SEC,
  MEDIA_ERR_DECODE,
  MEDIA_ERR_SRC_NOT_SUPPORTED,
  HLS_FORWARD_REBASE_THRESHOLD_SEC,
  WATCH_PROGRESS_COMPLETION_THRESHOLD,
  WATCH_PROGRESS_MIN_SECONDS,
  WATCH_PROGRESS_SAVE_TIMEOUT_MS,
  WEB_CLIENT_HEADERS,
} from "@/lib/constants";
import { mediaApiBasePath } from "@/lib/media-ref";
import {
  formatSubtitleLabel,
  isUnplayableSubtitleCodec,
  normalizeLang,
  streamModeLabel,
} from "@/lib/playback";
import { unwrapStringOrUndefined } from "@/lib/nullable";
import { isStartingOver } from "@/lib/session";
import type {
  PlaybackMediaRef,
  PlaybackStatus,
  PlaybackSubtitleType,
  StreamModeId,
} from "@/types/playback";

type PlaybackStatusArgs = {
  mediaNoun: string;
  notFound: boolean;
  detailsPending: boolean;
  hasDetails: boolean;
  requestedMode: StreamModeId;
  techPending: boolean;
  techError: string | null;
  playbackPreferencesReady: boolean;
  modeUnavailable: boolean;
  playbackError: string | null;
};

type PlaybackTimingOptions = { isHlsPlayback: boolean; mediaDurationSec?: number };

type SubtitleTrackInfoOptions = {
  media: PlaybackMediaRef;
  resolvedSubtitleTrack: number | null;
  techLoaded: boolean;
  subtitleStreams: PlaybackSubtitleType[];
  actualHlsStartSec?: number;
};

type RebaseOptions = {
  isHlsPlayback: boolean;
  targetTimeSec: number;
  actualHlsStartSec: number;
  currentVideoTimeSec: number;
};

const HLS_PLAYBACK_SESSION_ID_PATTERN = new RegExp(
  "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$",
);

function validMediaId(media: PlaybackMediaRef): boolean {
  return Number.isFinite(media.id) && media.id > 0;
}

/** Frees the connection instead of holding an unread playlist. */
export async function releaseResponseBody(response: Response): Promise<void> {
  try {
    await response.body?.cancel();
  } catch {
    // The headers are still usable; body release is best-effort.
  }
}

export async function stopHlsPlaybackSession(
  media: PlaybackMediaRef,
  playbackSessionId: string,
  options?: { keepalive?: boolean },
): Promise<void> {
  if (!validMediaId(media) || !HLS_PLAYBACK_SESSION_ID_PATTERN.test(playbackSessionId)) {
    return;
  }

  const params = new URLSearchParams({ [HLS_PLAYBACK_SESSION_QUERY_PARAM]: playbackSessionId });

  try {
    await fetch(
      `${mediaApiBasePath(media)}/hls/session/stop?${params.toString()}`,
      {
        method: "POST",
        credentials: "include",
        keepalive: options?.keepalive === true,
        headers: WEB_CLIENT_HEADERS,
      },
    );
  } catch {
    // Best-effort HLS cleanup; server TTL remains the fallback.
  }
}

export const VIDEO_FILE_CHANGED_MESSAGE =
  "This video's file was changed on the server, so playback stopped. Start it again to watch the new version.";

/**
 * 409: the file is another one than the player began with, or a room's pinned
 * tracks no longer match it. `<video>` hides the status, so this asks again
 * after a failure; an HLS manifest answers only GET.
 */
export async function streamConflicted(
  streamUrl: string,
  init: Pick<RequestInit, "method" | "signal">,
): Promise<boolean> {
  try {
    const response = await fetch(streamUrl, {
      ...init,
      credentials: "same-origin",
      cache: "no-store",
    });
    // A HEAD has nothing to cancel, and Chrome would report it as failed.
    if (init.method === "GET") void response.body?.cancel();
    return response.status === 409;
  } catch {
    return false;
  }
}

function errorNamed(error: unknown, name: string): boolean {
  return (typeof error === "object" && error !== null && "name" in error && error.name === name);
}

/** A new load or `pause()` rejects a pending play with AbortError. */
export function isInterruptedPlayError(error: unknown): boolean {
  return errorNamed(error, "AbortError");
}

/** The element's `error` event or the direct-play fallback handles it. */
export function isSourceFailurePlayError(error: unknown): boolean {
  return errorNamed(error, "NotSupportedError");
}

export function derivePlaybackStatus(args: PlaybackStatusArgs): PlaybackStatus {
  if (args.notFound) return { kind: "notFound" };
  if (args.detailsPending || !args.hasDetails) {
    return { kind: "loading", message: `Loading ${args.mediaNoun}...` };
  }
  if (!args.playbackPreferencesReady) {
    return { kind: "loading", message: "Preparing playback..." };
  }
  // Mounting earlier would fire a /stream request before eligibility is known.
  if (args.techPending) {
    return { kind: "loading", message: "Preparing playback..." };
  }
  // Never start the requested stream blind.
  if (args.techError) return { kind: "error", message: args.techError };
  if (args.modeUnavailable) {
    return { kind: "modeUnavailable", modeLabel: streamModeLabel(args.requestedMode) };
  }
  if (args.playbackError) return { kind: "error", message: args.playbackError };
  return { kind: "ready" };
}

/** `randomUUID` needs a secure context; Igloo is often plain HTTP on a LAN. */
export function createPlaybackSessionId(): string {
  if (globalThis.crypto.randomUUID) {
    return globalThis.crypto.randomUUID();
  }

  const bytes = new Uint8Array(16);
  globalThis.crypto.getRandomValues(bytes);
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, "0"));
  return `${hex.slice(0, 4).join("")}-${hex.slice(4, 6).join("")}-${hex.slice(6, 8).join("")}-${hex.slice(8, 10).join("")}-${hex.slice(10, 16).join("")}`;
}

export function buildStreamUrl(
  media: PlaybackMediaRef,
  mode: StreamModeId,
  audioTrack: number | null,
  playbackStartSec: number,
  reloadKey: number,
  playbackSessionId: string,
  videoCodecs?: "hevc",
): string {
  const base = mediaApiBasePath(media);
  // resolvePlaybackSettings guarantees audioTrack is the first stream here.
  if (mode === "direct") {
    return `${base}/stream?${HLS_PLAYBACK_SESSION_QUERY_PARAM}=${playbackSessionId}`;
  }

  const startSec = Math.floor(hlsStartTimeSec(true, playbackStartSec));
  const params = new URLSearchParams({
    [HLS_PLAYBACK_SESSION_QUERY_PARAM]: playbackSessionId,
    start: String(startSec),
  });
  if (audioTrack !== null) {
    params.set("audio_track", String(audioTrack));
  }
  if (videoCodecs) {
    params.set(HLS_VIDEO_CODECS_QUERY_PARAM, videoCodecs);
  }
  // A copy's playlist grows from its start, and a player told to start past its
  // end starts at that end; the server waits until it reaches this far.
  if (mode === "remux" && startSec > 0) {
    params.set("play_offset", String(Math.ceil(playbackStartSec - startSec)));
  }
  if (reloadKey > 0) {
    params.set("reload", String(reloadKey));
  }
  return `${base}/hls/${mode}/playlist.m3u8?${params}`;
}

/**
 * Every start within the rewind buffer opens the same window at 0, and a
 * recovery relies on their sharing one stream URL. So that window's play offset
 * is no part of the URL, but joins its manifest request.
 */
export function hlsManifestUrl(streamUrl: string, sessionStartSec: number, startSec: number) {
  const opensAtZero = Math.floor(sessionStartSec) === 0;
  return opensAtZero && startSec > 0
    ? `${streamUrl}&play_offset=${Math.ceil(startSec)}`
    : streamUrl;
}

export function hlsStartTimeSec(isHlsPlayback: boolean, startSec: number) {
  return isHlsPlayback ? Math.max(0, startSec - HLS_RESUME_REWIND_BUFFER_SEC) : 0;
}

/** Whether a stream opened for `targetSec` would start where this one does. */
export function opensAtSameStart(
  isHlsPlayback: boolean,
  targetSec: number,
  sessionStartSec: number,
) {
  return hlsStartTimeSec(isHlsPlayback, Math.floor(targetSec)) === Math.floor(sessionStartSec);
}

export function displayedMediaDuration(
  durationSec: number,
  { isHlsPlayback, mediaDurationSec }: PlaybackTimingOptions,
) {
  if (isHlsPlayback && mediaDurationSec && mediaDurationSec > 0) {
    return mediaDurationSec;
  }
  return durationSec;
}

export function buildSubtitleTrackInfo({
  media,
  resolvedSubtitleTrack,
  techLoaded,
  subtitleStreams,
  actualHlsStartSec = 0,
}: SubtitleTrackInfoOptions) {
  if (resolvedSubtitleTrack === null || !techLoaded) return null;
  if (resolvedSubtitleTrack < 0 || resolvedSubtitleTrack >= subtitleStreams.length) {
    return null;
  }

  const sub = subtitleStreams[resolvedSubtitleTrack];
  // A watch room keeps the track it was made with, whatever its codec.
  if (isUnplayableSubtitleCodec(sub.codec)) return null;
  // A rebased session's timeline starts at zero, but cues carry absolute
  // timestamps, so the server shifts them by the session start.
  const params = new URLSearchParams();
  if (actualHlsStartSec > 0) params.set("start", String(actualHlsStartSec));
  const query = params.size > 0 ? `?${params.toString()}` : "";
  return {
    url: `${mediaApiBasePath(media)}/subtitles/${resolvedSubtitleTrack}/web.vtt${query}`,
    label: formatSubtitleLabel(sub, resolvedSubtitleTrack),
    srclang: normalizeLang(unwrapStringOrUndefined(sub.language)) ?? "",
  };
}

export function hasEligibleResumeProgress(progressSec: number | null, durationSec: number | null) {
  return (
    progressSec !== null && durationSec !== null && durationSec > 0 &&
    progressSec >= WATCH_PROGRESS_MIN_SECONDS &&
    progressSec / durationSec < WATCH_PROGRESS_COMPLETION_THRESHOLD
  );
}

export function clampPlaybackTime(
  value: number,
  currentDuration: number,
  fallbackDuration: number,
) {
  const knownDuration =
    currentDuration > 0
      ? currentDuration
      : fallbackDuration > 0
        ? fallbackDuration
        : value;
  return Math.max(0, Math.min(value, knownDuration));
}

export function shouldRebaseHlsSession({
  isHlsPlayback,
  targetTimeSec,
  actualHlsStartSec,
  currentVideoTimeSec,
}: RebaseOptions) {
  return (
    isHlsPlayback &&
    (targetTimeSec < actualHlsStartSec ||
      targetTimeSec > currentVideoTimeSec + HLS_FORWARD_REBASE_THRESHOLD_SEC)
  );
}

export type DirectPlayFallbackTrigger = number | "stall";

type DirectPlayFallbackArgs = {
  trigger: DirectPlayFallbackTrigger | null | undefined;
  isHlsPlayback: boolean;
  resolvedMode: StreamModeId;
  techLoaded: boolean;
  directAvailable: boolean;
  alreadyAttempted: boolean;
};

/**
 * Deliberately narrow: only DECODE/SRC_NOT_SUPPORTED or the stall guard, never
 * from HLS, once per stream window, and only once eligibility is decided.
 */
export function shouldDirectPlayFallback(args: DirectPlayFallbackArgs): boolean {
  if (args.isHlsPlayback || args.resolvedMode !== "direct") return false;
  if (!args.techLoaded || !args.directAvailable) return false;
  if (args.alreadyAttempted) return false;
  return (
    args.trigger === "stall" || args.trigger === MEDIA_ERR_DECODE ||
    args.trigger === MEDIA_ERR_SRC_NOT_SUPPORTED
  );
}

// OR, so near-complete short videos are saved; resume eligibility uses AND.
export function shouldPersistWatchProgress(progressSec: number, durationSec: number) {
  if (!(durationSec > 0)) return false;
  const clampedProgress = Math.max(0, Math.min(progressSec, durationSec));
  const completionRatio = clampedProgress / durationSec;
  return (
    completionRatio >= WATCH_PROGRESS_COMPLETION_THRESHOLD ||
    clampedProgress >= WATCH_PROGRESS_MIN_SECONDS
  );
}

/**
 * A failed ordinary save throws; a keepalive save resolves false instead, so
 * the caller can retry that position.
 */
export async function persistWatchProgress(
  media: PlaybackMediaRef,
  progressSec: number,
  durationSec: number,
  saveSessionId: string,
  saveSequence: number,
  options?: { keepalive?: boolean },
): Promise<boolean> {
  if (!(durationSec > 0)) return true;

  const clampedProgress = Math.max(0, Math.min(progressSec, durationSec));
  if (!shouldPersistWatchProgress(clampedProgress, durationSec)) return true;

  if (options?.keepalive) {
    // Nothing is sent, as in apiRequest, and false would ask for a retry.
    if (isStartingOver()) return true;
    try {
      const response = await fetch(`${mediaApiBasePath(media)}/watch-progress`, {
        method: "PUT",
        credentials: "include",
        keepalive: true,
        headers: { ...WEB_CLIENT_HEADERS, "Content-Type": "application/json" },
        body: JSON.stringify({
          progress_sec: clampedProgress,
          duration_sec: durationSec,
          save_session_id: saveSessionId,
          save_sequence: saveSequence,
        }),
      });
      return response.ok;
    } catch {
      return false;
    }
  }

  // Saves are chained, so one that never settled would hold back the rest.
  const res = await updateMediaWatchProgress(
    media,
    clampedProgress,
    durationSec,
    saveSessionId,
    saveSequence,
    AbortSignal.timeout(WATCH_PROGRESS_SAVE_TIMEOUT_MS),
  );
  if (res.error) {
    throw new Error(res.message);
  }
  return true;
}
