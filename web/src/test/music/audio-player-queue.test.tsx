import { useRef } from "react";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { renderWithQueryClient } from "@/test/helpers/render";
import { PLAYBACK_BLOCKED_MESSAGE } from "@/lib/constants";
import { invalidateArtworkQueries } from "@/lib/library-cache";
import type { PlayableTrackData } from "@/types/audio-player";
import { apiSuccess } from "../helpers/api";
import { stubMediaElement } from "../helpers/dom";
import { queueTrack } from "../helpers/music";

const albumDetails = vi.hoisted(() => vi.fn());
vi.mock("@/lib/api", async importOriginal => {
  const { LIKED_TRACK_IDS_URL, likedTrackIds, mockApiRequest } = await import("../helpers/api");
  return mockApiRequest(importOriginal, {
    [LIKED_TRACK_IDS_URL]: () => likedTrackIds(),
    "/api/music/albums/details/1": albumDetails,
    "/api/music/albums/details/2": albumDetails,
  });
});

function QueueHarness({
  rawTracks,
  startTrackId,
}: {
  rawTracks: PlayableTrackData[];
  startTrackId: number;
}) {
  const actions = useAudioPlayerActions();

  return (
    <button
      type="button"
      onClick={() => actions.playTracks(rawTracks, { startTrackId })}
    >
      start queue
    </button>
  );
}

function renderQueue(rawTracks: PlayableTrackData[], startTrackId: number) {
  renderWithQueryClient(
    <AudioPlayerProvider>
      <QueueHarness rawTracks={rawTracks} startTrackId={startTrackId} />
    </AudioPlayerProvider>,
  );

  fireEvent.click(screen.getByRole("button", { name: "start queue" }));
}

// Fresh for every test, so no test can change another's inputs.
let alabaster: PlayableTrackData;
let basalt: PlayableTrackData;
let chalk: PlayableTrackData;

beforeEach(() => {
  stubMediaElement();
  alabaster = queueTrack(1, {
    title: "Alabaster",
    albumTitle: "Stone Record",
    cover: "/covers/stone.jpg",
  });
  basalt = queueTrack(2, {
    title: "Basalt",
    albumTitle: "Dark Record",
    musician: "Other Band",
  });
  chalk = queueTrack(3, {
    title: "Chalk",
    albumTitle: "White Record",
    musician: "Third Band",
    cover: "/covers/white.jpg",
  });
});

describe("playTracks from a row", () => {
  it("queues the deduped list starting at the chosen track", () => {
    // The duplicate Alabaster entry must be dropped from the queue.
    renderQueue([alabaster, basalt, chalk, alabaster], 2);

    expect(
      screen.getByRole("dialog", { name: "Now playing: Basalt by Other Band" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Track 2 of 3")).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Previous track" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Next track" }),
    ).toBeInTheDocument();
  });

  it("resolves per-track cover, musician, and album title on navigation", () => {
    renderQueue([alabaster, basalt, chalk], 2);

    // Basalt has no cover and its own album metadata.
    expect(screen.getByText("Dark Record")).toBeInTheDocument();
    expect(
      screen.getByRole("img", { name: "No album cover available" }),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next track" }));

    expect(screen.getByText("White Record")).toBeInTheDocument();
    expect(screen.getByText("Third Band")).toBeInTheDocument();
    expect(
      screen.getByRole("img", { name: "Album cover for White Record" }),
    ).toBeInTheDocument();

    // Going back must restore Basalt's null cover instead of keeping Chalk's
    // (a mapped-to-null cover is not the same as an unmapped track).
    fireEvent.click(screen.getByRole("button", { name: "Previous track" }));

    expect(screen.getByText("Dark Record")).toBeInTheDocument();
    expect(
      screen.getByRole("img", { name: "No album cover available" }),
    ).toBeInTheDocument();
  });

  it("ignores a start track that is not in the list", () => {
    renderQueue([alabaster], 999);

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  describe("clicking the current track", () => {
    function getAudio(): HTMLAudioElement {
      const audio = document.querySelector("audio");
      if (!audio) throw new Error("audio element not rendered");
      return audio;
    }

    function markPlaying(audio: HTMLAudioElement) {
      Object.defineProperty(audio, "paused", {
        get: () => false,
        configurable: true,
      });
      fireEvent(audio, new Event("play"));
    }

    it("pauses instead of rebuilding the queue and re-opening the player", () => {
      renderQueue([alabaster, basalt], 1);

      const audio = getAudio();
      markPlaying(audio);
      const loadCallsAfterStart = vi.mocked(HTMLMediaElement.prototype.load)
        .mock.calls.length;

      fireEvent.click(
        screen.getByRole("button", { name: "Minimize player (Escape)" }),
      );
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

      fireEvent.click(screen.getByRole("button", { name: "start queue" }));

      expect(HTMLMediaElement.prototype.pause).toHaveBeenCalled();
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
      expect(
        vi.mocked(HTMLMediaElement.prototype.load).mock.calls.length,
      ).toBe(loadCallsAfterStart);
    });

    it("resumes a paused current track without reloading it", () => {
      renderQueue([alabaster, basalt], 1);

      fireEvent.click(
        screen.getByRole("button", { name: "Minimize player (Escape)" }),
      );

      const loadCallsAfterStart = vi.mocked(HTMLMediaElement.prototype.load)
        .mock.calls.length;
      vi.mocked(HTMLMediaElement.prototype.play).mockClear();

      // jsdom's audio element reports paused by default.
      fireEvent.click(screen.getByRole("button", { name: "start queue" }));

      expect(HTMLMediaElement.prototype.play).toHaveBeenCalled();
      expect(HTMLMediaElement.prototype.pause).not.toHaveBeenCalled();
      expect(
        vi.mocked(HTMLMediaElement.prototype.load).mock.calls.length,
      ).toBe(loadCallsAfterStart);
    });

    // The header "Play all"/"Shuffle" buttons pass no startTrackId, and must
    // restart even when their first track is the one already playing.
    it("does not swallow a header start when the first track is already current", () => {
      const tracks = [alabaster, basalt];

      function StartOverHarness() {
        const actions = useAudioPlayerActions();

        return (
          <>
            <button
              type="button"
              onClick={() =>
                actions.playTracks(tracks, { startTrackId: tracks[0].id })
              }
            >
              play track
            </button>
            <button type="button" onClick={() => actions.playTracks(tracks)}>
              play all
            </button>
          </>
        );
      }

      renderWithQueryClient(
        <AudioPlayerProvider>
          <StartOverHarness />
        </AudioPlayerProvider>,
      );

      fireEvent.click(screen.getByRole("button", { name: "play track" }));

      const audio = getAudio();
      markPlaying(audio);
      audio.currentTime = 42;
      const loadCallsAfterStart = vi.mocked(HTMLMediaElement.prototype.load)
        .mock.calls.length;

      fireEvent.click(
        screen.getByRole("button", { name: "Minimize player (Escape)" }),
      );
      fireEvent.click(screen.getByRole("button", { name: "play all" }));

      // Same track id means the stream URL is unchanged, so the queue restart
      // has to rewind and resume by hand; the fullscreen view re-opens and the
      // click is never read as a pause.
      expect(audio.currentTime).toBe(0);
      expect(HTMLMediaElement.prototype.play).toHaveBeenCalled();
      expect(screen.getByRole("dialog")).toBeInTheDocument();
      expect(HTMLMediaElement.prototype.pause).not.toHaveBeenCalled();
      expect(
        vi.mocked(HTMLMediaElement.prototype.load).mock.calls.length,
      ).toBe(loadCallsAfterStart);
    });

    // An album request can outlast the press that made it.
    it("says so when the browser blocks a restart on the track already loaded", async () => {
      function StartAgainHarness() {
        const { playTracks } = useAudioPlayerActions();
        return (
          <button type="button" onClick={() => playTracks([alabaster])}>
            play single
          </button>
        );
      }
      renderWithQueryClient(
        <AudioPlayerProvider>
          <StartAgainHarness />
        </AudioPlayerProvider>,
      );
      const playSingle = screen.getByRole("button", { name: "play single" });
      fireEvent.click(playSingle);

      vi.mocked(HTMLMediaElement.prototype.play).mockRejectedValueOnce(
        new DOMException("", "NotAllowedError"),
      );
      fireEvent.click(playSingle);

      expect(
        await within(screen.getByRole("dialog")).findByText(PLAYBACK_BLOCKED_MESSAGE),
      ).toBeInTheDocument();
    });

    // A video that mounts as the queue restarts pauses the music; the rewind
    // must already have happened, or it would start the music again.
    it("lets a pause issued right after a restart on the playing track win", () => {
      const tracks = [alabaster, basalt];

      function RestartThenPauseHarness() {
        const actions = useAudioPlayerActions();

        return (
          <>
            <button type="button" onClick={() => actions.playTracks(tracks)}>
              play all
            </button>
            <button
              type="button"
              onClick={() => {
                actions.playTracks(tracks);
                actions.pause();
              }}
            >
              restart then pause
            </button>
          </>
        );
      }

      renderWithQueryClient(
        <AudioPlayerProvider>
          <RestartThenPauseHarness />
        </AudioPlayerProvider>,
      );

      fireEvent.click(screen.getByRole("button", { name: "play all" }));
      markPlaying(getAudio());
      const play = vi.mocked(HTMLMediaElement.prototype.play);
      const pause = vi.mocked(HTMLMediaElement.prototype.pause);
      play.mockClear();

      fireEvent.click(screen.getByText("restart then pause"));

      expect(play).toHaveBeenCalledTimes(1);
      expect(pause).toHaveBeenCalledTimes(1);
      expect(play.mock.invocationCallOrder[0]).toBeLessThan(
        pause.mock.invocationCallOrder[0],
      );
    });
  });
});

describe("playTracks with shuffle", () => {
  function ShuffleHarness({ rawTracks }: { rawTracks: PlayableTrackData[] }) {
    const actions = useAudioPlayerActions();

    return (
      <button
        type="button"
        onClick={() => actions.playTracks(rawTracks, { shuffle: true })}
      >
        shuffle
      </button>
    );
  }

  function renderShuffle(rawTracks: PlayableTrackData[]) {
    renderWithQueryClient(
      <AudioPlayerProvider>
        <ShuffleHarness rawTracks={rawTracks} />
      </AudioPlayerProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "shuffle" }));
  }

  // Pinning Math.random to 0 makes Fisher-Yates a left rotation by one, so the
  // queue order is fully determined: [A, B, C] becomes [B, C, A]. That is the
  // whole point of the button - it must not start on the list's first track.
  it("starts on the shuffled first track, not the list's", () => {
    vi.spyOn(Math, "random").mockReturnValue(0);

    renderShuffle([alabaster, basalt, chalk]);

    expect(
      screen.getByRole("dialog", { name: "Now playing: Basalt by Other Band" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Track 1 of 3")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next track" }));
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Chalk");

    fireEvent.click(screen.getByRole("button", { name: "Next track" }));
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      "Alabaster",
    );
  });

  it("does nothing for an empty queue", () => {
    renderShuffle([]);

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });
});

// extendQueue is how a caller that could not supply its whole list up front adds
// to a queue that is already playing — the playlist header starts on the pages
// it has and drains the rest behind playback. The queue's own rules for it are
// tested in music-queue.test.ts; these two go through the player.
describe("extendQueue", () => {
  // Starting a queue opens the fullscreen player, a modal that aria-hides the
  // rest of the tree — including this harness. The buttons are still in the DOM
  // and still clickable, but getByRole cannot name an element inside an
  // aria-hidden subtree (not even with hidden: true, which relaxes the
  // visibility filter and not the name computation), so match on text.
  function harnessButton(name: string) {
    return screen.getByText(name);
  }

  function song(id: number): PlayableTrackData {
    return queueTrack(id, { albumTitle: `Record ${id}`, musician: `Band ${id}` });
  }

  function ExtendHarness({
    initial,
    extra,
    shuffle,
    reshuffleTail,
  }: {
    initial: PlayableTrackData[];
    extra: PlayableTrackData[];
    shuffle: boolean;
    reshuffleTail: boolean;
  }) {
    const actions = useAudioPlayerActions();
    const queueIdRef = useRef<number | null>(null);

    const start = () => {
      queueIdRef.current = actions.playTracks(initial, { shuffle });
    };

    return (
      <>
        <button type="button" onClick={start}>
          start
        </button>
        <button
          type="button"
          onClick={() =>
            actions.extendQueue(extra, queueIdRef.current ?? 0, {
              reshuffleTail,
            })
          }
        >
          extend
        </button>
      </>
    );
  }

  function renderHarness(props: {
    initial: PlayableTrackData[];
    extra: PlayableTrackData[];
    shuffle?: boolean;
    reshuffleTail?: boolean;
  }) {
    renderWithQueryClient(
      <AudioPlayerProvider>
        <ExtendHarness
          initial={props.initial}
          extra={props.extra}
          shuffle={props.shuffle ?? false}
          reshuffleTail={props.reshuffleTail ?? false}
        />
      </AudioPlayerProvider>,
    );
  }

  it("appends to the queue it was given", () => {
    renderHarness({ initial: [song(1), song(2)], extra: [song(3)] });

    fireEvent.click(harnessButton("start"));
    expect(screen.getByText("Track 1 of 2")).toBeInTheDocument();
    // Each row shows its own artist.
    expect(
      screen.getByRole("dialog", { name: "Now playing: Song 1 by Band 1" }),
    ).toBeInTheDocument();

    fireEvent.click(harnessButton("extend"));
    expect(screen.getByText("Track 1 of 3")).toBeInTheDocument();
  });

  // reshuffleTail exists because a shuffled batch appended to a shuffled queue
  // is not a shuffle of the whole playlist. It must still leave the played part
  // alone: reshuffling the head would move the current track's index, breaking
  // the counter and previous-track navigation.
  it("reshuffles only the tracks the user has not reached yet", () => {
    // Fisher-Yates with random pinned to 0 is a left rotation by one, so both
    // the opening shuffle and the tail reshuffle are fully determined.
    vi.spyOn(Math, "random").mockReturnValue(0);

    renderHarness({
      initial: [song(1), song(2), song(3), song(4)],
      extra: [song(5), song(6)],
      shuffle: true,
      reshuffleTail: true,
    });

    fireEvent.click(harnessButton("start"));
    // [1,2,3,4] rotates to [2,3,4,1], each row with its own artist.
    expect(screen.getByText("Track 1 of 4")).toBeInTheDocument();
    expect(
      screen.getByRole("dialog", { name: "Now playing: Song 2 by Band 2" }),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Next track" }));
    expect(screen.getByText("Track 2 of 4")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      "Song 3",
    );

    fireEvent.click(harnessButton("extend"));

    // Still track 2: the head [2,3] was untouched, so the current track did not
    // move. A whole-queue reshuffle would land it somewhere else.
    expect(screen.getByText("Track 2 of 6")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      "Song 3",
    );

    // And the track behind it is still the one that was there before.
    fireEvent.click(screen.getByRole("button", { name: "Previous track" }));
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
      "Song 2",
    );
  });

  // A playlist appends its later pages in one go once they have all arrived;
  // the last loaded track can end before that.
  describe("after the last loaded track ended", () => {
    const endLastTrack = () => {
      fireEvent.click(harnessButton("start"));
      fireEvent.click(screen.getByRole("button", { name: "Next track" }));
      const audio = document.querySelector("audio")!;
      fireEvent.play(audio);
      fireEvent.ended(audio);
      return audio;
    };

    it("plays on when the rest arrives", () => {
      renderHarness({ initial: [song(1), song(2)], extra: [song(3)] });
      endLastTrack();
      const play = vi.mocked(HTMLMediaElement.prototype.play);
      play.mockClear();

      fireEvent.click(harnessButton("extend"));

      expect(screen.getByText("Track 3 of 3")).toBeInTheDocument();
      expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent(
        "Song 3",
      );
      expect(play).toHaveBeenCalled();
    });

    it("stays on the track the listener played again", () => {
      renderHarness({ initial: [song(1), song(2)], extra: [song(3)] });
      const audio = endLastTrack();
      fireEvent.play(audio);

      fireEvent.click(harnessButton("extend"));

      expect(screen.getByText("Track 2 of 3")).toBeInTheDocument();
    });
  });
});

// The <audio> element unmounts on Stop, and the next track gets a new one.
describe("volume", () => {
  function VolumeHarness() {
    const actions = useAudioPlayerActions();
    return (
      <>
        <button type="button" onClick={() => actions.playTracks([alabaster, basalt])}>
          start
        </button>
        <button type="button" onClick={actions.stop}>
          stop
        </button>
      </>
    );
  }

  const audioElement = () => {
    const audio = document.querySelector("audio");
    if (!audio) throw new Error("no <audio>");
    return audio;
  };

  it("keeps the level and mute across Stop and a reload", () => {
    const view = renderWithQueryClient(
      <AudioPlayerProvider>
        <VolumeHarness />
      </AudioPlayerProvider>,
    );
    fireEvent.click(screen.getByText("start"));
    const first = audioElement();
    expect(first.volume).toBe(1);
    expect(first.muted).toBe(false);

    first.volume = 0.3;
    first.muted = true;
    fireEvent(first, new Event("volumechange"));
    fireEvent.click(screen.getByText("stop"));
    expect(document.querySelector("audio")).toBeNull();

    fireEvent.click(screen.getByText("start"));
    expect(audioElement()).not.toBe(first);
    expect(audioElement().volume).toBe(0.3);
    expect(audioElement().muted).toBe(true);

    view.unmount();
    renderWithQueryClient(
      <AudioPlayerProvider>
        <VolumeHarness />
      </AudioPlayerProvider>,
    );
    fireEvent.click(screen.getByText("start"));
    expect(audioElement().volume).toBe(0.3);
    expect(audioElement().muted).toBe(true);
  });
});

// A caller still downloading tracks for a queue (a playlist's later pages)
// asks this between requests, so it has to turn false for every way the
// queue can end.
describe("isQueueLive", () => {
  const track = (id: number) => queueTrack(id, { musician: "Band" });

  function renderActions() {
    let actions: ReturnType<typeof useAudioPlayerActions> | undefined;
    function Capture() {
      actions = useAudioPlayerActions();
      return null;
    }
    renderWithQueryClient(
      <AudioPlayerProvider>
        <Capture />
      </AudioPlayerProvider>,
    );
    return () => actions!;
  }

  const start = (
    actions: ReturnType<typeof useAudioPlayerActions>,
    id: number,
  ) => {
    let queueId: number | null = null;
    act(() => {
      queueId = actions.playTracks([track(id)]);
    });
    return queueId!;
  };

  it("ends on Stop", () => {
    const actions = renderActions();
    const queueId = start(actions(), 1);

    act(() => actions().stop());

    expect(actions().isQueueLive(queueId)).toBe(false);
  });
});

describe("artwork reset", () => {
  // Turning image downloads off removes the server's copies, which the queue
  // holds the URLs of outside the query cache.
  it("replaces the queue's downloaded covers without stopping playback", async () => {
    albumDetails.mockImplementation((endpoint: string) =>
      apiSuccess({
        album: {
          cover: {
            String: `https://i.scdn.co/image/album-${endpoint.split("/").pop()}`,
            Valid: true,
          },
        },
      }),
    );
    const stone = queueTrack(1, {
      title: "Alabaster",
      albumTitle: "Stone Record",
      cover: "/api/static/albums/a1/stone_record_cover.jpg?v=1",
    });
    const white = queueTrack(2, {
      title: "Chalk",
      albumTitle: "White Record",
      musician: "Third Band",
      cover: "/api/static/albums/a2/white_record_cover.jpg?v=2",
    });
    const { queryClient } = renderWithQueryClient(
      <AudioPlayerProvider>
        <QueueHarness rawTracks={[stone, white]} startTrackId={1} />
      </AudioPlayerProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "start queue" }));

    act(() => {
      invalidateArtworkQueries(queryClient);
    });

    await waitFor(() => {
      expect(
        screen.getByRole("img", { name: "Album cover for Stone Record" }),
      ).toHaveAttribute("src", "https://i.scdn.co/image/album-1");
    });
    expect(
      screen.getByRole("dialog", { name: "Now playing: Alabaster by The Band" }),
    ).toBeInTheDocument();

    // The next album's cover was refreshed too, before its track came up.
    await waitFor(() => {
      expect(albumDetails).toHaveBeenCalledWith("/api/music/albums/details/2", {
        signal: expect.any(AbortSignal),
      });
    });
    fireEvent.click(screen.getByRole("button", { name: "Next track" }));
    await waitFor(() => {
      expect(
        screen.getByRole("img", { name: "Album cover for White Record" }),
      ).toHaveAttribute("src", "https://i.scdn.co/image/album-2");
    });
  });
});
