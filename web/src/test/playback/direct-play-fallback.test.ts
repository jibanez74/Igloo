import { describe, it, expect } from "vitest";
import { shouldDirectPlayFallback } from "@/lib/video-playback";
import { MEDIA_ERR_DECODE, MEDIA_ERR_SRC_NOT_SUPPORTED } from "@/lib/constants";
import type { StreamModeId } from "@/types/playback";

const eligibleArgs = {
  trigger: MEDIA_ERR_SRC_NOT_SUPPORTED as number | "stall",
  isHlsPlayback: false,
  resolvedMode: "direct" as StreamModeId,
  techLoaded: true,
  directAvailable: true,
  alreadyAttempted: false,
};

describe("shouldDirectPlayFallback", () => {
  it.each<[string, number | "stall"]>([
    ["MEDIA_ERR_DECODE", MEDIA_ERR_DECODE],
    ["MEDIA_ERR_SRC_NOT_SUPPORTED", MEDIA_ERR_SRC_NOT_SUPPORTED],
    ["the stall guard", "stall"],
  ])("falls back on %s when direct play was affirmatively chosen", (_n, trigger) => {
    expect(shouldDirectPlayFallback({ ...eligibleArgs, trigger })).toBe(true);
  });

  it.each<[string, Partial<typeof eligibleArgs>]>([
    ["MEDIA_ERR_ABORTED", { trigger: 1 }],
    ["MEDIA_ERR_NETWORK", { trigger: 2 }],
    ["a missing error code", { trigger: undefined }],
    ["HLS playback", { isHlsPlayback: true }],
    ["a non-direct resolved mode", { resolvedMode: "remux" }],
    // D16 guard: an error from a pre-eligibility request must not fall back.
    ["pending technical details", { techLoaded: false }],
    ["a file the app decided is not direct-playable", { directAvailable: false }],
    ["a window that already fell back", { alreadyAttempted: true }],
  ])("never falls back on %s", (_n, overrides) => {
    expect(shouldDirectPlayFallback({ ...eligibleArgs, ...overrides })).toBe(
      false,
    );
  });
});
