import type { RefObject } from "react";
import MusicRequestDialog from "@/components/music/MusicRequestDialog";
import { searchSpotifyTracks } from "@/lib/api";
import { formatTrackDuration } from "@/lib/format";
import type { SpotifyTrackSearchResultType } from "@/types/music";

type RequestTrackDialogProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

export default function RequestTrackDialog({
  open,
  onOpenChange,
  restoreFocusRef,
}: RequestTrackDialogProps) {
  return (
    <MusicRequestDialog<SpotifyTrackSearchResultType>
      open={open}
      onOpenChange={onOpenChange}
      restoreFocusRef={restoreFocusRef}
      kind="track"
      searchFn={searchSpotifyTracks}
      getResultId={result => result.spotify_id}
      getProviderLine={result => `Spotify ID: ${result.spotify_id}`}
      getTitleSuffix={result => formatTrackDuration(result.duration_ms)}
      renderDetails={result =>
        result.album_name ? (
          <p className="mt-1 truncate text-xs text-muted-foreground">
            Album: {result.album_name}
          </p>
        ) : null
      }
      buildDetailLines={result => [
        `Track: ${result.title}`,
        result.artist_names.length > 0
          ? `Artists: ${result.artist_names.join(", ")}`
          : null,
        result.album_name ? `Album: ${result.album_name}` : null,
        `Spotify ID: ${result.spotify_id}`,
        `Spotify URL: ${spotifyTrackURL(result)}`,
      ]}
    />
  );
}

function spotifyTrackURL(result: SpotifyTrackSearchResultType) {
  return result.spotify_url || `https://open.spotify.com/track/${result.spotify_id}`;
}
