import { expect, test } from "./e2e-test";
import type { Locator, Page } from "@playwright/test";
import { MOVIES_PER_PAGE, SHOWS_PER_PAGE } from "../src/lib/constants";
import type {
  MovieGenreWithCountType,
  MoviesLibraryListItemType,
} from "../src/types/movies";
import type { ShowGenreWithCountType, ShowLibraryItemType } from "../src/types/shows";
import {
  apiResponse,
  expectApiRequest,
  fulfillJSON,
  gateRoute,
  nullableString,
  pagedList,
} from "./e2e-api";
import { ageSessionCheck } from "./e2e-auth";
import {
  cardFor,
  expectNoOverflowingElements,
  expectNoSkippedHeadingLevel,
  pixelsFromLeftEdge,
  VIEWPORTS,
} from "./e2e-layout";
import { mockApi } from "./e2e-mock-api";
import {
  fillLibraryPage,
  libraryMovie,
  movieCardPreload,
} from "./fixtures/movies";
import { libraryShow, showCardPreload } from "./fixtures/shows";

// The movies and TV shows libraries share their tabs, grid, genre filter,
// pagination and sort (src/components/shared/Library*), so one table drives
// both. The movie-only playlists and liked views live in movies-index.spec.ts.

type LibraryTab = {
  name: string;
  param: string;
  /** Something only this tab's panel renders once its data arrives. */
  marker: { role: "button" | "link" | "list"; name: string };
};

type Card = { name: string; id: number };

type LibraryKind = {
  name: string;
  path: string;
  title: string;
  heading: string;
  statsLabel: string;
  tabs: LibraryTab[];
  genresList: string;
  /** The first chip is the 25-item genre the tests open; the second has one. */
  genreChips: [string, string];
  detailsHref: (id: number) => string;
  api: {
    library: string;
    genreItems: string;
    listKey: string;
    perPage: number;
  };
  /** The other GET responses (stats, genres, extras) keyed by pathname. */
  bodies: Record<string, object>;
  pages: { library: [unknown[], unknown[]]; genre: [unknown[], unknown[]] };
  /** What pointing at a card can request, or undefined for any other path. */
  cardPreload: (pathname: string) => unknown;
  cards: {
    posterBacked: Card & { poster: RegExp };
    posterless: Card;
    pageTwo: string;
    genrePageOne: string;
    genrePageTwo: string;
  };
};

const TOTAL = 25;
const GENRE_ID = 10;
const OTHER_GENRE_ID = 20;

function moviesKind(): LibraryKind {
  const fill = (featured: MoviesLibraryListItemType[], prefix: string, startId: number) =>
    fillLibraryPage(featured, { prefix, startId, perPage: MOVIES_PER_PAGE }, libraryMovie);

  const library: [MoviesLibraryListItemType[], MoviesLibraryListItemType[]] = [
    fill(
      [
        libraryMovie(101, "Signal Fire", 2024, "/signal-fire.jpg"),
        libraryMovie(102, "Quiet Harbor", 2022),
      ],
      "Library Mock",
      1000,
    ),
    [libraryMovie(201, "Verdant Run", 2025, "/verdant-run.jpg")],
  ];
  const genre: typeof library = [
    fill(
      [
        libraryMovie(301, "Sky Relay", 2025, "/sky-relay.jpg"),
        libraryMovie(302, "Cinder Avenue", 2021),
      ],
      "Action Mock",
      2000,
    ),
    [libraryMovie(325, "Afterburn", 2020, "/afterburn.jpg")],
  ];
  const byId = new Map([...library, ...genre].flat().map(movie => [movie.id, movie]));

  return {
    name: "movies",
    path: "/movies",
    title: "Movies - Igloo",
    heading: "Movie Library",
    statsLabel: `Library statistics: ${TOTAL} movies`,
    tabs: [
      { name: "All Movies", param: "all", marker: { role: "link", name: "Signal Fire 2024" } },
      { name: "Genres", param: "genres", marker: { role: "list", name: "Movie genres" } },
      { name: "Playlists", param: "playlists", marker: { role: "button", name: "New playlist" } },
    ],
    genresList: "Movie genres",
    genreChips: [`Action ${TOTAL} movies`, "Drama 1 movie"],
    detailsHref: id => `/movies/${id}`,
    api: {
      library: "/api/movies/library",
      genreItems: `/api/movies/genres/${GENRE_ID}/movies`,
      listKey: "movies",
      perPage: MOVIES_PER_PAGE,
    },
    bodies: {
      "/api/movies/stats": { total_movies: TOTAL },
      "/api/movies/genres": {
        genres: [
          {
            genre_id: GENRE_ID,
            genre_tag: "Action",
            movie_count: TOTAL,
            backdrop_path: nullableString("/action-backdrop.jpg"),
          },
          {
            genre_id: OTHER_GENRE_ID,
            genre_tag: "Drama",
            movie_count: 1,
            backdrop_path: nullableString(),
          },
        ] satisfies MovieGenreWithCountType[],
      },
      "/api/movies/playlists": { playlists: [] },
      "/api/tmdb/status": { available: true },
    },
    pages: { library, genre },
    cardPreload: pathname => movieCardPreload(pathname, byId),
    cards: {
      posterBacked: { name: "Signal Fire 2024", id: 101, poster: /\/api\/tmdb\/images\/w500\/signal-fire\.jpg$/ },
      posterless: { name: "Quiet Harbor 2022", id: 102 },
      pageTwo: "Verdant Run 2025",
      genrePageOne: "Sky Relay 2025",
      genrePageTwo: "Afterburn 2020",
    },
  };
}

function showsKind(): LibraryKind {
  const fill = (featured: ShowLibraryItemType[], prefix: string, startId: number) =>
    fillLibraryPage(featured, { prefix, startId, perPage: SHOWS_PER_PAGE }, libraryShow);

  const library: [ShowLibraryItemType[], ShowLibraryItemType[]] = [
    fill(
      [
        libraryShow(101, "Frost Harbor", 2024, "/frost-harbor.jpg"),
        libraryShow(102, "Quiet Channel", 2022),
      ],
      "Library Mock",
      1000,
    ),
    [libraryShow(201, "Verdant Coast", 2025, "/verdant-coast.jpg")],
  ];
  const genre: typeof library = [
    fill(
      [
        libraryShow(301, "Sky Relay", 2025, "/sky-relay.jpg"),
        libraryShow(302, "Cinder Avenue", 2021),
      ],
      "Drama Mock",
      2000,
    ),
    [libraryShow(325, "Afterglow", 2020, "/afterglow.jpg")],
  ];
  const byId = new Map([...library, ...genre].flat().map(show => [show.id, show]));

  return {
    name: "TV shows",
    path: "/tv-shows",
    title: "TV Shows - Igloo",
    heading: "TV Show Library",
    statsLabel: `Library statistics: ${TOTAL} shows`,
    tabs: [
      { name: "All Shows", param: "all", marker: { role: "link", name: "Frost Harbor 2024" } },
      { name: "Genres", param: "genres", marker: { role: "list", name: "TV show genres" } },
    ],
    genresList: "TV show genres",
    genreChips: [`Drama ${TOTAL} shows`, "Comedy 1 show"],
    detailsHref: id => `/tv-shows/${id}`,
    api: {
      library: "/api/shows/library",
      genreItems: `/api/shows/genres/${GENRE_ID}/shows`,
      listKey: "shows",
      perPage: SHOWS_PER_PAGE,
    },
    bodies: {
      "/api/shows/stats": { total_shows: TOTAL, total_seasons: TOTAL * 2, total_episodes: TOTAL * 12 },
      "/api/shows/genres": {
        genres: [
          {
            genre_id: GENRE_ID,
            genre_tag: "Drama",
            show_count: TOTAL,
            backdrop_path: nullableString("/drama-backdrop.jpg"),
          },
          {
            genre_id: OTHER_GENRE_ID,
            genre_tag: "Comedy",
            show_count: 1,
            backdrop_path: nullableString(),
          },
        ] satisfies ShowGenreWithCountType[],
      },
    },
    pages: { library, genre },
    cardPreload: pathname => showCardPreload(pathname, byId),
    cards: {
      posterBacked: { name: "Frost Harbor 2024", id: 101, poster: /\/api\/tmdb\/images\/w500\/frost-harbor\.jpg$/ },
      posterless: { name: "Quiet Channel 2022", id: 102 },
      pageTwo: "Verdant Coast 2025",
      genrePageOne: "Sky Relay 2025",
      genrePageTwo: "Afterglow 2020",
    },
  };
}

// The routes strip every default from the URL, so the canonical address of
// the default tab is the bare path and only another tab names itself.
const DEFAULT_TAB = "all";

function tabPath(kind: LibraryKind, tab: string) {
  return tab === DEFAULT_TAB ? kind.path : `${kind.path}?tab=${tab}`;
}

async function mockLibraryApi(page: Page, kind: LibraryKind) {
  const apiRequests: URL[] = [];

  const list = (pages: [unknown[], unknown[]]) => ({ url }: { url: URL }) => {
    apiRequests.push(url);
    const items = pages[url.searchParams.get("page") === "2" ? 1 : 0];
    return pagedList(url, kind.api.listKey, items, { total: TOTAL, perPage: kind.api.perPage });
  };

  await mockApi(page, {
    user: { is_admin: true },
    routes: {
      ...kind.bodies,
      [kind.api.library]: list(kind.pages.library),
      [kind.api.genreItems]: list(kind.pages.genre),
      // A full page whatever its chip counts: a short one could not stay scrolled.
      [kind.api.genreItems.replace(`/${GENRE_ID}/`, `/${OTHER_GENRE_ID}/`)]: list(
        kind.pages.library,
      ),
    },
    handle: async ({ route, url, method }) => {
      if (method !== "GET") {
        return false;
      }

      const preload = kind.cardPreload(url.pathname);
      if (preload !== undefined) {
        await fulfillJSON(route, apiResponse(preload));
        return true;
      }

      return false;
    },
  });

  return { apiRequests };
}

/**
 * Opens the All tab with the next session check due, and held until
 * `answerCheck`. The title gets `data-was-hidden` if the page is ever hidden.
 */
async function openWithSlowSessionCheck(page: Page, kind: LibraryKind) {
  await mockLibraryApi(page, kind);
  await page.clock.install();
  await page.goto(tabPath(kind, "all"));
  await expect(page.getByRole("button", { name: "Go to next page" })).toBeVisible();

  const title = page.getByRole("heading", { level: 1, name: kind.heading });
  await title.evaluate(h1 => {
    const watch = () => {
      if (!h1.checkVisibility()) h1.dataset.wasHidden = "";
    };
    new MutationObserver(watch).observe(document.body, {
      attributeFilter: ["style"],
      childList: true,
      subtree: true,
    });
  });

  await ageSessionCheck(page);
  const check = await gateRoute(page, "**/api/auth/user");
  return {
    title,
    /** Resolves past the second the router waits before its loading view. */
    checkAsked: async () => {
      await expect.poll(check.requested).toBe(true);
      await page.clock.runFor(2_000);
    },
    answerCheck: async () => {
      const answered = page.waitForResponse("**/api/auth/user");
      check.release();
      await answered;
      // Real time: a page hidden and shown within one frame keeps its focus.
      await page.waitForTimeout(1_000);
    },
  };
}

async function expectTabShown(page: Page, tab: LibraryTab) {
  if (tab.param === DEFAULT_TAB) {
    await expect(page).not.toHaveURL(/tab=/);
  } else {
    await expect(page).toHaveURL(new RegExp(`tab=${tab.param}`));
  }
  await expect(page.getByRole("tab", { name: tab.name })).toHaveAttribute("aria-selected", "true");

  const panel = page.getByRole("tabpanel", { name: tab.name });
  await expect(panel).toBeVisible();
  await expect(
    panel.getByRole(tab.marker.role, { name: tab.marker.name, exact: true }),
  ).toBeVisible();
}

for (const kind of [moviesKind(), showsKind()]) {
  test.describe(`${kind.name} library`, () => {
    test("shell and URL-backed tabs render accessibly", async ({ page }) => {
      await mockLibraryApi(page, kind);

      await page.setViewportSize(VIEWPORTS.desktop);
      await page.goto(tabPath(kind, "all"));

      await expect(page).toHaveTitle(kind.title);
      await expect(page.getByRole("heading", { name: kind.heading, level: 1 })).toBeVisible();
      await expect(page.getByRole("region", { name: kind.statsLabel })).toBeVisible();
      await expect(page.getByRole("tab")).toHaveCount(kind.tabs.length);

      const [firstTab, ...otherTabs] = kind.tabs;
      await expectTabShown(page, firstTab);
      for (const tab of [...otherTabs, firstTab]) {
        await page.getByRole("tab", { name: tab.name }).click();
        await expectTabShown(page, tab);
        await expectNoSkippedHeadingLevel(page);
      }
    });

    test("all tab renders cards and URL-backed pagination and sort", async ({ page }) => {
      const { apiRequests } = await mockLibraryApi(page, kind);

      await page.setViewportSize(VIEWPORTS.desktop);
      await page.goto(tabPath(kind, "all"));

      const { posterBacked, posterless } = kind.cards;
      await expect(page.getByRole("link", { name: posterBacked.name, exact: true })).toHaveAttribute(
        "href",
        kind.detailsHref(posterBacked.id),
      );
      await expect(page.getByRole("link", { name: posterless.name, exact: true })).toHaveAttribute(
        "href",
        kind.detailsHref(posterless.id),
      );
      await expect(cardFor(page, posterBacked.name).locator("img")).toHaveAttribute(
        "src",
        posterBacked.poster,
      );
      await expect(cardFor(page, posterless.name).locator("img")).toHaveCount(0);

      await page.getByRole("button", { name: "Go to next page" }).click();

      await expect(page).toHaveURL(/allPage=2/);
      await expectApiRequest(apiRequests, kind.api.library, {
        page: "2",
        per_page: String(kind.api.perPage),
        sort: "asc",
      });
      await expect(page.getByRole("link", { name: kind.cards.pageTwo, exact: true })).toBeVisible();

      // The grid does not order anything itself: it hands `sort` to the API
      // and renders what comes back. So the contract is that the toggle flips
      // the URL, returns to page one, and reaches the server.
      await page.getByRole("button", { name: "Sorted A to Z, click to sort Z to A" }).click();

      await expect(page).toHaveURL(/sort=desc/);
      await expect(page).not.toHaveURL(/allPage=/);
      await expectApiRequest(apiRequests, kind.api.library, { page: "1", sort: "desc" });
      await expect(
        page.getByRole("button", { name: "Sorted Z to A, click to sort A to Z" }),
      ).toBeVisible();
    });

    // The pagination leaves while a page loads, and would take focus with it.
    test("changing page on a phone moves focus to the list and the window to the top", async ({
      page,
    }) => {
      await mockLibraryApi(page, kind);

      await page.setViewportSize(VIEWPORTS.phone);
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.goto(tabPath(kind, "all"));

      await page.getByRole("button", { name: "Go to next page" }).press("Enter");

      const pageTwoCard = page.getByRole("link", { name: kind.cards.pageTwo, exact: true });
      await expect(pageTwoCard).toBeVisible();
      await expect(page.getByRole("heading", { level: 2, name: /^All / })).toBeFocused();
      expect(await page.evaluate(() => window.scrollY)).toBe(0);

      await page.keyboard.press("Tab");
      await expect(pageTwoCard).toBeFocused();
    });

    // The router's loading view would hide the page, which drops the focus to
    // the body for good.
    test("changing page during a slow session check never hides the list or loses its focus", async ({
      page,
    }) => {
      const { title, checkAsked, answerCheck } = await openWithSlowSessionCheck(page, kind);

      await page.getByRole("button", { name: "Go to next page" }).press("Enter");
      await checkAsked();
      await expect(page.getByRole("link", { name: kind.cards.pageTwo, exact: true })).toBeVisible();

      await answerCheck();
      await expect(page.getByRole("heading", { level: 2, name: /^All / })).toBeFocused();
      await expect(title).not.toHaveAttribute("data-was-hidden");
    });

    // Nothing gives this button its focus back, as paging does the heading.
    test("sorting during a slow session check leaves the focus on the button", async ({ page }) => {
      const { title, checkAsked, answerCheck } = await openWithSlowSessionCheck(page, kind);

      await page.getByRole("button", { name: "Sorted A to Z, click to sort Z to A" }).press("Enter");
      await checkAsked();
      await answerCheck();

      await expect(
        page.getByRole("button", { name: "Sorted Z to A, click to sort A to Z" }),
      ).toBeFocused();
      await expect(title).not.toHaveAttribute("data-was-hidden");
    });

    test("genres tab filters, paginates, sorts and clears through the URL", async ({ page }) => {
      const { apiRequests } = await mockLibraryApi(page, kind);

      await page.setViewportSize(VIEWPORTS.desktop);
      await page.goto(tabPath(kind, "genres"));

      const genresList = page.getByRole("list", { name: kind.genresList });
      const [genreChipName, singleChipName] = kind.genreChips;
      const genreChip = page.getByRole("button", { name: genreChipName });
      const nextPage = page.getByRole("button", { name: "Go to next page" });
      const genrePageTwoCard = page.getByRole("link", { name: kind.cards.genrePageTwo, exact: true });

      await expect(page.getByRole("tab", { name: "Genres" })).toHaveAttribute("aria-selected", "true");
      await expect(genresList).toBeVisible();
      await expect(genreChip).toBeVisible();
      await expect(page.getByRole("button", { name: singleChipName })).toBeVisible();
      // The first genre carries a backdrop and the second none: one tile shows
      // an image through the proxy, the other its bare fallback surface.
      await expect(genreChip.locator("img")).toHaveAttribute(
        "src",
        /^\/api\/tmdb\/images\/w500\/.+-backdrop\.jpg$/,
      );
      await expect(page.getByRole("button", { name: singleChipName }).locator("img")).toHaveCount(0);

      await genreChip.click();

      await expect(page).toHaveURL(new RegExp(`genreId=${GENRE_ID}`));
      await expect(page.getByRole("link", { name: kind.cards.genrePageOne, exact: true })).toBeVisible();
      await expectNoSkippedHeadingLevel(page);

      await nextPage.click();

      await expect(page).toHaveURL(/genresPage=2/);
      await expectApiRequest(apiRequests, kind.api.genreItems, {
        page: "2",
        per_page: String(kind.api.perPage),
        sort: "asc",
      });
      await expect(genrePageTwoCard).toBeVisible();

      await page.getByRole("button", { name: "Sorted A to Z, click to sort Z to A" }).click();

      await expect(page).toHaveURL(/sort=desc/);
      await expect(page).not.toHaveURL(/genresPage=/);
      await expect(page).toHaveURL(new RegExp(`genreId=${GENRE_ID}`));
      await expectApiRequest(apiRequests, kind.api.genreItems, { page: "1", sort: "desc" });

      // Clearing from a later page must drop the page along with the genre.
      await nextPage.click();
      await expect(page).toHaveURL(/genresPage=2/);
      await expect(genrePageTwoCard).toBeVisible();

      await page.getByRole("button", { name: "Clear genre filter" }).click();

      await expect(page).not.toHaveURL(/genreId=/);
      await expect(page).not.toHaveURL(/genresPage=2/);
      await expect(genresList).toBeVisible();
      await expect(genrePageTwoCard).toHaveCount(0);
      await expect(genreChip).toBeFocused();
    });

    // A search change navigates, and the router sends the window to the top
    // unless told otherwise; the results sit below the tiles.
    test("genre controls keep a phone's place in the results", async ({ page }) => {
      await mockLibraryApi(page, kind);

      await page.setViewportSize(VIEWPORTS.phone);
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.goto(tabPath(kind, "genres"));

      const genreChip = page.getByRole("button", { name: kind.genreChips[0] });
      const otherChip = page.getByRole("button", { name: kind.genreChips[1] });
      const heading = page.getByRole("heading", { level: 2, name: kind.genreChips[0].split(" ")[0] });
      const pageOneCard = page.getByRole("link", { name: kind.cards.genrePageOne, exact: true });
      const pageTwoCard = page.getByRole("link", { name: kind.cards.genrePageTwo, exact: true });
      const scrollY = () => page.evaluate(() => window.scrollY);
      const headingTop = () => heading.evaluate(element => element.getBoundingClientRect().top);

      await genreChip.click();
      await expect(pageOneCard).toBeVisible();
      await page.getByRole("link", { name: /^View results/ }).click();
      const resultsY = await scrollY();
      const resultsTop = await headingTop();
      expect(resultsY).toBeGreaterThan(0);

      // Comparing genres from a page scrolled a little.
      await page.evaluate(() => window.scrollTo(0, 40));
      await otherChip.click();
      await expect(
        page.getByRole("link", { name: kind.cards.posterBacked.name, exact: true }),
      ).toBeAttached();
      await expect(otherChip).toBeFocused();
      expect(await scrollY()).toBe(40);
      await genreChip.click();
      await expect(pageOneCard).toBeAttached();
      expect(await scrollY()).toBe(40);

      await page.getByRole("link", { name: /^View results/ }).click();
      await page.getByRole("button", { name: "Sorted A to Z, click to sort Z to A" }).click();
      const sorted = page.getByRole("button", { name: "Sorted Z to A, click to sort A to Z" });
      await expect(sorted).toBeFocused();
      await expect(pageOneCard).toBeVisible();
      expect(await scrollY()).toBe(resultsY);

      // The pagination leaves while a page loads: focus goes to the results.
      await page.getByRole("button", { name: "Go to next page" }).click();
      await expect(pageTwoCard).toBeInViewport();
      await expect(heading).toBeFocused();
      await expect(heading).toBeInViewport({ ratio: 1 });

      // Back from the short last page, the heading still reaches the top.
      await page.getByRole("button", { name: "Go to previous page" }).click();
      await expect(pageOneCard).toBeInViewport();
      await expect(heading).toBeFocused();
      expect(await headingTop()).toBeCloseTo(resultsTop, 0);

      await page.getByRole("button", { name: "Clear genre filter" }).click();
      await expect(genreChip).toBeFocused();
      await expect(genreChip).toBeInViewport({ ratio: 1 });
    });

    test("tabs avoid horizontal overflow on a phone", async ({ page }) => {
      await mockLibraryApi(page, kind);

      await page.setViewportSize(VIEWPORTS.phone);
      await page.goto(tabPath(kind, "all"));

      await expect(page.getByRole("navigation", { name: "pagination" })).toBeVisible();
      await expect(
        page.getByRole("link", { name: kind.cards.posterBacked.name, exact: true }),
      ).toBeVisible();
      await expectNoOverflowingElements(page);

      await page.getByRole("tab", { name: "Genres" }).click();
      await expect(page.getByRole("button", { name: kind.genreChips[0] })).toBeVisible();
      await expectNoOverflowingElements(page);

      await page.getByRole("button", { name: kind.genreChips[0] }).click();
      await expect(page.getByRole("link", { name: kind.cards.genrePageOne, exact: true })).toBeVisible();
      await expect(page.getByRole("navigation", { name: "pagination" })).toBeVisible();
      await expectNoOverflowingElements(page);
    });
  });
}

// Forced colors (high contrast) take away the fills that draw a button and
// mark what is selected (design-system §1.7).
for (const colorScheme of ["light", "dark"] as const) {
  test(`buttons, the selected tab and the current page keep an edge in forced colors, ${colorScheme}`, async ({
    page,
  }) => {
    const kind = moviesKind();
    await mockLibraryApi(page, kind);
    await page.emulateMedia({ forcedColors: "active", colorScheme });
    await page.setViewportSize(VIEWPORTS.desktop);
    await page.goto(tabPath(kind, "all"));
    await expect(
      page.getByRole("link", { name: kind.cards.posterBacked.name, exact: true }),
    ).toBeVisible();

    // From 3px outside the control to 5px inside it: what is drawn over the page.
    const edge = async (target: Locator) => {
      const pixels = await pixelsFromLeftEdge(page, target, -3, 8);
      return pixels.map(pixel => (pixel.join() === pixels[7].join() ? "." : "#")).join("");
    };
    const selectedTab = page.getByRole("tab", { name: "All Movies" });

    expect(await edge(page.getByRole("button", { name: /^Switch to/ })), "a ghost button").toBe(
      "...#....",
    );
    expect(await edge(page.getByRole("tab", { name: "Genres" })), "a tab").toBe("...#....");
    expect(await edge(selectedTab), "the selected tab").toBe("...###..");
    // Keyboard focus without a walk over the sidebar's links, which would preload their pages.
    await page.keyboard.press("Tab");
    await selectedTab.focus();
    expect(await edge(selectedTab), "the selected tab, focused").toBe("##.###..");

    const currentPage = page.getByRole("button", { name: "Page 1, current page" });
    expect(await edge(page.getByRole("button", { name: "Go to page 2" })), "a page").toBe(
      "...#....",
    );
    expect(await edge(currentPage), "the current page").toBe("...###..");
  });
}
