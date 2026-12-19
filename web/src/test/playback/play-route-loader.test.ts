import { beforeEach, describe, expect, it, vi } from "vitest";
import { loadPlayRoute } from "@/lib/play-route-loader";
import { movieMediaRef } from "@/lib/media-ref";
import { apiFailure, jsonResponse, stubApi, type StubApiRoute } from "../helpers/api";
import { playbackSettings } from "../helpers/fixtures";
import { audioStream, movieTechnicalDetails, videoStream } from "../helpers/tech-details";
import { createTestQueryClient } from "../helpers/render";

const preloadHlsLight = vi.hoisted(() => vi.fn());
vi.mock("@/lib/hls-loader", () => ({ preloadHlsLight }));

const TECH_DETAILS = "GET /api/movies/7/technical-details";

function load(
  deps: Parameters<typeof loadPlayRoute>[0]["deps"],
  ensureDetails: () => Promise<unknown> = async () => undefined,
) {
  return loadPlayRoute({
    queryClient: createTestQueryClient(),
    media: movieMediaRef(7),
    ensureDetails,
    deps,
  });
}

beforeEach(() => {
  vi.stubGlobal(
    "fetch",
    vi.fn(() => jsonResponse(apiFailure("offline"), 503)),
  );
});

describe("loadPlayRoute hls.js warm-up", () => {
  // The player imports hls.js only once its stream is known; started here,
  // the chunk downloads alongside the queries the player waits for.
  it("starts loading hls.js for a streamed mode", async () => {
    await loadPlayRoute({
      queryClient: createTestQueryClient(),
      media: movieMediaRef(7),
      ensureDetails: async () => undefined,
      deps: { mode: "remux", start: 0 },
    });

    expect(preloadHlsLight).toHaveBeenCalledOnce();
  });

  it("leaves it alone for direct play", async () => {
    await loadPlayRoute({
      queryClient: createTestQueryClient(),
      media: movieMediaRef(7),
      ensureDetails: async () => undefined,
      deps: { mode: "direct", start: 0 },
    });

    expect(preloadHlsLight).not.toHaveBeenCalled();
  });
});

describe("loadPlayRoute warm-up for a given mode", () => {
  it("swallows a failed warm-up, which the page's own queries report", async () => {
    stubApi({
      [TECH_DETAILS]: movieTechnicalDetails(),
      "GET /api/settings/playback": { settings: playbackSettings() },
    });
    const ensureDetails = vi.fn(() => Promise.reject(new Error("offline")));
    const unhandled = vi.fn();
    process.on("unhandledRejection", unhandled);

    try {
      await expect(load({ mode: "direct" }, ensureDetails)).resolves.toBeNull();
      await vi.waitFor(() => expect(ensureDetails).toHaveBeenCalledOnce());
      // Node reports an unhandled rejection once the microtask queue drains.
      await new Promise(resolve => setTimeout(resolve, 0));

      expect(unhandled).not.toHaveBeenCalled();
    } finally {
      process.off("unhandledRejection", unhandled);
    }
  });
});

describe("loadPlayRoute without a mode", () => {
  function stubPlayback(technicalDetails: StubApiRoute) {
    stubApi({
      [TECH_DETAILS]: technicalDetails,
      "GET /api/settings/playback": { settings: playbackSettings() },
    });
  }

  it("redirects to direct play from the start, leaving hls.js alone", async () => {
    stubPlayback(
      movieTechnicalDetails({ video_streams: [videoStream()], audio_streams: [audioStream()] }),
    );

    await expect(load({})).resolves.toEqual({
      mode: "direct",
      audio_track: 0,
      subtitle_track: "off",
      start: 0,
    });
    expect(preloadHlsLight).not.toHaveBeenCalled();
  });

  it("keeps the requested start and warms hls.js for a streamed mode", async () => {
    stubPlayback(
      movieTechnicalDetails({
        video_streams: [videoStream({ codec: "hevc" })],
        audio_streams: [audioStream()],
      }),
    );

    await expect(load({ start: 42, autoplay: false })).resolves.toEqual({
      mode: "1080p_8mbps",
      audio_track: 0,
      subtitle_track: "off",
      start: 42,
      autoplay: false,
    });
    expect(preloadHlsLight).toHaveBeenCalledOnce();
  });

  // No route answers the details when the loader stops at the signed-in user.
  it("stops when the signed-in user cannot be loaded", async () => {
    stubApi({ "GET /api/auth/user": () => jsonResponse(apiFailure("unavailable"), 503) });

    await expect(load({})).resolves.toBeNull();
  });

  it.each([
    ["the technical details fail", () => jsonResponse(apiFailure("unavailable"), 503)],
    // No streams, whose lists arrive as null when the server has none.
    [
      "no mode can play the file",
      movieTechnicalDetails({
        video_streams: null as never,
        audio_streams: null as never,
        subtitles: null as never,
      }),
    ],
  ])("leaves the page to report it when %s", async (_name, technicalDetails) => {
    stubPlayback(technicalDetails);

    await expect(load({})).resolves.toBeNull();
    expect(preloadHlsLight).not.toHaveBeenCalled();
  });
});
