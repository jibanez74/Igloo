// Per device, not on the server: a profile right on a TV is wrong on a phone.
// Scoped per user too, since a browser profile can be shared.

import {
  DOWNLOAD_SPEED_MAX_MBPS,
  LANGUAGE_CODE_PATTERN,
  STREAM_MODES,
  SUBTITLE_OFF_VALUE,
} from "./constants";
import type { DevicePlaybackPreferences } from "@/types/playback";

// device-playback-preferences.test.ts pins the format.
export const PLAYBACK_PREFERENCES_STORAGE_PREFIX = "igloo-playback-prefs:";

export const DEFAULT_DEVICE_PLAYBACK_PREFERENCES: DevicePlaybackPreferences = {
  preferredProfile: null,
  downloadMbps: null,
  preferredAudioLanguage: null,
  preferredSubtitleLanguage: null,
};

// The profiles a client may pick as a default, mirroring the server's catalog:
// transcode profiles only, so neither "direct" nor "remux" can be stored here.
// Module scope: runs once at import over a handful of constant entries.
// react-doctor-disable-next-line react-doctor/js-combine-iterations
const SELECTABLE_PROFILE_IDS: readonly string[] = STREAM_MODES.filter(
  mode => mode.type === "transcode",
).map(mode => mode.id);

export function storageKeyForUser(userId: number): string {
  return `${PLAYBACK_PREFERENCES_STORAGE_PREFIX}${userId}`;
}

function browserLocalStorage(): Storage | null {
  try {
    if (typeof window === "undefined") return null;
    return window.localStorage;
  } catch {
    return null;
  }
}

function sanitizeProfile(value: unknown): string | null {
  return typeof value === "string" && SELECTABLE_PROFILE_IDS.includes(value)
    ? value
    : null;
}

function sanitizeDownloadMbps(value: unknown): number | null {
  return typeof value === "number" &&
    Number.isFinite(value) &&
    value > 0 &&
    value < DOWNLOAD_SPEED_MAX_MBPS
    ? value
    : null;
}

function sanitizeAudioLanguage(value: unknown): string | null {
  return typeof value === "string" &&
    value !== SUBTITLE_OFF_VALUE &&
    LANGUAGE_CODE_PATTERN.test(value)
    ? value
    : null;
}

function sanitizeSubtitleLanguage(value: unknown): string | null {
  if (value === SUBTITLE_OFF_VALUE) return SUBTITLE_OFF_VALUE;
  return typeof value === "string" && LANGUAGE_CODE_PATTERN.test(value)
    ? value
    : null;
}

// localStorage is user-writable and the server no longer validates these.
function sanitize(raw: unknown): DevicePlaybackPreferences {
  if (typeof raw !== "object" || raw === null || Array.isArray(raw)) {
    return DEFAULT_DEVICE_PLAYBACK_PREFERENCES;
  }

  const value = raw as Record<string, unknown>;
  return {
    preferredProfile: sanitizeProfile(value.preferredProfile),
    downloadMbps: sanitizeDownloadMbps(value.downloadMbps),
    preferredAudioLanguage: sanitizeAudioLanguage(value.preferredAudioLanguage),
    preferredSubtitleLanguage: sanitizeSubtitleLanguage(
      value.preferredSubtitleLanguage,
    ),
  };
}

function read(userId: number): DevicePlaybackPreferences {
  const storage = browserLocalStorage();
  if (!storage) return DEFAULT_DEVICE_PLAYBACK_PREFERENCES;

  try {
    const stored = storage.getItem(storageKeyForUser(userId));
    if (stored === null) return DEFAULT_DEVICE_PLAYBACK_PREFERENCES;
    return sanitize(JSON.parse(stored));
  } catch {
    return DEFAULT_DEVICE_PLAYBACK_PREFERENCES;
  }
}

// useSyncExternalStore compares by reference: re-parsing on every read would
// loop forever.
const snapshots = new Map<number, DevicePlaybackPreferences>();
const listeners = new Set<() => void>();

// Writes that never reached localStorage (private mode, quota): later patches
// merge against the snapshot.
const unpersisted = new Set<number>();

export function getDevicePlaybackPreferences(
  userId: number,
): DevicePlaybackPreferences {
  const cached = snapshots.get(userId);
  if (cached) return cached;

  const loaded = read(userId);
  snapshots.set(userId, loaded);
  return loaded;
}

function notify(): void {
  for (const listener of listeners) {
    listener();
  }
}

function userIdFromStorageKey(key: string): number | null {
  if (!key.startsWith(PLAYBACK_PREFERENCES_STORAGE_PREFIX)) return null;

  const suffix = key.slice(PLAYBACK_PREFERENCES_STORAGE_PREFIX.length);
  if (!/^\d+$/.test(suffix)) return null;

  return Number(suffix);
}

// Drop the snapshot rather than adopt newValue, so there is one parse path.
function handleStorageEvent(event: StorageEvent): void {
  // localStorage.clear() in another tab.
  if (event.key === null) {
    snapshots.clear();
    unpersisted.clear();
    notify();
    return;
  }

  const userId = userIdFromStorageKey(event.key);
  if (userId === null) return;

  snapshots.delete(userId);
  unpersisted.delete(userId);
  notify();
}

/**
 * False when the write missed localStorage: the value applies for this
 * session only, and the caller must not confirm it as saved (§3.7).
 */
export function setDevicePlaybackPreferences(
  userId: number,
  patch: Partial<DevicePlaybackPreferences>,
): boolean {
  // Merge against storage, not the snapshot: another tab's `storage` event may
  // not have arrived yet, and a stale merge would clear its change.
  const base = unpersisted.has(userId)
    ? getDevicePlaybackPreferences(userId)
    : read(userId);
  const next = sanitize({ ...base, ...patch });
  snapshots.set(userId, next);

  let persisted = false;
  const storage = browserLocalStorage();
  if (storage) {
    try {
      storage.setItem(storageKeyForUser(userId), JSON.stringify(next));
      persisted = true;
    } catch {
      // Private mode or quota. The value still applies for this session; the
      // caller reports the session-only save.
    }
  }

  if (persisted) {
    unpersisted.delete(userId);
  } else {
    unpersisted.add(userId);
  }

  notify();
  return persisted;
}

/**
 * The `storage` listener lives with the subscribers; dropping it drops the
 * snapshots too, since nothing would invalidate them.
 */
export function subscribeDevicePlaybackPreferences(
  listener: () => void,
): () => void {
  if (listeners.size === 0 && typeof window !== "undefined") {
    window.addEventListener("storage", handleStorageEvent);
  }

  listeners.add(listener);
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0 && typeof window !== "undefined") {
      window.removeEventListener("storage", handleStorageEvent);
      // Non-subscribing readers (the play loader) would serve stale snapshots.
      // Unpersisted users are kept: storage never took their values.
      for (const cachedUserId of snapshots.keys()) {
        if (!unpersisted.has(cachedUserId)) {
          snapshots.delete(cachedUserId);
        }
      }
    }
  };
}

export function resetDevicePlaybackPreferencesCache(): void {
  snapshots.clear();
  unpersisted.clear();
}
