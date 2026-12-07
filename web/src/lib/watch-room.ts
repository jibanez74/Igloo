import type { WatchRoomServerEventType } from "@/types/watch-rooms";
import { WATCH_ROOM_EVENT_TYPES } from "@/lib/constants";

/**
 * `reloadKey` only changes the `src` identity, so the player rebuilds hls.js
 * after a lost session; the server ignores it.
 */
export function watchRoomStreamUrl(
  roomId: number,
  playbackMode: string,
  reloadKey = 0,
) {
  if (playbackMode === "direct") {
    return `/api/watch-rooms/${roomId}/stream`;
  }

  const query = reloadKey > 0 ? `?reload=${reloadKey}` : "";

  return `/api/watch-rooms/${roomId}/hls/playlist.m3u8${query}`;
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
