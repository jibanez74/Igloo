import { getMediaImageUrl } from "@/lib/media-image-url";
import { unwrapInt, unwrapString } from "@/lib/nullable";
import type { PlayableTrackData } from "@/types/audio-player";

export function trackRowProps(track: PlayableTrackData) {
  return {
    id: track.id,
    title: track.title,
    duration: track.duration,
    subtitle: unwrapString(track.musician_name) ?? "Unknown Artist",
    albumId: unwrapInt(track.album_id),
    musicianId: unwrapInt(track.musician_id),
    // null still draws the placeholder tile, so every title starts aligned.
    coverUrl: getMediaImageUrl(unwrapString(track.album_cover)),
  };
}
