import { describe, expect, it } from "vitest";
import {
  watchRoomAnnouncement,
  watchRoomSettingsNotice,
  watchRoomStreamUrl,
  watchRoomWebSocketUrl,
} from "@/lib/watch-room";
import { nullableString } from "@/test/helpers/fixtures";
import { audioStream, subtitleStream } from "@/test/helpers/tech-details";
import type { WatchRoomServerEventType } from "@/types/watch-rooms";

describe("watch-room utilities", () => {
  it("builds direct and HLS stream URLs from the room playback mode", () => {
    expect(watchRoomStreamUrl(7, "direct")).toBe("/api/watch-rooms/7/stream");
    expect(watchRoomStreamUrl(7, "720p_3mbps")).toBe(
      "/api/watch-rooms/7/hls/playlist.m3u8",
    );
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

  it("names what a settings change changed, by number without the movie's streams", () => {
    const before = { playback_mode: "direct", audio_track: 0, subtitle_track: null } as const;
    const after = { playback_mode: "remux", audio_track: 1, subtitle_track: 0 } as const;
    const streams = {
      audio_streams: [audioStream(), audioStream({ language: nullableString("spa") })],
      subtitles: [subtitleStream()],
    };

    expect(watchRoomSettingsNotice(before, after, streams)).toBe(
      "Quality changed to Original video, adjusted audio. Audio changed to Spanish · Stereo. Subtitles changed to English.",
    );
    expect(watchRoomSettingsNotice(before, { ...before, audio_track: 1, subtitle_track: 0 }, undefined))
      .toBe("Audio changed to Track 2. Subtitles changed to Track 1.");
    expect(watchRoomSettingsNotice(after, { ...after, subtitle_track: null }, streams)).toBe(
      "Subtitles turned off.",
    );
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
