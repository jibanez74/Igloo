import { lazy, Suspense, useRef, useState, useTransition } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { restoreOptimistic, writeOptimistically } from "@/lib/optimistic";
import { Link } from "@tanstack/react-router";
import {
  Play,
  MoreVertical,
  Info,
  ListPlus,
  Radio,
  Settings2,
  Pencil,
  Trash2,
  Check,
} from "lucide-react";
import { Spinner } from "@/components/ui/spinner";
import { Button, buttonVariants } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import MovieLikeButton from "@/components/movies/MovieLikeButton";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import { setMovieWatched } from "@/lib/api";
import { BUSY_CONTROL_CLASS } from "@/lib/constants";
import { movieMediaRef } from "@/lib/media-ref";
import { movieWatchProgressQueryOpts } from "@/lib/query-opts";
import { playbackSettingsToPlaySearch } from "@/lib/route-search";
import { showActionFailed } from "@/lib/toast-helpers";
import { cn } from "@/lib/utils";
import { refreshWatchQueries } from "@/lib/video-playback-exit";
import type { ApiResponseType } from "@/types/api";
import type { LibraryMovieDetailsMovieType } from "@/types/movies";
import type { PlaybackSettings, WatchProgressType } from "@/types/playback";
import type { AuthUser } from "@/types/user";

type MovieDetailsHeroActionsProps = {
  movieId: number;
  movie: LibraryMovieDetailsMovieType;
  movieTitle: string;
  user: AuthUser | null;
  playbackSettings: PlaybackSettings;
  onPlaybackSettingsChange: (settings: PlaybackSettings) => void;
  playbackSettingsOpen: boolean;
  onPlaybackSettingsOpenChange: (open: boolean) => void;
  technicalDetailsOpen: boolean;
  onTechnicalDetailsOpenChange: (open: boolean) => void;
  editOpen: boolean;
  onEditOpenChange: (open: boolean) => void;
  deleteOpen: boolean;
  onDeleteOpenChange: (open: boolean) => void;
};

const loadPlaybackSettingsDialog = () => import("@/components/movies/PlaybackSettingsDialog");
const loadTechnicalDetailsDialog = () => import("@/components/movies/TechnicalDetailsDialog");
const loadEditMovieDialog = () => import("@/components/movies/EditMovieDialog");
const loadDeleteMovieDialog = () => import("@/components/movies/DeleteMovieDialog");
const loadCreateWatchRoomDialog = () => import("@/components/watch-room/CreateWatchRoomDialog");
const loadAddToPlaylistDialog = () => import("@/components/shared/AddToPlaylistDialog");

const PlaybackSettingsDialog = lazy(loadPlaybackSettingsDialog);
const TechnicalDetailsDialog = lazy(loadTechnicalDetailsDialog);
const EditMovieDialog = lazy(loadEditMovieDialog);
const DeleteMovieDialog = lazy(loadDeleteMovieDialog);
const CreateWatchRoomDialog = lazy(loadCreateWatchRoomDialog);
const AddToPlaylistDialog = lazy(loadAddToPlaylistDialog);

const emptyWatchProgress = (): WatchProgressType => ({
  progress_sec: null,
  duration_sec: null,
  watched: false,
  updated_at: null,
});

/** Marking watched clears the position, as the server does. */
function withWatched(
  previous: ApiResponseType<WatchProgressType> | undefined,
  watched: boolean,
): ApiResponseType<WatchProgressType> {
  const progress = previous?.error === false ? previous.data : emptyWatchProgress();
  return {
    error: false,
    data: { ...progress, progress_sec: watched ? 0 : progress.progress_sec, watched },
  };
}

export default function MovieDetailsHeroActions({
  movieId,
  movie,
  movieTitle,
  user,
  playbackSettings,
  onPlaybackSettingsChange,
  playbackSettingsOpen,
  onPlaybackSettingsOpenChange,
  technicalDetailsOpen,
  onTechnicalDetailsOpenChange,
  editOpen,
  onEditOpenChange,
  deleteOpen,
  onDeleteOpenChange,
}: MovieDetailsHeroActionsProps) {
  const queryClient = useQueryClient();
  const playButtonRef = useRef<HTMLAnchorElement | null>(null);
  const moreOptionsButtonRef = useRef<HTMLButtonElement | null>(null);
  const [playbackFormResetKey, setPlaybackFormResetKey] = useState(0);
  const [createWatchRoomOpen, setCreateWatchRoomOpen] = useState(false);
  const [addToPlaylistOpen, setAddToPlaylistOpen] = useState(false);
  // Pending while a dialog's chunk loads, which on a slow line can be seen.
  const [dialogLoading, startOpening] = useTransition();

  // A second choice meanwhile would open two dialogs.
  const openFromMenu = (open: () => void) => {
    if (!dialogLoading) startOpening(open);
  };

  const preloadMoreOptionsDialogs = () => {
    void loadPlaybackSettingsDialog();
    void loadTechnicalDetailsDialog();
    void loadCreateWatchRoomDialog();
    void loadAddToPlaylistDialog();
    if (user?.is_admin) {
      void loadEditMovieDialog();
      void loadDeleteMovieDialog();
    }
  };

  const handlePlaybackSettingsOpenChange = (next: boolean) => {
    if (next) {
      setPlaybackFormResetKey(k => k + 1);
    }
    onPlaybackSettingsOpenChange(next);
  };
  const watchProgressQuery = movieWatchProgressQueryOpts(movieId);
  const watchProgressKey = watchProgressQuery.queryKey;
  const { data: watchProgressData, isLoading: watchProgressLoading } = useQuery(watchProgressQuery);
  const isWatched = watchProgressData?.error === false ? watchProgressData.data.watched : false;

  const watchedMutation = useSessionMutation({
    mutationFn: (nextWatched: boolean) => setMovieWatched(movieId, nextWatched),
    onMutate: (nextWatched: boolean, _context, session) =>
      writeOptimistically(queryClient, watchProgressKey, session, previous =>
        withWatched(previous, nextWatched),
      ),
    onError: (_err, _nextWatched, snapshot) => {
      restoreOptimistic(queryClient, watchProgressKey, snapshot);
      showActionFailed("update watched status");
    },
    onSuccess: (res, _nextWatched, snapshot) => {
      if (res.error) {
        restoreOptimistic(queryClient, watchProgressKey, snapshot);
        showActionFailed("update watched status", res);
        return;
      }

      queryClient.setQueryData(watchProgressKey, previous =>
        withWatched(previous, res.data.watched),
      );

      void refreshWatchQueries(queryClient, movieMediaRef(movieId), { refetchType: "active" });
    },
  });
  return (
    // Below `sm` a 2x2 grid, so no action wraps alone or clips (§3.2).
    <div className="mt-6 grid grid-cols-2 gap-2 sm:flex sm:flex-wrap sm:items-center sm:justify-center sm:gap-3 lg:justify-start">
      <Link
        ref={playButtonRef}
        to="/movies/$id/play"
        params={{ id: String(movieId) }}
        search={playbackSettingsToPlaySearch(playbackSettings)}
        className={cn(buttonVariants({ variant: "accent", size: "xl" }), "touch-manipulation")}
      >
        <Play className="size-4 fill-current" aria-hidden="true" />
        Play
      </Link>
      <Button
        variant="outline"
        size="xl"
        onClick={(e) => {
          e.preventDefault();
          e.stopPropagation();
          watchedMutation.mutate(!isWatched);
        }}
        disabled={watchedMutation.isPending || watchProgressLoading}
        className="touch-manipulation px-3 font-semibold sm:px-6"
        aria-pressed={isWatched}
      >
        <Check className={cn("size-4", isWatched && "text-success!")} aria-hidden="true" />
        {isWatched ? "Watched" : "Watch"}
        {watchedMutation.isPending && <Spinner tone="success" aria-hidden="true" />}
      </Button>
      <MovieLikeButton movieId={movieId} />
      <DropdownMenu>
        <DropdownMenuTrigger
          ref={moreOptionsButtonRef}
          className={cn(
            buttonVariants({ variant: "outline", size: "xl" }),
            "touch-manipulation",
            dialogLoading && BUSY_CONTROL_CLASS,
          )}
          aria-label="More options"
          aria-busy={dialogLoading || undefined}
          onFocus={preloadMoreOptionsDialogs}
          onPointerDown={preloadMoreOptionsDialogs}
          onPointerEnter={preloadMoreOptionsDialogs}
        >
          <MoreVertical className="size-4" aria-hidden="true" />
          <span className="sm:hidden">More</span>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          <DropdownMenuItem
            onSelect={() => openFromMenu(() => handlePlaybackSettingsOpenChange(true))}
          >
            <Settings2 className="size-4" aria-hidden="true" />
            Playback Settings
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => openFromMenu(() => setCreateWatchRoomOpen(true))}>
            <Radio className="size-4" aria-hidden="true" />
            Watch Together
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={() => openFromMenu(() => setAddToPlaylistOpen(true))}>
            <ListPlus className="size-4" aria-hidden="true" />
            Add to Playlist
          </DropdownMenuItem>
          {user?.is_admin && (
            <DropdownMenuItem onSelect={() => openFromMenu(() => onEditOpenChange(true))}>
              <Pencil className="size-4" aria-hidden="true" />
              Edit
            </DropdownMenuItem>
          )}
          <DropdownMenuItem onSelect={() => openFromMenu(() => onTechnicalDetailsOpenChange(true))}>
            <Info className="size-4" aria-hidden="true" />
            Technical Details
          </DropdownMenuItem>
          {user?.is_admin && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem
                onSelect={() => openFromMenu(() => onDeleteOpenChange(true))}
                variant="destructive"
              >
                <Trash2 className="size-4" aria-hidden="true" />
                Delete
              </DropdownMenuItem>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
      {dialogLoading && <LiveAnnouncer message="Loading…" />}
      {/* The dialogs are lazy. Each opens in a transition, under a Suspense
          that is always mounted: React holds a shown fallback for 300 ms, and
          the closing menu gives focus back to its button before that. */}
      <Suspense fallback={null}>
        {playbackSettingsOpen && (
          <PlaybackSettingsDialog
            movieId={movieId}
            open={playbackSettingsOpen}
            onOpenChange={handlePlaybackSettingsOpenChange}
            settings={playbackSettings}
            onSave={settings => {
              onPlaybackSettingsChange(settings);
              handlePlaybackSettingsOpenChange(false);
            }}
            restoreFocusRef={moreOptionsButtonRef}
            formResetKey={playbackFormResetKey}
          />
        )}
        {createWatchRoomOpen && (
          <CreateWatchRoomDialog
            movieId={movieId}
            movieTitle={movieTitle}
            playbackSettings={playbackSettings}
            open={createWatchRoomOpen}
            onOpenChange={setCreateWatchRoomOpen}
            restoreFocusRef={moreOptionsButtonRef}
          />
        )}
        {addToPlaylistOpen && (
          <AddToPlaylistDialog
            kind="movie"
            itemId={movieId}
            itemTitle={movieTitle}
            open={addToPlaylistOpen}
            onOpenChange={setAddToPlaylistOpen}
            restoreFocusRef={moreOptionsButtonRef}
          />
        )}
        {user?.is_admin && editOpen && (
          <EditMovieDialog
            key={movieId}
            movieId={movieId}
            movie={movie}
            open={editOpen}
            onOpenChange={onEditOpenChange}
            restoreFocusRef={moreOptionsButtonRef}
          />
        )}
        {technicalDetailsOpen && (
          <TechnicalDetailsDialog
            movieId={movieId}
            open={technicalDetailsOpen}
            onOpenChange={onTechnicalDetailsOpenChange}
            restoreFocusRef={moreOptionsButtonRef}
          />
        )}
        {user?.is_admin && deleteOpen && (
          <DeleteMovieDialog
            movieId={movieId}
            movieTitle={movieTitle}
            open={deleteOpen}
            onOpenChange={onDeleteOpenChange}
            restoreFocusRef={moreOptionsButtonRef}
          />
        )}
      </Suspense>
    </div>
  );
}
