import { describe, expect, it, vi } from "vitest";
import {
  dedupeById,
  playMediaElement,
  shuffleArray,
  toggleMediaPlayback,
} from "@/lib/audio-utils";

function makeTracks(count: number) {
  return Array.from({ length: count }, (_, index) => ({ id: index + 1 }));
}

describe("playMediaElement", () => {
  it("swallows the rejection when the browser blocks playback", async () => {
    const media = {
      play: vi.fn().mockRejectedValue(new Error("NotAllowedError")),
    } as unknown as HTMLMediaElement;

    await expect(playMediaElement(media)).resolves.toBeUndefined();
    expect(media.play).toHaveBeenCalledOnce();
  });

  it("ignores a missing element", async () => {
    await expect(playMediaElement(null)).resolves.toBeUndefined();
  });
});

describe("toggleMediaPlayback", () => {
  it("plays when paused and pauses when playing", () => {
    const media = {
      paused: true,
      play: vi.fn().mockResolvedValue(undefined),
      pause: vi.fn(),
    } as unknown as HTMLMediaElement;

    toggleMediaPlayback(media);
    expect(media.play).toHaveBeenCalledOnce();

    (media as unknown as { paused: boolean }).paused = false;
    toggleMediaPlayback(media);
    expect(media.pause).toHaveBeenCalledOnce();
  });
});

describe("dedupeById", () => {
  it("keeps the first occurrence of each id and preserves order", () => {
    const items = [{ id: 3 }, { id: 1 }, { id: 3 }, { id: 2 }, { id: 1 }];

    expect(dedupeById(items).map(item => item.id)).toEqual([3, 1, 2]);
  });

  it("returns an equal list when there is nothing to drop", () => {
    const items = [{ id: 1 }, { id: 2 }];

    expect(dedupeById(items)).toEqual(items);
  });
});

describe("shuffleArray", () => {
  it("returns a permutation of the input", () => {
    const input = makeTracks(50);

    const shuffled = shuffleArray(input);

    expect(shuffled).toHaveLength(input.length);
    expect([...shuffled].sort((a, b) => a.id - b.id)).toEqual(input);
  });

  it("does not mutate the input", () => {
    const input = makeTracks(20);
    const snapshot = [...input];

    shuffleArray(input);

    expect(input).toEqual(snapshot);
  });

  it("handles empty and single-element arrays", () => {
    expect(shuffleArray([])).toEqual([]);
    expect(shuffleArray([{ id: 1 }])).toEqual([{ id: 1 }]);
  });

  // Fisher-Yates walks i from the end down to 1 and swaps with a random j in
  // [0, i]. Forcing j to its maximum makes every swap a no-op, which pins the
  // draw range: an off-by-one that let j exceed i would throw the ordering off.
  it("leaves the order untouched when every draw picks the highest index", () => {
    vi
      .spyOn(Math, "random")
      .mockReturnValue(0.999999999999);
    const input = makeTracks(8);

    expect(shuffleArray(input)).toEqual(input);
  });

  // The mirror case: forcing j to 0 swaps each element into slot 0 in turn,
  // which rotates the array left by one. That only holds if j is drawn from
  // [0, i] inclusive of 0 and i counts down from length - 1.
  it("rotates left by one when every draw picks index zero", () => {
    vi.spyOn(Math, "random").mockReturnValue(0);

    expect(shuffleArray(makeTracks(4)).map(track => track.id)).toEqual([
      2, 3, 4, 1,
    ]);
  });
});
