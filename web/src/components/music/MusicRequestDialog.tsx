import type { ReactNode, RefObject } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import MusicRequestPicker, {
  type MusicRequestKind,
  type MusicRequestResult,
  type MusicRequestSearch,
} from "@/components/music/MusicRequestPicker";
import { focusDialogRestoreTarget } from "@/hooks/useDialogFocusRestore";
import { sessionEndedSince, sessionStamp } from "@/lib/session";
import { createNotification } from "@/lib/api";
import { NOTIFICATION_TITLES } from "@/lib/constants";
import {
  authUserQueryOpts,
  invalidateNotifications,
} from "@/lib/query-opts";
import { showActionFailed, showCreated } from "@/lib/toast-helpers";
import type { ApiResponseType } from "@/types/api";

const KIND_COPY = {
  album: {
    heading: "Request Album",
    description:
      "Search for the album, pick the one you want, and send the request to an admin.",
    notificationTitle: NOTIFICATION_TITLES.ALBUM_REQUEST,
    toastTitle: "Album request",
    failureAction: "send album request",
  },
  track: {
    heading: "Request Track",
    description:
      "Search Spotify, pick the exact track you want, and send the request to an admin.",
    notificationTitle: NOTIFICATION_TITLES.TRACK_REQUEST,
    toastTitle: "Track request",
    failureAction: "send track request",
  },
} as const;

type MusicRequestDialogProps<T extends MusicRequestResult> = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
  kind: Exclude<MusicRequestKind, "musician">;
  searchFn: (
    body: MusicRequestSearch,
  ) => Promise<ApiResponseType<{ results: T[] }>>;
  getResultId: (result: T) => string;
  getProviderLine: (result: T) => string;
  getTitleSuffix: (result: T) => string;
  renderDetails?: (result: T) => ReactNode;
  renderResultMeta?: (result: T) => ReactNode;
  /**
   * The lines describing the thing itself and where it was found, after the
   * requester — falsy entries are dropped.
   */
  buildDetailLines: (result: T) => (string | null)[];
  /**
   * A chance to handle the result without sending a request; return true when
   * it did. Albums already in the library open instead of being requested.
   */
  interceptConfirm?: (result: T) => boolean;
};

/**
 * "Request Album" / "Request Track": search, pick one result, and file it in
 * the admin notification queue. Albums are searched on MusicBrainz, then on
 * Spotify when MusicBrainz finds none; tracks on Spotify. The two differ only
 * in what they call the thing and which lines describe it.
 */
export default function MusicRequestDialog<T extends MusicRequestResult>({
  open,
  onOpenChange,
  restoreFocusRef,
  kind,
  searchFn,
  getResultId,
  getProviderLine,
  getTitleSuffix,
  renderDetails,
  renderResultMeta,
  buildDetailLines,
  interceptConfirm,
}: MusicRequestDialogProps<T>) {
  const queryClient = useQueryClient();
  const { data: authData } = useQuery(authUserQueryOpts());
  const copy = KIND_COPY[kind];

  async function handleConfirm(selectedResult: T) {
    if (interceptConfirm?.(selectedResult)) return;

    if (authData?.error !== false) {
      showActionFailed(
        copy.failureAction,
        "Your account details are unavailable right now.",
      );
      return;
    }

    const requester = authData.data.user;
    const lines = [
      `Requester: ${requester.name} <${requester.email}>`,
      ...buildDetailLines(selectedResult),
    ].filter(Boolean);

    const session = sessionStamp();
    const response = await createNotification({
      title: copy.notificationTitle,
      message: lines.join("\n"),
    });
    // Signed out meanwhile: the next reader's page is not ours to toast on.
    if (sessionEndedSince(session)) return;

    if (response.error) {
      showActionFailed(copy.failureAction, response);
      return;
    }

    // An admin's own bell shows the request without waiting for its poll.
    invalidateNotifications(queryClient);
    showCreated(
      copy.toastTitle,
      `"${selectedResult.title}" was sent to the admin notification queue.`,
    );
    onOpenChange(false);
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
          <DialogDescription>
            {copy.description}
          </DialogDescription>
        </DialogHeader>

        <MusicRequestPicker
          kind={kind}
          confirmLabel="Send Request"
          initialTitle=""
          searchFn={searchFn}
          onConfirm={handleConfirm}
          getResultId={getResultId}
          getProviderLine={getProviderLine}
          getTitleSuffix={getTitleSuffix}
          renderDetails={renderDetails}
          renderResultMeta={renderResultMeta}
        />
      </DialogContent>
    </Dialog>
  );
}
