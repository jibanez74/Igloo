import { unwrapInt, unwrapNormalizedString } from "@/lib/nullable";
import type { PlaybackVideoStreamType } from "@/types/playback";

/** A remux copies HDR untouched, so HDR is declared only to an HDR display. */
export type HevcCopyCapability = {
  decodesHevc: boolean;
  hdrDisplay: boolean;
};

export const NO_HEVC_COPY: HevcCopyCapability = {
  decodesHevc: false,
  hdrDisplay: false,
};

/** How the server writes a copied stream (`-tag:v hvc1`), at level 5.1. */
export const HEVC_COPY_PROBE_TYPE = 'video/mp4; codecs="hvc1.2.4.L153.B0"';

const HDR_DISPLAY_QUERY = "(dynamic-range: high)";

type HevcCopyEnvironment = {
  nativeHls: boolean;
  canPlayType: (type: string) => string;
  mediaSource: Pick<typeof MediaSource, "isTypeSupported"> | undefined;
  matchesMedia: ((query: string) => boolean) | undefined;
};

/**
 * hls.js feeds MSE, so MSE answers for it. Natively only "probably" counts:
 * a false "no" costs a transcode, a false "yes" a broken start.
 */
export function detectHevcCopyCapability({
  nativeHls,
  canPlayType,
  mediaSource,
  matchesMedia,
}: HevcCopyEnvironment): HevcCopyCapability {
  const decodesHevc = nativeHls
    ? canPlayType(HEVC_COPY_PROBE_TYPE) === "probably"
    : mediaSource?.isTypeSupported(HEVC_COPY_PROBE_TYPE) === true;
  if (!decodesHevc) return NO_HEVC_COPY;
  return {
    decodesHevc,
    hdrDisplay: matchesMedia?.(HDR_DISPLAY_QUERY) === true,
  };
}

export type HevcCopyVideoInfo = Pick<
  PlaybackVideoStreamType,
  "codec" | "codec_profile" | "bit_depth" | "pixel_format" | "field_order"
> &
  Partial<
    Pick<
      PlaybackVideoStreamType,
      "color_transfer" | "dv_bl_signal_compatibility_id"
    >
  >;

const HEVC_CODECS = ["hevc", "h265", "h.265"];
const REMUX_HEVC_PROFILES = ["main", "main 10"];
const REMUX_HEVC_PIXEL_FORMATS = ["yuv420p", "yuv420p10le"];
export const INTERLACED_FIELD_ORDERS = ["tt", "bb", "tb", "bt"];
/** HDR10 (1, and 6 on Blu-ray profile 7), SDR (2) and HLG (4). */
const REMUX_DOLBY_VISION_BASE_LAYERS = [1, 2, 4, 6];
const HDR_TRANSFERS = ["smpte2084", "arib-std-b67"];

export function isHevcCodec(codec: string): boolean {
  return HEVC_CODECS.includes(codec.trim().toLowerCase());
}

/**
 * Mirrors isHEVCRemuxCandidate in server/cmd/api/hls_decision.go; keep them in
 * sync. Absent fields do not reject.
 */
export function isRemuxSafeHevc(video: HevcCopyVideoInfo): boolean {
  if (!isHevcCodec(video.codec)) return false;

  const bitDepth = unwrapInt(video.bit_depth);
  if (bitDepth !== null && bitDepth > 10) return false;

  const pixelFormat = unwrapNormalizedString(video.pixel_format);
  if (pixelFormat && !REMUX_HEVC_PIXEL_FORMATS.includes(pixelFormat)) {
    return false;
  }

  const profile = unwrapNormalizedString(video.codec_profile);
  if (profile && !REMUX_HEVC_PROFILES.includes(profile)) return false;

  const fieldOrder = unwrapNormalizedString(video.field_order);
  if (fieldOrder && INTERLACED_FIELD_ORDERS.includes(fieldOrder)) return false;

  const baseLayer = unwrapInt(video.dv_bl_signal_compatibility_id);
  if (baseLayer !== null && !REMUX_DOLBY_VISION_BASE_LAYERS.includes(baseLayer)) {
    return false;
  }

  return true;
}

/** Dolby Vision base layers that are PQ (1, 6) or HLG (4) by definition. */
const HDR_DOLBY_VISION_BASE_LAYERS = [1, 4, 6];

const UNKNOWN_TRANSFERS = ["unknown", "unspecified", "reserved"];

/** Without a stored transfer, an HDR Dolby Vision base layer counts. */
export function isHdrTransfer(video: HevcCopyVideoInfo): boolean {
  const transfer = unwrapNormalizedString(video.color_transfer);
  if (transfer !== undefined && !UNKNOWN_TRANSFERS.includes(transfer)) {
    return HDR_TRANSFERS.includes(transfer);
  }
  const baseLayer = unwrapInt(video.dv_bl_signal_compatibility_id);
  return baseLayer !== null && HDR_DOLBY_VISION_BASE_LAYERS.includes(baseLayer);
}

export function remuxCopiesHevc(
  video: HevcCopyVideoInfo,
  capability: HevcCopyCapability,
): boolean {
  if (!capability.decodesHevc || !isRemuxSafeHevc(video)) return false;
  return !isHdrTransfer(video) || capability.hdrDisplay;
}
