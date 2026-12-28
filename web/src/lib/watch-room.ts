import type { WatchRoomServerEventType, WatchRoomStreamType } from "@/types/watch-rooms";
import { WATCH_ROOM_EVENT_TYPES } from "@/lib/constants";

/** An element this close to its stream's reported length has all of it. */
export const STREAM_LENGTH_TOLERANCE_SEC = 0.05;

/** An HLS room's stream as this member's player opens it. */
export type WatchRoomSource = {
  stream: WatchRoomStreamType;
  /** Where in the film the player starts, fixed while the source is loaded. */
  openAtSec: number;
  /**
   * Only changes the `src` identity, so the player rebuilds hls.js after a lost
   * session; the server ignores it.
   */
  reloadKey: number;
};

export function openWatchRoomSource(
  stream: WatchRoomStreamType,
  openAtSec: number,
): WatchRoomSource {
  return { stream, openAtSec, reloadKey: 0 };
}

/** The room only moves on to larger windows, and its details can be older. */
export function latestWatchRoomSource(
  source: WatchRoomSource | null,
  stream: WatchRoomStreamType | null | undefined,
): WatchRoomSource | null {
  if (!stream || (source && source.stream.window >= stream.window)) return source;
  return openWatchRoomSource(stream, stream.start_sec);
}

/** Without a source: the file itself, for a direct room. */
export function watchRoomStreamUrl(roomId: number, source: WatchRoomSource | null) {
  if (!source) return `/api/watch-rooms/${roomId}/stream`;

  const { stream, reloadKey } = source;
  const reload = reloadKey > 0 ? `&reload=${reloadKey}` : "";
  return `/api/watch-rooms/${roomId}/hls/playlist.m3u8?window=${stream.window}${reload}`;
}

/** The stream in a member's player, in seconds of the film. */
export type WatchRoomPicture = {
  /** The room has named a newer window than this one. */
  windowOver: boolean;
  startSec: number;
  /** What is written of it; `Infinity` once it holds the rest of the film. */
  endSec: number;
};

/**
 * Whether the picture may leave for a place in the film. Everything that can
 * move it asks here: the viewer's presses, the room's events and the media's.
 * - `go`: the stream has the place.
 * - `follow`: the room is past what is written. The picture goes to that end,
 *   and on as it grows.
 * - `wait`: only the room's answer or a longer stream says how to get there.
 *   The picture stays, while the page shows the place.
 * - `reload`: the next window's source takes the room's state once it loads.
 */
export function watchRoomPictureMove(
  { windowOver, startSec, endSec }: WatchRoomPicture,
  targetSec: number,
  answered: boolean,
): "go" | "follow" | "wait" | "reload" {
  if (windowOver) return "reload";
  // The start the server measured comes rounded.
  if (targetSec < startSec - STREAM_LENGTH_TOLERANCE_SEC) return "wait";
  if (targetSec <= endSec) return "go";
  return answered ? "follow" : "wait";
}

// In development Vite proxies /api, the socket included.
export function watchRoomWebSocketUrl(roomId: number) {
  const baseUrl = new URL(window.location.origin);
  baseUrl.protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
  return new URL(`/api/watch-rooms/${roomId}/ws`, baseUrl).toString();
}

/**
 * 409: the room's pinned tracks no longer match its file. Asked only after the
 * player failed; an HLS manifest answers only GET.
 */
export async function watchRoomStreamConflicted(
  streamUrl: string,
  playbackMode: string,
): Promise<boolean> {
  try {
    const response = await fetch(streamUrl, {
      method: playbackMode === "direct" ? "HEAD" : "GET",
      credentials: "same-origin",
      cache: "no-store",
    });
    void response.body?.cancel();
    return response.status === 409;
  } catch {
    return false;
  }
}

export function watchRoomAnnouncement(
  event: WatchRoomServerEventType,
  title: string,
): string | undefined {
  switch (event.type) {
    case WATCH_ROOM_EVENT_TYPES.PLAYBACK_CHANGED:
      if (!event.playback) return undefined;
      if (event.playback.paused) {
        return `Paused ${title}`;
      }
      return `Playing ${title}`;
    case WATCH_ROOM_EVENT_TYPES.MEMBER_JOINED:
      return event.member ? `${event.member.name} joined the room` : undefined;
    case WATCH_ROOM_EVENT_TYPES.MEMBER_LEFT:
      return event.member ? `${event.member.name} left the room` : undefined;
    default:
      return undefined;
  }
}
