import { Fragment, useEffect, useRef, type ReactNode, type RefObject } from "react";
import { useQuery, type QueryKey, type UseQueryOptions } from "@tanstack/react-query";
import type { LucideIcon } from "lucide-react";
import LibraryEmptyState from "@/components/shared/LibraryEmptyState";
import LibraryPagination from "@/components/shared/LibraryPagination";
import LibrarySortToggle from "@/components/shared/LibrarySortToggle";
import LiveAnnouncer from "@/components/shared/LiveAnnouncer";
import LoadErrorAlert from "@/components/shared/LoadErrorAlert";
import { PosterCardSkeleton } from "@/components/shared/PosterCard";
import { LIBRARY_POSTER_GRID_CLASS } from "@/lib/constants";
import { nounForCount } from "@/lib/format";
import SkeletonStatus from "@/components/shared/SkeletonStatus";
import { apiErrorMessage, isApiFailure } from "@/lib/is-api-failure";
import { scrollWindowToTop } from "@/lib/motion";
import { cn } from "@/lib/utils";
import type { ApiResponseType, SortOrder } from "@/types/api";

export type LibraryQueryOptions<
  TData extends Record<string, unknown>,
  TKey extends QueryKey = QueryKey,
> = UseQueryOptions<ApiResponseType<TData>, Error, ApiResponseType<TData>, TKey>;

export type LibraryPageData = { total: number; total_pages: number };

export type LibraryNoun = { singular: string; plural: string };

/** Lists whose API does not sort (albums, musicians) pass neither. */
type LibrarySortProps =
  | { sort: SortOrder; onSortToggle: () => void }
  | { sort?: undefined; onSortToggle?: undefined };

/** The `h2` over the grid, which takes focus on a page change. */
type LibraryHeadingProps =
  /** A hidden one, drawn here. */
  | { heading: string; headingRef?: undefined }
  /** The page's own, with `tabIndex={-1}`; it stays while a page loads. */
  | { heading?: undefined; headingRef: RefObject<HTMLHeadingElement | null> };

type LibraryAllTabProps<
  TItem extends { id: number },
  TData extends LibraryPageData & Record<string, unknown>,
  TKey extends QueryKey,
> = {
  queryOpts: LibraryQueryOptions<TData, TKey>;
  getItems: (data: TData) => TItem[];
  renderCard: (item: TItem) => ReactNode;
  currentPage: number;
  /** The only page size known before the query resolves, for the skeleton. */
  perPage: number;
  noun: LibraryNoun;
  emptyIcon: LucideIcon;
  emptyMessage?: string;
  onPageChange: (page: number) => void;
  gridClassName?: string;
  skeletonCard?: ReactNode;
  toolbarStartSlot?: ReactNode;
} & LibrarySortProps &
  LibraryHeadingProps;

export default function LibraryAllTab<
  TItem extends { id: number },
  TData extends LibraryPageData & Record<string, unknown>,
  TKey extends QueryKey,
>({
  queryOpts,
  getItems,
  renderCard,
  currentPage,
  sort,
  perPage,
  noun,
  emptyIcon,
  emptyMessage,
  onPageChange,
  onSortToggle,
  gridClassName = LIBRARY_POSTER_GRID_CLASS,
  skeletonCard,
  toolbarStartSlot,
  heading,
  headingRef,
}: LibraryAllTabProps<TItem, TData, TKey>) {
  const hiddenHeadingRef = useRef<HTMLHeadingElement | null>(null);
  const { data, isPending, isError, refetch } = useQuery(queryOpts);

  const items = data?.error === false ? getItems(data.data) : [];
  const totalPages = data?.error === false ? data.data.total_pages : 0;
  // A failed refetch keeps stale `data` beside `isError`.
  const hasMultiplePages = !isError && totalPages > 1;
  const hasSort = sort !== undefined;
  // Renders while loading: appearing only afterwards would shift the row.
  const total = data?.error === false ? data.data.total : 0;
  const sortToggleVisible = isPending || (!isError && total >= 2);

  // The API does not clamp the page, and the empty state has no pagination, so
  // an out-of-range page walks back to the last real one.
  useEffect(() => {
    if (totalPages > 0 && currentPage > totalPages) {
      onPageChange(totalPages);
    }
  }, [currentPage, totalPages, onPageChange]);

  const getAnnouncement = () => {
    if (isPending || isError || isApiFailure(data)) return undefined;
    if (items.length === 0) return `No ${noun.plural} found`;
    return `Showing ${items.length} ${nounForCount(items.length, noun)}, page ${currentPage} of ${totalPages}`;
  };

  // The pagination leaves the page while the next one loads, and would take
  // focus with it.
  const handlePageChange = (newPage: number) => {
    onPageChange(newPage);
    (headingRef ?? hiddenHeadingRef).current?.focus({ preventScroll: true });
    scrollWindowToTop();
  };

  // Reserved while loading (the skeleton cannot know totalPages), else the grid
  // moves down (§3.4). Without a start slot the row drops once it knows it has
  // a single page, nothing, or an error.
  const showToolbar =
    (hasSort && sortToggleVisible) || toolbarStartSlot != null || hasMultiplePages || isPending;
  const toolbar = showToolbar && (
    <div
      data-slot="library-tab-toolbar"
      className="mb-5 flex min-h-8 flex-wrap items-center justify-between gap-3"
    >
      <div className="flex flex-wrap items-center gap-3">{toolbarStartSlot}</div>
      <div className="flex flex-wrap items-center gap-2 sm:gap-3">
        {hasMultiplePages && (
          <span className="text-sm text-muted-foreground">Page {currentPage} of {totalPages}</span>
        )}
        {hasSort && sortToggleVisible && <LibrarySortToggle sort={sort} onToggle={onSortToggle} />}
      </div>
    </div>
  );

  const renderBody = () => {
    if (isPending) {
      return (
        <SkeletonStatus label={`Loading ${noun.plural}`}>
          <LibraryAllTabSkeleton
            perPage={perPage}
            gridClassName={gridClassName}
            skeletonCard={skeletonCard}
          />
        </SkeletonStatus>
      );
    }

    if (isError || isApiFailure(data)) {
      return (
        <LoadErrorAlert
          message={apiErrorMessage(data, `Couldn’t load ${noun.plural}.`)}
          onRetry={() => void refetch()}
        />
      );
    }

    if (items.length === 0) {
      return (
        <LibraryEmptyState
          icon={emptyIcon}
          message={emptyMessage ?? `No ${noun.plural} found in your library.`}
        />
      );
    }
    return (
      <>
        <div className={cn("mb-8", gridClassName)}>
          {items.map(item => <Fragment key={item.id}>{renderCard(item)}</Fragment>)}
        </div>
        {hasMultiplePages && (
          <LibraryPagination
            currentPage={currentPage}
            totalPages={totalPages}
            onPageChange={handlePageChange}
          />
        )}
      </>
    );
  };
  return (
    <div>
      <LiveAnnouncer message={getAnnouncement()} />
      {toolbar}
      {heading && (
        <h2 ref={hiddenHeadingRef} tabIndex={-1} className="sr-only focus:outline-hidden">
          {heading}
        </h2>
      )}
      {renderBody()}
    </div>
  );
}

type LibraryAllTabSkeletonProps = {
  perPage: number;
  gridClassName?: string;
  skeletonCard?: ReactNode;
};

export function LibraryAllTabSkeleton({
  perPage,
  gridClassName = LIBRARY_POSTER_GRID_CLASS,
  skeletonCard,
}: LibraryAllTabSkeletonProps) {
  // Not a parameter default: the React Compiler cannot lower JSX there.
  const card = skeletonCard === undefined ? <PosterCardSkeleton /> : skeletonCard;
  return (
    <div className={cn("mb-8", gridClassName)}>
      {Array.from({ length: perPage }).map((_, i) => <Fragment key={i}>{card}</Fragment>)}
    </div>
  );
}
