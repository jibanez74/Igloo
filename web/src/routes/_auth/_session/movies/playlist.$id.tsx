import { buttonVariants } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { useRef } from "react";
import { createFileRoute, Link, stripSearchParams } from "@tanstack/react-router";
import { keepPreviousData, useQuery, useQueryClient } from "@tanstack/react-query";
import { useSessionMutation } from "@/hooks/useSessionMutation";
import { ArrowLeft, ListVideo, User } from "lucide-react";
import MovieCard from "@/components/movies/MovieCard";
import PlaylistMovieMenu from "@/components/movies/PlaylistMovieMenu";
import LibraryAllTab, { LibraryAllTabSkeleton } from "@/components/shared/LibraryAllTab";
import MediaDetailGuard from "@/components/shared/MediaDetailGuard";
import PlaylistOwnerActions from "@/components/shared/PlaylistOwnerActions";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import { removeMovieFromMoviePlaylist } from "@/lib/api";
import { moviePlaylistDetailsQueryOpts, moviePlaylistMoviesQueryOpts } from "@/lib/query-opts";
import {
  FOCUS_VISIBLE_RING_CLASS,
  MOTION_LOADING_STATE_CLASS,
  MOVIE_PLAYLIST_DEFAULT_SEARCH,
  MOVIES_PER_PAGE,
  MOVIES_PLAYLISTS_TAB_SEARCH,
  LIBRARY_NOUNS,
} from "@/lib/constants";
import { pluralize } from "@/lib/format";
import { invalidatePlaylistContents } from "@/lib/playlist-kinds";
import { showActionFailed, showRemoved } from "@/lib/toast-helpers";
import { cn } from "@/lib/utils";
import { unwrapString } from "@/lib/nullable";
import { parseRouteId } from "@/lib/route-id";
import { fallbackHead, missingHeadData, pagedTitle, routeHead } from "@/lib/route-head";
import { loadOnEntry, loadStatic } from "@/lib/route-loads";
import { moviePlaylistSearchSchema } from "@/lib/route-search";
import type { MoviePlaylistDetailResponseType } from "@/types/movies";

export const Route = createFileRoute("/_auth/_session/movies/playlist/$id")({
  validateSearch: moviePlaylistSearchSchema,
  search: { middlewares: [stripSearchParams(MOVIE_PLAYLIST_DEFAULT_SEARCH)] },
  loaderDeps: ({ search: { page, sort } }) => ({ page, sort }),
  loader: async ({ context, params, cause, deps: { page, sort } }) => {
    const id = parseRouteId(params.id);
    if (id == null) return { playlistName: null };

    const detailsLoad = loadStatic(context.queryClient, moviePlaylistDetailsQueryOpts(id));
    await loadOnEntry(cause, [
      detailsLoad,
      loadStatic(context.queryClient, moviePlaylistMoviesQueryOpts(id, page, MOVIES_PER_PAGE, sort)),
    ]);
    const details = await detailsLoad;
    if (details.error) return { playlistName: missingHeadData(details) };
    return { playlistName: details.data.playlist?.name ?? null };
  },
  head: ({ loaderData, match }) => {
    const name = loaderData?.playlistName;
    if (!name) return fallbackHead("Movie Playlist", name);
    return routeHead(pagedTitle(name, match.search.page), `Movie playlist: ${name}`);
  },
  pendingComponent: MoviePlaylistSkeleton,
  component: MoviePlaylistPage,
});

function MoviePlaylistPage() {
  const { id } = Route.useParams();
  const playlistId = parseRouteId(id);

  // A malformed id disables the query (zero sentinel); the guard rejects it.
  const { data, isPending, isError, refetch } = useQuery(
    moviePlaylistDetailsQueryOpts(playlistId ?? 0),
  );
  return (
    <MediaDetailGuard
      onRetry={() => void refetch()}
      id={playlistId}
      noun="playlist"
      back="moviePlaylists"
      isPending={isPending}
      isError={isError}
      data={data}
      payload={data?.error === false ? data.data : null}
      skeleton={<MoviePlaylistSkeleton />}
    >
      {(loaded, id) => <MoviePlaylistContent key={id} playlistId={id} data={loaded} />}
    </MediaDetailGuard>
  );
}

type MoviePlaylistContentProps = { playlistId: number; data: MoviePlaylistDetailResponseType };

function MoviePlaylistContent({ playlistId, data }: MoviePlaylistContentProps) {
  const { page, sort } = Route.useSearch();
  const navigate = Route.useNavigate();
  const queryClient = useQueryClient();
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const listHeadingRef = useRef<HTMLHeadingElement | null>(null);

  const { playlist, is_owner, can_edit, owner } = data;
  const desc = unwrapString(playlist.description);

  // LibraryAllTab runs the same options, so both share one request. The list
  // is read apart from the header, and the count above it is the list's own
  // once it is here, the last list's while a page or a sort loads.
  const listQueryOpts = moviePlaylistMoviesQueryOpts(playlistId, page, MOVIES_PER_PAGE, sort);
  const { data: listed } = useQuery({ ...listQueryOpts, placeholderData: keepPreviousData });
  const movieCount = listed?.error === false ? listed.data.total : data.movie_count;

  // Reversible, so no confirmation. The list, the header count and the
  // Playlists card all carry the count.
  const removeMutation = useSessionMutation({
    mutationFn: (movieId: number) => removeMovieFromMoviePlaylist(playlistId, movieId),
    onSuccess: async result => {
      if (result.error) {
        showActionFailed("remove movie", result);
        return;
      }
      showRemoved("Movie", "from playlist");
      await invalidatePlaylistContents(queryClient, "movie", [playlistId]);
      // Focus left with the card's menu trigger: keep it on the page.
      if (document.activeElement === document.body) {
        headingRef.current?.focus();
      }
    },
    onError: () => {
      showActionFailed("remove movie");
    },
  });
  return (
    <div className="min-w-0">
      <MoviePlaylistsBackLink />
      <header className="mb-8">
        <div className="flex items-start gap-3">
          <ListVideo className="mt-1 size-8 shrink-0 text-primary" aria-hidden="true" />
          <div className="min-w-0">
            <h1
              ref={headingRef}
              tabIndex={-1}
              className={cn(
                "rounded-sm text-2xl font-semibold tracking-tight text-foreground md:text-3xl",
                FOCUS_VISIBLE_RING_CLASS,
              )}
            >
              {playlist.name}
            </h1>
            {desc ? <p className="mt-2 text-muted-foreground">{desc}</p> : null}
            <p className="mt-2 text-sm text-muted-foreground">{pluralize(movieCount, "movie")}</p>
            {!is_owner && (
              <p className="mt-1 flex items-center gap-1.5 text-sm text-muted-foreground">
                <User className="size-4" aria-hidden="true" />
                <span>By {owner.name}</span>
              </p>
            )}
            {is_owner && (
              <PlaylistOwnerActions kind="movie" playlist={playlist} className="mt-4 -ml-2.5" />
            )}
          </div>
        </div>
      </header>
      <LibraryAllTab
        headingRef={listHeadingRef}
        queryOpts={listQueryOpts}
        getItems={data => data.movies}
        renderCard={movie => (
          <MovieCard
            movie={movie}
            actions={
              can_edit ? (
                <PlaylistMovieMenu
                  movieTitle={movie.title}
                  onRemove={() => removeMutation.mutate(movie.id)}
                  fallbackFocusRef={headingRef}
                  disabled={removeMutation.isPending && removeMutation.variables === movie.id}
                />
              ) : undefined
            }
          />
        )}
        currentPage={page}
        sort={sort}
        perPage={MOVIES_PER_PAGE}
        noun={LIBRARY_NOUNS.movie}
        emptyIcon={ListVideo}
        emptyMessage="No movies in this playlist yet."
        onPageChange={newPage =>
          navigate({ search: prev => ({ ...prev, page: newPage }), replace: true })
        }
        onSortToggle={() =>
          navigate({
            search: prev => ({ ...prev, sort: prev.sort === "asc" ? "desc" : "asc", page: 1 }),
            replace: true,
          })
        }
        toolbarStartSlot={
          <h2
            ref={listHeadingRef}
            tabIndex={-1}
            className="text-sm text-muted-foreground focus:outline-hidden"
          >
            Playlist movies
          </h2>
        }
      />
    </div>
  );
}

function MoviePlaylistsBackLink() {
  return (
    <Link
      to="/movies"
      search={MOVIES_PLAYLISTS_TAB_SEARCH}
      className={cn(buttonVariants({ variant: "link-muted", size: "inline" }), "mb-6")}
    >
      <ArrowLeft className="size-4" aria-hidden="true" />
      Movie playlists
    </Link>
  );
}

// The router's pending view and the guard's (§3.4). The back link works
// while loading.
function MoviePlaylistSkeleton() {
  return (
    <div className="min-w-0">
      <MoviePlaylistsBackLink />
      <SkeletonStatus label="Loading playlist" className={MOTION_LOADING_STATE_CLASS}>
        <div className="mb-8 flex items-start gap-3">
          <Skeleton className="mt-1 size-8 shrink-0" />
          <div className="min-w-0 flex-1 space-y-2">
            <Skeleton className="h-8 max-w-sm md:h-9" />
            <Skeleton className="h-5 w-24" />
          </div>
        </div>
        <div className="mb-5 min-h-8" />
        <LibraryAllTabSkeleton perPage={MOVIES_PER_PAGE} />
      </SkeletonStatus>
    </div>
  );
}
