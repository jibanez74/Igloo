import { useState, type RefObject } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { leaveWatchRoom } from "@/lib/api";
import { forgetWatchRoom } from "@/lib/query-opts";
import { showActionFailed, showSuccess } from "@/lib/toast-helpers";
import { usePageStamp } from "@/hooks/usePageStamp";
import ConfirmDialog from "@/components/shared/ConfirmDialog";
import { sessionEndedSince, sessionStamp } from "@/lib/session";

type LeaveWatchRoomDialogProps = {
  roomId: number;
  movieTitle: string;
  hostName: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onLeaveStart?: () => void;
  onLeaveError?: () => void;
  onLeft?: () => void | Promise<void>;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

export default function LeaveWatchRoomDialog({
  roomId,
  movieTitle,
  hostName,
  open,
  onOpenChange,
  onLeaveStart,
  onLeaveError,
  onLeft,
  restoreFocusRef,
}: LeaveWatchRoomDialogProps) {
  const queryClient = useQueryClient();
  const stampPage = usePageStamp();
  const [leaving, setLeaving] = useState(false);

  async function handleLeave() {
    setLeaving(true);
    onLeaveStart?.();
    let left = false;
    const session = sessionStamp();
    const isSamePage = stampPage();

    try {
      const res = await leaveWatchRoom(roomId);
      // The next reader's cache and page are not ours.
      if (sessionEndedSince(session)) return;
      if (res.error) {
        onLeaveError?.();
        showActionFailed("leave the watch room", res);
      } else {
        showSuccess("Left watch room", `"${movieTitle}" is off your list.`);
        left = true;
        try {
          await forgetWatchRoom(queryClient, roomId, isSamePage() ? onLeft : undefined);
        } catch (error) {
          console.error("LeaveWatchRoomDialog onLeft failed", error);
        }
      }
    } catch {
      onLeaveError?.();
      showActionFailed("leave the watch room");
    }

    setLeaving(false);
    if (left) {
      onOpenChange(false);
    }
  }
  return (
    <ConfirmDialog
      open={open}
      onOpenChange={onOpenChange}
      title="Leave watch room?"
      description={
        <>
          You will leave the room for{" "}
          <strong className="text-foreground">{movieTitle}</strong> and it will
          drop off your list. Only {hostName} can invite you back.
        </>
      }
      confirmLabel="Leave room"
      pendingLabel="Leaving room..."
      pending={leaving}
      restoreFocusRef={restoreFocusRef}
      onConfirm={() => void handleLeave()}
    />
  );
}
