import { fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { stubApi } from "@/test/helpers/api";
import { renderWithQueryClient } from "@/test/helpers/render";
import { stubMediaElement } from "../helpers/dom";
import { queueTrack } from "../helpers/music";

const TRACK_ID = 42;
const NEXT_TRACK_ID = 43;

function PlayerHarness() {
  const { playTracks } = useAudioPlayerActions();
  return (
    <button onClick={() => playTracks([queueTrack(TRACK_ID), queueTrack(NEXT_TRACK_ID)])}>
      start playback
    </button>
  );
}

/** Starts a track of `duration` seconds; `hear` plays a part of it. */
function startTrack(duration: number) {
  const plays: unknown[] = [];
  stubApi({
    "/api/music/tracks/liked-ids": { liked_track_ids: [] },
    "POST /api/music/user-stats/play": ({ init }) => {
      plays.push(JSON.parse(String(init?.body)));
      return { recorded: true };
    },
  });

  // As a browser does: a load forgets what played of the track before.
  let ranges: [start: number, end: number][] = [];
  vi.mocked(HTMLMediaElement.prototype.load).mockImplementation(() => {
    ranges = [];
  });
  const { container } = renderWithQueryClient(
    <AudioPlayerProvider>
      <PlayerHarness />
    </AudioPlayerProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "start playback" }));
  const audio = container.querySelector("audio")!;
  Object.defineProperty(audio, "duration", { configurable: true, value: duration });
  Object.defineProperty(audio, "played", {
    configurable: true,
    get: () => ({
      length: ranges.length,
      start: (index: number) => ranges[index][0],
      end: (index: number) => ranges[index][1],
    }),
  });
  fireEvent.play(audio);

  const hear = (start: number, end: number) => {
    ranges = [...ranges, [start, end]];
    audio.currentTime = end;
    fireEvent.timeUpdate(audio);
  };
  return { audio, plays, hear };
}

describe("recording a play", () => {
  beforeEach(() => {
    stubMediaElement();
  });

  it("records a track once 30 seconds of it were heard, and only once", () => {
    const { plays, hear } = startTrack(200);

    hear(0, 29.9);
    expect(plays).toEqual([]);

    hear(29.9, 30.2);
    hear(30.2, 200);
    expect(plays).toEqual([{ track_id: TRACK_ID, duration_played: 30 }]);
  });

  it("records a track sooner once 80% of its length was heard", () => {
    const { plays, hear } = startTrack(3);

    hear(0, 2.3);
    expect(plays).toEqual([]);

    hear(2.3, 2.5);
    expect(plays).toEqual([{ track_id: TRACK_ID, duration_played: 2 }]);
  });

  it("adds up what was heard before and after a pause or a seek", () => {
    const { audio, plays, hear } = startTrack(200);

    hear(0, 20);
    fireEvent.pause(audio);
    fireEvent.play(audio);
    hear(180, 189);
    expect(plays).toEqual([]);

    hear(189, 191);
    expect(plays).toEqual([{ track_id: TRACK_ID, duration_played: 31 }]);
  });

  it("does not take a seek to the end, or a track of unknown length, for a play", () => {
    const { audio, plays, hear } = startTrack(200);
    audio.currentTime = 190;
    fireEvent.timeUpdate(audio);
    hear(190, 200);

    Object.defineProperty(audio, "duration", { configurable: true, value: Number.NaN });
    fireEvent.timeUpdate(audio);

    expect(plays).toEqual([]);
  });

  it("counts nothing more after a pause or a restart of a counted track", () => {
    const { audio, plays, hear } = startTrack(200);
    hear(0, 31);

    fireEvent.pause(audio);
    fireEvent.play(audio);
    hear(31, 70);
    fireEvent.keyDown(document.body, { key: "r" });
    hear(0, 40);

    expect(plays).toHaveLength(1);
  });

  it("does not count an empty track", () => {
    const { audio, plays } = startTrack(0);

    fireEvent.timeUpdate(audio);

    expect(plays).toEqual([]);
  });

  it("counts the next track from its own start", () => {
    const { plays, hear } = startTrack(200);
    hear(0, 40);
    fireEvent.click(screen.getByRole("button", { name: "Next track" }));

    hear(0, 29);
    expect(plays).toHaveLength(1);

    hear(29, 31);
    expect(plays).toEqual([
      { track_id: TRACK_ID, duration_played: 40 },
      { track_id: NEXT_TRACK_ID, duration_played: 31 },
    ]);
  });
});
