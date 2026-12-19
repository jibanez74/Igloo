import { focusManager, onlineManager } from "@tanstack/react-query";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import {
  AUTH_USER_KEY,
  HLS_ACTUAL_START_HEADER,
  HLS_EFFECTIVE_PROFILE_HEADER,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
  MEDIA_ERR_DECODE,
  MEDIA_ERR_SRC_NOT_SUPPORTED,
} from "@/lib/constants";
import type {
  LibraryMovieDetailsResponse,
  MovieTechnicalDetailsResponse,
} from "@/types/movies";
import type { PrerollTrailer } from "@/types/playback";
import { jsonResponse, requestURL, stubApi } from "../helpers/api";
import { authUser } from "../helpers/fixtures";
import type { BrowserCapabilities } from "@/lib/browser-capabilities";
import { stubMediaElement } from "../helpers/dom";
import {
  nullableFloat64,
  nullableInt64,
  nullableString,
} from "../helpers/fixtures";
import { renderRoute } from "../helpers/render-route";
import { audioStream, videoStream } from "../helpers/tech-details";

// The YouTube IFrame API is never loaded in tests; the pre-roll only needs
// the hook's surface to render its chrome. The clock is mutable so a test can
// place the last trailer inside the movie's warm-up window.
const youtubeClock = vi.hoisted(() => ({ currentTime: 0, duration: 120 }));

vi.mock("@/hooks/useYouTubePlayer", () => ({
  useYouTubePlayer: () => ({
    containerRef: () => {},
    isReady: true,
    isPlaying: true,
    currentTime: youtubeClock.currentTime,
    duration: youtubeClock.duration,
    volume: 100,
    isMuted: false,
    error: null,
    play: vi.fn(),
    pause: vi.fn(),
    togglePlay: vi.fn(),
    seekTo: vi.fn(),
    seekForward: vi.fn(),
    seekBackward: vi.fn(),
    setVolume: vi.fn(),
    mute: vi.fn(),
    unmute: vi.fn(),
    toggleMute: vi.fn(),
    retry: vi.fn(),
  }),
}));

// jsdom has no MediaSource, so a test that reaches HLS opts into the native
// path the player uses on Safari.
const capabilities = vi.hoisted((): BrowserCapabilities => ({
  nativeHls: false,
  hevcCopy: { decodesHevc: false, hdrDisplay: false },
  canPlay: () => "probably",
}));

vi.mock("@/lib/browser-capabilities", () => ({
  browserCapabilities: capabilities,
}));

// Off unless a test opts in: jsdom has no MediaSource, so the real hls.js
// reports itself unsupported too.
type FakeHlsListener = (event: string, data: unknown) => void;
const fakeHls = vi.hoisted(() => ({
  supported: false,
  instances: [] as Array<{
    trigger: (event: string, data: unknown) => void;
  }>,
}));

vi.mock("hls.js/light", () => {
  class FakeHls {
    static isSupported() {
      return fakeHls.supported;
    }
    static Events = {
      ERROR: "hlsError",
      MANIFEST_PARSED: "hlsManifestParsed",
      MANIFEST_LOADED: "hlsManifestLoaded",
      FRAG_BUFFERED: "hlsFragBuffered",
      BUFFER_EOS: "hlsBufferEos",
      MEDIA_ATTACHED: "hlsMediaAttached",
    };
    static ErrorDetails = {
      FRAG_LOAD_ERROR: "fragLoadError",
      MANIFEST_LOAD_ERROR: "manifestLoadError",
      MANIFEST_LOAD_TIMEOUT: "manifestLoadTimeOut",
      LEVEL_LOAD_ERROR: "levelLoadError",
    };
    listeners = new Map<string, FakeHlsListener[]>();
    constructor() {
      fakeHls.instances.push(this);
    }
    on(event: string, listener: FakeHlsListener) {
      this.listeners.set(event, [...(this.listeners.get(event) ?? []), listener]);
    }
    once(event: string, listener: FakeHlsListener) {
      const wrapped: FakeHlsListener = (...args) => {
        this.listeners.set(
          event,
          (this.listeners.get(event) ?? []).filter((l) => l !== wrapped),
        );
        listener(...args);
      };
      this.on(event, wrapped);
    }
    trigger(event: string, data: unknown) {
      for (const listener of this.listeners.get(event) ?? []) {
        listener(event, data);
      }
    }
    loadSource() {}
    attachMedia() {}
    recoverMediaError() {}
    startLoad() {}
    stopLoad() {}
    destroy() {}
  }
  return { default: FakeHls };
});

const MOVIE_ID = 7;
const PLAY_PATH = `/movies/${MOVIE_ID}/play`;
const FRESH_SEARCH = "mode=direct&audio_track=0&subtitle_track=off&start=0";

function setMediaError(video: HTMLVideoElement, code: number) {
  Object.defineProperty(video, "error", { configurable: true, value: { code } });
}

function failMedia(video: HTMLVideoElement, code: number) {
  setMediaError(video, code);
  act(() => {
    video.dispatchEvent(new Event("error"));
  });
}

const searchOf = (router: { state: { location: { search: unknown } } }) =>
  router.state.location.search as Record<string, unknown>;

function renderMovieRoute(search: string) {
  return renderRoute(`${PLAY_PATH}?${search}`, {
    wrapper: (children) => (
      <AudioPlayerProvider>{children}</AudioPlayerProvider>
    ),
  });
}

const movieDetails: LibraryMovieDetailsResponse = {
  movie: {
    id: MOVIE_ID,
    title: "Signal Fire",
    adult: false,
    tmdb_id: nullableInt64(1007),
    imdb_id: nullableString("tt1007"),
    poster_path: nullableString("/poster.jpg"),
    backdrop_path: nullableString("/backdrop.jpg"),
    language: nullableString("en"),
    year: nullableInt64(2024),
    release_date: nullableString("2024-05-01"),
    overview: nullableString("A lighthouse keeper."),
    tag_line: nullableString(""),
    certification: nullableString("PG-13"),
    critic_rating: nullableFloat64(80),
    audience_rating: nullableFloat64(75),
    revenue: nullableFloat64(0),
    budget: nullableFloat64(0),
    run_time: nullableInt64(100),
    duration: nullableFloat64(6000),
  },
  cast: [],
  crew: [],
  genres: [],
  production_companies: [],
  extra_videos: [],
};

const technicalDetails: MovieTechnicalDetailsResponse = {
  movie: {
    file_name: "signal-fire.mp4",
    size: 1024,
    container: "mp4",
    mime_type: "video/mp4",
    run_time: nullableInt64(100),
    duration: nullableFloat64(6000),
  },
  video_streams: [videoStream({ movie_id: MOVIE_ID })],
  audio_streams: [audioStream({ movie_id: MOVIE_ID, is_default: true })],
  subtitles: [],
  chapters: [],
};

function trailer(key: string, title: string): PrerollTrailer {
  return {
    title,
    youtube_key: key,
    source: "library",
    movie_id: 9,
    tmdb_id: null,
  };
}

const twoTrailers = [
  trailer("one", "Glacier Run"),
  trailer("two", "North Light"),
];

type MovieApiOptions = {
  /** The queue the preroll endpoint answers with; "fail" answers a 500. */
  preroll?: PrerollTrailer[] | "fail";
  progress?: { progress_sec: number; duration_sec: number };
  /** The first technical-details request answers a 503; later ones succeed. */
  failTechnicalDetailsOnce?: boolean;
  technical?: MovieTechnicalDetailsResponse;
  /** The X-Igloo-Effective-Profile the remux manifest answers with. */
  remuxProfile?: string;
  /** The X-Igloo-Actual-Start the remux manifest answers with. */
  remuxActualStart?: number;
  /** Answers `GET /api/auth/user` in place of the standard test user. */
  authUser?: () => unknown;
  /** Tolerates requests no route answers, for a test that leaves the player. */
  onUnhandled?: (request: string) => void;
};

function mockMovieApi(options: MovieApiOptions = {}) {
  let technicalDetailsRequests = 0;

  return stubApi({
    ...(options.authUser ? { "GET /api/auth/user": options.authUser } : {}),
    "/api/notifications/unread-count": { unread_count: 0 },
    "/api/settings/playback": {
      settings: { profiles: [], server_upload_mbps: null },
    },
    [`/api/movies/details/${MOVIE_ID}`]: movieDetails,
    [`/api/movies/${MOVIE_ID}/technical-details`]: () => {
      technicalDetailsRequests += 1;
      if (options.failTechnicalDetailsOnce && technicalDetailsRequests === 1) {
        return jsonResponse(
          { error: true, message: "failed to read the movie's streams" },
          503,
        );
      }
      return options.technical ?? technicalDetails;
    },
    [`/api/movies/${MOVIE_ID}/preroll`]: () =>
      options.preroll === "fail"
        ? jsonResponse(
            { error: true, message: "failed to build the trailer queue" },
            500,
          )
        : { trailers: options.preroll ?? [] },
    [`DELETE /api/movies/${MOVIE_ID}/watch-progress`]: { cleared: true },
    [`PUT /api/movies/${MOVIE_ID}/watch-progress`]: { watched: false },
    [`GET /api/movies/${MOVIE_ID}/watch-progress`]: options.progress
      ? {
          ...options.progress,
          watched: false,
          updated_at: "2026-09-01T00:00:00Z",
        }
      : {
          progress_sec: null,
          duration_sec: null,
          watched: false,
          updated_at: null,
        },
    // Native HLS preflights the manifest before handing it to the element.
    [`GET /api/movies/${MOVIE_ID}/hls/remux/playlist.m3u8`]: () =>
      new Response("#EXTM3U\n", {
        headers: {
          "Content-Type": "application/vnd.apple.mpegurl",
          ...(options.remuxProfile
            ? { [HLS_EFFECTIVE_PROFILE_HEADER]: options.remuxProfile }
            : {}),
          ...(options.remuxActualStart === undefined
            ? {}
            : { [HLS_ACTUAL_START_HEADER]: String(options.remuxActualStart) }),
        },
      }),
    [`GET /api/movies/${MOVIE_ID}/hls/1080p_8mbps/playlist.m3u8`]: () =>
      new Response("#EXTM3U\n", {
        headers: { "Content-Type": "application/vnd.apple.mpegurl" },
      }),
    [`GET /api/movies/${MOVIE_ID}/hls/720p_3mbps/playlist.m3u8`]: () =>
      new Response("#EXTM3U\n", {
        headers: { "Content-Type": "application/vnd.apple.mpegurl" },
      }),
    [`POST /api/movies/${MOVIE_ID}/hls/session/stop`]: {},
  }, { onUnhandled: options.onUnhandled });
}

function requestsTo(
  fetchMock: ReturnType<typeof mockMovieApi>,
  path: string,
  method = "GET",
) {
  return fetchMock.mock.calls.filter(
    ([input, init]) =>
      requestURL(input) === path && (init?.method ?? "GET") === method,
  );
}

const prerollRegion = () =>
  screen.queryByRole("region", { name: "Trailers before the movie" });

const playSpy = () => vi.mocked(window.HTMLMediaElement.prototype.play);

/** The movie's video element once it is mounted. */
async function movieVideo() {
  await waitFor(() => expect(document.querySelector("video")).not.toBeNull());
  return document.querySelector("video") as HTMLVideoElement;
}

/** jsdom never loads media, so a test says when the stream could play. */
function reportCanPlay(video: HTMLVideoElement) {
  act(() => {
    video.dispatchEvent(new Event("canplay"));
  });
}

describe("movie play route trailer pre-roll", () => {
  beforeEach(() => {
    stubMediaElement();
    youtubeClock.currentTime = 0;
    youtubeClock.duration = 120;
    capabilities.nativeHls = false;
  });

  it("starts the movie straight away, paused, on an empty queue", async () => {
    const fetchMock = mockMovieApi({ preroll: [] });

    await renderMovieRoute(FRESH_SEARCH);

    await screen.findByRole("region", { name: "Video player for Signal Fire" });
    const video = await movieVideo();
    expect(prerollRegion()).toBeNull();
    // The backdrop fills the frame instead of a black box until play starts.
    expect(video).toHaveAttribute("poster", "/api/tmdb/images/w1280/backdrop.jpg");
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/preroll`),
    ).toHaveLength(1);

    // No trailer played, so nothing tells the movie to play on its own.
    reportCanPlay(video);
    expect(playSpy()).not.toHaveBeenCalled();
  });

  it("starts the movie, paused, when the queue request fails", async () => {
    mockMovieApi({ preroll: "fail" });

    await renderMovieRoute(FRESH_SEARCH);

    await screen.findByRole("region", { name: "Video player for Signal Fire" });
    const video = await movieVideo();
    expect(prerollRegion()).toBeNull();

    reportCanPlay(video);
    expect(playSpy()).not.toHaveBeenCalled();
  });

  it("plays the movie on its own once the trailers finish", async () => {
    mockMovieApi({ preroll: twoTrailers });

    await renderMovieRoute(FRESH_SEARCH);

    await screen.findByRole("region", { name: "Trailers before the movie" });
    fireEvent.click(screen.getByRole("button", { name: /^Start movie/ }));

    const video = await movieVideo();
    reportCanPlay(video);
    await waitFor(() => expect(playSpy()).toHaveBeenCalledTimes(1));
  });

  it("holds a direct-play fallback's autoplay until the last trailer ends", async () => {
    // The only trailer is already inside its final seconds, so the movie
    // warms up underneath it straight away.
    youtubeClock.currentTime = 110;
    mockMovieApi({ preroll: [trailer("one", "Glacier Run")] });
    // jsdom has no MediaSource; native HLS keeps the remux stream on the
    // video element itself.
    capabilities.nativeHls = true;

    const { router } = await renderMovieRoute(FRESH_SEARCH);

    await screen.findByRole("region", { name: "Trailers before the movie" });
    const warmed = await movieVideo();

    // The browser cannot play the file directly: the player switches to
    // remux and arms autoplay for the replacement stream. jsdom has no
    // MediaError, which the player's error handler reads.
    vi.stubGlobal("MediaError", {
      MEDIA_ERR_ABORTED: 1,
      MEDIA_ERR_NETWORK: 2,
      MEDIA_ERR_DECODE: 3,
      MEDIA_ERR_SRC_NOT_SUPPORTED,
    });
    Object.defineProperty(warmed, "error", {
      configurable: true,
      value: { code: MEDIA_ERR_SRC_NOT_SUPPORTED },
    });
    act(() => {
      warmed.dispatchEvent(new Event("error"));
    });
    await waitFor(() => {
      const search = searchOf(router);
      expect(search.mode).toBe("remux");
    });

    reportCanPlay(await movieVideo());
    expect(prerollRegion()).not.toBeNull();
    expect(playSpy()).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: /^Start movie/ }));
    await waitFor(() => expect(prerollRegion()).toBeNull());
    reportCanPlay(await movieVideo());
    await waitFor(() => expect(playSpy()).toHaveBeenCalledTimes(1));
  });

  it("plays the trailers before mounting the movie, saving no progress meanwhile", async () => {
    const fetchMock = mockMovieApi({ preroll: twoTrailers });

    await renderMovieRoute(FRESH_SEARCH);

    const region = await screen.findByRole("region", {
      name: "Trailers before the movie",
    });
    expect(region).toHaveTextContent("Trailer 1 of 2");
    expect(region).toHaveTextContent("Glacier Run");
    expect(document.querySelector("video")).toBeNull();
    // The movie's transport chrome yields to the trailer's.
    expect(
      screen.queryByRole("group", { name: "Playback controls" }),
    ).toBeNull();

    vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    await act(async () => {
      document.dispatchEvent(new Event("visibilitychange"));
      window.dispatchEvent(new Event("pagehide"));
    });
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/watch-progress`, "PUT"),
    ).toHaveLength(0);

    fireEvent.click(screen.getByRole("button", { name: /^Start movie/ }));

    await waitFor(() => expect(document.querySelector("video")).not.toBeNull());
    expect(prerollRegion()).toBeNull();
    expect(
      screen.getByRole("group", { name: "Playback controls" }),
    ).toBeInTheDocument();
  });

  it("keeps the queue it started with when the window regains focus", async () => {
    const fetchMock = mockMovieApi({ preroll: twoTrailers });

    await renderMovieRoute(FRESH_SEARCH);

    const region = await screen.findByRole("region", {
      name: "Trailers before the movie",
    });
    act(() => {
      focusManager.setFocused(false);
      focusManager.setFocused(true);
      onlineManager.setOnline(false);
      onlineManager.setOnline(true);
    });
    focusManager.setFocused(undefined);

    // A refetch would draw a new random queue under the trailer playing.
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/preroll`),
    ).toHaveLength(1);
    expect(region).toHaveTextContent("Glacier Run");
  });

  it("never asks for trailers when the play URL starts mid-movie", async () => {
    const fetchMock = mockMovieApi({ preroll: twoTrailers });

    await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );

    await screen.findByRole("region", { name: "Video player for Signal Fire" });
    await waitFor(() => expect(document.querySelector("video")).not.toBeNull());
    expect(prerollRegion()).toBeNull();
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/preroll`),
    ).toHaveLength(0);
  });

  // Eligibility used to follow the live URL: seeking back to 0:00 rebases the
  // stream to start=0, which put a movie opened mid-way into the pre-roll and
  // unmounted the player in the middle of the film.
  it("never starts the trailers when a mid-movie page seeks back to the start", async () => {
    const fetchMock = mockMovieApi({ preroll: twoTrailers });
    capabilities.nativeHls = true;
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    Object.defineProperty(video, "readyState", {
      configurable: true,
      get: () => 4,
    });

    fireEvent.keyDown(document.body, { key: "Home" });
    await waitFor(() => {
      const search = searchOf(router);
      expect(search.start).toBe(0);
    });

    expect(prerollRegion()).toBeNull();
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/preroll`),
    ).toHaveLength(0);
    expect(
      screen.getByRole("region", { name: "Video player for Signal Fire" }),
    ).toBeInTheDocument();
  });

  // A route opened with autoplay=true never runs the pre-roll, but the flag is
  // dropped from the URL once it has played, which made the movie eligible.
  it("never starts the trailers once a spent autoplay flag leaves the URL", async () => {
    const fetchMock = mockMovieApi({ preroll: twoTrailers });
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=0&autoplay=true",
    );

    reportCanPlay(await movieVideo());
    await waitFor(() => {
      const search = searchOf(router);
      expect(search.autoplay).toBeUndefined();
    });

    expect(prerollRegion()).toBeNull();
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/preroll`),
    ).toHaveLength(0);
    expect(document.querySelector("video")).not.toBeNull();
  });

  it("skips the trailers on Resume", async () => {
    mockMovieApi({
      preroll: twoTrailers,
      progress: { progress_sec: 900, duration_sec: 6000 },
    });

    const { router } = await renderMovieRoute(FRESH_SEARCH);

    const dialog = await screen.findByRole("dialog");
    expect(document.querySelector("video")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Resume" }));

    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    await waitFor(() => expect(document.querySelector("video")).not.toBeNull());
    expect(prerollRegion()).toBeNull();
    const search = searchOf(router);
    expect(search.start).toBe(900);
  });

  it("keeps a poster frame in the player's geometry while the resume offer is undecided", async () => {
    mockMovieApi({
      preroll: twoTrailers,
      progress: { progress_sec: 900, duration_sec: 6000 },
    });

    await renderMovieRoute(FRESH_SEARCH);

    await screen.findByRole("dialog", { name: "Resume playback?" });
    expect(document.querySelector("video")).toBeNull();
    const frame = document.querySelector(".aspect-video.bg-black");
    expect(frame).not.toBeNull();
    expect(frame?.querySelector("img")).toHaveAttribute(
      "src",
      "/api/tmdb/images/w1280/backdrop.jpg",
    );
  });

  it("runs the trailers on Start from beginning", async () => {
    const fetchMock = mockMovieApi({
      preroll: twoTrailers,
      progress: { progress_sec: 900, duration_sec: 6000 },
    });

    await renderMovieRoute(FRESH_SEARCH);

    await screen.findByRole("dialog");
    expect(prerollRegion()).toBeNull();
    fireEvent.click(
      screen.getByRole("button", { name: "Start from beginning" }),
    );

    const region = await screen.findByRole("region", {
      name: "Trailers before the movie",
    });
    expect(region).toHaveTextContent("Trailer 1 of 2");
    expect(document.querySelector("video")).toBeNull();
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/watch-progress`, "DELETE"),
    ).toHaveLength(1);
  });
});

describe("movie play route resume offer", () => {
  beforeEach(() => {
    stubMediaElement();
    capabilities.nativeHls = false;
  });

  // A restored tab reopens the play URL, whose start is the last seek rather
  // than the last position. It used to start there without any offer.
  it("offers saved progress past a mid-media start and can keep the start", async () => {
    const fetchMock = mockMovieApi({
      progress: { progress_sec: 1500, duration_sec: 6000 },
    });
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );

    const dialog = await screen.findByRole("dialog", {
      name: "Resume playback?",
    });
    expect(
      within(dialog).getByText("Resume from 25:00 or play from 15:00."),
    ).toBeInTheDocument();

    fireEvent.click(
      within(dialog).getByRole("button", { name: "Play from 15:00" }),
    );

    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    const search = searchOf(router);
    expect(search.start).toBe(900);
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/watch-progress`, "DELETE"),
    ).toHaveLength(0);
  });

  // The page sits at its URL start while the offer stands. Saving that on a
  // tab switch or on leaving overwrote the progress the dialog was offering.
  it("saves no progress while the offer is undecided", async () => {
    const fetchMock = mockMovieApi({
      progress: { progress_sec: 1500, duration_sec: 6000 },
    });
    await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    await screen.findByRole("dialog", { name: "Resume playback?" });
    const video = await movieVideo();
    Object.defineProperty(video, "currentTime", {
      configurable: true,
      get: () => 900,
    });

    act(() => {
      video.dispatchEvent(new Event("timeupdate"));
      window.dispatchEvent(new Event("pagehide"));
    });

    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/watch-progress`, "PUT"),
    ).toHaveLength(0);
  });

  it("resumes from the saved progress", async () => {
    mockMovieApi({ progress: { progress_sec: 1500, duration_sec: 6000 } });
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );

    const dialog = await screen.findByRole("dialog", {
      name: "Resume playback?",
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Resume" }));

    await waitFor(() => {
      const search = searchOf(router);
      expect(search.start).toBe(1500);
    });
  });
});

describe("movie play route HLS session", () => {
  beforeEach(() => {
    stubMediaElement();
    // jsdom has no MediaSource; native HLS fetches the manifest itself first.
    capabilities.nativeHls = true;
  });

  function manifestSessionIds(fetchMock: ReturnType<typeof mockMovieApi>) {
    return fetchMock.mock.calls
      .map(([input]) => requestURL(input))
      .filter((url) => url.includes("/hls/remux/playlist.m3u8"))
      .map((url) => new URL(url, "http://igloo.test").searchParams.get("playback_session"));
  }

  // A reloaded, restored, or duplicated tab used to reuse the id from
  // sessionStorage, so the closing tab's late stop request could tear down
  // the session the new page had just created.
  it("gives every page its own playback session", async () => {
    const fetchMock = mockMovieApi();
    const search = "mode=remux&audio_track=0&subtitle_track=off&start=900";

    const first = await renderMovieRoute(search);
    await waitFor(() => expect(manifestSessionIds(fetchMock)).toHaveLength(1));
    first.unmount();

    await renderMovieRoute(search);
    await waitFor(() => expect(manifestSessionIds(fetchMock)).toHaveLength(2));

    const [firstId, secondId] = manifestSessionIds(fetchMock);
    expect(firstId).toBeTruthy();
    expect(secondId).toBeTruthy();
    expect(secondId).not.toBe(firstId);
  });

  /**
   * Stops of this page's session: an earlier test's player, unmounted at its
   * cleanup, sends its own stop a tick later, into whichever fetch is current.
   */
  function stopRequests(fetchMock: ReturnType<typeof mockMovieApi>) {
    const [session] = manifestSessionIds(fetchMock);
    return fetchMock.mock.calls
      .filter(([input]) =>
        requestURL(input).startsWith(`/api/movies/${MOVIE_ID}/hls/session/stop?`),
      )
      .map(([input, init]) => ({
        session: new URL(requestURL(input), "http://igloo.test").searchParams.get(
          "playback_session",
        ),
        method: init?.method,
        keepalive: init?.keepalive,
      }))
      .filter((stop) => stop.session === session);
  }

  function pageHide(persisted: boolean) {
    const event = new Event("pagehide");
    Object.defineProperty(event, "persisted", { value: persisted });
    return event;
  }

  // Closing the tab or navigating away is the only goodbye a session gets
  // there; without it the transcode keeps its permit until the server's idle
  // timeout reaps it. A real-browser e2e test cannot see the request (it
  // leaves from an unloading page), so this is where it is held.
  it("stops its session with a keepalive request when the page is left", async () => {
    const fetchMock = mockMovieApi();
    await renderMovieRoute("mode=remux&audio_track=0&subtitle_track=off&start=900");
    await waitFor(() => expect(manifestSessionIds(fetchMock)).toHaveLength(1));

    act(() => {
      window.dispatchEvent(pageHide(false));
    });

    expect(stopRequests(fetchMock)).toEqual([
      { session: manifestSessionIds(fetchMock)[0], method: "POST", keepalive: true },
    ]);
  });

  it("keeps its session when the page only goes into the back/forward cache", async () => {
    const fetchMock = mockMovieApi();
    await renderMovieRoute("mode=remux&audio_track=0&subtitle_track=off&start=900");
    await waitFor(() => expect(manifestSessionIds(fetchMock)).toHaveLength(1));

    act(() => {
      window.dispatchEvent(pageHide(true));
    });

    expect(stopRequests(fetchMock)).toEqual([]);
  });

  it("stops its session when the player goes away", async () => {
    const fetchMock = mockMovieApi();
    const route = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    await waitFor(() => expect(manifestSessionIds(fetchMock)).toHaveLength(1));
    const [session] = manifestSessionIds(fetchMock);

    route.unmount();

    await waitFor(() =>
      expect(stopRequests(fetchMock)).toEqual([
        { session, method: "POST", keepalive: false },
      ]),
    );
  });
});

describe("movie play route pause during a source swap", () => {
  beforeEach(() => {
    stubMediaElement();
    // Native HLS: the element sits without a source while the replacement's
    // manifest is fetched, which is the window this is about.
    capabilities.nativeHls = true;
  });

  // Replacing a source pauses the element without a pause event, so the
  // controls kept showing Pause; pressing it played instead of pausing, and
  // the carried play started the new stream anyway.
  it("withdraws the play carried to the next source", async () => {
    const baseFetch = mockMovieApi();
    let releaseManifest: () => void = () => {};
    const heldManifest = new Promise<Response>((resolve) => {
      releaseManifest = () => resolve(new Response("#EXTM3U"));
    });
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = requestURL(input);
        const replacementManifest =
          url.includes("/hls/remux/playlist.m3u8") && !url.includes("start=890");
        if (replacementManifest) return heldManifest;
        return baseFetch(input, init);
      }),
    );

    await renderMovieRoute("mode=remux&audio_track=0&subtitle_track=off&start=900");
    const video = await movieVideo();
    await waitFor(() => expect(video.getAttribute("src")).toContain("start=890"));
    // jsdom never plays: a running play() is what turns `paused` false, and a
    // new load turns it back without firing `pause`.
    let paused = true;
    let readyState = 4;
    Object.defineProperty(video, "duration", {
      configurable: true,
      get: () => 5110,
    });
    act(() => {
      video.dispatchEvent(new Event("durationchange"));
    });
    Object.defineProperty(video, "paused", {
      configurable: true,
      get: () => paused,
    });
    Object.defineProperty(video, "readyState", {
      configurable: true,
      get: () => readyState,
    });
    playSpy().mockImplementation(async () => {
      paused = false;
      video.dispatchEvent(new Event("play"));
    });
    vi.mocked(window.HTMLMediaElement.prototype.load).mockImplementation(() => {
      paused = true;
      readyState = 0;
    });
    // The chrome re-renders across the swap, so each step looks it up again.
    const controls = () =>
      screen.getByRole("group", { name: "Playback controls" });
    await screen.findByRole("group", { name: "Playback controls" });

    await act(async () => {
      fireEvent.click(within(controls()).getByRole("button", { name: /^Play/ }));
    });
    expect(playSpy()).toHaveBeenCalledOnce();

    // A far seek rebases the session, which replaces the source.
    fireEvent.keyDown(screen.getByRole("slider", { name: /seek/i }), {
      key: "End",
    });
    await waitFor(() => expect(video.hasAttribute("src")).toBe(false));
    expect(
      within(controls()).getByRole("button", { name: /^Pause/ }),
    ).toBeInTheDocument();

    await act(async () => {
      fireEvent.click(within(controls()).getByRole("button", { name: /^Pause/ }));
    });
    await waitFor(() =>
      expect(
        within(controls()).getByRole("button", { name: /^Play/ }),
      ).toBeInTheDocument(),
    );

    await act(async () => {
      releaseManifest();
    });
    await waitFor(() => expect(video.hasAttribute("src")).toBe(true));
    reportCanPlay(video);

    expect(playSpy()).toHaveBeenCalledOnce();
  });
});

describe("movie play route exit during a source swap", () => {
  beforeEach(() => {
    stubMediaElement();
    capabilities.nativeHls = true;
  });

  // Leaving waits for the progress save. A play carried to the next source
  // (a rebase, or an hls.js media-error recovery) must not start it then.
  it("withdraws the carried play when the viewer leaves", async () => {
    const baseFetch = mockMovieApi();
    let releaseManifest: () => void = () => {};
    const heldManifest = new Promise<Response>((resolve) => {
      releaseManifest = () => resolve(new Response("#EXTM3U"));
    });
    let saveRequested = false;
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = requestURL(input);
        const replacementManifest =
          url.includes("/hls/remux/playlist.m3u8") && !url.includes("start=890");
        if (replacementManifest) return heldManifest;
        if (url.includes("/watch-progress") && init?.method === "PUT") {
          saveRequested = true;
          return new Promise<Response>(() => {});
        }
        return baseFetch(input, init);
      }),
    );

    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(video.getAttribute("src")).toContain("start=890"));
    let paused = true;
    let readyState = 4;
    Object.defineProperty(video, "duration", {
      configurable: true,
      get: () => 5110,
    });
    act(() => {
      video.dispatchEvent(new Event("durationchange"));
    });
    Object.defineProperty(video, "paused", {
      configurable: true,
      get: () => paused,
    });
    Object.defineProperty(video, "readyState", {
      configurable: true,
      get: () => readyState,
    });
    playSpy().mockImplementation(async () => {
      paused = false;
      video.dispatchEvent(new Event("play"));
    });
    vi.mocked(window.HTMLMediaElement.prototype.load).mockImplementation(() => {
      paused = true;
      readyState = 0;
    });
    const controls = await screen.findByRole("group", {
      name: "Playback controls",
    });
    await act(async () => {
      fireEvent.click(within(controls).getByRole("button", { name: /^Play/ }));
    });
    expect(playSpy()).toHaveBeenCalledOnce();

    fireEvent.keyDown(screen.getByRole("slider", { name: /seek/i }), {
      key: "End",
    });
    await waitFor(() => expect(video.hasAttribute("src")).toBe(false));

    act(() => {
      void router.navigate({ to: `/movies/${MOVIE_ID}` } as never);
    });
    await waitFor(() => expect(saveRequested).toBe(true));
    await act(async () => {
      releaseManifest();
    });
    await waitFor(() => expect(video.hasAttribute("src")).toBe(true));
    reportCanPlay(video);

    expect(playSpy()).toHaveBeenCalledOnce();
  });
});

describe("movie play route play button", () => {
  beforeEach(() => {
    stubMediaElement();
    capabilities.nativeHls = false;
  });

  async function pressPlay(rejection: DOMException) {
    mockMovieApi();
    playSpy().mockRejectedValue(rejection);
    await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    await movieVideo();
    const controls = await screen.findByRole("group", {
      name: "Playback controls",
    });
    await act(async () => {
      fireEvent.click(within(controls).getByRole("button", { name: /^Play/ }));
    });
  }

  // A restored tab's first press used to land here: the fresh session's
  // start correction replaced the source under the pending play.
  it("does not report a play the player's own source swap cut short", async () => {
    await pressPlay(
      new DOMException(
        "The play() request was interrupted by a new load request.",
        "AbortError",
      ),
    );

    expect(playSpy()).toHaveBeenCalledOnce();
    expect(screen.queryByText("Playback failed")).toBeNull();
    expect(
      screen.getByRole("region", { name: "Video player for Signal Fire" }),
    ).toBeInTheDocument();
  });

  it("still reports a play the browser refused", async () => {
    await pressPlay(
      new DOMException("play() is not allowed here.", "NotAllowedError"),
    );

    expect(await screen.findByText("Playback failed")).toBeInTheDocument();
    expect(
      screen.getByText(
        "Playback failed — the browser could not play this stream.",
      ),
    ).toBeInTheDocument();
  });

  // The browser rejects a pending play with NotSupportedError right after the
  // element's error event, which the direct-play fallback has just consumed.
  // Reporting the rejection raised the error screen over the remux stream the
  // fallback was switching to.
  it("lets the direct-play fallback take a pending play", async () => {
    mockMovieApi();
    capabilities.nativeHls = true;
    let rejectPlay: (reason: unknown) => void = () => {};
    playSpy().mockImplementation(
      () =>
        new Promise<void>((_resolve, reject) => {
          rejectPlay = reject;
        }),
    );
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    const controls = await screen.findByRole("group", {
      name: "Playback controls",
    });
    await act(async () => {
      fireEvent.click(within(controls).getByRole("button", { name: /^Play/ }));
    });

    vi.stubGlobal("MediaError", {
      MEDIA_ERR_ABORTED: 1,
      MEDIA_ERR_NETWORK: 2,
      MEDIA_ERR_DECODE: 3,
      MEDIA_ERR_SRC_NOT_SUPPORTED,
    });
    setMediaError(video, MEDIA_ERR_SRC_NOT_SUPPORTED);
    await act(async () => {
      video.dispatchEvent(new Event("error"));
      rejectPlay(
        new DOMException("The element has no supported sources.", "NotSupportedError"),
      );
    });

    await waitFor(() => {
      const search = searchOf(router);
      expect(search.mode).toBe("remux");
    });
    expect(screen.queryByText("Playback failed")).toBeNull();
    expect(
      screen.getByRole("region", { name: "Video player for Signal Fire" }),
    ).toBeInTheDocument();
  });
});

describe("movie play route with a malformed id", () => {
  beforeEach(() => {
    stubMediaElement();
  });

  it("reports the movie as not found without asking for it or its trailers", async () => {
    const fetchMock = mockMovieApi();

    await renderRoute(`/movies/abc/play?${FRESH_SEARCH}`, {
      wrapper: (children) => (
        <AudioPlayerProvider>{children}</AudioPlayerProvider>
      ),
    });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Movie not found",
    );
    // The zero sentinel reaches no movie endpoint: not the details, the
    // technical details, nor the trailer pre-roll the page opened into.
    const sentinelRequests = fetchMock.mock.calls
      .map(([input]) => requestURL(input))
      .filter(
        (url) =>
          url.startsWith("/api/movies/0/") || url === "/api/movies/details/0",
      );
    expect(sentinelRequests).toEqual([]);
  });
});

describe("movie play route technical details", () => {
  beforeEach(() => {
    stubMediaElement();
  });

  it("reports a failure instead of starting a stream, and plays after Try again", async () => {
    mockMovieApi({ failTechnicalDetailsOnce: true });

    await renderMovieRoute(FRESH_SEARCH);

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Playback failed");
    expect(alert).toHaveTextContent(
      "The movie's technical details could not be loaded.",
    );
    expect(document.querySelector("video")).toBeNull();

    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));

    expect(await movieVideo()).toBeInTheDocument();
    expect(screen.queryByText("Playback failed")).toBeNull();
  });
});

describe("movie play route Try again after a playback failure", () => {
  const MEDIA_ERR_NETWORK = 2;

  beforeEach(() => {
    stubMediaElement();
    capabilities.nativeHls = false;
    vi.stubGlobal("MediaError", {
      MEDIA_ERR_ABORTED: 1,
      MEDIA_ERR_NETWORK,
      MEDIA_ERR_DECODE,
      MEDIA_ERR_SRC_NOT_SUPPORTED,
    });
  });

  function watchTo(video: HTMLVideoElement, timeSec: number) {
    video.currentTime = timeSec;
    act(() => {
      video.dispatchEvent(new Event("timeupdate"));
    });
  }

  /** Seeks to the beginning by keyboard, which needs a loaded element. */
  function seekToStart(video: HTMLVideoElement) {
    Object.defineProperty(video, "readyState", {
      configurable: true,
      get: () => 4,
    });
    fireEvent.keyDown(document.body, { key: "Home" });
  }

  function reportMetadata(video: HTMLVideoElement) {
    act(() => {
      video.dispatchEvent(new Event("loadedmetadata"));
    });
  }

  /** Gives up, presses Try again, and answers with the remounted element. */
  async function failAndRetry(code: number) {
    const failed = await movieVideo();
    failMedia(failed, code);
    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    await waitFor(() => expect(document.querySelector("video")).not.toBe(failed));
    return movieVideo();
  }

  /** The `start` of each remux manifest asked for, in order. */
  function manifestStarts(fetchMock: ReturnType<typeof mockMovieApi>) {
    return fetchMock.mock.calls
      .map(([input]) => new URL(requestURL(input), "http://igloo.test"))
      .filter((url) => url.pathname.endsWith("/hls/remux/playlist.m3u8"))
      .map((url) => url.searchParams.get("start"));
  }

  async function openRemux(options?: MovieApiOptions) {
    capabilities.nativeHls = true;
    const fetchMock = mockMovieApi(options);
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    // The window opens a rewind before the URL start.
    await waitFor(() => expect(manifestStarts(fetchMock)).toEqual(["890"]));
    await waitFor(() => expect(video.getAttribute("src")).toContain("start="));
    return { fetchMock, router, video };
  }

  // The URL start is only rewritten by a rebase, so a direct play watched for
  // an hour still carried the start it opened with, and Try again reloaded
  // there with the resume offer already spent.
  it("restarts where the failure interrupted, not at the URL start", async () => {
    mockMovieApi();
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    watchTo(await movieVideo(), 4800.6);
    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    expect(searchOf(router).start).toBe(4800);
    expect(searchOf(router).mode).toBe("direct");
    reportMetadata(retried);
    expect(retried.currentTime).toBe(4800);
  });

  // Before metadata the element reports 0, which is not where the viewer was.
  it("keeps the URL start when the stream failed before it played", async () => {
    mockMovieApi();
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    watchTo(await movieVideo(), 0);

    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    reportMetadata(retried);
    expect(retried.currentTime).toBe(900);
    expect(searchOf(router).start).toBe(900);
  });

  // Offline, the URL change waits on the session check, and waiting for it
  // left the error up with a dead button. The retry goes ahead from the URL
  // start and the position waits for a press with the network back.
  it("retries without the URL change while offline, and keeps the position", async () => {
    mockMovieApi();
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    watchTo(await movieVideo(), 4800.6);

    onlineManager.setOnline(false);
    try {
      await failAndRetry(MEDIA_ERR_NETWORK);
      expect(searchOf(router).start).toBe(900);
    } finally {
      onlineManager.setOnline(true);
    }

    await failAndRetry(MEDIA_ERR_NETWORK);
    expect(searchOf(router).start).toBe(4800);
  });

  // A 0 the viewer chose is a position, unlike the 0 an unloaded element reads.
  it("restarts at the beginning the viewer had sought to", async () => {
    mockMovieApi();
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    watchTo(video, 4800.6);
    seekToStart(video);
    watchTo(video, 0);

    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    expect(searchOf(router).start).toBe(0);
    reportMetadata(retried);
    expect(retried.currentTime).toBe(0);
  });

  // Native controls (a fullscreen scrubber) seek the element directly, and a
  // seek to 0 then reads like an element that has not played.
  it("restarts at the beginning a native control sought to", async () => {
    mockMovieApi();
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    watchTo(video, 4800.6);
    video.currentTime = 0;
    act(() => {
      video.dispatchEvent(new Event("seeked"));
    });
    watchTo(video, 0);

    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    expect(searchOf(router).start).toBe(0);
    reportMetadata(retried);
    expect(retried.currentTime).toBe(0);
  });

  // The position change runs the session check, which with the server down
  // and the cached session stale replaced the player with the app's error
  // screen. The retry goes ahead from the URL start, as offline.
  it("retries from the URL start when the session check cannot reach the server", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    let reachable = true;
    mockMovieApi({
      authUser: () =>
        reachable ? jsonResponse(authUser()) : Promise.reject(new TypeError("Failed to fetch")),
    });
    const { queryClient, router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    watchTo(await movieVideo(), 4800.6);
    reachable = false;
    queryClient
      .getQueryCache()
      .find({ queryKey: [AUTH_USER_KEY] })!
      .setState({ dataUpdatedAt: 0 });

    await failAndRetry(MEDIA_ERR_NETWORK);
    expect(searchOf(router).start).toBe(900);
    expect(warn).toHaveBeenCalledExactlyOnceWith(
      "apiRequest failed: /api/auth/user",
      expect.any(TypeError),
    );

    // The failed check is asked again, not taken from the cache.
    reachable = true;
    await failAndRetry(MEDIA_ERR_NETWORK);
    expect(searchOf(router).start).toBe(4800);
  });

  // The session check is a wait the press did not have before; Back during it
  // must not have the position written onto the page the viewer went to.
  it("drops the retry when the viewer leaves during the session check", async () => {
    let held: Promise<Response> | null = null;
    let release!: () => void;
    mockMovieApi({
      authUser: () => held ?? jsonResponse(authUser()),
      onUnhandled: () => {},
    });
    const { queryClient, router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    watchTo(video, 4800.6);
    held = new Promise((resolve) => {
      release = () => resolve(jsonResponse(authUser()));
    });
    queryClient
      .getQueryCache()
      .find({ queryKey: [AUTH_USER_KEY] })!
      .setState({ dataUpdatedAt: 0 });

    failMedia(video, MEDIA_ERR_NETWORK);
    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));
    fireEvent.click(screen.getByRole("button", { name: /^Back/ }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/movies"));
    await act(async () => {
      held = null;
      release();
    });

    // Let a late navigation land if there were one.
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
    expect(router.state.location.pathname).toBe("/movies");
    expect(searchOf(router).start).toBeUndefined();
  });

  // History can also move to another start of the same film meanwhile.
  it("keeps a start the viewer moved to during the session check", async () => {
    let held: Promise<Response> | null = null;
    let release!: () => void;
    mockMovieApi({ authUser: () => held ?? jsonResponse(authUser()) });
    const { queryClient, router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    watchTo(video, 4800.6);
    held = new Promise((resolve) => {
      release = () => resolve(jsonResponse(authUser()));
    });
    queryClient
      .getQueryCache()
      .find({ queryKey: [AUTH_USER_KEY] })!
      .setState({ dataUpdatedAt: 0 });

    failMedia(video, MEDIA_ERR_NETWORK);
    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));
    // The navigation's own guard joins the held check, so it commits
    // only once the check answers.
    const moved = router.navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...prev, start: 1200 }),
    } as never);
    await act(async () => {
      held = null;
      release();
      await moved;
    });

    await act(() => new Promise((resolve) => setTimeout(resolve, 100)));
    expect(searchOf(router).start).toBe(1200);
  });

  it("still signs a viewer whose session ended out on Try again", async () => {
    let signedIn = true;
    mockMovieApi({
      authUser: () =>
        signedIn
          ? jsonResponse(authUser())
          : jsonResponse({ error: true, message: "unauthorized" }, 401),
    });
    const { queryClient, router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    watchTo(video, 4800.6);
    signedIn = false;
    queryClient
      .getQueryCache()
      .find({ queryKey: [AUTH_USER_KEY] })!
      .setState({ dataUpdatedAt: 0 });

    failMedia(video, MEDIA_ERR_NETWORK);
    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));

    await waitFor(() => expect(router.state.location.pathname).toBe("/login"));
  });

  // Resume moves the URL start while the playhead still says where the old
  // start left it. Taken from the playhead, Try again went back there.
  it("keeps a resume target the stream failed before reaching", async () => {
    mockMovieApi({ progress: { progress_sec: 1500, duration_sec: 6000 } });
    const { router } = await renderMovieRoute(
      "mode=direct&audio_track=0&subtitle_track=off&start=900",
    );
    const dialog = await screen.findByRole("dialog", {
      name: "Resume playback?",
    });
    watchTo(await movieVideo(), 900.4);
    fireEvent.click(within(dialog).getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(searchOf(router).start).toBe(1500));

    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    reportMetadata(retried);
    expect(retried.currentTime).toBe(1500);
    expect(searchOf(router).start).toBe(1500);
  });

  // An element that has not played reads the window's start, a rewind before
  // the URL start. Written to the URL, every failed attempt walked the start
  // another rewind back. A decode error, since native HLS reloads the session
  // by itself for a network error.
  it("keeps the URL start when an HLS window failed where it opens", async () => {
    const { fetchMock, router, video } = await openRemux();
    watchTo(video, 0);

    await failAndRetry(MEDIA_ERR_DECODE);

    await waitFor(() =>
      expect(manifestStarts(fetchMock)).toEqual(["890", "890"]),
    );
    expect(searchOf(router).start).toBe(900);
  });

  // The error cleared before the URL had the new start, so the remounted
  // player opened the old window first and a session was spent on it.
  it("restarts where an HLS window had played to, in one new window", async () => {
    const { fetchMock, router, video } = await openRemux();
    // Element time: the window opened at 890.
    watchTo(video, 610.2);

    await failAndRetry(MEDIA_ERR_DECODE);

    await waitFor(() =>
      expect(manifestStarts(fetchMock)).toEqual(["890", "1490"]),
    );
    expect(searchOf(router).start).toBe(1500);
  });

  // hls.js recovering from a media error, or any source reset, puts the
  // element back at the window's start for a moment.
  it("keeps the position through a reading of the window's start", async () => {
    const { router, video } = await openRemux();
    watchTo(video, 610.2);
    watchTo(video, 0);

    await failAndRetry(MEDIA_ERR_DECODE);

    expect(searchOf(router).start).toBe(1500);
  });

  // The window can open before the start it was asked for, and a position
  // between the two is a real one.
  it("keeps a position before the start the window was asked for", async () => {
    const { router, video } = await openRemux({ remuxActualStart: 880 });
    watchTo(video, 5.5);

    await failAndRetry(MEDIA_ERR_DECODE);

    expect(searchOf(router).start).toBe(885);
  });

  // The target is held while its rebase settles, with the old window still up.
  it("restarts at a far seek the window failed under", async () => {
    const { fetchMock, router, video } = await openRemux();
    watchTo(video, 610.2);
    seekToStart(video);
    // Still held: the old window is the one that fails.
    expect(searchOf(router).start).toBe(900);
    expect(manifestStarts(fetchMock)).toEqual(["890"]);

    await failAndRetry(MEDIA_ERR_DECODE);

    expect(searchOf(router).start).toBe(0);
  });

  // The old window plays on until the URL's new start has rendered, and its
  // reports came after the target was recorded.
  it("keeps a far seek's target over the old window's last reports", async () => {
    const { router, video } = await openRemux();
    watchTo(video, 610.2);
    const navigate = router.navigate.bind(router);
    vi.spyOn(router, "navigate").mockImplementation((options) => {
      const navigation = navigate(options);
      // The rebase has started and has not rendered.
      video.dispatchEvent(new Event("timeupdate"));
      return navigation;
    });

    seekToStart(video);
    await waitFor(() => expect(searchOf(router).start).toBe(0));
    vi.mocked(router.navigate).mockRestore();

    await failAndRetry(MEDIA_ERR_DECODE);

    expect(searchOf(router).start).toBe(0);
  });
});

describe("movie play route HEVC copy", () => {
  const hevcTechnicalDetails: MovieTechnicalDetailsResponse = {
    ...technicalDetails,
    movie: {
      ...technicalDetails.movie,
      file_name: "signal-fire.mkv",
      container: "matroska,webm",
      mime_type: "video/x-matroska",
    },
    video_streams: [
      videoStream({
        movie_id: MOVIE_ID,
        codec: "hevc",
        codec_profile: nullableString("Main 10"),
        bit_depth: nullableInt64(10),
        pixel_format: nullableString("yuv420p10le"),
      }),
    ],
  };

  beforeEach(() => {
    stubMediaElement();
    capabilities.nativeHls = true;
    capabilities.hevcCopy.decodesHevc = true;
    vi.stubGlobal("MediaError", {
      MEDIA_ERR_ABORTED: 1,
      MEDIA_ERR_NETWORK: 2,
      MEDIA_ERR_DECODE,
      MEDIA_ERR_SRC_NOT_SUPPORTED,
    });
  });

  function manifestUrls(fetchMock: ReturnType<typeof mockMovieApi>) {
    return fetchMock.mock.calls
      .map(([input]) => new URL(requestURL(input), "http://igloo.test"))
      .filter((url) => url.pathname.endsWith("/playlist.m3u8"));
  }

  it("declares HEVC on a remux of an HEVC file the browser decodes", async () => {
    const fetchMock = mockMovieApi({ technical: hevcTechnicalDetails });
    await renderMovieRoute("mode=remux&audio_track=0&subtitle_track=off&start=900");

    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    const [manifest] = manifestUrls(fetchMock);
    expect(manifest.pathname).toBe(`/api/movies/${MOVIE_ID}/hls/remux/playlist.m3u8`);
    expect(manifest.searchParams.get("video_codecs")).toBe("hevc");
  });

  it("declares nothing on a remux of an H.264 file", async () => {
    const fetchMock = mockMovieApi();
    await renderMovieRoute("mode=remux&audio_track=0&subtitle_track=off&start=900");

    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    expect(manifestUrls(fetchMock)[0].searchParams.has("video_codecs")).toBe(false);
  });

  it("switches to a transcode when the browser fails to decode the copy", async () => {
    const fetchMock = mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));

    failMedia(video, MEDIA_ERR_DECODE);

    await waitFor(() => {
      const search = searchOf(router);
      expect(search.mode).toBe("1080p_8mbps");
      expect(search.start).toBe(900);
    });
    expect(screen.queryByText("Playback failed")).toBeNull();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    const transcode = manifestUrls(fetchMock)[1];
    expect(transcode.pathname).toBe(
      `/api/movies/${MOVIE_ID}/hls/1080p_8mbps/playlist.m3u8`,
    );
    expect(transcode.searchParams.has("video_codecs")).toBe(false);
  });

  // An element that has not played reads its window's start, a rewind before
  // the URL start, and the switch went back there.
  it("switches at the URL start when the copy failed where its window opens", async () => {
    const fetchMock = mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    act(() => {
      video.dispatchEvent(new Event("timeupdate"));
    });

    failMedia(video, MEDIA_ERR_DECODE);

    await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
    expect(searchOf(router).start).toBe(900);
  });

  // A seek to the beginning is a known position, held while its rebase
  // settles; the switch went back to the URL start instead.
  it("switches at a beginning the viewer sought to before the copy failed", async () => {
    const fetchMock = mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    Object.defineProperty(video, "readyState", {
      configurable: true,
      get: () => 4,
    });
    fireEvent.keyDown(document.body, { key: "Home" });

    failMedia(video, MEDIA_ERR_DECODE);

    await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
    expect(searchOf(router).start).toBe(0);
  });

  it("cancels a session retry still waiting when it switches", async () => {
    const fetchMock = mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    const fail = (code: number) => failMedia(video, code);

    // The first lost session retries at once; the second waits its turn.
    fail(2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    // The waiting retry goes on the fake clock, so the test can run past it.
    vi.useFakeTimers({ shouldAdvanceTime: true });
    fail(2); // MEDIA_ERR_NETWORK
    fail(MEDIA_ERR_DECODE);
    await waitFor(() => {
      expect(searchOf(router).mode).toBe("1080p_8mbps");
      expect(manifestUrls(fetchMock)).toHaveLength(3);
    });

    // A retry that fired anyway would reload the new source.
    await act(() =>
      vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS + 300),
    );
    expect(searchOf(router).mode).toBe("1080p_8mbps");
    expect(manifestUrls(fetchMock)).toHaveLength(3);
  });

  it("recovers lost sessions again on coming back to the failed window", async () => {
    const fetchMock = mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    const fail = (code: number) => failMedia(video, code);
    const remuxManifests = () =>
      manifestUrls(fetchMock).filter((url) => url.pathname.includes("/remux/"));

    fail(MEDIA_ERR_DECODE);
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    // The viewer picks the original video again, at the same start.
    await act(() =>
      router.navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({
          ...prev,
          mode: "remux",
          start: 900,
        }),
      } as never),
    );
    await waitFor(() => expect(remuxManifests()).toHaveLength(2));

    fail(2); // MEDIA_ERR_NETWORK: a lost session under native HLS
    await waitFor(() => expect(remuxManifests()).toHaveLength(3));
  });

  it("ignores a lost session the failed stream reports during the switch", async () => {
    const fetchMock = mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    const setError = (code: number) => setMediaError(video, code);

    // Both land before the page renders the transcode.
    act(() => {
      setError(MEDIA_ERR_DECODE);
      video.dispatchEvent(new Event("error"));
      setError(2); // MEDIA_ERR_NETWORK: a lost session under native HLS
      video.dispatchEvent(new Event("error"));
    });

    await waitFor(() => {
      const search = searchOf(router);
      expect(search.mode).toBe("1080p_8mbps");
    });
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    const search = searchOf(router);
    expect(search.mode).toBe("1080p_8mbps");
    expect(
      manifestUrls(fetchMock).filter((url) => url.pathname.includes("/remux/")),
    ).toHaveLength(1);
  });

  it.each([
    ["keeps a paused viewer paused", false],
    ["keeps a playing viewer playing", true],
  ])("%s", async (_name, playing) => {
    const fetchMock = mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    setMediaError(video, MEDIA_ERR_DECODE);
    Object.defineProperty(video, "paused", {
      configurable: true,
      get: () => !playing,
    });

    act(() => {
      video.dispatchEvent(new Event("error"));
    });
    await waitFor(() => {
      const search = searchOf(router);
      expect(search.mode).toBe("1080p_8mbps");
    });
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    playSpy().mockClear();
    reportCanPlay(video);
    if (playing) {
      await waitFor(() => expect(playSpy()).toHaveBeenCalled());
    } else {
      expect(playSpy()).not.toHaveBeenCalled();
    }
  });

  describe("after an hls.js recovery", () => {
    beforeEach(() => {
      capabilities.nativeHls = false;
      fakeHls.supported = true;
      fakeHls.instances.length = 0;
    });
    afterEach(() => {
      fakeHls.supported = false;
    });

    const fatalMediaError = {
      type: "mediaError",
      details: "bufferAppendError",
      fatal: true,
    };

    // The recovery's reattach pauses the element without a `pause` event; a
    // second decode failure then switches to a transcode, which plays on only
    // if the viewer was still playing.
    it.each([
      ["plays the transcode for a viewer who was playing", [], true],
      ["leaves the transcode paused after a Pause during recovery", ["Pause"], false],
      // Stands in for a Play pressed just before the first error, whose queued
      // `play` event the reattach drops: the press itself counts.
      ["plays the transcode after a Pause and a Play during recovery", ["Pause", "Play"], true],
    ])("%s", async (_name, presses: string[], wantPlay) => {
      mockMovieApi({ technical: hevcTechnicalDetails });
      const { router } = await renderMovieRoute(
        "mode=remux&audio_track=0&subtitle_track=off&start=900",
      );
      const video = await movieVideo();
      await waitFor(() => expect(fakeHls.instances).toHaveLength(1));
      const hls = fakeHls.instances[0];
      let paused = false;
      Object.defineProperty(video, "paused", {
        configurable: true,
        get: () => paused,
      });
      act(() => {
        video.dispatchEvent(new Event("play"));
      });

      act(() => hls.trigger("hlsError", fatalMediaError));
      paused = true;
      for (const press of presses) {
        await act(async () => {
          fireEvent.click(screen.getByRole("button", { name: new RegExp(`^${press}`) }));
        });
      }
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(2));
      playSpy().mockClear();
      reportCanPlay(video);
      if (wantPlay) {
        await waitFor(() => expect(playSpy()).toHaveBeenCalled());
      } else {
        expect(playSpy()).not.toHaveBeenCalled();
      }
    });

    // hls.js snapshots the element before its reset; one that has not left
    // its clock's start reads the window's start there, a rewind before the
    // URL start (or 0), which is not a position.
    it.each([
      ["a window opened before the URL start", 900, 900],
      ["a window opened at 0", 5, 5],
    ])("switches at the URL start when the recovery caught an unmoved clock in %s", async (_name, start, want) => {
      mockMovieApi({ technical: hevcTechnicalDetails });
      const { router } = await renderMovieRoute(
        `mode=remux&audio_track=0&subtitle_track=off&start=${start}`,
      );
      await movieVideo();
      await waitFor(() => expect(fakeHls.instances).toHaveLength(1));
      const hls = fakeHls.instances[0];
      act(() => hls.trigger("hlsFragBuffered", {}));

      act(() => hls.trigger("hlsError", fatalMediaError));
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      expect(searchOf(router).start).toBe(want);
    });

    // A position the element played to is kept through the recovery.
    it("switches where the recovery caught a clock that had moved", async () => {
      mockMovieApi({ technical: hevcTechnicalDetails });
      const { router } = await renderMovieRoute(
        "mode=remux&audio_track=0&subtitle_track=off&start=900",
      );
      const video = await movieVideo();
      await waitFor(() => expect(fakeHls.instances).toHaveLength(1));
      const hls = fakeHls.instances[0];
      act(() => hls.trigger("hlsFragBuffered", {}));
      video.currentTime = 610.2;

      act(() => hls.trigger("hlsError", fatalMediaError));
      video.currentTime = 0;
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      expect(searchOf(router).start).toBe(1500);
    });

    // Defensive: a spec browser drops events queued before the reset, but
    // whatever arrives after a Pause that fired no `pause` event (it withdrew
    // the recovery's carried play), the controls follow the element.
    it("shows Play when a late play event follows a Pause", async () => {
      mockMovieApi({ technical: hevcTechnicalDetails });
      await renderMovieRoute(
        "mode=remux&audio_track=0&subtitle_track=off&start=900",
      );
      const video = await movieVideo();
      await waitFor(() => expect(fakeHls.instances).toHaveLength(1));
      const hls = fakeHls.instances[0];
      let paused = false;
      Object.defineProperty(video, "paused", {
        configurable: true,
        get: () => paused,
      });
      act(() => {
        video.dispatchEvent(new Event("play"));
      });

      act(() => hls.trigger("hlsError", fatalMediaError));
      paused = true;
      fireEvent.click(screen.getByRole("button", { name: /^Pause/ }));
      expect(screen.getByRole("button", { name: /^Play/ })).toBeInTheDocument();
      act(() => {
        video.dispatchEvent(new Event("play"));
      });

      expect(screen.getByRole("button", { name: /^Play/ })).toBeInTheDocument();
    });

    // The reattach's resume played, then the viewer paused: the `play` event
    // the resume queued runs after the Pause.
    it("keeps a Pause over a late play event from the recovery's resume", async () => {
      mockMovieApi({ technical: hevcTechnicalDetails });
      const { router } = await renderMovieRoute(
        "mode=remux&audio_track=0&subtitle_track=off&start=900",
      );
      const video = await movieVideo();
      await waitFor(() => expect(fakeHls.instances).toHaveLength(1));
      const hls = fakeHls.instances[0];
      let paused = false;
      Object.defineProperty(video, "paused", {
        configurable: true,
        get: () => paused,
      });
      act(() => {
        video.dispatchEvent(new Event("play"));
      });

      act(() => hls.trigger("hlsError", fatalMediaError));
      fireEvent.click(screen.getByRole("button", { name: /^Pause/ }));
      paused = true;
      act(() => {
        video.dispatchEvent(new Event("play"));
      });
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(2));
      playSpy().mockClear();
      reportCanPlay(video);
      expect(playSpy()).not.toHaveBeenCalled();
    });
  });

  it("does not blame HEVC when the server already transcoded the remux", async () => {
    const fetchMock = mockMovieApi({
      technical: hevcTechnicalDetails,
      remuxProfile: "1080p_8mbps",
    });
    await renderMovieRoute("mode=remux&audio_track=0&subtitle_track=off&start=900");
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    await screen.findByText(/remux unavailable/i);
    failMedia(video, MEDIA_ERR_DECODE);

    expect(
      (await screen.findAllByText(/Your browser couldn't play this stream\./)).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByText(/HEVC video/)).toBeNull();
  });

  it("falls back to 720p for a copy below every transcode tier", async () => {
    const fetchMock = mockMovieApi({
      technical: {
        ...hevcTechnicalDetails,
        video_streams: hevcTechnicalDetails.video_streams.map((stream) => ({
          ...stream,
          height: 576,
          width: 720,
        })),
      },
    });
    const { router } = await renderMovieRoute(
      "mode=remux&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));

    failMedia(video, MEDIA_ERR_DECODE);

    await waitFor(() => {
      const search = searchOf(router);
      expect(search.mode).toBe("720p_3mbps");
    });
    expect(screen.queryByText("Playback failed")).toBeNull();
  });

  it("reports a decode failure of a stream that declared no HEVC", async () => {
    capabilities.hevcCopy.decodesHevc = false;
    mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(
      "mode=1080p_8mbps&audio_track=0&subtitle_track=off&start=900",
    );
    const video = await movieVideo();

    failMedia(video, MEDIA_ERR_DECODE);

    expect(
      await screen.findByText("The browser could not decode this video stream."),
    ).toBeInTheDocument();
    const search = searchOf(router);
    expect(search.mode).toBe("1080p_8mbps");
  });
});
