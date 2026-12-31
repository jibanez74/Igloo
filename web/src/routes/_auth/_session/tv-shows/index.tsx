import { useRef, useState } from "react";
import { createFileRoute, stripSearchParams } from "@tanstack/react-router";
import { Grid3X3, Tv } from "lucide-react";
import ShowCard from "@/components/shows/ShowCard";
import LibraryAllTab from "@/components/shared/LibraryAllTab";
import LibraryGenresTab from "@/components/shared/LibraryGenresTab";
import LibraryMoreMenu, { RefreshLibraryMenuItem } from "@/components/shared/LibraryMoreMenu";
import LibraryStats from "@/components/shared/LibraryStats";
import LibraryTabs from "@/components/shared/LibraryTabs";
import PageHeader from "@/components/shared/PageHeader";
import { useContentFadeTransition } from "@/hooks/useContentFadeTransition";
import { SHOWS_PER_PAGE, LIBRARY_NOUNS, SHOWS_INDEX_DEFAULT_SEARCH } from "@/lib/constants";
import {
  showsByGenreQueryOpts,
  showsGenresQueryOpts,
  showsLibraryQueryOpts,
  showsStatsQueryOpts,
} from "@/lib/query-opts";
import { unwrapString } from "@/lib/nullable";
import { searchPatcher, showsSearchSchema, type ShowsSearchParams } from "@/lib/route-search";
import { genreName, pagedTitle, routeHead } from "@/lib/route-head";
import { loadOnEntry, loadStatic } from "@/lib/route-loads";

const TV_SHOWS_DESCRIPTION = "Browse and track your TV show library in your Igloo media center.";

function showsTitle(search: ShowsSearchParams, genre: string | undefined) {
  if (search.tab === "genres") {
    return genre ? pagedTitle(`${genre} TV Shows`, search.genresPage) : "TV Show Genres";
  }
  return pagedTitle("TV Shows", search.allPage);
}

export const Route = createFileRoute("/_auth/_session/tv-shows/")({
  validateSearch: showsSearchSchema,
  search: { middlewares: [stripSearchParams(SHOWS_INDEX_DEFAULT_SEARCH)] },
  loaderDeps: ({ search: { allPage, sort, tab, genreId, genresPage } }) => ({
    allPage,
    sort,
    tab,
    genreId,
    genresPage,
  }),
  loader: async ({ context, cause, deps: { allPage, sort, tab, genreId, genresPage } }) => {
    const { queryClient } = context;
    const promises: Promise<unknown>[] = [loadStatic(queryClient, showsStatsQueryOpts())];
    if (tab === "all") {
      promises.push(loadStatic(queryClient, showsLibraryQueryOpts(allPage, SHOWS_PER_PAGE, sort)));
    }
    if (tab === "genres") {
      promises.push(loadStatic(queryClient, showsGenresQueryOpts()));
      if (genreId != null && genreId > 0) {
        promises.push(
          loadStatic(queryClient, showsByGenreQueryOpts(genreId, genresPage, SHOWS_PER_PAGE, sort)),
        );
      }
    }
    await loadOnEntry(cause, promises);

    if (tab !== "genres" || genreId === undefined) return { genre: undefined };
    // The head names the genre, so its list is waited for on a switch too. It
    // is only missing there when the cache dropped it since the pick.
    return { genre: genreName(await loadStatic(queryClient, showsGenresQueryOpts()), genreId) };
  },
  head: ({ loaderData, match }) =>
    routeHead(showsTitle(match.search, loaderData?.genre), TV_SHOWS_DESCRIPTION),
  component: TvShowsPage,
});

function TvShowsPage() {
  const { tab, allPage, sort, genreId, genresPage } = Route.useSearch();
  const patchSearch = searchPatcher(Route.useNavigate(), "/tv-shows");
  const genresTabTriggerRef = useRef<HTMLButtonElement | null>(null);
  const fade = useContentFadeTransition();

  const content =
    tab === "genres" ? (
      <LibraryGenresTab
        genresQueryOpts={showsGenresQueryOpts()}
        getGenres={data =>
          data.genres.map(g => ({
            genre_id: g.genre_id,
            genre_tag: g.genre_tag,
            count: g.show_count,
            backdrop_path: unwrapString(g.backdrop_path),
          }))
        }
        genresListLabel="TV show genres"
        itemsQueryOpts={showsByGenreQueryOpts(genreId ?? 0, genresPage, SHOWS_PER_PAGE, sort)}
        getItems={data => data.shows}
        renderCard={show => <ShowCard show={show} />}
        genreId={genreId}
        genresPage={genresPage}
        sort={sort}
        perPage={SHOWS_PER_PAGE}
        noun={LIBRARY_NOUNS.show}
        emptyIcon={Tv}
        fallbackFocusRef={genresTabTriggerRef}
        onSelectGenre={id => patchSearch({ genreId: id, genresPage: 1 }, { resetScroll: false })}
        onClearGenre={() =>
          patchSearch({ genreId: undefined, genresPage: 1 }, { resetScroll: false })
        }
        onPageChange={page => patchSearch({ genresPage: page }, { resetScroll: false })}
        onSortToggle={() =>
          patchSearch(
            prev => ({ sort: prev.sort === "asc" ? "desc" : "asc", genresPage: 1 }),
            { resetScroll: false },
          )
        }
      />
    ) : (
      <LibraryAllTab
        heading="All shows"
        queryOpts={showsLibraryQueryOpts(allPage, SHOWS_PER_PAGE, sort)}
        getItems={data => data.shows}
        renderCard={show => <ShowCard show={show} />}
        currentPage={allPage}
        sort={sort}
        perPage={SHOWS_PER_PAGE}
        noun={LIBRARY_NOUNS.show}
        emptyIcon={Tv}
        onPageChange={page => patchSearch({ allPage: page })}
        onSortToggle={() =>
          patchSearch(prev => ({ sort: prev.sort === "asc" ? "desc" : "asc", allPage: 1 }))
        }
      />
    );
  return (
    <div className="min-w-0">
      <PageHeader
        icon={Tv}
        title="TV Show Library"
        meta={
          <LibraryStats
            queryOpts={showsStatsQueryOpts()}
            figures={[
              {
                icon: Tv,
                label: "Shows",
                noun: LIBRARY_NOUNS.show,
                getValue: data => data.total_shows,
              },
            ]}
          />
        }
        actions={<MoreMenu />}
      />
      <LibraryTabs
        tabs={[
          { value: "all", label: "All Shows", icon: Grid3X3 },
          { value: "genres", label: "Genres", icon: Tv, ref: genresTabTriggerRef },
        ]}
        value={tab}
        onChange={next => patchSearch({ tab: next })}
        fade={fade}
        listClassName="grid-cols-2"
      >
        {content}
      </LibraryTabs>
    </div>
  );
}

function MoreMenu() {
  const [menuOpen, setMenuOpen] = useState(false);
  return (
    <LibraryMoreMenu open={menuOpen} onOpenChange={setMenuOpen}>
      <RefreshLibraryMenuItem
        library="shows"
        menuOpen={menuOpen}
        onSettled={() => setMenuOpen(false)}
      />
    </LibraryMoreMenu>
  );
}
