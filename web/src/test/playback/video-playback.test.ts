import { describe, expect, it, onTestFinished, vi } from "vitest";
import {
  HLS_FORWARD_REBASE_THRESHOLD_SEC,
  WATCH_PROGRESS_COMPLETION_THRESHOLD,
  WATCH_PROGRESS_MIN_SECONDS,
  EPISODE_TECHNICAL_DETAILS_KEY,
  EPISODE_WATCH_PROGRESS_KEY,
  MOVIE_TECHNICAL_DETAILS_KEY,
  MOVIE_WATCH_PROGRESS_KEY,
} from "@/lib/constants";
import { episodeMediaRef, mediaApiBasePath, mediaKey, movieMediaRef } from "@/lib/media-ref";
import {
  mediaTechnicalDetailsQueryOpts,
  mediaWatchProgressQueryKey,
  movieTechnicalDetailsQueryOpts,
} from "@/lib/query-opts";
import {
  buildStreamUrl,
  hlsManifestUrl,
  displayedMediaDuration,
  hasEligibleResumeProgress,
  isInterruptedPlayError,
  isSourceFailurePlayError,
  persistWatchProgress,
  releaseResponseBody,
  shouldPersistWatchProgress,
  shouldRebaseHlsSession,
  stopHlsPlaybackSession,
} from "@/lib/video-playback";
import { beginEndingSession, forgetEndedSession } from "@/lib/session";
import { apiFailure, apiSuccess } from "../helpers/api";

const session = "4a5d0cb7-66f7-45ec-95d9-93fbe6e9eea4";

describe("media refs", () => {
  it("routes movies and episodes to their own API families", () => {
    expect(mediaApiBasePath(movieMediaRef(12))).toBe("/api/movies/12");
    expect(mediaApiBasePath(episodeMediaRef(12))).toBe("/api/shows/episodes/12");
  });

  it("keys a movie and an episode with the same id apart", () => {
    expect(mediaKey(movieMediaRef(12))).toBe("movie:12");
    expect(mediaKey(episodeMediaRef(12))).toBe("episode:12");
  });
});

describe("buildStreamUrl", () => {
  it("direct-plays an episode from the episode stream route", () => {
    expect(buildStreamUrl(episodeMediaRef(9), "direct", 0, 0, 0, session)).toBe(
      "/api/shows/episodes/9/stream",
    );
  });

  it("builds episode HLS manifests with the same query contract as movies", () => {
    expect(
      buildStreamUrl(episodeMediaRef(9), "720p_3mbps", 1, 120.6, 2, session),
    ).toBe(
      `/api/shows/episodes/9/hls/720p_3mbps/playlist.m3u8?playback_session=${session}&start=110&audio_track=1&reload=2`,
    );
    expect(
      buildStreamUrl(movieMediaRef(9), "720p_3mbps", null, 0, 0, session),
    ).toBe(
      `/api/movies/9/hls/720p_3mbps/playlist.m3u8?playback_session=${session}&start=0`,
    );
  });

  it.each([
    [120, "&start=110&play_offset=10"],
    [120.6, "&start=110&play_offset=11"],
    [10.5, "&start=0"],
    [0, "&start=0"],
  ])("says how far past its start a remux plays from %s s", (playbackStartSec, query) => {
    expect(buildStreamUrl(movieMediaRef(9), "remux", null, playbackStartSec, 0, session)).toBe(
      `/api/movies/9/hls/remux/playlist.m3u8?playback_session=${session}${query}`,
    );
  });
});

describe("hlsManifestUrl", () => {
  const url = "/api/movies/9/hls/remux/playlist.m3u8?start=0";

  it.each([
    { startSec: 0, sessionStartSec: 0, query: "" },
    { startSec: 8, sessionStartSec: 0, query: "&play_offset=8" },
    { startSec: 10.5, sessionStartSec: 0.5, query: "&play_offset=11" },
    { startSec: 11, sessionStartSec: 1, query: "" },
  ])(
    "asks a window at $sessionStartSec s for a start at $startSec s",
    ({ startSec, sessionStartSec, query }) => {
      expect(hlsManifestUrl(url, sessionStartSec, startSec)).toBe(`${url}${query}`);
    },
  );
});

describe("media query keys", () => {
  it("caches a movie and an episode with the same id separately", () => {
    expect(mediaWatchProgressQueryKey(movieMediaRef(12))).toEqual([
      MOVIE_WATCH_PROGRESS_KEY,
      12,
    ]);
    expect(mediaWatchProgressQueryKey(episodeMediaRef(12))).toEqual([
      EPISODE_WATCH_PROGRESS_KEY,
      12,
    ]);
    expect(mediaTechnicalDetailsQueryOpts(episodeMediaRef(12)).queryKey).toEqual([
      EPISODE_TECHNICAL_DETAILS_KEY,
      12,
    ]);
  });

  it("shares the movie technical-details entry with the details page", () => {
    expect(mediaTechnicalDetailsQueryOpts(movieMediaRef(12)).queryKey).toEqual(
      movieTechnicalDetailsQueryOpts(12).queryKey,
    );
    expect(mediaTechnicalDetailsQueryOpts(movieMediaRef(12)).queryKey).toEqual([
      MOVIE_TECHNICAL_DETAILS_KEY,
      12,
    ]);
  });
});

describe("releaseResponseBody", () => {
  it("cancels the body so the connection is freed", async () => {
    const response = new Response("#EXTM3U");
    const cancel = vi.spyOn(response.body!, "cancel");

    await releaseResponseBody(response);

    expect(cancel).toHaveBeenCalledOnce();
  });

  it("tolerates a response without a body", async () => {
    await expect(releaseResponseBody(new Response(null))).resolves.toBeUndefined();
  });

  it("swallows a cancel failure because the headers are already usable", async () => {
    const response = new Response("#EXTM3U");
    vi.spyOn(response.body!, "cancel").mockRejectedValue(new Error("locked"));

    await expect(releaseResponseBody(response)).resolves.toBeUndefined();
  });
});

describe("isInterruptedPlayError", () => {
  it("recognizes a play() cut short by a new load or a pause", () => {
    expect(
      isInterruptedPlayError(
        new DOMException(
          "The play() request was interrupted by a new load request.",
          "AbortError",
        ),
      ),
    ).toBe(true);
    expect(isInterruptedPlayError({ name: "AbortError" })).toBe(true);
  });

  it("leaves refusals and real failures to the caller", () => {
    expect(
      isInterruptedPlayError(new DOMException("blocked", "NotAllowedError")),
    ).toBe(false);
    expect(
      isInterruptedPlayError(
        new DOMException("no supported sources", "NotSupportedError"),
      ),
    ).toBe(false);
    expect(isInterruptedPlayError(new Error("AbortError"))).toBe(false);
    expect(isInterruptedPlayError("AbortError")).toBe(false);
    expect(isInterruptedPlayError(null)).toBe(false);
    expect(isInterruptedPlayError(undefined)).toBe(false);
  });
});
describe("isSourceFailurePlayError", () => {
  it("recognizes a play() rejected because the source failed", () => {
    expect(
      isSourceFailurePlayError(
        new DOMException("The element has no supported sources.", "NotSupportedError"),
      ),
    ).toBe(true);
    expect(isSourceFailurePlayError({ name: "NotSupportedError" })).toBe(true);
  });

  it("leaves interruptions and refusals to the caller", () => {
    expect(
      isSourceFailurePlayError(new DOMException("interrupted", "AbortError")),
    ).toBe(false);
    expect(
      isSourceFailurePlayError(new DOMException("blocked", "NotAllowedError")),
    ).toBe(false);
    expect(isSourceFailurePlayError(new Error("NotSupportedError"))).toBe(false);
    expect(isSourceFailurePlayError(null)).toBe(false);
  });
});

describe("watch progress thresholds", () => {
  const duration = 1000;
  const complete = duration * WATCH_PROGRESS_COMPLETION_THRESHOLD;

  it("offers a resume from the minimum up to, not at, the completion point", () => {
    expect(hasEligibleResumeProgress(WATCH_PROGRESS_MIN_SECONDS - 1, duration)).toBe(false);
    expect(hasEligibleResumeProgress(WATCH_PROGRESS_MIN_SECONDS, duration)).toBe(true);
    expect(hasEligibleResumeProgress(complete - 1, duration)).toBe(true);
    expect(hasEligibleResumeProgress(complete, duration)).toBe(false);
    expect(hasEligibleResumeProgress(WATCH_PROGRESS_MIN_SECONDS, null)).toBe(false);
    expect(hasEligibleResumeProgress(null, duration)).toBe(false);
  });

  it("saves from the minimum, or from the completion point of a short video", () => {
    expect(shouldPersistWatchProgress(WATCH_PROGRESS_MIN_SECONDS - 1, duration)).toBe(false);
    expect(shouldPersistWatchProgress(WATCH_PROGRESS_MIN_SECONDS, duration)).toBe(true);
    // 19 s (95%) of a 20 s clip is under the minimum but complete.
    const clip = 20;
    expect(shouldPersistWatchProgress(clip * WATCH_PROGRESS_COMPLETION_THRESHOLD, clip)).toBe(true);
    expect(shouldPersistWatchProgress(clip * WATCH_PROGRESS_COMPLETION_THRESHOLD - 1, clip)).toBe(false);
    expect(shouldPersistWatchProgress(WATCH_PROGRESS_MIN_SECONDS, 0)).toBe(false);
  });
});

describe("persistWatchProgress", () => {
  const media = movieMediaRef(7);

  it("sends nothing, and counts as saved, for progress too early to keep", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    await expect(
      persistWatchProgress(media, WATCH_PROGRESS_MIN_SECONDS - 1, 1000, session, 1),
    ).resolves.toBe(true);
    await expect(persistWatchProgress(media, 500, 0, session, 2)).resolves.toBe(true);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  // The cookie can be another user's by then, and a tab that closes sends its
  // last position with a keepalive.
  it.each([undefined, { keepalive: true }])(
    "sends nothing once the session is ending (%o)",
    async options => {
      const fetchMock = vi.fn();
      vi.stubGlobal("fetch", fetchMock);
      beginEndingSession();
      onTestFinished(forgetEndedSession);

      await expect(persistWatchProgress(media, 600, 1000, session, 1, options)).resolves.toBe(true);

      expect(fetchMock).not.toHaveBeenCalled();
    },
  );

  it("reports whether a keepalive save landed, so a failed one can be retried", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response("{}", { status: 200 }))
      .mockResolvedValueOnce(new Response("{}", { status: 503 }))
      .mockRejectedValueOnce(new TypeError("Failed to fetch"));
    vi.stubGlobal("fetch", fetchMock);
    const save = () => persistWatchProgress(media, 600, 1000, session, 1, { keepalive: true });

    await expect(save()).resolves.toBe(true);
    await expect(save()).resolves.toBe(false);
    await expect(save()).resolves.toBe(false);
    expect(fetchMock).toHaveBeenCalledTimes(3);
  });

  it("resolves once the server stored the position, and throws when it refused", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify(apiSuccess({})), { status: 200 }))
      .mockResolvedValueOnce(
        new Response(JSON.stringify(apiFailure("stale save sequence")), { status: 409 }),
      );
    vi.stubGlobal("fetch", fetchMock);

    await expect(persistWatchProgress(media, 600, 1000, session, 1)).resolves.toBe(true);
    await expect(persistWatchProgress(media, 600, 1000, session, 2)).rejects.toThrow(
      "stale save sequence",
    );
  });
});

describe("stopHlsPlaybackSession", () => {
  it("sends no stop for a media id that cannot exist", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    await stopHlsPlaybackSession(movieMediaRef(0), session);
    await stopHlsPlaybackSession(movieMediaRef(Number.NaN), session);

    expect(fetchMock).not.toHaveBeenCalled();
  });
});

describe("HLS timing", () => {
  it("shows the media's own duration for HLS, and the element's otherwise", () => {
    expect(displayedMediaDuration(60, { isHlsPlayback: true, mediaDurationSec: 7200 })).toBe(7200);
    expect(displayedMediaDuration(60, { isHlsPlayback: false, mediaDurationSec: 7200 })).toBe(60);
    expect(displayedMediaDuration(60, { isHlsPlayback: true, mediaDurationSec: 0 })).toBe(60);
  });

  it("rebases for a seek before the session start or far ahead, not at the start", () => {
    const at = (targetTimeSec: number) =>
      shouldRebaseHlsSession({
        isHlsPlayback: true,
        targetTimeSec,
        actualHlsStartSec: 600,
        currentVideoTimeSec: 700,
      });

    expect(at(599)).toBe(true);
    expect(at(600)).toBe(false);
    expect(at(700 + HLS_FORWARD_REBASE_THRESHOLD_SEC)).toBe(false);
    expect(at(700 + HLS_FORWARD_REBASE_THRESHOLD_SEC + 1)).toBe(true);
  });
});
