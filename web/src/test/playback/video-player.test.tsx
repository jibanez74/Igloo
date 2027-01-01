import { createRef, StrictMode, useLayoutEffect, useRef, useState } from "react";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import VideoPlayer, {
  type VideoPlayerHandle,
} from "@/components/playback/VideoPlayer";
import { useStreamWindow } from "@/hooks/useStreamWindow";
import type { BrowserCapabilities } from "@/lib/browser-capabilities";
import type { StreamWindowDecision } from "@/lib/stream-window";
import { VIDEO_FILE_CHANGED_MESSAGE } from "@/lib/video-playback";
import {
  HLS_CAPACITY_RETRY_FALLBACK_SEC,
  HLS_JS_LOAD_TIMEOUT_MS,
  HLS_NETWORK_RECOVERY_DELAYS_MS,
  HLS_SEEK_SETTLE_MS,
  HLS_SEGMENT_NOT_READY_MAX_RETRIES,
  MOVIE_BUFFERING_SPINNER_DELAY_MS,
} from "@/lib/constants";
import { deferredResponse } from "../helpers/api";
import { fireMediaError, stubMediaError } from "../helpers/dom";

type FakeHlsListener = (event: string, data: unknown) => void;

const fakeHlsInstances = vi.hoisted(() => [] as FakeHlsInstance[]);
const fakeHlsSupport = vi.hoisted(() => ({ supported: true }));
const capabilities = vi.hoisted((): BrowserCapabilities => ({
  nativeHls: false,
  hevcCopy: { decodesHevc: false, hdrDisplay: false },
  canPlay: () => "probably",
}));

type FakeLevelDetails = { live: boolean; endSN: number };

type FakeHlsInstance = {
  /** The playlist as last loaded. */
  latestLevelDetails: { live: boolean; edge: number } | null;
  listeners: Map<string, FakeHlsListener[]>;
  trigger: (event: string, data: unknown) => void;
  /** Every event the component itself raised through `trigger`. */
  triggered: Array<{ event: string; data: unknown }>;
  levels: Array<{ details?: FakeLevelDetails }>;
  destroyed: boolean;
  config: { startPosition?: number };
  startLoadCalls: number;
  /** The position each startLoad() call passed, undefined for a bare call. */
  startLoadPositions: Array<number | undefined>;
  loadSourceCalls: number;
  sources: string[];
  stopLoadCalls: number;
  recoverMediaErrorCalls: number;
};

vi.mock("@/lib/browser-capabilities", () => ({
  browserCapabilities: capabilities,
}));

vi.mock("hls.js/light", () => {
  class FakeHls implements FakeHlsInstance {
    static isSupported() {
      return fakeHlsSupport.supported;
    }
    static Events = {
      ERROR: "hlsError",
      MANIFEST_PARSED: "hlsManifestParsed",
      MANIFEST_LOADED: "hlsManifestLoaded",
      LEVEL_UPDATED: "hlsLevelUpdated",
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
      BUFFER_SEEK_OVER_HOLE: "bufferSeekOverHole",
    };

    listeners = new Map<string, FakeHlsListener[]>();
    latestLevelDetails: FakeHlsInstance["latestLevelDetails"] = null;
    triggered: Array<{ event: string; data: unknown }> = [];
    levels: Array<{ details?: FakeLevelDetails }> = [];
    destroyed = false;
    config: { startPosition?: number };
    startLoadCalls = 0;
    startLoadPositions: Array<number | undefined> = [];
    loadSourceCalls = 0;
    sources: string[] = [];
    stopLoadCalls = 0;
    recoverMediaErrorCalls = 0;

    constructor(config: { startPosition?: number } = {}) {
      this.config = config;
      fakeHlsInstances.push(this);
    }

    on(event: string, listener: FakeHlsListener) {
      const existing = this.listeners.get(event) ?? [];
      this.listeners.set(event, [...existing, listener]);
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
      this.triggered.push({ event, data });
      for (const listener of this.listeners.get(event) ?? []) {
        listener(event, data);
      }
    }

    get startPosition() {
      return this.startLoadPositions.at(-1) ?? this.config.startPosition ?? -1;
    }
    loadSource(url: string) {
      this.loadSourceCalls += 1;
      this.sources.push(url);
    }
    attachMedia() {}
    recoverMediaError() {
      this.recoverMediaErrorCalls += 1;
    }
    startLoad(position?: number) {
      this.startLoadCalls += 1;
      this.startLoadPositions.push(position);
    }
    stopLoad() {
      this.stopLoadCalls += 1;
    }
    destroy() {
      this.destroyed = true;
    }
  }

  return { default: FakeHls };
});

// jsdom does not implement HTMLMediaElement.load (called by the native-source
// cleanup path) or HTMLTrackElement.track (assigned `mode = "showing"` when a
// subtitle track mounts), so both are polyfilled for these tests.
const trackObjects = new WeakMap<HTMLTrackElement, { mode: string }>();
let originalTrackDescriptor: PropertyDescriptor | undefined;

beforeAll(() => {
  window.HTMLMediaElement.prototype.load = vi.fn();
  originalTrackDescriptor = Object.getOwnPropertyDescriptor(
    window.HTMLTrackElement.prototype,
    "track",
  );
  Object.defineProperty(window.HTMLTrackElement.prototype, "track", {
    configurable: true,
    get() {
      let value = trackObjects.get(this as HTMLTrackElement);
      if (!value) {
        value = { mode: "disabled" };
        trackObjects.set(this as HTMLTrackElement, value);
      }
      return value;
    },
  });
});

afterAll(() => {
  if (originalTrackDescriptor) {
    Object.defineProperty(
      window.HTMLTrackElement.prototype,
      "track",
      originalTrackDescriptor,
    );
  } else {
    delete (window.HTMLTrackElement.prototype as { track?: unknown }).track;
  }
});

// Not in afterEach: the last test's player is still mounted there, and a
// source it was changing can still build its instance.
beforeEach(() => {
  fakeHlsInstances.length = 0;
});

afterEach(() => {
  fakeHlsSupport.supported = true;
  capabilities.nativeHls = false;
});

type PlayerProps = React.ComponentProps<typeof VideoPlayer>;

function renderPlayer(props: Partial<PlayerProps> = {}) {
  const videoRef = createRef<HTMLVideoElement>();
  const onError = vi.fn();
  const element = (next: Partial<PlayerProps>) => (
    <VideoPlayer
      videoRef={videoRef}
      src="/api/movies/1/stream"
      isHlsSource={false}
      title="Test Movie"
      onError={onError}
      {...props}
      {...next}
    />
  );
  const result = render(element({}));
  const video = screen.getByLabelText<HTMLVideoElement>(
    "Video player for Test Movie",
  );
  return {
    ...result,
    video,
    videoRef,
    // Re-renders with the first render's props plus `next`.
    rerender: (next: Partial<PlayerProps> = {}) => result.rerender(element(next)),
  };
}

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

// jsdom never plays media; a running or still-pending play() is what turns
// `paused` false.
function setPaused(video: HTMLVideoElement, paused: boolean | (() => boolean)) {
  Object.defineProperty(video, "paused", {
    configurable: true,
    get: typeof paused === "function" ? paused : () => paused,
  });
}

const spyOnPlay = () =>
  vi.spyOn(window.HTMLMediaElement.prototype, "play").mockResolvedValue(undefined);

const subtitle = (id: number, label: string, srclang: string) => ({
  url: `/api/movies/1/subtitles/${id}/web.vtt`,
  label,
  srclang,
});

describe("VideoPlayer poster", () => {
  it.each([
    ["shows the artwork in the frame until the first frame paints", "/api/tmdb/images/w1280/backdrop.jpg"],
    ["sets no poster when there is no artwork", ""],
  ])("%s", (_name, posterUrl) => {
    const { video } = renderPlayer({ posterUrl });

    expect(video.getAttribute("poster")).toBe(posterUrl || null);
  });
});

describe("VideoPlayer subtitle track", () => {
  it("injects a showing track element for the active subtitle", () => {
    const { video } = renderPlayer({ subtitleTrack: subtitle(2, "English", "en") });

    const track = video.querySelector<HTMLTrackElement>("track[data-subtitle]");
    expect(track).not.toBeNull();
    expect(track).toHaveAttribute("kind", "subtitles");
    expect(track).toHaveAttribute("src", "/api/movies/1/subtitles/2/web.vtt");
    expect(track).toHaveAttribute("srclang", "en");
    expect(track).toHaveAttribute("label", "English");
    expect(track?.track.mode).toBe("showing");
  });

  it.each([
    ["swaps the track element when the subtitle URL changes", subtitle(3, "Spanish", "es")],
    ["removes the track element when subtitles are turned off", null],
  ])("%s", (_name, subtitleTrack) => {
    const { video, rerender } = renderPlayer({
      subtitleTrack: subtitle(2, "English", "en"),
    });

    // A parent re-rendering also hands over a new ref and callback.
    rerender({
      subtitleTrack,
      videoRef: createRef<HTMLVideoElement>(),
      onError: vi.fn(),
    });

    const tracks = video.querySelectorAll("track[data-subtitle]");
    expect([...tracks].map((track) => track.getAttribute("src"))).toEqual(
      subtitleTrack ? [subtitleTrack.url] : [],
    );
  });
});

describe("VideoPlayer source lifecycle on start changes", () => {
  // The direct-play URL is a constant, so a start change (resume dialog
  // navigation) must seek, not refetch the file from byte 0.
  it("does not reload a direct source when only startSec changes", () => {
    const loadMock = vi.mocked(window.HTMLMediaElement.prototype.load);
    const { video, rerender } = renderPlayer({
      subtitleTrack: subtitle(2, "English", "en"),
      startSec: 0,
    });
    expect(video).toHaveAttribute("src", "/api/movies/1/stream");
    const loadCallsAfterMount = loadMock.mock.calls.length;

    rerender({ startSec: 30 });

    expect(loadMock.mock.calls.length).toBe(loadCallsAfterMount);
    expect(video).toHaveAttribute("src", "/api/movies/1/stream");
    // The subtitle track must stay enabled across the change.
    const track = video.querySelector<HTMLTrackElement>("track[data-subtitle]");
    expect(track?.track.mode).toBe("showing");
  });

  // A rebuild destroys the replaced instance, never the live one, and
  // unmount destroys the survivor.
  it("destroys only the replaced instance when the source changes", async () => {
    const { rerender, unmount } = renderPlayer({
      src: "/api/movies/1/hls/remux/playlist.m3u8?playback_session=a&start=0",
      isHlsSource: true,
    });
    await act(async () => {});
    expect(fakeHlsInstances).toHaveLength(1);

    rerender({
      src: "/api/movies/1/hls/remux/playlist.m3u8?playback_session=b&start=0",
    });
    await act(async () => {});
    expect(fakeHlsInstances).toHaveLength(2);
    expect(fakeHlsInstances[0].destroyed).toBe(true);
    expect(fakeHlsInstances[1].destroyed).toBe(false);

    unmount();
    expect(fakeHlsInstances[1].destroyed).toBe(true);
  });

  // hlsRef is still null when the fallback seek effect runs on a fresh
  // hls.js mount, so the effect gates on the source type; otherwise its
  // loadedmetadata seek competes with hls.js's startPosition.
  it("does not compete with hls.js startPosition on a fresh mount", async () => {
    const onStartApplied = vi.fn();
    const { video } = renderPlayer({
      src: "/api/movies/1/hls/remux/playlist.m3u8?playback_session=a&start=30",
      isHlsSource: true,
      startSec: 30,
      onStartApplied,
    });
    await act(async () => {});
    expect(fakeHlsInstances).toHaveLength(1);

    fireEvent(video, new Event("loadedmetadata"));

    expect(onStartApplied).not.toHaveBeenCalled();
    expect(video.currentTime).toBe(0);
  });

  // For hls.js the URL can stay identical while startSec changes (a resume
  // target inside the rewind buffer keeps start=0 in the URL), and the
  // rebuild with startPosition is what applies that seek.
  it("rebuilds the hls.js instance when startSec changes on the same URL", async () => {
    const { rerender } = renderPlayer({
      src: "/api/movies/1/hls/remux/playlist.m3u8?playback_session=uuid&start=0",
      isHlsSource: true,
      startSec: 5,
    });
    await act(async () => {});
    expect(fakeHlsInstances).toHaveLength(1);

    rerender({ startSec: 8 });
    await act(async () => {});
    expect(fakeHlsInstances).toHaveLength(2);
  });
});

// A press of Play while a fresh remux session is still loading must carry
// over to the replacement source: the manifest's actual start rebuilds
// hls.js, and the teardown rejects the pending play() and pauses the element.
describe("VideoPlayer play request across a source swap", () => {
  const hlsSrc =
    "/api/movies/1/hls/remux/playlist.m3u8?playback_session=uuid&start=590";

  async function renderHlsRebuild({
    carriedPlayRef,
    paused,
  }: {
    carriedPlayRef?: { current: boolean };
    paused: boolean;
  }) {
    const play = spyOnPlay();
    const { videoRef, rerender } = renderPlayer({
      src: hlsSrc,
      isHlsSource: true,
      carriedPlayRef,
      startSec: 10,
    });
    await act(async () => {});
    expect(fakeHlsInstances).toHaveLength(1);
    // Through the caller's ref, so a ref left unset fails here.
    setPaused(videoRef.current!, paused);

    // The actual-start correction: same URL, new local offset.
    rerender({ startSec: 11.4 });
    await act(async () => {});
    expect(fakeHlsInstances).toHaveLength(2);
    expect(fakeHlsInstances[0].destroyed).toBe(true);
    return { play, rebuilt: fakeHlsInstances[1] };
  }

  it("plays the rebuilt hls.js instance once its media is attached", async () => {
    const carriedPlayRef = { current: false };
    const { play, rebuilt } = await renderHlsRebuild({
      carriedPlayRef,
      paused: false,
    });
    // Attaching assigns the MediaSource, which would abort an earlier play.
    expect(play).not.toHaveBeenCalled();
    expect(carriedPlayRef.current).toBe(true);

    act(() => {
      rebuilt.trigger("hlsMediaAttached", {});
    });

    expect(play).toHaveBeenCalledOnce();
    expect(carriedPlayRef.current).toBe(false);
  });

  // The swap leaves the element paused without a pause event, so a Pause
  // pressed before the replacement attaches can only withdraw the play
  // through the consumer's ref.
  it.each([
    ["leaves a paused element paused across the rebuild", true, false],
    ["drops a play the consumer withdrew before the new media attached", false, true],
    ["does nothing for a consumer that did not opt in", false, undefined],
  ])("%s", async (_name, paused, withdraw) => {
    const carriedPlayRef = withdraw === undefined ? undefined : { current: false };
    const { play, rebuilt } = await renderHlsRebuild({ carriedPlayRef, paused });
    if (withdraw && carriedPlayRef) carriedPlayRef.current = false;

    act(() => {
      rebuilt.trigger("hlsMediaAttached", {});
    });

    expect(play).not.toHaveBeenCalled();
  });

  it("plays a replacement native source right after assigning it", async () => {
    stubNativeFetch(vi.fn(async () => nativeManifestResponse(200).response));
    const play = spyOnPlay();
    const nextSrc =
      "/api/movies/1/hls/remux/playlist.m3u8?playback_session=uuid&start=1200";
    const { videoRef, rerender } = renderPlayer({
      src: hlsSrc,
      isHlsSource: true,
      onManifestLoaded: vi.fn(),
      carriedPlayRef: { current: false },
    });
    await waitFor(() => {
      expect(videoRef.current).toHaveAttribute("src", hlsSrc);
    });
    expect(play).not.toHaveBeenCalled();
    setPaused(videoRef.current!, false);

    rerender({ src: nextSrc });

    await waitFor(() => {
      expect(videoRef.current).toHaveAttribute("src", nextSrc);
    });
    expect(play).toHaveBeenCalledOnce();
  });
});

describe("VideoPlayer buffering indicator", () => {
  const spinner = () => screen.queryByRole("status", { name: "Buffering" });

  beforeEach(() => {
    vi.useFakeTimers();
  });

  it("shows the spinner after the delay and clears it when playback resumes", async () => {
    const { video } = renderPlayer();

    fireEvent(video, new Event("waiting"));
    expect(spinner()).toBeNull();

    await advance(MOVIE_BUFFERING_SPINNER_DELAY_MS);
    expect(spinner()).toBeInTheDocument();

    fireEvent(video, new Event("playing"));
    expect(spinner()).toBeNull();
  });

  it("never shows the spinner for a stall shorter than the delay", async () => {
    const { video } = renderPlayer();

    fireEvent(video, new Event("waiting"));
    await advance(MOVIE_BUFFERING_SPINNER_DELAY_MS - 1);
    fireEvent(video, new Event("playing"));

    await advance(MOVIE_BUFFERING_SPINNER_DELAY_MS);
    expect(spinner()).toBeNull();
  });

  it("treats a stalled event as buffering and clears on pause", async () => {
    const { video } = renderPlayer({ onPause: vi.fn() });

    fireEvent(video, new Event("stalled"));
    await advance(MOVIE_BUFFERING_SPINNER_DELAY_MS);
    expect(spinner()).toBeInTheDocument();

    fireEvent(video, new Event("pause"));
    expect(spinner()).toBeNull();
  });

  it("does not block pointer events over the video surface", async () => {
    const { video } = renderPlayer();

    fireEvent(video, new Event("seeking"));
    await advance(MOVIE_BUFFERING_SPINNER_DELAY_MS);

    const overlay = screen
      .getByRole("status", { name: "Buffering" })
      .closest("div.pointer-events-none");
    expect(overlay).not.toBeNull();
  });

  it("forwards pause and ended to the parent callbacks", () => {
    const onPause = vi.fn();
    const onEnded = vi.fn();
    const { video } = renderPlayer({ onPause, onEnded });

    fireEvent(video, new Event("pause"));
    fireEvent(video, new Event("ended"));

    expect(onPause).toHaveBeenCalledTimes(1);
    expect(onEnded).toHaveBeenCalledTimes(1);
  });
});


function networkError(
  details: string,
  fatal: boolean,
  code?: number,
  extra: Record<string, unknown> = {},
) {
  return {
    type: "networkError",
    details,
    fatal,
    ...(code === undefined ? {} : { response: { code } }),
    ...extra,
  };
}

// Error payloads, fresh for each test and shared within it, so a listener
// that mutated one could not reach another test. NOT_READY is a fragment the
// encoder has not produced yet.
let MEDIA_ERROR: ReturnType<typeof networkError>;
let CODEC_ERROR: ReturnType<typeof networkError>;
let NOT_READY: ReturnType<typeof networkError>;
beforeEach(() => {
  MEDIA_ERROR = { type: "mediaError", details: "bufferAppendError", fatal: true };
  CODEC_ERROR = { ...MEDIA_ERROR, details: "bufferAddCodecError" };
  NOT_READY = networkError("fragLoadError", true, 503);
});

function fail(hls: FakeHlsInstance, ...errors: object[]) {
  act(() => {
    for (const error of errors) hls.trigger("hlsError", error);
  });
}

function loadManifest(hls: FakeHlsInstance) {
  act(() => {
    hls.trigger("hlsManifestLoaded", {});
    hls.trigger("hlsManifestParsed", {});
  });
}

describe("VideoPlayer hls.js error routing", () => {
  const hlsSrc =
    "/api/movies/1/hls/remux/playlist.m3u8?playback_session=uuid&start=0";

  async function renderHlsPlayer(props: Partial<PlayerProps> = {}) {
    renderPlayer({ src: hlsSrc, isHlsSource: true, ...props });
    // The hls.js module loads through a dynamic import; flush it.
    await act(async () => {});
    expect(fakeHlsInstances).toHaveLength(1);
    return fakeHlsInstances[0];
  }

  // hls.js stops loading on a fatal error before our listener runs, and with
  // autoStartLoad off the media recovery's reattach restarts nothing.
  it("restarts loading after recovering from a fatal media error", async () => {
    const hls = await renderHlsPlayer({ startSec: 10 });
    loadManifest(hls);
    expect(hls.startLoadPositions).toEqual([10]);

    fail(hls, MEDIA_ERROR);

    expect(hls.recoverMediaErrorCalls).toBe(1);
    expect(hls.startLoadPositions).toEqual([10, 10]);
  });

  it("resumes at the playhead after a media-error recovery mid-film", async () => {
    const hls = await renderHlsPlayer({ startSec: 10 });
    loadManifest(hls);
    const video = screen.getByLabelText<HTMLVideoElement>("Video player for Test Movie");
    Object.defineProperty(video, "currentTime", { configurable: true, value: 42.5 });

    fail(hls, MEDIA_ERROR);

    expect(hls.startLoadPositions).toEqual([10, 42.5]);
  });

  it.each([
    [true, 0],
    [false, 1],
  ])(
    "hands a media error that outlived its recovery to onDecodeFailure (handled: %s)",
    async (handled, errorReports) => {
      const onError = vi.fn();
      const onDecodeFailure = vi.fn(() => handled);
      const hls = await renderHlsPlayer({ onError, onDecodeFailure });

      fail(hls, CODEC_ERROR);
      expect(onDecodeFailure).not.toHaveBeenCalled();

      fail(hls, CODEC_ERROR);
      expect(onDecodeFailure).toHaveBeenCalledTimes(1);
      expect(onError).toHaveBeenCalledTimes(errorReports);
    },
  );

  // Buffers, plays to 600 s, then fails once: the recovery's reload pauses
  // the element and resets its time. Synchronous, so the test's next error
  // lands straight after it.
  function recoverMidFilm(hls: FakeHlsInstance) {
    const video = document.querySelector("video") as HTMLVideoElement;
    let paused = false;
    setPaused(video, () => paused);
    act(() => {
      hls.trigger("hlsFragBuffered", {});
    });
    video.currentTime = 600;

    fail(hls, MEDIA_ERROR);
    paused = true;
    video.currentTime = 0;
    return video;
  }

  it("hands onDecodeFailure where the viewer was before the recovery", async () => {
    const onDecodeFailure = vi.fn(() => true);
    const hls = await renderHlsPlayer({ onDecodeFailure });
    recoverMidFilm(hls);
    fail(hls, MEDIA_ERROR);

    expect(onDecodeFailure).toHaveBeenCalledWith({
      timeSec: 600,
      playing: true,
    });
  });

  // The reattach pauses the element without a `pause` event; the recovery
  // carries the play like a source swap does.
  describe("playing on after a media-error recovery", () => {
    function attach(hls: FakeHlsInstance) {
      act(() => {
        hls.trigger("hlsMediaAttached", {});
      });
    }

    async function renderRecovering(paused = false) {
      const play = spyOnPlay();
      const carriedPlayRef = { current: false };
      const { rerender } = renderPlayer({
        src: hlsSrc,
        isHlsSource: true,
        carriedPlayRef,
        startSec: 10,
      });
      await act(async () => {});
      const hls = fakeHlsInstances[0];
      // The creation's own attach, before anything played.
      attach(hls);
      const video = document.querySelector("video") as HTMLVideoElement;
      setPaused(video, paused);
      fail(hls, MEDIA_ERROR);
      setPaused(video, true);
      return { play, carriedPlayRef, hls, rerender };
    }

    it("plays again once the reattach completes, when the viewer was playing", async () => {
      const { play, carriedPlayRef, hls } = await renderRecovering();
      expect(carriedPlayRef.current).toBe(true);
      expect(play).not.toHaveBeenCalled();

      attach(hls);
      attach(hls);

      expect(play).toHaveBeenCalledTimes(1);
      expect(carriedPlayRef.current).toBe(false);
    });

    it("leaves a paused viewer paused", async () => {
      const { play, carriedPlayRef, hls } = await renderRecovering(true);
      expect(carriedPlayRef.current).toBe(false);

      attach(hls);

      expect(play).not.toHaveBeenCalled();
    });

    it("hands the play to the next source when a rebuild comes first", async () => {
      const { play, carriedPlayRef, hls, rerender } = await renderRecovering();

      rerender({ startSec: 30 });
      await act(async () => {});
      expect(hls.destroyed).toBe(true);
      expect(fakeHlsInstances).toHaveLength(2);
      attach(fakeHlsInstances[1]);

      expect(play).toHaveBeenCalledTimes(1);
      expect(carriedPlayRef.current).toBe(false);
    });

    it("does not undo a Pause pressed before the reattach", async () => {
      const { play, carriedPlayRef, hls } = await renderRecovering();
      // The page's Pause withdraws a carried play.
      carriedPlayRef.current = false;

      attach(hls);

      expect(play).not.toHaveBeenCalled();
    });
  });

  it("hands the element's own error after a recovery the same state", async () => {
    stubMediaError();
    const onNativeError = vi.fn();
    const hls = await renderHlsPlayer({ onNativeError });
    const video = recoverMidFilm(hls);
    fireMediaError(video, 3);

    expect(onNativeError).toHaveBeenCalledWith(3, {
      timeSec: 600,
      playing: true,
    });
  });

  it("hands no state with an element error outside a recovery", async () => {
    stubMediaError();
    const onNativeError = vi.fn();
    await renderHlsPlayer({ onNativeError });

    fireMediaError(document.querySelector("video")!, 3);

    expect(onNativeError).toHaveBeenCalledWith(3, undefined);
  });

  it("reports no time from before the recovery when nothing had buffered", async () => {
    const onDecodeFailure = vi.fn(() => true);
    const hls = await renderHlsPlayer({ onDecodeFailure });

    fail(hls, CODEC_ERROR, CODEC_ERROR);

    expect(onDecodeFailure).toHaveBeenCalledWith({
      timeSec: null,
      playing: false,
    });
  });

  it("leaves a media-error recovery before the first manifest to the gate", async () => {
    const hls = await renderHlsPlayer({ startSec: 10 });

    fail(hls, MEDIA_ERROR);
    expect(hls.recoverMediaErrorCalls).toBe(1);
    expect(hls.startLoadCalls).toBe(0);

    loadManifest(hls);
    expect(hls.startLoadPositions).toEqual([10]);
  });

  it("starts loading once per manifest, and again for a manifest fetched anew", async () => {
    const hls = await renderHlsPlayer({ startSec: 10 });
    // One batch: the gate must hold without a render in between.
    act(() => {
      hls.trigger("hlsManifestLoaded", {});
      hls.trigger("hlsManifestParsed", {});
      hls.trigger("hlsManifestParsed", {});
    });
    expect(hls.startLoadCalls).toBe(1);

    // Network recovery's loadSource: a new manifest, a new start.
    loadManifest(hls);
    expect(hls.startLoadCalls).toBe(2);
  });

  // `delaySec: null` is an error left to hls.js.
  it.each([
    [
      "reports 503 manifest errors as capacity-busy with the Retry-After delay",
      networkError("manifestLoadError", true, 503, {
        networkDetails: {
          getResponseHeader: (name: string) =>
            name === "Retry-After" ? "7" : null,
        },
      }),
      7,
    ],
    [
      "falls back to the default delay when Retry-After is missing",
      networkError("levelLoadError", true, 503, { networkDetails: null }),
      HLS_CAPACITY_RETRY_FALLBACK_SEC,
    ],
    [
      "leaves nonfatal level-load 503 errors with hls.js",
      networkError("levelLoadError", false, 503),
      null,
    ],
  ])("%s", async (_name, error, delaySec) => {
    const onCapacityBusy = vi.fn();
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onCapacityBusy, onError });

    fail(hls, error);

    expect(onCapacityBusy.mock.calls).toEqual(delaySec === null ? [] : [[delaySec]]);
    expect(onError).not.toHaveBeenCalled();
  });

  it("surfaces a 503 as a fatal error when no capacity handler is wired", async () => {
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onError });

    fail(hls, networkError("manifestLoadError", true, 503));

    expect(onError).toHaveBeenCalledOnce();
  });

  // The server 404s the playlist as well as the segments of a session that
  // is gone, and hls.js reports those as manifest/level errors. A segment 500
  // is FFmpeg dying partway through: the server replaces the failed session
  // on the next manifest request, so a rebase keeps the film playing.
  it.each([
    ["a fragment 404", networkError("fragLoadError", false, 404)],
    ["a manifestLoadError 404", networkError("manifestLoadError", true, 404)],
    ["a levelLoadError 404", networkError("levelLoadError", true, 404)],
    ["a fatal segment 500", networkError("fragLoadError", true, 500)],
  ])("routes %s to onSessionLost", async (_name, error) => {
    const onSessionLost = vi.fn();
    const onCapacityBusy = vi.fn();
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onSessionLost, onCapacityBusy, onError });

    fail(hls, error);

    expect(onSessionLost).toHaveBeenCalledOnce();
    expect(onCapacityBusy).not.toHaveBeenCalled();
    expect(onError).not.toHaveBeenCalled();
  });

  const pastEnd = (sn: number) =>
    networkError("fragLoadError", false, 404, {
      networkDetails: {
        getResponseHeader: (name: string) =>
          name === "X-Igloo-Segment" ? "past-end" : null,
      },
      frag: { sn, level: 0 },
    });

  // The server marks a segment 404 as past the end only when FFmpeg exited
  // cleanly without writing it: the synthesized transcode playlist can list
  // one or two segments more than FFmpeg writes when a source's audio
  // outlasts its video. Everything before them is buffered, so the marked
  // 404 ends the media instead of rebasing the session.
  it("treats a segment 404 marked past-end as end of stream", async () => {
    const onSessionLost = vi.fn();
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onSessionLost, onError });

    fail(hls, pastEnd(9));

    expect(hls.stopLoadCalls).toBe(1);
    expect(hls.triggered).toContainEqual({ event: "hlsBufferEos", data: { type: null } });
    expect(onSessionLost).not.toHaveBeenCalled();
    expect(onError).not.toHaveBeenCalled();
  });

  // Stopping hls.js at the end must not strand a viewer who then jumps back
  // past the back buffer: nothing would ever load again.
  it("resumes loading when the viewer seeks after an end-of-stream 404", async () => {
    const onSessionLost = vi.fn();
    const hls = await renderHlsPlayer({ onSessionLost });
    const video = screen.getByLabelText("Video player for Test Movie");

    fail(hls, pastEnd(10));
    expect(hls.startLoadCalls).toBe(0);

    fireEvent(video, new Event("seeking"));
    expect(hls.startLoadCalls).toBe(1);

    // Only the first seek re-arms; a normal seek afterwards is hls.js's own.
    fireEvent(video, new Event("seeking"));
    expect(hls.startLoadCalls).toBe(1);
    expect(onSessionLost).not.toHaveBeenCalled();
  });

  // The segment index proves nothing: an unmarked 404 on the last listed
  // segment is what an idle eviction looks like, and rebasing is the only
  // way to keep playing.
  it.each([
    ["the last segment of an ended playlist", { getResponseHeader: () => null }],
    ["a segment with no response details", null],
  ])(
    "still routes an unmarked 404 on %s to onSessionLost",
    async (_label, networkDetails) => {
      const onSessionLost = vi.fn();
      const hls = await renderHlsPlayer({ onSessionLost });
      hls.levels = [{ details: { live: false, endSN: 10 } }];

      fail(
        hls,
        networkError("fragLoadError", false, 404, {
          networkDetails,
          frag: { sn: 10, level: 0 },
        }),
      );

      expect(hls.stopLoadCalls).toBe(0);
      expect(onSessionLost).toHaveBeenCalledOnce();
    },
  );

  // The player owns these retries: an hls.js retry of a segment 503 is another
  // 120 s long-poll, and of a manifest 503 a 15 s wait that ignores the
  // server's Retry-After.
  it("leaves the server's deliberate 500 and 503 answers to the player's own retries", async () => {
    type RetryPolicy = {
      default: {
        errorRetry: {
          shouldRetry: (
            config: unknown,
            count: number,
            isTimeout: boolean,
            response: { code?: number } | undefined,
            retry: boolean,
          ) => boolean;
        };
      };
    };
    const hls = await renderHlsPlayer();
    const config = hls.config as unknown as Record<string, RetryPolicy>;

    for (const policy of [
      "fragLoadPolicy",
      "manifestLoadPolicy",
      "playlistLoadPolicy",
    ]) {
      const { shouldRetry } = config[policy].default.errorRetry;
      expect(shouldRetry(null, 0, false, { code: 503 }, true), policy).toBe(false);
      // A segment 500 is FFmpeg dying, which only the rebase replaces; a
      // manifest or level 500 keeps hls.js's retries, because the server
      // replaces a failed session on the next manifest request.
      expect(shouldRetry(null, 0, false, { code: 500 }, true), policy).toBe(
        policy !== "fragLoadPolicy",
      );
      // A reverse proxy's 502 or 504 is no answer from Igloo at all.
      expect(shouldRetry(null, 0, false, { code: 502 }, true), policy).toBe(true);
      expect(shouldRetry(null, 0, true, undefined, true), policy).toBe(true);
      // Never past hls.js's own verdict, such as an exhausted budget.
      expect(shouldRetry(null, 4, false, { code: 502 }, false), policy).toBe(false);
    }
  });

  // A fragment 503 means the encoder has not reached that segment yet. hls.js
  // has spent its own retries by the time the error is fatal, so the player
  // grants a bounded number of fresh attempts.
  const useUpNotReadyRetries = (hls: FakeHlsInstance) => {
    for (let attempt = 0; attempt < HLS_SEGMENT_NOT_READY_MAX_RETRIES; attempt++) {
      fail(hls, NOT_READY);
    }
  };

  it("retries a not-yet-produced segment before reporting it", async () => {
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onError });

    useUpNotReadyRetries(hls);

    expect(hls.startLoadCalls).toBe(HLS_SEGMENT_NOT_READY_MAX_RETRIES);
    expect(onError).not.toHaveBeenCalled();

    fail(hls, NOT_READY);

    expect(hls.startLoadCalls).toBe(HLS_SEGMENT_NOT_READY_MAX_RETRIES);
    expect(onError).toHaveBeenCalledOnce();
    expect(onError.mock.calls[0][0]).toMatch(/still preparing/i);
  });

  // hls.js's default start (-1) joins a live playlist at its edge, and a copy
  // session's playlist is a live EVENT one until FFmpeg finishes: a play from
  // the start began about 40 s in.
  it("starts hls.js at an explicit position, 0 included", async () => {
    const hls = await renderHlsPlayer({ startSec: 0 });

    expect(hls.config.startPosition).toBe(0);
  });

  // Before anything buffers, a bare startLoad() also falls back to the live
  // edge, so a retry that early restarts at the start the source was built
  // for. After that, hls.js resumes from the playhead by itself.
  it("restarts an early retry at the source start, a later one at the playhead", async () => {
    const hls = await renderHlsPlayer({ startSec: 12 });

    fail(hls, NOT_READY);
    expect(hls.startLoadPositions).toEqual([12]);

    act(() => {
      hls.trigger("hlsFragBuffered", {});
      hls.trigger("hlsError", NOT_READY);
    });
    expect(hls.startLoadPositions).toEqual([12, -1]);
  });

  // A buffered fragment proves the stream recovered, so the one-shot budgets
  // cover consecutive failures rather than the life of the instance.
  it("restores the retry budget once a fragment buffers", async () => {
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onError });

    useUpNotReadyRetries(hls);
    act(() => {
      hls.trigger("hlsFragBuffered", {});
    });
    fail(hls, NOT_READY);

    expect(hls.startLoadCalls).toBe(HLS_SEGMENT_NOT_READY_MAX_RETRIES + 1);
    expect(onError).not.toHaveBeenCalled();
  });

  // hls.js's documented recovery for a fatal network error. A restarting
  // server needs more than one immediate retry, so the retries back off
  // before the error screen shows.
  it("retries a load that got no answer with a backoff before reporting it", async () => {
    vi.useFakeTimers();
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onError });
    const timeout = networkError("fragLoadTimeOut", true);

    for (const [attempt, delayMs] of HLS_NETWORK_RECOVERY_DELAYS_MS.entries()) {
      fail(hls, timeout);
      await advance(delayMs - 1);
      expect(hls.startLoadCalls).toBe(attempt);
      await advance(1);
      expect(hls.startLoadCalls).toBe(attempt + 1);
    }
    expect(onError).not.toHaveBeenCalled();

    fail(hls, timeout);

    expect(hls.startLoadCalls).toBe(HLS_NETWORK_RECOVERY_DELAYS_MS.length);
    expect(onError).toHaveBeenCalledOnce();
  });

  // The XHR loader reports a dropped connection, which is also what a
  // restarting server looks like, as status 0 rather than no response.
  it("treats a dropped connection (status 0) as a load with no answer", async () => {
    vi.useFakeTimers();
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onError });

    fail(hls, networkError("fragLoadError", true, 0));
    await advance(HLS_NETWORK_RECOVERY_DELAYS_MS[0]);

    expect(hls.startLoadCalls).toBe(1);
    expect(onError).not.toHaveBeenCalled();
  });

  // A timeout carries no response, like a dropped connection, but has its
  // own detail. startLoad() without a manifest loads nothing, so only a new
  // manifest fetch recovers either.
  it.each([
    [
      "fetches the manifest again when the manifest request got no answer",
      networkError("manifestLoadError", true, 0),
    ],
    [
      "fetches the manifest again when the manifest request timed out",
      networkError("manifestLoadTimeOut", true),
    ],
  ])("%s", async (_name, error) => {
    vi.useFakeTimers();
    const onError = vi.fn();
    const hls = await renderHlsPlayer({ onError });
    const initialLoads = hls.loadSourceCalls;

    fail(hls, error);
    await advance(HLS_NETWORK_RECOVERY_DELAYS_MS[0]);

    expect(hls.loadSourceCalls).toBe(initialLoads + 1);
    expect(hls.startLoadCalls).toBe(0);
    expect(onError).not.toHaveBeenCalled();
  });

  it("tells every manifest request how far into a window at 0 it plays from", async () => {
    vi.useFakeTimers();
    const src = "/api/movies/1/hls/remux/playlist.m3u8?start=0";
    const hls = await renderHlsPlayer({ src, startSec: 8 });

    fail(hls, networkError("manifestLoadError", true, 0));
    await advance(HLS_NETWORK_RECOVERY_DELAYS_MS[0]);

    expect(hls.sources).toEqual([`${src}&play_offset=8`, `${src}&play_offset=8`]);
  });

  it("cancels a scheduled network retry when the instance is replaced", async () => {
    vi.useFakeTimers();
    const hls = await renderHlsPlayer();

    fail(hls, networkError("fragLoadTimeOut", true));
    cleanup();
    await advance(HLS_NETWORK_RECOVERY_DELAYS_MS[0]);

    expect(hls.destroyed).toBe(true);
    expect(hls.startLoadCalls).toBe(0);
  });

  // A lost session fails every request still in flight; each must not spend
  // one attempt of the recovery budget on the same failure.
  it("reports a lost session once per hls.js instance", async () => {
    const onSessionLost = vi.fn();
    const hls = await renderHlsPlayer({ onSessionLost });

    fail(
      hls,
      networkError("fragLoadError", false, 404),
      networkError("levelLoadError", false, 404),
    );

    expect(onSessionLost).toHaveBeenCalledOnce();
  });

  // Before anything buffers, currentTime reads 0, the new session's start.
  // Reporting that sent every recovery ten seconds (the resume rewind)
  // before its target, so a recurring 404 walked the film backwards. Once a
  // fragment buffers it is the playhead, which jsdom never advances from 0.
  it.each([
    ["the source's start position until a fragment buffers", [], "manifestLoadError", true, 30],
    ["the playhead once a fragment has buffered", ["hlsFragBuffered"], "fragLoadError", false, 0],
  ])("reports %s", async (_name, before: string[], details, fatal, timeSec) => {
    const onSessionLost = vi.fn();
    const hls = await renderHlsPlayer({ onSessionLost, startSec: 30 });

    act(() => {
      for (const event of before) hls.trigger(event, {});
      hls.trigger("hlsError", networkError(details, fatal, 404));
    });

    expect(onSessionLost).toHaveBeenCalledWith(timeSec);
  });
});

function manifestHeaders(headers: Record<string, string | null>) {
  return {
    networkDetails: {
      getResponseHeader: (name: string) => headers[name] ?? null,
    },
  };
}

function loadWithHeaders(
  hls: FakeHlsInstance,
  headers: Record<string, string | null>,
) {
  act(() => {
    hls.trigger("hlsManifestLoaded", manifestHeaders(headers));
  });
}

describe("VideoPlayer HLS capability and effective profile", () => {
  const hlsSrc = "/api/movies/1/hls/remux/playlist.m3u8";

  async function renderHls(props: Partial<PlayerProps> = {}) {
    const result = renderPlayer({ src: hlsSrc, isHlsSource: true, ...props });
    await act(async () => {});
    return result;
  }

  // A browser without Media Source Extensions must see an error, not a blank
  // player that looks like a broken app.
  it("reports an error when hls.js is unsupported", async () => {
    fakeHlsSupport.supported = false;
    const onError = vi.fn();

    await renderHls({ onError });

    expect(fakeHlsInstances).toHaveLength(0);
    expect(onError).toHaveBeenCalledOnce();
    expect(onError.mock.calls[0][0]).toMatch(/cannot play streamed video/i);
  });

  // A remux request that fails the server's safety gate is still served from
  // the /hls/remux/ path, so only the response header can report what
  // actually ran.
  it.each([
    ["reports the effective profile from the manifest response header", "2160p_16mbps"],
    ["stays quiet when the manifest response has no effective-profile header", null],
  ])("%s", async (_name, profile) => {
    const onEffectiveProfile = vi.fn();
    await renderHls({ onEffectiveProfile });

    loadWithHeaders(fakeHlsInstances[0], { "X-Igloo-Effective-Profile": profile });

    expect(onEffectiveProfile.mock.calls).toEqual(profile === null ? [] : [[profile]]);
  });

  it.each([
    ["valid", "581", 581],
    ["zero", "0", 0],
    ["missing", null, null],
    ["malformed", "581 seconds", null],
    ["negative", "-1", null],
    ["non-finite NaN", "NaN", null],
    ["non-finite infinity", "Infinity", null],
    ["later than requested", "590.001", null],
  ])(
    "validates a %s actual-start manifest header",
    async (_case, header, expected) => {
      const onActualStart = vi.fn();
      await renderHls({
        sessionStartSec: 590,
        onActualStart,
      });

      loadWithHeaders(fakeHlsInstances[0], { "X-Igloo-Actual-Start": header });

      if (expected === null) {
        expect(onActualStart).not.toHaveBeenCalled();
      } else {
        expect(onActualStart).toHaveBeenCalledExactlyOnceWith(expected);
      }
    },
  );

  it("reads both manifest headers from the existing hls.js request", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const onEffectiveProfile = vi.fn();
    const onActualStart = vi.fn();
    await renderHls({
      sessionStartSec: 590,
      onEffectiveProfile,
      onActualStart,
    });

    loadWithHeaders(fakeHlsInstances[0], {
      "X-Igloo-Effective-Profile": "remux",
      "X-Igloo-Actual-Start": "581",
    });

    expect(fetchMock).not.toHaveBeenCalled();
    expect(onEffectiveProfile).toHaveBeenCalledWith("remux");
    expect(onActualStart).toHaveBeenCalledWith(581);
  });

  // Wired as the playback page wires it: the target and the requested
  // session start in the title, and an actual-start handler that re-renders
  // the parent. `freshOnActualStart` hands a new callback on every render, as
  // an inline arrow on the page would.
  function ActualStartHarness({
    freshOnActualStart = false,
    ...props
  }: Partial<PlayerProps> & { freshOnActualStart?: boolean }) {
    const videoRef = useRef<HTMLVideoElement>(null);
    const [, setActualStartSec] = useState(590);
    return (
      <VideoPlayer
        videoRef={videoRef}
        src={hlsSrc}
        isHlsSource
        title="Test Movie"
        onError={vi.fn()}
        startSec={600}
        sessionStartSec={590}
        onActualStart={
          freshOnActualStart
            ? (nextStartSec) =>
                setActualStartSec((previous) =>
                  previous === nextStartSec ? previous : nextStartSec,
                )
            : setActualStartSec
        }
        {...props}
      />
    );
  }

  // Every copy-video resume past 0:00 gets its measured start on the first
  // manifest. Keyed on the local offset, that tore the instance down mid-way
  // through its first segment and fetched everything again.
  it.each([
    ["the measured actual start", "581", 19, false],
    ["the requested start when the manifest names none", null, 10, false],
    // hls.js's own MANIFEST_LOADED listener fires MANIFEST_PARSED before
    // ours runs, which is the order a real stream sees.
    ["the measured actual start, parsed before it is read", "581", 19, true],
  ])(
    "starts loading from %s without rebuilding for it",
    async (_case, header, expectedStart, parsedFirst) => {
      const onStartApplied = vi.fn();
      render(<ActualStartHarness onStartApplied={onStartApplied} />);
      await waitFor(() => {
        expect(fakeHlsInstances).toHaveLength(1);
      });
      const hls = fakeHlsInstances[0];
      expect(hls.startLoadCalls).toBe(0);

      const loaded = () =>
        hls.trigger(
          "hlsManifestLoaded",
          manifestHeaders({ "X-Igloo-Actual-Start": header }),
        );
      const parsed = () => hls.trigger("hlsManifestParsed", {});
      act(() => {
        for (const step of parsedFirst ? [parsed, loaded] : [loaded, parsed]) step();
      });
      await act(async () => {});

      expect(fakeHlsInstances).toHaveLength(1);
      expect(hls.destroyed).toBe(false);
      expect(hls.startLoadPositions).toEqual([expectedStart]);
      // Either way the start lands on the target.
      expect(onStartApplied).toHaveBeenCalledExactlyOnceWith(600);
    },
  );

  it("reports where the stream ends once its playlist is finished", async () => {
    const onStreamLength = vi.fn();
    renderPlayer({ isHlsSource: true, onStreamLength });
    await waitFor(() => {
      expect(fakeHlsInstances).toHaveLength(1);
    });

    act(() => fakeHlsInstances[0].trigger("hlsLevelUpdated", { details: { live: true, edge: 80 } }));
    act(() => fakeHlsInstances[0].trigger("hlsLevelUpdated", { details: { live: false, edge: 182 } }));

    expect(onStreamLength.mock.calls).toEqual([[Infinity], [182]]);
  });

  it("never rebuilds for a measured start the parent re-renders on", async () => {
    render(<ActualStartHarness freshOnActualStart />);
    await waitFor(() => {
      expect(fakeHlsInstances).toHaveLength(1);
    });

    loadWithHeaders(fakeHlsInstances[0], { "X-Igloo-Actual-Start": "581" });
    await act(async () => {});

    expect(fakeHlsInstances).toHaveLength(1);
  });
});

function nativeManifestResponse(
  status: number,
  headers: Record<string, string> = {},
) {
  const cancel = vi.fn().mockResolvedValue(undefined);
  const response = {
    status,
    ok: status >= 200 && status < 300,
    headers: new Headers(headers),
    body: { cancel },
  } as unknown as Response;
  return { response, cancel };
}

// Turns on native HLS and answers its manifest preflight with `fetchMock`.
function stubNativeFetch<T extends (...args: never[]) => unknown>(fetchMock: T) {
  capabilities.nativeHls = true;
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

describe("VideoPlayer native HLS network error", () => {
  const src = "/api/movies/1/hls/remux/playlist.m3u8?start=590";

  function failMedia(
    video: HTMLElement,
    code: number,
    { readyState, currentTime }: { readyState: number; currentTime: number },
  ) {
    Object.defineProperty(video, "readyState", {
      configurable: true,
      get: () => readyState,
    });
    Object.defineProperty(video, "currentTime", {
      configurable: true,
      get: () => currentTime,
    });
    fireMediaError(video, code);
  }

  async function renderNativeHls() {
    stubMediaError();
    stubNativeFetch(vi.fn().mockResolvedValue(nativeManifestResponse(200).response));
    const onError = vi.fn();
    const onSessionLost = vi.fn();
    const { video } = renderPlayer({
      src,
      isHlsSource: true,
      startSec: 30,
      onError,
      onSessionLost,
    });
    await waitFor(() => {
      expect(video).toHaveAttribute("src", src);
    });
    return { video, onError, onSessionLost };
  }

  // The native engine reports an evicted session's segment 404 only as a
  // network error. `rebaseAt: null` is an error report instead.
  it.each([
    ["rebases at the playhead instead of failing", 2, { readyState: 4, currentTime: 95 }, 95],
    ["rebases at the source start when nothing has loaded", 2, { readyState: 0, currentTime: 0 }, 30],
    ["still reports a decode error", 3, { readyState: 4, currentTime: 95 }, null],
  ])("%s", async (_name, code, state, rebaseAt) => {
    const { video, onError, onSessionLost } = await renderNativeHls();

    failMedia(video, code, state);

    expect(onSessionLost.mock.calls).toEqual(rebaseAt === null ? [] : [[rebaseAt]]);
    expect(onError).toHaveBeenCalledTimes(rebaseAt === null ? 1 : 0);
  });

  it("leaves a direct-play network error to the error report", () => {
    stubMediaError();
    const onError = vi.fn();
    const onSessionLost = vi.fn();
    const { video } = renderPlayer({ onError, onSessionLost });

    failMedia(video, 2, { readyState: 4, currentTime: 95 });

    expect(onError).toHaveBeenCalledExactlyOnceWith(
      "A network error interrupted video playback.",
    );
    expect(onSessionLost).not.toHaveBeenCalled();
  });
});

describe("VideoPlayer native HLS manifest preflight", () => {
  const firstSrc = "/api/movies/1/hls/remux/playlist.m3u8?start=590";
  const secondSrc =
    "/api/movies/1/hls/remux/playlist.m3u8?start=700&reload=1";
  const nativeHls = { src: firstSrc, isHlsSource: true };

  it("uses one authenticated preflight, releases its body, and reports metadata", async () => {
    const { response, cancel } = nativeManifestResponse(200, {
      "X-Igloo-Effective-Profile": "remux",
      "X-Igloo-Actual-Start": "581",
    });
    const fetchMock = stubNativeFetch(vi.fn().mockResolvedValue(response));
    const onEffectiveProfile = vi.fn();
    const onActualStart = vi.fn();

    const { video } = renderPlayer({
      ...nativeHls,
      sessionStartSec: 590,
      onEffectiveProfile,
      onActualStart,
    });

    await waitFor(() => {
      expect(video).toHaveAttribute("src", firstSrc);
    });
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(firstSrc, {
      credentials: "include",
      signal: expect.any(AbortSignal),
    });
    expect(cancel).toHaveBeenCalledOnce();
    expect(onEffectiveProfile).toHaveBeenCalledWith("remux");
    expect(onActualStart).toHaveBeenCalledWith(581);
  });

  it("tells the preflight how far into a window at 0 it plays from", async () => {
    const src = "/api/movies/1/hls/remux/playlist.m3u8?start=0";
    const { response } = nativeManifestResponse(200, {});
    const fetchMock = stubNativeFetch(vi.fn().mockResolvedValue(response));

    const { video } = renderPlayer({ ...nativeHls, src, startSec: 8, onManifestLoaded: vi.fn() });

    await waitFor(() => expect(video).toHaveAttribute("src", src));
    expect(fetchMock).toHaveBeenCalledExactlyOnceWith(`${src}&play_offset=8`, expect.anything());
  });

  it("issues only one preflight through the Strict Mode effect probe", async () => {
    const { response } = nativeManifestResponse(200, {
      "X-Igloo-Actual-Start": "581",
    });
    const fetchMock = stubNativeFetch(vi.fn().mockResolvedValue(response));
    const videoRef = createRef<HTMLVideoElement>();

    render(
      <StrictMode>
        <VideoPlayer
          videoRef={videoRef}
          src={firstSrc}
          isHlsSource
          title="Test Movie"
          onError={vi.fn()}
          sessionStartSec={590}
          onActualStart={vi.fn()}
        />
      </StrictMode>,
    );

    await waitFor(() => {
      expect(videoRef.current).toHaveAttribute("src", firstSrc);
    });
    expect(fetchMock).toHaveBeenCalledOnce();
  });

  it("skips the preflight when native HLS has no manifest consumer", () => {
    const fetchMock = stubNativeFetch(vi.fn());

    const { video } = renderPlayer(nativeHls);

    expect(video).toHaveAttribute("src", firstSrc);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("aborts a stale preflight and never assigns its obsolete source", async () => {
    const first = deferredResponse();
    const second = deferredResponse();
    const fetchMock = stubNativeFetch(
      vi.fn().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise),
    );
    const { videoRef, rerender } = renderPlayer({
      ...nativeHls,
      sessionStartSec: 590,
      onActualStart: vi.fn(),
    });
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledOnce();
    });
    const firstSignal = fetchMock.mock.calls[0][1]?.signal as AbortSignal;

    rerender({ src: secondSrc, sessionStartSec: 700 });
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledTimes(2);
    });
    expect(firstSignal.aborted).toBe(true);

    await act(async () => {
      first.resolve(nativeManifestResponse(200).response);
      second.resolve(nativeManifestResponse(200).response);
    });
    await waitFor(() => {
      expect(videoRef.current).toHaveAttribute("src", secondSrc);
    });
    expect(videoRef.current).not.toHaveAttribute("src", firstSrc);
  });

  it("honors a capacity 503 without immediately assigning the failing source", async () => {
    const { response, cancel } = nativeManifestResponse(503, {
      "Retry-After": "7",
    });
    const fetchMock = stubNativeFetch(vi.fn().mockResolvedValue(response));
    const onCapacityBusy = vi.fn();

    const { video } = renderPlayer({ ...nativeHls, onCapacityBusy });

    await waitFor(() => {
      expect(onCapacityBusy).toHaveBeenCalledWith(7);
    });
    expect(cancel).toHaveBeenCalledOnce();
    expect(fetchMock).toHaveBeenCalledOnce();
    expect(video).not.toHaveAttribute("src");
  });

  it("routes a manifest 404 to onSessionLost instead of the native player", async () => {
    const { response, cancel } = nativeManifestResponse(404);
    const fetchMock = stubNativeFetch(vi.fn().mockResolvedValue(response));
    const onSessionLost = vi.fn();

    const { video } = renderPlayer({ ...nativeHls, onSessionLost });

    await waitFor(() => {
      expect(onSessionLost).toHaveBeenCalledWith(0);
    });
    // onSessionLost alone must enable the preflight; without it Safari would
    // hand the dead session's 404 to the native player as a generic error.
    expect(fetchMock).toHaveBeenCalledOnce();
    expect(cancel).toHaveBeenCalledOnce();
    expect(video).not.toHaveAttribute("src");
  });

  it("says that the file was changed when the preflight answers 409", async () => {
    stubNativeFetch(vi.fn().mockResolvedValue(nativeManifestResponse(409).response));
    const onError = vi.fn();

    const { video } = renderPlayer({ ...nativeHls, onError, onActualStart: vi.fn() });

    await waitFor(() => {
      expect(onError).toHaveBeenCalledExactlyOnceWith(VIDEO_FILE_CHANGED_MESSAGE);
    });
    expect(video).not.toHaveAttribute("src");
  });

  it.each([
    [
      "assigns a 404 source normally when no onSessionLost consumer exists",
      () => vi.fn().mockResolvedValue(nativeManifestResponse(404).response),
    ],
    [
      "lets native HLS load normally after an unexpected preflight failure",
      () => vi.fn().mockRejectedValue(new Error("network down")),
    ],
  ])("%s", async (_name, makeFetch) => {
    const fetchMock = stubNativeFetch(makeFetch());

    const { video } = renderPlayer({
      ...nativeHls,
      onActualStart: vi.fn(),
      sessionStartSec: 590,
    });

    await waitFor(() => {
      expect(video).toHaveAttribute("src", firstSrc);
    });
    expect(fetchMock).toHaveBeenCalledOnce();
  });

  it.each([
    ["fails", () => vi.fn().mockRejectedValue(new Error("network down"))],
    ["is refused", () => vi.fn().mockResolvedValue(nativeManifestResponse(500).response)],
  ])("ends a wait for the server when the preflight %s", async (_name, makeFetch) => {
    stubNativeFetch(makeFetch());
    const onManifestLoaded = vi.fn();

    const { video } = renderPlayer({ ...nativeHls, onManifestLoaded });

    await waitFor(() => expect(video).toHaveAttribute("src", firstSrc));
    expect(onManifestLoaded).toHaveBeenCalledOnce();
  });

  it("falls back to native loading when the preflight stalls past the timeout", async () => {
    vi.useFakeTimers();
    stubNativeFetch(
      vi.fn(
        (_url: string, options: { signal: AbortSignal }) =>
          new Promise<Response>((_resolve, reject) => {
            options.signal.addEventListener("abort", () =>
              reject(new DOMException("aborted", "AbortError")),
            );
          }),
      ),
    );
    const onSessionLost = vi.fn();

    const { video } = renderPlayer({ ...nativeHls, onSessionLost });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(HLS_JS_LOAD_TIMEOUT_MS - 1);
    });
    expect(video).not.toHaveAttribute("src");

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(video).toHaveAttribute("src", firstSrc);
    expect(onSessionLost).not.toHaveBeenCalled();
  });
});

// A picture-in-picture or native fullscreen scrubber writes currentTime
// directly, and a drag reads currentTime as the previous pending target, so
// the page's rebase rule needs every seek measured from where playback last
// came to rest. Otherwise a far seek waits minutes for a segment the encoder
// has not reached. A run of seeks is reported once it settles: reporting each
// step of a drag would rebase, and start a transcode, once per 120 s of travel.
// Element times below are seconds on the element's clock; the session starts
// at 990 in the title, so element 10 is 1000 in the title.
function setPlayhead(video: HTMLElement, currentTime: number, seeking = false) {
  Object.defineProperty(video, "currentTime", {
    configurable: true,
    writable: true,
    value: currentTime,
  });
  Object.defineProperty(video, "seeking", {
    configurable: true,
    value: seeking,
  });
}

function playTo(video: HTMLElement, time: number) {
  setPlayhead(video, time);
  fireEvent(video, new Event("timeupdate"));
}

const sessionSrc =
  "/api/movies/1/hls/1080p_8mbps/playlist.m3u8?playback_session=uuid&start=990";

async function renderSessionPlayer(props: Partial<PlayerProps> = {}) {
  vi.useFakeTimers();
  const playerRef = createRef<VideoPlayerHandle>();
  const onSeekOutsideSession = vi.fn();
  const result = renderPlayer({
    ref: playerRef,
    src: sessionSrc,
    isHlsSource: true,
    startSec: 1000,
    sessionStartSec: 990,
    onSeekOutsideSession,
    ...props,
  });
  await act(async () => {});
  setPlayhead(result.video, 0);
  const seek = (sec: number) => {
    act(() => {
      playerRef.current?.seek(sec);
    });
  };
  return { ...result, onSeekOutsideSession, playerRef, seek };
}

describe("VideoPlayer title time", () => {
  it("reports times from the session's requested start until the manifest names one", async () => {
    const onTimeUpdate = vi.fn();
    const onDurationChange = vi.fn();
    const { video } = await renderSessionPlayer({ onTimeUpdate, onDurationChange });

    playTo(video, 12);
    Object.defineProperty(video, "duration", { configurable: true, value: 300 });
    fireEvent(video, new Event("durationchange"));

    expect(onTimeUpdate).toHaveBeenLastCalledWith(1002, true);
    expect(onDurationChange).toHaveBeenLastCalledWith(1290);
  });

  it("reports times from the measured start once the manifest names it", async () => {
    const onTimeUpdate = vi.fn();
    const { video } = await renderSessionPlayer({ onTimeUpdate });

    loadWithHeaders(fakeHlsInstances[0], { "X-Igloo-Actual-Start": "981" });
    playTo(video, 19);

    expect(onTimeUpdate).toHaveBeenLastCalledWith(1000, true);
  });

  // A load, a reset and a media recovery all leave the element at 0, so a
  // reading there is not where the viewer played to.
  it("says when a reading is the start of the source's own clock", async () => {
    const onTimeUpdate = vi.fn();
    const { video } = await renderSessionPlayer({ onTimeUpdate });

    playTo(video, 0);

    expect(onTimeUpdate).toHaveBeenLastCalledWith(990, false);
  });

  it("reports a lost session and a pre-recovery playhead in the title", async () => {
    const onSessionLost = vi.fn();
    const onDecodeFailure = vi.fn(() => true);
    const { video } = await renderSessionPlayer({ onSessionLost, onDecodeFailure });
    const hls = fakeHlsInstances[0];

    act(() => {
      hls.trigger("hlsFragBuffered", {});
    });
    setPlayhead(video, 50);
    fail(hls, MEDIA_ERROR, MEDIA_ERROR, networkError("fragLoadError", false, 404));

    expect(onDecodeFailure).toHaveBeenCalledWith({ timeSec: 1040, playing: false });
    expect(onSessionLost).toHaveBeenCalledWith(1040);
  });

  it("judges a seek before the session against the measured start", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    loadWithHeaders(fakeHlsInstances[0], { "X-Igloo-Actual-Start": "981" });

    seek(985);
    expect(video.currentTime).toBe(4);
    seek(980);
    await advance(HLS_SEEK_SETTLE_MS);

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(980);
  });

  it("moves the element to a target the session can serve", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seek(1050);
    await advance(HLS_SEEK_SETTLE_MS);

    expect(video.currentTime).toBe(60);
    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });
});

describe("VideoPlayer HLS seek reporting", () => {
  const laterSrc = sessionSrc.replace("start=990", "start=3990");

  function seekTo(video: HTMLElement, time: number) {
    setPlayhead(video, time, true);
    fireEvent(video, new Event("seeking"));
  }

  function settleAt(video: HTMLElement, time: number) {
    setPlayhead(video, time);
    fireEvent(video, new Event("seeked"));
  }

  // Lets the element go quiet for long enough that the pending run is reported.
  const settleSeeks = () => advance(HLS_SEEK_SETTLE_MS);

  it("reports a seek before playback settles from the start the source was built for", async () => {
    const { video, onSeekOutsideSession } = await renderSessionPlayer();

    seekTo(video, 3010);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  it("measures a seek from the playhead playback last settled at", async () => {
    const { video, onSeekOutsideSession } = await renderSessionPlayer();

    // 1190 is more than 120 s past the start, but not past 1140.
    playTo(video, 150);
    seekTo(video, 200);
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("waits for the element to go quiet before reporting", async () => {
    const { video, onSeekOutsideSession } = await renderSessionPlayer();

    seekTo(video, 3010);
    await advance(HLS_SEEK_SETTLE_MS - 1);

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("reports a run of seeks once, to where it ended", async () => {
    const { video, onSeekOutsideSession } = await renderSessionPlayer();

    playTo(video, 42);
    seekTo(video, 100);
    // timeupdate also fires while a seek is pending; it is not a resting point.
    fireEvent(video, new Event("timeupdate"));
    await advance(HLS_SEEK_SETTLE_MS - 1);
    seekTo(video, 160);
    await advance(HLS_SEEK_SETTLE_MS - 1);
    seekTo(video, 220);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(1210);
  });

  it("moves the resting point once a seek completes", async () => {
    const { video, onSeekOutsideSession } = await renderSessionPlayer();

    playTo(video, 42);
    seekTo(video, 100);
    settleAt(video, 100);
    // 1190 is past 1032 + 120 but not past 1090 + 120.
    seekTo(video, 200);
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("measures a new source from its own start, not the previous source's playhead", async () => {
    const { video, rerender, onSeekOutsideSession } = await renderSessionPlayer();
    playTo(video, 2500);

    rerender({ src: laterSrc, startSec: 4000, sessionStartSec: 3990 });
    await act(async () => {});
    seekTo(video, 15);
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("drops an element seek the source change already answered", async () => {
    const { video, rerender, onSeekOutsideSession } = await renderSessionPlayer();
    seekTo(video, 3010);

    rerender({ src: laterSrc, startSec: 4000, sessionStartSec: 3990 });
    await act(async () => {});
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("reports seeks on native HLS too", async () => {
    capabilities.nativeHls = true;
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("#EXTM3U")));
    const { video, onSeekOutsideSession } = await renderSessionPlayer();

    seekTo(video, 3010);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  it("reports a far element seek chosen again after two seeks from the page", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    playTo(video, 42);

    seekTo(video, 300);
    seek(4000);
    seek(1050);
    seekTo(video, 300);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(1290);
  });

  it("reports a far element seek chosen again after one elsewhere had replaced the page's", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    playTo(video, 42);

    seekTo(video, 300);
    seek(4000);
    seekTo(video, 400);
    seekTo(video, 300);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(1290);
  });

  it("takes a seek to the window's start for the viewer's once the element has left its end", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    playTo(video, 42);
    fireEvent(video, new Event("ended"));
    seekTo(video, 30);
    settleAt(video, 30);
    Object.defineProperty(video, "paused", { configurable: true, value: false });

    seek(4000);
    seekTo(video, 0);
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  // The element would wait minutes for a segment far past the encoder.
  it("holds a far seek from the page: the element stays and the report follows", async () => {
    const onTimeUpdate = vi.fn();
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer({
      onTimeUpdate,
    });

    seek(4000);
    expect(video.currentTime).toBe(0);
    // The old session's time must not move the held target back.
    playTo(video, 3);
    expect(onTimeUpdate).not.toHaveBeenCalled();

    await settleSeeks();
    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
    playTo(video, 4);
    expect(onTimeUpdate).toHaveBeenLastCalledWith(994, true);
  });

  it("holds a seek before the session's start", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seek(900);
    await settleSeeks();

    expect(video.currentTime).toBe(0);
    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(900);
  });

  // A drag seeks on every pointer move; each rebase is a new session.
  it("reports a drag of held seeks once, to where it ended", async () => {
    const { seek, onSeekOutsideSession } = await renderSessionPlayer();

    for (const target of [3980, 3970, 3960, 3950]) {
      seek(target);
      await advance(HLS_SEEK_SETTLE_MS - 1);
    }
    await advance(1);

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(3950);
  });

  it("drops a held target when the drag comes back into the session", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seek(4000);
    seek(1050);
    await settleSeeks();

    expect(video.currentTime).toBe(60);
    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  // The page's seeks and the element's own (PiP, native scrubbers) used to
  // settle on separate timers, and the first to fire decided.
  it("lets an element seek made after a held seek replace it", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seek(4000);
    seekTo(video, 2010);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(3000);
  });

  it("lets a held seek replace an element seek made before it", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seekTo(video, 2010);
    seek(4000);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  // `seeking` fires a task after the write, once per write, so a drag step made
  // just before a far click is announced after it.
  it("keeps a held target through the late events of the seeks made before it", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    Object.defineProperty(video, "readyState", {
      configurable: true,
      value: HTMLMediaElement.HAVE_METADATA,
    });
    playTo(video, 42);

    seek(1050);
    seek(1060);
    setPlayhead(video, 70, true);
    seek(4000);
    fireEvent(video, new Event("seeking"));
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  // The old session can serve this one, so nothing is left to report.
  it("lets an element seek close to the playhead replace a held seek", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    playTo(video, 42);
    seek(4000);
    seekTo(video, 42.3);
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("lets an element seek made after a late event replace the held seek", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    setPlayhead(video, 60, true);
    seek(4000);
    fireEvent(video, new Event("seeking"));
    seekTo(video, 2010);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(3000);
  });

  // hls.js moves the playhead to get past a stall or a buffer gap, and says so
  // before the element does. A gap can be longer than a second.
  it.each([
    ["a stall nudge", "bufferNudgeOnStall", 42.3],
    ["a jump over a buffer gap", "bufferSeekOverHole", 44.5],
  ])("keeps a held target through %s", async (_name, details, movedTo) => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    playTo(video, 42);
    seek(4000);
    setPlayhead(video, movedTo, true);
    fail(fakeHlsInstances[0], { type: "mediaError", details, fatal: false });
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  it("keeps a held target through hls.js's seek to its start", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seek(4000);
    setPlayhead(video, 10, true);
    act(() => {
      fakeHlsInstances[0].trigger("hlsFragBuffered", {});
    });
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(video.currentTime).toBe(10);
    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  // An aborted fragment reports as buffered too, and hls.js waits for the next.
  it("keeps a held target when hls.js seeks to its start on a later fragment", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    const bufferFragment = () =>
      act(() => {
        fakeHlsInstances[0].trigger("hlsFragBuffered", {});
      });

    seek(4000);
    bufferFragment();
    setPlayhead(video, 10, true);
    bufferFragment();
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  // The element seeks to a time written before its metadata once that arrives.
  it("keeps a held target through a seek made before the metadata", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seek(990.5);
    expect(video.currentTime).toBe(0.5);
    seek(4000);
    seekTo(video, 0.5);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  it("keeps a held target through hls.js's seek back after a media recovery", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    const hls = fakeHlsInstances[0];
    act(() => {
      hls.trigger("hlsFragBuffered", {});
    });
    loadManifest(hls);
    playTo(video, 42);

    seek(4000);
    fail(hls, MEDIA_ERROR);
    setPlayhead(video, 42, true);
    act(() => {
      hls.trigger("hlsFragBuffered", {});
    });
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  // hls.js leaves the playhead alone while a seek is pending.
  it("lets an element seek pending as the first fragment buffers replace a held seek", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seek(4000);
    setPlayhead(video, 2010, true);
    act(() => {
      fakeHlsInstances[0].trigger("hlsFragBuffered", {});
    });
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(3000);
  });

  it("lets an element seek back to the start replace a held seek as a later fragment buffers", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    const bufferFragment = () =>
      act(() => {
        fakeHlsInstances[0].trigger("hlsFragBuffered", {});
      });
    setPlayhead(video, 10, true);
    bufferFragment();
    playTo(video, 42);

    seek(4000);
    setPlayhead(video, 10, true);
    bufferFragment();
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  // A fatal one gave up without moving the playhead.
  it("lets an element seek pending at a fatal buffer gap replace a held seek", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();
    playTo(video, 42);

    seek(4000);
    setPlayhead(video, 60, true);
    fail(fakeHlsInstances[0], {
      type: "mediaError",
      details: "bufferSeekOverHole",
      fatal: true,
    });
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("lets an element seek back to a time the element already reached replace a held seek", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    setPlayhead(video, 60, true);
    seek(4000);
    fireEvent(video, new Event("seeking"));
    settleAt(video, 60);
    seekTo(video, 60);
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  // WebKit reads the time as written, then clamps it before the event.
  it("keeps a held target when an earlier seek is clamped to the end of the stream", async () => {
    const { video, seek, playerRef, onSeekOutsideSession } = await renderSessionPlayer();
    let streamEnd = 12.5;
    Object.defineProperty(video, "seekable", {
      configurable: true,
      value: { length: 1, start: () => 0, end: () => streamEnd },
    });

    seek(1050);
    setPlayhead(video, 60, true);
    seek(4000);
    expect(playerRef.current?.seekTargetSec()).toBe(4000);
    seekTo(video, 12.5);
    streamEnd = 16.5;
    expect(playerRef.current?.seekTargetSec()).toBe(4000);
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  it("keeps a held target through the native player's seek to its start", async () => {
    capabilities.nativeHls = true;
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("#EXTM3U")));
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seek(4000);
    setPlayhead(video, 0, true);
    fireEvent(video, new Event("loadedmetadata"));
    expect(video.currentTime).toBe(10);
    fireEvent(video, new Event("seeking"));
    await settleSeeks();

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
  });

  // A reload (capacity retry, lost session) does not answer the seek, and
  // dropping it lost the viewer's position.
  it("reports a held target at once when the source is replaced", async () => {
    const { seek, rerender, onSeekOutsideSession } = await renderSessionPlayer();

    seek(4000);
    rerender({ src: `${sessionSrc}&reload=1` });

    expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(4000);
    await settleSeeks();
    expect(onSeekOutsideSession).toHaveBeenCalledOnce();
  });

  it("says where a seek under way ends", async () => {
    const { video, seek, playerRef } = await renderSessionPlayer();
    const target = () => playerRef.current?.seekTargetSec();
    expect(target()).toBeNull();

    seekTo(video, 60);
    await settleSeeks();
    expect(target()).toBe(1050);

    // A newer seek counts at once, before the element's `seeking` event.
    seekTo(video, 70);
    setPlayhead(video, 80, true);
    expect(target()).toBe(1070);
    seek(1000);
    expect(target()).toBe(1000);

    // Held: the element is still on its way to the older target.
    seek(4000);
    expect(target()).toBe(4000);
    // The browser's own controls seek again.
    setPlayhead(video, 60, true);
    expect(target()).toBe(1050);
    seekTo(video, 60);

    await settleSeeks();
    settleAt(video, 60);
    expect(target()).toBeNull();
  });

  it.each([
    ["at once", false],
    ["after its report was due", true],
  ])("still knows a seek's target when a media recovery empties the element %s", async (_name, late) => {
    const { video, playerRef } = await renderSessionPlayer();

    seekTo(video, 60);
    if (late) await settleSeeks();
    setPlayhead(video, 0, false);
    fireEvent(video, new Event("timeupdate"));
    expect(playerRef.current?.seekTargetSec()).toBe(1050);

    setPlayhead(video, 5, false);
    fireEvent(video, new Event("timeupdate"));
    expect(playerRef.current?.seekTargetSec()).toBeNull();
  });

  it("no longer counts a seek as under way once it completes", async () => {
    const { video, playerRef } = await renderSessionPlayer();

    seekTo(video, 60);
    settleAt(video, 60);

    expect(playerRef.current?.seekTargetSec()).toBeNull();
  });

  it("drops an unsettled far seek once the page seeks inside the session", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer();

    seekTo(video, 4000);
    seek(1050);
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("drops a held target on unmount", async () => {
    const { seek, unmount, onSeekOutsideSession } = await renderSessionPlayer();

    seek(4000);
    unmount();
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  it("never holds or reports a direct-play seek", async () => {
    const { video, seek, onSeekOutsideSession } = await renderSessionPlayer({
      src: "/api/movies/1/stream",
      isHlsSource: false,
      sessionStartSec: 0,
    });

    seek(4000);
    expect(video.currentTime).toBe(4000);
    seekTo(video, 4000);
    await settleSeeks();

    expect(onSeekOutsideSession).not.toHaveBeenCalled();
  });

  // A watch room's stream keeps the room's start.
  it("moves the element for any seek without an outside-session consumer", async () => {
    const { video, seek } = await renderSessionPlayer({
      onSeekOutsideSession: undefined,
    });

    seek(4000);

    expect(video.currentTime).toBe(3010);
  });

  describe("in a playlist still being written", () => {
    async function renderGrowing(details: FakeHlsInstance["latestLevelDetails"]) {
      const player = await renderSessionPlayer();
      fakeHlsInstances[0].latestLevelDetails = details;
      return player;
    }

    it("holds a seek from the page past what is written, and reports it", async () => {
      const { video, seek, onSeekOutsideSession } = await renderGrowing({ live: true, edge: 30 });
      playTo(video, 12);

      seek(1020.5);
      await settleSeeks();

      expect(video.currentTime).toBe(12);
      expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(1020.5);
    });

    it.each([
      ["up to what is written", { live: true, edge: 30 }],
      ["anywhere once it is complete", { live: false, edge: 30 }],
    ])("moves the element %s", async (_name, details) => {
      const { video, seek, onSeekOutsideSession } = await renderGrowing(details);
      const targetSec = details.live ? 1020 : 1050;
      playTo(video, 12);

      seek(targetSec);
      await settleSeeks();

      expect(video.currentTime).toBe(targetSec - 990);
      expect(onSeekOutsideSession).not.toHaveBeenCalled();
    });

    it("does not hold a seek whose window would open where this one did", async () => {
      const { video, seek, onSeekOutsideSession } = await renderSessionPlayer({
        sessionStartSec: 0,
        startSec: 0,
      });
      fakeHlsInstances[0].latestLevelDetails = { live: true, edge: 5 };

      seek(10.9);
      expect(video.currentTime).toBe(10.9);
      act(() => {
        fakeHlsInstances[0].trigger("hlsLevelUpdated", { details: { live: true, edge: 5 } });
      });
      await settleSeeks();
      expect(onSeekOutsideSession).not.toHaveBeenCalled();

      seek(11);
      await settleSeeks();
      expect(video.currentTime).toBe(10.9);
      expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(11);
    });

    // Chromium stops the element at 15 and has moved the end a little by the event.
    it("keeps an early seek the browser stopped at the end of the playlist", async () => {
      const { video, seek, onSeekOutsideSession } = await renderGrowing(null);
      seek(1010);
      loadManifest(fakeHlsInstances[0]);
      fakeHlsInstances[0].latestLevelDetails = { live: true, edge: 15 };
      act(() => {
        fakeHlsInstances[0].trigger("hlsLevelUpdated", { details: { live: true, edge: 15 } });
      });

      Object.defineProperty(video, "seekable", {
        configurable: true,
        value: { length: 1, start: () => 0, end: () => 15.011 },
      });
      setPlayhead(video, 15, true);
      fireEvent.seeking(video);
      await settleSeeks();

      expect(onSeekOutsideSession).toHaveBeenCalledExactlyOnceWith(1010);
    });

    it.each([
      ["just before an older seek near the end", 29.98, 29.95, 30],
      ["at the end, after an older seek further back", 5, 15, 15.011],
    ])("takes a seek for the viewer's: %s", async (_name, olderSec, viewerSec, seekableEnd) => {
      const { video, seek, onSeekOutsideSession } = await renderGrowing({ live: false, edge: 30 });
      Object.defineProperty(video, "seekable", {
        configurable: true,
        value: { length: 1, start: () => 0, end: () => seekableEnd },
      });
      seek(990 + olderSec);
      setPlayhead(video, olderSec, true);
      seek(4000);

      setPlayhead(video, viewerSec, true);
      fireEvent.seeking(video);
      await settleSeeks();

      expect(onSeekOutsideSession).not.toHaveBeenCalled();
    });

    it.each([
      ["past the end of a growing playlist", { live: true, edge: 15 }, [1010]],
      ["inside a growing playlist", { live: true, edge: 30 }, []],
      ["inside a complete playlist", { live: false, edge: 5000 }, []],
    ])("judges a seek made before it loaded: %s", async (_name, details, reported) => {
      const { seek, onSeekOutsideSession } = await renderGrowing(null);

      seek(1010);
      await settleSeeks();
      expect(onSeekOutsideSession).not.toHaveBeenCalled();
      loadManifest(fakeHlsInstances[0]);
      fakeHlsInstances[0].latestLevelDetails = details;
      act(() => {
        fakeHlsInstances[0].trigger("hlsLevelUpdated", { details });
      });
      await settleSeeks();

      expect(onSeekOutsideSession.mock.calls.flat()).toEqual(reported);
    });
  });
});

describe("VideoPlayer seek before the source has opened", () => {
  it.each([
    ["direct play", "/api/movies/1/stream", false, 0, 940],
    ["native HLS", sessionSrc, true, 990, 995],
  ])("opens there: %s", async (_name, src, isHlsSource, sessionStartSec, targetSec) => {
    capabilities.nativeHls = true;
    const onStartApplied = vi.fn();
    const { video, seek } = await renderSessionPlayer({
      src,
      isHlsSource,
      sessionStartSec,
      onStartApplied,
    });

    seek(targetSec);
    fireEvent.loadedMetadata(video);

    expect(onStartApplied).toHaveBeenCalledExactlyOnceWith(targetSec);
    expect(video.currentTime).toBe(targetSec - sessionStartSec);
  });

  it("loads from there with hls.js", async () => {
    const { seek } = await renderSessionPlayer();

    seek(990);
    loadManifest(fakeHlsInstances[0]);

    expect(fakeHlsInstances[0].startLoadPositions).toEqual([0]);
  });

  it("writes the place again once the manifest names the measured start", async () => {
    const { video, seek, playerRef } = await renderSessionPlayer();
    const hls = fakeHlsInstances[0];
    let atLoad: number | undefined;
    Object.assign(hls, { startLoad: () => (atLoad = video.currentTime) });

    seek(1010);
    expect(video.currentTime).toBe(20);
    loadWithHeaders(hls, { "X-Igloo-Actual-Start": "988" });
    loadManifest(hls);
    expect(atLoad).toBe(22);
    // The element's seek there says so only once it has metadata.
    setPlayhead(video, video.currentTime, true);
    fireEvent.seeking(video);

    expect(playerRef.current?.seekTargetSec()).toBe(1010);
  });

  it("goes back there when hls.js had already begun to load its start", async () => {
    const { video, seek } = await renderSessionPlayer();
    loadManifest(fakeHlsInstances[0]);
    expect(fakeHlsInstances[0].startLoadPositions).toEqual([10]);

    seek(990);
    // hls.js goes to its start as the first fragment buffers.
    setPlayhead(video, 10, true);
    act(() => {
      fakeHlsInstances[0].trigger("hlsFragBuffered", {});
    });

    expect(video.currentTime).toBe(0);
  });

  it("still opens at the start for a seek the session cannot serve", async () => {
    const { seek } = await renderSessionPlayer();

    seek(4000);
    loadManifest(fakeHlsInstances[0]);

    expect(fakeHlsInstances[0].startLoadPositions).toEqual([10]);
  });
});

// The player reports a held seek in the effect that loads the new source,
// which runs before its parent's stream window enters the new window.
describe("VideoPlayer held seek and its stream window", () => {
  type HarnessProps = {
    windowKey: string;
    src: string;
    decisions: StreamWindowDecision[];
    playerRef: React.RefObject<VideoPlayerHandle | null>;
    /** Runs in the commit, after the player's layout effects. */
    duringCommit?: () => void;
  };

  function StreamWindowHarness({
    windowKey,
    src,
    decisions,
    playerRef,
    duringCommit,
  }: HarnessProps) {
    const videoRef = useRef<HTMLVideoElement>(null);
    useLayoutEffect(() => {
      duringCommit?.();
    });
    const streamWindow = useStreamWindow({
      windowKey,
      streamUrl: src,
      isHls: true,
      active: true,
      onDecision: (decision) => decisions.push(decision),
      viewer: {
        media: { kind: "movie", id: 1 },
        playbackSessionId: "uuid",
        videoRef,
        changingWindow: () => false,
        keepsWindow: () => true,
        pendingSeekSec: () => null,
        positionSec: () => 1000,
        resolvedMode: "remux",
        techLoaded: true,
        directAvailable: false,
        hevcCopyFallbackMode: "1080p_8mbps",
      },
    });
    return (
      <VideoPlayer
        ref={playerRef}
        videoRef={videoRef}
        src={src}
        isHlsSource
        title="Test Movie"
        onError={streamWindow.playerError}
        onDecodeFailure={streamWindow.decodeFailure}
        startSec={1000}
        sessionStartSec={990}
        onSeekOutsideSession={streamWindow.seekOutsideSession}
      />
    );
  }

  async function renderHarness() {
    vi.useFakeTimers();
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("")));
    const decisions: StreamWindowDecision[] = [];
    const playerRef = createRef<VideoPlayerHandle>();
    const props = {
      windowKey: "movie:1:remux:0:uuid:990:hevc",
      src: sessionSrc,
      decisions,
      playerRef,
    };
    const result = render(<StreamWindowHarness {...props} />);
    await act(async () => {});
    const video = screen.getByLabelText<HTMLVideoElement>(
      "Video player for Test Movie",
    );
    setPlayhead(video, 0);
    const rerender = (next: Partial<HarnessProps>) =>
      result.rerender(<StreamWindowHarness {...props} {...next} />);
    const hold = (sec: number) => {
      act(() => {
        playerRef.current?.seek(sec);
      });
    };
    return { decisions, playerRef, rerender, video, hold };
  }

  it("drops a seek held when the stream switches mode", async () => {
    const { decisions, rerender, hold } = await renderHarness();
    hold(4000);
    fail(fakeHlsInstances[0], MEDIA_ERROR, MEDIA_ERROR);
    rerender({
      windowKey: "movie:1:1080p_8mbps:0:uuid:990",
      src: sessionSrc.replace("1080p_8mbps", "1080p_8mbps&switched=1"),
    });
    await advance(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([
      expect.objectContaining({ kind: "switch-mode", mode: "1080p_8mbps" }),
    ]);
  });

  it("rebases a seek held across a reload of the same window", async () => {
    const { decisions, rerender, hold } = await renderHarness();
    hold(4000);

    rerender({ src: `${sessionSrc}&reload=1` });

    expect(decisions).toEqual([{ kind: "rebase", atSec: 4000, sessionLost: false }]);
  });

  // Passive effects run after paint, so the old source's timer can fire once
  // the next window's inputs are committed.
  it("drops an element seek the old source fires as the next window commits", async () => {
    const { decisions, rerender, video } = await renderHarness();

    rerender({
      windowKey: "movie:1:1080p_8mbps:0:uuid:990",
      src: sessionSrc.replace("1080p_8mbps", "1080p_8mbps&quality=1"),
      // Not fireEvent: its own act, nested in the render's, warns.
      duringCommit: () => {
        setPlayhead(video, 3010, true);
        video.dispatchEvent(new Event("seeking"));
      },
    });
    await advance(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([]);
  });

  it("reports a seek made since the page left the window, near or far", async () => {
    const { decisions, playerRef, rerender, video } = await renderHarness();
    const seekTo = (sec: number) => {
      setPlayhead(video, sec, true);
      fireEvent(video, new Event("seeking"));
    };
    const change = (count: number) =>
      rerender({
        src: `${sessionSrc}&change=${count}`,
        // As the element does when its source goes.
        duringCommit: () => setPlayhead(video, 0),
      });

    playerRef.current?.leaveWindow();
    seekTo(11);
    change(1);
    expect(decisions).toEqual([{ kind: "rebase", atSec: 1001, sessionLost: false }]);

    playerRef.current?.leaveWindow();
    seekTo(3010);
    change(2);
    expect(decisions.slice(1)).toEqual([{ kind: "rebase", atSec: 4000, sessionLost: false }]);

    // Nobody left this window, so the change is not a seek's.
    seekTo(4010);
    change(3);
    expect(decisions).toHaveLength(2);
  });

  // hls.js makes short seeks of its own to get a stalled stream going.
  it("drops a seek hls.js made since the page left the window", async () => {
    const { decisions, playerRef, rerender, video } = await renderHarness();
    playerRef.current?.leaveWindow();
    setPlayhead(video, 11, true);
    fail(fakeHlsInstances[0], {
      type: "mediaError",
      details: "bufferNudgeOnStall",
      fatal: false,
    });
    fireEvent(video, new Event("seeking"));

    rerender({ src: `${sessionSrc}&change=1`, duringCommit: () => setPlayhead(video, 0) });

    expect(decisions).toEqual([]);
  });

  it("keeps a far seek whose event comes as the next window commits", async () => {
    const { decisions, playerRef, rerender, video } = await renderHarness();
    playerRef.current?.leaveWindow();
    setPlayhead(video, 3010, true);

    rerender({
      src: `${sessionSrc}&change=1`,
      // Not fireEvent: its own act, nested in the render's, warns.
      duringCommit: () => {
        video.dispatchEvent(new Event("seeking"));
        setPlayhead(video, 0);
      },
    });

    expect(decisions).toEqual([{ kind: "rebase", atSec: 4000, sessionLost: false }]);
  });

  it("drops an element seek whose timer fires as the next window commits", async () => {
    const { decisions, rerender, video } = await renderHarness();
    setPlayhead(video, 3010, true);
    fireEvent(video, new Event("seeking"));

    rerender({
      windowKey: "movie:1:1080p_8mbps:0:uuid:990",
      src: sessionSrc.replace("1080p_8mbps", "1080p_8mbps&quality=1"),
      duringCommit: () => vi.advanceTimersByTime(HLS_SEEK_SETTLE_MS),
    });
    await advance(HLS_SEEK_SETTLE_MS);

    expect(decisions).toEqual([]);
  });
});
