import { useEffect, useRef, useState, type ComponentType, type RefObject } from "react";
import { useQuery, type QueryKey } from "@tanstack/react-query";
import { ArrowLeft, Heart, Plus, type LucideIcon } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import type { LibraryQueryOptions } from "@/components/shared/LibraryAllTab";
import LibraryEmptyState from "@/components/shared/LibraryEmptyState";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import PlaylistCard, { PlaylistCardSkeleton } from "@/components/shared/PlaylistCard";
import PlaylistFormDialog from "@/components/shared/PlaylistFormDialog";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import { focusDialogRestoreTarget } from "@/hooks/useDialogFocusRestore";
import { MUSIC_CARD_GRID_CLASS } from "@/lib/constants";
import { pluralize } from "@/lib/format";
import { apiErrorMessage, isApiFailure } from "@/lib/is-api-failure";
import type { PlaylistKind } from "@/lib/playlist-kinds";
import type { MoviePlaylistSummaryType } from "@/types/movies";
import type { PlaylistSummaryType } from "@/types/music";

// Switching views swaps the whole tab body, so the button that was pressed is
// gone; this says which control takes focus once the other view renders.
type FocusIntent = "enter-liked-from-toolbar" | "return-to-playlists";

/** What a liked view gets to lead back to the playlists. */
export type LikedViewBack = {
  focusIntentRef: RefObject<FocusIntent | null>;
  onExit: () => void;
};

type LibraryPlaylistsTabProps<
  TData extends { playlists: (PlaylistSummaryType | MoviePlaylistSummaryType)[] },
  TKey extends QueryKey,
> = {
  kind: PlaylistKind;
  queryOpts: LibraryQueryOptions<TData, TKey>;
  liked: boolean;
  /** Shows the liked view or the playlists, each from its first page. */
  onLikedChange: (liked: boolean) => Promise<void>;
  likedLabel: string;
  likedAriaLabel?: string;
  createAriaLabel?: string;
  emptyIcon: LucideIcon;
  emptyMessage: string;
  /** Announces the loaded count once the list lands. */
  announceCount?: boolean;
  /** Takes focus back from the liked view when the Liked button cannot. */
  fallbackFocusRef?: RefObject<HTMLButtonElement | null>;
  /** The liked view, shown in place of the playlists. */
  likedView: ComponentType<{ back: LikedViewBack }>;
};

/**
 * The music and movie Playlists tabs (design-system §3.2): the toolbar (the
 * count on the left, the liked view and "New playlist" on the right, rendered
 * in every state so both stay reachable), the playlist grid, and the liked
 * view in its place when the URL asks for it.
 */
export default function LibraryPlaylistsTab<
  TData extends { playlists: (PlaylistSummaryType | MoviePlaylistSummaryType)[] },
  TKey extends QueryKey,
>({
  kind,
  queryOpts,
  liked,
  onLikedChange,
  likedLabel,
  likedAriaLabel,
  createAriaLabel,
  emptyIcon,
  emptyMessage,
  announceCount = false,
  fallbackFocusRef,
  likedView: LikedView,
}: LibraryPlaylistsTabProps<TData, TKey>) {
  const [showCreate, setShowCreate] = useState(false);
  const createButtonRef = useRef<HTMLButtonElement | null>(null);
  const likedButtonRef = useRef<HTMLButtonElement | null>(null);
  const focusIntentRef = useRef<FocusIntent | null>(null);
  const { data, isLoading, isError, refetch } = useQuery({
    ...queryOpts,
    enabled: !liked,
  });

  const playlists = data?.error === false ? data.data.playlists : [];
  const loadFailed = isError || isApiFailure(data);

  // The toolbar renders while the list loads, so the Liked button can take
  // focus back as soon as this view mounts. An enter intent the liked view
  // never used (left before its page landed) is dropped here too.
  useEffect(() => {
    if (liked) return;
    const intent = focusIntentRef.current;
    focusIntentRef.current = null;
    if (intent !== "return-to-playlists") return;

    focusDialogRestoreTarget(likedButtonRef.current, fallbackFocusRef?.current);
  }, [fallbackFocusRef, liked]);

  if (liked) {
    return (
      <LikedView
        back={{
          focusIntentRef,
          onExit: () => {
            focusIntentRef.current = "return-to-playlists";
            void onLikedChange(false);
          },
        }}
      />
    );
  }

  let body = (
    <div className={MUSIC_CARD_GRID_CLASS}>
      {playlists.map(playlist => (
        <PlaylistCard key={playlist.id} playlist={playlist} />
      ))}
    </div>
  );

  if (isLoading) {
    body = (
      <SkeletonStatus label="Loading playlists">
        <div className={MUSIC_CARD_GRID_CLASS}>
          {Array.from({ length: 10 }).map((_, i) => (
            <PlaylistCardSkeleton key={i} />
          ))}
        </div>
      </SkeletonStatus>
    );
  } else if (loadFailed) {
    body = (
      <LoadErrorAlert
        message={apiErrorMessage(data, "Couldn’t load playlists.")}
        onRetry={() => void refetch()}
      />
    );
  } else if (playlists.length === 0) {
    body = <LibraryEmptyState icon={emptyIcon} message={emptyMessage} />;
  }

  return (
    <div>
      {announceCount && !isLoading && !loadFailed && (
        <LiveAnnouncer
          message={
            playlists.length === 0
              ? "No playlists yet"
              : `${pluralize(playlists.length, "playlist")} loaded`
          }
        />
      )}
      <div className="mb-5 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        {isLoading ? (
          <div className="flex h-5 items-center">
            <Skeleton pulse className="h-4 w-24" />
          </div>
        ) : (
          !loadFailed && (
            <span className="text-sm text-muted-foreground">
              {pluralize(playlists.length, "playlist")}
            </span>
          )
        )}
        <div className="flex flex-wrap gap-2 sm:ml-auto">
          <Button
            ref={likedButtonRef}
            variant="outline"
            shape="pill"
            onClick={() => {
              focusIntentRef.current = "enter-liked-from-toolbar";
              void onLikedChange(true);
            }}
            className="min-h-10"
            aria-label={likedAriaLabel}
          >
            <Heart className="size-4 shrink-0" aria-hidden="true" />
            {likedLabel}
          </Button>
          <Button
            ref={createButtonRef}
            variant="accent"
            shape="pill"
            onClick={() => setShowCreate(true)}
            className="min-h-10"
            aria-label={createAriaLabel}
          >
            <Plus className="size-4 shrink-0" aria-hidden="true" />
            New playlist
          </Button>
        </div>
      </div>

      {body}

      <PlaylistFormDialog
        kind={kind}
        mode="create"
        open={showCreate}
        onOpenChange={setShowCreate}
        restoreFocusRef={createButtonRef}
      />
    </div>
  );
}

type LikedViewBreadcrumbProps = {
  back: LikedViewBack;
  title: string;
  /** The count beside the title, once it is known. */
  count?: string;
  /** Holds focus off Back until it turns true (the movie view waits for its page). */
  ready?: boolean;
};

/**
 * The start of a liked view's toolbar: "← Playlists", a `/`, the view's
 * heading and its count. Entered from the toolbar's Liked button, Back takes
 * focus.
 */
export function LikedViewBreadcrumb({
  back: { focusIntentRef, onExit },
  title,
  count,
  ready = true,
}: LikedViewBreadcrumbProps) {
  const backButtonRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    if (!ready || focusIntentRef.current !== "enter-liked-from-toolbar") return;
    if (!backButtonRef.current) return;

    focusIntentRef.current = null;
    focusDialogRestoreTarget(backButtonRef.current);
  }, [focusIntentRef, ready]);

  return (
    <>
      <Button
        ref={backButtonRef}
        variant="link-muted"
        size="inline"
        onClick={onExit}
        aria-label="Back to playlists"
      >
        <ArrowLeft className="size-4" aria-hidden="true" />
        Playlists
      </Button>
      <span className="text-muted-foreground" aria-hidden="true">/</span>
      <h2 className="flex items-center gap-2 font-semibold text-foreground">
        <Heart className="size-4 fill-current text-destructive" aria-hidden="true" />
        {title}
      </h2>
      {count !== undefined && (
        <span className="text-sm text-muted-foreground">{count}</span>
      )}
    </>
  );
}
