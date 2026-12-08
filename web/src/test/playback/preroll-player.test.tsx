import { act, fireEvent, render, screen } from "@testing-library/react";
import { createRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import PrerollPlayer from "@/components/playback/PrerollPlayer";
import { PREROLL_MOVIE_WARMUP_SEC } from "@/lib/constants";
import type { PrerollTrailer } from "@/types/playback";

type FakeYouTubePlayer = {
  isReady: boolean;
  isPlaying: boolean;
  isMuted: boolean;
  currentTime: number;
  duration: number;
  error: string | null;
  options: {
    videoId: string | null;
    muteOnAutoplayBlocked?: boolean;
    onEnd?: () => void;
    onError?: (code: number) => void;
  } | null;
  togglePlay: ReturnType<typeof vi.fn>;
  seekTo: ReturnType<typeof vi.fn>;
  unmute: ReturnType<typeof vi.fn>;
};

const fake = vi.hoisted((): FakeYouTubePlayer => ({
  isReady: true,
  isPlaying: true,
  isMuted: false,
  currentTime: 0,
  duration: 120,
  error: null,
  options: null,
  togglePlay: vi.fn(),
  seekTo: vi.fn(),
  unmute: vi.fn(),
}));

vi.mock("@/hooks/useYouTubePlayer", () => ({
  useYouTubePlayer: (options: FakeYouTubePlayer["options"]) => {
    fake.options = options;
    return {
      containerRef: () => {},
      isReady: fake.isReady,
      isPlaying: fake.isPlaying,
      currentTime: fake.currentTime,
      duration: fake.duration,
      volume: 100,
      isMuted: fake.isMuted,
      error: fake.error,
      play: vi.fn(),
      pause: vi.fn(),
      togglePlay: fake.togglePlay,
      seekTo: fake.seekTo,
      seekForward: vi.fn(),
      seekBackward: vi.fn(),
      setVolume: vi.fn(),
      mute: vi.fn(),
      unmute: fake.unmute,
      toggleMute: vi.fn(),
      retry: vi.fn(),
    };
  },
}));

const prefersCoarse = vi.hoisted(() => ({ value: false }));
vi.mock("@/hooks/use-coarse-pointer", () => ({
  usePrefersCoarsePointer: () => prefersCoarse.value,
}));

function trailer(key: string, title: string): PrerollTrailer {
  return {
    title,
    youtube_key: key,
    source: "theaters",
    movie_id: null,
    tmdb_id: 1,
  };
}

const queue = [trailer("one", "Signal Fire"), trailer("two", "Glacier Run")];

function renderPreroll(
  overrides: Partial<React.ComponentProps<typeof PrerollPlayer>> = {},
) {
  const props = {
    trailers: queue,
    loadFailed: false,
    chromeFullscreenMode: false,
    controlsVisible: true,
    isFullscreen: false,
    isImmersiveViewport: false,
    skipButtonRef: createRef<HTMLButtonElement>(),
    onFinish: vi.fn(),
    onWarmup: vi.fn(),
    onShowControls: vi.fn(),
    onToggleFullscreen: vi.fn(),
    onExitFullscreen: vi.fn(),
    ...overrides,
  };
  const view = render(<PrerollPlayer {...props} />);
  return { ...view, props };
}

beforeEach(() => {
  fake.isReady = true;
  fake.isPlaying = true;
  fake.isMuted = false;
  fake.unmute.mockClear();
  fake.currentTime = 0;
  fake.duration = 120;
  fake.error = null;
  fake.options = null;
});

afterEach(() => {
  prefersCoarse.value = false;
});

describe("PrerollPlayer", () => {
  it("labels the trailer, announces it, and focuses Skip trailer", async () => {
    renderPreroll();

    const region = screen.getByRole("region", {
      name: "Trailers before the movie",
    });
    expect(region).toHaveTextContent("Trailer 1 of 2");
    expect(region).toHaveTextContent("Signal Fire");
    expect(fake.options?.videoId).toBe("one");
    // The embed is no Tab stop: focus and the shortcuts stay in the page.
    expect(region.querySelector("[inert]")).not.toBeNull();
    expect(
      screen.getByRole("button", { name: "Skip trailer (N)" }),
    ).toHaveFocus();
    expect(
      await screen.findByText("Trailer 1 of 2: Signal Fire"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Pause trailer (Space or K)" }),
    ).toBeInTheDocument();
    expect(screen.getByText(/Trailer keyboard shortcuts/)).toHaveClass(
      "sr-only",
    );
  });

  it("drops shortcut hints on touch-first devices", () => {
    prefersCoarse.value = true;
    renderPreroll();

    expect(
      screen.getByRole("button", { name: "Skip trailer" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Start movie" }),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Trailer keyboard shortcuts/)).toBeNull();
  });

  it("skips to the next trailer and finishes after the last one", () => {
    const { props } = renderPreroll();

    fireEvent.click(screen.getByRole("button", { name: "Skip trailer (N)" }));
    expect(
      screen.getByRole("region", { name: "Trailers before the movie" }),
    ).toHaveTextContent("Trailer 2 of 2");
    expect(fake.options?.videoId).toBe("two");
    expect(props.onFinish).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "Skip trailer (N)" }));
    expect(props.onFinish).toHaveBeenCalledTimes(1);
  });

  it("starts the movie from Start movie and from the S key", () => {
    const first = renderPreroll();
    fireEvent.click(screen.getByRole("button", { name: "Start movie (S)" }));
    expect(first.props.onFinish).toHaveBeenCalledTimes(1);
    first.unmount();

    const second = renderPreroll();
    fireEvent.keyDown(document.body, { key: "s" });
    expect(second.props.onFinish).toHaveBeenCalledTimes(1);
    expect(second.props.onShowControls).toHaveBeenCalled();
  });

  it("drives the trailer from the keyboard: N skips, Space pauses, F goes fullscreen", () => {
    const { props } = renderPreroll();

    fireEvent.keyDown(document.body, { key: "n" });
    expect(fake.options?.videoId).toBe("two");
    fireEvent.keyDown(document.body, { key: " " });
    expect(fake.togglePlay).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(document.body, { key: "F" });
    expect(props.onToggleFullscreen).toHaveBeenCalledTimes(1);
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(props.onExitFullscreen).toHaveBeenCalledTimes(1);
  });

  it("skips a trailer that fails to embed and finishes when the player itself fails", () => {
    const { props, rerender } = renderPreroll();

    act(() => fake.options?.onError?.(150));
    expect(fake.options?.videoId).toBe("two");
    expect(props.onFinish).not.toHaveBeenCalled();

    // No error code behind it: the IFrame API never loaded.
    fake.error = "Failed to load the YouTube player.";
    rerender(<PrerollPlayer {...props} />);
    expect(props.onFinish).toHaveBeenCalledTimes(1);
  });

  it("moves on when a trailer ends", () => {
    const { props } = renderPreroll();

    act(() => fake.options?.onEnd?.());
    expect(fake.options?.videoId).toBe("two");
    act(() => fake.options?.onEnd?.());
    expect(props.onFinish).toHaveBeenCalledTimes(1);
  });

  it("warms the movie up only in the last trailer's final seconds", () => {
    const { props, rerender } = renderPreroll();

    fake.currentTime = 110;
    rerender(<PrerollPlayer {...props} />);
    expect(props.onWarmup).not.toHaveBeenCalled();

    // The next trailer starts from zero.
    fake.currentTime = 0;
    fireEvent.click(screen.getByRole("button", { name: "Skip trailer (N)" }));
    fake.currentTime = 120 - PREROLL_MOVIE_WARMUP_SEC - 1;
    rerender(<PrerollPlayer {...props} />);
    expect(props.onWarmup).not.toHaveBeenCalled();

    fake.currentTime = 120 - PREROLL_MOVIE_WARMUP_SEC;
    rerender(<PrerollPlayer {...props} />);
    expect(props.onWarmup).toHaveBeenCalledTimes(1);

    fake.currentTime = 119;
    rerender(<PrerollPlayer {...props} />);
    expect(props.onWarmup).toHaveBeenCalledTimes(1);
  });

  it("holds the warm-up until the last trailer reports its duration", () => {
    const { props, rerender } = renderPreroll();
    fireEvent.click(screen.getByRole("button", { name: "Skip trailer (N)" }));

    // YouTube can report ready before the metadata, with a duration of 0;
    // that is not the trailer's final seconds.
    fake.duration = 0;
    fake.currentTime = 0;
    rerender(<PrerollPlayer {...props} />);
    expect(props.onWarmup).not.toHaveBeenCalled();

    fake.duration = 120;
    rerender(<PrerollPlayer {...props} />);
    expect(props.onWarmup).not.toHaveBeenCalled();

    fake.currentTime = 120 - PREROLL_MOVIE_WARMUP_SEC;
    rerender(<PrerollPlayer {...props} />);
    expect(props.onWarmup).toHaveBeenCalledTimes(1);
  });

  it("shows a loading state until the queue arrives and finishes on an empty one", () => {
    const { props, rerender } = renderPreroll({ trailers: undefined });

    expect(
      screen.getByText("Loading trailers…").closest('[role="status"]'),
    ).not.toBeNull();
    expect(props.onFinish).not.toHaveBeenCalled();

    rerender(<PrerollPlayer {...props} trailers={[]} />);
    expect(props.onFinish).toHaveBeenCalledTimes(1);
  });

  it("finishes at once when the queue request failed", () => {
    const { props } = renderPreroll({ trailers: undefined, loadFailed: true });
    expect(props.onFinish).toHaveBeenCalledTimes(1);
  });
});

// A cold /play load has no user activation, so the browser may refuse the
// autoplay; the hook then retries muted and the chrome offers Unmute.
describe("PrerollPlayer muted fallback", () => {
  it("runs the trailer muted when autoplay is blocked and offers Unmute", () => {
    fake.isMuted = true;
    renderPreroll();

    expect(fake.options?.muteOnAutoplayBlocked).toBe(true);
    expect(screen.getByText(/M to unmute the trailer/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Unmute trailer (M)" }));
    expect(fake.unmute).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("button", { name: "Skip trailer (N)" })).toHaveFocus();

    fireEvent.keyDown(document.body, { key: "m" });
    expect(fake.unmute).toHaveBeenCalledTimes(2);
  });

  it("has no Unmute while the trailer has sound", () => {
    renderPreroll();

    expect(
      screen.queryByRole("button", { name: /Unmute trailer/ }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(/M to unmute/)).not.toBeInTheDocument();
    fireEvent.keyDown(document.body, { key: "m" });
    expect(fake.unmute).not.toHaveBeenCalled();
  });
});

describe("PrerollPlayer media session", () => {
  const original = Object.getOwnPropertyDescriptor(navigator, "mediaSession");

  afterEach(() => {
    if (original) Object.defineProperty(navigator, "mediaSession", original);
    else Reflect.deleteProperty(navigator, "mediaSession");
  });

  it("takes the OS media controls for the trailer and gives them back", () => {
    const handlers = new Map<string, ((details: MediaSessionActionDetails) => void) | null>();
    Object.defineProperty(navigator, "mediaSession", {
      configurable: true,
      value: {
        metadata: null,
        playbackState: "none",
        setActionHandler: (
          action: string,
          handler: ((details: MediaSessionActionDetails) => void) | null,
        ) => handlers.set(action, handler),
        setPositionState: vi.fn(),
      },
    });
    fake.seekTo.mockClear();

    const { unmount } = renderPreroll();

    // A headset's Play must reach the trailer, not the paused music.
    expect(handlers.get("play")).toBeTypeOf("function");
    expect(handlers.get("pause")).toBeTypeOf("function");
    handlers.get("seekto")?.({ action: "seekto", seekTime: 42 });
    expect(fake.seekTo).toHaveBeenCalledWith(42);

    unmount();
    expect(handlers.get("play")).toBeNull();
  });
});
