import { act, fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { stubApi } from "@/test/helpers/api";
import { renderWithQueryClient } from "@/test/helpers/render";
import { stubMediaElement } from "../helpers/dom";
import { queueTrack } from "../helpers/music";

const TRACK_ID = 42;
const TRACK_SECONDS = 200;

function PlayerHarness() {
  const { playTracks } = useAudioPlayerActions();
  return <button onClick={() => playTracks([queueTrack(TRACK_ID)])}>start playback</button>;
}

/** Plays a track from `progress` of its length and returns the plays it reports. */
function startTrack(progress: number) {
  const plays: unknown[] = [];
  stubApi({
    "/api/music/tracks/liked-ids": { liked_track_ids: [] },
    "POST /api/music/user-stats/play": ({ init }) => {
      plays.push(JSON.parse(String(init?.body)));
      return { recorded: true };
    },
  });
  const { container } = renderWithQueryClient(
    <AudioPlayerProvider>
      <PlayerHarness />
    </AudioPlayerProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "start playback" }));
  const audio = container.querySelector("audio")!;
  Object.defineProperty(audio, "duration", { configurable: true, value: TRACK_SECONDS });
  const reach = (part: number) =>
    Object.defineProperty(audio, "currentTime", {
      configurable: true,
      value: TRACK_SECONDS * part,
    });
  reach(progress);
  fireEvent.play(audio);
  return { plays, reach };
}

const playFor = (seconds: number) =>
  act(() => vi.advanceTimersByTimeAsync(seconds * 1000));

describe("recording a play", () => {
  beforeEach(() => {
    stubMediaElement();
    vi.useFakeTimers();
  });

  it("records a track once it has played for 30 seconds, and only once", async () => {
    const { plays } = startTrack(0.2);

    await playFor(25);
    expect(plays).toEqual([]);

    await playFor(60);
    expect(plays).toEqual([{ track_id: TRACK_ID, duration_played: 30 }]);
  });

  it("records a track sooner once it reaches 80% of its length", async () => {
    const { plays, reach } = startTrack(0.79);

    await playFor(5);
    expect(plays).toEqual([]);

    reach(0.8);
    await playFor(5);
    expect(plays).toEqual([{ track_id: TRACK_ID, duration_played: 10 }]);
  });
});
