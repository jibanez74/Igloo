import type { MusicMatchProvider } from "@/types/music";

/** The catalogs an album or artist match comes from, as the UI names them. */
export const MUSIC_MATCH_PROVIDER_NAMES = {
  musicbrainz: "MusicBrainz",
  spotify: "Spotify",
} as const satisfies Record<MusicMatchProvider, string>;
