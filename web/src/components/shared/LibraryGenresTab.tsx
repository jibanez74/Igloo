import {
  Fragment,
  useEffect,
  useRef,
  type MouseEvent,
  type ReactNode,
  type Ref,
  type RefObject,
} from "react";
import { useQuery, type QueryKey } from "@tanstack/react-query";
import { ArrowDown, X, type LucideIcon } from "lucide-react";
import {
  LibraryAllTabSkeleton,
  type LibraryNoun,
  type LibraryPageData,
  type LibraryQueryOptions,
} from "@/components/shared/LibraryAllTab";
import LibraryEmptyState from "@/components/shared/LibraryEmptyState";
import LibraryPagination from "@/components/shared/LibraryPagination";
import LibrarySortToggle from "@/components/shared/LibrarySortToggle";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import { Button } from "@/components/ui/button";
import { focusDialogRestoreTarget } from "@/hooks/useDialogFocusRestore";
import { usePosterFallback } from "@/hooks/usePosterFallback";
import {
  CARD_MEDIA_HOVER_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  LIBRARY_POSTER_GRID_CLASS,
  MEDIA_FALLBACK_SURFACE_CLASS,
  MOTION_LOADING_STATE_CLASS,
  MOTION_MICRO_CONTROL_CLASS,
  TMDB_TILE_BACKDROP_SIZE,
} from "@/lib/constants";
import { nounForCount } from "@/lib/format";
import { apiErrorMessage, isApiFailure } from "@/lib/is-api-failure";
import { getPrefersReducedMotion } from "@/lib/motion";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import { cn } from "@/lib/utils";
import type { SortOrder } from "@/types/api";

// One tile geometry, selected or not, so the grid never re-flows.
const GENRE_TILE_GRID_CLASS = "mb-5 grid grid-cols-3 gap-2 lg:grid-cols-5 xl:grid-cols-7";
const GENRE_TILE_HEIGHT_CLASS = "h-20 sm:h-24";
const GENRE_RESULTS_HEADING_ID = "library-genre-results";
// Astride the tile's top edge: under a two-line name a phone tile has 18 px
// free above its band, and the link takes 16 of them.
const GENRE_RESULTS_LINK_CLASS = cn(
  "absolute -top-2 left-1/2 flex h-6 max-w-full -translate-x-1/2 items-center gap-1 rounded-full border border-primary bg-background px-2.5 text-xs font-medium text-foreground hover:bg-accent hover:text-accent-foreground",
  MOTION_MICRO_CONTROL_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
);
export type LibraryGenre = {
  genre_id: number;
  genre_tag: string;
  count: number;
  backdrop_path: string | null;
};

type LibraryGenresTabProps<
  TItem extends { id: number },
  TData extends LibraryPageData & Record<string, unknown>,
  TGenresData extends Record<string, unknown>,
  TKey extends QueryKey,
  TGenresKey extends QueryKey,
> = {
  genresQueryOpts: LibraryQueryOptions<TGenresData, TGenresKey>;
  getGenres: (data: TGenresData) => LibraryGenre[];
  genresListLabel: string;
  itemsQueryOpts: LibraryQueryOptions<TData, TKey>;
  getItems: (data: TData) => TItem[];
  renderCard: (item: TItem) => ReactNode;
  genreId: number | undefined;
  genresPage: number;
  sort: SortOrder;
  perPage: number;
  noun: LibraryNoun;
  emptyIcon: LucideIcon;
  fallbackFocusRef: RefObject<HTMLButtonElement | null>;
  /** The route navigates with `resetScroll: false` for these four: the results sit below the tiles. */
  onSelectGenre: (genreId: number) => void;
  onClearGenre: () => void;
  onPageChange: (page: number) => void;
  onSortToggle: () => void;
};

const scrollToResults = (heading: HTMLHeadingElement | null) =>
  heading?.scrollIntoView({
    behavior: getPrefersReducedMotion() ? "auto" : "smooth",
    block: "start",
  });

export default function LibraryGenresTab<
  TItem extends { id: number },
  TData extends LibraryPageData & Record<string, unknown>,
  TGenresData extends Record<string, unknown>,
  TKey extends QueryKey,
  TGenresKey extends QueryKey,
>({
  genresQueryOpts,
  getGenres,
  genresListLabel,
  itemsQueryOpts,
  getItems,
  renderCard,
  genreId,
  genresPage,
  sort,
  perPage,
  noun,
  emptyIcon,
  fallbackFocusRef,
  onSelectGenre,
  onClearGenre,
  onPageChange,
  onSortToggle,
}: LibraryGenresTabProps<TItem, TData, TGenresData, TKey, TGenresKey>) {
  const genreButtonRefs = useRef<Map<number, HTMLButtonElement> | null>(null);
  const resultsHeadingRef = useRef<HTMLHeadingElement | null>(null);
  const pendingRestoreGenreIdRef = useRef<number | null>(null);
  const scrollOnPageRef = useRef(false);

  const {
    data: genresRes,
    isError: genresError,
    isPending: genresLoading,
    refetch: refetchGenres,
  } = useQuery(genresQueryOpts);

  const genres = genresRes?.error === false ? getGenres(genresRes.data) : [];

  const {
    data: itemsRes,
    isError: itemsError,
    isPending: itemsLoading,
    refetch: refetchItems,
  } = useQuery(itemsQueryOpts);

  const items = itemsRes?.error === false ? getItems(itemsRes.data) : [];
  const totalPages = itemsRes?.error === false ? itemsRes.data.total_pages : 0;
  const total = itemsRes?.error === false ? itemsRes.data.total : 0;
  const hasMultiplePages = totalPages > 1;
  const hasSelectedGenre = genreId != null;

  const selectedGenreTag =
    genreId != null ? genres.find(g => g.genre_id === genreId)?.genre_tag : undefined;

  useEffect(() => {
    const restoreGenreId = pendingRestoreGenreIdRef.current;
    if (genreId != null || restoreGenreId == null) return;

    pendingRestoreGenreIdRef.current = null;
    const tile = genreButtonRefs.current?.get(restoreGenreId);
    // Without the results the page is shorter, and on a short screen its end
    // leaves the first tiles under the header.
    tile?.scrollIntoView({ block: "nearest" });
    focusDialogRestoreTarget(tile, fallbackFocusRef.current);
  }, [fallbackFocusRef, genreId]);

  // Not in the handler: a short last page leaves no room to scroll the heading
  // to the top until the next page, or its full-length skeleton, is drawn.
  useEffect(() => {
    if (!scrollOnPageRef.current) return;

    scrollOnPageRef.current = false;
    scrollToResults(resultsHeadingRef.current);
  }, [genresPage]);

  // The API does not clamp the page (see LibraryAllTab).
  useEffect(() => {
    if (totalPages > 0 && genresPage > totalPages) {
      onPageChange(totalPages);
    }
  }, [genresPage, totalPages, onPageChange]);

  const getAnnouncement = () => {
    if (!hasSelectedGenre) return undefined;
    if (itemsLoading) return undefined;
    // An empty-list announcement would speak over the error alert.
    if (itemsError || isApiFailure(itemsRes)) return undefined;
    if (items.length === 0) return `No ${noun.plural} in this genre`;
    return `Showing ${items.length} ${nounForCount(items.length, noun)}, page ${genresPage} of ${totalPages}`;
  };

  const handleClearGenre = () => {
    pendingRestoreGenreIdRef.current = genreId ?? null;
    onClearGenre();
  };

  // Handled here: the anchor's own jump is instant and would leave a fragment
  // in the address.
  const handleViewResults = (event: MouseEvent<HTMLAnchorElement>) => {
    event.preventDefault();
    resultsHeadingRef.current?.focus({ preventScroll: true });
    scrollToResults(resultsHeadingRef.current);
  };

  // The pagination leaves the page while the next one loads, and would take
  // focus with it.
  const handlePageChange = (newPage: number) => {
    scrollOnPageRef.current = true;
    onPageChange(newPage);
    resultsHeadingRef.current?.focus({ preventScroll: true });
  };

  if (genresLoading) {
    return <LibraryGenresTabSkeleton />;
  }

  if (genresError || isApiFailure(genresRes)) {
    return (
      <LoadErrorAlert
        message={apiErrorMessage(genresRes, "Couldn’t load genres.")}
        onRetry={() => void refetchGenres()}
      />
    );
  }

  if (genres.length === 0) {
    return (
      <LibraryEmptyState
        icon={emptyIcon}
        message={`No genres with ${noun.plural} in your library yet.`}
      />
    );
  }
  return (
    <div>
      <ul className={GENRE_TILE_GRID_CLASS} aria-label={genresListLabel}>
        {genres.map(g => {
          const selected = genreId === g.genre_id;
          return (
            <li key={g.genre_id} className="relative min-w-0">
              <GenreTile
                genre={g}
                noun={noun}
                selected={selected}
                onSelect={() => onSelectGenre(g.genre_id)}
                buttonRef={node => {
                  if (genreButtonRefs.current === null) {
                    genreButtonRefs.current = new Map();
                  }
                  if (node) {
                    genreButtonRefs.current.set(g.genre_id, node);
                    return;
                  }
                  genreButtonRefs.current.delete(g.genre_id);
                }}
              />
              {selected && (
                <a
                  href={`#${GENRE_RESULTS_HEADING_ID}`}
                  onClick={handleViewResults}
                  className={GENRE_RESULTS_LINK_CLASS}
                  aria-label={`View results for ${g.genre_tag}`}
                >
                  <span className="truncate">View results</span>
                  <ArrowDown aria-hidden="true" className="hidden size-3 shrink-0 sm:block" />
                </a>
              )}
            </li>
          );
        })}
      </ul>
      {hasSelectedGenre && (
        <>
          <LiveAnnouncer message={getAnnouncement()} />
          <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <h2
                ref={resultsHeadingRef}
                id={GENRE_RESULTS_HEADING_ID}
                tabIndex={-1}
                className={cn(
                  "scroll-mt-20 rounded-sm text-sm font-medium text-foreground",
                  FOCUS_VISIBLE_RING_CLASS,
                )}
              >
                {selectedGenreTag ?? "Genre"}
              </h2>
              <span className="text-sm text-muted-foreground">
                {total.toLocaleString()} {nounForCount(total, noun)}
              </span>
              <Button
                variant="outline"
                size="sm"
                shape="pill"
                onClick={handleClearGenre}
                aria-label="Clear genre filter"
              >
                <X aria-hidden="true" />
                Clear
              </Button>
            </div>
            <div className="flex flex-wrap items-center gap-2 sm:gap-3">
              {hasMultiplePages && (
                <span className="text-sm text-muted-foreground">
                  Page {genresPage} of {totalPages}
                </span>
              )}
              <LibrarySortToggle sort={sort} onToggle={onSortToggle} />
            </div>
          </div>
          {itemsError || isApiFailure(itemsRes) ? (
            <LoadErrorAlert
              message={apiErrorMessage(itemsRes, `Couldn’t load ${noun.plural} for this genre.`)}
              onRetry={() => void refetchItems()}
            />
          ) : itemsLoading ? (
            <SkeletonStatus label={`Loading ${noun.plural}`}>
              <LibraryAllTabSkeleton perPage={perPage} />
            </SkeletonStatus>
          ) : items.length === 0 ? (
            <LibraryEmptyState
              icon={emptyIcon}
              message={`No ${noun.plural} found for this genre.`}
            />
          ) : (
            <>
              <div className={`mb-8 ${LIBRARY_POSTER_GRID_CLASS}`}>
                {items.map(item => <Fragment key={item.id}>{renderCard(item)}</Fragment>)}
              </div>
              {totalPages > 1 && (
                <LibraryPagination
                  currentPage={genresPage}
                  totalPages={totalPages}
                  onPageChange={handlePageChange}
                />
              )}
            </>
          )}
        </>
      )}
    </div>
  );
}

type GenreTileProps = {
  genre: LibraryGenre;
  noun: LibraryNoun;
  selected: boolean;
  onSelect: () => void;
  buttonRef: Ref<HTMLButtonElement>;
};

// The band is opaque behind the text, so it keeps its contrast on any image.
function GenreTile({ genre, noun, selected, onSelect, buttonRef }: GenreTileProps) {
  const backdropUrl = buildTmdbImageUrl(genre.backdrop_path, TMDB_TILE_BACKDROP_SIZE);
  const { showPoster: showBackdrop, onError } = usePosterFallback(backdropUrl);
  return (
    // The whole tile is the control and takes no Button look (§3.2).
    // eslint-disable-next-line no-restricted-syntax
    <button
      type="button"
      ref={buttonRef}
      onClick={onSelect}
      className={cn(
        "group relative block w-full min-w-0 scroll-mt-20 overflow-hidden rounded-lg border text-left",
        GENRE_TILE_HEIGHT_CLASS,
        MEDIA_FALLBACK_SURFACE_CLASS,
        MOTION_MICRO_CONTROL_CLASS,
        FOCUS_VISIBLE_RING_CLASS,
        selected ? "border-primary shadow-glow" : "border-border hover:border-primary/40",
      )}
      aria-pressed={selected}
    >
      {showBackdrop && (
        <img
          src={backdropUrl}
          alt=""
          width={500}
          height={281}
          loading="lazy"
          decoding="async"
          fetchPriority="low"
          className={cn("absolute inset-0 size-full object-cover", CARD_MEDIA_HOVER_CLASS)}
          onError={onError}
        />
      )}
      <span className="absolute inset-x-0 bottom-0 flex flex-col">
        <span
          aria-hidden="true"
          className={cn(
            "h-5 bg-linear-to-t to-transparent",
            selected ? "from-primary" : "from-black/70",
          )}
        />
        <span
          className={cn(
            "flex flex-col px-1 pb-2 sm:px-2",
            selected ? "bg-primary" : "bg-black/70",
          )}
        >
          <span
            className={cn(
              // Tight on a phone, so "Documentary" fits a 360 px one whole; a
              // longer word breaks rather than being cut.
              "line-clamp-2 text-sm/tight font-semibold tracking-tight wrap-break-word sm:tracking-normal",
              selected ? "text-primary-foreground" : "text-white",
            )}
          >
            {genre.genre_tag}
          </span>
          <span
            className={cn(
              "mt-0.5 text-xs",
              // /85 keeps the 12 px count above AA on the primary band; /70 was
              // 3.74:1.
              selected ? "text-primary-foreground/85" : "text-white/80",
            )}
          >
            {genre.count} {nounForCount(genre.count, noun)}
          </span>
        </span>
      </span>
    </button>
  );
}

export function LibraryGenresTabSkeleton() {
  return (
    <SkeletonStatus label="Loading genres">
      <div className={GENRE_TILE_GRID_CLASS}>
        {Array.from({ length: 10 }).map((_, i) => (
          <div
            key={i}
            className={cn(
              "rounded-lg border border-border bg-card",
              GENRE_TILE_HEIGHT_CLASS,
              MOTION_LOADING_STATE_CLASS,
            )}
          />
        ))}
      </div>
    </SkeletonStatus>
  );
}
