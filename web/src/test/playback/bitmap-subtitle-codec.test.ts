import { describe, expect, it } from "vitest";
import {
  isBitmapSubtitleCodec,
  isUndecodableSubtitleCodec,
  isUnplayableSubtitleCodec,
} from "@/lib/playback";

describe("isBitmapSubtitleCodec", () => {
  // The server's WebVTT route refuses every one of these with a 415.
  it.each(["hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "xsub"])(
    "treats %s as a bitmap codec",
    (codec) => {
      expect(isBitmapSubtitleCodec(codec)).toBe(true);
    },
  );

  it("ignores case and surrounding whitespace", () => {
    expect(isBitmapSubtitleCodec("XSUB")).toBe(true);
    expect(isBitmapSubtitleCodec(" HDMV_PGS_SUBTITLE ")).toBe(true);
    expect(isBitmapSubtitleCodec("HDMV_PGS_SUBTITLE")).toBe(true);
  });

  it.each(["subrip", "ass", "mov_text", "webvtt", ""])(
    "treats %j as a text codec",
    (codec) => {
      expect(isBitmapSubtitleCodec(codec)).toBe(false);
    },
  );
});

describe("isUndecodableSubtitleCodec", () => {
  // Igloo's FFmpeg has no decoder for these; both subtitle routes answer 415.
  it.each(["hdmv_text_subtitle", "dvb_teletext", "arib_caption", "DVB_TELETEXT", " DVB_Teletext "])(
    "treats %s as a codec the server cannot decode",
    (codec) => {
      expect(isUndecodableSubtitleCodec(codec)).toBe(true);
      expect(isBitmapSubtitleCodec(codec)).toBe(false);
    },
  );

  it.each(["subrip", "ass", "mov_text", "webvtt", "text", "hdmv_pgs_subtitle", ""])(
    "treats %j as a codec the server can decode or draw",
    (codec) => {
      expect(isUndecodableSubtitleCodec(codec)).toBe(false);
    },
  );
});

describe("isUnplayableSubtitleCodec", () => {
  it.each(["hdmv_pgs_subtitle", "xsub", "hdmv_text_subtitle", "arib_caption"])(
    "has no cues to show for %s",
    (codec) => {
      expect(isUnplayableSubtitleCodec(codec)).toBe(true);
    },
  );

  it.each(["subrip", "ass", "mov_text", "webvtt", "text", " SubRip ", ""])(
    "can show %j",
    (codec) => {
      expect(isUnplayableSubtitleCodec(codec)).toBe(false);
    },
  );
});
