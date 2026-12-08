import type { PlaybackMediaRef } from "@/types/playback";

export function movieMediaRef(id: number): PlaybackMediaRef {
  return { kind: "movie", id };
}

export function episodeMediaRef(id: number): PlaybackMediaRef {
  return { kind: "episode", id };
}

export function mediaApiBasePath(ref: PlaybackMediaRef): string {
  return ref.kind === "movie"
    ? `/api/movies/${ref.id}`
    : `/api/shows/episodes/${ref.id}`;
}

export function mediaKey(ref: PlaybackMediaRef): string {
  return `${ref.kind}:${ref.id}`;
}
