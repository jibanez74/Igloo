import { useState, type RefObject } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { deleteWatchRoom } from "@/lib/api";
import { forgetWatchRoom } from "@/lib/query-opts";
import { showActionFailed, showSuccess } from "@/lib/toast-helpers";
import { usePageStamp } from "@/hooks/usePageStamp";
import ConfirmDialog from "@/components/shared/ConfirmDialog";
import { sessionEndedSince, sessionStamp } from "@/lib/session";

type DeleteWatchRoomDialogProps = {
  roomId: number;
  movieTitle: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onDeleteStart?: () => void;
  onDeleteError?: () => void;
  onDeleted?: () => void | Promise<void>;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

export default function DeleteWatchRoomDialog({
  roomId,
  movieTitle,
  open,
  onOpenChange,
  onDeleteStart,
  onDeleteError,
  onDeleted,
  restoreFocusRef,
}: DeleteWatchRoomDialogProps) {
  const queryClient = useQueryClient();
  const stampPage = usePageStamp();
  const [deleting, setDeleting] = useState(false);

  async function handleDelete() {
    setDeleting(true);
    onDeleteStart?.();
    let deleteSucceeded = false;
    const session = sessionStamp();
    const isSamePage = stampPage();

    try {
      const res = await deleteWatchRoom(roomId);
      // The next reader's cache and page are not ours.
      if (sessionEndedSince(session)) return;
      if (res.error) {
        onDeleteError?.();
        showActionFailed("close watch room", res);
      } else {
        showSuccess("Watch room closed", `"${movieTitle}" is no longer available.`);
        deleteSucceeded = true;

        // The page must leave before the room's cache entry goes.
        try {
          await forgetWatchRoom(queryClient, roomId, isSamePage() ? onDeleted : undefined);
        } catch (error) {
          console.error("DeleteWatchRoomDialog onDeleted failed", error);
          showActionFailed(
            "finish closing watch room",
            "The room was closed, but the follow-up action failed.",
          );
        }
      }
    } catch {
      onDeleteError?.();
      showActionFailed("close watch room");
    }

    setDeleting(false);
    if (deleteSucceeded) {
      onOpenChange(false);
    }
  }
  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onOpenChange}
      title="Close watch room?"
      description={
        <>
          This will close the watch room for{" "}
          <strong className="text-foreground">{movieTitle}</strong> and remove
          all members. This action cannot be undone.
        </>
      }
      confirmLabel="Close room"
      pendingLabel="Closing room..."
      pending={deleting}
      restoreFocusRef={restoreFocusRef}
      onConfirm={() => void handleDelete()}
    />
  );
}
