import { describe, expect, it, vi } from "vitest";
import {
  browserCapabilities,
  detectBrowserCapabilities,
  HEVC_COPY_PROBE_TYPE,
  type BrowserEnvironment,
} from "@/lib/browser-capabilities";
import { NO_HEVC_COPY } from "@/lib/hevc-copy";

const isHlsManifest = (type: string) => type.toLowerCase().includes("mpegurl");

/** Reports native HLS, and `other` for every other type. */
const nativeHlsEngine = (other = "") => (type: string) =>
  isHlsManifest(type) ? "maybe" : other;

/** Reports no native HLS, and `other` for every other type. */
const noNativeHls = (other = "") => (type: string) =>
  isHlsManifest(type) ? "" : other;

const mediaSource = (supported: boolean) => ({
  isTypeSupported: vi.fn(() => supported),
});

const env = (overrides: Partial<BrowserEnvironment> = {}): BrowserEnvironment => ({
  canPlayType: noNativeHls(),
  mediaSource: undefined,
  matchesMedia: undefined,
  ...overrides,
});

describe("detectBrowserCapabilities native HLS", () => {
  it("keeps hls.js when native HLS is reported but MSE can play the stream (Chrome)", () => {
    const mse = mediaSource(true);
    expect(
      detectBrowserCapabilities(
        env({ canPlayType: nativeHlsEngine(), mediaSource: mse }),
      ).nativeHls,
    ).toBe(false);
    expect(mse.isTypeSupported).toHaveBeenCalledWith(
      'video/mp4; codecs="avc1.42E01E,mp4a.40.2"',
    );
  });

  it("uses native HLS when there is no MediaSource (iPhone Safari)", () => {
    expect(
      detectBrowserCapabilities(env({ canPlayType: nativeHlsEngine() }))
        .nativeHls,
    ).toBe(true);
  });

  it("uses native HLS when MSE cannot play the fMP4 H.264/AAC output", () => {
    expect(
      detectBrowserCapabilities(
        env({ canPlayType: nativeHlsEngine(), mediaSource: mediaSource(false) }),
      ).nativeHls,
    ).toBe(true);
  });

  it("never prefers native HLS the browser does not report", () => {
    expect(detectBrowserCapabilities(env()).nativeHls).toBe(false);
    expect(
      detectBrowserCapabilities(env({ mediaSource: mediaSource(true) }))
        .nativeHls,
    ).toBe(false);
  });

  it("accepts the legacy x-mpegURL answer", () => {
    expect(
      detectBrowserCapabilities(
        env({
          canPlayType: (type) =>
            type === "application/x-mpegURL" ? "maybe" : "",
        }),
      ).nativeHls,
    ).toBe(true);
  });
});

describe("detectBrowserCapabilities HEVC copy", () => {
  const noMedia = () => {
    throw new Error("an incapable decoder must not ask about the display");
  };

  it("asks MSE when hls.js plays the stream", () => {
    const mse = mediaSource(true);
    const canPlayType = vi.fn(noNativeHls());

    expect(
      detectBrowserCapabilities({
        canPlayType,
        mediaSource: mse,
        matchesMedia: (query) => query === "(dynamic-range: high)",
      }).hevcCopy,
    ).toEqual({ decodesHevc: true, hdrDisplay: true });
    expect(mse.isTypeSupported).toHaveBeenCalledWith(HEVC_COPY_PROBE_TYPE);
    expect(canPlayType).not.toHaveBeenCalledWith(HEVC_COPY_PROBE_TYPE);
  });

  it("asks canPlayType for a native HLS engine, trusting only probably", () => {
    const hevcCopy = (answer: string) =>
      detectBrowserCapabilities(
        env({ canPlayType: nativeHlsEngine(answer), matchesMedia: () => false }),
      ).hevcCopy;

    expect(hevcCopy("probably")).toEqual({
      decodesHevc: true,
      hdrDisplay: false,
    });
    expect(hevcCopy("maybe")).toEqual(NO_HEVC_COPY);
    expect(hevcCopy("")).toEqual(NO_HEVC_COPY);
  });

  it("asks the native engine, not MSE, when MSE cannot play the stream", () => {
    const mse = mediaSource(false);

    expect(
      detectBrowserCapabilities(
        env({ canPlayType: nativeHlsEngine("probably"), mediaSource: mse }),
      ).hevcCopy.decodesHevc,
    ).toBe(true);
    expect(mse.isTypeSupported).not.toHaveBeenCalledWith(HEVC_COPY_PROBE_TYPE);
  });

  it("declares nothing without an engine that decodes HEVC", () => {
    expect(
      detectBrowserCapabilities(
        env({ canPlayType: noNativeHls("probably"), matchesMedia: noMedia }),
      ).hevcCopy,
    ).toEqual(NO_HEVC_COPY);
    expect(
      detectBrowserCapabilities(
        env({
          canPlayType: noNativeHls("probably"),
          mediaSource: mediaSource(false),
          matchesMedia: noMedia,
        }),
      ).hevcCopy,
    ).toEqual(NO_HEVC_COPY);
  });

  it("reports no HDR display when matchMedia is missing", () => {
    expect(
      detectBrowserCapabilities(env({ mediaSource: mediaSource(true) }))
        .hevcCopy,
    ).toEqual({ decodesHevc: true, hdrDisplay: false });
  });
});

describe("detectBrowserCapabilities direct-play probe", () => {
  it("answers from the environment's canPlayType", () => {
    const canPlayType = vi.fn(noNativeHls("probably"));
    const { canPlay } = detectBrowserCapabilities(env({ canPlayType }));

    expect(canPlay('video/mp4; codecs="avc1.640029"')).toBe("probably");
    expect(canPlayType).toHaveBeenLastCalledWith(
      'video/mp4; codecs="avc1.640029"',
    );
  });

  it("reports 'maybe' and no HLS or HEVC capability without a DOM", () => {
    const capabilities = detectBrowserCapabilities(null);

    expect(capabilities.canPlay("video/mp4")).toBe("maybe");
    expect(capabilities.nativeHls).toBe(false);
    expect(capabilities.hevcCopy).toEqual(NO_HEVC_COPY);
  });
});

describe("browserCapabilities", () => {
  it("reads jsdom as hls.js with no HEVC copy", () => {
    // jsdom has no MediaSource and native HLS answers "" (test/setup.ts).
    expect(browserCapabilities.nativeHls).toBe(false);
    expect(browserCapabilities.hevcCopy).toEqual(NO_HEVC_COPY);
    expect(browserCapabilities.canPlay("video/mp4")).toBe("probably");
  });

  it("makes one element at load and answers every probe from it", async () => {
    vi.resetModules();
    const createElement = vi.spyOn(document, "createElement");
    const fresh = await import("@/lib/browser-capabilities");

    fresh.browserCapabilities.canPlay("video/mp4");
    fresh.browserCapabilities.canPlay('video/mp4; codecs="avc1.640029"');

    expect(createElement.mock.calls).toEqual([["video"]]);
  });

  it("reads the display's dynamic range from the page's matchMedia", async () => {
    vi.resetModules();
    vi.stubGlobal("MediaSource", mediaSource(true));
    vi.stubGlobal(
      "matchMedia",
      vi.fn((query: string) => ({ matches: query === "(dynamic-range: high)" })),
    );

    const { browserCapabilities: fresh } = await import("@/lib/browser-capabilities");

    expect(fresh.hevcCopy).toEqual({ decodesHevc: true, hdrDisplay: true });
  });
});
