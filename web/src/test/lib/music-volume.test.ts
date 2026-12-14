import { afterEach, describe, expect, it, vi } from "vitest";
import {
  MUSIC_VOLUME_STORAGE_KEY,
  readMusicVolume,
  storeMusicVolume,
} from "@/lib/music-volume";

const DEFAULT = { volume: 1, muted: false };

afterEach(() => vi.restoreAllMocks());

describe("music volume", () => {
  it("reads back what was stored", () => {
    storeMusicVolume({ volume: 0.25, muted: true });

    expect(readMusicVolume()).toEqual({ volume: 0.25, muted: true });
  });

  it("starts at the element's default", () => {
    expect(readMusicVolume()).toEqual(DEFAULT);
  });

  it.each([
    ["not JSON", "loud"],
    ["not an object", "0.5"],
    ["null", "null"],
  ])("falls back to the default for a value that is %s", (_label, raw) => {
    window.localStorage.setItem(MUSIC_VOLUME_STORAGE_KEY, raw);

    expect(readMusicVolume()).toEqual(DEFAULT);
  });

  // The element throws on a volume outside 0–1.
  it.each([
    [{ volume: 1.5, muted: true }, { volume: 1, muted: true }],
    [{ volume: -0.1, muted: false }, { volume: 1, muted: false }],
    [{ volume: "0.5", muted: "yes" }, DEFAULT],
    [{ volume: 0, muted: true }, { volume: 0, muted: true }],
  ])("keeps only a valid level and mute from %j", (stored, expected) => {
    window.localStorage.setItem(MUSIC_VOLUME_STORAGE_KEY, JSON.stringify(stored));

    expect(readMusicVolume()).toEqual(expected);
  });

  it("works without storage", () => {
    vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("denied");
    });

    expect(() => storeMusicVolume({ volume: 0.5, muted: false })).not.toThrow();
    expect(readMusicVolume()).toEqual(DEFAULT);
  });
});
