import { browserCapabilities } from "@/lib/browser-capabilities";
import { PLAYBACK_FAILED_MESSAGE } from "@/lib/constants";
import { unwrapString } from "@/lib/nullable";
import type { PlayableTrackData } from "@/types/audio-player";
import type { TrackType } from "@/types/music";

/** Fired on the element, so one listener hears a refusal from any play control. */
export const PLAY_BLOCKED_EVENT = "playblocked";

/**
 * Fires `PLAY_BLOCKED_EVENT` when the browser wants a press first. Any other
 * rejection is a newer load or pause, or a failure the `error` event reports.
 */
export async function playMediaElement(media: HTMLMediaElement | null) {
  if (!media) return;

  try {
    await media.play();
  } catch (error) {
    // The autoplay policy refused a start with no press behind it.
    if (error instanceof DOMException && error.name === "NotAllowedError") {
      media.dispatchEvent(new Event(PLAY_BLOCKED_EVENT));
    }
  }
}

// A failed load leaves `paused` false with nothing to play; a rejected
// <source> sets no `error`, only NETWORK_NO_SOURCE.
function loadFailed(media: HTMLMediaElement) {
  return (media.error !== null || media.networkState === HTMLMediaElement.NETWORK_NO_SOURCE);
}

/** Plays on, or loads the source again first when its load failed. */
export function resumeMediaElement(media: HTMLMediaElement | null) {
  if (media && loadFailed(media)) media.load();
  return playMediaElement(media);
}

export function toggleMediaPlayback(media: HTMLMediaElement | null) {
  if (!media) return;

  if (media.paused || loadFailed(media)) {
    void resumeMediaElement(media);
  } else {
    media.pause();
  }
}

/** Only Safari plays AIFF; the server gives other browsers its samples as WAV. */
export function trackSource(track: { id: number; mime_type?: string }) {
  const src = `/api/music/tracks/${track.id}/stream`;
  if (track.mime_type === "audio/aiff" && browserCapabilities.canPlay("audio/aiff") === "") {
    return { src: `${src}?format=wav`, type: "audio/wav" };
  }
  return { src, type: track.mime_type || undefined };
}

/**
 * Why a track did not start: its format, when the browser reports it cannot
 * play the source's type, else the generic failure.
 */
export function unplayableTrackMessage(
  media: HTMLMediaElement,
  mimeType: string | undefined,
): string {
  if (!mimeType || media.canPlayType(mimeType) !== "") {
    return PLAYBACK_FAILED_MESSAGE;
  }
  const format = mimeType.replace(/^audio\/(x-)?/, "").toUpperCase();
  return `${format} audio isn't supported in this browser.`;
}

// An album's rows carry no cover, artist or album title of their own.
export function albumTracksForQueue(
  tracks: TrackType[],
  album: { cover: string | null; title: string; musician: string | null },
): PlayableTrackData[] {
  return tracks.map(track => ({
    id: track.id,
    title: track.title,
    duration: track.duration,
    codec: track.codec,
    bit_rate: track.bit_rate,
    album_id: track.album_id,
    musician_id: track.musician_id,
    album_cover: { String: album.cover ?? "", Valid: album.cover !== null },
    musician_name: { String: album.musician ?? "", Valid: album.musician !== null },
    album_title: { String: album.title, Valid: true },
    mime_type: track.mime_type,
  }));
}

export function extractTrackMetadata(track: PlayableTrackData): {
  cover: string | null;
  musician: string | null;
  albumTitle: string;
} {
  return {
    cover: unwrapString(track.album_cover),
    musician: unwrapString(track.musician_name),
    albumTitle: unwrapString(track.album_title) ?? "",
  };
}

// Mixed lists and the shuffle endpoint can repeat an id; deduped, the queue
// plays and counts that track once.
export function dedupeById<T extends { id: number }>(items: T[]): T[] {
  const seenIds = new Set<number>();
  return items.filter(item => {
    if (seenIds.has(item.id)) {
      return false;
    }
    seenIds.add(item.id);
    return true;
  });
}

export function shuffleArray<T>(array: T[]) {
  const shuffled = [...array];

  for (let i = shuffled.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [shuffled[i], shuffled[j]] = [shuffled[j], shuffled[i]];
  }
  return shuffled;
}
