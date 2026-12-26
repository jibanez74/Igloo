import type { RefObject } from "react";
import { Link } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import TmdbMoviePicker from "@/components/movies/TmdbMoviePicker";
import { restoreFocusOnClose } from "@/hooks/useDialogFocusRestore";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { createNotification } from "@/lib/api";
import { NOTIFICATION_TITLES } from "@/lib/constants";
import { catalogYear } from "@/lib/format";
import { authUserQueryOpts, invalidateNotifications } from "@/lib/query-opts";
import { showActionFailed, showCreated } from "@/lib/toast-helpers";
import type { TmdbSearchResultType } from "@/types/movies";

type RequestMovieDialogProps = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  restoreFocusRef?: RefObject<HTMLElement | null>;
};

export default function RequestMovieDialog({
  open,
  onOpenChange,
  restoreFocusRef,
}: RequestMovieDialogProps) {
  const queryClient = useQueryClient();
  const { data: authData } = useQuery(authUserQueryOpts());

  const mutation = useSessionMutation({
    networkMode: "always",
    mutationFn: ({ message }: { title: string; message: string }) =>
      createNotification({ title: NOTIFICATION_TITLES.MOVIE_REQUEST, message }),
    onSuccess: (response, { title }) => {
      if (response.error) {
        showActionFailed("send movie request", response);
        return;
      }

      // An admin's own bell shows the request without waiting for its poll.
      invalidateNotifications(queryClient);
      onOpenChange(false);
      window.setTimeout(() => {
        showCreated("Movie request", `"${title}" was sent to the admin notification queue.`);
      }, 0);
    },
    onError: () => {
      showActionFailed("send movie request");
    },
  });

  function handleConfirm(selectedResult: TmdbSearchResultType) {
    if (authData?.error !== false) {
      showActionFailed("send movie request", "Your account details are unavailable right now.");
      return;
    }

    const requester = authData.data.user;
    const releaseYear = catalogYear(selectedResult.release_date);
    const lines = [
      `Requester: ${requester.name} <${requester.email}>`,
      `Movie: ${selectedResult.title}`,
      releaseYear ? `Year: ${releaseYear}` : null,
      `TMDB ID: ${selectedResult.tmdb_id}`,
      `TMDB URL: https://www.themoviedb.org/movie/${selectedResult.tmdb_id}`,
    ].filter(Boolean);

    mutation.mutate({ title: selectedResult.title, message: lines.join("\n") });
  }
  return (
    <Dialog open={open} busy={mutation.isPending} onOpenChange={onOpenChange}>
      <DialogContent
        size="2xl"
        className="max-h-[85vh] overflow-y-auto"
        onCloseAutoFocus={restoreFocusOnClose(restoreFocusRef)}
      >
        <DialogHeader>
          <DialogTitle>Request Movie</DialogTitle>
          <DialogDescription>
            Search TMDB, pick the exact movie you want, and send the request to an admin.
          </DialogDescription>
        </DialogHeader>
        <TmdbMoviePicker
          confirmLabel="Send Request"
          confirmingLabel="Sending request…"
          confirming={mutation.isPending}
          initialTitle=""
          initialYear=""
          isResultBlocked={result => result.already_in_library}
          onConfirm={handleConfirm}
          renderResultMeta={result => {
            if (!result.already_in_library || result.library_movie_id == null) {
              return null;
            }
            return (
              <p className="text-primary">
                This movie is already in your library.
                {" "}
                <Link
                  to="/movies/$id"
                  params={{ id: String(result.library_movie_id) }}
                  // It would leave the page, and the dialog, during the request.
                  disabled={mutation.isPending}
                  className="underline decoration-primary/60 underline-offset-2 hover:text-primary"
                >
                  Open existing movie
                </Link>
              </p>
            );
          }}
        />
      </DialogContent>
    </Dialog>
  );
}
