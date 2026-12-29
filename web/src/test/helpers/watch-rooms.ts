// Watch room builders: the list row (GET /api/watch-rooms) and the room page's
// detail (GET /api/watch-rooms/{id}). Override any field per test.

import type { WatchRoomDetailType, WatchRoomType } from "@/types/watch-rooms";

/** Room 42 for Moonfall, direct play, owned by the caller (user 1) with guest user 2. */
export function watchRoom(overrides: Partial<WatchRoomType> = {}): WatchRoomType {
  return {
    id: 42,
    movie_id: 8,
    movie_title: "Moonfall",
    movie_poster: null,
    owner: { id: 1, name: "Room Owner", avatar: null },
    members: [
      { id: 1, name: "Room Owner", avatar: null },
      { id: 2, name: "Invited Guest", avatar: null },
    ],
    playback_mode: "direct",
    is_owner: true,
    created_at: "2026-04-14T12:00:00Z",
    ...overrides,
  };
}

/** The stream window of an HLS room whose stream covers the film from 0. */
export const ROOM_STREAM = { window: 100, start_sec: 0 };

/** watchRoom with the first audio track and subtitles off. */
export function watchRoomDetail(
  overrides: Partial<WatchRoomDetailType> = {},
): WatchRoomDetailType {
  const direct = (overrides.playback_mode ?? "direct") === "direct";
  return {
    ...watchRoom(),
    audio_track: 0,
    subtitle_track: null,
    settings_version: 1,
    movie_duration_sec: 120,
    stream: direct ? null : ROOM_STREAM,
    ...overrides,
  };
}
