import type { MusicMatchProvider } from "@/types/music";

export const MUSIC_MATCH_PROVIDER_NAMES = {
  musicbrainz: "MusicBrainz",
  spotify: "Spotify",
} as const satisfies Record<MusicMatchProvider, string>;
