import { describe, expect, it } from "vitest";
import {
  openWatchRoomSource,
  watchRoomAnnouncement,
  watchRoomPictureMove,
  watchRoomStreamUrl,
  watchRoomWebSocketUrl,
} from "@/lib/watch-room";
import type { WatchRoomServerEventType } from "@/types/watch-rooms";

describe("watch-room utilities", () => {
  it("builds direct and HLS stream URLs", () => {
    expect(watchRoomStreamUrl(7, null)).toBe("/api/watch-rooms/7/stream");
    const source = openWatchRoomSource({ window: 12, start_sec: 90 }, 100);
    expect(watchRoomStreamUrl(7, source)).toBe("/api/watch-rooms/7/hls/playlist.m3u8?window=12");
    expect(watchRoomStreamUrl(7, { ...source, reloadKey: 2 })).toBe(
      "/api/watch-rooms/7/hls/playlist.m3u8?window=12&reload=2",
    );
  });

  // Written from 90 to 120 so far, or all of the film from 90 on.
  it.each([
    ["in the stream", 100, false, 120, "go", "go"],
    ["at its start, which comes rounded", 89.96, false, 120, "go", "go"],
    ["before its start", 80, false, 120, "wait", "wait"],
    ["past what is written", 130, false, 120, "wait", "follow"],
    ["past what was written, now that all is", 130, false, Infinity, "go", "go"],
    ["in a window the room has left", 100, true, 120, "reload", "reload"],
    ["past what is written of one it has left", 130, true, 120, "reload", "reload"],
    ["before the start of one it has left", 80, true, Infinity, "reload", "reload"],
  ])("moves the picture to a place %s", (_where, sec, windowOver, endSec, pressed, answered) => {
    const picture = { windowOver, startSec: 90, endSec };
    expect(watchRoomPictureMove(picture, sec, false)).toBe(pressed);
    expect(watchRoomPictureMove(picture, sec, true)).toBe(answered);
  });

  // The page's own host and port, in development too: Vite proxies the
  // socket like every other /api request.
  it("builds websocket URLs on the page's origin with its protocol", () => {
    const url = new URL(watchRoomWebSocketUrl(42));

    expect(url.protocol).toBe(
      window.location.protocol === "https:" ? "wss:" : "ws:",
    );
    expect(url.host).toBe(window.location.host);
    expect(url.pathname).toBe("/api/watch-rooms/42/ws");
  });

  it("announces meaningful realtime events", () => {
    const playback: WatchRoomServerEventType = {
      type: "playback_changed",
      room_id: 7,
      playback: {
        paused: false,
        position_sec: 12,
        updated_at: "2026-04-14T12:00:00Z",
      },
    };

    expect(watchRoomAnnouncement(playback, "Arrival")).toBe("Playing Arrival");
    expect(
      watchRoomAnnouncement(
        {
          ...playback,
          playback: {
            ...playback.playback!,
            paused: true,
          },
        },
        "Arrival",
      ),
    ).toBe("Paused Arrival");
    expect(
      watchRoomAnnouncement(
        {
          type: "member_joined",
          room_id: 7,
          member: {
            id: 2,
            name: "Dana Scully",
            avatar: null,
          },
        },
        "Arrival",
      ),
    ).toBe("Dana Scully joined the room");
    expect(
      watchRoomAnnouncement(
        {
          type: "member_left",
          room_id: 7,
          member: {
            id: 2,
            name: "Dana Scully",
            avatar: null,
          },
        },
        "Arrival",
      ),
    ).toBe("Dana Scully left the room");
    expect(
      watchRoomAnnouncement({ type: "pong", room_id: 7 }, "Arrival"),
    ).toBeUndefined();
  });
});
