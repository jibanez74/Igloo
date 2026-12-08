import { useEffect, useRef, type RefObject } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import MusicRequestPicker from "@/components/music/MusicRequestPicker";
import { focusDialogRestoreTarget } from "@/hooks/useDialogFocusRestore";
import {
  fixAlbumMatch,
  fixMusicianMatch,
  searchAlbumMatches,
  searchMusicianMatches,
} from "@/lib/api";
import { catalogYear, pluralize } from "@/lib/format";
import { invalidateLibraryQueries } from "@/lib/library-cache";
import { MUSIC_MATCH_PROVIDER_NAMES } from "@/lib/music-match";
import { sessionEndedSince, sessionStamp } from "@/lib/session";
import { showActionFailed, showUpdated } from "@/lib/toast-helpers";
import type {
  AlbumSearchResultType,
  MusicMatchProvider,
  MusicianMatchResultType,
} from "@/types/music";
import type { ApiResponseType } from "@/types/api";

/** What a Fix match dialog fixes: an album or an artist of the library. */
export type FixMatchTarget =
  | { kind: "album"; id: number; title: string; artist: string }
  | { kind: "musician"; id: number; name: string };

type FixMatchDialogProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
  target: FixMatchTarget;
};

/** A musician result in the shape the picker reads. */
type MusicianPick = MusicianMatchResultType & {
  title: string;
  artist_names: string[];
  cover_url: string;
};

const COPY = {
  album: {
    heading: "Fix Album Match",
    description:
      "Search MusicBrainz and Spotify, then pick this album's release. The album keeps the match until you reset it to automatic.",
    failure: "fix album match",
    toastTitle: "Album match",
  },
  musician: {
    heading: "Fix Artist Match",
    description:
      "Search MusicBrainz and Spotify, then pick this artist. The artist keeps the match until you reset it to automatic.",
    failure: "fix artist match",
    toastTitle: "Artist match",
  },
} as const;

/**
 * Fix match (admin): search both catalogs for the album or artist, pick the
 * right one, and lock the entity on it. The match applies at once; artwork
 * the worker fetches for it follows a moment later.
 */
export default function FixMatchDialog({
  open,
  onOpenChange,
  restoreFocusRef,
  target,
}: FixMatchDialogProps) {
  const queryClient = useQueryClient();
  const copy = COPY[target.kind];
  const label = target.kind === "album" ? target.title : target.name;
  // The fix the dialog is waiting on. Closing the dialog, or showing another
  // entity, lets go of it, so a fix that lands after the dialog was closed
  // and opened again saves and refreshes but leaves the new opening alone.
  const pendingFix = useRef<object | null>(null);
  useEffect(
    () => () => {
      pendingFix.current = null;
    },
    [open, target.kind, target.id],
  );

  async function applyMatch(provider: MusicMatchProvider, providerId: string) {
    const body = { provider, provider_id: providerId };
    const request = {};
    pendingFix.current = request;
    const session = sessionStamp();
    const response =
      target.kind === "album"
        ? await fixAlbumMatch(target.id, body)
        : await fixMusicianMatch(target.id, body);
    if (sessionEndedSince(session)) return;

    if (response.error) {
      showActionFailed(copy.failure, response);
      return;
    }

    // The fixed values change the details, the library grids and the
    // artist's pages at once.
    invalidateLibraryQueries(queryClient, "music");
    showUpdated(
      copy.toastTitle,
      `"${label}" now uses the ${MUSIC_MATCH_PROVIDER_NAMES[provider]} match.`,
    );
    if (pendingFix.current === request) onOpenChange(false);
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        size="2xl"
        className="max-h-[85vh] overflow-y-auto"
        onCloseAutoFocus={
          restoreFocusRef
            ? event => {
                event.preventDefault();
                focusDialogRestoreTarget(restoreFocusRef.current);
              }
            : undefined
        }
      >
        <DialogHeader>
          <DialogTitle>{copy.heading}</DialogTitle>
          <DialogDescription>{copy.description}</DialogDescription>
        </DialogHeader>

        {target.kind === "album" ? (
          <MusicRequestPicker<AlbumSearchResultType>
            kind="album"
            confirmLabel="Use This Match"
            confirmAction={copy.failure}
            initialTitle={target.title}
            initialArtist={target.artist}
            searchFn={body => searchAlbumMatches(target.id, body)}
            onConfirm={result => applyMatch(result.provider, result.provider_id)}
            getResultId={result => `${result.provider}-${result.provider_id}`}
            getProviderLine={result =>
              `${MUSIC_MATCH_PROVIDER_NAMES[result.provider]} ID: ${result.provider_id}`
            }
            getTitleSuffix={result =>
              String(catalogYear(result.release_date) ?? "")
            }
            renderDetails={result => (
              <p className="mt-1 text-xs text-muted-foreground">
                {result.album_type || "album"}
                {result.total_tracks
                  ? ` - ${pluralize(result.total_tracks, "track")}`
                  : ""}
              </p>
            )}
            renderResultMeta={result =>
              matchNote(result.library_album_id, target.id, "album")
            }
          />
        ) : (
          <MusicRequestPicker<MusicianPick>
            kind="musician"
            confirmLabel="Use This Match"
            confirmAction={copy.failure}
            initialTitle={target.name}
            searchFn={body => searchMusicians(target.id, body.title)}
            onConfirm={result => applyMatch(result.provider, result.provider_id)}
            getResultId={result => `${result.provider}-${result.provider_id}`}
            getProviderLine={result =>
              `${MUSIC_MATCH_PROVIDER_NAMES[result.provider]} ID: ${result.provider_id}`
            }
            getTitleSuffix={() => ""}
            getSubtitle={result => result.details}
            renderResultMeta={result =>
              matchNote(result.library_musician_id, target.id, "artist")
            }
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

// The picker reads a title, artists and a cover off each result.
async function searchMusicians(
  id: number,
  name: string,
): Promise<ApiResponseType<{ results: MusicianPick[] }>> {
  const response = await searchMusicianMatches(id, { name });
  if (response.error) return response;

  return {
    ...response,
    data: {
      results: response.data.results.map(result => ({
        ...result,
        title: result.name,
        artist_names: [],
        cover_url: result.image_url,
      })),
    },
  };
}

// The server marks the entity's own match, and a Spotify match another entity
// of the library holds, which it refuses to give this one.
function matchNote(
  libraryId: number | null | undefined,
  ownId: number,
  noun: "album" | "artist",
) {
  if (libraryId == null) return null;
  if (libraryId === ownId) {
    return <p className="text-primary">The current match.</p>;
  }
  return (
    <p className="text-muted-foreground">
      Another {noun} in your library has this match.
    </p>
  );
}
