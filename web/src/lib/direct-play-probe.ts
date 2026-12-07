import { unwrapInt, unwrapNormalizedString } from "@/lib/nullable";
import type {
  PlaybackAudioStreamType,
  PlaybackVideoStreamType,
} from "@/types/playback";

export type CanPlayProbe = (typeString: string) => string;

/**
 * ffprobe does not expose constraint bits, so each entry uses the convention
 * muxers and browsers agree on.
 */
const H264_PROFILE_PREFIXES: Record<string, string> = {
  "constrained baseline": "4240",
  baseline: "42E0",
  main: "4D40",
  extended: "5800",
  high: "6400",
  "high 10": "6E00",
  "high 10 intra": "6E10",
  "high 4:2:2": "7A00",
  "high 4:2:2 intra": "7A10",
  "high 4:4:4 predictive": "F400",
};

const AAC_PROFILE_CODECS: Record<string, string> = {
  lc: "mp4a.40.2",
  "he-aac": "mp4a.40.5",
  "he-aacv2": "mp4a.40.29",
};

type ProbeVideoInfo = Pick<PlaybackVideoStreamType, "codec_profile" | "codec_level">;
type ProbeAudioInfo = Pick<PlaybackAudioStreamType, "codec" | "codec_profile">;

function audioCodecString(audio: ProbeAudioInfo | undefined): string | undefined {
  // Browsers answer mp3/flac/opus inside video/mp4 inconsistently; the static
  // audio allowlist governs those.
  if (audio?.codec.toLowerCase() !== "aac") return undefined;

  const profile = unwrapNormalizedString(audio.codec_profile);
  if (!profile) return AAC_PROFILE_CODECS.lc;
  return AAC_PROFILE_CODECS[profile] ?? AAC_PROFILE_CODECS.lc;
}

/**
 * Never guess a profile: low would widen eligibility, high would refuse valid
 * files. With no usable profile or level this returns the bare `video/mp4`.
 */
export function buildDirectPlayTypeString(
  video: ProbeVideoInfo,
  audio?: ProbeAudioInfo,
): string {
  const profile = unwrapNormalizedString(video.codec_profile);
  const prefix = profile ? H264_PROFILE_PREFIXES[profile] : undefined;
  const level = unwrapInt(video.codec_level);
  const levelUsable = level != null && level > 0 && level <= 255;
  if (!prefix || !levelUsable) return "video/mp4";

  const levelHex = level.toString(16).padStart(2, "0").toUpperCase();
  const codecs = [`avc1.${prefix}${levelHex}`];
  const audioCodec = audioCodecString(audio);
  if (audioCodec) codecs.push(audioCodec);
  return `video/mp4; codecs="${codecs.join(", ")}"`;
}

/**
 * Without a DOM it reports "maybe": it must not refuse, and the static rules
 * still apply.
 */
export function createCanPlayProbe(
  createElement: () => Pick<HTMLVideoElement, "canPlayType"> | null = () =>
    typeof document === "undefined" ? null : document.createElement("video"),
): CanPlayProbe {
  let element: Pick<HTMLVideoElement, "canPlayType"> | null | undefined;
  return (typeString) => {
    if (element === undefined) {
      element = createElement();
    }
    if (element === null) return "maybe";
    return element.canPlayType(typeString);
  };
}
