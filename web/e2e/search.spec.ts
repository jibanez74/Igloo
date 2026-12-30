import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import {
  expectNoHorizontalOverflow,
  expectNoSkippedHeadingLevel,
  expectPageHasNoHorizontalScroll,
  VIEWPORTS,
} from "./e2e-layout";
import type {
  SearchAlbumsResponseType,
  SearchAllResponseType,
  SearchMoviesResponseType,
  SearchMusiciansResponseType,
  SearchShowsResponseType,
  SearchTracksResponseType,
} from "../src/types/search";
import { SEARCH_PER_PAGE } from "../src/lib/constants";
import {
  apiResponse,
  fulfillJSON,
  nullableInt64,
  nullableString,
} from "./e2e-api";
import { mockApi } from "./e2e-mock-api";
import { simpleAlbum, simpleMusician, trackListItem } from "./fixtures/music";
import { seasonEpisodes, showDetails } from "../src/test/helpers/show-details";

const movieResult = {
  id: 7,
  title: "Casino Royale",
  poster_path: nullableString(),
  year: nullableInt64(2006),
  certification: nullableString("PG-13"),
} satisfies SearchAllResponseType["movies"]["results"][number];

const showResult = {
  id: 55,
  name: "Casino Nights",
  poster_path: nullableString(),
  premiere_year: nullableInt64(2001),
  certification: nullableString("TV-MA"),
} satisfies SearchAllResponseType["shows"]["results"][number];

const albumResult = simpleAlbum({
  id: 12,
  title: "Casino Original Soundtrack",
  musician: nullableString("Various Artists"),
  year: nullableInt64(1995),
}) satisfies SearchAllResponseType["albums"]["results"][number];

const musicianResult = simpleMusician({
  id: 22,
  name: "Casino House Band",
  album_count: 2,
  track_count: 18,
}) satisfies SearchAllResponseType["musicians"]["results"][number];

const trackResult = trackListItem({
  id: 33,
  title: "Casino Theme",
  duration: 181,
  album_id: nullableInt64(12),
  album_title: nullableString("Casino Original Soundtrack"),
  musician_id: nullableInt64(22),
  musician_name: nullableString("Casino House Band"),
}) satisfies SearchAllResponseType["tracks"]["results"][number];

const allResults = {
  query: "Casino",
  movies: {
    results: [movieResult],
    total: 1,
  },
  shows: {
    results: [showResult],
    total: 1,
  },
  albums: {
    results: [albumResult],
    total: 1,
  },
  musicians: {
    results: [musicianResult],
    total: 1,
  },
  tracks: {
    results: [trackResult],
    total: 1,
  },
} satisfies SearchAllResponseType;

const noResults = {
  query: "Nowhere",
  movies: { results: [], total: 0 },
  shows: { results: [], total: 0 },
  albums: { results: [], total: 0 },
  musicians: { results: [], total: 0 },
  tracks: { results: [], total: 0 },
} satisfies SearchAllResponseType;

// The show result's own page, where the top-bar search test starts and ends.
const casinoNights = showDetails();
casinoNights.show = { ...casinoNights.show, id: showResult.id, name: showResult.name };

/** One page of results, as every per-kind search endpoint returns them. */
function searchPage<T>(results: T[]) {
  return {
    query: "Casino",
    results,
    total: results.length,
    page: 1,
    per_page: SEARCH_PER_PAGE,
    total_pages: 1,
  };
}

async function mockSearchApi(page: Page) {
  const requestedSearchRequests: string[] = [];
  const resultsByPath: Record<string, object> = {
    "/api/search/movies": searchPage([movieResult]) satisfies SearchMoviesResponseType,
    "/api/search/shows": searchPage([showResult]) satisfies SearchShowsResponseType,
    "/api/search/albums": searchPage([albumResult]) satisfies SearchAlbumsResponseType,
    "/api/search/musicians": searchPage([musicianResult]) satisfies SearchMusiciansResponseType,
    "/api/search/tracks": searchPage([trackResult]) satisfies SearchTracksResponseType,
  };

  await mockApi(page, {
    user: { is_admin: true },
    routes: {
      ...resultsByPath,
      "/api/search": ({ url }) => (url.searchParams.get("q") === "Casino" ? allResults : noResults),
      [`/api/shows/details/${showResult.id}`]: casinoNights,
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
    },
    handle: async ({ route, url, method }) => {
      const episodes = url.pathname.match(
        new RegExp(`^/api/shows/${showResult.id}/seasons/(\\d+)/episodes$`),
      );
      if (episodes && method === "GET") {
        await fulfillJSON(route, apiResponse(seasonEpisodes(Number(episodes[1]))));
        return true;
      }

      return false;
    },
  });

  // Counted once answered: under the dev server's StrictMode every observer
  // mounts twice, and the query aborts the request the first mount started.
  page.on("requestfinished", request => {
    const url = new URL(request.url());
    if (url.pathname === "/api/search" || url.pathname in resultsByPath) {
      requestedSearchRequests.push(`${url.pathname}${url.search}`);
    }
  });

  return {
    requestedSearchRequests,
  };
}

test("search supports keyboard submission, tabs, and responsive layout", async ({
  page,
}) => {
  const { requestedSearchRequests } =
    await mockSearchApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/search");

  const searchForm = page.getByRole("search", { name: "Search library" });
  const searchInput = searchForm.getByRole("searchbox", { name: "Search" });

  await expect(searchInput).toBeVisible();
  await searchInput.fill("Casino");
  await searchInput.press("Enter");

  await expect
    .poll(() => new URL(page.url()).searchParams.get("q"))
    .toBe("Casino");
  await expect(page.getByRole("heading", { name: /Search results for/i })).toBeVisible();
  await expect(
    page.getByRole("link", { name: "Casino Royale 2006", exact: true }),
  ).toBeVisible();

  await expectNoSkippedHeadingLevel(page);

  const tablist = page.getByRole("tablist");
  await expect(tablist).toBeVisible();
  await expect(page.getByRole("tab")).toHaveCount(6);
  await expectPageHasNoHorizontalScroll(page);
  await expectNoHorizontalOverflow(
    page.getByRole("main"),
    "search page desktop main",
  );
  await expectNoHorizontalOverflow(tablist, "search tablist desktop");

  await page.getByRole("tab", { name: "Movies" }).click();
  await expect(page).toHaveURL(/tab=movies/);
  await expect(page.getByRole("tabpanel", { name: "Movies" })).toBeVisible();
  await expect(page.getByText("1 movie", { exact: true })).toBeVisible();

  await expectNoSkippedHeadingLevel(page);
  await page.getByRole("tab", { name: "Shows" }).click();
  await expect(page).toHaveURL(/tab=shows/);
  await expect(page.getByRole("tabpanel", { name: "Shows" })).toBeVisible();
  await expect(
    page.getByRole("link", { name: "Casino Nights 2001", exact: true }),
  ).toBeVisible();

  await expectNoSkippedHeadingLevel(page);
  await page.getByRole("tab", { name: "Albums" }).click();
  await expect(page).toHaveURL(/tab=albums/);
  await expect(page.getByRole("tabpanel", { name: "Albums" })).toBeVisible();
  await expect(
    page.getByRole("link", {
      name: "Casino Original Soundtrack by Various Artists",
    }),
  ).toBeVisible();

  await expectNoSkippedHeadingLevel(page);
  await page.getByRole("tab", { name: "Musicians" }).click();
  await expect(page).toHaveURL(/tab=musicians/);
  await expect(page.getByRole("tabpanel", { name: "Musicians" })).toBeVisible();
  await expect(
    page.getByRole("link", {
      name: "Casino House Band, 2 albums, 18 tracks",
    }),
  ).toBeVisible();

  await expectNoSkippedHeadingLevel(page);
  await page.getByRole("tab", { name: "Tracks" }).click();
  await expect(page).toHaveURL(/tab=tracks/);
  await expect(page.getByRole("tabpanel", { name: "Tracks" })).toBeVisible();
  await expect(page.getByRole("list", { name: "Track results" })).toBeVisible();
  await expect(page.getByRole("heading", { level: 2, name: "1 track" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Play Casino Theme" })).toBeVisible();

  await page.setViewportSize(VIEWPORTS.phone);
  await expectPageHasNoHorizontalScroll(page);
  await expectNoHorizontalOverflow(searchForm, "header search form mobile");
  await expectNoHorizontalOverflow(tablist, "search tablist mobile");
  await expectNoHorizontalOverflow(
    page.getByRole("list", { name: "Track results" }),
    "track results mobile",
  );

  expect(requestedSearchRequests).toEqual([
    "/api/search?q=Casino",
    `/api/search/movies?q=Casino&page=1&per_page=${SEARCH_PER_PAGE}`,
    `/api/search/shows?q=Casino&page=1&per_page=${SEARCH_PER_PAGE}`,
    `/api/search/albums?q=Casino&page=1&per_page=${SEARCH_PER_PAGE}`,
    `/api/search/musicians?q=Casino&page=1&per_page=${SEARCH_PER_PAGE}`,
    `/api/search/tracks?q=Casino&page=1&per_page=${SEARCH_PER_PAGE}`,
  ]);
});

test("the top bar searches from any page, says when nothing matches, and opens a result", async ({
  page,
}) => {
  await mockSearchApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/tv-shows/${showResult.id}`);
  await expect(page.getByRole("heading", { level: 1, name: /Casino Nights/ })).toBeVisible();

  const searchInput = page
    .getByRole("search", { name: "Search library" })
    .getByRole("searchbox", { name: "Search" });

  await searchInput.fill("  Nowhere ");
  await searchInput.press("Enter");

  // The query is trimmed; the All tab and page one are the URL defaults.
  await expect(page).toHaveURL("/search?q=Nowhere");
  await expect(
    page.getByText("No results found for ‘Nowhere’. Try a different search term."),
  ).toBeVisible();
  await expect(searchInput).toHaveValue("Nowhere");

  await searchInput.fill("Casino");
  await searchInput.press("Enter");
  await expect(page).toHaveURL("/search?q=Casino");

  // Going back restores the previous query into the box.
  await page.goBack();
  await expect(page).toHaveURL(/q=Nowhere/);
  await expect(searchInput).toHaveValue("Nowhere");
  await page.goForward();
  await expect(searchInput).toHaveValue("Casino");

  await page.getByRole("link", { name: "Casino Nights 2001", exact: true }).click();
  await expect(page).toHaveURL(`/tv-shows/${showResult.id}`);
  await expect(page.getByRole("heading", { level: 1, name: /Casino Nights/ })).toBeVisible();
  // A page without a query leaves the box empty.
  await expect(searchInput).toHaveValue("");
});

for (const { label, query } of [
  { label: "a long title", query: "The Lord of the Rings: The Fellowship of the Ring" },
  { label: "a word with no matches", query: "zzqxylophonezz" },
  { label: "one word wider than the page", query: "zzqxylophonezz".repeat(4) },
]) {
  test(`the results heading wraps ${label} beside the open sidebar`, async ({ page }) => {
    await mockSearchApi(page);

    await page.setViewportSize(VIEWPORTS.tablet);
    await page.goto(`/search?${new URLSearchParams({ q: query })}`);

    const heading = page.getByRole("heading", {
      level: 1,
      name: `Search results for ‘${query}’`,
    });
    await expect(heading).toBeVisible();
    // The docked sidebar is what makes the page this narrow.
    await expect(page.getByRole("link", { name: "TV Shows", exact: true })).toBeInViewport();

    // The content column clips, so the document's width never shows this.
    const right = await heading.evaluate(element => {
      const text = document.createRange();
      text.selectNodeContents(element);
      return {
        heading: element.getBoundingClientRect().right,
        text: Math.max(...Array.from(text.getClientRects(), rect => rect.right)),
        row: element.parentElement!.getBoundingClientRect().right,
      };
    });
    expect(right.heading, "the heading ends inside its row").toBeLessThanOrEqual(right.row + 1);
    expect(right.text, "the query ends inside its row").toBeLessThanOrEqual(right.row + 1);
  });
}
