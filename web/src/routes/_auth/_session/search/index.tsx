import { useRef } from "react";
import { Skeleton } from "@/components/ui/skeleton";
import { createFileRoute, Link, redirect, stripSearchParams } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Search, Film, Tv, Disc3, User, Music } from "lucide-react";
import { type LibraryNoun } from "@/components/shared/LibraryAllTab";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import LibraryPagination from "@/components/shared/LibraryPagination";
import LibraryTabs, { type LibraryTab } from "@/components/shared/LibraryTabs";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import { PosterCardSkeleton } from "@/components/shared/PosterCard";
import MovieCard from "@/components/movies/MovieCard";
import ShowCard from "@/components/shows/ShowCard";
import AlbumCard from "@/components/music/AlbumCard";
import MusicianCard from "@/components/music/MusicianCard";
import TrackItem from "@/components/music/TrackItem";
import { useContentFadeTransition } from "@/hooks/useContentFadeTransition";
import { useAudioPlayerActions } from "@/hooks/useAudioPlayerActions";
import { useTrackPlaybackMatcher } from "@/hooks/useTrackPlaybackMatcher";
import { trackRowProps } from "@/lib/track-row-props";
import { apiErrorMessage } from "@/lib/is-api-failure";
import { searchAllQueryOpts, searchCategoryQueryOpts } from "@/lib/query-opts";
import {
  FOCUS_VISIBLE_RING_CLASS,
  LIBRARY_POSTER_GRID_CLASS,
  SEARCH_PER_PAGE,
  TRACK_LIST_CONTAINER_CLASS,
  LIBRARY_NOUNS,
  SEARCH_INDEX_DEFAULT_SEARCH,
} from "@/lib/constants";
import { cn } from "@/lib/utils";
import { scrollWindowToTop } from "@/lib/motion";
import type { PagedSearchTab, SearchCategoryData, SearchTab } from "@/types/search";
import type { TrackListItemType } from "@/types/music";
import { searchPatcher, searchSearchSchema } from "@/lib/route-search";
import { nounForCount, pluralize } from "@/lib/format";
import { pagedTitle, routeHead } from "@/lib/route-head";
import { loadOnEntry, loadStatic } from "@/lib/route-loads";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import PageHeader from "@/components/shared/PageHeader";

const SEARCH_TAB_NOUNS: Record<PagedSearchTab, LibraryNoun> = {
  movies: LIBRARY_NOUNS.movie,
  shows: LIBRARY_NOUNS.show,
  albums: LIBRARY_NOUNS.album,
  musicians: LIBRARY_NOUNS.musician,
  tracks: LIBRARY_NOUNS.track,
};

function redirectToLastSearchPage({ q, tab, requestedPage, totalPages }: {
  q: string;
  tab: PagedSearchTab;
  requestedPage: number;
  totalPages: number;
}) {
  if (totalPages === 0 || requestedPage <= totalPages) {
    return;
  }

  throw redirect({ to: "/search", search: { q, tab, page: totalPages }, replace: true });
}

const SEARCH_HEAD = routeHead("Search");

export const Route = createFileRoute("/_auth/_session/search/")({
  validateSearch: searchSearchSchema,
  search: { middlewares: [stripSearchParams(SEARCH_INDEX_DEFAULT_SEARCH)] },
  loaderDeps: ({ search: { q, tab, page } }) => ({ q, tab, page }),
  loader: async ({ context, cause, deps: { q, tab, page } }) => {
    const trimmed = q.trim();
    if (!trimmed) return;

    const { queryClient } = context;
    if (tab === "all") {
      await loadOnEntry(cause, [loadStatic(queryClient, searchAllQueryOpts(trimmed))]);
      return;
    }

    const results = loadStatic(queryClient, searchCategoryQueryOpts(tab, trimmed, page, SEARCH_PER_PAGE));
    // Only an entered URL can be out of range.
    if (cause === "stay") {
      await loadOnEntry(cause, [results]);
      return;
    }

    const result = await results;

    if (!result.error) {
      redirectToLastSearchPage({
        q: trimmed,
        tab,
        requestedPage: page,
        totalPages: result.data.total_pages,
      });
    }
  },
  head: ({ match }) => {
    const { q, tab, page } = match.search;
    const trimmed = q.trim();
    if (!trimmed) return SEARCH_HEAD;

    const label = RESULT_TABS.find(({ value }) => value === tab)?.label;
    const title = `Search: ${trimmed}`;
    return routeHead(
      label ? pagedTitle(`${title} in ${label}`, page) : title,
      `Search results in your Igloo library for "${trimmed}".`,
    );
  },
  component: SearchPage,
});

const RESULT_TABS: readonly LibraryTab<PagedSearchTab>[] = [
  { value: "movies", label: "Movies", icon: Film },
  { value: "shows", label: "Shows", icon: Tv },
  { value: "albums", label: "Albums", icon: Disc3 },
  { value: "musicians", label: "Musicians", icon: User },
  { value: "tracks", label: "Tracks", icon: Music },
];

const SEARCH_TABS: readonly LibraryTab<SearchTab>[] = [
  { value: "all", label: "All", icon: Search },
  ...RESULT_TABS,
];

/** How each kind draws its results, in its own tab and in its All section. */
const RESULT_GRIDS: {
  [K in PagedSearchTab]: (items: SearchCategoryData[K]["results"]) => React.ReactNode;
} = {
  movies: items => (
    <div className={LIBRARY_POSTER_GRID_CLASS}>
      {items.map(movie => <MovieCard key={movie.id} movie={movie} />)}
    </div>
  ),
  shows: items => (
    <div className={LIBRARY_POSTER_GRID_CLASS}>
      {items.map(show => <ShowCard key={show.id} show={show} />)}
    </div>
  ),
  albums: items => (
    <div className={LIBRARY_POSTER_GRID_CLASS}>
      {items.map(album => <AlbumCard key={album.id} album={album} />)}
    </div>
  ),
  musicians: items => (
    <div className={LIBRARY_POSTER_GRID_CLASS}>
      {items.map(musician => <MusicianCard key={musician.id} musician={musician} />)}
    </div>
  ),
  tracks: items => <TracksResultsList tracks={items} />,
};

function renderResults<K extends PagedSearchTab>(kind: K, items: SearchCategoryData[K]["results"]) {
  return RESULT_GRIDS[kind](items);
}

function SearchPage() {
  const { q, tab, page } = Route.useSearch();
  const patchSearch = searchPatcher(Route.useNavigate(), "/search");
  const trimmed = q.trim();
  const fade = useContentFadeTransition();

  if (!trimmed) {
    return (
      <div className="min-w-0">
        <PageHeader
          icon={Search}
          title="Search"
          description="Type a query in the search bar above to find movies, shows, albums, musicians, and tracks in your library."
        />
      </div>
    );
  }
  return (
    <div className="min-w-0">
      <PageHeader
        icon={Search}
        title={
          <>
            Search results for{" "}
            <span className="text-primary">&lsquo;{trimmed}&rsquo;</span>
          </>
        }
      />
      <LibraryTabs
        tabs={SEARCH_TABS}
        value={tab}
        onChange={next => patchSearch({ tab: next, page: 1 })}
        fade={fade}
        listClassName="grid-cols-2 sm:grid-cols-3 lg:grid-cols-6"
      >
        {tab === "all" ? (
          <AllResultsTab q={trimmed} />
        ) : (
          <CategoryResultsTab kind={tab} q={trimmed} page={page} />
        )}
      </LibraryTabs>
    </div>
  );
}

function AllResultsTab({ q }: { q: string }) {
  const { data, isPending, isError, refetch } = useQuery(searchAllQueryOpts(q));

  if (isPending) {
    return <AllResultsSkeleton />;
  }

  if (isError || data.error) {
    return (
      <LoadErrorAlert
        message={apiErrorMessage(data, "Couldn’t run that search.")}
        onRetry={() => void refetch()}
      />
    );
  }

  const { movies, shows, albums, musicians, tracks } = data.data;
  const totalAll = movies.total + shows.total + albums.total + musicians.total + tracks.total;

  const announcement =
    totalAll === 0
      ? `No results for ${q}`
      : `${totalAll.toLocaleString()} results for ${q}: ${pluralize(movies.total, "movie")}, ${pluralize(shows.total, "show")}, ${pluralize(albums.total, "album")}, ${pluralize(musicians.total, "musician")}, ${pluralize(tracks.total, "track")}`;

  if (totalAll === 0) {
    return <><LiveAnnouncer message={announcement} announcementKey={q} /><EmptyResults q={q} /></>;
  }
  return (
    <div className="space-y-10">
      <LiveAnnouncer message={announcement} announcementKey={q} />
      {RESULT_TABS.map(({ value: kind, label, icon: Icon }) => {
        const { total, results } = data.data[kind];
        if (total === 0) return null;
        return (
          <AllSection
            key={kind}
            icon={<Icon className="size-5 text-primary" aria-hidden="true" />}
            title={label}
            total={total}
            resultCount={results.length}
            tab={kind}
            q={q}
          >
            {renderResults(kind, results)}
          </AllSection>
        );
      })}
    </div>
  );
}

type AllSectionProps = {
  icon: React.ReactNode;
  title: string;
  total: number;
  resultCount: number;
  tab: SearchTab;
  q: string;
  children: React.ReactNode;
};

function AllSection({
  icon,
  title,
  total,
  resultCount,
  tab,
  q,
  children,
}: AllSectionProps) {
  const showSeeAll = total > resultCount;
  return (
    <section aria-label={`${title} results`}>
      <div className="mb-4 flex flex-wrap items-center justify-between gap-2">
        <h2 className="flex items-center gap-2 text-xl font-semibold text-foreground">
          {icon}
          <span>{title}</span>
          <span className="text-sm font-normal text-muted-foreground">
            ({total.toLocaleString()})
          </span>
        </h2>
        {showSeeAll && (
          <Link
            to="/search"
            search={{ q, tab, page: 1 }}
            className={cn(
              "rounded-sm text-sm font-medium text-primary hover:underline",
              FOCUS_VISIBLE_RING_CLASS,
            )}
          >
            See all {total.toLocaleString()} {title.toLowerCase()} →
          </Link>
        )}
      </div>
      {children}
    </section>
  );
}

type CategoryResultsTabProps = { kind: PagedSearchTab; q: string; page: number };

function CategoryResultsTab({ kind, q, page }: CategoryResultsTabProps) {
  const patchSearch = searchPatcher(Route.useNavigate(), "/search");
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  const { data, isPending, isError, refetch } = useQuery(
    searchCategoryQueryOpts(kind, q, page, SEARCH_PER_PAGE),
  );

  // The pagination leaves the page while the next one loads, and would take
  // focus with it. The heading is there in every state.
  const handlePageChange = (newPage: number) => {
    void patchSearch({ page: newPage });
    headingRef.current?.focus({ preventScroll: true });
    scrollWindowToTop();
  };

  const loaded = !isError && data?.error === false ? data.data : undefined;
  const hasResults = loaded !== undefined && loaded.results.length > 0;
  const hasMultiplePages = hasResults && loaded.total_pages > 1;
  const noun = SEARCH_TAB_NOUNS[kind];

  const getAnnouncement = ({
    results,
    total,
    page: currentPage,
    total_pages: totalPages,
  }: SearchCategoryData[PagedSearchTab]) => {
    if (results.length === 0) return `No ${kind} match ${q}`;
    return `Showing ${results.length} ${nounForCount(results.length, noun)}, page ${currentPage} of ${totalPages}, ${total.toLocaleString()} total`;
  };

  const renderBody = () => {
    if (isPending) return <CategorySkeleton />;

    if (!loaded) {
      return (
        <LoadErrorAlert
          message={apiErrorMessage(data, `Couldn’t load ${kind}.`)}
          onRetry={() => void refetch()}
        />
      );
    }

    if (!hasResults) {
      return (
        <p className="py-12 text-center text-muted-foreground">
          No {kind} match &lsquo;{q}&rsquo;.
        </p>
      );
    }
    return (
      <>
        <div className="mb-8">{renderResults(kind, loaded.results)}</div>
        {hasMultiplePages && (
          <LibraryPagination
            currentPage={loaded.page}
            totalPages={loaded.total_pages}
            onPageChange={handlePageChange}
          />
        )}
      </>
    );
  };
  return (
    <div>
      {/* Unmounted with the results, so it never holds another page's text. */}
      {loaded && (
        <LiveAnnouncer
          message={getAnnouncement(loaded)}
          announcementKey={`${q}-${kind}-${loaded.page}`}
        />
      )}
      <div
        className={cn(
          (isPending || hasResults) && "mb-5 flex flex-wrap items-center justify-between gap-2",
        )}
      >
        <h2
          ref={headingRef}
          tabIndex={-1}
          className={cn(
            "focus:outline-hidden",
            hasResults ? "text-sm text-muted-foreground" : "sr-only",
          )}
        >
          {hasResults
            ? `${loaded.total.toLocaleString()} ${nounForCount(loaded.total, noun)}`
            : RESULT_TABS.find(({ value }) => value === kind)?.label}
        </h2>
        {isPending && <Skeleton pulse className="h-4 w-32" />}
        {hasMultiplePages && (
          <span className="text-sm text-muted-foreground">
            Page {loaded.page} of {loaded.total_pages}
          </span>
        )}
      </div>
      {renderBody()}
    </div>
  );
}

function TracksResultsList({ tracks }: { tracks: TrackListItemType[] }) {
  return (
    <ul className={TRACK_LIST_CONTAINER_CLASS} aria-label="Track results">
      {tracks.map((track) => (
        <li key={track.id} className="border-b border-border last:border-b-0">
          <SearchTrackItem track={track} queue={tracks} />
        </li>
      ))}
    </ul>
  );
}

function SearchTrackItem({ track, queue }: {
  track: TrackListItemType;
  queue: TrackListItemType[];
}) {
  const audioPlayer = useAudioPlayerActions();
  const matchTrackPlayback = useTrackPlaybackMatcher();

  const handlePlay = () => {
    audioPlayer.playTracks(queue, { startTrackId: track.id });
  };
  return (
    <TrackItem
      {...trackRowProps(track)}
      variant="library"
      {...matchTrackPlayback(track.id)}
      onPlay={handlePlay}
      showActionsMenu
    />
  );
}

function EmptyResults({ q }: { q: string }) {
  return (
    <div className="py-12 text-center text-muted-foreground">
      <Search className="mx-auto mb-4 size-10 opacity-50" aria-hidden="true" />
      <p>No results found for &lsquo;{q}&rsquo;. Try a different search term.</p>
    </div>
  );
}

function CategorySkeleton() {
  return (
    <SkeletonStatus label="Loading search results">
      <div className={LIBRARY_POSTER_GRID_CLASS}>
        {Array.from({ length: SEARCH_PER_PAGE }).map((_, i) => <PosterCardSkeleton key={i} />)}
      </div>
    </SkeletonStatus>
  );
}

function AllResultsSkeleton() {
  return (
    <SkeletonStatus label="Loading search results">
      <div className="space-y-10">
        {Array.from({ length: 3 }).map((_, s) => (
          <div key={s}>
            <Skeleton pulse className="mb-4 h-6 w-40" />
            <div className={LIBRARY_POSTER_GRID_CLASS}>
              {Array.from({ length: 6 }).map((_, i) => <PosterCardSkeleton key={i} />)}
            </div>
          </div>
        ))}
      </div>
    </SkeletonStatus>
  );
}
