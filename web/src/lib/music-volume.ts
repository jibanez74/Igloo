// The <audio> element unmounts on Stop, so it cannot keep the level itself.
// Per device, like the volume of the speakers it plays on.

export const MUSIC_VOLUME_STORAGE_KEY = "igloo-music-volume";

export type MusicVolume = { volume: number; muted: boolean };

const DEFAULT_MUSIC_VOLUME: MusicVolume = { volume: 1, muted: false };

// Storage may be unavailable (private mode) or hold anything; the element's
// default is the fallback.
export function readMusicVolume(): MusicVolume {
  try {
    const stored: unknown = JSON.parse(
      window.localStorage.getItem(MUSIC_VOLUME_STORAGE_KEY) ?? "null",
    );
    if (typeof stored !== "object" || stored === null) {
      return DEFAULT_MUSIC_VOLUME;
    }

    const { volume, muted } = stored as Record<string, unknown>;
    return {
      volume:
        typeof volume === "number" && volume >= 0 && volume <= 1
          ? volume
          : DEFAULT_MUSIC_VOLUME.volume,
      muted: typeof muted === "boolean" ? muted : DEFAULT_MUSIC_VOLUME.muted,
    };
  } catch {
    return DEFAULT_MUSIC_VOLUME;
  }
}

export function storeMusicVolume(level: MusicVolume) {
  try {
    window.localStorage.setItem(MUSIC_VOLUME_STORAGE_KEY, JSON.stringify(level));
  } catch {
    // Nothing to do: the level still holds until the next Stop.
  }
}
