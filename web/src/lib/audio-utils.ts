import { unwrapString } from "@/lib/nullable";
import type { PlayableTrackData } from "@/types/audio-player";

// Swallows the rejection a blocked autoplay throws; the UI stays paused.
export async function playMediaElement(media: HTMLMediaElement | null) {
  if (!media) return;

  try {
    await media.play();
  } catch {
    // Autoplay can still be blocked by the browser in some cases.
  }
}

export function toggleMediaPlayback(media: HTMLMediaElement | null) {
  if (!media) return;

  if (media.paused) {
    void playMediaElement(media);
  } else {
    media.pause();
  }
}

export function convertToAudioTrack(track: PlayableTrackData) {
  return {
    id: track.id,
    title: track.title,
    codec: track.codec,
    mime_type: "",
    track_index: 0,
    duration: track.duration,
    disc: 1,
    channel_layout: "",
    bit_rate: track.bit_rate,
    // List rows carry no Spotify pairing.
    explicit: false,
    album_id: track.album_id,
    musician_id: track.musician_id,
  };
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

// Mixed lists and the shuffle endpoint can repeat an id; a queue with a repeat
// would mark two rows as playing and count the track twice.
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
