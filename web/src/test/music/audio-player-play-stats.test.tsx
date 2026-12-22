import { act, fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { recordPlayEvent } from "@/lib/api";
import { apiSuccess, likedTrackIds } from "@/test/helpers/api";
import { renderWithQueryClient } from "@/test/helpers/render";
import { stubMediaElement } from "../helpers/dom";
import { queueTrack } from "../helpers/music";

vi.mock("@/lib/api", async importOriginal => {
  const { LIKED_TRACK_IDS_URL, mockApiRequest } = await import("../helpers/api");
  return {
    ...(await mockApiRequest(importOriginal, { [LIKED_TRACK_IDS_URL]: () => likedTrackIds([]) })),
    recordPlayEvent: vi.fn(),
  };
});

const TRACK_ID = 42;

function PlayerHarness() {
  const { playTracks } = useAudioPlayerActions();
  return <button onClick={() => playTracks([queueTrack(TRACK_ID)])}>start playback</button>;
}

/** Starts a track that is `progress` of the way through its 200 seconds. */
function startTrack(progress: number) {
  const { container } = renderWithQueryClient(
    <AudioPlayerProvider>
      <PlayerHarness />
    </AudioPlayerProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "start playback" }));
  const audio = container.querySelector("audio")!;
  Object.defineProperty(audio, "duration", { configurable: true, value: 200 });
  Object.defineProperty(audio, "currentTime", { configurable: true, value: 200 * progress });
  fireEvent.play(audio);
}

const playFor = (seconds: number) =>
  act(() => vi.advanceTimersByTimeAsync(seconds * 1000));

describe("recording a play", () => {
  beforeEach(() => {
    stubMediaElement();
    vi.useFakeTimers();
    vi.mocked(recordPlayEvent).mockResolvedValue(apiSuccess({ recorded: true }));
  });

  it("records a track once it has played for 30 seconds, and only once", async () => {
    startTrack(0.2);

    await playFor(25);
    expect(recordPlayEvent).not.toHaveBeenCalled();

    await playFor(60);
    expect(recordPlayEvent).toHaveBeenCalledExactlyOnceWith(TRACK_ID, 30);
  });

  it("records a short track sooner, at 80% of its length", async () => {
    startTrack(0.8);

    await playFor(5);

    expect(recordPlayEvent).toHaveBeenCalledExactlyOnceWith(TRACK_ID, 5);
  });
});
