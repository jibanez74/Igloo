import type { MovieTechnicalDetailsResponse } from "@/types/movies";
import type {
  WatchRoomDetailType,
  WatchRoomServerEventType,
  WatchRoomSettingsType,
  WatchRoomStreamType,
} from "@/types/watch-rooms";
import { browserCapabilities } from "@/lib/browser-capabilities";
import { WATCH_ROOM_EVENT_TYPES } from "@/lib/constants";
import { NO_HEVC_COPY } from "@/lib/hevc-copy";
import { formatPlaybackAudioLabel, formatSubtitleLabel, playbackModeLabel } from "@/lib/playback";

/** For the modes a room offers: the server never copies HEVC into one. */
export const watchRoomCapabilities = () => ({
  canPlay: browserCapabilities.canPlay,
  hevcCopy: NO_HEVC_COPY,
});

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

/**
 * Without a source: the file itself, for a direct room. The version of the
 * settings that a failed player starts again for is another URL, as a reload is.
 */
export function watchRoomStreamUrl(
  roomId: number,
  source: WatchRoomSource | null,
  restartVersion = 0,
) {
  const query = new URLSearchParams();
  if (source) query.set("window", String(source.stream.window));
  if (restartVersion > 0) query.set("settings_version", String(restartVersion));
  if (source && source.reloadKey > 0) query.set("reload", String(source.reloadKey));

  const file = source ? "hls/playlist.m3u8" : "stream";
  const suffix = query.size > 0 ? `?${query.toString()}` : "";
  return `/api/watch-rooms/${roomId}/${file}${suffix}`;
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

export function watchRoomSettingsOf(room: WatchRoomDetailType): WatchRoomSettingsType {
  const { playback_mode, audio_track, subtitle_track, settings_version: version } = room;
  return { playback_mode, audio_track, subtitle_track, version };
}

/** `incoming`, but for settings or a stream window older than the known ones. */
export function withNewestWatchRoomSettings(
  known: WatchRoomDetailType,
  incoming: WatchRoomDetailType,
): WatchRoomDetailType {
  if (incoming.settings_version < known.settings_version) {
    const { playback_mode, audio_track, subtitle_track, settings_version, stream } = known;
    return { ...incoming, playback_mode, audio_track, subtitle_track, settings_version, stream };
  }
  const leftWindow = (incoming.stream?.window ?? Infinity) < (known.stream?.window ?? 0);
  return leftWindow ? { ...incoming, stream: known.stream } : incoming;
}

/** Whether the members can tell the two apart: a repair changes the version alone. */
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
