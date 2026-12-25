import { useState, type RefObject } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useQueryClient } from "@tanstack/react-query";
import { usePageStamp } from "@/hooks/usePageStamp";
import { deleteMovie } from "@/lib/api";
import { invalidateLibraryQueries } from "@/lib/library-cache";
import { libraryMovieDetailsQueryOpts } from "@/lib/query-opts";
import { sessionEndedSince, sessionStamp } from "@/lib/session";
import { showActionFailed, showDeleted } from "@/lib/toast-helpers";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import ConfirmDialog from "@/components/shared/ConfirmDialog";

type Props = {
  movieId: number;
  movieTitle: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

export default function DeleteMovieDialog({
  movieId,
  movieTitle,
  open,
  onOpenChange,
  restoreFocusRef,
}: Props) {
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const stampPage = usePageStamp();
  const [deleteFile, setDeleteFile] = useState(false);
  const [deleting, setDeleting] = useState(false);

  async function handleDelete() {
    setDeleting(true);

    let deleted = false;
    const session = sessionStamp();
    const isSamePage = stampPage();
    try {
      const res = await deleteMovie(movieId, deleteFile);
      // The next reader's cache and page are not ours.
      if (sessionEndedSince(session)) return;

      if (res.error) {
        showActionFailed("delete movie", res);
      } else {
        deleted = true;
      }
    } catch {
      showActionFailed("delete movie");
    }

    setDeleting(false);
    if (!deleted) return;

    queryClient.removeQueries({ queryKey: libraryMovieDetailsQueryOpts(movieId).queryKey });
    showDeleted(`"${movieTitle}"`);
    if (isSamePage()) {
      onOpenChange(false);
      // Leave first, so the deleted movie's queries never refetch into a 404.
      try {
        await navigate({ to: "/" });
      } catch {
        // A failed navigation leaves the reader here; the lists still go stale.
      }
    }
    invalidateLibraryQueries(queryClient, "movies");
  }
  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onOpenChange}
      title="Delete Movie"
      description={
        <>
          Are you sure you want to delete{" "}
          <strong className="text-foreground">{movieTitle}</strong>? This action
          cannot be undone.
        </>
      }
      confirmLabel="Delete"
      pendingLabel="Deleting..."
      pending={deleting}
      restoreFocusRef={restoreFocusRef}
      onConfirm={() => void handleDelete()}
    >
      <div className="flex items-center gap-2 py-2">
        <Checkbox
          id="delete-file"
          checked={deleteFile}
          busy={deleting}
          onCheckedChange={(checked) => setDeleteFile(checked === true)}
        />
        <Label htmlFor="delete-file" tone="muted" className="text-sm">
          Also delete the movie file from disk
        </Label>
      </div>
    </ConfirmDialog>
  );
}
