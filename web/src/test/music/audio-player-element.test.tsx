import { createRef, useState } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AudioPlayer from "@/components/playback/AudioPlayer";
import type { TrackType } from "@/types/music";
import { nullableInt64 } from "../helpers/fixtures";
import { renderWithQueryClient } from "../helpers/render";
import { nextAnimationFrame, stubMediaElement } from "../helpers/dom";

vi.mock("@/lib/api", async importOriginal => {
  const { LIKED_TRACK_IDS_URL, likedTrackIds, mockApiRequest } = await import("../helpers/api");
  return mockApiRequest(importOriginal, { [LIKED_TRACK_IDS_URL]: () => likedTrackIds() });
});

const track: TrackType = {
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
};

type Options = {
  hasNext?: boolean;
  hasPrevious?: boolean;
  isExpanded?: boolean;
  isKeyboardSuspended?: boolean;
};

// The provider's side of the player: it owns the play state and the
// expanded flag and passes them back down.
function renderPlayer({
  hasNext = false,
  hasPrevious = false,
  isExpanded = false,
  isKeyboardSuspended = false,
}: Options = {}) {
  const audioRef = createRef<HTMLAudioElement>();
  const callbacks = {
    onNext: vi.fn(),
    onPrevious: vi.fn(),
    onPlayStateChange: vi.fn(),
  };

  function Harness() {
    const [isPlaying, setIsPlaying] = useState(false);
    const [expanded, setExpanded] = useState(isExpanded);
    return (
      <AudioPlayer
        audioRef={audioRef}
        track={track}
        albumCover={null}
        albumTitle="Blue Record"
        musicianName="The Band"
        trackPosition={1}
        trackTotal={2}
        hasPrevious={hasPrevious}
        hasNext={hasNext}
        onNext={callbacks.onNext}
        onPrevious={callbacks.onPrevious}
        isPlaying={isPlaying}
        isExpanded={expanded}
        isKeyboardSuspended={isKeyboardSuspended}
        onPlayStateChange={next => {
          callbacks.onPlayStateChange(next);
          setIsPlaying(next);
        }}
        onMinimize={() => setExpanded(false)}
        onExpand={() => setExpanded(true)}
        onClose={vi.fn()}
      />
    );
  }

  const view = renderWithQueryClient(<Harness />);
  const audio = view.container.querySelector("audio");
  if (!audio) throw new Error("Audio element was not rendered");
  return { ...view, audio, ...callbacks };
}

function setPosition(audio: HTMLAudioElement, seconds: number) {
  audio.currentTime = seconds;
  fireEvent.timeUpdate(audio);
}

beforeEach(() => {
  stubMediaElement();
});

describe("AudioPlayer element events", () => {
  it("reports the element starting and pausing as the play state", () => {
    const { audio, onPlayStateChange } = renderPlayer();

    fireEvent.play(audio);
    expect(onPlayStateChange).toHaveBeenLastCalledWith(true);
    fireEvent.pause(audio);
    expect(onPlayStateChange).toHaveBeenLastCalledWith(false);
  });

  it("moves to the next track when one ends", () => {
    const { audio, onNext, onPlayStateChange } = renderPlayer({ hasNext: true });

    fireEvent.play(audio);
    fireEvent.ended(audio);

    expect(onNext).toHaveBeenCalledOnce();
    expect(onPlayStateChange).not.toHaveBeenCalledWith(false);
  });

  it("stops at the start of the last track once it ends", () => {
    const { audio, onNext, onPlayStateChange } = renderPlayer();

    Object.defineProperty(audio, "duration", { configurable: true, value: 180 });
    fireEvent.durationChange(audio);
    fireEvent.play(audio);
    setPosition(audio, 120);
    expect(screen.getAllByText("2:00").length).toBeGreaterThan(0);
    expect(screen.queryByText("0:00")).not.toBeInTheDocument();
    fireEvent.ended(audio);

    expect(onNext).not.toHaveBeenCalled();
    expect(onPlayStateChange).toHaveBeenLastCalledWith(false);
    expect(screen.queryByText("2:00")).not.toBeInTheDocument();
    expect(screen.getAllByText("0:00").length).toBeGreaterThan(0);
  });
});

describe("AudioPlayer source and keys", () => {
  it("offers the stream with the track's MIME type", () => {
    const { audio } = renderPlayer();

    expect(audio.querySelector("source")).toHaveAttribute("type", "audio/flac");
  });

  it("answers K while the keyboard is its own, and not while it is suspended", async () => {
    const user = userEvent.setup();
    const play = vi.mocked(HTMLMediaElement.prototype.play);
    // A new track starts itself on mount; only the key press counts here.
    const { unmount } = renderPlayer();
    play.mockClear();
    await user.keyboard("k");
    expect(play).toHaveBeenCalledOnce();
    unmount();

    renderPlayer({ isKeyboardSuspended: true });
    play.mockClear();
    await user.keyboard("k");
    expect(play).not.toHaveBeenCalled();
  });
});

describe("AudioPlayer while a track loads", () => {
  // jsdom's element neither plays nor pauses, so these keep its state.
  function renderLoading(isExpanded: boolean) {
    const view = renderPlayer({ isExpanded });
    const { audio } = view;
    let paused = false;
    Object.defineProperty(audio, "paused", { configurable: true, get: () => paused });
    vi.mocked(HTMLMediaElement.prototype.play).mockImplementation(async () => {
      paused = false;
      fireEvent.play(audio);
    });
    vi.mocked(HTMLMediaElement.prototype.pause).mockImplementation(() => {
      paused = true;
      fireEvent.pause(audio);
    });
    fireEvent.play(audio);
    fireEvent(audio, new Event("loadstart"));
    return audio;
  }

  const playPause = (name: "Play" | "Pause") => screen.getByRole("button", { name });

  it.each([
    ["button", "mini bar", false],
    ["button", "full player", true],
    ["Space", "mini bar", false],
    ["Space", "full player", true],
  ] as const)("pauses it and plays it again with %s in the %s", async (control, _view, isExpanded) => {
    const user = userEvent.setup();
    const audio = renderLoading(isExpanded);
    const press = (name: "Play" | "Pause") =>
      control === "Space" ? user.keyboard(" ") : user.click(playPause(name));
    expect(playPause("Pause")).toHaveAttribute("aria-busy", "true");
    expect(playPause("Pause")).not.toHaveAttribute("aria-disabled");

    await press("Pause");
    expect(audio.paused).toBe(true);
    // Paused, it waits for the listener and not for the server.
    expect(playPause("Play")).not.toHaveAttribute("aria-busy");

    await press("Play");
    expect(audio.paused).toBe(false);
    expect(playPause("Pause")).toHaveAttribute("aria-busy", "true");

    fireEvent(audio, new Event("canplay"));
    expect(playPause("Pause")).not.toHaveAttribute("aria-busy");
  });
});

describe("AudioPlayer Previous", () => {
  it("goes back a track within the first 3 seconds, the 3rd included", async () => {
    const user = userEvent.setup();
    const { audio, onPrevious } = renderPlayer({ hasPrevious: true });

    setPosition(audio, 3);
    await user.click(screen.getByRole("button", { name: /^Previous track/ }));

    expect(onPrevious).toHaveBeenCalledOnce();
  });

  it("restarts the track past the first 3 seconds", async () => {
    const user = userEvent.setup();
    const { audio, onPrevious } = renderPlayer({ hasPrevious: true });

    setPosition(audio, 3.5);
    await user.click(screen.getByRole("button", { name: /^Restart track/ }));

    expect(onPrevious).not.toHaveBeenCalled();
    expect(audio.currentTime).toBe(0);
  });
});

describe("AudioPlayer minimize", () => {
  it("hands focus back to Expand once the full player closes", async () => {
    const user = userEvent.setup();
    renderPlayer({ isExpanded: true });

    await user.click(screen.getByRole("button", { name: /^Minimize player/ }));
    await nextAnimationFrame();

    await waitFor(() =>
      expect(screen.getByRole("button", { name: /^Expand player\./ })).toHaveFocus(),
    );
  });

  it("leaves focus alone when the player was never minimized from the full view", async () => {
    renderPlayer();

    const play = screen.getByRole("button", { name: /^Play/ });
    act(() => play.focus());
    await nextAnimationFrame();

    expect(play).toHaveFocus();
  });
});
