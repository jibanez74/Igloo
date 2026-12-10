import { createRef } from "react";
import { fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AudioPlayer from "@/components/playback/AudioPlayer";
import { PLAYBACK_FAILED_MESSAGE } from "@/lib/constants";
import type { TrackType } from "@/types/music";
import { nullableInt64 } from "../helpers/fixtures";
import { renderWithQueryClient } from "../helpers/render";
import { stubMediaElement } from "../helpers/dom";

vi.mock("@/lib/api", async importOriginal => {
  const { LIKED_TRACK_IDS_URL, likedTrackIds, mockApiRequest } = await import("../helpers/api");
  return mockApiRequest(importOriginal, { [LIKED_TRACK_IDS_URL]: () => likedTrackIds() });
});

const AIFF_MESSAGE = "This browser can't play AIFF audio.";

function track(overrides: Partial<TrackType> = {}): TrackType {
  return {
    id: 42,
    title: "Alabaster",
    codec: "pcm_s16be",
    mime_type: "audio/aiff",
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

// jsdom answers "" for every type; a test that needs a playable type says so.
function canPlay(answer: (type: string) => CanPlayTypeResult) {
  vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockImplementation(answer);
}

function renderPlayer({ isExpanded = false } = {}) {
  const audioRef = createRef<HTMLAudioElement>();
  const onPlayStateChange = vi.fn();
  const onNext = vi.fn();
  const element = (playing: TrackType) => (
    <AudioPlayer
      track={playing}
      albumCover={null}
      albumTitle="Blue Record"
      musicianName="The Band"
      trackPosition={1}
      trackTotal={2}
      hasPrevious={false}
      hasNext
      onPrevious={vi.fn()}
      onNext={onNext}
      audioRef={audioRef}
      isPlaying={false}
      onPlayStateChange={onPlayStateChange}
      isExpanded={isExpanded}
      onMinimize={vi.fn()}
      onExpand={vi.fn()}
      onClose={vi.fn()}
    />
  );
  const view = renderWithQueryClient(element(track()));
  const audio = view.container.querySelector("audio");
  const source = audio?.querySelector("source");
  if (!audio || !source) throw new Error("Audio element was not rendered");

  return {
    ...view,
    audio,
    source,
    onPlayStateChange,
    onNext,
    playTrack: (next: TrackType) => view.rerender(element(next)),
  };
}

const miniBar = () => screen.getByRole("region", { name: "Audio player" });

describe("AudioPlayer playback failures", () => {
  beforeEach(() => {
    stubMediaElement();
  });

  it("names the format a rejected source cannot play, and stops loading", () => {
    canPlay(type => (type === "audio/aiff" ? "" : "maybe"));
    const { audio, source, onPlayStateChange } = renderPlayer();

    fireEvent(audio, new Event("loadstart"));
    expect(within(miniBar()).getByRole("button", { name: "Loading" })).toBeInTheDocument();

    fireEvent.error(source);

    expect(within(miniBar()).getByText(AIFF_MESSAGE)).toBeInTheDocument();
    expect(within(miniBar()).queryByText("The Band")).not.toBeInTheDocument();
    expect(
      within(miniBar()).getByRole("button", {
        name: `Expand player. Can't play Alabaster. ${AIFF_MESSAGE}`,
      }),
    ).toBeInTheDocument();
    expect(within(miniBar()).getByRole("button", { name: "Play" })).not.toHaveAttribute(
      "aria-busy",
    );
    expect(screen.getByText(`Can't play Alabaster. ${AIFF_MESSAGE}`)).toHaveAttribute(
      "aria-live",
      "polite",
    );
    expect(onPlayStateChange).toHaveBeenLastCalledWith(false);
  });

  it("shows the failure as an alert in the expanded player, beside the artist", () => {
    canPlay(() => "");
    const { source } = renderPlayer({ isExpanded: true });

    fireEvent.error(source);

    const dialog = screen.getByRole("dialog");
    expect(within(dialog).getByRole("alert")).toHaveTextContent(AIFF_MESSAGE);
    expect(within(dialog).getByText("The Band")).toBeInTheDocument();
  });

  it("uses the generic message when the browser can play the type", () => {
    canPlay(() => "maybe");
    const { audio } = renderPlayer();

    fireEvent.error(audio);

    expect(within(miniBar()).getByText(PLAYBACK_FAILED_MESSAGE)).toBeInTheDocument();
  });

  it("clears the failure when the next track starts", () => {
    canPlay(() => "");
    const { source, playTrack } = renderPlayer();

    fireEvent.error(source);
    expect(within(miniBar()).getByText(AIFF_MESSAGE)).toBeInTheDocument();

    playTrack(secondTrack);

    expect(within(miniBar()).queryByText(AIFF_MESSAGE)).not.toBeInTheDocument();
    expect(within(miniBar()).getByText("The Band")).toBeInTheDocument();
  });

  it("keeps Next working, and Play on a failed track loads it again", async () => {
    canPlay(() => "");
    const user = userEvent.setup();
    const { source, onNext } = renderPlayer();
    fireEvent.error(source);

    await user.click(within(miniBar()).getByRole("button", { name: "Next track" }));
    expect(onNext).toHaveBeenCalledTimes(1);

    const load = vi.mocked(HTMLMediaElement.prototype.load);
    const play = vi.mocked(HTMLMediaElement.prototype.play);
    load.mockClear();
    play.mockClear();

    await user.click(within(miniBar()).getByRole("button", { name: "Play" }));

    expect(load).toHaveBeenCalledTimes(1);
    expect(play).toHaveBeenCalledTimes(1);
    expect(within(miniBar()).queryByText(AIFF_MESSAGE)).not.toBeInTheDocument();
  });
});
