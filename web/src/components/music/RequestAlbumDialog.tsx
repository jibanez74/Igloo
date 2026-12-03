import type { RefObject } from "react";
import { useNavigate } from "@tanstack/react-router";
import MusicRequestDialog from "@/components/music/MusicRequestDialog";
import { searchMusicAlbums } from "@/lib/api";
import { catalogYear, pluralize } from "@/lib/format";
import { showActionFailed } from "@/lib/toast-helpers";
import type { AlbumSearchResultType } from "@/types";

const PROVIDER_NAMES = {
  musicbrainz: "MusicBrainz",
  spotify: "Spotify",
} as const satisfies Record<AlbumSearchResultType["provider"], string>;

type RequestAlbumDialogProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

export default function RequestAlbumDialog({
  open,
  onOpenChange,
  restoreFocusRef,
}: RequestAlbumDialogProps) {
  const navigate = useNavigate();

  // An album the library already has is not worth an admin's attention, so
  // picking it opens the album instead of filing a request.
  function openExistingAlbum(result: AlbumSearchResultType) {
    if (!result.already_in_library) return false;

    if (result.library_album_id == null) {
      showActionFailed(
        "open existing album",
        "The matching album exists, but its page could not be identified.",
      );
      return true;
    }

    onOpenChange(false);
    void navigate({
      to: "/music/album/$id",
      params: { id: String(result.library_album_id) },
    });
    return true;
  }

  return (
    <MusicRequestDialog
      open={open}
      onOpenChange={onOpenChange}
      restoreFocusRef={restoreFocusRef}
      kind="album"
      searchFn={searchMusicAlbums}
      getResultId={result => `${result.provider}-${result.provider_id}`}
      getProviderLine={result =>
        `${PROVIDER_NAMES[result.provider]} ID: ${result.provider_id}`
      }
      getTitleSuffix={result => String(catalogYear(result.release_date) ?? "")}
      renderDetails={result => (
        <p className="mt-1 text-xs text-muted-foreground">
          {result.album_type || "album"}
          {result.total_tracks
            ? ` - ${pluralize(result.total_tracks, "track")}`
            : ""}
        </p>
      )}
      renderResultMeta={result =>
        result.already_in_library ? (
          <p className="text-primary">
            This album is already in your library. Submitting will open the existing album page.
          </p>
        ) : null
      }
      buildDetailLines={result => [
        `Album: ${result.title}`,
        result.artist_names.length > 0
          ? `Artists: ${result.artist_names.join(", ")}`
          : null,
        result.release_date ? `Release date: ${result.release_date}` : null,
        result.total_tracks ? `Total tracks: ${result.total_tracks}` : null,
        `${PROVIDER_NAMES[result.provider]} ID: ${result.provider_id}`,
        `${PROVIDER_NAMES[result.provider]} URL: ${result.provider_url}`,
      ]}
      interceptConfirm={openExistingAlbum}
    />
  );
}
