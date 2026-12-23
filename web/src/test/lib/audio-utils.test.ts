import { describe, expect, it, vi } from "vitest";
import {
  dedupeById,
  PLAY_BLOCKED_EVENT,
  playMediaElement,
  resumeMediaElement,
  shuffleArray,
  toggleMediaPlayback,
  trackSource,
  unplayableTrackMessage,
} from "@/lib/audio-utils";
import { browserCapabilities } from "@/lib/browser-capabilities";
import { PLAYBACK_FAILED_MESSAGE } from "@/lib/constants";

function makeTracks(count: number) {
  return Array.from({ length: count }, (_, index) => ({ id: index + 1 }));
}

describe("playMediaElement", () => {
  it.each([
    ["the browser wants a press first", "NotAllowedError", 1],
    ["a newer load or a pause cut it short", "AbortError", 0],
    ["the source failed", "NotSupportedError", 0],
  ])("handles the rejection when %s", async (_name, name, blocked) => {
    const media = document.createElement("audio");
    vi.spyOn(media, "play").mockRejectedValue(new DOMException("", name));
    const onBlocked = vi.fn();
    media.addEventListener(PLAY_BLOCKED_EVENT, onBlocked);

    await expect(playMediaElement(media)).resolves.toBeUndefined();
    expect(media.play).toHaveBeenCalledOnce();
    expect(onBlocked).toHaveBeenCalledTimes(blocked);
  });

  it("ignores a missing element", async () => {
    await expect(playMediaElement(null)).resolves.toBeUndefined();
  });
});

function fakeMedia(state: Partial<Pick<HTMLMediaElement, "paused" | "error" | "networkState">>) {
  return {
    paused: true,
    error: null,
    networkState: HTMLMediaElement.NETWORK_IDLE,
    load: vi.fn(),
    play: vi.fn().mockResolvedValue(undefined),
    pause: vi.fn(),
    ...state,
  } as unknown as HTMLMediaElement;
}

describe("toggleMediaPlayback", () => {
  it("plays when paused and pauses when playing", () => {
    const media = fakeMedia({ paused: true });

    toggleMediaPlayback(media);
    expect(media.play).toHaveBeenCalledOnce();
    expect(media.load).not.toHaveBeenCalled();

    (media as unknown as { paused: boolean }).paused = false;
    toggleMediaPlayback(media);
    expect(media.pause).toHaveBeenCalledOnce();
  });

  // A failed load leaves `paused` false, so a plain toggle would only pause.
  it.each([
    ["a rejected source", { networkState: HTMLMediaElement.NETWORK_NO_SOURCE }],
    ["a media error", { error: { code: 2 } as MediaError }],
  ])("loads and plays again after %s", (_, state) => {
    const media = fakeMedia({ paused: false, ...state });

    toggleMediaPlayback(media);

    expect(media.pause).not.toHaveBeenCalled();
    expect(media.load).toHaveBeenCalledOnce();
    expect(media.play).toHaveBeenCalledOnce();
  });
});

describe("resumeMediaElement", () => {
  it("plays on without loading again when the load did not fail", () => {
    const media = fakeMedia({ paused: true });

    void resumeMediaElement(media);

    expect(media.load).not.toHaveBeenCalled();
    expect(media.play).toHaveBeenCalledOnce();
  });

  it("loads a rejected source again before playing", () => {
    const media = fakeMedia({
      paused: false,
      networkState: HTMLMediaElement.NETWORK_NO_SOURCE,
    });

    void resumeMediaElement(media);

    expect(media.load).toHaveBeenCalledOnce();
    expect(media.play).toHaveBeenCalledOnce();
    expect(vi.mocked(media.load).mock.invocationCallOrder[0]).toBeLessThan(
      vi.mocked(media.play).mock.invocationCallOrder[0],
    );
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

describe("trackSource", () => {
  const SOURCE = "/api/music/tracks/7/stream";

  it.each([
    ["AIFF as WAV where the browser has no AIFF", "audio/aiff", "", `${SOURCE}?format=wav`, "audio/wav"],
    ["AIFF as stored where it plays", "audio/aiff", "maybe", SOURCE, "audio/aiff"],
    ["any other type as stored", "audio/ogg", "", SOURCE, "audio/ogg"],
    ["a track without a type", "", "", SOURCE, undefined],
  ] as const)("asks for %s", (_name, mime_type, answer, src, type) => {
    vi.spyOn(browserCapabilities, "canPlay").mockReturnValue(answer);

    expect(trackSource({ id: 7, mime_type })).toEqual({ src, type });
  });
});

describe("unplayableTrackMessage", () => {
  const media = (answer: string) =>
    ({ canPlayType: vi.fn(() => answer) }) as unknown as HTMLMediaElement;

  it("names the format the browser cannot play", () => {
    expect(unplayableTrackMessage(media(""), "audio/ogg")).toBe(
      "OGG audio isn't supported in this browser.",
    );
    expect(unplayableTrackMessage(media(""), "audio/x-flac")).toBe(
      "FLAC audio isn't supported in this browser.",
    );
  });

  it("falls back to the generic failure for a playable or unknown type", () => {
    expect(unplayableTrackMessage(media("maybe"), "audio/flac")).toBe(
      PLAYBACK_FAILED_MESSAGE,
    );
    expect(unplayableTrackMessage(media(""), undefined)).toBe(
      PLAYBACK_FAILED_MESSAGE,
    );
  });
});
