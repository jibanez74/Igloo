import { focusManager, onlineManager, type QueryClient } from "@tanstack/react-query";
import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import {
  AUTH_USER_KEY,
  HLS_ACTUAL_START_HEADER,
  HLS_CAPACITY_RETRY_FALLBACK_SEC,
  HLS_EFFECTIVE_PROFILE_HEADER,
  HLS_KEEPALIVE_QUERY_PARAM,
  HLS_SEEK_SETTLE_MS,
  HLS_SESSION_KEEPALIVE_INTERVAL_MS,
  HLS_SESSION_LOST_MAX_ATTEMPTS,
  HLS_SESSION_LOST_MIN_INTERVAL_MS,
  MEDIA_ERR_DECODE,
  MEDIA_ERR_SRC_NOT_SUPPORTED,
} from "@/lib/constants";
import { libraryMovieDetailsQueryOpts } from "@/lib/query-opts";
import { forgetEndedSession } from "@/lib/session";
import type {
  LibraryMovieDetailsResponse,
  MovieTechnicalDetailsResponse,
} from "@/types/movies";
import type { PrerollTrailer } from "@/types/playback";
import {
  apiFailure,
  apiSuccess,
  deferred,
  deferredResponse,
  jsonResponse,
  requestURL,
  stubApi,
} from "../helpers/api";
import type { BrowserCapabilities } from "@/lib/browser-capabilities";
import {
  fireMediaError,
  setMediaError,
  stubMediaElement,
  stubMediaError,
} from "../helpers/dom";
import { authUser, nullableFloat64, nullableInt64, nullableString } from "../helpers/fixtures";
import { readDocumentHead, renderRoute } from "../helpers/render-route";
import {
  audioStream,
  movieTechnicalDetails,
  videoStream,
} from "../helpers/tech-details";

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
    src: string;
    media: HTMLMediaElement | null;
    latestLevelDetails: { live: boolean; edge: number } | null;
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
      BUFFER_NUDGE_ON_STALL: "bufferNudgeOnStall",
    };
    listeners = new Map<string, FakeHlsListener[]>();
    src = "";
    media: HTMLMediaElement | null = null;
    latestLevelDetails: { live: boolean; edge: number } | null = null;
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
    loadSource(src: string) {
      this.src = src;
    }
    attachMedia(media: HTMLMediaElement) {
      this.media = media;
    }
    recoverMediaError() {}
    startLoad() {}
    stopLoad() {}
    destroy() {}
  }
  return { default: FakeHls };
});

const MOVIE_ID = 7;
const PREROLL_PATH = `/api/movies/${MOVIE_ID}/preroll`;
const PROGRESS_PATH = `/api/movies/${MOVIE_ID}/watch-progress`;

/** The play URL's search for `mode` from `start`, on the default tracks. */
const playSearch = (mode: string, start: number) =>
  `mode=${mode}&audio_track=0&subtitle_track=off&start=${start}`;
const FRESH_SEARCH = playSearch("direct", 0);
const DIRECT_900 = playSearch("direct", 900);
const REMUX_900 = playSearch("remux", 900);

const searchOf = (router: { state: { location: { search: unknown } } }) =>
  router.state.location.search as Record<string, unknown>;

function renderMovieRoute(search: string, id: number | string = MOVIE_ID) {
  return renderRoute(`/movies/${id}/play?${search}`, {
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

const technicalDetails = movieTechnicalDetails({
  movie: {
    file_name: "signal-fire.mp4",
    size: 1024,
    run_time: nullableInt64(100),
    duration: nullableFloat64(6000),
  },
  video_streams: [videoStream({ movie_id: MOVIE_ID })],
  audio_streams: [audioStream({ movie_id: MOVIE_ID, is_default: true })],
});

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
  /** The answer to clearing the saved progress. */
  clearing?: Promise<Response>;
  /** The queue the preroll endpoint answers with; "fail" answers a 500. */
  preroll?: PrerollTrailer[] | "fail";
  progress?: { progress_sec: number; duration_sec: number };
  /** The first technical-details request answers a 503; later ones succeed. */
  failTechnicalDetailsOnce?: boolean;
  technical?: MovieTechnicalDetailsResponse;
  /** The file was changed; the technical details asked for from then on. */
  changedTo?: () => unknown;
  /** Holds back the answer to whether the file was changed. */
  fileCheck?: Promise<Response>;
  /** The X-Igloo-Effective-Profile the remux manifest answers with. */
  remuxProfile?: string;
  /** The X-Igloo-Actual-Start the remux manifest answers with. */
  remuxActualStart?: number;
  /** The remux session is gone when the first keepalive asks for it. */
  remuxSessionLost?: boolean;
  /** The same for the 1080p session. */
  transcodeSessionLost?: boolean;
  /** Answers `GET /api/auth/user` in place of the standard test user. */
  authUser?: () => unknown;
  /** Tolerates requests no route answers, for a test that leaves the player. */
  onUnhandled?: (request: string) => void;
};

function mockMovieApi(options: MovieApiOptions = {}) {
  let technicalDetailsRequests = 0;

  return stubApi({
    ...(options.authUser ? { "GET /api/auth/user": options.authUser } : {}),
    "/api/settings/playback": {
      settings: { profiles: [], server_upload_mbps: null },
    },
    [`/api/movies/details/${MOVIE_ID}`]: movieDetails,
    [`/api/movies/${MOVIE_ID}/technical-details`]: () => {
      technicalDetailsRequests += 1;
      if (options.failTechnicalDetailsOnce && technicalDetailsRequests === 1) {
        return jsonResponse(apiFailure("failed to read the movie's streams"), 503);
      }
      if (options.changedTo && technicalDetailsRequests > 1) return options.changedTo();
      return options.technical ?? technicalDetails;
    },
    // The page asks whether the file is still the one it began with.
    [`HEAD /api/movies/${MOVIE_ID}/stream`]: () =>
      options.fileCheck ?? new Response(null, { status: options.changedTo ? 409 : 200 }),
    [PREROLL_PATH]: () =>
      options.preroll === "fail"
        ? jsonResponse(apiFailure("failed to build the trailer queue"), 500)
        : { trailers: options.preroll ?? [] },
    [`DELETE ${PROGRESS_PATH}`]: () => options.clearing ?? { cleared: true },
    [`PUT ${PROGRESS_PATH}`]: { watched: false },
    [`GET ${PROGRESS_PATH}`]: options.progress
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
    [`GET /api/movies/${MOVIE_ID}/hls/remux/playlist.m3u8`]: ({ search }) =>
      options.remuxSessionLost && search.has(HLS_KEEPALIVE_QUERY_PARAM)
        ? new Response(null, { status: 404 })
        : new Response("#EXTM3U\n", {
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
    [`GET /api/movies/${MOVIE_ID}/hls/1080p_8mbps/playlist.m3u8`]: ({ search }) =>
      options.transcodeSessionLost && search.has(HLS_KEEPALIVE_QUERY_PARAM)
        ? new Response(null, { status: 404 })
        : new Response("#EXTM3U\n", {
            headers: { "Content-Type": "application/vnd.apple.mpegurl" },
          }),
    [`GET /api/movies/${MOVIE_ID}/hls/720p_3mbps/playlist.m3u8`]: () =>
      new Response("#EXTM3U\n", {
        headers: { "Content-Type": "application/vnd.apple.mpegurl" },
      }),
    [`POST /api/movies/${MOVIE_ID}/hls/session/stop`]: {},
  }, { shell: true, onUnhandled: options.onUnhandled });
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

/** The positions saved to the server, in order. */
const savedPositions = (fetchMock: ReturnType<typeof mockMovieApi>) =>
  requestsTo(fetchMock, PROGRESS_PATH, "PUT").map(
    ([, init]) => JSON.parse(String(init?.body)).progress_sec,
  );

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
  fireEvent.canPlay(video);
}

/** Overrides a property jsdom's media element cannot drive. */
function stubVideo(video: HTMLVideoElement, name: string, get: () => unknown) {
  Object.defineProperty(video, name, { configurable: true, get });
}

/** Seeks to the beginning by keyboard, which needs a loaded element. */
function seekToStart(video: HTMLVideoElement) {
  stubVideo(video, "readyState", () => 4);
  fireEvent.keyDown(document.body, { key: "Home" });
}

/** Makes the next session check ask the server again. */
function expireSessionCheck(queryClient: QueryClient) {
  queryClient
    .getQueryCache()
    .find({ queryKey: [AUTH_USER_KEY] })!
    .setState({ dataUpdatedAt: 0 });
}

/** A server that keeps the next session check, and so a navigation, waiting. */
function slowSessionCheck() {
  let held: Promise<Response> | null = null;
  let answer = () => {};
  return {
    authUser: () => held ?? jsonResponse(authUser()),
    hold(queryClient: QueryClient) {
      held = new Promise((resolve) => {
        answer = () => resolve(jsonResponse(authUser()));
      });
      expireSessionCheck(queryClient);
    },
    release: () =>
      act(async () => {
        held = null;
        answer();
      }),
  };
}

/** Keeps navigations waiting, as a slow session check does. Returns the release. */
function holdNavigations(router: Awaited<ReturnType<typeof renderMovieRoute>>["router"]) {
  const navigate = router.navigate.bind(router);
  let release = () => {};
  const released = new Promise<void>((resolve) => (release = resolve));
  vi.spyOn(router, "navigate").mockImplementation((options) =>
    released.then(() => navigate(options)),
  );
  return release;
}

describe("movie play route trailer pre-roll", () => {
  beforeEach(() => {
    stubMediaElement();
    youtubeClock.currentTime = 0;
    youtubeClock.duration = 120;
    capabilities.nativeHls = false;
  });

  it.each([
    { queue: "on an empty queue", preroll: [] },
    { queue: "when the queue request fails", preroll: "fail" as const },
  ])("starts the movie straight away, paused, $queue", async ({ preroll }) => {
    const fetchMock = mockMovieApi({ preroll });

    await renderMovieRoute(FRESH_SEARCH);

    await screen.findByRole("region", { name: "Video player for Signal Fire" });
    const video = await movieVideo();
    expect(prerollRegion()).toBeNull();
    // The backdrop fills the frame instead of a black box until play starts.
    expect(video).toHaveAttribute("poster", "/api/tmdb/images/w1280/backdrop.jpg");
    expect(requestsTo(fetchMock, PREROLL_PATH)).toHaveLength(1);

    // No trailer played, so nothing tells the movie to play on its own.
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
    // remux and arms autoplay for the replacement stream.
    stubMediaError();
    fireMediaError(warmed, MEDIA_ERR_SRC_NOT_SUPPORTED);
    await waitFor(() => expect(searchOf(router).mode).toBe("remux"));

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
    expect(requestsTo(fetchMock, PROGRESS_PATH, "PUT")).toHaveLength(0);

    fireEvent.click(screen.getByRole("button", { name: /^Start movie/ }));

    await movieVideo();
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
    await act(async () => {});
    expect(
      requestsTo(fetchMock, `/api/movies/${MOVIE_ID}/preroll`),
    ).toHaveLength(1);
    expect(region).toHaveTextContent("Glacier Run");
  });

  it("never asks for trailers when the play URL starts mid-movie", async () => {
    const fetchMock = mockMovieApi({ preroll: twoTrailers });

    await renderMovieRoute(DIRECT_900);

    await screen.findByRole("region", { name: "Video player for Signal Fire" });
    await movieVideo();
    expect(prerollRegion()).toBeNull();
    expect(requestsTo(fetchMock, PREROLL_PATH)).toHaveLength(0);
  });

  // Eligibility used to follow the live URL: seeking back to 0:00 rebases the
  // stream to start=0, which put a movie opened mid-way into the pre-roll and
  // unmounted the player in the middle of the film.
  it("never starts the trailers when a mid-movie page seeks back to the start", async () => {
    const fetchMock = mockMovieApi({ preroll: twoTrailers });
    capabilities.nativeHls = true;
    const { router } = await renderMovieRoute(REMUX_900);

    seekToStart(await movieVideo());
    await waitFor(() => expect(searchOf(router).start).toBe(0));

    expect(prerollRegion()).toBeNull();
    expect(requestsTo(fetchMock, PREROLL_PATH)).toHaveLength(0);
    expect(
      screen.getByRole("region", { name: "Video player for Signal Fire" }),
    ).toBeInTheDocument();
  });

  // A route opened with autoplay=true never runs the pre-roll, but the flag is
  // dropped from the URL once it has played, which made the movie eligible.
  it("never starts the trailers once a spent autoplay flag leaves the URL", async () => {
    const fetchMock = mockMovieApi({ preroll: twoTrailers });
    const { router } = await renderMovieRoute(`${FRESH_SEARCH}&autoplay=true`);

    reportCanPlay(await movieVideo());
    await waitFor(() => expect(searchOf(router).autoplay).toBeUndefined());

    expect(prerollRegion()).toBeNull();
    expect(requestsTo(fetchMock, PREROLL_PATH)).toHaveLength(0);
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
    await movieVideo();
    expect(prerollRegion()).toBeNull();
    expect(searchOf(router).start).toBe(900);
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
    expect(requestsTo(fetchMock, PROGRESS_PATH, "DELETE")).toHaveLength(1);
  });

  it("leaves the next reader's progress alone when the clearing answers late", async () => {
    const held = deferredResponse();
    mockMovieApi({
      progress: { progress_sec: 900, duration_sec: 6000 },
      clearing: held.promise,
    });
    const { queryClient } = await renderMovieRoute(FRESH_SEARCH);
    await screen.findByRole("dialog");
    fireEvent.click(screen.getByRole("button", { name: "Start from beginning" }));
    await screen.findByRole("button", { name: "Clearing progress..." });

    forgetEndedSession();
    const removed = vi.spyOn(queryClient, "removeQueries");
    await act(async () => held.resolve(jsonResponse(apiSuccess({ cleared: true }))));
    await act(() => new Promise(resolve => setTimeout(resolve, 0)));
    expect(removed).not.toHaveBeenCalled();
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
    const { router } = await renderMovieRoute(DIRECT_900);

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
    expect(searchOf(router).start).toBe(900);
    expect(requestsTo(fetchMock, PROGRESS_PATH, "DELETE")).toHaveLength(0);
  });

  // The page sits at its URL start while the offer stands. Saving that on a
  // tab switch or on leaving overwrote the progress the dialog was offering.
  it("saves no progress while the offer is undecided", async () => {
    const fetchMock = mockMovieApi({
      progress: { progress_sec: 1500, duration_sec: 6000 },
    });
    await renderMovieRoute(DIRECT_900);
    await screen.findByRole("dialog", { name: "Resume playback?" });
    const video = await movieVideo();
    stubVideo(video, "currentTime", () => 900);

    act(() => {
      video.dispatchEvent(new Event("timeupdate"));
      window.dispatchEvent(new Event("pagehide"));
    });

    expect(requestsTo(fetchMock, PROGRESS_PATH, "PUT")).toHaveLength(0);
  });

  it("resumes from the saved progress", async () => {
    mockMovieApi({ progress: { progress_sec: 1500, duration_sec: 6000 } });
    const { router } = await renderMovieRoute(DIRECT_900);

    const dialog = await screen.findByRole("dialog", {
      name: "Resume playback?",
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Resume" }));

    await waitFor(() => expect(searchOf(router).start).toBe(1500));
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

  /** Opens a remux at 900 and waits for its manifest. */
  async function openSession() {
    const fetchMock = mockMovieApi();
    const route = await renderMovieRoute(REMUX_900);
    await waitFor(() => expect(manifestSessionIds(fetchMock)).toHaveLength(1));
    return { fetchMock, route };
  }

  // A reloaded, restored, or duplicated tab used to reuse the id from
  // sessionStorage, so the closing tab's late stop request could tear down
  // the session the new page had just created.
  it("gives every page its own playback session", async () => {
    const { fetchMock, route: first } = await openSession();
    first.unmount();

    await renderMovieRoute(REMUX_900);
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

  // Closing the tab or navigating away is the only goodbye a session gets
  // there; without it the transcode keeps its permit until the server's idle
  // timeout reaps it. A real-browser e2e test cannot see the request (it
  // leaves from an unloading page), so this is where it is held.
  it.each([
    { name: "stops its session with a keepalive request when the page is left", persisted: false },
    { name: "keeps its session when the page only goes into the back/forward cache", persisted: true },
  ])("$name", async ({ persisted }) => {
    const { fetchMock } = await openSession();
    const pagehide = new Event("pagehide");
    Object.defineProperty(pagehide, "persisted", { value: persisted });

    fireEvent(window, pagehide);

    const [session] = manifestSessionIds(fetchMock);
    expect(stopRequests(fetchMock)).toEqual(
      persisted ? [] : [{ session, method: "POST", keepalive: true }],
    );
  });

  it("stops its session when the player goes away", async () => {
    const { fetchMock, route } = await openSession();
    const [session] = manifestSessionIds(fetchMock);

    route.unmount();

    await waitFor(() =>
      expect(stopRequests(fetchMock)).toEqual([
        { session, method: "POST", keepalive: false },
      ]),
    );
  });
});

/**
 * Opens a remux at 900, presses Play, and seeks far, which replaces the
 * source: the replacement's manifest is held until `finishSwap`. `intercept`
 * may answer any other request before the stubbed API does.
 */
async function playIntoSourceSwap(
  intercept: (url: string, init?: RequestInit) => Promise<Response> | undefined = () =>
    undefined,
) {
  const baseFetch = mockMovieApi();
  const heldManifest = deferredResponse();
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = requestURL(input);
      const replacementManifest =
        url.includes("/hls/remux/playlist.m3u8") && !url.includes("start=890");
      if (replacementManifest) return heldManifest.promise;
      return intercept(url, init) ?? baseFetch(input, init);
    }),
  );

  const { router } = await renderMovieRoute(REMUX_900);
  const video = await movieVideo();
  await waitFor(() => expect(video.getAttribute("src")).toContain("start=890"));
  // jsdom never plays: a running play() is what turns `paused` false, and a
  // new load turns it back without firing `pause`.
  let paused = true;
  let readyState = 4;
  stubVideo(video, "duration", () => 5110);
  fireEvent.durationChange(video);
  stubVideo(video, "paused", () => paused);
  stubVideo(video, "readyState", () => readyState);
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
  video.currentTime = 110;
  fireEvent.timeUpdate(video);

  // A far seek rebases the session, which replaces the source.
  fireEvent.keyDown(screen.getByRole("slider", { name: /seek/i }), {
    key: "End",
  });
  await waitFor(() => expect(video.hasAttribute("src")).toBe(false));

  async function finishSwap() {
    await act(async () => {
      heldManifest.resolve(new Response("#EXTM3U"));
    });
    await waitFor(() => expect(video.hasAttribute("src")).toBe(true));
    reportCanPlay(video);
  }
  return { router, controls, finishSwap };
}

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
    const { controls, finishSwap } = await playIntoSourceSwap();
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

    await finishSwap();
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
    let saveRequested = false;
    const { router, finishSwap } = await playIntoSourceSwap((url, init) => {
      if (!url.includes("/watch-progress") || init?.method !== "PUT") return undefined;
      saveRequested = true;
      return new Promise<Response>(() => {});
    });

    act(() => {
      void router.navigate({ to: `/movies/${MOVIE_ID}` } as never);
    });
    await waitFor(() => expect(saveRequested).toBe(true));
    await finishSwap();

    expect(playSpy()).toHaveBeenCalledOnce();
  });
});

describe("movie play route tab title", () => {
  beforeEach(() => {
    stubMediaElement();
    capabilities.nativeHls = false;
  });

  // The address names a mode, so the route's head was built without the movie.
  it("takes the movie's name without asking the router for a new page", async () => {
    mockMovieApi();
    const { router } = await renderMovieRoute(DIRECT_900);
    const loads = vi.fn();
    onTestFinished(router.subscribe("onBeforeLoad", loads));

    await movieVideo();

    expect(readDocumentHead().title).toBe("Playing Signal Fire - Igloo");
    // A load would run the session guard, whose failure takes the player down.
    expect(loads).not.toHaveBeenCalled();
  });

  it("keeps the name through a failed refetch and a change of mode", async () => {
    capabilities.nativeHls = true;
    mockMovieApi();
    const { queryClient, router } = await renderMovieRoute(DIRECT_900);
    await movieVideo();

    act(() => {
      queryClient.setQueryData(
        libraryMovieDetailsQueryOpts(Number(MOVIE_ID)).queryKey,
        apiFailure("The server is down."),
      );
    });
    await act(() =>
      router.navigate({ to: ".", search: { mode: "remux", start: 900 } }),
    );

    expect(router.state.location.search).toMatchObject({ mode: "remux" });
    expect(readDocumentHead().title).toBe("Playing Signal Fire - Igloo");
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
    await renderMovieRoute(DIRECT_900);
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
    const { router } = await renderMovieRoute(DIRECT_900);
    const video = await movieVideo();
    const controls = await screen.findByRole("group", {
      name: "Playback controls",
    });
    await act(async () => {
      fireEvent.click(within(controls).getByRole("button", { name: /^Play/ }));
    });

    stubMediaError();
    setMediaError(video, MEDIA_ERR_SRC_NOT_SUPPORTED);
    await act(async () => {
      video.dispatchEvent(new Event("error"));
      rejectPlay(
        new DOMException("The element has no supported sources.", "NotSupportedError"),
      );
    });

    await waitFor(() => expect(searchOf(router).mode).toBe("remux"));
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

    await renderMovieRoute(FRESH_SEARCH, "abc");

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Movie not found",
    );
    expect(readDocumentHead().title).toBe("Movie not found - Igloo");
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
    stubMediaError();
  });
  afterEach(() => {
    fakeHls.supported = false;
  });

  function watchTo(video: HTMLVideoElement, timeSec: number) {
    video.currentTime = timeSec;
    fireEvent.timeUpdate(video);
  }

  /** Opens a direct play at 900 and watches it to `watchedTo`, an hour in by default. */
  async function openDirect({
    watchedTo = 4800.6,
    ...options
  }: MovieApiOptions & { watchedTo?: number } = {}) {
    mockMovieApi(options);
    const route = await renderMovieRoute(DIRECT_900);
    const video = await movieVideo();
    watchTo(video, watchedTo);
    return { ...route, video };
  }

  /** Fails `video` with `code` and presses Try again on the error it raises. */
  async function failAndPressTryAgain(video: HTMLVideoElement, code: number) {
    fireMediaError(video, code);
    const alert = await screen.findByRole("alert");
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));
  }

  /** Gives up, presses Try again, and answers with the remounted element. */
  async function failAndRetry(code: number) {
    const failed = await movieVideo();
    await failAndPressTryAgain(failed, code);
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

  async function openRemux({
    startAt = 900,
    ...options
  }: MovieApiOptions & { startAt?: number } = {}) {
    capabilities.nativeHls = true;
    const fetchMock = mockMovieApi(options);
    const { queryClient, router } = await renderMovieRoute(playSearch("remux", startAt));
    const video = await movieVideo();
    // The window opens a rewind before the URL start.
    await waitFor(() => expect(manifestStarts(fetchMock)).toEqual([String(Math.max(0, startAt - 10))]));
    await waitFor(() => expect(video.getAttribute("src")).toContain("start="));
    return { fetchMock, queryClient, router, video, starts: () => manifestStarts(fetchMock) };
  }

  /** The remux at 900 through hls.js; `starts` are the sources attached. */
  async function openHlsJsRemux({ startAt = 900 } = {}) {
    fakeHls.supported = true;
    fakeHls.instances.length = 0;
    const fetchMock = mockMovieApi();
    const { router } = await renderMovieRoute(playSearch("remux", startAt));
    const video = await movieVideo();
    const starts = () =>
      fakeHls.instances
        .filter(({ media }) => media === video)
        .map(({ src }) => new URL(src, "http://igloo.test").searchParams.get("start"));
    await waitFor(() => expect(starts()).toEqual([`${Math.max(0, startAt - 10)}`]));
    return { fetchMock, router, video, starts };
  }

  it("skips at once in the first seconds of a title, and back, in the same stream", async () => {
    const { router, video } = await openHlsJsRemux({ startAt: 0 });
    fakeHls.instances[0].latestLevelDetails = { live: true, edge: 8 };
    stubVideo(video, "readyState", () => HTMLMediaElement.HAVE_ENOUGH_DATA);
    const manifests = fakeHls.instances.length;

    // The browser stops the element at what is written.
    fireEvent.click(screen.getByRole("button", { name: /forward/i }));
    expect(video.currentTime).toBe(10);
    fireEvent.click(screen.getByRole("button", { name: /backward/i }));
    expect(video.currentTime).toBe(0);
    await act(() => new Promise((done) => setTimeout(done, HLS_SEEK_SETTLE_MS + 50)));

    expect(video.currentTime).toBe(0);
    expect(fakeHls.instances).toHaveLength(manifests);
    expect(searchOf(router).start).toBe(0);
  });

  // The URL start is only rewritten by a rebase, so a direct play watched for
  // an hour still carried the start it opened with, and Try again reloaded
  // there with the resume offer already spent.
  it("restarts where the failure interrupted, not at the URL start", async () => {
    const { router } = await openDirect();
    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    expect(searchOf(router).start).toBe(4800);
    expect(searchOf(router).mode).toBe("direct");
    fireEvent.loadedMetadata(retried);
    expect(retried.currentTime).toBe(4800);
  });

  // Before metadata the element reports 0, which is not where the viewer was.
  it("keeps the URL start when the stream failed before it played", async () => {
    const { router } = await openDirect({ watchedTo: 0 });

    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    fireEvent.loadedMetadata(retried);
    expect(retried.currentTime).toBe(900);
    expect(searchOf(router).start).toBe(900);
  });

  // Offline, the URL change waits on the session check, and waiting for it
  // left the error up with a dead button. The retry goes ahead from the URL
  // start and the position waits for a press with the network back.
  it("retries without the URL change while offline, and keeps the position", async () => {
    const { router } = await openDirect();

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
    const { router, video } = await openDirect();
    seekToStart(video);
    watchTo(video, 0);

    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    expect(searchOf(router).start).toBe(0);
    fireEvent.loadedMetadata(retried);
    expect(retried.currentTime).toBe(0);
  });

  // Native controls (a fullscreen scrubber) seek the element directly, and a
  // seek to 0 then reads like an element that has not played.
  it("restarts at the beginning a native control sought to", async () => {
    const { router, video } = await openDirect();
    video.currentTime = 0;
    fireEvent.seeked(video);
    watchTo(video, 0);

    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    expect(searchOf(router).start).toBe(0);
    fireEvent.loadedMetadata(retried);
    expect(retried.currentTime).toBe(0);
  });

  // The position change runs the session check, which with the server down
  // and the cached session stale replaced the player with the app's error
  // screen. The retry goes ahead from the URL start, as offline.
  it("retries from the URL start when the session check cannot reach the server", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    let reachable = true;
    const { queryClient, router } = await openDirect({
      authUser: () =>
        reachable ? jsonResponse(authUser()) : Promise.reject(new TypeError("Failed to fetch")),
    });
    reachable = false;
    expireSessionCheck(queryClient);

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
    const sessionCheck = slowSessionCheck();
    const { queryClient, router, video } = await openDirect({
      authUser: sessionCheck.authUser,
      onUnhandled: () => {},
    });
    sessionCheck.hold(queryClient);

    await failAndPressTryAgain(video, MEDIA_ERR_NETWORK);
    fireEvent.click(screen.getByRole("button", { name: /^Back/ }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/movies"));
    await sessionCheck.release();

    // Let a late navigation land if there were one.
    await act(async () => {});
    await waitFor(() => expect(router.state.status).toBe("idle"));
    expect(router.state.location.pathname).toBe("/movies");
    expect(searchOf(router).start).toBeUndefined();
  });

  it("stops for a changed file, and one press plays the new one in its own tracks", async () => {
    const { router, video } = await openDirect({
      changedTo: () => ({
        ...technicalDetails,
        audio_streams: [audioStream({ movie_id: MOVIE_ID, is_default: true, codec: "dts" })],
      }),
    });
    fireMediaError(video, MEDIA_ERR_NETWORK);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "This video's file was changed on the server, so playback stopped.",
    );

    fireEvent.click(screen.getByRole("button", { name: "Try again" }));

    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    await waitFor(() => expect(searchOf(router)).toMatchObject({ mode: "remux", start: 4800 }));
  });

  it("keeps a late answer about the direct stream off the mode the viewer changed to", async () => {
    capabilities.nativeHls = true;
    const check = deferredResponse();
    const { router, video } = await openDirect({ fileCheck: check.promise });
    fireMediaError(video, MEDIA_ERR_NETWORK);
    await act(() => router.navigate({ to: ".", search: { mode: "remux", start: 4800 } }));
    await waitFor(() => expect(searchOf(router).mode).toBe("remux"));

    await act(async () => check.resolve(new Response(null, { status: 409 })));

    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("drops the retry of a changed file when the viewer leaves meanwhile", async () => {
    const details = deferred<unknown>();
    const { router, video } = await openDirect({
      changedTo: () => details.promise,
      onUnhandled: () => {},
    });
    await failAndPressTryAgain(video, MEDIA_ERR_NETWORK);
    fireEvent.click(screen.getByRole("button", { name: /^Back/ }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/movies"));
    details.resolve(technicalDetails);

    await act(async () => {});
    await waitFor(() => expect(router.state.status).toBe("idle"));
    expect(router.state.location.pathname).toBe("/movies");
  });

  // History can also move to another start of the same film meanwhile.
  it("keeps a start the viewer moved to during the session check", async () => {
    const sessionCheck = slowSessionCheck();
    const { queryClient, router, video } = await openDirect({
      authUser: sessionCheck.authUser,
    });
    sessionCheck.hold(queryClient);

    await failAndPressTryAgain(video, MEDIA_ERR_NETWORK);
    // The navigation's own guard joins the held check, so it commits
    // only once the check answers.
    const moved = router.navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...prev, start: 1200 }),
    } as never);
    await sessionCheck.release();
    await act(async () => {
      await moved;
    });

    await act(async () => {});
    expect(searchOf(router).start).toBe(1200);
  });

  it("still signs a viewer whose session ended out on Try again", async () => {
    let signedIn = true;
    const { queryClient, router, video } = await openDirect({
      authUser: () =>
        signedIn
          ? jsonResponse(authUser())
          : jsonResponse({ error: true, message: "unauthorized" }, 401),
    });
    signedIn = false;
    expireSessionCheck(queryClient);

    await failAndPressTryAgain(video, MEDIA_ERR_NETWORK);

    await waitFor(() => expect(router.state.location.pathname).toBe("/login"));
  });

  // Resume moves the URL start while the playhead still says where the old
  // start left it. Taken from the playhead, Try again went back there.
  it("keeps a resume target the stream failed before reaching", async () => {
    mockMovieApi({ progress: { progress_sec: 1500, duration_sec: 6000 } });
    const { router } = await renderMovieRoute(DIRECT_900);
    const dialog = await screen.findByRole("dialog", {
      name: "Resume playback?",
    });
    watchTo(await movieVideo(), 900.4);
    fireEvent.click(within(dialog).getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(searchOf(router).start).toBe(1500));

    const retried = await failAndRetry(MEDIA_ERR_NETWORK);

    fireEvent.loadedMetadata(retried);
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

  // The failing player reports where its element is, which a held seek leaves alone.
  it("restarts at a far seek the spent session retries gave up under", async () => {
    const { fetchMock, router, video } = await openRemux();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    for (let attempt = 1; attempt <= HLS_SESSION_LOST_MAX_ATTEMPTS; attempt += 1) {
      fireMediaError(video, MEDIA_ERR_NETWORK);
      await waitFor(() => expect(manifestStarts(fetchMock)).toHaveLength(attempt + 1));
      await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
    }
    // The reload cleared the failure, so the keyboard works again.
    stubVideo(video, "error", () => null);
    watchTo(video, 610.2);
    seekToStart(video);

    await failAndPressTryAgain(video, MEDIA_ERR_NETWORK);

    await waitFor(() => expect(searchOf(router).start).toBe(0));
  });

  /**
   * Play right after the end, with the element at `fromSec` by then. Browsers
   * differ on whether `seeking` comes before `play`.
   */
  function playAfterEnd(
    video: HTMLVideoElement,
    fromSec: number,
    { paused = false, seekingLast = false } = {},
  ) {
    let seeking = false;
    stubVideo(video, "seeking", () => seeking);
    stubVideo(video, "readyState", () => 4);
    act(() => {
      video.dispatchEvent(new Event("ended"));
      video.currentTime = fromSec;
      seeking = true;
      stubVideo(video, "paused", () => paused);
      for (const type of seekingLast ? ["play", "seeking"] : ["seeking", "play"]) {
        video.dispatchEvent(new Event(type));
      }
      seeking = false;
      video.dispatchEvent(new Event("seeked"));
    });
    // Nothing of the next source is loaded yet.
    stubVideo(video, "readyState", () => 0);
  }

  // The element starts over where its session does.
  it.each([
    ["seeking, then play", false, openRemux],
    ["play, then seeking", true, openRemux],
    ["through hls.js", false, openHlsJsRemux],
  ])("replays the title from its beginning after the end: %s", async (_name, seekingLast, open) => {
    const { fetchMock, router, video, starts } = await open();
    stubVideo(video, "duration", () => 6310);
    fireEvent.durationChange(video);
    playAfterEnd(video, 0, { seekingLast });

    expect(screen.getByRole("slider", { name: /seek/i })).toHaveAttribute(
      "aria-valuetext",
      expect.stringMatching(/^0 seconds of/),
    );
    expect(searchOf(router).start).toBe(900);

    await waitFor(() => expect(searchOf(router).start).toBe(0));
    await waitFor(() => expect(starts()).toEqual(["890", "0"]));
    playSpy().mockClear();
    reportCanPlay(video);
    await waitFor(() => expect(playSpy()).toHaveBeenCalled());

    // Watched to its end, then on from the beginning.
    watchTo(video, 45);
    fireEvent.pause(video);
    await waitFor(() => expect(savedPositions(fetchMock)).toEqual([6000, 45]));
  });

  it("stays watched when the stream ended early and the tab is closed", async () => {
    const { fetchMock, video } = await openRemux();
    stubVideo(video, "paused", () => false);
    fireEvent.play(video);
    // 94 percent of the stored duration.
    watchTo(video, 5640 - 890);
    endOldWindow(video);
    await waitFor(() => expect(savedPositions(fetchMock).at(-1)).toBe(6000));

    fireEvent(window, new Event("pagehide"));
    await act(() => new Promise((done) => setTimeout(done, HLS_SEEK_SETTLE_MS + 50)));

    expect(savedPositions(fetchMock).at(-1)).toBe(6000);
  });

  it.each([
    ["overtakes the press", true],
    ["comes while the beginning opens", false],
  ])("opens the beginning paused when a Pause %s", async (_name, overtakes) => {
    const { fetchMock, router, video } = await openRemux();
    const open = holdNavigations(router);
    const pause = () => {
      stubVideo(video, "paused", () => true);
      fireEvent.pause(video);
    };
    playAfterEnd(video, 0, { paused: overtakes });
    if (overtakes) pause();
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());
    // The old window's last word is not where the viewer is.
    fireEvent.timeUpdate(video);
    if (!overtakes) pause();
    playSpy().mockClear();
    await act(async () => open());
    await waitFor(() => expect(manifestStarts(fetchMock)).toEqual(["890", "0"]));
    expect(savedPositions(fetchMock)).not.toContain(890);

    reportCanPlay(video);
    // As long as a carried Play takes to arrive, and then some.
    await act(() => new Promise((done) => setTimeout(done, 100)));
    expect(playSpy()).not.toHaveBeenCalled();
  });

  it("saves nothing of the old window, whatever moves or ends it while the beginning opens", async () => {
    const { fetchMock, router, video } = await openRemux();
    const open = holdNavigations(router);
    playAfterEnd(video, 0);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    seekToStart(video);
    await act(() => new Promise((done) => setTimeout(done, HLS_SEEK_SETTLE_MS + 50)));
    // An element seek, as hls.js makes over a buffer gap.
    video.currentTime = 2;
    fireEvent.seeking(video);
    fireEvent.seeked(video);
    fireEvent.timeUpdate(video);
    fireEvent.pause(video);
    // A short tail reaches its end again.
    fireEvent.ended(video);
    await act(async () => open());

    expect(savedPositions(fetchMock)).toEqual([6000]);
  });

  it("plays the next window on after the browser pauses a hidden tab", async () => {
    const { fetchMock, router, video } = await openRemux();
    const open = holdNavigations(router);
    playAfterEnd(video, 0);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    stubVideo(video, "paused", () => true);
    fireEvent.pause(video);
    visibility.mockRestore();
    await act(async () => open());
    await waitFor(() => expect(manifestStarts(fetchMock)).toEqual(["890", "0"]));
    playSpy().mockClear();
    reportCanPlay(video);

    await waitFor(() => expect(playSpy()).toHaveBeenCalled());
  });

  it("saves where the viewer was when a seek had replaced the replay", async () => {
    const { fetchMock, router, video } = await openRemux();
    stubVideo(video, "duration", () => 6310);
    fireEvent.durationChange(video);
    playAfterEnd(video, 0);
    video.currentTime = 30;
    fireEvent.seeking(video);
    fireEvent.seeked(video);
    watchTo(video, 2110);

    const open = holdNavigations(router);
    seekToStart(video);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());
    fireEvent.timeUpdate(video);
    fireEvent.pause(video);
    await waitFor(() => expect(savedPositions(fetchMock)).toEqual([6000, 3000]));
    await act(async () => open());
  });

  it("opens where a seek went when the old window ends meanwhile", async () => {
    const { router, video } = await openRemux();
    const open = holdNavigations(router);
    seekToStart(video);
    fireEvent.keyDown(document.body, { key: "ArrowRight" });
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    playAfterEnd(video, 0);
    const settle = () => act(() => new Promise((done) => setTimeout(done, HLS_SEEK_SETTLE_MS + 50)));
    await settle();
    await act(async () => open());
    await settle();

    expect(router.navigate).toHaveBeenCalledOnce();
    expect(searchOf(router).start).toBe(10);
  });

  // hls.js applies a resume's start after the first Play can arrive.
  it("keeps the resume position of a first Play at the window's start", async () => {
    const { fetchMock, router, video } = await openRemux();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    video.currentTime = 0;
    stubVideo(video, "paused", () => false);
    fireEvent.play(video);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SEEK_SETTLE_MS));

    expect(searchOf(router).start).toBe(900);
    expect(manifestStarts(fetchMock)).toEqual(["890"]);
  });

  it("plays on from a native seek back made after the end", async () => {
    const { fetchMock, router, video } = await openRemux();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    playAfterEnd(video, 30);
    // The end is behind it: a later Play at the window's start stays there.
    video.currentTime = 0.5;
    fireEvent.play(video);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SEEK_SETTLE_MS));

    expect(searchOf(router).start).toBe(900);
    expect(manifestStarts(fetchMock)).toEqual(["890"]);
  });

  it.each([
    ["a direct play", () => openDirect()],
    ["a remux that landed there", () => openRemux({ startAt: 11, remuxActualStart: 0 })],
  ])("plays on from the title's first second after the end: %s", async (_name, open) => {
    const { video } = await open();
    playAfterEnd(video, 0.8);

    expect(video.currentTime).toBe(0.8);
  });

  function endOldWindow(video: HTMLVideoElement) {
    stubVideo(video, "paused", () => true);
    stubVideo(video, "ended", () => true);
    fireEvent.pause(video);
    fireEvent.ended(video);
    stubVideo(video, "ended", () => false);
    stubVideo(video, "readyState", () => 0);
  }

  // The old window plays on until the next one opens, and can end meanwhile.
  it("plays a far seek on when the old window ends before the next opens", async () => {
    const { router, video } = await openRemux();
    stubVideo(video, "paused", () => false);
    const open = holdNavigations(router);
    seekToStart(video);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());
    endOldWindow(video);
    playSpy().mockClear();
    open();

    await waitFor(() => expect(searchOf(router).start).toBe(0));
    reportCanPlay(video);
    await waitFor(() => expect(playSpy()).toHaveBeenCalled());
  });

  it("keeps a far seek's target when Play comes before its window has loaded", async () => {
    const { fetchMock, router, video } = await openRemux();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const open = holdNavigations(router);
    stubVideo(video, "seeking", () => true);
    video.currentTime = 1310;
    fireEvent.seeking(video);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());
    endOldWindow(video);
    await act(async () => open());
    await waitFor(() => expect(manifestStarts(fetchMock)).toEqual(["890", "2190"]));

    stubVideo(video, "seeking", () => false);
    video.currentTime = 0;
    stubVideo(video, "paused", () => false);
    fireEvent.play(video);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SEEK_SETTLE_MS));

    expect(searchOf(router).start).toBe(2200);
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

  describe("a seek while the stream changes", () => {
    const settle = () =>
      act(() => new Promise((done) => setTimeout(done, HLS_SEEK_SETTLE_MS + 50)));

    /** The remux at 900, playing at 1000, with an element that seeks as a browser's does. */
    async function openPlaying<Route extends Awaited<ReturnType<typeof openHlsJsRemux>>>(
      open: () => Promise<Route>,
    ) {
      const route = await open();
      const { video } = route;
      let seeking = false;
      stubVideo(video, "seeking", () => seeking);
      stubVideo(video, "readyState", () => 4);
      stubVideo(video, "duration", () => 5110);
      fireEvent.durationChange(video);
      stubVideo(video, "paused", () => false);
      fireEvent.play(video);
      watchTo(video, 110);
      /** A seek the element makes, by the browser's controls or by hls.js. */
      const moveElement = (elementSec: number, afterWrite = () => {}) => {
        seeking = true;
        video.currentTime = elementSec;
        afterWrite();
        fireEvent.seeking(video);
        seeking = false;
        fireEvent.timeUpdate(video);
        fireEvent.seeked(video);
      };
      const pageSeek = (titleSec: number) =>
        fireEvent.change(screen.getByRole("slider", { name: /seek/i }), {
          target: { value: String(titleSec) },
        });
      return { ...route, moveElement, pageSeek };
    }

    /** The same, with the page on its way to the title's beginning. */
    async function openLeaving(open: typeof openHlsJsRemux = openRemux) {
      const route = await openPlaying(open);
      const release = holdNavigations(route.router);
      seekToStart(route.video);
      await waitFor(() => expect(route.router.navigate).toHaveBeenCalledOnce());
      return { ...route, release };
    }

    it("saves what was played, not the target, when a Pause follows a far seek", async () => {
      const { fetchMock, router, video, pageSeek } = await openPlaying(openRemux);

      pageSeek(6000);
      expect(screen.getByRole("slider", { name: /seek/i })).toHaveValue("6000");
      fireEvent.pause(video);

      await waitFor(() => expect(savedPositions(fetchMock)).toEqual([1000]));
      await waitFor(() => expect(searchOf(router).start).toBe(6000));
      expect(savedPositions(fetchMock)).toEqual([1000]);
    });

    it("saves the target of a seek the stream can serve", async () => {
      const { fetchMock, video, pageSeek } = await openPlaying(openRemux);

      pageSeek(1060);
      fireEvent.pause(video);

      await waitFor(() => expect(savedPositions(fetchMock)).toEqual([1060]));
    });

    it("ignores the end of a stream that a far seek is about to leave, and plays on", async () => {
      const { fetchMock, router, video, pageSeek } = await openPlaying(openRemux);
      pageSeek(3000);
      endOldWindow(video);
      playSpy().mockClear();

      await waitFor(() => expect(searchOf(router).start).toBe(3000));
      await waitFor(() => expect(manifestStarts(fetchMock)).toEqual(["890", "2990"]));
      reportCanPlay(video);
      await waitFor(() => expect(playSpy()).toHaveBeenCalled());
      expect(savedPositions(fetchMock)).toEqual([]);
    });

    it("ignores the end of a stream while a far seek's next one opens", async () => {
      const { fetchMock, router, video, release } = await openLeaving();
      endOldWindow(video);
      await act(async () => release());

      await waitFor(() => expect(searchOf(router).start).toBe(0));
      expect(savedPositions(fetchMock)).toEqual([]);
    });

    it("ignores the end of a stream lost while a far seek waits", async () => {
      const { fetchMock, router, video, pageSeek } = await openPlaying(openRemux);
      const release = holdNavigations(router);
      pageSeek(3000);
      fireMediaError(video, MEDIA_ERR_NETWORK);
      await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());
      endOldWindow(video);
      await act(async () => release());

      await waitFor(() => expect(searchOf(router).start).toBe(3000));
      expect(savedPositions(fetchMock)).toEqual([]);
    });

    // The viewer has not gone anywhere: the title did end.
    it("counts the end that comes while a lost session's stream is replaced", async () => {
      const { fetchMock, router, video } = await openPlaying(openRemux);
      const release = holdNavigations(router);
      fireMediaError(video, MEDIA_ERR_NETWORK);
      await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());
      endOldWindow(video);

      await waitFor(() => expect(savedPositions(fetchMock).at(-1)).toBe(6000));
      playSpy().mockClear();
      await act(async () => release());
      await waitFor(() => expect(manifestStarts(fetchMock)).toEqual(["890", "990"]));
      reportCanPlay(video);
      await settle();
      expect(playSpy()).not.toHaveBeenCalled();
    });

    it.each(["the page's", "the browser's"])(
      "opens where a newer seek with %s controls went, though the old stream has it",
      async (controls) => {
        const { fetchMock, router, video, release, pageSeek, moveElement } = await openLeaving();

        const elementSec = video.currentTime;
        if (controls === "the page's") {
          pageSeek(960);
          // Browsers clamp a write to what a stream still growing has so far.
          expect(video.currentTime).toBe(elementSec);
        } else {
          moveElement(70);
        }
        await settle();
        await act(async () => release());

        await waitFor(() => expect(searchOf(router).start).toBe(960));
        await waitFor(() => expect(manifestStarts(fetchMock)).toEqual(["890", "950"]));
      },
    );

    it.each(["the page's", "the browser's"])(
      "opens where a seek with %s controls went as the next stream took over",
      async (controls) => {
        const { fetchMock, router, release, pageSeek, moveElement } = await openLeaving();

        if (controls === "the page's") pageSeek(960);
        else moveElement(70);
        await act(async () => release());

        await waitFor(() => expect(searchOf(router).start).toBe(960));
        await waitFor(() => expect(manifestStarts(fetchMock).at(-1)).toBe("950"));
      },
    );

    it("stays in the old stream for a seek back to its very start", async () => {
      const sessionCheck = slowSessionCheck();
      const { fetchMock, queryClient, router, video, pageSeek } = await openPlaying(() =>
        openRemux({ authUser: sessionCheck.authUser }),
      );
      sessionCheck.hold(queryClient);
      seekToStart(video);
      await waitFor(() => expect(router.state.status).toBe("pending"));

      pageSeek(900);
      await settle();
      await sessionCheck.release();
      await waitFor(() => expect(router.state.status).toBe("idle"));

      expect(searchOf(router).start).toBe(900);
      expect(manifestStarts(fetchMock)).toEqual(["890"]);
      expect(video.currentTime).toBe(10);
      // The change is off, so the stream serves its own seeks again.
      const navigate = vi.spyOn(router, "navigate");
      pageSeek(960);
      await settle();
      expect(navigate).not.toHaveBeenCalled();
    });

    it.each([
      ["", false],
      [" and its session is lost", true],
    ])("keeps a far seek when hls.js moves the old stream%s", async (_name, lost) => {
      const { router, moveElement, release } = await openLeaving(openHlsJsRemux);
      const hls = fakeHls.instances[0];
      const nudge = { type: "mediaError", details: "bufferNudgeOnStall", fatal: false };
      moveElement(110.1, () => hls.trigger("hlsError", nudge));
      if (lost) {
        const gone = { type: "networkError", details: "fragLoadError", fatal: true };
        act(() => hls.trigger("hlsError", { ...gone, response: { code: 404 } }));
      }
      await settle();
      await act(async () => release());
      await settle();

      expect(searchOf(router).start).toBe(0);
      expect(router.navigate).toHaveBeenCalledOnce();
    });

    it("goes to the old stream's start when the viewer seeks there after a far seek", async () => {
      const { fetchMock, router, video, pageSeek, moveElement } = await openPlaying(openRemux);
      endOldWindow(video);
      stubVideo(video, "readyState", () => 4);

      pageSeek(3000);
      moveElement(0);
      await settle();

      expect(searchOf(router).start).toBe(900);
      expect(manifestStarts(fetchMock)).toEqual(["890"]);
    });

    // Near the title's beginning, several starts share one stream.
    it("does not go back when a change called off has settled", async () => {
      const sessionCheck = slowSessionCheck();
      const { fetchMock, queryClient, router, video, pageSeek, moveElement } = await openPlaying(
        () => openRemux({ startAt: 5, authUser: sessionCheck.authUser }),
      );
      sessionCheck.hold(queryClient);
      pageSeek(3000);
      await waitFor(() => expect(router.state.status).toBe("pending"));
      pageSeek(7);
      await settle();
      expect(video.currentTime).toBe(7);
      moveElement(20);
      await sessionCheck.release();
      await waitFor(() => expect(router.state.status).toBe("idle"));

      expect(video.currentTime).toBe(20);
      expect(manifestStarts(fetchMock)).toEqual(["0"]);
    });

    it("goes to a seek made as a stream that serves it too took over", async () => {
      const { fetchMock, router, video, release, pageSeek } = await openLeaving();
      pageSeek(7);
      stubVideo(video, "readyState", () => 0);
      await act(async () => release());
      await waitFor(() => expect(manifestStarts(fetchMock)).toEqual(["890", "0"]));
      await settle();

      stubVideo(video, "readyState", () => 1);
      fireEvent.loadedMetadata(video);

      expect(searchOf(router).start).toBe(7);
      expect(video.currentTime).toBe(7);
    });

    it.each(["before", "after"])(
      "opens the place chosen after the end when Play comes %s the change starts",
      async (moment) => {
        const { fetchMock, router, video, pageSeek, moveElement } = await openPlaying(openRemux);
        endOldWindow(video);
        // Browsers can report the time once more after the end.
        stubVideo(video, "ended", () => true);
        fireEvent.timeUpdate(video);
        stubVideo(video, "ended", () => false);
        stubVideo(video, "readyState", () => 4);
        const release = holdNavigations(router);

        pageSeek(3000);
        if (moment === "after") await settle();
        stubVideo(video, "paused", () => false);
        moveElement(0, () => fireEvent.play(video));
        await settle();
        await act(async () => release());
        await settle();

        expect(searchOf(router).start).toBe(3000);
        expect(manifestStarts(fetchMock)).toEqual(["890", "2990"]);
      },
    );

    it.each(["the page's", "the browser's"])(
      "recovers at a seek with %s controls made before the stream had loaded",
      async (controls) => {
        const { router, video, starts } = await openHlsJsRemux();
        if (controls === "the page's") {
          fireEvent.click(screen.getByRole("button", { name: /forward/i }));
        } else {
          stubVideo(video, "seeking", () => true);
          video.currentTime = 20;
          fireEvent.seeking(video);
        }
        act(() =>
          fakeHls.instances[0].trigger("hlsError", {
            type: "networkError",
            details: "manifestLoadError",
            fatal: true,
            response: { code: 404 },
          }),
        );

        await waitFor(() => expect(starts()).toEqual(["890", "900"]));
        expect(searchOf(router).start).toBe(910);
      },
    );

    describe("at the server's stream limit", () => {
      const busy = {
        type: "networkError",
        details: "levelLoadError",
        fatal: true,
        response: { code: 503 },
      };

      /** Reports the limit for the stream that plays and lets the retry come due. */
      async function retryAtLimit(beforeRetry = () => {}) {
        act(() => fakeHls.instances.at(-1)!.trigger("hlsError", busy));
        expect(screen.getAllByText("Waiting for server capacity…")).not.toHaveLength(0);
        beforeRetry();
        await act(() => vi.advanceTimersByTimeAsync(HLS_CAPACITY_RETRY_FALLBACK_SEC * 1000));
      }

      it("opens the stream again where the viewer is", async () => {
        const { router, video, starts } = await openPlaying(openHlsJsRemux);
        watchTo(video, 610.2);
        vi.useFakeTimers({ shouldAdvanceTime: true });
        await retryAtLimit();

        await waitFor(() => expect(starts()).toEqual(["890", "1490"]));
        expect(searchOf(router).start).toBe(1500);
        // The request can wait for a slot, too.
        expect(screen.getAllByText("Waiting for server capacity…")).not.toHaveLength(0);
      });

      it("does not play the title's last seconds again when it ends before the retry opens", async () => {
        const { fetchMock, router, video, starts } = await openPlaying(openHlsJsRemux);
        watchTo(video, 5107);
        vi.useFakeTimers({ shouldAdvanceTime: true });
        const release = holdNavigations(router);
        await retryAtLimit();
        expect(router.navigate).toHaveBeenCalledOnce();
        watchTo(video, 5110);
        endOldWindow(video);
        await waitFor(() => expect(savedPositions(fetchMock).at(-1)).toBe(6000));

        playSpy().mockClear();
        await act(async () => release());
        await waitFor(() => expect(starts()).toEqual(["890", "5987"]));
        const hls = fakeHls.instances.at(-1)!;
        act(() => {
          hls.trigger("hlsManifestLoaded", {});
          hls.trigger("hlsManifestParsed", {});
        });
        reportCanPlay(video);
        await settle();

        expect(playSpy()).not.toHaveBeenCalled();
        fireEvent(window, new Event("pagehide"));
        expect(savedPositions(fetchMock).at(-1)).toBe(6000);

        fireEvent.play(video);
        await waitFor(() => expect(starts()).toEqual(["890", "5987", "0"]));
      });

      it("opens the stream again at a browser seek that followed a far one", async () => {
        const { router, video, pageSeek, starts } = await openPlaying(openHlsJsRemux);
        vi.useFakeTimers({ shouldAdvanceTime: true });
        await retryAtLimit(() => {
          vi.advanceTimersByTime(HLS_CAPACITY_RETRY_FALLBACK_SEC * 1000 - 100);
          pageSeek(3000);
          stubVideo(video, "seeking", () => true);
          video.currentTime = 200;
          fireEvent.seeking(video);
        });
        stubVideo(video, "seeking", () => false);
        await act(() => vi.advanceTimersByTimeAsync(1000));

        expect(searchOf(router).start).toBe(1090);
        expect(starts()).toEqual(["890", "1080"]);
      });

      it("still asks for the stream again when the viewer seeks back meanwhile", async () => {
        const { router, video, pageSeek, starts } = await openPlaying(openHlsJsRemux);
        watchTo(video, 610.2);
        vi.useFakeTimers({ shouldAdvanceTime: true });
        const release = holdNavigations(router);
        await retryAtLimit();
        expect(router.navigate).toHaveBeenCalledOnce();

        pageSeek(900);
        await act(() => vi.advanceTimersByTimeAsync(HLS_SEEK_SETTLE_MS));

        await waitFor(() => expect(starts()).toEqual(["890", "890"]));
        await act(async () => release());
      });

      it("asks for the same stream again at its start, without a navigation", async () => {
        const { router, starts } = await openHlsJsRemux();
        const navigate = vi.spyOn(router, "navigate");
        vi.useFakeTimers({ shouldAdvanceTime: true });
        await retryAtLimit();

        await waitFor(() => expect(starts()).toEqual(["890", "890"]));
        expect(navigate).not.toHaveBeenCalled();
      });
    });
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
    stubMediaError();
  });

  function manifestUrls(fetchMock: ReturnType<typeof mockMovieApi>) {
    return fetchMock.mock.calls
      .map(([input]) => new URL(requestURL(input), "http://igloo.test"))
      .filter((url) => url.pathname.endsWith("/playlist.m3u8"));
  }

  /** Opens a remux at 900, of the HEVC file unless `options` say otherwise. */
  async function openCopy(
    options: MovieApiOptions = { technical: hevcTechnicalDetails },
    path = REMUX_900,
  ) {
    const fetchMock = mockMovieApi(options);
    const { queryClient, router } = await renderMovieRoute(path);
    const video = await movieVideo();
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(1));
    return { fetchMock, queryClient, router, video };
  }

  it("declares HEVC on a remux of an HEVC file the browser decodes", async () => {
    const { fetchMock } = await openCopy();

    const [manifest] = manifestUrls(fetchMock);
    expect(manifest.pathname).toBe(`/api/movies/${MOVIE_ID}/hls/remux/playlist.m3u8`);
    expect(manifest.searchParams.get("video_codecs")).toBe("hevc");
  });

  it("declares nothing on a remux of an H.264 file", async () => {
    const { fetchMock } = await openCopy({});

    expect(manifestUrls(fetchMock)[0].searchParams.has("video_codecs")).toBe(false);
  });

  it("switches to a transcode when the browser fails to decode the copy", async () => {
    const { fetchMock, router, video } = await openCopy();

    fireMediaError(video, MEDIA_ERR_DECODE);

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
    const { router, video } = await openCopy();
    fireEvent.timeUpdate(video);

    fireMediaError(video, MEDIA_ERR_DECODE);

    await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
    expect(searchOf(router).start).toBe(900);
  });

  // A seek to the beginning is a known position, held while its rebase
  // settles; the switch went back to the URL start instead.
  it("switches at a beginning the viewer sought to before the copy failed", async () => {
    const { router, video } = await openCopy();
    seekToStart(video);

    fireMediaError(video, MEDIA_ERR_DECODE);

    await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
    expect(searchOf(router).start).toBe(0);
  });

  it("cancels a session retry still waiting when it switches", async () => {
    const { fetchMock, router, video } = await openCopy();
    const fail = (code: number) => fireMediaError(video, code);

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

  // Element times: the session opens at 890, a rewind before the URL start.
  it.each([
    { seek: "still settling", waitedMs: HLS_SESSION_LOST_MIN_INTERVAL_MS - 200, toSec: 2010, start: 2900 },
    { seek: "that already rebased", waitedMs: 100, toSec: 2010, start: 2900, onlyRebase: true },
    { seek: "the dead session cannot finish", waitedMs: 100, toSec: 70, start: 960 },
  ])("keeps a native seek $seek when a waiting session retry comes due", async ({
    waitedMs,
    toSec,
    start,
    onlyRebase = false,
  }) => {
    const { fetchMock, router, video } = await openCopy();
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    vi.useFakeTimers({ shouldAdvanceTime: true });
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await act(() => vi.advanceTimersByTimeAsync(waitedMs));

    stubVideo(video, "seeking", () => true);
    video.currentTime = toSec;
    fireEvent.seeking(video);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS + 300));

    expect(searchOf(router).start).toBe(start);
    // A retry that fired after the rebase would open one more window.
    if (onlyRebase) expect(manifestUrls(fetchMock)).toHaveLength(3);
  });

  // The rebase replaces the waiting retry, and changes no stream URL here.
  it("reopens a lost session once for a seek to its window's start", async () => {
    const { fetchMock, router, video } = await openCopy({
      technical: hevcTechnicalDetails,
      remuxActualStart: 700,
    });
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    video.currentTime = 5;
    fireEvent(video, new Event("seeked"));
    vi.useFakeTimers({ shouldAdvanceTime: true });
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK

    stubVideo(video, "seeking", () => true);
    video.currentTime = 200;
    fireEvent.seeking(video);
    await act(() => vi.advanceTimersByTimeAsync(400));
    expect(manifestUrls(fetchMock)).toHaveLength(3);

    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
    expect(manifestUrls(fetchMock)).toHaveLength(3);
    expect(searchOf(router).start).toBe(900);
  });

  it.each([
    { seek: "outside the window", elementSec: 1010, opensAt: 4000 },
    { seek: "outside the window, emptied since,", elementSec: 1010, opensAt: 4000, emptied: true },
    { seek: "inside the window", elementSec: 70, opensAt: 3060 },
  ])("opens a seek $seek the spent retries gave up on with Try again", async ({
    elementSec,
    opensAt,
    emptied = false,
  }) => {
    const { fetchMock, router, video } = await openCopy();
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    vi.useFakeTimers({ shouldAdvanceTime: true });
    stubVideo(video, "seeking", () => true);
    /** Loses the session again, and seeks before its retry comes due. */
    const loseAndSeek = async (elementSec: number, emptied = false) => {
      fireMediaError(video, 2); // MEDIA_ERR_NETWORK
      video.currentTime = elementSec;
      fireEvent.seeking(video);
      if (emptied) {
        stubVideo(video, "seeking", () => false);
        video.currentTime = 0;
      }
      await act(() => vi.advanceTimersByTimeAsync(400));
    };

    await loseAndSeek(1110);
    expect(searchOf(router).start).toBe(2000);
    await loseAndSeek(1010);
    expect(searchOf(router).start).toBe(3000);
    await loseAndSeek(elementSec, emptied);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
    const alert = await screen.findByRole("alert");
    expect(manifestUrls(fetchMock)).toHaveLength(4);
    fireEvent.click(within(alert).getByRole("button", { name: "Try again" }));

    await waitFor(() => expect(searchOf(router).start).toBe(opensAt));
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(5));
  });

  const windowStarts = (fetchMock: ReturnType<typeof mockMovieApi>) =>
    manifestUrls(fetchMock).map((url) => url.searchParams.get("start"));

  // A reload of the same window opens it again without waiting for the URL.
  it("recovers a second loss while the first recovery's URL is still changing", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy();
    const open = holdNavigations(router);

    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    video.currentTime = 70;
    fireEvent(video, new Event("seeked"));
    fireMediaError(video, 2);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
    await act(async () => open());

    await waitFor(() => expect(searchOf(router).start).toBe(960));
    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890", "950"]));
  });

  it("opens a held seek once when a waiting recovery takes it", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy();
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890"]));
    fireMediaError(video, 2);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS - 200));
    // The keyboard works again.
    stubVideo(video, "error", () => null);
    seekToStart(video);

    await act(() => vi.advanceTimersByTimeAsync(200));
    await waitFor(() => expect(searchOf(router).start).toBe(0));
    await waitFor(() => expect(windowStarts(fetchMock).at(-1)).toBe("0"));
    await act(() => vi.advanceTimersByTimeAsync(1000));

    expect(windowStarts(fetchMock)).toEqual(["890", "890", "0"]);
  });

  it.each([
    ["is aborted", 1], // MEDIA_ERR_ABORTED
    ["no longer decodes", MEDIA_ERR_DECODE],
  ])("opens a recovery's window in its mode though the old stream %s meanwhile", async (_name, code) => {
    const { fetchMock, router, video } = await openCopy();
    const open = holdNavigations(router);
    stubVideo(video, "readyState", () => 4);
    video.currentTime = 70;
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    fireMediaError(video, code);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await act(async () => open());

    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "950"]));
    expect(searchOf(router).mode).toBe("remux");
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows the old stream's error at once while the change waits offline", async () => {
    const { router, video } = await openCopy();
    const open = holdNavigations(router);
    seekToStart(video);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    onlineManager.setOnline(false);
    onTestFinished(() => onlineManager.setOnline(true));
    fireMediaError(video, 1); // MEDIA_ERR_ABORTED

    expect(screen.getByRole("alert")).toHaveTextContent(/interrupted/);
    await act(async () => open());
  });

  it("shows the old stream's error once the change away from it fails", async () => {
    const { router, video } = await openCopy();
    let fail = () => {};
    vi.spyOn(router, "navigate").mockReturnValue(new Promise((resolve) => (fail = resolve)));
    seekToStart(video);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    fireMediaError(video, 1); // MEDIA_ERR_ABORTED
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    await act(async () => fail());

    expect(await screen.findByRole("alert")).toHaveTextContent(/interrupted/);
  });

  // The copy runs half a second past the 6000 seconds the title is given.
  it.each(["a waiting recovery", "a loss"])(
    "opens one window for a seek past the title's end that %s takes",
    async (taker) => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { fetchMock, router, video } = await openCopy();
      stubVideo(video, "readyState", () => 4);
      if (taker === "a waiting recovery") {
        video.currentTime = 10;
        fireMediaError(video, 2); // MEDIA_ERR_NETWORK
        await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890"]));
        fireMediaError(video, 2);
        await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS - 200));
      }
      const open = holdNavigations(router);
      video.currentTime = 5110.5;
      fireEvent.seeking(video);
      if (taker === "a loss") fireMediaError(video, 2);

      await act(() => vi.advanceTimersByTimeAsync(1000));

      expect(router.navigate).toHaveBeenCalledOnce();
      await act(async () => open());
      await waitFor(() => expect(searchOf(router).start).toBe(6000));
    },
  );

  // The seek is still settling when the recovery's stream takes over.
  it.each([
    { seek: "a far one", elementSec: 2110, start: 3000, windows: ["890", "890", "896", "2990"] },
    { seek: "the one the recovery took", elementSec: 16, start: 906, windows: ["890", "890", "896"] },
  ])("opens $seek made while a recovery's URL changes", async ({ elementSec, start, windows }) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy();
    stubVideo(video, "readyState", () => 4);
    video.currentTime = 10;
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890"]));
    fireMediaError(video, 2);
    video.currentTime = 16;
    fireEvent.seeking(video);
    const open = holdNavigations(router);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
    expect(router.navigate).toHaveBeenCalledOnce();

    video.currentTime = elementSec;
    fireEvent.seeking(video);
    await act(async () => open());

    await waitFor(() => expect(searchOf(router).start).toBe(start));
    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(windows));
    await act(() => vi.advanceTimersByTimeAsync(1000));
    expect(windowStarts(fetchMock)).toEqual(windows);
  });

  it("reloads a window once when its start loses a fraction with the session", async () => {
    const { fetchMock, router, video } = await openCopy(undefined, REMUX_900.replace("900", "900.5"));

    fireMediaError(video, 2); // MEDIA_ERR_NETWORK

    await waitFor(() => expect(searchOf(router).start).toBe(900));
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    expect(manifestUrls(fetchMock).map((url) => url.searchParams.get("play_offset"))).toEqual([
      "11",
      "10",
    ]);
  });

  // Both starts open the same window, whose reload does not wait for the URL.
  it("starts at zero for a seek there that a waiting recovery takes", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy(undefined, REMUX_900.replace("900", "8"));
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    fireMediaError(video, 2);
    stubVideo(video, "seeking", () => true);
    video.currentTime = 0;
    fireEvent.seeking(video);
    const open = holdNavigations(router);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(3));

    stubVideo(video, "seeking", () => false);
    fireEvent.loadedMetadata(video);
    expect(video.currentTime).toBe(0);
    await act(async () => open());

    await waitFor(() => expect(searchOf(router).start).toBe(0));
    expect(video.currentTime).toBe(0);
    expect(manifestUrls(fetchMock)).toHaveLength(3);

    stubVideo(video, "seeking", () => true);
    video.currentTime = 960;
    fireEvent.seeking(video);
    await act(() => vi.advanceTimersByTimeAsync(1000));
    await waitFor(() => expect(windowStarts(fetchMock).at(-1)).toBe("950"));
    fireEvent.loadedMetadata(video);
    expect(video.currentTime).toBe(10);
  });

  // The switch goes back to the start the URL has kept all along.
  it("starts a transcode where the viewer is, not at the start a retry brought", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy(undefined, REMUX_900.replace("900", "10"));
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    fireMediaError(video, 2);
    stubVideo(video, "seeking", () => true);
    video.currentTime = 0;
    fireEvent.seeking(video);
    const open = holdNavigations(router);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(3));
    stubVideo(video, "seeking", () => false);
    stubVideo(video, "error", () => null);
    fireEvent.loadedMetadata(video);
    expect(video.currentTime).toBe(0);
    video.currentTime = 10;
    fireEvent(video, new Event("seeked"));
    fireEvent.timeUpdate(video);

    vi.mocked(router.navigate).mockRestore();
    fireMediaError(video, MEDIA_ERR_DECODE);
    await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(4));
    expect(searchOf(router).start).toBe(10);
    video.currentTime = 0;
    fireEvent.loadedMetadata(video);

    expect(video.currentTime).toBe(10);
    await act(async () => open());
  });

  // The element has the newer seek before its event comes.
  it("recovers at a native seek made after a held one", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy();
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890"]));
    fireMediaError(video, 2);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS - 200));
    stubVideo(video, "error", () => null);
    seekToStart(video);
    stubVideo(video, "seeking", () => true);
    video.currentTime = 70;

    await act(() => vi.advanceTimersByTimeAsync(200));
    await waitFor(() => expect(searchOf(router).start).toBe(960));
    stubVideo(video, "seeking", () => false);
    await act(() => vi.advanceTimersByTimeAsync(1000));

    expect(windowStarts(fetchMock)).toEqual(["890", "890", "950"]);
  });

  it("opens a recovery once though the lost source reports again", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy();
    stubVideo(video, "readyState", () => 4);
    stubVideo(video, "seeking", () => true);
    video.currentTime = 70;
    fireEvent.seeking(video);
    const open = holdNavigations(router);

    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    fireMediaError(video, 2);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
    await act(async () => open());

    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "950"]));
    expect(router.navigate).toHaveBeenCalledOnce();
  });

  // The older seek is due while the recovery at the newer one still waits.
  it.each([
    { older: "held", seekFirst: seekToStart },
    {
      older: "native",
      seekFirst: (video: HTMLVideoElement) => {
        stubVideo(video, "seeking", () => true);
        video.currentTime = 2000;
        fireEvent.seeking(video);
      },
    },
  ])("drops a $older seek when the element already has a newer one", async ({ seekFirst }) => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy();
    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890"]));
    fireMediaError(video, 2);
    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS - 200));
    stubVideo(video, "error", () => null);
    const open = holdNavigations(router);
    seekFirst(video);
    stubVideo(video, "seeking", () => true);
    video.currentTime = 70;

    await act(() => vi.advanceTimersByTimeAsync(1000));
    fireEvent.seeking(video);
    await act(async () => open());
    await act(() => vi.advanceTimersByTimeAsync(1000));

    await waitFor(() => expect(searchOf(router).start).toBe(960));
    expect(windowStarts(fetchMock)).toEqual(["890", "890", "950"]);
  });

  it("recovers at the playhead without opening the lost window again", async () => {
    const { fetchMock, video } = await openCopy();
    stubVideo(video, "readyState", () => 4);
    video.currentTime = 110;

    fireMediaError(video, 2); // MEDIA_ERR_NETWORK

    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "990"]));
  });

  // Such a seek leaves the stream URL as it is, so its source stays up.
  it("recovers a loss that comes while a seek to the window's start settles", async () => {
    const { fetchMock, router, video } = await openCopy({
      technical: hevcTechnicalDetails,
      remuxActualStart: 700,
    });
    video.currentTime = 5;
    fireEvent(video, new Event("seeked"));
    const open = holdNavigations(router);
    stubVideo(video, "seeking", () => true);
    video.currentTime = 200;
    fireEvent.seeking(video);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    fireMediaError(video, 2); // MEDIA_ERR_NETWORK

    await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890"]));
    await act(async () => open());
  });

  describe("a native seek whose window waits on a session check", () => {
    /** Plays at 705 of 6000 in a window asked for at 890 that landed at 700. */
    async function openEarlyLanding() {
      const sessionCheck = slowSessionCheck();
      const route = await openCopy({
        technical: hevcTechnicalDetails,
        remuxActualStart: 700,
        authUser: sessionCheck.authUser,
      });
      const { video } = route;
      let seeking = false;
      stubVideo(video, "seeking", () => seeking);
      stubVideo(video, "readyState", () => 4);
      stubVideo(video, "duration", () => 5300);
      fireEvent.durationChange(video);
      stubVideo(video, "paused", () => false);
      fireEvent.play(video);
      video.currentTime = 5;
      fireEvent.timeUpdate(video);
      // Its event comes a task after the write.
      const writeSeek = (titleSec: number) => {
        seeking = true;
        video.currentTime = titleSec - 700;
      };
      const seekTo = (titleSec: number) => {
        writeSeek(titleSec);
        fireEvent.seeking(video);
      };
      const landSeek = () => {
        seeking = false;
        fireEvent.timeUpdate(video);
        fireEvent.seeked(video);
      };
      const shown = () =>
        screen.getByRole("slider", { name: /seek/i }).getAttribute("aria-valuetext");
      return { ...route, sessionCheck, writeSeek, seekTo, landSeek, shown };
    }

    it("recovers a loss reported before a newer seek came back", async () => {
      const { fetchMock, queryClient, router, video, sessionCheck, seekTo, shown } =
        await openEarlyLanding();
      sessionCheck.hold(queryClient);
      seekTo(4700);
      await waitFor(() => expect(shown()).toMatch(/^1 hour 18 minutes 20 seconds of/));

      fireMediaError(video, 2); // MEDIA_ERR_NETWORK
      seekTo(900);
      await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890"]));
      await sessionCheck.release();

      await waitFor(() => expect(router.state.status).toBe("idle"));
      expect(searchOf(router).start).toBe(900);
      expect(windowStarts(fetchMock)).toEqual(["890", "890"]);
    });

    it.each([{ seek: "written" }, { seek: "under way" }, { seek: "done" }])(
      "recovers at a seek back into the old window that is $seek when the session is lost",
      async ({ seek }) => {
        const route = await openEarlyLanding();
        const { fetchMock, queryClient, router, video, sessionCheck, shown } = route;
        const { writeSeek, seekTo, landSeek } = route;
        sessionCheck.hold(queryClient);
        seekTo(2900);
        await waitFor(() => expect(shown()).toMatch(/^48 minutes 20 seconds of/));

        writeSeek(750);
        if (seek !== "written") fireEvent.seeking(video);
        if (seek === "done") landSeek();
        fireMediaError(video, 2); // MEDIA_ERR_NETWORK
        if (seek === "written") fireEvent.seeking(video);
        await sessionCheck.release();

        await waitFor(() => expect(router.state.status).toBe("idle"));
        expect(searchOf(router).start).toBe(750);
        await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "740"]));
      },
    );

    it.each([
      { older: "the element still has an older seek", landed: false },
      { older: "an older seek landed before it", landed: true },
    ])("opens a page seek's window though $older", async ({ landed }) => {
      const { fetchMock, queryClient, router, video, sessionCheck, seekTo, landSeek, shown } =
        await openEarlyLanding();
      sessionCheck.hold(queryClient);
      seekTo(750);
      if (landed) landSeek();
      seekToStart(video);
      await waitFor(() => expect(router.state.status).toBe("pending"));
      expect(shown()).toMatch(/^0 seconds/);

      fireMediaError(video, 2); // MEDIA_ERR_NETWORK
      await sessionCheck.release();

      await waitFor(() => expect(router.state.status).toBe("idle"));
      expect(searchOf(router).start).toBe(0);
      await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "0"]));
    });

    it("reloads the window for a seek that replaces its recovery", async () => {
      const { fetchMock, queryClient, router, video, sessionCheck, seekTo } =
        await openEarlyLanding();
      sessionCheck.hold(queryClient);
      // Recovers at 705, before what this window was asked for.
      fireMediaError(video, 2); // MEDIA_ERR_NETWORK
      await waitFor(() => expect(router.state.status).toBe("pending"));
      expect(windowStarts(fetchMock)).toEqual(["890"]);

      seekTo(900);
      await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "890"]));
      await sessionCheck.release();
      await waitFor(() => expect(router.state.status).toBe("idle"));
      expect(searchOf(router).start).toBe(900);
      expect(windowStarts(fetchMock)).toEqual(["890", "890"]);
    });

    it("tells a seek to an earlier target again from the one that landed", async () => {
      const { fetchMock, queryClient, router, video, sessionCheck, writeSeek, seekTo, landSeek } =
        await openEarlyLanding();
      sessionCheck.hold(queryClient);
      seekTo(750);
      seekToStart(video);
      await waitFor(() => expect(router.state.status).toBe("pending"));
      landSeek();
      video.currentTime = 60;
      fireEvent.timeUpdate(video);

      writeSeek(750);
      fireMediaError(video, 2); // MEDIA_ERR_NETWORK
      await sessionCheck.release();

      await waitFor(() => expect(router.state.status).toBe("idle"));
      expect(searchOf(router).start).toBe(750);
      await waitFor(() => expect(windowStarts(fetchMock)).toEqual(["890", "740"]));
    });

    it("does not save the target as watched", async () => {
      const { fetchMock, queryClient, video, sessionCheck, seekTo, shown } =
        await openEarlyLanding();
      sessionCheck.hold(queryClient);
      seekTo(6000);
      await waitFor(() => expect(shown()).toMatch(/^1 hour 40 minutes of/));

      fireEvent.pause(video);

      await waitFor(() => expect(savedPositions(fetchMock)).toEqual([705]));
      await sessionCheck.release();
    });
  });

  it("keeps a far seek's target on screen while the old window plays on", async () => {
    const { fetchMock, router, video } = await openCopy();
    stubVideo(video, "duration", () => 6310);
    fireEvent.durationChange(video);
    stubVideo(video, "paused", () => false);
    fireEvent.play(video);
    const open = holdNavigations(router);
    seekToStart(video);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    video.currentTime = 110;
    fireEvent.timeUpdate(video);

    expect(screen.getByRole("slider", { name: /seek/i })).toHaveAttribute(
      "aria-valuetext",
      expect.stringMatching(/^0 seconds/),
    );
    fireEvent.pause(video);
    await waitFor(() => expect(savedPositions(fetchMock)).toEqual([1000]));
    await act(async () => open());
  });

  // The old window reports until the next one's URL has rendered, which can
  // wait on a session check.
  it("leaves a far seek alone when the old window's session is lost meanwhile", async () => {
    const { fetchMock, router, video } = await openCopy();
    stubVideo(video, "seeking", () => true);
    video.currentTime = 1070;
    const open = holdNavigations(router);
    seekToStart(video);
    await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

    fireMediaError(video, 2); // MEDIA_ERR_NETWORK
    expect(router.navigate).toHaveBeenCalledOnce();
    open();

    await waitFor(() => expect(searchOf(router).start).toBe(0));
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
  });

  // Unplayed, the element reads its window's start, a rewind before the URL's.
  it("reloads at the URL start when a keepalive finds the session lost before a frame", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { fetchMock, router, video } = await openCopy({
      technical: hevcTechnicalDetails,
      remuxSessionLost: true,
    });
    fireEvent.timeUpdate(video);

    await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_KEEPALIVE_INTERVAL_MS));

    await waitFor(() =>
      expect(manifestUrls(fetchMock).some((url) => url.searchParams.has("reload"))).toBe(true),
    );
    expect(searchOf(router).start).toBe(900);
  });

  it("recovers lost sessions again on coming back to the failed window", async () => {
    const { fetchMock, router, video } = await openCopy();
    const fail = (code: number) => fireMediaError(video, code);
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
    const { fetchMock, router, video } = await openCopy();
    const setError = (code: number) => setMediaError(video, code);

    // Both land before the page renders the transcode.
    act(() => {
      setError(MEDIA_ERR_DECODE);
      video.dispatchEvent(new Event("error"));
      setError(2); // MEDIA_ERR_NETWORK: a lost session under native HLS
      video.dispatchEvent(new Event("error"));
    });

    await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
    await waitFor(() => expect(manifestUrls(fetchMock)).toHaveLength(2));
    expect(searchOf(router).mode).toBe("1080p_8mbps");
    expect(
      manifestUrls(fetchMock).filter((url) => url.pathname.includes("/remux/")),
    ).toHaveLength(1);
  });

  it.each([
    ["keeps a paused viewer paused", false],
    ["keeps a playing viewer playing", true],
  ])("%s", async (_name, playing) => {
    const { fetchMock, router, video } = await openCopy();
    setMediaError(video, MEDIA_ERR_DECODE);
    stubVideo(video, "paused", () => !playing);

    act(() => {
      video.dispatchEvent(new Event("error"));
    });
    await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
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

    /** Opens the HEVC copy at `start` through hls.js. */
    async function openHlsJs(start = 900, options: MovieApiOptions = {}) {
      mockMovieApi({ technical: hevcTechnicalDetails, ...options });
      const { router } = await renderMovieRoute(playSearch("remux", start));
      const video = await movieVideo();
      await waitFor(() => expect(fakeHls.instances).toHaveLength(1));
      return { router, video, hls: fakeHls.instances[0] };
    }

    /** Has `video` playing; the returned call pauses it without an event. */
    function startPlaying(video: HTMLVideoElement) {
      let paused = false;
      stubVideo(video, "paused", () => paused);
      fireEvent.play(video);
      return () => {
        paused = true;
      };
    }

    it("opens a retry's window once when its start changes too", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { router, video, hls } = await openHlsJs(8);
      const lost = {
        type: "networkError",
        details: "fragLoadError",
        fatal: true,
        response: { code: 404 },
      };
      act(() => hls.trigger("hlsError", lost));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(2));
      act(() => fakeHls.instances[1].trigger("hlsError", lost));
      stubVideo(video, "seeking", () => true);
      video.currentTime = 0;
      fireEvent.seeking(video);
      const open = holdNavigations(router);
      await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_LOST_MIN_INTERVAL_MS));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(3));
      stubVideo(video, "seeking", () => false);

      await act(async () => open());
      await waitFor(() => expect(searchOf(router).start).toBe(0));
      await act(() => vi.advanceTimersByTimeAsync(1000));

      expect(fakeHls.instances).toHaveLength(3);
    });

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
      const { router, video, hls } = await openHlsJs();
      const pause = startPlaying(video);

      act(() => hls.trigger("hlsError", fatalMediaError));
      pause();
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

    // The browser's own controls (native fullscreen, PiP) pause the element
    // without the page's Pause. A hidden page's viewer has only PiP for it.
    it.each([
      { name: "a viewer's pause", paused: true, hidden: false, pip: false, plays: false },
      { name: "a viewer's pause in a hidden page's PiP", paused: true, hidden: true, pip: true, plays: false },
      { name: "a pause by the browser in the background", paused: true, hidden: true, pip: false, plays: true },
      { name: "a late `pause` event behind a newer Play", paused: false, hidden: false, pip: false, plays: true },
    ])("switches with plays=$plays after $name during recovery", async ({ paused, hidden, pip, plays }) => {
      const { router, video, hls } = await openHlsJs();
      const pause = startPlaying(video);

      act(() => hls.trigger("hlsError", fatalMediaError));
      if (hidden) vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
      if (pip) {
        Object.defineProperty(document, "pictureInPictureElement", {
          configurable: true,
          value: video,
        });
        onTestFinished(() => {
          Reflect.deleteProperty(document, "pictureInPictureElement");
        });
      }
      if (paused) pause();
      fireEvent.pause(video);
      pause();
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(2));
      playSpy().mockClear();
      reportCanPlay(video);
      if (plays) {
        await waitFor(() => expect(playSpy()).toHaveBeenCalled());
      } else {
        expect(playSpy()).not.toHaveBeenCalled();
      }
    });

    it("stays paused after a late `play` event that a newer Pause overtook", async () => {
      const { router, video, hls } = await openHlsJs();
      startPlaying(video)();
      fireEvent.pause(video);

      act(() => hls.trigger("hlsError", fatalMediaError));
      fireEvent.play(video);
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(2));
      playSpy().mockClear();
      reportCanPlay(video);
      expect(playSpy()).not.toHaveBeenCalled();
    });

    it("plays the transcode after a pause and a newer Play during recovery", async () => {
      const { router, video, hls } = await openHlsJs();
      startPlaying(video);

      act(() => hls.trigger("hlsError", fatalMediaError));
      startPlaying(video)();
      fireEvent.pause(video);
      const suspend = startPlaying(video);
      vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
      suspend();
      fireEvent.pause(video);
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(2));
      playSpy().mockClear();
      reportCanPlay(video);
      await waitFor(() => expect(playSpy()).toHaveBeenCalled());
    });

    // hls.js snapshots the element before its reset; one that has not left
    // its clock's start reads the window's start there, a rewind before the
    // URL start (or 0), which is not a position.
    it.each([
      ["a window opened before the URL start", 900, 900],
      ["a window opened at 0", 5, 5],
    ])("switches at the URL start when the recovery caught an unmoved clock in %s", async (_name, start, want) => {
      const { router, hls } = await openHlsJs(start);
      act(() => hls.trigger("hlsFragBuffered", {}));

      act(() => hls.trigger("hlsError", fatalMediaError));
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      expect(searchOf(router).start).toBe(want);
    });

    // A position the element played to is kept through the recovery.
    it("switches where the recovery caught a clock that had moved", async () => {
      const { router, video, hls } = await openHlsJs();
      act(() => hls.trigger("hlsFragBuffered", {}));
      video.currentTime = 610.2;

      act(() => hls.trigger("hlsError", fatalMediaError));
      video.currentTime = 0;
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      expect(searchOf(router).start).toBe(1500);
    });

    it.each([
      ["during the recovery, near", "during", 960],
      ["during the recovery, far", "during", 3000],
      ["just before the first error, far", "before", 3000],
    ])("switches where the viewer sought %s", async (_name, moment, target) => {
      const { router, video, hls } = await openHlsJs();
      act(() => hls.trigger("hlsFragBuffered", {}));
      stubVideo(video, "duration", () => 5110);
      fireEvent.durationChange(video);
      video.currentTime = 110;
      fireEvent.timeUpdate(video);
      const seekTo = () =>
        fireEvent.change(screen.getByRole("slider", { name: /seek/i }), {
          target: { value: String(target) },
        });

      if (moment === "before") seekTo();
      act(() => hls.trigger("hlsError", fatalMediaError));
      video.currentTime = 0;
      if (moment === "during") seekTo();
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      expect(searchOf(router).start).toBe(target);
    });

    it("switches at a far seek whose stream was still to open when decoding failed", async () => {
      const { router, video, hls } = await openHlsJs();
      act(() => hls.trigger("hlsFragBuffered", {}));
      video.currentTime = 110;
      fireEvent.timeUpdate(video);
      const release = holdNavigations(router);
      seekToStart(video);
      await waitFor(() => expect(router.navigate).toHaveBeenCalledOnce());

      act(() => hls.trigger("hlsError", fatalMediaError));
      video.currentTime = 0;
      act(() => hls.trigger("hlsError", fatalMediaError));
      await act(async () => release());

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      expect(searchOf(router).start).toBe(0);
    });

    it("recovers a transcode lost before its first frame where the switch opened it", async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true });
      const { router, video, hls } = await openHlsJs(900, { transcodeSessionLost: true });
      act(() => hls.trigger("hlsFragBuffered", {}));
      video.currentTime = 510;
      fireEvent.timeUpdate(video);
      video.currentTime = 610.2;

      act(() => hls.trigger("hlsError", fatalMediaError));
      video.currentTime = 0;
      act(() => hls.trigger("hlsError", fatalMediaError));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(2));
      await act(() => vi.advanceTimersByTimeAsync(HLS_SESSION_KEEPALIVE_INTERVAL_MS));

      await waitFor(() => expect(fakeHls.instances).toHaveLength(3));
      expect(searchOf(router).start).toBe(1500);
    });

    // Defensive: a spec browser drops events queued before the reset, but
    // whatever arrives after a Pause that fired no `pause` event (it withdrew
    // the recovery's carried play), the controls follow the element.
    it("shows Play when a late play event follows a Pause", async () => {
      const { video, hls } = await openHlsJs();
      const pause = startPlaying(video);

      act(() => hls.trigger("hlsError", fatalMediaError));
      pause();
      fireEvent.click(screen.getByRole("button", { name: /^Pause/ }));
      expect(screen.getByRole("button", { name: /^Play/ })).toBeInTheDocument();
      fireEvent.play(video);

      expect(screen.getByRole("button", { name: /^Play/ })).toBeInTheDocument();
    });

    // The reattach's resume played, then the viewer paused: the `play` event
    // the resume queued runs after the Pause.
    it("keeps a Pause over a late play event from the recovery's resume", async () => {
      const { router, video, hls } = await openHlsJs();
      const pause = startPlaying(video);

      act(() => hls.trigger("hlsError", fatalMediaError));
      fireEvent.click(screen.getByRole("button", { name: /^Pause/ }));
      pause();
      fireEvent.play(video);
      act(() => hls.trigger("hlsError", fatalMediaError));

      await waitFor(() => expect(searchOf(router).mode).toBe("1080p_8mbps"));
      await waitFor(() => expect(fakeHls.instances).toHaveLength(2));
      playSpy().mockClear();
      reportCanPlay(video);
      expect(playSpy()).not.toHaveBeenCalled();
    });
  });

  it("does not blame HEVC when the server already transcoded the remux", async () => {
    const { video } = await openCopy({
      technical: hevcTechnicalDetails,
      remuxProfile: "1080p_8mbps",
    });
    await screen.findByText(/remux unavailable/i);
    fireMediaError(video, MEDIA_ERR_DECODE);

    expect(
      (await screen.findAllByText(/Your browser couldn't play this stream\./)).length,
    ).toBeGreaterThan(0);
    expect(screen.queryByText(/HEVC video/)).toBeNull();
  });

  it("falls back to 720p for a copy below every transcode tier", async () => {
    const { router, video } = await openCopy({
      technical: {
        ...hevcTechnicalDetails,
        video_streams: hevcTechnicalDetails.video_streams.map((stream) => ({
          ...stream,
          height: 576,
          width: 720,
        })),
      },
    });

    fireMediaError(video, MEDIA_ERR_DECODE);

    await waitFor(() => expect(searchOf(router).mode).toBe("720p_3mbps"));
    expect(screen.queryByText("Playback failed")).toBeNull();
  });

  it("reports a decode failure of a stream that declared no HEVC", async () => {
    capabilities.hevcCopy.decodesHevc = false;
    mockMovieApi({ technical: hevcTechnicalDetails });
    const { router } = await renderMovieRoute(playSearch("1080p_8mbps", 900));
    const video = await movieVideo();

    fireMediaError(video, MEDIA_ERR_DECODE);

    expect(
      await screen.findByText("The browser could not decode this video stream."),
    ).toBeInTheDocument();
    expect(searchOf(router).mode).toBe("1080p_8mbps");
  });
});
