import {
  BITMAP_SUBTITLE_CODECS,
  ISO_639_2_TO_1,
  STREAM_MODES,
  SUBTITLE_OFF_VALUE,
} from "@/lib/constants";
import {
  buildDirectPlayTypeString,
  createCanPlayProbe,
  type CanPlayProbe,
} from "@/lib/direct-play-probe";
import { formatLanguageName } from "@/lib/format";
import {
  detectHevcCopyCapability,
  INTERLACED_FIELD_ORDERS,
  NO_HEVC_COPY,
  remuxCopiesHevc,
  type HevcCopyCapability,
  type HevcCopyVideoInfo,
} from "@/lib/hevc-copy";
import {
  unwrapInt,
  unwrapNormalizedString,
  unwrapStringOrUndefined,
} from "@/lib/nullable";
import { recommendedProfileId } from "@/lib/playback-recommendation";
import type {
  PlaybackAudioStreamType,
  PlaybackSubtitleType,
  PlaybackVideoStreamType,
} from "@/types/playback";
import type {
  DevicePlaybackPreferences,
  PlaybackSettings,
  StreamModeId,
} from "@/types/playback";
import type {
  PlaybackProfileType,
  PlaybackSettingsType,
} from "@/types/settings";

/** Blank or unparseable is null, so a half-typed number never commits. */
export function parseMbpsInput(value: string): number | null {
  const trimmed = value.trim();
  if (trimmed === "") return null;
  const parsed = Number.parseFloat(trimmed);
  return Number.isFinite(parsed) ? parsed : null;
}

type PlaybackModeOption = {
  id: StreamModeId;
};

/** Travel together: the device half alone disables the speed recommendation. */
export type PlaybackDefaultsInput = DevicePlaybackPreferences & {
  profiles: readonly PlaybackProfileType[];
  serverUploadMbps: number | null;
};

export function playbackDefaultsInput(
  device: DevicePlaybackPreferences,
  server: PlaybackSettingsType | null | undefined,
): PlaybackDefaultsInput {
  return {
    ...device,
    profiles: server?.profiles ?? [],
    serverUploadMbps: server?.server_upload_mbps ?? null,
  };
}

type PlaybackSettingsInput = Omit<PlaybackSettings, "subtitleTrack"> & {
  subtitleTrack?: number | null;
};

const BROWSER_COMPATIBLE_VIDEO_CODECS = ["h264", "h.264", "avc", "avc1"];
const BROWSER_COMPATIBLE_AUDIO_CODECS = ["aac", "mp3", "opus", "vorbis", "flac"];
/**
 * MP4 only: Chrome and Firefox stall silently on Matroska in <video> with no
 * MediaError, so do NOT add video/x-matroska (docs/ffmpeg.md).
 */
const BROWSER_COMPATIBLE_MIME_TYPES = ["video/mp4"];

const HLS_MSE_PROBE_TYPE = 'video/mp4; codecs="avc1.42E01E,mp4a.40.2"';

type NativeHlsEnvironment = {
  canPlayType: (type: string) => string;
  mediaSource: Pick<typeof MediaSource, "isTypeSupported"> | undefined;
};

/**
 * Chrome also reports native HLS (since ~v141), which would bypass every
 * hls.js recovery rule. Only classic `MediaSource` counts, so iPhone Safari
 * (ManagedMediaSource only) keeps its native engine.
 */
export function shouldPreferNativeHls({
  canPlayType,
  mediaSource,
}: NativeHlsEnvironment): boolean {
  const reportsNativeHls =
    canPlayType("application/vnd.apple.mpegurl") !== "" ||
    canPlayType("application/x-mpegURL") !== "";
  if (!reportsNativeHls) return false;
  return !mediaSource?.isTypeSupported(HLS_MSE_PROBE_TYPE);
}

export const prefersNativeHLS = (() => {
  if (typeof document === "undefined") return false;
  const v = document.createElement("video");
  return shouldPreferNativeHls({
    canPlayType: (type) => v.canPlayType(type),
    mediaSource: typeof MediaSource === "undefined" ? undefined : MediaSource,
  });
})();

export const browserHevcCopy: HevcCopyCapability = (() => {
  if (typeof document === "undefined") return NO_HEVC_COPY;
  const v = document.createElement("video");
  return detectHevcCopyCapability({
    nativeHls: prefersNativeHLS,
    canPlayType: (type) => v.canPlayType(type),
    mediaSource: typeof MediaSource === "undefined" ? undefined : MediaSource,
    matchesMedia:
      typeof window.matchMedia === "function"
        ? (query) => window.matchMedia(query).matches
        : undefined,
  });
})();

const DIRECT_PLAY_AUDIO_TRACK = 0;

const DEFAULT_PLAYBACK_SETTINGS: PlaybackSettings = {
  mode: "direct",
  audioTrack: DIRECT_PLAY_AUDIO_TRACK,
  subtitleTrack: null,
};

const COVER_ART_CODECS = ["mjpeg", "png", "gif", "bmp"];

/** Skips embedded cover art (mjpeg/png/gif/bmp). */
export function getPrimaryVideoStream(
  streams: PlaybackVideoStreamType[] | undefined,
): PlaybackVideoStreamType | undefined {
  if (!streams || streams.length === 0) return undefined;
  const primary = streams.find(
    (s) => !COVER_ART_CODECS.includes(s.codec.toLowerCase()),
  );
  return primary ?? streams[0];
}

function isVideoDirectPlayable(codec: string): boolean {
  return BROWSER_COMPATIBLE_VIDEO_CODECS.includes(codec.toLowerCase());
}

function isAudioDirectPlayable(codec: string | undefined): boolean {
  if (!codec) return true;
  return BROWSER_COMPATIBLE_AUDIO_CODECS.includes(codec.toLowerCase());
}

function isContainerDirectPlayable(mimeType: string): boolean {
  return BROWSER_COMPATIBLE_MIME_TYPES.includes(mimeType.toLowerCase());
}

export type DirectPlayVideoInfo = Pick<
  PlaybackVideoStreamType,
  | "codec"
  | "codec_profile"
  | "codec_level"
  | "height"
  | "bit_depth"
  | "pixel_format"
  | "field_order"
> &
  HevcCopyVideoInfo;

const NON_BROWSER_H264_PROFILE_MARKERS = ["10", "4:2:2", "422", "4:4:4", "444"];
/**
 * An allowlist: substring markers misread `nv12` and `yuv410p`. Keep in sync
 * with browserSafeH264PixelFormats (server/cmd/api/hls_decision.go).
 */
const BROWSER_SAFE_H264_PIXEL_FORMATS = [
  "yuv420p",
  "yuvj420p",
  "nv12",
  "nv21",
];

/**
 * Mirrors isBrowserSafeH264RemuxCandidate (server/cmd/api/hls_decision.go).
 * Kept though the probe usually catches these: the watch-room server cannot
 * probe.
 */
function isBrowserSafeH264(video: DirectPlayVideoInfo): boolean {
  const bitDepth = unwrapInt(video.bit_depth);
  if (bitDepth !== null && bitDepth > 8) return false;

  const pixelFormat = unwrapNormalizedString(video.pixel_format);
  if (pixelFormat && !BROWSER_SAFE_H264_PIXEL_FORMATS.includes(pixelFormat)) {
    return false;
  }

  const profile = unwrapNormalizedString(video.codec_profile);
  if (
    profile &&
    NON_BROWSER_H264_PROFILE_MARKERS.some((m) => profile.includes(m))
  ) {
    return false;
  }

  // Browsers do not deinterlace; only the transcode applies yadif.
  const fieldOrder = unwrapNormalizedString(video.field_order);
  if (fieldOrder && INTERLACED_FIELD_ORDERS.includes(fieldOrder)) {
    return false;
  }

  return true;
}

export type DirectPlayAudioInfo = Pick<
  PlaybackAudioStreamType,
  "codec" | "codec_profile" | "is_default"
>;

/**
 * Refuse on ambiguity, not absence: without `default` flags browsers play the
 * first stream. Mirrors directPlayAudioSelectionUnambiguous
 * (watch_room_handler.go); keep them in sync.
 */
export function directPlayAudioSelectionEligible(
  audioStreams: Pick<PlaybackAudioStreamType, "is_default">[],
): boolean {
  if (audioStreams.length <= 1) return true;
  const defaultCount = audioStreams.filter((s) => s.is_default).length;
  if (defaultCount === 0) return true;
  return defaultCount === 1 && audioStreams[0].is_default;
}

type AvailableModesArgs = {
  /** Absent once streams loaded: no playable video, so direct/remux refused. */
  video?: DirectPlayVideoInfo;
  videoStreamsLoaded: boolean;
  /** In `stream_index` order; direct play decodes only the first. */
  audioStreams?: DirectPlayAudioInfo[];
  mimeType?: string;
  /** Software encoding is capped at 1080p; absent while settings load. */
  maxTranscodeHeight?: number;
  canPlay?: CanPlayProbe;
  /** A watch room passes `NO_HEVC_COPY`: the server never copies HEVC there. */
  hevcCopy?: HevcCopyCapability;
};

const defaultCanPlayProbe = createCanPlayProbe();

/**
 * `resolveModeForAudioTrack` relies on remux being available whenever direct
 * is: direct needs video, audio and container, remux only the video.
 */
export function getAvailableModes(args: AvailableModesArgs) {
  const { video, audioStreams, mimeType } = args;
  const sourceHeight = video?.height ?? 0;

  const availableModes = STREAM_MODES.filter((m) => {
    if (m.type === "direct") {
      if (!video) return !args.videoStreamsLoaded;
      const staticRulesPass =
        isVideoDirectPlayable(video.codec) &&
        isBrowserSafeH264(video) &&
        isAudioDirectPlayable(audioStreams?.[0]?.codec) &&
        isContainerDirectPlayable(mimeType ?? "") &&
        directPlayAudioSelectionEligible(audioStreams ?? []);
      if (!staticRulesPass) return false;
      // The probe may only narrow, never widen: the watch-room server enforces
      // direct ⊂ remux from the static rules alone. Keep this an AND.
      const canPlay = args.canPlay ?? defaultCanPlayProbe;
      const typeString = buildDirectPlayTypeString(video, audioStreams?.[0]);
      return canPlay(typeString) !== "";
    }
    if (m.type === "remux") {
      if (!video) return !args.videoStreamsLoaded;
      // The server refuses to copy 10-bit, 4:2:2 and 4:4:4 H.264, so remux
      // takes the same rules (and keeps direct ⊂ remux). HEVC only if declared.
      return (
        copiesH264(video) ||
        remuxCopiesHevc(video, args.hevcCopy ?? browserHevcCopy)
      );
    }
    const withinServerCap =
      args.maxTranscodeHeight === undefined ||
      m.maxHeight <= args.maxTranscodeHeight;
    return sourceHeight > 0 && m.maxHeight <= sourceHeight && withinServerCap;
  });

  // Even below every tier, the lowest one stays when nothing else plays it or
  // its only copy is HEVC, so a failed decode has a transcode to fall back to.
  if (
    !video ||
    copiesH264(video) ||
    availableModes.some((m) => m.type === "transcode")
  ) {
    return availableModes;
  }

  const fallbackMode = STREAM_MODES.find((mode) => mode.id === "720p_3mbps");
  return fallbackMode ? [...availableModes, fallbackMode] : availableModes;
}

function copiesH264(video: DirectPlayVideoInfo): boolean {
  return isVideoDirectPlayable(video.codec) && isBrowserSafeH264(video);
}

/**
 * `video_codecs=hevc` only for a remux this browser can take as a copy;
 * transcodes never carry it, so they keep their session key.
 */
export function hlsVideoCodecsFor(
  mode: StreamModeId,
  video: DirectPlayVideoInfo | undefined,
  hevcCopy: HevcCopyCapability = browserHevcCopy,
): "hevc" | undefined {
  if (mode !== "remux" || !video) return undefined;
  return remuxCopiesHevc(video, hevcCopy) ? "hevc" : undefined;
}

/**
 * Direct play always decodes the first audio track, so another choice
 * upgrades to remux. Safe unconditionally (see `getAvailableModes`).
 */
export function resolveModeForAudioTrack(
  mode: StreamModeId,
  audioTrack: number,
): StreamModeId {
  if (mode === "direct" && audioTrack !== DIRECT_PLAY_AUDIO_TRACK) {
    return "remux";
  }
  return mode;
}

export function resolveAudioTrackForMode(
  mode: StreamModeId,
  audioTrack: number,
): number {
  if (mode === "direct") return DIRECT_PLAY_AUDIO_TRACK;
  return audioTrack;
}

export function normalizeLang(raw: string | undefined): string | undefined {
  const lower = raw?.trim().toLowerCase();
  if (!lower) return undefined;
  if (lower.length === 2) return lower;
  if (lower.length === 3) return ISO_639_2_TO_1[lower];
  return undefined;
}

export function getDefaultPlaybackSettings(
  availableModes: readonly PlaybackModeOption[],
  userPrefs?: PlaybackDefaultsInput | null,
  audioStreams?: PlaybackAudioStreamType[],
  subtitleStreams?: PlaybackSubtitleType[],
): PlaybackSettings {
  const fallbackMode =
    availableModes[0]?.id ?? DEFAULT_PLAYBACK_SETTINGS.mode;

  const isInAvailableModes = (id: string) =>
    availableModes.some((m) => m.id === id);

  let mode: StreamModeId = fallbackMode;
  if (userPrefs) {
    if (
      userPrefs.preferredProfile &&
      isInAvailableModes(userPrefs.preferredProfile)
    ) {
      mode = userPrefs.preferredProfile as StreamModeId;
    } else if (userPrefs.downloadMbps != null) {
      const recommended = recommendedProfileId(
        userPrefs.profiles,
        userPrefs.downloadMbps,
        userPrefs.serverUploadMbps,
      );
      if (recommended && isInAvailableModes(recommended)) {
        mode = recommended as StreamModeId;
      }
    }
  }

  let audioTrack = 0;
  const preferredAudio = normalizeLang(
    userPrefs?.preferredAudioLanguage ?? undefined,
  );
  if (preferredAudio && audioStreams && audioStreams.length > 0) {
    const matchIndex = audioStreams.findIndex(
      (s) =>
        normalizeLang(unwrapStringOrUndefined(s.language)) === preferredAudio,
    );
    if (matchIndex >= 0) audioTrack = matchIndex;
  }

  let subtitleTrack: number | null = null;
  const preferredSubtitle = userPrefs?.preferredSubtitleLanguage ?? null;
  if (preferredSubtitle && preferredSubtitle !== SUBTITLE_OFF_VALUE) {
    const normalized = normalizeLang(preferredSubtitle);
    if (normalized && subtitleStreams && subtitleStreams.length > 0) {
      const matchIndex = subtitleStreams.findIndex(
        (s) =>
          !isBitmapSubtitleCodec(s.codec) &&
          normalizeLang(unwrapStringOrUndefined(s.language)) === normalized,
      );
      if (matchIndex >= 0) subtitleTrack = matchIndex;
    }
  }

  return {
    mode: resolveModeForAudioTrack(mode, audioTrack),
    audioTrack,
    subtitleTrack,
  };
}

export function resolvePlaybackSettings(
  settings: PlaybackSettingsInput | null | undefined,
  availableModes: readonly PlaybackModeOption[],
  audioStreams: PlaybackAudioStreamType[] | undefined,
  subtitleStreams: PlaybackSubtitleType[] | undefined,
  userPrefs?: PlaybackDefaultsInput | null,
): PlaybackSettings {
  const defaults = getDefaultPlaybackSettings(
    availableModes,
    userPrefs,
    audioStreams,
    subtitleStreams,
  );
  if (!settings) return defaults;

  const resolvedMode = availableModes.some((mode) => mode.id === settings.mode)
    ? settings.mode
    : defaults.mode;

  const audioStreamCount = audioStreams?.length ?? 0;
  const resolvedAudioTrack =
    audioStreamCount > 0 &&
    Number.isInteger(settings.audioTrack) &&
    settings.audioTrack >= 0 &&
    settings.audioTrack < audioStreamCount
      ? settings.audioTrack
      : defaults.audioTrack;

  const subtitleStreamCount = subtitleStreams?.length ?? 0;
  let resolvedSubtitleTrack = defaults.subtitleTrack;
  if (settings.subtitleTrack === null) {
    resolvedSubtitleTrack = null;
  } else if (
    settings.subtitleTrack !== undefined &&
    Number.isInteger(settings.subtitleTrack) &&
    settings.subtitleTrack >= 0 &&
    settings.subtitleTrack < subtitleStreamCount &&
    !isBitmapSubtitleCodec(
      subtitleStreams?.[settings.subtitleTrack]?.codec ?? "",
    )
  ) {
    resolvedSubtitleTrack = settings.subtitleTrack;
  }

  return {
    mode: resolveModeForAudioTrack(resolvedMode, resolvedAudioTrack),
    audioTrack: resolvedAudioTrack,
    subtitleTrack: resolvedSubtitleTrack,
  };
}

export function describePlaybackChannelLayout(
  channelLayout: string | undefined,
  channels: number,
): string {
  const l = channelLayout?.toLowerCase() ?? "";
  if (l.includes("mono") || channels === 1) return "Mono";
  if (l.includes("stereo") || channels === 2) return "Stereo";
  if (l.includes("5.1")) return "5.1 surround";
  if (l.includes("7.1")) return "7.1 surround";
  if (l.includes("quad") || l.includes("4.0")) return "Quad";
  if (channels >= 6) return "Surround";
  return `${channels} channels`;
}

export function formatPlaybackAudioLabel(
  stream: PlaybackAudioStreamType,
  index: number,
): string {
  const langRaw = unwrapStringOrUndefined(stream.language);
  const langName = formatLanguageName(langRaw);
  const channels = describePlaybackChannelLayout(
    unwrapStringOrUndefined(stream.channel_layout),
    stream.channels,
  );
  if (langName) {
    return `${langName} · ${channels}`;
  }
  return `Track ${index + 1} · ${channels}`;
}

export function streamModeLabel(mode: string): string {
  return STREAM_MODES.find(m => m.id === mode)?.label ?? mode;
}

/** Direct play's audible stream is always ordinal 0, so it can be named. */
export function directPlayModeLabel(
  audioStreams: PlaybackAudioStreamType[] | undefined,
): string {
  const fallback = streamModeLabel("direct");
  const langName = formatLanguageName(
    unwrapStringOrUndefined(audioStreams?.[0]?.language),
  );
  if (!langName) return fallback;
  const base = fallback.split(" — ")[0];
  return `${base} — ${langName} audio`;
}

export function playbackModeLabel(
  mode: StreamModeId,
  audioStreams: PlaybackAudioStreamType[] | undefined,
): string {
  return mode === "direct"
    ? directPlayModeLabel(audioStreams)
    : streamModeLabel(mode);
}

/**
 * The remux safety gate can fall back to a transcode after the URL is fixed,
 * so the badge must describe the profile the server reports.
 */
export function effectiveModeLabel(
  requestedMode: StreamModeId,
  effectiveProfile: string | null,
): string {
  const requestedLabel = streamModeLabel(requestedMode);

  if (!effectiveProfile || effectiveProfile === requestedMode) {
    return requestedLabel;
  }

  const effectiveLabel = STREAM_MODES.find(
    m => m.id === effectiveProfile,
  )?.label;
  if (!effectiveLabel) return requestedLabel;

  if (requestedMode === "remux") {
    return `${effectiveLabel} — remux unavailable`;
  }

  return effectiveLabel;
}

export function describePlaybackExperience(
  mode: StreamModeId,
  audioStream: PlaybackAudioStreamType | undefined,
  audioTrackIndex: number,
): string {
  const entry = STREAM_MODES.find(m => m.id === mode);
  const modeType = entry?.type ?? "transcode";

  let videoPart: string;
  if (modeType === "direct") {
    videoPart =
      "Your movie plays directly in the browser with no conversion—the best option when your file already matches what the browser can play.";
  } else if (modeType === "remux") {
    videoPart =
      "The picture stays the same; the soundtrack is adjusted so playback works reliably in your browser.";
  } else {
    const label = entry?.label ?? "your selected quality";
    videoPart = `Video is converted and streamed for smooth playback (${label}). A steady internet connection helps.`;
  }

  const audioPart = audioStream
    ? ` You'll hear: ${formatPlaybackAudioLabel(audioStream, audioTrackIndex)}.`
    : " Default audio is used.";

  return videoPart + audioPart;
}

export function isBitmapSubtitleCodec(codec: string): boolean {
  return (BITMAP_SUBTITLE_CODECS as readonly string[]).includes(
    codec.toLowerCase(),
  );
}

export function formatSubtitleLabel(
  subtitle: PlaybackSubtitleType,
  index: number,
): string {
  const lang = formatLanguageName(unwrapStringOrUndefined(subtitle.language));
  const title = unwrapStringOrUndefined(subtitle.title);

  const parts: string[] = [];
  if (lang) parts.push(lang);
  if (title && title !== lang) parts.push(title);
  if (subtitle.is_forced) parts.push("Forced");
  if (subtitle.is_default) parts.push("Default");

  if (parts.length > 0) return parts.join(" · ");
  return `Track ${index + 1}`;
}
