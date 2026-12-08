import { useRef, useState } from "react";
import { createFileRoute, stripSearchParams } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Film, Grid3X3, Heart, ListVideo } from "lucide-react";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import MovieCard from "@/components/movies/MovieCard";
import LibraryAllTab from "@/components/shared/LibraryAllTab";
import LibraryGenresTab from "@/components/shared/LibraryGenresTab";
import LibraryMoreMenu, {
  RequestMediaMenuItem,
  RefreshLibraryMenuItem,
} from "@/components/shared/LibraryMoreMenu";
import LibraryPlaylistsTab, {
  LikedViewBreadcrumb,
  type LikedViewBack,
} from "@/components/shared/LibraryPlaylistsTab";
import LibraryStats from "@/components/shared/LibraryStats";
import LibraryTabs from "@/components/shared/LibraryTabs";
import { useContentFadeTransition } from "@/hooks/useContentFadeTransition";
import {
  MOVIES_PER_PAGE,
  LIBRARY_NOUNS,
  MOVIES_INDEX_DEFAULT_SEARCH,
} from "@/lib/constants";
import {
  likedMoviesQueryOpts,
  moviePlaylistsQueryOpts,
  moviesByGenreQueryOpts,
  moviesGenresQueryOpts,
  moviesLibraryQueryOpts,
  moviesStatsQueryOpts,
  tmdbStatusQueryOpts,
} from "@/lib/query-opts";
import { nounForCount } from "@/lib/format";
import { unwrapString } from "@/lib/nullable";
import RequestMovieDialog from "@/components/movies/RequestMovieDialog";
import {
  moviesSearchSchema,
  searchPatcher,
  type MoviesSearchParams,
} from "@/lib/route-search";
import { routeHead } from "@/lib/route-head";
import { loadOnEntry } from "@/lib/route-loads";
import PageHeader from "@/components/shared/PageHeader";

const MOVIES_HEAD = routeHead(
  "Movies",
  "Browse and organize your personal movie collection in your Igloo media library.",
);

export const Route = createFileRoute("/_auth/movies/")({
  head: () => MOVIES_HEAD,
  validateSearch: moviesSearchSchema,
  search: { middlewares: [stripSearchParams(MOVIES_INDEX_DEFAULT_SEARCH)] },
  loaderDeps: ({
    search: { allPage, sort, tab, genreId, genresPage, playlistsView, playlistsPage },
  }) => ({
    allPage,
    sort,
    tab,
    genreId,
    genresPage,
    playlistsView,
    playlistsPage,
  }),
  loader: async ({
    context,
    cause,
    deps: { allPage, sort, tab, genreId, genresPage, playlistsView, playlistsPage },
  }) => {
    const { queryClient } = context;
    // The stats sit above every tab; the rest warms only the tab on show.
    const promises: Promise<unknown>[] = [
      queryClient.query({ ...moviesStatsQueryOpts(), staleTime: "static" }),
    ];
    if (tab === "all") {
      promises.push(
        queryClient.query({
          ...moviesLibraryQueryOpts(allPage, MOVIES_PER_PAGE, sort),
          staleTime: "static",
        }),
      );
    }
    if (tab === "genres") {
      promises.push(queryClient.query({
        ...moviesGenresQueryOpts(),
        staleTime: "static",
      }));
      if (genreId != null && genreId > 0) {
        promises.push(
          queryClient.query({
            ...moviesByGenreQueryOpts(
              genreId,
              genresPage,
              MOVIES_PER_PAGE,
              sort,
            ),
            staleTime: "static",
          }),
        );
      }
    }
    if (tab === "playlists") {
      promises.push(
        playlistsView === "liked"
          ? queryClient.query({
              ...likedMoviesQueryOpts(playlistsPage, MOVIES_PER_PAGE, sort),
              staleTime: "static",
            })
          : queryClient.query({
              ...moviePlaylistsQueryOpts(),
              staleTime: "static",
            }),
      );
    }
    await loadOnEntry(cause, promises);
  },
  component: MoviesPage,
});

function MoviesPage() {
  const { tab, allPage, sort, genreId, genresPage, playlistsView } =
    Route.useSearch();
  const patchSearch = searchPatcher(Route.useNavigate(), "/movies");
  const genresTabTriggerRef = useRef<HTMLButtonElement | null>(null);
  const playlistsTabTriggerRef = useRef<HTMLButtonElement | null>(null);
  const fade = useContentFadeTransition();

  let content = (
    <LibraryAllTab
      queryOpts={moviesLibraryQueryOpts(allPage, MOVIES_PER_PAGE, sort)}
      getItems={data => data.movies}
      renderCard={movie => <MovieCard movie={movie} />}
      currentPage={allPage}
      sort={sort}
      perPage={MOVIES_PER_PAGE}
      noun={LIBRARY_NOUNS.movie}
      emptyIcon={Film}
      onPageChange={page => patchSearch({ allPage: page })}
      onSortToggle={() =>
        patchSearch(prev => ({
          sort: prev.sort === "asc" ? "desc" : "asc",
          allPage: 1,
        }))
      }
    />
  );

  if (tab === "genres") {
    content = (
      <LibraryGenresTab
        genresQueryOpts={moviesGenresQueryOpts()}
        getGenres={data =>
          data.genres.map(g => ({
            genre_id: g.genre_id,
            genre_tag: g.genre_tag,
            count: g.movie_count,
            backdrop_path: unwrapString(g.backdrop_path),
          }))
        }
        genresListLabel="Movie genres"
        itemsQueryOpts={moviesByGenreQueryOpts(
          genreId ?? 0,
          genresPage,
          MOVIES_PER_PAGE,
          sort,
        )}
        getItems={data => data.movies}
        renderCard={movie => <MovieCard movie={movie} />}
        genreId={genreId}
        genresPage={genresPage}
        sort={sort}
        perPage={MOVIES_PER_PAGE}
        noun={LIBRARY_NOUNS.movie}
        emptyIcon={Film}
        fallbackFocusRef={genresTabTriggerRef}
        onSelectGenre={id => patchSearch({ genreId: id, genresPage: 1 })}
        onClearGenre={() => patchSearch({ genreId: undefined, genresPage: 1 })}
        onPageChange={page => patchSearch({ genresPage: page })}
        onSortToggle={() =>
          patchSearch(prev => ({
            sort: prev.sort === "asc" ? "desc" : "asc",
            genresPage: 1,
          }))
        }
      />
    );
  }

  if (tab === "playlists") {
    content = (
      <LibraryPlaylistsTab
        kind="movie"
        queryOpts={moviePlaylistsQueryOpts()}
        liked={playlistsView === "liked"}
        onLikedChange={liked =>
          patchSearch({
            playlistsView: liked ? "liked" : undefined,
            playlistsPage: 1,
          })
        }
        likedLabel="Liked movies"
        emptyIcon={ListVideo}
        emptyMessage="No movie playlists yet. Use New playlist to group films."
        fallbackFocusRef={playlistsTabTriggerRef}
        likedView={LikedMovies}
      />
    );
  }

  // Opened from the More menu, the menu returns focus to its trigger; only
  // the playlists toolbar's Liked button moves it to Back to playlists.
  const openPlaylists = (view: MoviesSearchParams["playlistsView"]) =>
    fade.runTransition({
      shouldAnimate: tab !== "playlists",
      onTransition: () =>
        patchSearch({ tab: "playlists", playlistsView: view, playlistsPage: 1 }),
    });

  return (
    <div className="min-w-0">
      <PageHeader
        icon={Film}
        title="Movie Library"
        meta={
          <LibraryStats
            queryOpts={moviesStatsQueryOpts()}
            figures={[
              {
                icon: Film,
                label: "Movies",
                noun: LIBRARY_NOUNS.movie,
                getValue: data => data.total_movies,
              },
            ]}
          />
        }
        actions={
          <MoreMenu
            onOpenLikedMovies={() => openPlaylists("liked")}
            onOpenMoviePlaylists={() => openPlaylists(undefined)}
          />
        }
      />

      <LibraryTabs
        tabs={[
          { value: "all", label: "All Movies", icon: Grid3X3 },
          { value: "genres", label: "Genres", icon: Film, ref: genresTabTriggerRef },
          {
            value: "playlists",
            label: "Playlists",
            icon: ListVideo,
            ref: playlistsTabTriggerRef,
          },
        ]}
        value={tab}
        onChange={next =>
          patchSearch({
            tab: next,
            ...(next !== "playlists" ? { playlistsView: undefined } : {}),
          })
        }
        fade={fade}
        listClassName="grid-cols-3 sm:grid-cols-3"
      >
        {content}
      </LibraryTabs>
    </div>
  );
}

// ---------------------------------------------------------------------------
// More dropdown
// ---------------------------------------------------------------------------

type MoreMenuProps = {
  onOpenLikedMovies: () => void;
  onOpenMoviePlaylists: () => void;
};

function MoreMenu({
  onOpenLikedMovies,
  onOpenMoviePlaylists,
}: MoreMenuProps) {
  const moreOptionsButtonRef = useRef<HTMLButtonElement | null>(null);
  const [menuOpen, setMenuOpen] = useState(false);
  const [requestMovieOpen, setRequestMovieOpen] = useState(false);
  const { data: tmdbStatusData, isLoading: tmdbStatusLoading } = useQuery(
    tmdbStatusQueryOpts(),
  );
  const tmdbAvailable =
    tmdbStatusData?.error === false ? tmdbStatusData.data.available : false;

  return (
    <>
      <LibraryMoreMenu
        open={menuOpen}
        onOpenChange={setMenuOpen}
        triggerRef={moreOptionsButtonRef}
      >
        <DropdownMenuItem
          onClick={onOpenLikedMovies}
        >
          <Heart className="mr-2 size-4" aria-hidden="true" />
          Liked movies
        </DropdownMenuItem>
        <DropdownMenuItem
          onClick={onOpenMoviePlaylists}
        >
          <ListVideo className="mr-2 size-4" aria-hidden="true" />
          Movie playlists
        </DropdownMenuItem>
        <RefreshLibraryMenuItem
          library="movies"
          onSettled={() => setMenuOpen(false)}
        />
        <RequestMediaMenuItem
          label="Request Movie"
          provider="TMDB"
          available={tmdbAvailable}
          statusLoading={tmdbStatusLoading}
          onSelect={() => setRequestMovieOpen(true)}
        />
      </LibraryMoreMenu>

      {requestMovieOpen && (
        <RequestMovieDialog
          open={requestMovieOpen}
          onOpenChange={setRequestMovieOpen}
          restoreFocusRef={moreOptionsButtonRef}
        />
      )}
    </>
  );
}

const LIKED_MOVIE_NOUN = { singular: "liked movie", plural: "liked movies" };

function LikedMovies({ back }: { back: LikedViewBack }) {
  const { playlistsPage: page, sort } = Route.useSearch();
  const patchSearch = searchPatcher(Route.useNavigate(), "/movies");
  const queryOpts = likedMoviesQueryOpts(page, MOVIES_PER_PAGE, sort);
  // The same key LibraryAllTab runs below, so TanStack serves both from one
  // request; the page reads it only for the count beside the back link.
  const { data, isLoading } = useQuery(queryOpts);
  const total = data?.error === false ? data.data.total : 0;

  return (
    <LibraryAllTab
      queryOpts={queryOpts}
      getItems={data => data.movies}
      renderCard={movie => <MovieCard movie={movie} />}
      currentPage={page}
      sort={sort}
      perPage={MOVIES_PER_PAGE}
      noun={LIKED_MOVIE_NOUN}
      emptyIcon={Heart}
      onPageChange={page => patchSearch({ playlistsPage: page })}
      onSortToggle={() =>
        patchSearch(prev => ({
          sort: prev.sort === "asc" ? "desc" : "asc",
          playlistsPage: 1,
        }))
      }
      toolbarStartSlot={
        <LikedViewBreadcrumb
          back={back}
          title="Liked Movies"
          ready={!isLoading}
          count={
            data?.error === false
              ? `${total.toLocaleString()} ${nounForCount(total, LIBRARY_NOUNS.movie)}`
              : undefined
          }
        />
      }
    />
  );
}
