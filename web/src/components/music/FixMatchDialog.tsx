import type { RefObject } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import MusicRequestPicker from "@/components/music/MusicRequestPicker";
import { restoreFocusOnClose } from "@/hooks/useDialogFocusRestore";
import { useOpeningStamp } from "@/hooks/useOpeningStamp";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { fixMusicMatch, searchAlbumMatches, searchMusicianMatches } from "@/lib/api";
import { catalogYear, pluralize } from "@/lib/format";
import { invalidateLibraryQueries } from "@/lib/library-cache";
import { MUSIC_MATCH_PROVIDER_NAMES } from "@/lib/music-match";
import { showActionFailed, showUpdated } from "@/lib/toast-helpers";
import type {
  AlbumSearchResultType,
  MusicMatchProvider,
  MusicianMatchResultType,
} from "@/types/music";
import type { ApiResponseType } from "@/types/api";

export type FixMatchTarget =
  | { kind: "album"; id: number; title: string; artist: string }
  | { kind: "musician"; id: number; name: string };

type FixMatchDialogProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
  target: FixMatchTarget;
};

type MatchPick = {
  id: number;
  label: string;
  provider: MusicMatchProvider;
  providerId: string;
};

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

export default function FixMatchDialog({
  open,
  onOpenChange,
  restoreFocusRef,
  target,
}: FixMatchDialogProps) {
  const queryClient = useQueryClient();
  const copy = COPY[target.kind];
  const label = target.kind === "album" ? target.title : target.name;
  // The page can move to another album or artist under a running fix.
  const stampOpening = useOpeningStamp(open && `${target.kind}-${target.id}`);

  const mutation = useSessionMutation({
    networkMode: "always",
    mutationFn: ({ id, provider, providerId }: MatchPick) =>
      fixMusicMatch(target.kind, id, { provider, provider_id: providerId }),
    onSuccess: (response, pick) => {
      if (response.error) {
        showActionFailed(copy.failure, response);
        return;
      }

      invalidateLibraryQueries(queryClient, "music");
      showUpdated(
        copy.toastTitle,
        `"${pick.label}" now uses the ${MUSIC_MATCH_PROVIDER_NAMES[pick.provider]} match.`,
      );
    },
    onError: () => {
      showActionFailed(copy.failure, "Unable to complete this action right now.");
    },
  });

  function applyMatch(provider: MusicMatchProvider, providerId: string) {
    const isSameOpening = stampOpening();
    mutation.mutate(
      { id: target.id, label, provider, providerId },
      {
        onSuccess: response => {
          if (!response.error && isSameOpening()) onOpenChange(false);
        },
      },
    );
  }

  const confirmProps = {
    confirmLabel: "Use This Match",
    confirmingLabel: "Saving match...",
    confirming: mutation.isPending,
  };
  return (
    <Dialog open={open} busy={mutation.isPending} onOpenChange={onOpenChange}>
      <DialogContent
        size="2xl"
        className="max-h-[85vh] overflow-y-auto"
        onCloseAutoFocus={restoreFocusOnClose(restoreFocusRef)}
      >
        <DialogHeader>
          <DialogTitle>{copy.heading}</DialogTitle>
          <DialogDescription>{copy.description}</DialogDescription>
        </DialogHeader>
        {target.kind === "album" ? (
          <MusicRequestPicker<AlbumSearchResultType>
            kind="album"
            {...confirmProps}
            initialTitle={target.title}
            initialArtist={target.artist}
            searchFn={body => searchAlbumMatches(target.id, body)}
            onConfirm={result => applyMatch(result.provider, result.provider_id)}
            getResultId={result => `${result.provider}-${result.provider_id}`}
            getProviderLine={result =>
              `${MUSIC_MATCH_PROVIDER_NAMES[result.provider]} ID: ${result.provider_id}`
            }
            getTitleSuffix={result => String(catalogYear(result.release_date) ?? "")}
            renderDetails={result => (
              <p className="mt-1 text-xs text-muted-foreground">
                {result.album_type || "album"}
                {result.total_tracks ? ` - ${pluralize(result.total_tracks, "track")}` : ""}
              </p>
            )}
            renderResultMeta={result => matchNote(result.library_album_id, target.id, "album")}
          />
        ) : (
          <MusicRequestPicker<MusicianPick>
            kind="musician"
            {...confirmProps}
            initialTitle={target.name}
            searchFn={body => searchMusicians(target.id, body.title)}
            onConfirm={result => applyMatch(result.provider, result.provider_id)}
            getResultId={result => `${result.provider}-${result.provider_id}`}
            getProviderLine={result =>
              `${MUSIC_MATCH_PROVIDER_NAMES[result.provider]} ID: ${result.provider_id}`
            }
            getTitleSuffix={() => ""}
            getSubtitle={result => result.details}
            renderResultMeta={result => matchNote(result.library_musician_id, target.id, "artist")}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}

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

// The server refuses a Spotify match another library entity holds.
function matchNote(libraryId: number | null | undefined, ownId: number, noun: "album" | "artist") {
  if (libraryId == null) return null;
  if (libraryId === ownId) {
    return <p className="text-primary">The current match.</p>;
  }
  return <p className="text-muted-foreground">Another {noun} in your library has this match.</p>;
}
