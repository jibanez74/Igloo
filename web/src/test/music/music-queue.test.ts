import { describe, expect, it, vi } from "vitest";
import { createMusicQueue, type MusicQueueDeps } from "@/lib/music-queue";
import { albumTracksForQueue } from "@/lib/audio-utils";
import type { TrackListItemType } from "@/types/music";
import { albumTrack } from "../helpers/music";

const BATCH_SIZE = 10;
const DOWNLOADED = "/api/static/albums";

function rawTrack(
  id: number,
  display: {
    albumId?: number;
    albumTitle?: string | null;
    musician?: string;
    cover?: string | null;
  } = {},
): TrackListItemType {
  const { albumId = id, albumTitle = null, musician = "The Band", cover = null } =
    display;

  return {
    id,
    title: `Song ${id}`,
    duration: 100,
    codec: "flac",
    mime_type: "audio/flac",
    bit_rate: 900000,
    album_id: { Int64: albumId, Valid: true },
    album_title:
      albumTitle === null
        ? { String: "", Valid: false }
        : { String: albumTitle, Valid: true },
    album_cover:
      cover === null
        ? { String: "", Valid: false }
        : { String: cover, Valid: true },
    musician_id: { Int64: id, Valid: true },
    musician_name: { String: musician, Valid: true },
  };
}

// start() is null only for an empty list or a start track it does not hold.
function opened(queueId: number | null): number {
  if (queueId === null) throw new Error("the queue did not start");
  return queueId;
}

const range = (from: number, count: number) =>
  Array.from({ length: count }, (_, index) => from + index);

const songs = (from: number, count: number) =>
  range(from, count).map(id => rawTrack(id));

const shufflePage = (ids: number[]) => ({
  error: false as const,
  data: { tracks: ids.map(id => rawTrack(id)) },
});

const playAllPage = (ids: number[], total: number, offset = 0) => ({
  error: false as const,
  data: {
    tracks: ids.map(id => rawTrack(id)),
    total,
    offset,
    limit: BATCH_SIZE,
    has_more: offset + ids.length < total,
  },
});

const failure = (message: string) => ({
  error: true as const,
  message,
  status: 500,
});

function makeQueue() {
  const deps = {
    getShuffleTracks: vi.fn<MusicQueueDeps["getShuffleTracks"]>(),
    getTracksPaginated: vi.fn<MusicQueueDeps["getTracksPaginated"]>(),
    fetchAlbumCover: vi.fn<MusicQueueDeps["fetchAlbumCover"]>(),
  };
  const queue = createMusicQueue(deps);
  // The queue's events, one mock each.
  const onStart = vi.fn<(keptTrack: boolean) => void>();
  const onEmptyLibrary = vi.fn<(mode: "shuffle" | "playAll") => void>();
  const onLibraryExhausted = vi.fn<() => void>();
  const stopListening = queue.listen(event => {
    if (event.type === "start") onStart(event.keptTrack);
    else if (event.type === "empty-library") onEmptyLibrary(event.mode);
    else onLibraryExhausted();
  });
  // Lets every fetch that has an answer run its continuation.
  const settle = () => new Promise<void>(resolve => setTimeout(resolve, 0));
  const title = () => queue.getView().current?.track.title ?? null;

  return {
    queue,
    ...deps,
    onStart,
    onEmptyLibrary,
    onLibraryExhausted,
    stopListening,
    title,
    /** Steps to the end of the queue, returning each title it lands on. */
    titlesAhead: () => {
      const titles = [];
      while (queue.getView().hasNext) {
        queue.step(1);
        titles.push(title());
      }
      return titles;
    },
    settle,
    /** Steps forward one track at a time, letting refills land in between. */
    advanceTo: async (position: number) => {
      while (queue.getView().position < position) {
        const before = queue.getView().position;
        queue.step(1);
        await settle();
        expect(queue.getView().position).toBe(before + 1);
      }
    },
  };
}

type Held<T> = { resolve: (value: T) => void };

// Each call parks its promise here; the test answers them in any order.
function holdEveryCall<Args extends unknown[], T>(mock: {
  mockImplementation: (impl: (...args: Args) => Promise<T>) => unknown;
}) {
  const held: Held<T>[] = [];
  mock.mockImplementation(
    () =>
      new Promise<T>(resolve => {
        held.push({ resolve });
      }),
  );
  return held;
}

// Stands in for the server: it honours the exclusion list the client sends.
function shuffleLibrary(size: number): MusicQueueDeps["getShuffleTracks"] {
  return async (limit, excludeTrackIds = []) => {
    const excluded = new Set(excludeTrackIds);

    return shufflePage(
      range(1, size)
        .filter(id => !excluded.has(id))
        .slice(0, limit),
    );
  };
}

describe("an idle queue", () => {
  it("has no track, no position and nowhere to step", () => {
    const { queue } = makeQueue();

    queue.step(1);
    queue.step(-1);

    expect(queue.getView()).toEqual({
      current: null,
      position: 0,
      total: 0,
      hasPrevious: false,
      hasNext: false,
    });
  });
});

describe("a started queue", () => {
  it("opens on the chosen track and knows where it can step", () => {
    const { queue, title } = makeQueue();

    queue.start(songs(1, 3), { startTrackId: 2 });

    expect(title()).toBe("Song 2");
    expect(queue.getView()).toMatchObject({
      position: 2,
      total: 3,
      hasPrevious: true,
      hasNext: true,
    });

    queue.step(1);
    expect(queue.getView()).toMatchObject({ position: 3, hasNext: false });

    // The end of the queue is not a wrap-around.
    queue.step(1);
    expect(title()).toBe("Song 3");

    queue.step(-1);
    queue.step(-1);
    queue.step(-1);
    expect(queue.getView()).toMatchObject({ position: 1, hasPrevious: false });
  });

  it("shows each track's own cover, artist and album as the listener moves", () => {
    const { queue } = makeQueue();
    const basalt = rawTrack(2, { albumTitle: "Dark Record", musician: "Other Band" });
    const chalk = rawTrack(3, {
      albumTitle: "White Record",
      musician: "Third Band",
      cover: "/covers/white.jpg",
    });

    queue.start([basalt, chalk]);
    expect(queue.getView().current).toMatchObject({
      cover: null,
      albumTitle: "Dark Record",
      musician: "Other Band",
    });

    queue.step(1);
    expect(queue.getView().current).toMatchObject({
      cover: "/covers/white.jpg",
      albumTitle: "White Record",
      musician: "Third Band",
    });

    // Going back restores the missing cover instead of keeping the last one.
    queue.step(-1);
    expect(queue.getView().current?.cover).toBeNull();
  });

  it("clears the album title for a track without one", () => {
    const { queue } = makeQueue();

    queue.start([rawTrack(1, { albumTitle: "Stone Record" }), rawTrack(4)]);
    queue.step(1);

    expect(queue.getView().current?.albumTitle).toBe("");
  });

  // A mixed list can name a track twice; the queue plays and counts it once.
  it("plays a repeated track once, on its first place", () => {
    const { queue, title } = makeQueue();

    queue.start([rawTrack(1), rawTrack(2), rawTrack(1), rawTrack(3)], {
      startTrackId: 3,
    });

    expect(queue.getView()).toMatchObject({ position: 3, total: 3 });
    queue.step(-1);
    queue.step(-1);
    expect(title()).toBe("Song 1");
  });

  it("shuffles every track in once and opens on the first", () => {
    // Fisher-Yates with random pinned to 0 is a left rotation by one.
    vi.spyOn(Math, "random").mockReturnValue(0);
    const { queue, title } = makeQueue();

    queue.start([...songs(1, 4), rawTrack(2)], { shuffle: true });

    const order = [title()];
    while (queue.getView().hasNext) {
      queue.step(1);
      order.push(title());
    }
    expect(order).toEqual(["Song 2", "Song 3", "Song 4", "Song 1"]);
  });

  it("opens nothing for an empty list or a start track it does not hold", () => {
    const { queue, onStart, title } = makeQueue();
    const playing = opened(queue.start(songs(1, 2)));

    expect(queue.start([])).toBeNull();
    expect(queue.start([], { shuffle: true })).toBeNull();
    expect(queue.start(songs(5, 2), { startTrackId: 9 })).toBeNull();

    expect(queue.isLive(playing)).toBe(true);
    expect(title()).toBe("Song 1");
    expect(onStart).toHaveBeenCalledTimes(1);
  });

  // The player hands it to <source type> and names it when it cannot play.
  it("keeps each track's MIME type for the player", () => {
    const { queue } = makeQueue();

    queue.start(
      albumTracksForQueue([albumTrack(1, 1, "Song 1", 1)], { cover: null, title: "Stone Record", musician: null }),
    );
    expect(queue.getView().current?.track.mime_type).toBe("audio/flac");

    queue.start(songs(2, 1).map(song => ({ ...song, mime_type: "audio/aiff" })));
    expect(queue.getView().current?.track.mime_type).toBe("audio/aiff");
  });

  // An album's rows carry nothing of their own, so the album's info has to
  // carry across every track.
  it("shows the album's info for every track of an album", () => {
    const { queue } = makeQueue();
    const tracks = range(1, 2).map(id => albumTrack(id, 1, `Song ${id}`, id));
    const album = { cover: "/covers/stone.jpg", title: "Stone Record", musician: "The Band" };

    queue.start(albumTracksForQueue(tracks, album));
    queue.step(1);

    expect(queue.getView().current).toMatchObject({
      cover: "/covers/stone.jpg",
      albumTitle: "Stone Record",
      musician: "The Band",
    });
  });

  // The player's stream does not reload for the same track, so it has to be
  // told to rewind.
  it("says whether a start opens on the track already playing", () => {
    const { queue, onStart } = makeQueue();

    queue.start(songs(1, 3));
    queue.start(songs(1, 3));
    queue.start(songs(1, 3), { startTrackId: 2 });
    queue.stop();
    queue.start(songs(1, 3), { startTrackId: 2 });

    expect(onStart.mock.calls).toEqual([[false], [true], [false], [false]]);
  });

  // The player expands in the commit that shows the track, and rewinds before
  // the caller can pause: it hears of the start before start() returns.
  it("announces a start once the view shows it, before returning", () => {
    const { queue, onStart, title } = makeQueue();
    const seen: Array<string | null> = [];
    onStart.mockImplementation(() => {
      seen.push(title());
    });

    queue.start(songs(1, 3), { startTrackId: 2 });
    expect(seen).toEqual(["Song 2"]);

    // start() itself never awaits, so this is the same turn as the event.
    queue.start(songs(4, 1));
    expect(seen).toEqual(["Song 2", "Song 4"]);
  });

  it("stops telling a listener that left", () => {
    const { queue, onStart, stopListening } = makeQueue();

    stopListening();
    queue.start(songs(1, 3), { startTrackId: 2 });

    expect(onStart).not.toHaveBeenCalled();
  });

  // The id is what a playlist drain names its queue by. A subscriber that
  // starts another queue while hearing of this one must not swap it.
  it("returns its own id when a subscriber starts another queue meanwhile", () => {
    const { queue, title, onStart } = makeQueue();
    let replaced = false;
    queue.subscribe(() => {
      if (replaced) return;
      replaced = true;
      queue.start(songs(9, 1));
    });

    const first = opened(queue.start(songs(1, 2)));

    expect(queue.isLive(first)).toBe(false);
    expect(title()).toBe("Song 9");
    // Only the queue that is playing is announced.
    expect(onStart).toHaveBeenCalledTimes(1);
  });

  it("tells its subscribers about a change, and only about a change", () => {
    const { queue } = makeQueue();
    const listener = vi.fn();
    const unsubscribe = queue.subscribe(listener);

    queue.start(songs(1, 2));
    const started = queue.getView();
    expect(listener).toHaveBeenCalledTimes(1);
    expect(queue.getView()).toBe(started);

    queue.step(-1);
    expect(listener).toHaveBeenCalledTimes(1);
    expect(queue.getView()).toBe(started);

    queue.step(1);
    expect(listener).toHaveBeenCalledTimes(2);
    expect(queue.getView()).not.toBe(started);

    unsubscribe();
    queue.stop();
    expect(listener).toHaveBeenCalledTimes(2);
  });

  it("empties on Stop", () => {
    const { queue } = makeQueue();

    queue.start(songs(1, 3), { startTrackId: 2 });
    queue.stop();

    expect(queue.getView()).toMatchObject({
      current: null,
      position: 0,
      total: 0,
      hasPrevious: false,
      hasNext: false,
    });
  });
});

// How a caller that could not supply its whole list up front adds to a queue
// that is already playing: a playlist starts on the pages it has and drains
// the rest behind playback.
describe("extend", () => {
  it("appends to the queue it was given", () => {
    const { queue } = makeQueue();
    const queueId = opened(queue.start(songs(1, 2)));

    queue.extend(queueId, songs(3, 1));

    expect(queue.getView()).toMatchObject({ position: 1, total: 3 });
  });

  // A playlist drain outlives the queue that started it. A late batch must not
  // splice another playlist's tracks into what the listener plays now.
  it("drops a batch aimed at a queue the listener has already replaced", () => {
    const { queue, title } = makeQueue();
    const first = opened(queue.start(songs(1, 2)));
    queue.start(songs(9, 1));

    queue.extend(first, songs(3, 2));

    expect(queue.getView().total).toBe(1);
    expect(title()).toBe("Song 9");
  });

  it("skips tracks that are already queued", () => {
    const { queue } = makeQueue();
    const queueId = opened(queue.start(songs(1, 3)));

    queue.extend(queueId, songs(2, 3));
    expect(queue.getView().total).toBe(4);

    const unchanged = queue.getView();
    queue.extend(queueId, songs(1, 4));
    expect(queue.getView()).toBe(unchanged);
  });

  it("appends a track the batch repeats once", () => {
    const { queue } = makeQueue();
    const queueId = opened(queue.start(songs(1, 2)));

    queue.extend(queueId, [rawTrack(3), rawTrack(4), rawTrack(3)]);

    expect(queue.getView().total).toBe(4);
  });

  // A shuffled batch appended to a shuffled queue is not a shuffle of the whole
  // playlist, so the rest is reshuffled. The played part stays: moving it would
  // break the position and previous-track navigation.
  it("reshuffles only the tracks the listener has not reached yet", () => {
    // Fisher-Yates with random pinned to 0 is a left rotation by one.
    vi.spyOn(Math, "random").mockReturnValue(0);
    const { queue, title, titlesAhead } = makeQueue();
    const queueId = opened(queue.start(songs(1, 4)));
    queue.step(1);

    queue.extend(queueId, songs(5, 2), { reshuffleTail: true });

    expect(queue.getView()).toMatchObject({ position: 2, total: 6 });
    expect(title()).toBe("Song 2");

    // [3, 4, 5, 6] rotates to [4, 5, 6, 3].
    expect(titlesAhead()).toEqual(["Song 4", "Song 5", "Song 6", "Song 3"]);

    queue.step(-1);
    queue.step(-1);
    queue.step(-1);
    queue.step(-1);
    queue.step(-1);
    expect(title()).toBe("Song 1");
  });

  it("reshuffles everything after the first track while the first is playing", () => {
    vi.spyOn(Math, "random").mockReturnValue(0);
    const { queue, titlesAhead } = makeQueue();
    const queueId = opened(queue.start(songs(1, 3)));

    queue.extend(queueId, songs(4, 1), { reshuffleTail: true });

    // [2, 3, 4] rotates to [3, 4, 2].
    expect(titlesAhead()).toEqual(["Song 3", "Song 4", "Song 2"]);
  });

  it("appends in order when no reshuffle was asked for", () => {
    vi.spyOn(Math, "random").mockReturnValue(0);
    const { queue, titlesAhead } = makeQueue();
    const queueId = opened(queue.start(songs(1, 3)));

    queue.extend(queueId, songs(4, 1));

    expect(titlesAhead()).toEqual(["Song 2", "Song 3", "Song 4"]);
  });
});

// A caller still downloading tracks for a queue asks this between requests, so
// it has to turn false for every way the queue can end.
describe("isLive", () => {
  it("holds for the queue playing and ends when another one starts", () => {
    const { queue } = makeQueue();

    const first = opened(queue.start(songs(1, 1)));
    expect(queue.isLive(first)).toBe(true);

    const second = opened(queue.start(songs(2, 1)));
    expect(queue.isLive(first)).toBe(false);
    expect(queue.isLive(second)).toBe(true);
  });

  it("ends on Stop", () => {
    const { queue } = makeQueue();
    const queueId = opened(queue.start(songs(1, 1)));

    queue.stop();

    expect(queue.isLive(queueId)).toBe(false);
  });
});

// For a caller that must await before it can start a queue (an album card
// fetching its tracks).
describe("beginStart", () => {
  it("stays current until something else takes the player", async () => {
    const { queue, getShuffleTracks } = makeQueue();
    getShuffleTracks.mockResolvedValue(shufflePage([]));

    const untouched = queue.beginStart();
    expect(untouched()).toBe(true);

    const beforeStart = queue.beginStart();
    queue.start(songs(1, 1));
    expect(untouched()).toBe(false);
    expect(beforeStart()).toBe(false);

    const beforeStop = queue.beginStart();
    queue.stop();
    expect(beforeStop()).toBe(false);

    const beforeShuffleAll = queue.beginStart();
    await queue.startEndless("shuffle");
    expect(beforeShuffleAll()).toBe(false);

    const older = queue.beginStart();
    const newer = queue.beginStart();
    expect(older()).toBe(false);
    expect(newer()).toBe(true);
  });
});

describe("an endless shuffle queue", () => {
  it("opens on the first page without repeating a track the server sent twice", async () => {
    const { queue, getShuffleTracks, onStart } = makeQueue();
    getShuffleTracks.mockResolvedValue(shufflePage([1, 2, 1, 3]));

    await queue.startEndless("shuffle");

    expect(onStart).toHaveBeenCalledTimes(1);
    expect(queue.getView()).toMatchObject({ position: 1, total: 3 });
    // The opening fetch has nothing to exclude yet; three tracks are a short
    // runway, so the first refill follows at once.
    expect(getShuffleTracks.mock.calls).toEqual([[50], [50, [1, 2, 3]]]);
  });

  it("keeps the queue bounded and the position counting on across trims", async () => {
    const { queue, title, getShuffleTracks, advanceTo } = makeQueue();
    let nextId = 1;
    getShuffleTracks.mockImplementation(async () =>
      shufflePage(range((nextId += BATCH_SIZE) - BATCH_SIZE, BATCH_SIZE)),
    );

    await queue.startEndless("shuffle");
    // advanceTo checks every step: without the trimmed tracks added back in,
    // the position would jump backwards at the first trim.
    await advanceTo(120);

    expect(title()).toBe("Song 120");
    // Every track ever fetched stays in the total.
    expect(queue.getView().total).toBe(getShuffleTracks.mock.calls.length * BATCH_SIZE);

    // A refill excludes every id still queued: 50 played tracks, the playing
    // one and the runway, however long the listener has been going.
    const queuedAtLastRefill = getShuffleTracks.mock.calls.at(-1)?.[1] ?? [];
    expect(queuedAtLastRefill.length).toBeLessThanOrEqual(50 + 2 * BATCH_SIZE);

  });

  it("keeps exactly fifty played tracks to go back to when a batch is appended", async () => {
    const { queue, title, getShuffleTracks, settle } = makeQueue();
    getShuffleTracks.mockResolvedValueOnce(shufflePage(range(1, 70)));
    const held = holdEveryCall(getShuffleTracks);

    await queue.startEndless("shuffle");
    // 70 queued: the runway gets short at 62, with 61 tracks played.
    while (queue.getView().position < 62) queue.step(1);
    expect(held).toHaveLength(1);

    held[0].resolve(shufflePage(range(101, BATCH_SIZE)));
    await settle();
    expect(queue.getView()).toMatchObject({ position: 62, total: 80 });

    let stepsBack = 0;
    while (queue.getView().hasPrevious) {
      queue.step(-1);
      stepsBack += 1;
    }
    expect(stepsBack).toBe(50);
    expect(queue.getView().position).toBe(12);
    expect(title()).toBe("Song 12");
  });

  it("refills when fewer than ten tracks are left, one request at a time", async () => {
    const { queue, getShuffleTracks, settle } = makeQueue();
    getShuffleTracks.mockResolvedValueOnce(shufflePage(range(1, 12)));
    const held = holdEveryCall(getShuffleTracks);

    await queue.startEndless("shuffle");
    queue.step(1);
    queue.step(1);
    expect(held).toHaveLength(0);

    queue.step(1);
    expect(held).toHaveLength(1);

    queue.step(1);
    queue.step(1);
    expect(held).toHaveLength(1);

    held[0].resolve(shufflePage(range(101, BATCH_SIZE)));
    await settle();

    expect(queue.getView()).toMatchObject({ position: 6, total: 22 });
    expect(held).toHaveLength(1);
  });

  it("sends the queued track ids so a refill never repeats them", async () => {
    // Bigger than one page on purpose: a library that fits in the opening
    // fetch would pass without ever appending anything.
    const { queue, getShuffleTracks, advanceTo } = makeQueue();
    getShuffleTracks.mockImplementation(shuffleLibrary(80));

    await queue.startEndless("shuffle");
    // 50 queued: the runway only gets short at 42.
    await advanceTo(42);

    expect(getShuffleTracks).toHaveBeenCalledTimes(2);
    expect(getShuffleTracks.mock.calls[1][1]).toHaveLength(50);
    // The whole library: the 30 the opening page missed, and no repeats.
    expect(queue.getView().total).toBe(80);
  });

  // The server honours only the first 200 excluded ids.
  it("drops a track the server sends although it is already queued", async () => {
    const { queue, getShuffleTracks, advanceTo } = makeQueue();
    getShuffleTracks
      .mockResolvedValueOnce(shufflePage(range(1, BATCH_SIZE)))
      .mockResolvedValueOnce(shufflePage([3, 11, 7, 12]))
      .mockResolvedValue(shufflePage([]));

    await queue.startEndless("shuffle");
    await advanceTo(2);

    expect(queue.getView().total).toBe(12);
  });

  it("says so once when the library has nothing left, and stops asking", async () => {
    const { queue, getShuffleTracks, onLibraryExhausted, advanceTo } = makeQueue();
    getShuffleTracks.mockImplementation(shuffleLibrary(12));

    await queue.startEndless("shuffle");
    // 12 queued: the refill fires at 4 and the server has nothing new.
    await advanceTo(4);

    expect(onLibraryExhausted).toHaveBeenCalledTimes(1);
    const callsWhenExhausted = getShuffleTracks.mock.calls.length;

    await advanceTo(9);

    expect(onLibraryExhausted).toHaveBeenCalledTimes(1);
    expect(getShuffleTracks).toHaveBeenCalledTimes(callsWhenExhausted);
  });

  // The latch belongs to the queue, so starting over asks the server again.
  it("refills again when a new shuffle starts after the library ran out", async () => {
    const { queue, getShuffleTracks, onLibraryExhausted, advanceTo } = makeQueue();
    getShuffleTracks.mockImplementation(shuffleLibrary(12));

    await queue.startEndless("shuffle");
    await advanceTo(4);
    expect(onLibraryExhausted).toHaveBeenCalledTimes(1);
    const callsBeforeRestart = getShuffleTracks.mock.calls.length;

    await queue.startEndless("shuffle");
    await advanceTo(4);

    // The new queue's opening page and its own refill.
    expect(getShuffleTracks).toHaveBeenCalledTimes(callsBeforeRestart + 2);
  });

  it.each([
    ["an error", () => Promise.resolve(failure("Shuffle failed"))],
    ["a rejection", () => Promise.reject(new Error("offline"))],
  ])("keeps playing after %s and asks again on the next advance", async (_label, answer) => {
    const { queue, title, getShuffleTracks, onLibraryExhausted, settle } = makeQueue();
    getShuffleTracks
      .mockResolvedValueOnce(shufflePage(range(1, BATCH_SIZE)))
      .mockImplementationOnce(answer)
      .mockResolvedValue(shufflePage(range(101, BATCH_SIZE)));

    await queue.startEndless("shuffle");
    queue.step(1);
    await settle();

    // Not asked again at once: a server that is down is not hammered.
    expect(getShuffleTracks).toHaveBeenCalledTimes(2);
    expect(queue.getView()).toMatchObject({ position: 2, total: 10 });
    expect(onLibraryExhausted).not.toHaveBeenCalled();

    queue.step(1);
    await settle();

    expect(getShuffleTracks).toHaveBeenCalledTimes(3);
    expect(queue.getView()).toMatchObject({ position: 3, total: 20 });
    expect(title()).toBe("Song 3");
  });

  it("drops a refill that lands after another queue started", async () => {
    const { queue, title, getShuffleTracks, settle } = makeQueue();
    getShuffleTracks.mockResolvedValueOnce(shufflePage(range(1, BATCH_SIZE)));
    const held = holdEveryCall(getShuffleTracks);

    await queue.startEndless("shuffle");
    queue.step(1);
    expect(held).toHaveLength(1);

    queue.start(songs(201, 3));
    held[0].resolve(shufflePage(range(101, BATCH_SIZE)));
    await settle();

    expect(queue.getView()).toMatchObject({ position: 1, total: 3 });
    expect(title()).toBe("Song 201");
  });

  // The refill resumes a turn after its fetch checked the queue. A start or
  // Stop in that turn must not receive the old queue's tracks. Every turn up
  // to the append is tried, so the test does not depend on how many there are.
  describe.each([0, 1, 2, 3, 4])("%d turns after a refill is answered", turns => {
    it.each([
      ["a new start", (queue: ReturnType<typeof makeQueue>["queue"]) => void queue.start(songs(201, 1)), 1],
      ["Stop", (queue: ReturnType<typeof makeQueue>["queue"]) => queue.stop(), 0],
    ])("%s does not receive its tracks", async (_label, replace, total) => {
      const { queue, getShuffleTracks, settle } = makeQueue();
      getShuffleTracks.mockResolvedValueOnce(shufflePage(range(1, BATCH_SIZE)));
      const held = holdEveryCall(getShuffleTracks);

      await queue.startEndless("shuffle");
      queue.step(1);

      held[0].resolve(shufflePage(range(101, BATCH_SIZE)));
      for (let turn = 0; turn < turns; turn++) await Promise.resolve();
      // Past the append the batch belongs to the live queue and stays.
      const appended = queue.getView().total === 2 * BATCH_SIZE;
      if (!appended) replace(queue);
      await settle();

      expect(queue.getView().total).toBe(appended ? 2 * BATCH_SIZE : total);
    });
  });

  // A refill in flight when the listener starts a new shuffle belongs to the
  // old queue. Its empty answer used to mark the new queue exhausted, which
  // then never refilled and announced a false "whole library".
  it("does not take a stale refill's empty answer for the new queue's", async () => {
    const { queue, getShuffleTracks, onLibraryExhausted, settle, advanceTo } = makeQueue();
    const staleRefill: Held<ReturnType<typeof shufflePage>>[] = [];
    getShuffleTracks
      // Queue A opens with a refill's worth, so one advance refills it.
      .mockResolvedValueOnce(shufflePage(range(1, BATCH_SIZE)))
      .mockImplementationOnce(
        () =>
          new Promise(resolve => {
            staleRefill.push({ resolve });
          }),
      )
      // Queue B opens with 20 tracks; its own refills follow.
      .mockResolvedValueOnce(shufflePage(range(101, 20)))
      .mockResolvedValue(shufflePage(range(301, BATCH_SIZE)));

    await queue.startEndless("shuffle");
    queue.step(1);
    expect(staleRefill).toHaveLength(1);

    await queue.startEndless("shuffle");
    staleRefill[0].resolve(shufflePage([]));
    await settle();
    expect(onLibraryExhausted).not.toHaveBeenCalled();

    // 20 queued: the runway gets short at 12.
    await advanceTo(12);

    expect(getShuffleTracks).toHaveBeenCalledTimes(4);
    expect(queue.getView().total).toBe(30);
    expect(onLibraryExhausted).not.toHaveBeenCalled();
  });

  // The stale refill's request must not count as the new queue's own, and its
  // answer must not make the new queue's refill look finished.
  it("keeps the old queue's refill apart from the new queue's", async () => {
    const { queue, getShuffleTracks, settle } = makeQueue();
    getShuffleTracks.mockResolvedValueOnce(shufflePage(range(1, BATCH_SIZE)));
    const held = holdEveryCall(getShuffleTracks);

    await queue.startEndless("shuffle");
    queue.step(1);
    expect(held).toHaveLength(1);

    const second = queue.startEndless("shuffle");
    held[1].resolve(shufflePage(range(101, BATCH_SIZE)));
    await second;
    queue.step(1);
    expect(held).toHaveLength(3);

    held[0].resolve(shufflePage(range(201, BATCH_SIZE)));
    await settle();
    queue.step(1);

    expect(held).toHaveLength(3);
    expect(queue.getView().total).toBe(BATCH_SIZE);
  });
});

describe("an endless play-all queue", () => {
  const LIBRARY_SIZE = 1000;

  const libraryPage = (offset: number) =>
    playAllPage(range(offset + 1, BATCH_SIZE), LIBRARY_SIZE, offset);

  it("walks the library page by page from where the first one ended", async () => {
    const { queue, getTracksPaginated, advanceTo } = makeQueue();
    getTracksPaginated.mockImplementation(async (_limit, offset) =>
      libraryPage(offset),
    );

    await queue.startEndless("playAll");
    await advanceTo(13);

    expect(getTracksPaginated.mock.calls.map(([limit, offset]) => [limit, offset])).toEqual([
      [50, 0],
      [50, BATCH_SIZE],
      [50, 2 * BATCH_SIZE],
    ]);
    expect(queue.getView()).toMatchObject({ position: 13, total: 30 });
  });

  it("stops at the library's total", async () => {
    const { queue, getTracksPaginated, advanceTo } = makeQueue();
    getTracksPaginated.mockImplementation(async (_limit, offset) =>
      playAllPage(range(offset + 1, BATCH_SIZE), 2 * BATCH_SIZE, offset),
    );

    await queue.startEndless("playAll");
    await advanceTo(20);

    expect(getTracksPaginated).toHaveBeenCalledTimes(2);
    expect(queue.getView()).toMatchObject({ total: 20, hasNext: false });
  });

  // A refill that resolves after the listener restarted Play all used to add
  // its page on top of the new queue's cursor, skipping a page of the library
  // for the rest of the session.
  it("does not move the cursor for a page that belongs to a replaced queue", async () => {
    const { queue, getTracksPaginated, settle } = makeQueue();
    const orphaned: Held<ReturnType<typeof libraryPage>>[] = [];
    getTracksPaginated.mockImplementation((_limit, offset) => {
      // Hold only the first refill, the one the restart orphans.
      if (offset === BATCH_SIZE && orphaned.length === 0) {
        return new Promise(resolve => {
          orphaned.push({ resolve });
        });
      }

      return Promise.resolve(libraryPage(offset));
    });

    await queue.startEndless("playAll");
    queue.step(1);
    expect(orphaned).toHaveLength(1);

    // The restart reads the library from the top again.
    await queue.startEndless("playAll");
    orphaned[0].resolve(libraryPage(BATCH_SIZE));
    await settle();
    expect(queue.getView().total).toBe(BATCH_SIZE);

    queue.step(1);
    await settle();

    expect(getTracksPaginated.mock.calls.at(-1)?.[1]).toBe(BATCH_SIZE);
    expect(queue.getView().total).toBe(2 * BATCH_SIZE);
  });

  // An empty page below the reported total means the library shrank. Asking
  // for the same hole on every advance is what the shuffle latch prevents too.
  it("stops asking once a page comes back empty", async () => {
    const { queue, getTracksPaginated, advanceTo } = makeQueue();
    getTracksPaginated.mockImplementation(async (_limit, offset) =>
      offset === 0
        ? libraryPage(0)
        : playAllPage([], LIBRARY_SIZE, offset),
    );

    await queue.startEndless("playAll");
    await advanceTo(2);
    expect(getTracksPaginated).toHaveBeenCalledTimes(2);

    await advanceTo(6);

    expect(getTracksPaginated).toHaveBeenCalledTimes(2);
  });

  it("asks for the same page again after a failed refill", async () => {
    const { queue, getTracksPaginated, advanceTo } = makeQueue();
    getTracksPaginated
      .mockResolvedValueOnce(libraryPage(0))
      .mockResolvedValueOnce(failure("Tracks failed"))
      .mockImplementation(async (_limit, offset) => libraryPage(offset));

    await queue.startEndless("playAll");
    await advanceTo(3);

    expect(getTracksPaginated.mock.calls.map(call => call[1])).toEqual([
      0,
      BATCH_SIZE,
      BATCH_SIZE,
    ]);
    expect(queue.getView().total).toBe(2 * BATCH_SIZE);
  });

  // A scan adding a track that sorts before the cursor shifts every offset, so
  // the next page starts with the track the last one ended on. Queued twice in
  // a row, its stream URL does not change and the player sits at its end.
  it("drops a track the next page repeats because the library grew", async () => {
    const { queue, getTracksPaginated, advanceTo, titlesAhead } = makeQueue();
    getTracksPaginated
      .mockResolvedValueOnce(libraryPage(0))
      .mockResolvedValueOnce(
        playAllPage(range(BATCH_SIZE, BATCH_SIZE), LIBRARY_SIZE, BATCH_SIZE),
      );

    await queue.startEndless("playAll");
    await advanceTo(2);

    expect(queue.getView().total).toBe(2 * BATCH_SIZE - 1);
    expect(titlesAhead()).toEqual(
      range(3, 2 * BATCH_SIZE - 3).map(id => `Song ${id}`),
    );
  });

  // Fifty tracks added behind the cursor make the next page nothing but
  // repeats. A listener on the last track has nowhere to step, so nothing
  // would ask again: the refill goes on to the page after.
  it("passes over a page that only repeats queued tracks", async () => {
    const { queue, getTracksPaginated, advanceTo } = makeQueue();
    getTracksPaginated
      .mockResolvedValueOnce(libraryPage(0))
      .mockResolvedValueOnce(
        playAllPage(range(1, BATCH_SIZE), LIBRARY_SIZE, BATCH_SIZE),
      )
      .mockResolvedValueOnce(libraryPage(BATCH_SIZE));

    await queue.startEndless("playAll");
    await advanceTo(2);

    expect(getTracksPaginated.mock.calls.map(call => call[1])).toEqual([
      0,
      BATCH_SIZE,
      2 * BATCH_SIZE,
    ]);
    expect(queue.getView().total).toBe(2 * BATCH_SIZE);
  });

  // The total the queue opened with is a count from before it started.
  it("walks on past its first total when the library has grown", async () => {
    const { queue, getTracksPaginated, advanceTo } = makeQueue();
    getTracksPaginated
      .mockResolvedValueOnce(playAllPage(range(1, BATCH_SIZE), 2 * BATCH_SIZE, 0))
      .mockImplementation(async (_limit, offset) =>
        playAllPage(range(offset + 1, BATCH_SIZE), 3 * BATCH_SIZE, offset),
      );

    await queue.startEndless("playAll");
    await advanceTo(2 * BATCH_SIZE);

    expect(getTracksPaginated.mock.calls.map(call => call[1])).toEqual([
      0,
      BATCH_SIZE,
      2 * BATCH_SIZE,
    ]);
    expect(queue.getView().total).toBe(3 * BATCH_SIZE);
  });
});

// A row of the Tracks tab starts on the pages the list has loaded, which are
// the head of what Play all walks.
describe("a queue started from a row of the library's track list", () => {
  const LIBRARY_SIZE = 1000;

  const libraryPage = (offset: number) =>
    playAllPage(range(offset + 1, BATCH_SIZE), LIBRARY_SIZE, offset);

  it("goes on through the library from where the loaded tracks end", async () => {
    const { queue, getTracksPaginated, advanceTo, title } = makeQueue();
    getTracksPaginated.mockImplementation(async (_limit, offset) =>
      libraryPage(offset),
    );

    queue.start(songs(1, 2 * BATCH_SIZE), {
      startTrackId: 15,
      libraryTotal: LIBRARY_SIZE,
    });
    expect(title()).toBe("Song 15");
    await advanceTo(2 * BATCH_SIZE + 3);

    expect(getTracksPaginated.mock.calls.map(([limit, offset]) => [limit, offset])).toEqual([
      [50, 2 * BATCH_SIZE],
      [50, 3 * BATCH_SIZE],
    ]);
    expect(title()).toBe(`Song ${2 * BATCH_SIZE + 3}`);
    expect(queue.getView()).toMatchObject({ total: 4 * BATCH_SIZE });
  });

  it("asks for nothing when the list already holds the whole library", async () => {
    const { queue, getTracksPaginated, advanceTo } = makeQueue();

    queue.start(songs(1, BATCH_SIZE), {
      startTrackId: 5,
      libraryTotal: BATCH_SIZE,
    });
    await advanceTo(BATCH_SIZE);

    expect(getTracksPaginated).not.toHaveBeenCalled();
    expect(queue.getView()).toMatchObject({ total: BATCH_SIZE, hasNext: false });
  });

  it("stays a fixed queue without a library total", async () => {
    const { queue, getTracksPaginated, advanceTo } = makeQueue();

    queue.start(songs(1, BATCH_SIZE), { startTrackId: 5 });
    await advanceTo(BATCH_SIZE);

    expect(getTracksPaginated).not.toHaveBeenCalled();
  });
});

// Shuffle all and Play all await their first page before any queue exists, so
// the queue's identity cannot fence them. A page that lands after the listener
// pressed Stop, signed out (which stops the player) or started something newer
// must not bring the player back, announce anything or reach the caller's
// catch.
describe("a pending Shuffle all / Play all", () => {
  it.each([
    ["success", shufflePage(range(1, BATCH_SIZE))],
    ["empty", shufflePage([])],
    ["error", failure("Shuffle failed")],
  ])("drops a shuffle %s that lands after Stop", async (_label, response) => {
    const { queue, getShuffleTracks, onStart, onEmptyLibrary } = makeQueue();
    const held = holdEveryCall(getShuffleTracks);

    const start = queue.startEndless("shuffle");
    queue.stop();
    held[0].resolve(response);

    await expect(start).resolves.toBeUndefined();
    expect(queue.getView().current).toBeNull();
    expect(onStart).not.toHaveBeenCalled();
    expect(onEmptyLibrary).not.toHaveBeenCalled();
  });

  it.each([
    ["success", playAllPage(range(1, BATCH_SIZE), BATCH_SIZE)],
    ["empty", playAllPage([], 0)],
    ["error", failure("Tracks failed")],
  ])("drops a play-all %s that lands after Stop", async (_label, response) => {
    const { queue, getTracksPaginated, onStart, onEmptyLibrary } = makeQueue();
    const held = holdEveryCall(getTracksPaginated);

    const start = queue.startEndless("playAll");
    queue.stop();
    held[0].resolve(response);

    await expect(start).resolves.toBeUndefined();
    expect(queue.getView().current).toBeNull();
    expect(onStart).not.toHaveBeenCalled();
    expect(onEmptyLibrary).not.toHaveBeenCalled();
  });

  it("keeps the newer start when the older one lands last", async () => {
    const { queue, title, getShuffleTracks, getTracksPaginated, onStart } = makeQueue();
    const heldShuffle = holdEveryCall(getShuffleTracks);
    const heldPlayAll = holdEveryCall(getTracksPaginated);

    const shuffle = queue.startEndless("shuffle");
    const playAll = queue.startEndless("playAll");

    heldPlayAll[0].resolve(playAllPage(range(101, BATCH_SIZE), BATCH_SIZE));
    await playAll;
    expect(title()).toBe("Song 101");

    heldShuffle[0].resolve(shufflePage(range(1, BATCH_SIZE)));
    await shuffle;
    expect(title()).toBe("Song 101");
    expect(onStart).toHaveBeenCalledTimes(1);
  });

  it("drops the older start when it lands first", async () => {
    const { queue, title, getShuffleTracks } = makeQueue();
    const held = holdEveryCall(getShuffleTracks);

    const older = queue.startEndless("shuffle");
    const newer = queue.startEndless("shuffle");

    held[0].resolve(shufflePage(range(1, BATCH_SIZE)));
    await older;
    expect(queue.getView().current).toBeNull();

    held[1].resolve(shufflePage(range(201, BATCH_SIZE)));
    await newer;
    expect(title()).toBe("Song 201");
  });

  it("loses to a queue the listener started meanwhile", async () => {
    const { queue, title, getShuffleTracks } = makeQueue();
    const held = holdEveryCall(getShuffleTracks);

    const start = queue.startEndless("shuffle");
    queue.start(songs(301, 2));
    held[0].resolve(shufflePage(range(1, BATCH_SIZE)));
    await start;

    expect(title()).toBe("Song 301");
  });

  it("says the library is empty and leaves the playing queue alone", async () => {
    const { queue, title, getShuffleTracks, getTracksPaginated, onEmptyLibrary } = makeQueue();
    getShuffleTracks.mockResolvedValue(shufflePage([]));
    getTracksPaginated.mockResolvedValue(playAllPage([], 0));
    const playing = opened(queue.start(songs(1, 2)));

    await queue.startEndless("shuffle");
    await queue.startEndless("playAll");

    expect(onEmptyLibrary.mock.calls).toEqual([["shuffle"], ["playAll"]]);
    expect(queue.isLive(playing)).toBe(true);
    expect(title()).toBe("Song 1");
  });

  // apiRequest resolves an error envelope, so the queue throws for the caller's
  // catch; the playing queue stays.
  it.each([
    ["shuffle", "Shuffle failed", "Shuffle failed"],
    ["shuffle", "", "Failed to fetch shuffle tracks"],
    ["playAll", "Tracks failed", "Tracks failed"],
    ["playAll", "", "Failed to fetch tracks"],
  ] as const)("rejects a %s whose first page fails (%j)", async (mode, message, thrown) => {
    const { queue, title, getShuffleTracks, getTracksPaginated } = makeQueue();
    getShuffleTracks.mockResolvedValue(failure(message));
    getTracksPaginated.mockResolvedValue(failure(message));
    queue.start(songs(1, 2));

    await expect(queue.startEndless(mode)).rejects.toThrow(thrown);

    expect(title()).toBe("Song 1");
  });

  it("says when the first page opens on the track already playing", async () => {
    const { queue, getShuffleTracks, onStart } = makeQueue();
    getShuffleTracks.mockResolvedValue(shufflePage([5, 6, 7]));
    queue.start(songs(5, 1));

    await queue.startEndless("shuffle");

    expect(onStart).toHaveBeenLastCalledWith(true);
  });
});

// Turning image downloads off removes the server's copies, whose URLs the
// queue holds outside the query cache.
describe("refreshArtwork", () => {
  const stoneCover = `${DOWNLOADED}/a1/stone_record_cover.jpg?v=1`;
  const whiteCover = `${DOWNLOADED}/a2/white_record_cover.jpg?v=2`;
  const remoteCover = "https://i.scdn.co/image/album-3";

  const mixedQueue = () => [
    rawTrack(1, { albumId: 1, cover: stoneCover }),
    rawTrack(2, { albumId: 2, cover: whiteCover }),
    rawTrack(3, { albumId: 3, cover: remoteCover }),
    rawTrack(4, { albumId: 1, cover: stoneCover }),
    rawTrack(5, { albumId: 5 }),
  ];

  const covers = (queue: ReturnType<typeof makeQueue>["queue"]) => {
    const seen = [queue.getView().current?.cover];
    while (queue.getView().hasNext) {
      queue.step(1);
      seen.push(queue.getView().current?.cover);
    }
    return seen;
  };

  it("replaces each downloaded cover with its album's current one, playing track first", async () => {
    const { queue, title, fetchAlbumCover } = makeQueue();
    fetchAlbumCover.mockImplementation(async albumId => `https://i.scdn.co/image/album-${albumId}`);
    queue.start(mixedQueue(), { startTrackId: 2 });

    await queue.refreshArtwork();

    // One lookup per downloaded cover; remote and missing covers are not asked.
    expect(fetchAlbumCover.mock.calls).toEqual([[2], [1]]);
    expect(title()).toBe("Song 2");
    queue.step(-1);
    expect(covers(queue)).toEqual([
      "https://i.scdn.co/image/album-1",
      "https://i.scdn.co/image/album-2",
      remoteCover,
      "https://i.scdn.co/image/album-1",
      null,
    ]);
  });

  // The provider re-renders on every publication; a later track's cover is
  // read when that track comes up.
  it("tells its subscribers only when the playing track's cover changed", async () => {
    const { queue, fetchAlbumCover } = makeQueue();
    fetchAlbumCover.mockImplementation(async albumId =>
      albumId === 1 ? stoneCover : "https://i.scdn.co/image/album-2",
    );
    queue.start(mixedQueue());
    const listener = vi.fn();
    queue.subscribe(listener);

    // Album 1 answers with the cover the queue already holds; album 2 is not
    // playing.
    await queue.refreshArtwork();
    expect(listener).not.toHaveBeenCalled();

    queue.step(1);
    expect(queue.getView().current?.cover).toBe("https://i.scdn.co/image/album-2");

    fetchAlbumCover.mockResolvedValue("https://i.scdn.co/image/album-1");
    queue.step(-1);
    listener.mockClear();
    await queue.refreshArtwork();
    expect(listener).toHaveBeenCalledTimes(1);
    expect(queue.getView().current?.cover).toBe("https://i.scdn.co/image/album-1");
  });

  it("replaces an album queue's shared cover on every track", async () => {
    const { queue, fetchAlbumCover } = makeQueue();
    fetchAlbumCover.mockResolvedValue(null);
    const tracks = range(1, 3).map(id => albumTrack(id, 9, `Song ${id}`, id));
    queue.start(
      albumTracksForQueue(tracks, { cover: stoneCover, title: "Stone Record", musician: "The Band" }),
    );

    await queue.refreshArtwork();

    expect(fetchAlbumCover).toHaveBeenCalledExactlyOnceWith(9);
    expect(covers(queue)).toEqual([null, null, null]);
  });

  it("keeps a cover whose lookup failed and goes on to the next", async () => {
    const { queue, fetchAlbumCover } = makeQueue();
    fetchAlbumCover.mockImplementation(async albumId =>
      albumId === 1 ? undefined : "https://i.scdn.co/image/album-2",
    );
    queue.start(mixedQueue());

    await queue.refreshArtwork();

    expect(covers(queue).slice(0, 2)).toEqual([
      stoneCover,
      "https://i.scdn.co/image/album-2",
    ]);
  });

  it("stops when another queue started during a lookup", async () => {
    const { queue, fetchAlbumCover } = makeQueue();
    const held = holdEveryCall(fetchAlbumCover);
    queue.start(mixedQueue());

    const refresh = queue.refreshArtwork();
    queue.start([rawTrack(8, { albumId: 1, cover: stoneCover })]);
    held[0].resolve("https://i.scdn.co/image/album-1");
    await refresh;

    expect(held).toHaveLength(1);
    expect(queue.getView().current?.cover).toBe(stoneCover);
  });

  it("covers a track appended while a lookup was out", async () => {
    const { queue, fetchAlbumCover } = makeQueue();
    const held = holdEveryCall(fetchAlbumCover);
    const queueId = opened(
      queue.start([rawTrack(1, { albumId: 1, cover: stoneCover })]),
    );

    const refresh = queue.refreshArtwork();
    queue.extend(queueId, [rawTrack(4, { albumId: 1, cover: stoneCover })]);
    held[0].resolve("https://i.scdn.co/image/album-1");
    await refresh;

    expect(covers(queue)).toEqual([
      "https://i.scdn.co/image/album-1",
      "https://i.scdn.co/image/album-1",
    ]);
  });
});

// The last loaded track can end before the rest arrives: a playlist still
// downloading its pages, or a refill that is slow or failed.
describe("a queue whose last track ended", () => {
  it("plays on to the first track the next append adds", () => {
    const { queue, title } = makeQueue();
    const queueId = opened(queue.start(songs(1, 2)));
    queue.step(1);

    queue.waitForNext();
    queue.extend(queueId, songs(3, 2));

    expect(title()).toBe("Song 3");
    expect(queue.getView()).toMatchObject({ position: 3, total: 4 });
  });

  it("plays on into a reshuffled tail, from its first track", () => {
    vi.spyOn(Math, "random").mockReturnValue(0);
    const { queue, title } = makeQueue();
    const queueId = opened(queue.start(songs(1, 2)));
    queue.step(1);

    queue.waitForNext();
    queue.extend(queueId, songs(3, 2), { reshuffleTail: true });

    // [3, 4] rotates to [4, 3].
    expect(title()).toBe("Song 4");
    expect(queue.getView().position).toBe(3);
  });

  it("does not wait while tracks are still ahead", () => {
    const { queue, title } = makeQueue();
    const queueId = opened(queue.start(songs(1, 2)));

    queue.waitForNext();
    queue.extend(queueId, songs(3, 1));

    expect(title()).toBe("Song 1");
  });

  it.each([
    ["the listener plays the ended track again", (queue: ReturnType<typeof makeQueue>["queue"]) => queue.stopWaiting()],
    ["the listener steps back", (queue: ReturnType<typeof makeQueue>["queue"]) => queue.step(-1)],
    ["a video page takes the player", (queue: ReturnType<typeof makeQueue>["queue"]) => queue.cancelPendingStart()],
  ])("stays put when %s", (_label, moveOn) => {
    const { queue } = makeQueue();
    const queueId = opened(queue.start(songs(1, 2)));
    queue.step(1);
    queue.waitForNext();

    moveOn(queue);
    const before = queue.getView().current;
    queue.extend(queueId, songs(3, 2));

    expect(queue.getView().current).toBe(before);
    expect(queue.getView().total).toBe(4);
  });

  it("ends the wait with the queue: a new one does not jump ahead", () => {
    const { queue, title } = makeQueue();
    const first = opened(queue.start(songs(1, 1)));
    queue.waitForNext();

    const second = opened(queue.start(songs(5, 1)));
    queue.extend(first, songs(2, 1));
    queue.extend(second, songs(6, 1));

    expect(title()).toBe("Song 5");
  });

  it("asks again for a refill that failed, and plays on when it lands", async () => {
    const { queue, title, getShuffleTracks, advanceTo, settle } = makeQueue();
    getShuffleTracks
      .mockResolvedValueOnce(shufflePage(range(1, BATCH_SIZE)))
      .mockResolvedValue(failure("Shuffle failed"));

    await queue.startEndless("shuffle");
    await advanceTo(BATCH_SIZE);
    const failedCalls = getShuffleTracks.mock.calls.length;
    expect(failedCalls).toBeGreaterThan(1);

    getShuffleTracks.mockResolvedValue(shufflePage(range(101, BATCH_SIZE)));
    queue.waitForNext();
    await settle();

    expect(getShuffleTracks).toHaveBeenCalledTimes(failedCalls + 1);
    expect(title()).toBe("Song 101");
    expect(queue.getView().position).toBe(BATCH_SIZE + 1);
  });

  it("waits on a refill already in flight instead of asking twice", async () => {
    const { queue, title, getShuffleTracks, settle } = makeQueue();
    getShuffleTracks.mockResolvedValueOnce(shufflePage(range(1, 2)));
    const held = holdEveryCall(getShuffleTracks);

    await queue.startEndless("shuffle");
    queue.step(1);
    expect(held).toHaveLength(1);

    queue.waitForNext();
    expect(held).toHaveLength(1);

    held[0].resolve(shufflePage(range(101, BATCH_SIZE)));
    await settle();

    expect(title()).toBe("Song 101");
  });

  it("does not ask an exhausted library again", async () => {
    const { queue, getShuffleTracks, onLibraryExhausted, advanceTo, settle } = makeQueue();
    getShuffleTracks.mockImplementation(shuffleLibrary(12));

    await queue.startEndless("shuffle");
    await advanceTo(12);
    const calls = getShuffleTracks.mock.calls.length;

    queue.waitForNext();
    await settle();

    expect(getShuffleTracks).toHaveBeenCalledTimes(calls);
    expect(onLibraryExhausted).toHaveBeenCalledTimes(1);
  });
});

// A video page pauses the music when it opens; a start still waiting for its
// tracks must not bring it back over the video.
describe("cancelPendingStart", () => {
  it("drops a Shuffle all still waiting for its first page", async () => {
    const { queue, getShuffleTracks, onStart } = makeQueue();
    const held = holdEveryCall(getShuffleTracks);

    const start = queue.startEndless("shuffle");
    queue.cancelPendingStart();
    held[0].resolve(shufflePage(range(1, BATCH_SIZE)));

    await expect(start).resolves.toBeUndefined();
    expect(queue.getView().current).toBeNull();
    expect(onStart).not.toHaveBeenCalled();
  });

  it("turns a caller's own pending start stale and leaves the playing queue alone", () => {
    const { queue, title } = makeQueue();
    const queueId = opened(queue.start(songs(1, 2)));
    const isCurrent = queue.beginStart();

    queue.cancelPendingStart();

    expect(isCurrent()).toBe(false);
    expect(queue.isLive(queueId)).toBe(true);
    expect(title()).toBe("Song 1");
  });
});
