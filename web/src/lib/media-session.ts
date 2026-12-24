// navigator.mediaSession has one owner, the player that last claimed it. A
// claim replaces the whole action set, so a video never inherits music's
// previous/next/stop. A release clears it only if the releaser still owns it,
// so a stale cleanup never wipes the player that took over.

export const MEDIA_SESSION_ACTIONS = [
  "play",
  "pause",
  "stop",
  "previoustrack",
  "nexttrack",
  "seekbackward",
  "seekforward",
  "seekto",
] as const;

type MediaSessionActionName = (typeof MEDIA_SESSION_ACTIONS)[number];

export type MediaSessionHandlers = Partial<
  Record<MediaSessionActionName, MediaSessionActionHandler>
>;

let owner: symbol | null = null;
const listeners = new Set<() => void>();

export function mediaSessionSupported() {
  return typeof navigator !== "undefined" && "mediaSession" in navigator;
}

export function absoluteArtworkUrl(url: string | null | undefined) {
  return url ? new URL(url, window.location.origin).toString() : null;
}

function setOwner(next: symbol | null) {
  if (owner === next) return;
  owner = next;
  for (const listener of listeners) listener();
}

function setHandler(action: MediaSessionActionName, handler: MediaSessionActionHandler | null) {
  try {
    navigator.mediaSession.setActionHandler(action, handler);
  } catch {
    // A browser that does not support an action (older Safari and "stop")
    // throws instead of ignoring it.
  }
}

export function clearMediaSessionPosition() {
  try {
    navigator.mediaSession.setPositionState?.();
  } catch {
    // Some browsers expose Media Session but reject position updates.
  }
}

export function getMediaSessionOwner() {
  return owner;
}

export function subscribeMediaSessionOwner(listener: () => void) {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

export function ownsMediaSession(token: symbol) {
  return owner === token;
}

export function claimMediaSession(
  token: symbol,
  metadata: MediaMetadata | null,
  handlers: MediaSessionHandlers,
) {
  if (!mediaSessionSupported()) return;

  // Taking over from another player: its timeline is not ours.
  if (owner !== token) clearMediaSessionPosition();
  navigator.mediaSession.metadata = metadata;
  for (const action of MEDIA_SESSION_ACTIONS) {
    setHandler(action, handlers[action] ?? null);
  }
  setOwner(token);
}

export function updateMediaSessionMetadata(token: symbol, metadata: MediaMetadata | null) {
  if (owner !== token || !mediaSessionSupported()) return;

  navigator.mediaSession.metadata = metadata;
}

export function releaseMediaSession(token: symbol) {
  if (owner !== token || !mediaSessionSupported()) return;

  navigator.mediaSession.metadata = null;
  navigator.mediaSession.playbackState = "none";
  for (const action of MEDIA_SESSION_ACTIONS) {
    setHandler(action, null);
  }
  clearMediaSessionPosition();
  setOwner(null);
}
