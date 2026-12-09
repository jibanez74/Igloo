import type { CanPlayProbe } from "@/lib/direct-play-probe";
import { NO_HEVC_COPY, type HevcCopyCapability } from "@/lib/hevc-copy";

/** What this browser's playback engine can take, read once per page load. */
export type BrowserCapabilities = {
  /** The element plays HLS itself, so hls.js is not used. */
  nativeHls: boolean;
  hevcCopy: HevcCopyCapability;
  /** `canPlayType` for a direct-play type string. */
  canPlay: CanPlayProbe;
};

export type BrowserEnvironment = {
  canPlayType: (type: string) => string;
  mediaSource: Pick<typeof MediaSource, "isTypeSupported"> | undefined;
  matchesMedia: ((query: string) => boolean) | undefined;
};

const HLS_MSE_PROBE_TYPE = 'video/mp4; codecs="avc1.42E01E,mp4a.40.2"';

/** How the server writes a copied stream (`-tag:v hvc1`), at level 5.1. */
export const HEVC_COPY_PROBE_TYPE = 'video/mp4; codecs="hvc1.2.4.L153.B0"';

const HDR_DISPLAY_QUERY = "(dynamic-range: high)";

/**
 * Chrome also reports native HLS (since ~v141), which would bypass every
 * hls.js recovery rule. Only classic `MediaSource` counts, so iPhone Safari
 * (ManagedMediaSource only) keeps its native engine.
 */
function prefersNativeHls({
  canPlayType,
  mediaSource,
}: BrowserEnvironment): boolean {
  const reportsNativeHls =
    canPlayType("application/vnd.apple.mpegurl") !== "" ||
    canPlayType("application/x-mpegURL") !== "";
  if (!reportsNativeHls) return false;
  return !mediaSource?.isTypeSupported(HLS_MSE_PROBE_TYPE);
}

/**
 * hls.js feeds MSE, so MSE answers for it. Natively only "probably" counts:
 * a false "no" costs a transcode, a false "yes" a broken start.
 */
function detectHevcCopy(
  { canPlayType, mediaSource, matchesMedia }: BrowserEnvironment,
  nativeHls: boolean,
): HevcCopyCapability {
  const decodesHevc = nativeHls
    ? canPlayType(HEVC_COPY_PROBE_TYPE) === "probably"
    : mediaSource?.isTypeSupported(HEVC_COPY_PROBE_TYPE) === true;
  if (!decodesHevc) return NO_HEVC_COPY;
  return {
    decodesHevc,
    hdrDisplay: matchesMedia?.(HDR_DISPLAY_QUERY) === true,
  };
}

/**
 * `null` is no DOM: the probe then reports "maybe", because it must not
 * refuse and the static rules still apply.
 */
export function detectBrowserCapabilities(
  env: BrowserEnvironment | null,
): BrowserCapabilities {
  if (!env) {
    return {
      nativeHls: false,
      hevcCopy: NO_HEVC_COPY,
      canPlay: () => "maybe",
    };
  }
  const nativeHls = prefersNativeHls(env);
  return {
    nativeHls,
    hevcCopy: detectHevcCopy(env, nativeHls),
    canPlay: env.canPlayType,
  };
}

function readBrowserEnvironment(): BrowserEnvironment | null {
  if (typeof document === "undefined") return null;
  const video = document.createElement("video");
  return {
    canPlayType: (type) => video.canPlayType(type),
    mediaSource: typeof MediaSource === "undefined" ? undefined : MediaSource,
    matchesMedia:
      typeof window.matchMedia === "function"
        ? (query) => window.matchMedia(query).matches
        : undefined,
  };
}

export const browserCapabilities: BrowserCapabilities =
  detectBrowserCapabilities(readBrowserEnvironment());
