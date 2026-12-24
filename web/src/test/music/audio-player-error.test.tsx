import { createRef, useState } from "react";
import { act, fireEvent, isInaccessible, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AudioPlayer from "@/components/playback/AudioPlayer";
import { PLAYBACK_BLOCKED_MESSAGE, PLAYBACK_FAILED_MESSAGE } from "@/lib/constants";
import type { TrackType } from "@/types/music";
import { nullableInt64 } from "../helpers/fixtures";
import { renderWithQueryClient } from "../helpers/render";
import { stubMediaElement } from "../helpers/dom";

vi.mock("@/lib/api", async importOriginal => {
  const { LIKED_TRACK_IDS_URL, likedTrackIds, mockApiRequest } = await import("../helpers/api");
  return mockApiRequest(importOriginal, { [LIKED_TRACK_IDS_URL]: () => likedTrackIds() });
});

const FORMAT_MESSAGE = "OGG audio isn't supported in this browser.";

function track(overrides: Partial<TrackType> = {}): TrackType {
  return {
    id: 42,
    title: "Alabaster",
    codec: "vorbis",
    mime_type: "audio/ogg",
    track_index: 1,
    duration: 180,
    disc: 1,
    channel_layout: "stereo",
    bit_rate: 1411000,
    explicit: false,
    album_id: nullableInt64(7),
    musician_id: nullableInt64(8),
    ...overrides,
  };
}

const secondTrack = track({ id: 43, title: "Basalt", mime_type: "audio/flac" });

// Each test says which types the browser can play.
function canPlay(answer: (type: string) => CanPlayTypeResult) {
  vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockImplementation(answer);
}

type HarnessProps = {
  playing: TrackType;
  startPlaying: boolean;
  isExpanded: boolean;
  audioRef: React.RefObject<HTMLAudioElement | null>;
  onNext: () => void;
  onPlayStateChange: (playing: boolean) => void;
};

// Feeds the play state back, as the player's provider does.
function Harness({ playing, startPlaying, onPlayStateChange, ...props }: HarnessProps) {
  const [isPlaying, setIsPlaying] = useState(startPlaying);
  return (
    <AudioPlayer
      {...props}
      track={playing}
      albumCover={null}
      albumTitle="Blue Record"
      musicianName="The Band"
      trackPosition={1}
      trackTotal={2}
      hasPrevious={false}
      hasNext
      onPrevious={vi.fn()}
      isPlaying={isPlaying}
      onPlayStateChange={next => {
        onPlayStateChange(next);
        setIsPlaying(next);
      }}
      onMinimize={vi.fn()}
      onExpand={vi.fn()}
      onClose={vi.fn()}
    />
  );
}

function renderPlayer({ isExpanded = false, startPlaying = false } = {}) {
  const props = {
    startPlaying,
    isExpanded,
    audioRef: createRef<HTMLAudioElement>(),
    onNext: vi.fn(),
    onPlayStateChange: vi.fn(),
  };
  const view = renderWithQueryClient(<Harness {...props} playing={track()} />);
  const audio = view.container.querySelector("audio");
  if (!audio) throw new Error("Audio element was not rendered");
  const source = () => {
    const element = audio.querySelector("source");
    if (!element) throw new Error("Source element was not rendered");
    return element;
  };

  return {
    ...view,
    audio,
    source,
    onPlayStateChange: props.onPlayStateChange,
    onNext: props.onNext,
    // What Chromium leaves behind: no `error`, NETWORK_NO_SOURCE, and
    // `paused` still false after play().
    rejectSource: () => {
      Object.defineProperty(audio, "networkState", {
        configurable: true,
        value: HTMLMediaElement.NETWORK_NO_SOURCE,
      });
      Object.defineProperty(audio, "paused", { configurable: true, value: false });
      fireEvent.error(source());
    },
    playTrack: (next: TrackType) => view.rerender(<Harness {...props} playing={next} />),
  };
}

const miniBar = () => screen.getByRole("region", { name: "Audio player" });
const liveRegion = () => {
  const region = document.querySelector('[aria-live="polite"][aria-atomic="true"]');
  if (!region) throw new Error("Live region was not rendered");
  return region;
};

describe("AudioPlayer playback failures", () => {
  beforeEach(() => {
    stubMediaElement();
  });

  it("names the format a rejected source cannot play, and stops loading", () => {
    canPlay(type => (type === "audio/ogg" ? "" : "maybe"));
    const { audio, rejectSource, onPlayStateChange } = renderPlayer();

    fireEvent.play(audio);
    fireEvent(audio, new Event("loadstart"));
    expect(within(miniBar()).getByRole("button", { name: "Pause" })).toHaveAttribute(
      "aria-busy",
      "true",
    );

    rejectSource();

    expect(within(miniBar()).getByText(FORMAT_MESSAGE)).toBeInTheDocument();
    expect(within(miniBar()).queryByText("The Band")).not.toBeInTheDocument();
    expect(
      within(miniBar()).getByRole("button", {
        name: `Expand player. Can't play Alabaster. ${FORMAT_MESSAGE}`,
      }),
    ).toBeInTheDocument();
    expect(within(miniBar()).getByRole("button", { name: "Play" })).not.toHaveAttribute(
      "aria-busy",
    );
    expect(liveRegion()).toHaveTextContent(`Can't play Alabaster. ${FORMAT_MESSAGE}`);
    expect(onPlayStateChange).toHaveBeenLastCalledWith(false);
  });

  it("keeps the failure announced when playback stops, not 'Paused'", () => {
    canPlay(() => "");
    const { rejectSource, onPlayStateChange } = renderPlayer({ startPlaying: true });

    rejectSource();

    expect(onPlayStateChange).toHaveBeenLastCalledWith(false);
    expect(liveRegion()).toHaveTextContent(`Can't play Alabaster. ${FORMAT_MESSAGE}`);
  });

  // The modal's hideOthers leaves aria-live regions exposed, so the player's
  // own region speaks and the dialog line is not a second alert.
  it("shows the failure in the expanded player once, beside the artist", () => {
    canPlay(() => "");
    const { rejectSource } = renderPlayer({ isExpanded: true });

    rejectSource();

    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByText(FORMAT_MESSAGE)).toBeInTheDocument();
    expect(within(dialog).getByText("The Band")).toBeInTheDocument();
    expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();
    expect(liveRegion()).toHaveTextContent(`Can't play Alabaster. ${FORMAT_MESSAGE}`);
    expect(isInaccessible(liveRegion())).toBe(false);
  });

  it("uses the generic message when the browser can play the type", () => {
    canPlay(() => "maybe");
    const { audio } = renderPlayer();

    fireEvent.error(audio);

    expect(within(miniBar()).getByText(PLAYBACK_FAILED_MESSAGE)).toBeInTheDocument();
  });

  it("does not blame AIFF when its WAV form fails", () => {
    canPlay(type => (type === "audio/aiff" ? "" : "maybe"));
    const { source, playTrack, rejectSource } = renderPlayer();
    playTrack(track({ mime_type: "audio/aiff" }));
    expect(source().src).toMatch(/\/stream\?format=wav$/);

    rejectSource();

    expect(within(miniBar()).getByText(PLAYBACK_FAILED_MESSAGE)).toBeInTheDocument();
  });

  // Safari wants a press for a start whose click is too long ago, and can hold
  // the load back until then. The refusal arrives before the load's events.
  it("asks for a press when the browser blocks the start, until it plays", async () => {
    const play = vi.mocked(HTMLMediaElement.prototype.play);
    play.mockRejectedValueOnce(new DOMException("", "NotAllowedError"));
    const { audio, onPlayStateChange } = renderPlayer();
    await act(async () => {});
    fireEvent(audio, new Event("loadstart"));
    fireEvent(audio, new Event("canplay"));

    expect(within(miniBar()).getByText(PLAYBACK_BLOCKED_MESSAGE)).toBeInTheDocument();
    expect(liveRegion()).toHaveTextContent(`Can't play Alabaster. ${PLAYBACK_BLOCKED_MESSAGE}`);
    expect(onPlayStateChange).toHaveBeenLastCalledWith(false);

    play.mockClear();
    await userEvent.click(within(miniBar()).getByRole("button", { name: "Play" }));
    expect(play).toHaveBeenCalledOnce();
    fireEvent.play(audio);

    expect(within(miniBar()).queryByText(PLAYBACK_BLOCKED_MESSAGE)).not.toBeInTheDocument();
    expect(liveRegion()).toHaveTextContent("Playing");
  });

  it("says nothing about a start that was cut short", async () => {
    vi.mocked(HTMLMediaElement.prototype.play).mockRejectedValueOnce(
      new DOMException("", "AbortError"),
    );
    renderPlayer();
    await act(async () => {});

    expect(within(miniBar()).getByText("The Band")).toBeInTheDocument();
    expect(liveRegion()).not.toHaveTextContent("Can't play");
  });

  it("does not ask for a press again while a source that failed since is retried", async () => {
    canPlay(() => "");
    vi.mocked(HTMLMediaElement.prototype.play).mockRejectedValueOnce(
      new DOMException("", "NotAllowedError"),
    );
    const { audio, rejectSource } = renderPlayer();
    await act(async () => {});
    rejectSource();
    expect(within(miniBar()).getByText(FORMAT_MESSAGE)).toBeInTheDocument();

    fireEvent(audio, new Event("loadstart"));

    expect(within(miniBar()).queryByText(PLAYBACK_BLOCKED_MESSAGE)).not.toBeInTheDocument();
    expect(within(miniBar()).getByText("The Band")).toBeInTheDocument();
  });

  it("forgets a blocked start once another track loads", async () => {
    vi.mocked(HTMLMediaElement.prototype.play).mockRejectedValueOnce(
      new DOMException("", "NotAllowedError"),
    );
    const { playTrack } = renderPlayer();
    expect(await within(miniBar()).findByText(PLAYBACK_BLOCKED_MESSAGE)).toBeInTheDocument();

    playTrack(secondTrack);

    expect(within(miniBar()).queryByText(PLAYBACK_BLOCKED_MESSAGE)).not.toBeInTheDocument();
    expect(within(miniBar()).getByText("The Band")).toBeInTheDocument();
  });

  it("forgets the failure once another track loads, even on the way back", () => {
    canPlay(() => "");
    const { rejectSource, playTrack } = renderPlayer();

    rejectSource();
    expect(within(miniBar()).getByText(FORMAT_MESSAGE)).toBeInTheDocument();

    playTrack(secondTrack);
    expect(within(miniBar()).queryByText(FORMAT_MESSAGE)).not.toBeInTheDocument();
    expect(within(miniBar()).getByText("The Band")).toBeInTheDocument();

    playTrack(track());
    expect(within(miniBar()).queryByText(FORMAT_MESSAGE)).not.toBeInTheDocument();
  });

  it("keeps Next working, and Play on a failed track loads it again", async () => {
    canPlay(() => "");
    const user = userEvent.setup();
    const { audio, rejectSource, onNext } = renderPlayer({ startPlaying: true });
    rejectSource();

    await user.click(within(miniBar()).getByRole("button", { name: "Next track" }));
    expect(onNext).toHaveBeenCalledTimes(1);

    const load = vi.mocked(HTMLMediaElement.prototype.load);
    const play = vi.mocked(HTMLMediaElement.prototype.play);
    const pause = vi.mocked(HTMLMediaElement.prototype.pause);
    load.mockClear();
    play.mockClear();
    pause.mockClear();

    await user.click(within(miniBar()).getByRole("button", { name: "Play" }));

    expect(pause).not.toHaveBeenCalled();
    expect(load).toHaveBeenCalledTimes(1);
    expect(play).toHaveBeenCalledTimes(1);

    // The new load's loadstart clears the old failure.
    fireEvent(audio, new Event("loadstart"));
    expect(within(miniBar()).queryByText(FORMAT_MESSAGE)).not.toBeInTheDocument();
  });
});
