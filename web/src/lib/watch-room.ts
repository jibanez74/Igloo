import type { MovieTechnicalDetailsResponse } from "@/types/movies";
import type { WatchRoomServerEventType, WatchRoomSettingsType } from "@/types/watch-rooms";
import { browserCapabilities } from "@/lib/browser-capabilities";
import { WATCH_ROOM_EVENT_TYPES } from "@/lib/constants";
import { NO_HEVC_COPY } from "@/lib/hevc-copy";
import { formatPlaybackAudioLabel, formatSubtitleLabel, playbackModeLabel } from "@/lib/playback";

/** For the modes a room offers: the server never copies HEVC into one. */
export const watchRoomCapabilities = () => ({
  canPlay: browserCapabilities.canPlay,
  hevcCopy: NO_HEVC_COPY,
});

/**
 * `reloadKey` only changes the `src` identity, so the player rebuilds hls.js
 * after a lost session; the server ignores it.
 */
export function watchRoomStreamUrl(roomId: number, playbackMode: string, reloadKey = 0) {
  const file = playbackMode === "direct" ? "stream" : "hls/playlist.m3u8";
  const query = reloadKey > 0 ? `?reload=${reloadKey}` : "";
  return `/api/watch-rooms/${roomId}/${file}${query}`;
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

export function sameWatchRoomSettings(a: WatchRoomSettingsType, b: WatchRoomSettingsType) {
  return (
    a.playback_mode === b.playback_mode && a.audio_track === b.audio_track &&
    a.subtitle_track === b.subtitle_track
  );
}

/** `streams` name the tracks; without them their numbers do. */
export function watchRoomSettingsNotice(
  before: WatchRoomSettingsType,
  after: WatchRoomSettingsType,
  streams: Pick<MovieTechnicalDetailsResponse, "audio_streams" | "subtitles"> | undefined,
): string {
  const changes: string[] = [];
  const { playback_mode: mode, audio_track: audioTrack, subtitle_track: subtitleTrack } = after;
  if (mode !== before.playback_mode) {
    changes.push(`Quality changed to ${playbackModeLabel(mode, streams?.audio_streams)}.`);
  }
  if (audioTrack !== before.audio_track) {
    const audio = streams?.audio_streams[audioTrack];
    const label = audio ? formatPlaybackAudioLabel(audio, audioTrack) : `Track ${audioTrack + 1}`;
    changes.push(`Audio changed to ${label}.`);
  }
  if (subtitleTrack === null) {
    if (before.subtitle_track !== null) changes.push("Subtitles turned off.");
  } else if (subtitleTrack !== before.subtitle_track) {
    const subtitle = streams?.subtitles[subtitleTrack];
    const label = subtitle
      ? formatSubtitleLabel(subtitle, subtitleTrack)
      : `Track ${subtitleTrack + 1}`;
    changes.push(`Subtitles changed to ${label}.`);
  }
  return changes.join(" ");
}
