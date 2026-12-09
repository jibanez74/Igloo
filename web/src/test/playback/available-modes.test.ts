import { describe, it, expect, vi } from "vitest";
import {
  directPlayAudioSelectionEligible,
  directPlayModeLabel,
  getAvailableModes,
} from "@/lib/playback";
import type { DirectPlayAudioInfo, DirectPlayVideoInfo } from "@/lib/playback";
import type { CanPlayProbe } from "@/lib/direct-play-probe";
import { NO_HEVC_COPY } from "@/lib/hevc-copy";
import type { AudioStreamType } from "@/types/movies";
import { nullableInt64, nullableString } from "../helpers/fixtures";

const nullString = nullableString();
const nullInt = nullableInt64();

const h264Video = (
  overrides: Partial<DirectPlayVideoInfo> = {},
): DirectPlayVideoInfo => ({
  codec: "h264",
  codec_profile: { String: "High", Valid: true },
  codec_level: { Int64: 41, Valid: true },
  height: 1080,
  bit_depth: { Int64: 8, Valid: true },
  pixel_format: { String: "yuv420p", Valid: true },
  field_order: nullString,
  ...overrides,
});

const aacAudio = (
  overrides: Partial<DirectPlayAudioInfo> = {},
): DirectPlayAudioInfo => ({
  codec: "aac",
  codec_profile: { String: "LC", Valid: true },
  is_default: false,
  ...overrides,
});

const modeIds = (modes: ReturnType<typeof getAvailableModes>) =>
  modes.map((m) => m.id);

// The mode ids for an eligible MP4 (8-bit H.264 with one AAC track), with
// `overrides` applied.
const modesFor = (overrides: Partial<Parameters<typeof getAvailableModes>[0]> = {}) =>
  modeIds(
    getAvailableModes({
      videoStreamsLoaded: true,
      video: h264Video(),
      audioStreams: [aacAudio()],
      mimeType: "video/mp4",
      ...overrides,
    }),
  );

const withProbe = (canPlay: CanPlayProbe) => ({
  capabilities: { canPlay, hevcCopy: NO_HEVC_COPY },
});

describe("getAvailableModes container gate", () => {
  it("offers direct play for an eligible MP4 source", () => {
    const ids = modesFor();
    // The direct ⊂ remux invariant that resolveModeForAudioTrack relies on.
    expect(ids).toContain("direct");
    expect(ids).toContain("remux");
  });

  // MKV must never be offered for direct play: Chrome and Firefox stall
  // silently at 0ms with no MediaError. video/webm and video/ogg
  // are unreachable dead values and must stay refused too.
  it.each([
    "video/x-matroska",
    "video/webm",
    "video/ogg",
    "application/octet-stream",
  ])("refuses direct play for %s while keeping remux", (mimeType) => {
    const ids = modesFor({ mimeType });
    expect(ids).not.toContain("direct");
    expect(ids).toContain("remux");
  });
});

describe("direct-play audio ambiguity gate", () => {
  // Refuse on ambiguity, not on absence.
  it.each([
    ["single stream", [false], true],
    ["single default-flagged stream", [true], true],
    // No flags at all: browsers follow track order, so stream 0 plays.
    ["multiple streams, no defaults", [false, false, false], true],
    ["multiple streams, single default on stream 0", [true, false], true],
    // The container says a later stream is the one that plays.
    ["single default on a non-zero index", [false, true], false],
    // More than one default is browser-defined behaviour.
    ["multiple defaults", [true, true], false],
  ])("%s → eligible=%s", (_name, defaults, wantEligible) => {
    const streams = defaults.map((is_default) => ({ is_default }));
    expect(directPlayAudioSelectionEligible(streams)).toBe(wantEligible);
  });

  // AAC commentary first, the flagged main track second — the codec
  // gate alone would pass (stream 0 is AAC), the ambiguity gate must refuse.
  it("refuses direct play when the default disposition is not on stream 0", () => {
    const ids = modesFor({
      audioStreams: [
        aacAudio({ is_default: false }),
        aacAudio({ is_default: true }),
      ],
    });
    expect(ids).not.toContain("direct");
    expect(ids).toContain("remux");
  });

  it("keeps direct play for multiple streams when stream 0 is the single default", () => {
    const ids = modesFor({
      audioStreams: [
        aacAudio({ is_default: true }),
        aacAudio({ is_default: false }),
      ],
    });
    expect(ids).toContain("direct");
  });

  it("keeps direct play for multiple streams with no default flags", () => {
    const ids = modesFor({ audioStreams: [aacAudio(), aacAudio(), aacAudio()] });
    expect(ids).toContain("direct");
  });
});

describe("browser-safe H.264 gate", () => {
  // Browsers cannot decode 10-bit / 4:2:2 / 4:4:4 H.264;
  // these must fall to the HLS path even though the codec name passes.
  it.each([
    ["High 10 profile", { codec_profile: { String: "High 10", Valid: true } }],
    [
      "High 4:2:2 profile",
      { codec_profile: { String: "High 4:2:2", Valid: true } },
    ],
    [
      "High 4:4:4 Predictive profile",
      { codec_profile: { String: "High 4:4:4 Predictive", Valid: true } },
    ],
    ["10-bit depth alone", { bit_depth: { Int64: 10, Valid: true } }],
    [
      "10-bit pixel format alone",
      { pixel_format: { String: "yuv420p10le", Valid: true } },
    ],
    [
      "4:2:2 pixel format alone",
      { pixel_format: { String: "yuv422p", Valid: true } },
    ],
    [
      "4:4:4 pixel format alone",
      { pixel_format: { String: "yuv444p", Valid: true } },
    ],
  ])(
    "refuses both direct play and remux for %s",
    (_name, overrides) => {
      const ids = modesFor({ video: h264Video(overrides) });
      expect(ids).not.toContain("direct");
      // Remux copies the stream untouched, so the server refuses these for the
      // same reason and transcodes; offering remux would advertise a mode that
      // never runs, with the badge reporting a stream copy during a transcode.
      expect(ids).not.toContain("remux");
      // A transcode path must still be offered, or the file becomes unplayable.
      expect(ids.length).toBeGreaterThan(0);
    },
  );

  // "nv12" and "yuv410p" contain "12"/"10": a substring match on bit-depth
  // markers would refuse files browsers decode fine.
  it.each(["yuv420p", "yuvj420p", "nv12", "nv21"])(
    "keeps direct play for the 8-bit 4:2:0 pixel format %s",
    pixelFormat => {
      const ids = modesFor({
        video: h264Video({
          pixel_format: { String: pixelFormat, Valid: true },
        }),
      });
      expect(ids).toContain("direct");
    },
  );

  // Browsers do not deinterlace, so both copy modes must refuse interlaced
  // sources; only a transcode (which applies yadif server-side) can play them.
  // Mirrors the server's isBrowserSafeH264RemuxCandidate rule.
  it.each(["tt", "bb", "tb", "bt"])(
    "refuses direct play and remux for interlaced field_order %s",
    fieldOrder => {
      const ids = modesFor({
        video: h264Video({
          field_order: { String: fieldOrder, Valid: true },
        }),
      });
      expect(ids).not.toContain("direct");
      expect(ids).not.toContain("remux");
      expect(ids.length).toBeGreaterThan(0);
    },
  );

  it("keeps both copy modes for progressive field_order", () => {
    const ids = modesFor({
      video: h264Video({
        field_order: { String: "progressive", Valid: true },
      }),
    });
    expect(ids).toContain("direct");
    expect(ids).toContain("remux");
  });

  it("does not consult the probe when the static rules refuse", () => {
    const canPlay = vi.fn().mockReturnValue("probably");
    modesFor({
      video: h264Video({ bit_depth: { Int64: 10, Valid: true } }),
      ...withProbe(canPlay),
    });
    expect(canPlay).not.toHaveBeenCalled();
  });
});

describe("low-resolution transcode fallback", () => {
  it.each([
    [
      "unsafe H.264",
      h264Video({
        height: 480,
        bit_depth: { Int64: 10, Valid: true },
      }),
    ],
    ["non-H.264 below 720p", h264Video({ codec: "hevc", height: 480 })],
    ["unknown-height video", h264Video({ codec: "hevc", height: 0 })],
  ])("offers only 720p when %s otherwise has no mode", (_case, video) => {
    const ids = modesFor({ video, mimeType: "video/x-matroska" });

    expect(ids).toEqual(["720p_3mbps"]);
  });

  it("keeps a confirmed video-less movie unavailable", () => {
    // No video key at all, as the technical details send it.
    const ids = modeIds(
      getAvailableModes({
        videoStreamsLoaded: true,
        audioStreams: [aacAudio()],
        mimeType: "video/mp4",
      }),
    );

    expect(ids).toEqual([]);
  });

  it("does not add or reorder modes when normal filtering found valid options", () => {
    const ids = modesFor();

    expect(ids).toEqual([
      "direct",
      "remux",
      "1080p_8mbps",
      "1080p_6mbps",
      "1080p_4mbps",
      "720p_3mbps",
    ]);
  });
});

describe("directPlayModeLabel", () => {
  const audioStream = (language: string | null): AudioStreamType => ({
    id: 1,
    movie_id: 1,
    stream_index: 1,
    codec: "aac",
    codec_profile: nullString,
    bit_rate: 128000,
    sample_rate: nullInt,
    channels: 2,
    channel_layout: { String: "stereo", Valid: true },
    language:
      language === null
        ? { String: "", Valid: false }
        : { String: language, Valid: true },
    title: { String: "", Valid: false },
    is_default: false,
  });

  // When direct play is active the audible stream is always
  // ordinal 0, so the badge can name its language with certainty.
  it("names the first stream's language", () => {
    expect(directPlayModeLabel([audioStream("eng")])).toBe(
      "Original file — English audio",
    );
  });

  it("falls back to the generic label when the language is unknown", () => {
    expect(directPlayModeLabel([audioStream(null)])).toBe(
      "Original file — plays as-is",
    );
  });

  it("falls back to the generic label with no audio streams", () => {
    expect(directPlayModeLabel([])).toBe("Original file — plays as-is");
    expect(directPlayModeLabel(undefined)).toBe("Original file — plays as-is");
  });
});

describe("getAvailableModes canPlayType gate", () => {
  it("asks the probe with the full RFC 6381 type string", () => {
    const canPlay = vi.fn().mockReturnValue("probably");
    modesFor(withProbe(canPlay));
    expect(canPlay).toHaveBeenCalledWith(
      'video/mp4; codecs="avc1.640029, mp4a.40.2"',
    );
  });

  it("removes only direct when the probe refuses a statically eligible file", () => {
    const ids = modesFor(withProbe(() => ""));
    expect(ids).not.toContain("direct");
    expect(ids).toContain("remux");
  });

  it("never lets the probe widen eligibility past the static rules", () => {
    const canPlay = vi.fn().mockReturnValue("probably");
    const ids = modesFor({ mimeType: "video/x-matroska", ...withProbe(canPlay) });
    expect(ids).not.toContain("direct");
    expect(canPlay).not.toHaveBeenCalled();
  });

  it("treats a 'maybe' answer as playable", () => {
    const ids = modesFor({
      video: h264Video({ codec_profile: nullString, codec_level: nullInt }),
      ...withProbe((typeString) => (typeString === "video/mp4" ? "maybe" : "")),
    });
    expect(ids).toContain("direct");
  });
});

describe("getAvailableModes server transcode cap", () => {
  const hevc4kModes = (maxTranscodeHeight?: number) =>
    modesFor({
      video: h264Video({ codec: "hevc", height: 2160 }),
      mimeType: "video/x-matroska",
      maxTranscodeHeight,
    });

  it.each([
    ["the server reports no cap yet", undefined],
    ["the cap allows 2160p", 2160],
  ])("offers the full ladder when %s", (_, maxTranscodeHeight) => {
    expect(hevc4kModes(maxTranscodeHeight)).toEqual([
      "2160p_16mbps",
      "1080p_8mbps",
      "1080p_6mbps",
      "1080p_4mbps",
      "720p_3mbps",
    ]);
  });

  it("hides modes above the server's max transcode height", () => {
    expect(hevc4kModes(1080)).toEqual([
      "1080p_8mbps",
      "1080p_6mbps",
      "1080p_4mbps",
      "720p_3mbps",
    ]);
  });

  it("never caps direct play or remux", () => {
    const ids = modesFor({ maxTranscodeHeight: 720, ...withProbe(() => "probably") });
    expect(ids).toEqual(["direct", "remux", "720p_3mbps"]);
  });
});
