import { useEffect, useLayoutEffect, useState } from "react";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AudioPlayerProvider } from "@/context/AudioPlayerContext";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { useAudioPlayerNowPlaying } from "@/hooks/useAudioPlayerNowPlaying";
import { useSuspendMusicPlayback } from "@/hooks/useSuspendMusicPlayback";
import { useTrackPlaybackMatcher } from "@/hooks/useTrackPlaybackMatcher";
import { getShuffleTracks, getTracksPaginated } from "@/lib/api";
import { renderWithQueryClient } from "@/test/helpers/render";
import type { TrackListItemType } from "@/types/music";
import { stubMediaElement } from "../helpers/dom";

vi.mock("@/lib/api", () => ({
  getShuffleTracks: vi.fn(),
  getTracksPaginated: vi.fn(),
  recordPlayEvent: vi.fn(),
  apiRequest: (endpoint: string) =>
    endpoint === "/api/music/tracks/liked-ids"
      ? Promise.resolve({ error: false, data: { liked_track_ids: [] } })
      : Promise.reject(new Error(`unexpected ${endpoint}`)),
  toggleLikeTrack: vi.fn(),
}));

const BATCH_SIZE = 10;

function rawTrack(id: number): TrackListItemType {
  return {
    id,
    title: `Song ${id}`,
    duration: 100,
    codec: "flac",
    mime_type: "audio/flac",
    bit_rate: 900000,
    album_id: { Int64: id, Valid: true },
    album_title: { String: "", Valid: false },
    album_cover: { String: "", Valid: false },
    musician_id: { Int64: id, Valid: true },
    musician_name: { String: "The Band", Valid: true },
  };
}

// The queue is never published as a context, so these assertions read the
// player's own UI: the "Track N of M" counter and the track title heading.
function trackCounter() {
  return screen.getByText(/^Track \d+ of \d+$/).textContent ?? "";
}

function expectCounterAt(position: number) {
  expect(trackCounter()).toMatch(new RegExp(`^Track ${position} of \\d+$`));
}

function EndlessQueueHarness() {
  const actions = useAudioPlayerActions();

  return (
    <button type="button" onClick={() => void actions.startShufflePlayback()}>
      start shuffle
    </button>
  );
}

describe("endless shuffle queue", () => {
  beforeEach(() => {
    stubMediaElement();

    let nextId = 1;
    vi.mocked(getShuffleTracks).mockImplementation(async () => ({
      error: false as const,
      data: {
        tracks: Array.from({ length: BATCH_SIZE }, () => rawTrack(nextId++)),
      },
    }));
  });

  // Regression guard for the now-playing context split: queue appends must not
  // re-render matcher subscribers (track rows). Also makes a future React
  // Compiler bail-out in AudioPlayerProvider observable — if the provider stops
  // memoizing the now-playing value, this starts failing.
  it("does not re-render matcher subscribers when a batch is appended without a track change", async () => {
    const pendingBatches: Array<() => void> = [];
    let fetchCalls = 0;
    let nextId = 1;
    const makeBatch = () => ({
      error: false as const,
      data: {
        tracks: Array.from({ length: BATCH_SIZE }, () => rawTrack(nextId++)),
      },
    });
    vi.mocked(getShuffleTracks).mockImplementation(() => {
      fetchCalls++;
      if (fetchCalls === 1) return Promise.resolve(makeBatch());
      // Hold lookahead batches until the test releases them, so the append
      // can be observed in isolation from track changes.
      return new Promise(resolve => {
        pendingBatches.push(() => resolve(makeBatch()));
      });
    });

    const probeRenders = { count: 0 };
    function MatcherProbe() {
      const matchTrackPlayback = useTrackPlaybackMatcher();
      const { isCurrentTrack } = matchTrackPlayback(7);
      useEffect(() => {
        probeRenders.count++;
      });
      return (
        <output aria-label="probe current">{String(isCurrentTrack)}</output>
      );
    }

    renderWithQueryClient(
      <AudioPlayerProvider>
        <EndlessQueueHarness />
        <MatcherProbe />
      </AudioPlayerProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "start shuffle" }));
    await waitFor(() => expectCounterAt(1));

    // Advance into the lookahead threshold so the next batch fetch starts.
    for (let targetId = 2; targetId <= 7; targetId++) {
      fireEvent.click(
        await screen.findByRole("button", { name: "Next track" }),
      );
      await waitFor(() => expectCounterAt(targetId));
    }
    await waitFor(() => expect(pendingBatches.length).toBeGreaterThan(0));

    expect(screen.getByLabelText("probe current")).toHaveTextContent("true");
    const rendersBeforeAppend = probeRenders.count;

    pendingBatches.shift()?.();
    // The appended batch shows up as a bigger denominator; nothing trims this
    // early, so 10 queued tracks become 20.
    await waitFor(() => {
      expect(trackCounter()).toBe("Track 7 of 20");
    });

    expect(probeRenders.count).toBe(rendersBeforeAppend);
  });
});

describe("endless shuffle queue on an exhausted library", () => {
  beforeEach(() => {
    stubMediaElement();
  });

  // Stand in for the server: honour the exclusion list the client sends, which
  // is the whole point of the parameter. A library this small used to hand the
  // same ids back on every refill, so the client burned three round trips per
  // track advance and then went quiet.
  function mockLibrary(size: number) {
    vi.mocked(getShuffleTracks).mockImplementation(
      async (limit = 50, excludeTrackIds: number[] = []) => {
        const excluded = new Set(excludeTrackIds);
        const available = Array.from({ length: size }, (_, i) => i + 1)
          .filter(id => !excluded.has(id))
          .slice(0, limit);

        return {
          error: false as const,
          data: { tracks: available.map(rawTrack) },
        };
      },
    );
  }

  it("says so when the library has nothing left instead of going quiet", async () => {
    const { toast } = await import("sonner");
    const infoSpy = vi.spyOn(toast, "info");

    mockLibrary(12);

    renderWithQueryClient(
      <AudioPlayerProvider>
        <EndlessQueueHarness />
      </AudioPlayerProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "start shuffle" }));
    await waitFor(() => expectCounterAt(1));

    // 12 tracks queued, lookahead is 10, so the refill fires almost at once and
    // the server has nothing left that the queue does not already hold.
    for (let position = 2; position <= 4; position++) {
      fireEvent.click(
        await screen.findByRole("button", { name: "Next track" }),
      );
      await waitFor(() => expectCounterAt(position));
    }

    await waitFor(() => expect(infoSpy).toHaveBeenCalled());
    expect(infoSpy).toHaveBeenCalledExactlyOnceWith("That's the whole library", {
      description: "Shuffle has played everything it hasn't already queued.",
    });
  });
});

// Shuffle all and Play all await their first page before any queue exists. A
// page that lands after the reader pressed Stop, signed out (which stops the
// player) or started something newer must not bring the player back, toast, or
// throw into the caller's catch. The orderings are tested in
// music-queue.test.ts; these cover what the provider does with each outcome.
describe("a pending Shuffle all / Play all", () => {
  type Held = { resolve: (value: unknown) => void };

  const errors: unknown[] = [];
  // Every start the harness made, so a test can wait for the actions
  // themselves to finish rather than for time to pass.
  const starts: Promise<void>[] = [];

  function PendingStartHarness() {
    const actions = useAudioPlayerActions();
    const run = async (start: () => Promise<void>) => {
      try {
        await start();
      } catch (error) {
        errors.push(error);
      }
    };
    const track = (start: () => Promise<void>) => {
      starts.push(run(start));
    };

    return (
      <>
        <button type="button" onClick={() => track(actions.startShufflePlayback)}>
          start shuffle
        </button>
        <button type="button" onClick={() => track(actions.startPlayAllPlayback)}>
          start play all
        </button>
        <button type="button" onClick={actions.stop}>
          stop
        </button>
      </>
    );
  }

  const shufflePage = (ids: number[]) => ({
    error: false as const,
    data: { tracks: ids.map(rawTrack) },
  });

  const playAllPage = (ids: number[]) => ({
    error: false as const,
    data: {
      tracks: ids.map(rawTrack),
      total: ids.length,
      offset: 0,
      limit: BATCH_SIZE,
      has_more: false,
    },
  });

  const range = (from: number, count: number) =>
    Array.from({ length: count }, (_, index) => from + index);

  // Each call parks its promise here; the test resolves them in any order.
  function holdEveryRequest(mock: typeof getShuffleTracks | typeof getTracksPaginated) {
    const held: Held[] = [];
    vi.mocked(mock).mockImplementation(
      () =>
        new Promise(resolve => {
          held.push({ resolve: resolve });
        }) as never,
    );
    return held;
  }

  // Releases a held answer and waits, inside act, for the start it answers
  // (the latest one unless named) to finish: anything it rendered, toasted or
  // threw has happened by the time this resolves.
  const release = async (
    request: Held,
    response: unknown,
    start: Promise<void> | undefined = starts.at(-1),
  ) => {
    await act(async () => {
      request.resolve(response);
      await start;
    });
  };

  const renderHarness = () =>
    renderWithQueryClient(
      <AudioPlayerProvider>
        <PendingStartHarness />
      </AudioPlayerProvider>,
    );

  const click = (name: string) =>
    fireEvent.click(screen.getByRole("button", { name }));

  let infoSpy: ReturnType<typeof vi.spyOn>;

  beforeEach(async () => {
    stubMediaElement();
    errors.length = 0;
    starts.length = 0;
    const { toast } = await import("sonner");
    infoSpy = vi.spyOn(toast, "info");
  });

  const expectNoPlayer = () => {
    expect(screen.queryByText(/^Track \d+ of \d+$/)).toBeNull();
    expect(document.querySelector("audio")).toBeNull();
  };

  it.each([
    ["success", shufflePage(range(1, BATCH_SIZE))],
    ["empty", shufflePage([])],
    ["error", { error: true as const, message: "Shuffle failed", status: 500 }],
  ])("drops a shuffle %s that lands after Stop", async (_label, response) => {
    const held = holdEveryRequest(getShuffleTracks);
    renderHarness();

    click("start shuffle");
    await waitFor(() => expect(held).toHaveLength(1));
    click("stop");

    await release(held[0], response);

    expectNoPlayer();
    expect(infoSpy).not.toHaveBeenCalled();
    expect(errors).toEqual([]);
  });

  it.each([
    ["success", playAllPage(range(1, BATCH_SIZE))],
    ["empty", playAllPage([])],
    ["error", { error: true as const, message: "Tracks failed", status: 500 }],
  ])("drops a play-all %s that lands after Stop", async (_label, response) => {
    const held = holdEveryRequest(getTracksPaginated);
    renderHarness();

    click("start play all");
    await waitFor(() => expect(held).toHaveLength(1));
    click("stop");

    await release(held[0], response);

    expectNoPlayer();
    expect(infoSpy).not.toHaveBeenCalled();
    expect(errors).toEqual([]);
  });

  it.each([
    ["start shuffle", getShuffleTracks, shufflePage([]), "Nothing to shuffle"],
    ["start play all", getTracksPaginated, playAllPage([]), "Nothing to play"],
  ] as const)("says the library is empty for %s", async (button, request, page, title) => {
    const held = holdEveryRequest(request);
    renderHarness();

    click(button);
    await waitFor(() => expect(held).toHaveLength(1));
    await release(held[0], page);

    expect(infoSpy).toHaveBeenCalledExactlyOnceWith(title, {
      description: "Your library has no tracks yet.",
    });
    expectNoPlayer();
    expect(errors).toEqual([]);
  });

  // Shown minimized first, the mini player would flash under the dialog.
  it.each([
    ["start shuffle", getShuffleTracks, shufflePage(range(1, BATCH_SIZE))],
    ["start play all", getTracksPaginated, playAllPage(range(1, BATCH_SIZE))],
  ] as const)("opens the player in the commit that shows the first track of %s", async (button, request, page) => {
    const commits: string[] = [];
    function CommitProbe() {
      const { currentTrackId, isExpanded } = useAudioPlayerNowPlaying();
      useLayoutEffect(() => {
        commits.push(`${currentTrackId} ${isExpanded ? "expanded" : "minimized"}`);
      });
      return null;
    }
    const held = holdEveryRequest(request);
    renderWithQueryClient(
      <AudioPlayerProvider>
        <PendingStartHarness />
        <CommitProbe />
      </AudioPlayerProvider>,
    );

    click(button);
    await waitFor(() => expect(held).toHaveLength(1));
    await release(held[0], page);

    expect(commits).toEqual(["null minimized", "1 expanded"]);
  });

  // The route's catch owns the failure toast.
  it.each([
    ["start shuffle", getShuffleTracks, "Shuffle failed"],
    ["start play all", getTracksPaginated, "Tracks failed"],
  ] as const)("hands a failed first page to the caller of %s", async (button, request, message) => {
    const held = holdEveryRequest(request);
    renderHarness();

    click(button);
    await waitFor(() => expect(held).toHaveLength(1));
    await release(held[0], { error: true as const, message, status: 500 });

    expect(errors).toEqual([new Error(message)]);
    expectNoPlayer();
    expect(infoSpy).not.toHaveBeenCalled();
  });

  it("keeps the newer start when the older one lands last", async () => {
    const heldShuffle = holdEveryRequest(getShuffleTracks);
    const heldPlayAll = holdEveryRequest(getTracksPaginated);
    renderHarness();

    click("start shuffle");
    click("start play all");
    await waitFor(() => {
      expect(heldShuffle).toHaveLength(1);
      expect(heldPlayAll).toHaveLength(1);
    });

    await release(heldPlayAll[0], playAllPage(range(101, BATCH_SIZE)), starts[1]);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Song 101");

    await release(heldShuffle[0], shufflePage(range(1, BATCH_SIZE)), starts[0]);
    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Song 101");
  });

  // The tracks landed while the video page was still loading (a route's
  // pending screen): the page pauses the music and closes the full player.
  it("pauses and minimizes a start that landed before the video page mounted", async () => {
    function VideoPage() {
      useSuspendMusicPlayback();
      return null;
    }
    function Harness() {
      const [watching, setWatching] = useState(false);
      return (
        <>
          <PendingStartHarness />
          <button type="button" onClick={() => setWatching(true)}>
            watch
          </button>
          {watching && <VideoPage />}
        </>
      );
    }
    const held = holdEveryRequest(getShuffleTracks);
    const pause = vi.mocked(HTMLMediaElement.prototype.pause);
    renderWithQueryClient(
      <AudioPlayerProvider>
        <Harness />
      </AudioPlayerProvider>,
    );

    click("start shuffle");
    await waitFor(() => expect(held).toHaveLength(1));
    await release(held[0], shufflePage(range(1, BATCH_SIZE)));
    expect(screen.getByRole("dialog", { name: /^Now playing/ })).toBeInTheDocument();
    pause.mockClear();

    // The open dialog hides the harness from role queries.
    fireEvent.click(screen.getByText("watch"));

    expect(screen.queryByRole("dialog", { name: /^Now playing/ })).toBeNull();
    expect(pause).toHaveBeenCalled();
  });

  // The reader pressed Shuffle all and went straight to a movie.
  it.each([
    ["start shuffle", getShuffleTracks, shufflePage(range(1, BATCH_SIZE))],
    ["start play all", getTracksPaginated, playAllPage(range(1, BATCH_SIZE))],
  ] as const)("drops %s when a video page opens before the tracks arrive", async (button, request, page) => {
    function VideoPage() {
      useSuspendMusicPlayback();
      return null;
    }
    function Harness() {
      const [watching, setWatching] = useState(false);
      return (
        <>
          <PendingStartHarness />
          <button type="button" onClick={() => setWatching(true)}>
            watch
          </button>
          {watching && <VideoPage />}
        </>
      );
    }
    const held = holdEveryRequest(request);
    const play = vi.mocked(HTMLMediaElement.prototype.play);
    renderWithQueryClient(
      <AudioPlayerProvider>
        <Harness />
      </AudioPlayerProvider>,
    );

    click(button);
    await waitFor(() => expect(held).toHaveLength(1));
    click("watch");
    await release(held[0], page);

    expectNoPlayer();
    expect(play).not.toHaveBeenCalled();
    expect(errors).toEqual([]);
  });
});
