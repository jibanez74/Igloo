import { createRef, useRef, useState, type ReactNode } from "react";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import AudioPlayer from "@/components/playback/AudioPlayer";
import {
  FOCUS_VISIBLE_RING_CLASS,
  MOTION_MEDIA_OVERLAY_ENTER_CLASS,
  MOTION_PLAYER_CHROME_BUTTON_CLASS,
  MOTION_PLAYER_CHROME_ENTER_CLASS,
} from "@/lib/constants";
import type { TrackType } from "@/types/music";
import { nullableInt64 } from "../helpers/fixtures";
import { renderWithQueryClient } from "../helpers/render";
import { stubMediaElement } from "../helpers/dom";

vi.mock("@/lib/api", async importOriginal => {
  const { LIKED_TRACK_IDS_URL, likedTrackIds, mockApiRequest } = await import("../helpers/api");
  return mockApiRequest(importOriginal, { [LIKED_TRACK_IDS_URL]: () => likedTrackIds() });
});

const prefersCoarse = vi.hoisted(() => ({ value: false }));
vi.mock("@/hooks/use-coarse-pointer", () => ({
  usePrefersCoarsePointer: () => prefersCoarse.value,
}));

const originalMediaMetadataDescriptor = Object.getOwnPropertyDescriptor(
  globalThis,
  "MediaMetadata",
);
const originalNavigatorMediaSessionDescriptor = Object.getOwnPropertyDescriptor(
  navigator,
  "mediaSession",
);
function track(overrides: Partial<TrackType> = {}): TrackType {
  return {
    id: 42,
    title: "Alabaster",
    codec: "flac",
    mime_type: "audio/flac",
    track_index: 1,
    duration: 180,
    disc: 1,
    channel_layout: "stereo",
    bit_rate: 900000,
    explicit: false,
    album_id: nullableInt64(7),
    musician_id: nullableInt64(8),
    ...overrides,
  };
}

const secondTrack = () => track({ id: 43, title: "Basalt" });

function setAudioNumber(
  audio: HTMLAudioElement,
  property: "currentTime" | "duration" | "playbackRate",
  value: number,
) {
  Object.defineProperty(audio, property, {
    configurable: true,
    value,
  });
}

// setAudioNumber defines a read-only value; the restart tests need to observe
// the `audio.currentTime = 0` assignment, so this installs a writable spy.
function observeAudioCurrentTime(audio: HTMLAudioElement, initial: number) {
  let currentValue = initial;
  const set = vi.fn((next: number) => {
    currentValue = next;
  });

  Object.defineProperty(audio, "currentTime", {
    configurable: true,
    get: () => currentValue,
    set,
  });

  return set;
}

const playMock = () => vi.mocked(HTMLMediaElement.prototype.play);

function renderAudioPlayer({
  isExpanded = false,
  onClose,
  currentTrack = track(),
  tracks = [currentTrack],
  onTrackChange = vi.fn(),
  siblings,
}: {
  isExpanded?: boolean;
  onClose?: () => void;
  currentTrack?: TrackType;
  tracks?: TrackType[];
  onTrackChange?: (nextTrack: TrackType) => void;
  siblings?: ReactNode;
} = {}) {
  const audioRef = createRef<HTMLAudioElement>();
  // Created once, so a rerender keeps the same callbacks.
  const onPlayStateChange = vi.fn();
  const onMinimize = vi.fn();
  const onExpand = vi.fn();
  // Stands in for the music queue: the player is told where it is in `tracks`.
  const element = (playing: TrackType | null) => {
    const index = tracks.findIndex(queued => queued.id === playing?.id);

    return (
      <>
        {siblings}
        <AudioPlayer
          track={playing}
          albumCover="/covers/7.jpg"
          albumTitle="Blue Record"
          musicianName="The Band"
          trackPosition={index + 1}
          trackTotal={tracks.length}
          hasPrevious={index > 0}
          hasNext={index !== -1 && index < tracks.length - 1}
          onPrevious={() => onTrackChange(tracks[index - 1])}
          onNext={() => onTrackChange(tracks[index + 1])}
          audioRef={audioRef}
          isPlaying={false}
          onPlayStateChange={onPlayStateChange}
          isExpanded={isExpanded}
          onMinimize={onMinimize}
          onExpand={onExpand}
          onClose={onClose}
        />
      </>
    );
  };
  const view = renderWithQueryClient(element(currentTrack));

  const audio = view.container.querySelector("audio");
  if (!audio) {
    throw new Error("Audio element was not rendered");
  }

  return {
    ...view,
    audio,
    // Re-renders the same player with another track, or none.
    playTrack: (next: TrackType | null) => view.rerender(element(next)),
  };
}

function AudioPlayerFocusHarness() {
  const [isExpanded, setIsExpanded] = useState(true);
  const audioRef = useRef<HTMLAudioElement | null>(null);
  const currentTrack = track();

  return (
    <>
      <button type="button">Outside player</button>
      <AudioPlayer
        track={currentTrack}
        albumCover="/covers/7.jpg"
        albumTitle="Blue Record"
        musicianName="The Band"
        trackPosition={1}
        trackTotal={1}
        hasPrevious={false}
        hasNext={false}
        onPrevious={vi.fn()}
        onNext={vi.fn()}
        audioRef={audioRef}
        isPlaying={false}
        onPlayStateChange={vi.fn()}
        isExpanded={isExpanded}
        onMinimize={() => setIsExpanded(false)}
        onExpand={() => setIsExpanded(true)}
        onClose={vi.fn()}
      />
    </>
  );
}

function mockMediaSession() {
  const mediaSession = {
    metadata: null,
    playbackState: "none",
    setActionHandler: vi.fn(),
    setPositionState: vi.fn(),
  };

  Object.defineProperty(navigator, "mediaSession", {
    configurable: true,
    value: mediaSession,
  });

  return mediaSession;
}

// The position reports, without the argument-less calls that clear the
// timeline when a player takes the session over.
function positionReports(mediaSession: { setPositionState: { mock: { calls: unknown[][] } } }) {
  return mediaSession.setPositionState.mock.calls.filter((call) => call.length > 0);
}

function restoreProperty(
  object: object,
  property: string,
  descriptor: PropertyDescriptor | undefined,
) {
  if (descriptor) {
    Object.defineProperty(object, property, descriptor);
    return;
  }

  Reflect.deleteProperty(object, property);
}

function expectChromeButtons(names: string[]) {
  for (const name of names) {
    expect(screen.getByRole("button", { name })).toHaveClass(
      ...MOTION_PLAYER_CHROME_BUTTON_CLASS.split(" "),
    );
  }
}

describe("AudioPlayer Media Session", () => {
  beforeEach(() => {
    stubMediaElement();

    Object.defineProperty(globalThis, "MediaMetadata", {
      configurable: true,
      value: vi.fn(function MediaMetadata(metadata) {
        return metadata;
      }),
    });
  });

  afterEach(() => {
    // Unmount before the media session goes, so the player's cleanup still
    // finds it.
    cleanup();
    prefersCoarse.value = false;

    restoreProperty(
      navigator,
      "mediaSession",
      originalNavigatorMediaSessionDescriptor,
    );
    restoreProperty(
      globalThis,
      "MediaMetadata",
      originalMediaMetadataDescriptor,
    );
  });

  it("does not sync position when audio duration is NaN", async () => {
    const mediaSession = mockMediaSession();
    const { audio } = renderAudioPlayer();

    await waitFor(() => {
      expect(HTMLMediaElement.prototype.load).toHaveBeenCalled();
    });

    setAudioNumber(audio, "duration", Number.NaN);
    setAudioNumber(audio, "currentTime", 12);

    expect(() => {
      act(() => {
        audio.dispatchEvent(new Event("durationchange"));
        audio.dispatchEvent(new Event("timeupdate"));
      });
    }).not.toThrow();

    expect(positionReports(mediaSession)).toHaveLength(0);
  });

  it("sends finite, clamped position state values", async () => {
    const mediaSession = mockMediaSession();
    const { audio } = renderAudioPlayer();

    await waitFor(() => {
      expect(HTMLMediaElement.prototype.load).toHaveBeenCalled();
    });

    setAudioNumber(audio, "duration", 120);
    for (const [currentTime, playbackRate, expected] of [
      [Number.NaN, Number.NaN, { duration: 120, playbackRate: 1, position: 0 }],
      [999, 1.25, { duration: 120, playbackRate: 1.25, position: 120 }],
    ] as const) {
      setAudioNumber(audio, "currentTime", currentTime);
      setAudioNumber(audio, "playbackRate", playbackRate);
      act(() => {
        audio.dispatchEvent(new Event("timeupdate"));
      });
      expect(mediaSession.setPositionState).toHaveBeenLastCalledWith(expected);
    }
  });

  it("does not throw when MediaMetadata is unavailable", () => {
    mockMediaSession();
    Object.defineProperty(globalThis, "MediaMetadata", {
      configurable: true,
      value: undefined,
    });

    expect(() => renderAudioPlayer()).not.toThrow();
  });

  it("clears media session metadata when playback stops", () => {
    const mediaSession = mockMediaSession();
    const { playTrack } = renderAudioPlayer({ tracks: [track()] });
    expect(mediaSession.metadata).not.toBeNull();

    playTrack(null);
    expect(mediaSession.metadata).toBeNull();
  });

  // A rejected <source> leaves `paused` false and NETWORK_NO_SOURCE; the OS
  // play key must load it again, not play() a dead element.
  it("loads a rejected source again before the media key plays it", () => {
    const mediaSession = mockMediaSession();
    const { audio } = renderAudioPlayer();
    Object.defineProperty(audio, "networkState", {
      configurable: true,
      value: HTMLMediaElement.NETWORK_NO_SOURCE,
    });
    const load = vi.mocked(HTMLMediaElement.prototype.load);
    load.mockClear();
    playMock().mockClear();

    const playHandler = mediaSession.setActionHandler.mock.calls
      .filter(([action, handler]) => action === "play" && handler)
      .at(-1)?.[1] as () => void;
    act(() => {
      playHandler();
    });

    expect(load).toHaveBeenCalledOnce();
    expect(playMock()).toHaveBeenCalledOnce();
    expect(load.mock.invocationCallOrder[0]).toBeLessThan(
      playMock().mock.invocationCallOrder[0],
    );
  });

  it("resets the displayed position when the track changes", () => {
    mockMediaSession();
    const first = track();
    const second = secondTrack();
    const { audio, playTrack } = renderAudioPlayer({
      currentTrack: first,
      tracks: [first, second],
    });
    const seekValues = () =>
      screen
        .getAllByRole("slider", { name: "Seek through track" })
        .map((slider) => (slider as HTMLInputElement).value);

    setAudioNumber(audio, "duration", 120);
    setAudioNumber(audio, "currentTime", 60);
    act(() => {
      audio.dispatchEvent(new Event("durationchange"));
      audio.dispatchEvent(new Event("timeupdate"));
    });
    expect(new Set(seekValues())).toEqual(new Set(["60"]));

    // The new track's media events have not fired yet; the old position and
    // duration must not linger on the progress bar.
    playTrack(second);

    expect(new Set(seekValues())).toEqual(new Set(["0"]));
  });

  it("keeps minimized audio chrome labelled and reduced-motion safe", () => {
    renderAudioPlayer({ onClose: vi.fn() });

    expect(screen.getByRole("region", { name: "Audio player" })).toHaveClass(
      ...MOTION_PLAYER_CHROME_ENTER_CLASS.split(" "),
    );
    expect(
      screen.getByRole("button", {
        name: /expand player\. now playing: alabaster by the band/i,
      }),
    ).toHaveClass(...MOTION_PLAYER_CHROME_BUTTON_CLASS.split(" "));
    // A single-track queue has no previous track, so the button restarts.
    expectChromeButtons([
      "Restart track",
      "Play",
      "No next track",
      "Stop playback and close player",
    ]);
    expect(screen.getByRole("button", { name: "Restart track" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "No next track" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });

  it("keeps expanded audio chrome labelled and reduced-motion safe", () => {
    renderAudioPlayer({ isExpanded: true, onClose: vi.fn() });

    expect(
      screen.getByRole("dialog", {
        name: "Now playing: Alabaster by The Band",
      }),
    ).toHaveClass(...MOTION_MEDIA_OVERLAY_ENTER_CLASS.split(" "));
    expectChromeButtons([
      "Minimize player (Escape)",
      "Stop playback and close player",
      "Restart track",
      "Play",
      "No next track",
      "Mute (M)",
    ]);
    expect(screen.getByRole("dialog")).toHaveAccessibleDescription(
      "Press Escape to minimize.",
    );
  });

  // A touch-first device has no keyboard to press them on (design-system §1.7).
  it("drops keyboard hints from the expanded player on a touch-first device", () => {
    prefersCoarse.value = true;
    renderAudioPlayer({ isExpanded: true, onClose: vi.fn() });

    expect(screen.getByRole("dialog")).not.toHaveAttribute("aria-describedby");
    expect(
      screen.getByRole("button", { name: "Minimize player" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Mute" })).toBeInTheDocument();
  });

  it("keeps transport controls on the single focus-visible ring recipe (design-system §1.7)", () => {
    renderAudioPlayer({ onClose: vi.fn() });

    for (const name of [
      "Restart track",
      "Play",
      "No next track",
      "Stop playback and close player",
    ]) {
      expect(screen.getByRole("button", { name })).toHaveClass(
        ...FOCUS_VISIBLE_RING_CLASS.split(" "),
      );
    }
  });

  it("keeps play/pause focusable while loading via aria-disabled, and ignores clicks", () => {
    const { audio } = renderAudioPlayer({ onClose: vi.fn() });

    const playButton = screen.getByRole("button", { name: "Play" });
    expect(playButton).not.toHaveAttribute("disabled");
    expect(playButton).not.toHaveAttribute("aria-disabled");

    fireEvent(audio, new Event("loadstart"));

    const loadingButton = screen.getByRole("button", { name: "Loading" });
    expect(loadingButton).not.toHaveAttribute("disabled");
    expect(loadingButton).toHaveAttribute("aria-disabled", "true");
    expect(loadingButton).toHaveAttribute("aria-busy", "true");

    // The click guard replaces `disabled`: no play/pause while loading.
    playMock().mockClear();
    fireEvent.click(loadingButton);
    expect(HTMLMediaElement.prototype.play).not.toHaveBeenCalled();
    expect(HTMLMediaElement.prototype.pause).not.toHaveBeenCalled();

    fireEvent(audio, new Event("canplay"));
    expect(
      screen.getByRole("button", { name: "Play" }),
    ).not.toHaveAttribute("aria-disabled");
  });

  it("focuses playback controls when the expanded player opens", async () => {
    renderAudioPlayer({ isExpanded: true, onClose: vi.fn() });

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Play" })).toHaveFocus();
    });
  });

  it("keeps tab focus inside the expanded player", async () => {
    const user = userEvent.setup();
    renderAudioPlayer({
      isExpanded: true,
      onClose: vi.fn(),
      tracks: [track()],
      siblings: <button type="button">Outside player</button>,
    });

    const dialog = screen.getByRole("dialog", {
      name: "Now playing: Alabaster by The Band",
    });
    const focusableElements = dialog.querySelectorAll<HTMLElement>(
      'button:not([disabled]), input:not([disabled])',
    );
    focusableElements[focusableElements.length - 1].focus();

    await user.tab();

    expect(dialog).toContainElement(document.activeElement as HTMLElement);
  });

  it("restores focus to the minimized expand control after Escape", async () => {
    const user = userEvent.setup();
    renderWithQueryClient(<AudioPlayerFocusHarness />);

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "Play" })).toHaveFocus();
    });

    await user.keyboard("{Escape}");

    const expandButton = await screen.findByRole("button", {
      name: /expand player\. now playing: alabaster by the band/i,
    });
    await waitFor(() => {
      expect(expandButton).toHaveFocus();
    });
  });

  describe("previous and next controls", () => {
    // Plays the second of two tracks, `timeSec` in.
    function renderSecondTrack(timeSec: number) {
      const first = track();
      const current = secondTrack();
      const onTrackChange = vi.fn();
      const { audio } = renderAudioPlayer({
        currentTrack: current,
        tracks: [first, current],
        onTrackChange,
      });
      const setCurrentTime = observeAudioCurrentTime(audio, timeSec);
      return { audio, first, onTrackChange, setCurrentTime };
    }

    it("restarts the only track when previous is pressed", () => {
      const onTrackChange = vi.fn();
      const { audio } = renderAudioPlayer({ onTrackChange });
      const setCurrentTime = observeAudioCurrentTime(audio, 42);

      fireEvent.click(screen.getByRole("button", { name: "Restart track" }));

      expect(onTrackChange).not.toHaveBeenCalled();
      expect(setCurrentTime).toHaveBeenCalledWith(0);
    });

    it("restarts the current track when previous is pressed past the threshold", () => {
      const { audio, onTrackChange, setCurrentTime } = renderSecondTrack(10);

      // Sync the rendered time so the label reflects the restart behavior.
      act(() => {
        audio.dispatchEvent(new Event("timeupdate"));
      });

      fireEvent.click(screen.getByRole("button", { name: "Restart track" }));

      expect(onTrackChange).not.toHaveBeenCalled();
      expect(setCurrentTime).toHaveBeenCalledWith(0);
    });

    it("navigates to the previous track near the start of playback", () => {
      const { first, onTrackChange, setCurrentTime } = renderSecondTrack(1);

      fireEvent.click(screen.getByRole("button", { name: "Previous track" }));

      expect(onTrackChange).toHaveBeenCalledWith(first);
      expect(setCurrentTime).not.toHaveBeenCalled();
    });

    it("applies the same previous behavior to the media session handler", () => {
      const mediaSession = mockMediaSession();
      const { first, onTrackChange } = renderSecondTrack(1);

      const previousHandler = mediaSession.setActionHandler.mock.calls
        .filter(([action, handler]) => action === "previoustrack" && handler)
        .at(-1)?.[1] as () => void;

      act(() => {
        previousHandler();
      });

      expect(onTrackChange).toHaveBeenCalledWith(first);
    });

    it("applies the same previous behavior to the keyboard shortcut", () => {
      const onTrackChange = vi.fn();
      const { audio } = renderAudioPlayer({ onTrackChange });
      const setCurrentTime = observeAudioCurrentTime(audio, 42);

      fireEvent.keyDown(window, { key: "p" });

      expect(onTrackChange).not.toHaveBeenCalled();
      expect(setCurrentTime).toHaveBeenCalledWith(0);
    });

    it("keeps the next button focusable but inert on the last track", () => {
      const onTrackChange = vi.fn();
      renderAudioPlayer({ onTrackChange });

      const nextButton = screen.getByRole("button", { name: "No next track" });
      nextButton.focus();

      fireEvent.click(nextButton);

      expect(onTrackChange).not.toHaveBeenCalled();
      expect(nextButton).toHaveAttribute("aria-disabled", "true");
      expect(nextButton).toHaveFocus();
    });
  });

  describe("global keyboard shortcut guards", () => {
    const outsideButton = <button type="button">Outside button</button>;

    // Focuses the element and presses `key` on it; true when the shortcut
    // layer left the event unprevented.
    function pressOn(element: HTMLElement, key: string) {
      element.focus();
      return fireEvent.keyDown(element, { key });
    }

    it("toggles playback with Space on controls inside the player chrome", () => {
      const { audio } = renderAudioPlayer();
      observeAudioCurrentTime(audio, 42);
      const prevButton = screen.getByRole("button", { name: "Restart track" });
      prevButton.focus();
      const playCallsBefore = playMock().mock.calls.length;

      // Video-player parity: Space controls playback anywhere inside the
      // player's own chrome (jsdom audio reports paused, so toggle plays).
      expect(fireEvent.keyDown(prevButton, { key: " " })).toBe(false);
      expect(playMock().mock.calls.length).toBe(playCallsBefore + 1);
    });

    it.each([
      [
        "leaves Space to activate focused controls outside the player",
        { siblings: outsideButton },
        "Outside button",
        " ",
        true,
      ],
      // Space is claimed by playback inside the chrome, so Enter must still
      // activate the focused control (design-system §3.5).
      [
        "leaves Enter to activate controls inside the player chrome",
        { onClose: vi.fn() },
        "Stop playback and close player",
        "Enter",
        false,
      ],
    ])("%s", (_name, options, buttonName, key, stubTime) => {
      const { audio } = renderAudioPlayer(options);
      if (stubTime) {
        observeAudioCurrentTime(audio, 42);
      }
      const button = screen.getByRole("button", { name: buttonName });
      button.focus();
      const playCallsBefore = playMock().mock.calls.length;

      expect(fireEvent.keyDown(button, { key })).toBe(true);
      expect(playMock().mock.calls.length).toBe(playCallsBefore);
      expect(HTMLMediaElement.prototype.pause).not.toHaveBeenCalled();
    });

    it("unmutes when the volume keys are used", () => {
      const { audio } = renderAudioPlayer();
      audio.muted = true;
      audio.volume = 0.5;

      fireEvent.keyDown(document.body, { key: "ArrowUp" });

      expect(audio.muted).toBe(false);
      expect(audio.volume).toBeGreaterThan(0.5);
    });

    it("mirrors the video player's k/j/l/0 aliases", () => {
      const { audio } = renderAudioPlayer();
      setAudioNumber(audio, "duration", 120);
      const setCurrentTime = observeAudioCurrentTime(audio, 30);

      // The observed currentTime tracks each write: 30 → 40 → 30 → 0.
      for (const [key, time] of [["l", 40], ["j", 30], ["0", 0]] as const) {
        fireEvent.keyDown(document.body, { key });
        expect(setCurrentTime).toHaveBeenLastCalledWith(time);
      }
      expect(setCurrentTime).toHaveBeenCalledTimes(3);

      const playCallsBefore = playMock().mock.calls.length;
      fireEvent.keyDown(document.body, { key: "k" });
      expect(playMock().mock.calls.length).toBe(playCallsBefore + 1);
    });

    it("ignores shortcuts fired from inside a foreign dialog", () => {
      const onTrackChange = vi.fn();
      const { audio } = renderAudioPlayer({
        onTrackChange,
        siblings: (
          <div role="dialog" aria-label="Stub dialog">
            <button type="button">Dialog button</button>
          </div>
        ),
      });
      const setCurrentTime = observeAudioCurrentTime(audio, 42);
      const dialogButton = screen.getByRole("button", { name: "Dialog button" });

      pressOn(dialogButton, "p");
      pressOn(dialogButton, "ArrowRight");

      expect(onTrackChange).not.toHaveBeenCalled();
      expect(setCurrentTime).not.toHaveBeenCalled();
    });

    it("keeps arrow seeking off buttons outside the player but on inside it", () => {
      const { audio } = renderAudioPlayer({ siblings: outsideButton });
      setAudioNumber(audio, "duration", 120);
      const setCurrentTime = observeAudioCurrentTime(audio, 30);

      pressOn(screen.getByRole("button", { name: "Outside button" }), "ArrowRight");
      expect(setCurrentTime).not.toHaveBeenCalled();

      pressOn(screen.getByRole("button", { name: "Restart track" }), "ArrowRight");
      expect(setCurrentTime).toHaveBeenCalledWith(40);
    });

    it("still seeks with arrows from non-interactive targets", () => {
      const { audio } = renderAudioPlayer();
      setAudioNumber(audio, "duration", 120);
      const setCurrentTime = observeAudioCurrentTime(audio, 30);

      fireEvent.keyDown(document.body, { key: "ArrowRight" });

      expect(setCurrentTime).toHaveBeenCalledWith(40);
    });

    it("restarts the track with Home from a non-range target", () => {
      const { audio } = renderAudioPlayer();
      const setCurrentTime = observeAudioCurrentTime(audio, 30);

      expect(fireEvent.keyDown(document.body, { key: "Home" })).toBe(false);
      expect(setCurrentTime).toHaveBeenCalledWith(0);
    });

    // jsdom does not perform a range input's native Home action, so the
    // guard must leave the event unprevented for a browser to do it.
    it.each([
      [
        "leaves Home on an external tab control unhandled",
        { siblings: <button role="tab" type="button">Outside tab</button> },
        () => screen.getByRole("tab", { name: "Outside tab" }),
      ],
      [
        "leaves Home on the expanded volume slider to the native control",
        { isExpanded: true },
        () => screen.getByRole("slider", { name: "Volume" }),
      ],
    ])("%s", (_name, options, target) => {
      const { audio } = renderAudioPlayer(options);
      const setCurrentTime = observeAudioCurrentTime(audio, 30);

      expect(pressOn(target(), "Home")).toBe(true);
      expect(setCurrentTime).not.toHaveBeenCalled();
    });

    it("prevents Space without toggling playback while audio is loading", () => {
      const { audio } = renderAudioPlayer();

      fireEvent(audio, new Event("loadstart"));
      playMock().mockClear();

      expect(fireEvent.keyDown(document.body, { key: " " })).toBe(false);
      expect(playMock()).not.toHaveBeenCalled();
      expect(HTMLMediaElement.prototype.pause).not.toHaveBeenCalled();
    });

    it("keeps letter shortcuts working from the player's own sliders, leaving arrows to the slider", () => {
      const { audio } = renderAudioPlayer();
      setAudioNumber(audio, "duration", 120);
      const setCurrentTime = observeAudioCurrentTime(audio, 30);
      // Sync the component's displayed position/duration with the element.
      fireEvent(audio, new Event("durationchange"));
      fireEvent(audio, new Event("timeupdate"));

      // The mini bar renders the md+ inline bar and the strip under the row; either works.
      const [seekSlider] = screen.getAllByRole("slider", {
        name: "Seek through track",
      });

      // m must reach the global shortcut even with the slider focused…
      pressOn(seekSlider, "m");
      expect(audio.muted).toBe(true);

      // …while the global arrow handler stays out of the slider's way
      // (the slider's own handler seeks ±5; the global one would add ±10).
      fireEvent.keyDown(seekSlider, { key: "ArrowRight" });
      expect(setCurrentTime).toHaveBeenCalledExactlyOnceWith(35);
    });

    it("suppresses shortcuts from text inputs", () => {
      const { audio } = renderAudioPlayer({
        siblings: <input type="text" aria-label="Search stub" />,
      });
      setAudioNumber(audio, "duration", 120);

      pressOn(screen.getByRole("textbox", { name: "Search stub" }), "m");

      expect(audio.muted).toBe(false);
    });
  });

  describe("live region announcements", () => {
    it("announces track changes while minimized", () => {
      const first = track();
      const second = secondTrack();
      const { container, playTrack } = renderAudioPlayer({
        currentTrack: first,
        tracks: [first, second],
      });

      playTrack(second);

      const liveRegion = container.querySelector('[aria-live="polite"]');
      expect(liveRegion).not.toBeNull();
      expect(liveRegion).toHaveTextContent("Now playing: Basalt by The Band");
    });
  });
});
