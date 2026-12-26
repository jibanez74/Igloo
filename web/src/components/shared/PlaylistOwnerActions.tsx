import { useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { usePageStamp } from "@/hooks/usePageStamp";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { useNavigate } from "@tanstack/react-router";
import { Pencil, Trash2 } from "lucide-react";
import ConfirmDialog from "@/components/shared/ConfirmDialog";
import PlaylistFormDialog from "@/components/shared/PlaylistFormDialog";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/spinner";
import { PLAYLIST_KINDS, type EditablePlaylist, type PlaylistKind } from "@/lib/playlist-kinds";
import { showActionFailed, showDeleted } from "@/lib/toast-helpers";
import { cn } from "@/lib/utils";
import type { ApiResponseType } from "@/types/api";

type PlaylistOwnerActionsProps = {
  kind: PlaylistKind;
  playlist: EditablePlaylist;
  className?: string;
};

type PlaylistsListData = ApiResponseType<{ playlists: { id: number }[] }>;

const withoutPlaylist = (list: PlaylistsListData | undefined, id: number) =>
  list?.error === false
    ? {
        ...list,
        data: { ...list.data, playlists: list.data.playlists.filter(row => row.id !== id) },
      }
    : list;

// Ghost buttons: a caller aligning the row with text above pulls it back by
// their padding (-ml-2.5).
export default function PlaylistOwnerActions({
  kind,
  playlist,
  className,
}: PlaylistOwnerActionsProps) {
  const api = PLAYLIST_KINDS[kind];
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [showEditDialog, setShowEditDialog] = useState(false);
  const [showDeleteDialog, setShowDeleteDialog] = useState(false);
  const editButtonRef = useRef<HTMLButtonElement | null>(null);
  const deleteButtonRef = useRef<HTMLButtonElement | null>(null);

  const stampPage = usePageStamp();
  const deleteMutation = useSessionMutation({
    networkMode: "always",
    mutationFn: () => api.remove(playlist.id),
    onMutate: () => stampPage(),
    onSuccess: async (result, _variables, isSamePage) => {
      if (result.error) {
        showActionFailed("delete playlist", result);
        return;
      }
      showDeleted("Playlist");
      setShowDeleteDialog(false);
      // The Playlists tab renders from the cached list on arrival.
      queryClient.setQueryData<PlaylistsListData>([api.listKey], list =>
        withoutPlaylist(list, playlist.id),
      );
      void queryClient.invalidateQueries({ queryKey: [api.listKey] });
      // Observed until the page goes; removing them first refetches the deleted
      // one.
      if (isSamePage()) await navigate(api.index);
      queryClient.removeQueries({ queryKey: [api.detailsKey, playlist.id] });
      queryClient.removeQueries({ queryKey: [api.itemsKey, playlist.id] });
    },
    onError: () => {
      showActionFailed("delete playlist");
    },
  });
  return (
    <>
      <div className={cn("flex flex-wrap gap-2", className)}>
        <Button
          ref={editButtonRef}
          variant="ghost-muted"
          size="sm"
          onClick={() => setShowEditDialog(true)}
          aria-label="Edit playlist"
        >
          <Pencil className="size-4" aria-hidden="true" />
          <span>
            Edit<span className="hidden sm:inline"> Details</span>
          </span>
        </Button>
        <Button
          ref={deleteButtonRef}
          variant="ghost-destructive"
          size="sm"
          onClick={() => setShowDeleteDialog(true)}
          disabled={deleteMutation.isPending}
          aria-label="Delete playlist"
        >
          {deleteMutation.isPending ? (
            <Spinner />
          ) : (
            <Trash2 className="size-4" aria-hidden="true" />
          )}
          <span>
            Delete<span className="hidden sm:inline"> Playlist</span>
          </span>
        </Button>
      </div>
      <PlaylistFormDialog
        kind={kind}
        mode="edit"
        open={showEditDialog}
        onOpenChange={setShowEditDialog}
        playlist={playlist}
        restoreFocusRef={editButtonRef}
      />
      <ConfirmDialog
        open={showDeleteDialog}
        onOpenChange={setShowDeleteDialog}
        title="Delete playlist"
        description={
          <>
            Are you sure you want to delete &ldquo;{playlist.name}&rdquo;? This
            action cannot be undone.
          </>
        }
        confirmLabel="Delete"
        pendingLabel="Deleting..."
        pending={deleteMutation.isPending}
        restoreFocusRef={deleteButtonRef}
        onConfirm={() => deleteMutation.mutate()}
      />
    </>
  );
}
