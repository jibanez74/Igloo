import { expect, test } from "./e2e-test";
import type { Locator, Page } from "@playwright/test";
import {
  cardFor,
  expectNoHorizontalOverflow,
  expectNoOverflowingElements,
  expectNoSkippedHeadingLevel,
  expectPageHasNoHorizontalScroll,
  tapCenter,
  VIEWPORTS,
} from "./e2e-layout";
import { MOVIES_PER_PAGE, SHOWS_PER_PAGE } from "../src/lib/constants";
import type {
  CreateMoviePlaylistRequest,
  MovieGenreWithCountType,
  MoviePlaylistDetailResponseType,
  MoviePlaylistRowType,
  MoviePlaylistSummaryType,
  MoviesLibraryListItemType,
  TmdbSearchMoviesRequest,
  TmdbSearchResultType,
  UpdateMoviePlaylistRequest,
} from "../src/types/movies";
import type { CreateNotificationRequest } from "../src/types/notifications";
import type { ShowGenreWithCountType } from "../src/types/shows";
import {
  apiResponse,
  fulfillJSON,
  gateRoute,
  nullableString,
  pagedList,
} from "./e2e-api";
import { expectedRefusalRules } from "./e2e-browser-issues";
import { apiReply, mockApi } from "./e2e-mock-api";
import {
  fillLibraryPage,
  libraryMovie,
  movieCardPreload,
  moviePlaylist,
} from "./fixtures/movies";
import { libraryShow, showCardPreload } from "./fixtures/shows";

// The movie-only half of the library page: playlists and the liked view. The
// tabs, grid, genres, pagination and sort both libraries share are covered by
// library-index.spec.ts. The genre tiles' "View results" link is covered at
// the end of this file, for both libraries.

const moviesPlaylistsPath = "/movies?tab=playlists";

const signalFire = libraryMovie(101, "Signal Fire", 2024, "/signal-fire.jpg");
const quietHarbor = libraryMovie(102, "Quiet Harbor", 2022);

// The route loader also warms the All Movies tab, so the library list serves
// the same pages as the liked view.
const moviePages = [
  fillLibraryPage(
    [signalFire, quietHarbor],
    { prefix: "Liked Mock", startId: 3000, perPage: MOVIES_PER_PAGE },
    libraryMovie,
  ),
  [libraryMovie(201, "Verdant Run", 2025, "/verdant-run.jpg")],
];

const moviesById = new Map(moviePages.flat().map(movie => [movie.id, movie]));

const initialPlaylists = [
  moviePlaylist(
    501,
    "Friday Feature",
    7,
    true,
    "Movies queued for the end of the week",
    "/api/static/playlists/friday-feature.jpg",
  ),
  // No cover of its own: its first four posters make the card's collage.
  moviePlaylist(502, "Guest Picks", 4, false, "Shared picks from another account", "", [
    "/guest-pick-1.jpg",
    "/guest-pick-2.jpg",
    "/guest-pick-3.jpg",
    "/guest-pick-4.jpg",
  ]),
];

/** The playlist row the detail and mutation envelopes carry: the summary without its counts. */
function moviePlaylistRow(playlist: MoviePlaylistSummaryType): MoviePlaylistRowType {
  return {
    id: playlist.id,
    user_id: playlist.user_id,
    name: playlist.name,
    description: playlist.description,
    cover_image: playlist.cover_image,
    is_public: playlist.is_public,
    movie_id: playlist.movie_id,
    content_type: playlist.content_type,
    created_at: playlist.created_at,
    updated_at: playlist.updated_at,
  };
}

// What TMDB finds for the Request Movie search.
const tmdbResults: TmdbSearchResultType[] = [
  {
    tmdb_id: 220289,
    title: "Coherence",
    release_date: "2013-09-19",
    overview: "Friends gather during a comet sighting.",
    poster_path: "/coherence.jpg",
    already_in_library: false,
  },
  {
    tmdb_id: 1001,
    title: "Signal Fire",
    release_date: "2024-03-01",
    overview: "",
    poster_path: "",
    already_in_library: true,
    library_movie_id: 101,
  },
];

function playlistNotFound(playlistId: number) {
  return { error: true, message: `Movie playlist ${playlistId} not found` };
}

async function mockMoviesApi(page: Page, { tmdbAvailable = true } = {}) {
  const playlists = [...initialPlaylists];
  // The owned playlist's first page; its count stays the summary's own number.
  const playlistMovies = new Map<number, MoviesLibraryListItemType[]>([
    [501, [signalFire, quietHarbor]],
  ]);
  const createdPlaylistRequests: CreateMoviePlaylistRequest[] = [];
  const updatedPlaylistRequests: UpdateMoviePlaylistRequest[] = [];
  const deletedPlaylistIds: number[] = [];
  const removedMovieRequests: { playlistId: number; movieId: number }[] = [];
  const tmdbSearchRequests: TmdbSearchMoviesRequest[] = [];
  const notificationRequests: CreateNotificationRequest[] = [];
  const libraryPage = ({ url }: { url: URL }) =>
    pagedList(url, "movies", moviePages[url.searchParams.get("page") === "2" ? 1 : 0], {
      total: 25,
      perPage: MOVIES_PER_PAGE,
    });

  await mockApi(page, {
    user: { is_admin: true },
    routes: {
      "POST /api/movies/playlists": ({ route }) => {
        const body = route.request().postDataJSON() as CreateMoviePlaylistRequest;
        createdPlaylistRequests.push(body);

        const playlist = moviePlaylist(
          600 + playlists.length,
          body.name,
          0,
          true,
          body.description ?? "",
        );
        playlists.push(playlist);
        return { playlist };
      },
      "/api/movies/stats": { total_movies: 25 },
      "/api/tmdb/status": { available: tmdbAvailable },
      "POST /api/tmdb/movies/search": ({ route }) => {
        tmdbSearchRequests.push(route.request().postDataJSON() as TmdbSearchMoviesRequest);
        return { results: tmdbResults };
      },
      "POST /api/notifications": ({ route }) => {
        notificationRequests.push(route.request().postDataJSON() as CreateNotificationRequest);
        return apiReply({ error: false, message: "Notification created" }, 201);
      },
      "/api/movies/playlists": () => ({ playlists }),
      "/api/movies/library": libraryPage,
      "/api/movies/liked": libraryPage,
    },
    handle: async ({ route, url, method }) => {
      const ownedMatch = url.pathname.match(/^\/api\/movies\/playlists\/(\d+)$/);
      if (ownedMatch && method === "PUT") {
        const body = route.request().postDataJSON() as UpdateMoviePlaylistRequest;
        updatedPlaylistRequests.push(body);

        // A full replace, like the server: a field the request leaves out is cleared.
        const index = playlists.findIndex(candidate => candidate.id === Number(ownedMatch[1]));
        playlists[index] = {
          ...playlists[index],
          name: body.name,
          description: nullableString(body.description ?? ""),
          cover_image: nullableString(body.cover_image ?? ""),
          is_public: body.is_public ?? false,
        };
        await fulfillJSON(route, apiResponse({ playlist: moviePlaylistRow(playlists[index]) }));
        return true;
      }

      if (ownedMatch && method === "DELETE") {
        const playlistId = Number(ownedMatch[1]);
        deletedPlaylistIds.push(playlistId);
        playlists.splice(playlists.findIndex(candidate => candidate.id === playlistId), 1);
        await fulfillJSON(route, { error: false, message: "Playlist deleted successfully" });
        return true;
      }

      const removal = url.pathname.match(/^\/api\/movies\/playlists\/(\d+)\/movies\/(\d+)$/);
      if (removal && method === "DELETE") {
        const playlistId = Number(removal[1]);
        const movieId = Number(removal[2]);
        removedMovieRequests.push({ playlistId, movieId });
        playlistMovies.set(
          playlistId,
          (playlistMovies.get(playlistId) ?? []).filter(candidate => candidate.id !== movieId),
        );
        const index = playlists.findIndex(candidate => candidate.id === playlistId);
        playlists[index] = { ...playlists[index], movie_count: playlists[index].movie_count - 1 };
        await fulfillJSON(route, { error: false, message: "Movie removed from playlist" });
        return true;
      }

      if (method !== "GET") {
        return false;
      }

      const preload = movieCardPreload(url.pathname, moviesById);
      if (preload !== undefined) {
        await fulfillJSON(route, apiResponse(preload));
        return true;
      }

      // Pointing at a playlist card preloads the playlist route's two queries.
      const playlistMatch = url.pathname.match(/^\/api\/movies\/playlists\/(\d+)(\/movies)?$/);
      if (playlistMatch) {
        const playlistId = Number(playlistMatch[1]);
        const playlist = playlists.find(candidate => candidate.id === playlistId);

        if (!playlist) {
          await fulfillJSON(route, playlistNotFound(playlistId), 404);
          return true;
        }

        if (playlistMatch[2]) {
          await fulfillJSON(route, apiResponse(pagedList(url, "movies", playlistMovies.get(playlistId) ?? [], {
            total: playlist.movie_count,
            perPage: MOVIES_PER_PAGE,
          })));
          return true;
        }

        await fulfillJSON(route, apiResponse({
          playlist: moviePlaylistRow(playlist),
          movie_count: playlist.movie_count,
          is_owner: playlist.is_owner,
          can_edit: playlist.can_edit,
          owner: { id: playlist.user_id, name: "Playlist Owner", avatar: null },
          collaborators: null,
        } satisfies MoviePlaylistDetailResponseType));
        return true;
      }

      return false;
    },
  });

  return {
    createdPlaylistRequests,
    updatedPlaylistRequests,
    deletedPlaylistIds,
    removedMovieRequests,
    tmdbSearchRequests,
    notificationRequests,
  };
}

test("playlists tab lists playlists and creates a playlist from the toolbar dialog", async ({ page }) => {
  const { createdPlaylistRequests } = await mockMoviesApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(moviesPlaylistsPath);

  const playlistsTab = page.getByRole("tab", { name: "Playlists" });
  const createPlaylistButton = page.getByRole("button", { name: "New playlist" });

  await expect(playlistsTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByText("2 playlists")).toBeVisible();

  const ownedPlaylist = "Friday Feature, 7 movies";
  const sharedPlaylist = "Guest Picks, By Riley Collaborator, 4 movies";
  await expect(page.getByRole("link", { name: ownedPlaylist })).toBeVisible();
  await expect(page.getByRole("link", { name: sharedPlaylist })).toBeVisible();
  await expect(cardFor(page, ownedPlaylist).getByText("Owner")).toBeVisible();
  await expect(cardFor(page, sharedPlaylist).getByText("Owner")).toHaveCount(0);
  await expect(page.getByText("Owner")).toHaveCount(1);
  // One playlist shows its own cover, the other a collage of four posters.
  await expect(cardFor(page, ownedPlaylist).locator("img")).toHaveCount(1);
  await expect(cardFor(page, sharedPlaylist).locator("img")).toHaveCount(4);
  await expect(page.getByRole("button", { name: "Liked movies" })).toBeVisible();

  await createPlaylistButton.click();

  const dialog = page.getByRole("dialog", { name: "Create New Playlist" });
  await expect(dialog).toBeVisible();

  await dialog.getByLabel("Name").fill("Roadshow Queue");
  await dialog.getByLabel("Description (optional)").fill("Titles waiting for a group watch");
  await dialog.getByRole("button", { name: "Create Playlist" }).click();

  await expect.poll(() => createdPlaylistRequests).toEqual([
    {
      name: "Roadshow Queue",
      description: "Titles waiting for a group watch",
      is_public: false,
    },
  ]);
  await expect(dialog).toBeHidden();
  await expect(createPlaylistButton).toBeFocused();
  await expect(page.getByRole("link", { name: "Roadshow Queue, 0 movies" })).toBeVisible();
});

test("renaming a movie playlist from its page retitles the tab", async ({ page }) => {
  const { updatedPlaylistRequests } = await mockMoviesApi(page);

  await page.goto("/movies/playlist/501");

  await expect(page.getByRole("heading", { level: 1, name: "Friday Feature" })).toBeVisible();
  await expect(page).toHaveTitle("Friday Feature - Igloo");

  const editButton = page.getByRole("button", { name: "Edit playlist" });
  await editButton.click();
  const dialog = page.getByRole("dialog", { name: "Edit Playlist" });
  await expect(dialog.getByRole("textbox", { name: /^Name/ })).toHaveValue("Friday Feature");
  await expect(dialog.getByLabel("Description (optional)")).toHaveValue(
    "Movies queued for the end of the week",
  );
  await dialog.getByRole("textbox", { name: /^Name/ }).fill("Friday Night Feature");
  await dialog.getByRole("button", { name: "Save Changes" }).click();

  // PUT replaces every field, so the page must resend what it did not edit.
  await expect.poll(() => updatedPlaylistRequests).toEqual([
    {
      name: "Friday Night Feature",
      description: "Movies queued for the end of the week",
      cover_image: "/api/static/playlists/friday-feature.jpg",
      is_public: false,
    },
  ]);
  await expect(dialog).toBeHidden();
  await expect(editButton).toBeFocused();
  await expect(page.getByRole("heading", { level: 1, name: "Friday Night Feature" })).toBeVisible();
  // The head only reruns on a router load: the dialog refetches the details
  // and then reloads the route, or the tab keeps the old name.
  await expect(page).toHaveTitle("Friday Night Feature - Igloo");
});

test("deleting a movie playlist from its page returns to the playlists tab", async ({ page }) => {
  const { deletedPlaylistIds } = await mockMoviesApi(page);

  // Arriving from the tab leaves its list cached, which the tab renders from
  // on the way back.
  await page.goto(moviesPlaylistsPath);
  await page.getByRole("link", { name: "Friday Feature, 7 movies" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Friday Feature" })).toBeVisible();

  await page.getByRole("button", { name: "Delete playlist" }).click();
  const confirm = page.getByRole("alertdialog", { name: "Delete playlist" });
  await expect(confirm).toContainText("Are you sure you want to delete “Friday Feature”?");
  // Hold the list's refetch: the deleted card must be gone before it lands.
  // The refetch answers with a new count, so its arrival is visible.
  const playlistsList = await gateRoute(page, /\/api\/movies\/playlists$/, route =>
    fulfillJSON(route, apiResponse({ playlists: [{ ...initialPlaylists[1], movie_count: 5 }] })),
  );
  await confirm.getByRole("button", { name: "Delete" }).click();

  await expect.poll(() => deletedPlaylistIds).toEqual([501]);
  await expect(page).toHaveURL(/\/movies\?.*tab=playlists/);
  await expect(page.getByRole("tab", { name: "Playlists" })).toHaveAttribute("aria-selected", "true");
  await expect(page.getByText("Playlist deleted")).toBeVisible();
  await expect(page.getByRole("link", { name: "Guest Picks, By Riley Collaborator, 4 movies" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Friday Feature, 7 movies" })).toHaveCount(0);
  await expect(page.getByText("1 playlist", { exact: true })).toBeVisible();
  // And the delete marked the list stale, so it is fetched again.
  await expect.poll(playlistsList.requested).toBe(true);
  playlistsList.release();
  await expect(page.getByRole("link", { name: "Guest Picks, By Riley Collaborator, 5 movies" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Friday Feature, 7 movies" })).toHaveCount(0);
  await expect(page.getByText("1 playlist", { exact: true })).toBeVisible();
});

// Radix's own `disabled` took the item off the pointer and out of the arrow-key
// order, so its reason (then a native `title`) never showed.
test("an unavailable Request Movie is reachable and says why on focus and on hover", async ({ page }) => {
  await mockMoviesApi(page, { tmdbAvailable: false });
  const reason = "TMDB search is unavailable on this server.";

  await page.goto("/movies");
  await page.getByRole("button", { name: "More options" }).click();

  const item = page.getByRole("menuitem", { name: /^Request Movie unavailable/ });
  await expect(item).toHaveAccessibleName(`Request Movie unavailable. ${reason}`);
  await expect(item).toHaveAttribute("aria-disabled", "true");

  // Radix moves focus just after the menu opens and just after each arrow key;
  // a key sent before that is lost.
  await expect(page.getByRole("menu")).toBeFocused();
  for (const name of ["Liked movies", "Movie playlists", "Refresh Library", /^Request Movie/]) {
    await page.keyboard.press("ArrowDown");
    await expect(page.getByRole("menuitem", { name })).toBeFocused();
  }

  const tooltip = page.locator('[data-slot="tooltip-content"]');
  await expect(tooltip).toHaveText(reason);
  // It draws above the menu it explains.
  await expect.poll(() => tooltip.evaluate(element => {
    const box = element.getBoundingClientRect();
    const top = document.elementFromPoint(box.x + box.width / 2, box.y + box.height / 2);
    return top !== null && element.contains(top);
  })).toBe(true);

  // Escape dismisses the open tooltip first (WCAG 1.4.13), not the menu.
  await page.keyboard.press("Escape");
  await expect(tooltip).toHaveCount(0);
  await expect(item).toBeFocused();

  // Choosing it does nothing: the menu stays open on it. Enter clicks the
  // item, which also closes a tooltip, so this runs after the Escape check.
  await page.keyboard.press("Enter");
  await expect(item).toBeFocused();

  await page.keyboard.press("Escape");
  await expect(item).toHaveCount(0);

  await page.getByRole("button", { name: "More options" }).click();
  await item.hover();
  await expect(tooltip).toHaveText(reason);
});

test("Request Movie searches TMDB and sends the picked movie to the admin queue", async ({
  page,
}) => {
  const { tmdbSearchRequests, notificationRequests } = await mockMoviesApi(page);

  await page.goto("/movies");
  const moreOptions = page.getByRole("button", { name: "More options" });
  await moreOptions.click();
  await page.getByRole("menuitem", { name: "Request Movie" }).click();

  const dialog = page.getByRole("dialog", { name: "Request Movie" });
  // Neither matches the pick, so the request below must take its title and
  // year from the chosen result, not from the form.
  await dialog.getByLabel("Title").fill("Coher");
  await dialog.getByLabel("Year").fill("2014");
  await dialog.getByRole("button", { name: "Search TMDB" }).click();

  await expect(dialog.getByText("2 results found")).toBeVisible();
  expect(tmdbSearchRequests).toEqual([{ title: "Coher", year: 2014 }]);
  // The radio itself is visually hidden: the card is what a pointer picks.
  await dialog.getByText("TMDB ID: 220289").click();
  await expect(dialog.getByRole("radio", { name: /^Coherence/ })).toBeChecked();
  await dialog.getByRole("button", { name: "Send Request" }).click();

  await expect(dialog).toHaveCount(0);
  await expect(page.getByText("Movie request created")).toBeVisible();
  await expect(
    page.getByText('"Coherence" was sent to the admin notification queue.'),
  ).toBeVisible();
  await expect(moreOptions).toBeFocused();
  expect(notificationRequests).toEqual([
    {
      title: "movie_request",
      message: [
        "Requester: Test User <test@example.com>",
        "Movie: Coherence",
        "Year: 2013",
        "TMDB ID: 220289",
        "TMDB URL: https://www.themoviedb.org/movie/220289",
      ].join("\n"),
    },
  ]);
});

test("removing a movie from a playlist page drops its card and updates the count", async ({ page }) => {
  const { removedMovieRequests } = await mockMoviesApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/movies/playlist/501");

  await expect(page.getByText("7 movies")).toBeVisible();
  const card = cardFor(page, "Quiet Harbor 2022");
  await expect(card).toBeVisible();
  await expectNoSkippedHeadingLevel(page);
  const menuButton = card.getByRole("button", { name: "More actions for Quiet Harbor" });
  // The card's menu reveals with the card, like its play control.
  await expect(menuButton.locator("..")).toHaveCSS("opacity", "0");
  await card.hover();
  await expect(menuButton.locator("..")).toHaveCSS("opacity", "1");

  await menuButton.click();
  await page.getByRole("menuitem", { name: "Remove from Playlist" }).click();

  await expect.poll(() => removedMovieRequests).toEqual([{ playlistId: 501, movieId: 102 }]);
  await expect(page.getByText("Movie removed from playlist")).toBeVisible();
  await expect(card).toHaveCount(0);
  await expect(cardFor(page, "Signal Fire 2024")).toBeVisible();
  await expect(page.getByText("6 movies")).toBeVisible();
});

for (const { width, deviceScaleFactor, size } of [
  { width: 1440, deviceScaleFactor: 1, size: "w342" },
  { width: 1440, deviceScaleFactor: 3, size: "w500" },
  // Small enough only by the card's measured width: 50vw would ask for w500.
  { width: 375, deviceScaleFactor: 2, size: "w342" },
]) {
  test.describe(`on a ${width}px ${deviceScaleFactor}x screen`, () => {
    test.use({ viewport: { width, height: 900 }, deviceScaleFactor });

    test(`a poster card loads the ${size} copy`, async ({ page }) => {
      await mockMoviesApi(page);

      await page.goto("/movies/playlist/501");

      const poster = cardFor(page, "Signal Fire 2024").locator("img");
      await expect(poster).toHaveJSProperty("complete", true);
      expect(await poster.evaluate((img: HTMLImageElement) => new URL(img.currentSrc).pathname)).toBe(
        `/api/tmdb/images/${size}/signal-fire.jpg`,
      );
    });
  });
}

test("a poster whose smaller copy is missing shows the full one", async ({ page, browserIssues }) => {
  const smallCopy = "/api/tmdb/images/w342/signal-fire.jpg";
  browserIssues.ignore(expectedRefusalRules({ method: "GET", path: smallCopy, status: 404 }));
  await mockMoviesApi(page);
  await page.route(`**${smallCopy}`, route => route.fulfill({ status: 404 }));

  const refused = page.waitForResponse(`**${smallCopy}`);
  await page.goto("/movies/playlist/501");
  await refused;

  const poster = cardFor(page, "Signal Fire 2024").locator("img");
  await expect
    .poll(() =>
      poster.evaluate(
        (img: HTMLImageElement) => img.naturalWidth > 0 && new URL(img.currentSrc).pathname,
      ),
    )
    .toBe("/api/tmdb/images/w500/signal-fire.jpg");
});

test.describe("on a touch phone", () => {
  test.use({ viewport: VIEWPORTS.phone, hasTouch: true, isMobile: true });

  // Nothing hovers on a touch screen, so the card menu is always shown there.
  test("the playlist card menu is shown without hover", async ({ page }) => {
    await mockMoviesApi(page);

    await page.goto("/movies/playlist/501");

    const menuButton = page.getByRole("button", { name: "More actions for Signal Fire" });
    await expect(menuButton).toBeVisible();
    await expect(menuButton.locator("..")).toHaveCSS("opacity", "1");
  });

  // The play control only shows on hover, so a tap must not land on it unseen.
  test("a tap in the middle of a poster opens the movie, not the player", async ({ page }) => {
    await mockMoviesApi(page);

    await page.goto("/movies/playlist/501");

    await tapCenter(page, page.getByRole("link", { name: "Play Signal Fire 2024" }));

    await expect(page).toHaveURL(/\/movies\/101$/);
  });

  test("the keyboard still reaches and shows a poster's play control", async ({ page }) => {
    await mockMoviesApi(page);

    await page.goto("/movies/playlist/501");

    const play = page.getByRole("link", { name: "Play Signal Fire 2024" });
    await expect(play).toHaveCSS("width", "1px");
    await page.getByRole("link", { name: "Signal Fire 2024", exact: true }).focus();
    await page.keyboard.press("Tab");
    await expect(play).toBeFocused();
    await expect(play).toHaveCSS("width", "56px");
    await expect(play).toHaveCSS("opacity", "1");
  });
});

test("switching to the playlists tab commits at once and shows its skeleton", async ({ page }) => {
  await mockMoviesApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/movies");

  const playlistsTab = page.getByRole("tab", { name: "Playlists" });
  await expect(playlistsTab).toBeVisible();

  const playlistsList = await gateRoute(page, /\/api\/movies\/playlists$/);
  await playlistsTab.click();

  // The loader only starts an in-page tab's query, so the tab is selected
  // while the playlists load and the grid's skeleton covers the wait.
  await expect(playlistsTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("status", { name: "Loading playlists" })).toBeVisible();

  playlistsList.release();
  await expect(page.getByText("2 playlists")).toBeVisible();
});

test("playlists tab opens liked movies subview with URL-backed pagination", async ({ page }) => {
  await mockMoviesApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(moviesPlaylistsPath);

  await page.getByRole("button", { name: "Liked movies" }).click();

  await expect(page).toHaveURL(/tab=playlists/);
  await expect(page).toHaveURL(/playlistsView=liked/);
  await expect(page.getByRole("button", { name: "Back to playlists" })).toBeVisible();
  await expect(page.getByRole("heading", { level: 2, name: "Liked Movies" })).toBeVisible();
  await expect(page.getByText("25 movies", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Signal Fire 2024", exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Play Signal Fire 2024" })).toHaveAttribute("href", "/movies/101/play");
  await expect(page.getByRole("navigation", { name: "pagination" })).toBeVisible();

  await page.getByRole("button", { name: "Go to next page" }).click();

  await expect(page).toHaveURL(/playlistsPage=2/);
  await expect(page.getByRole("link", { name: "Verdant Run 2025", exact: true })).toBeVisible();
  await expect(page.getByRole("heading", { level: 2, name: "Liked Movies" })).toBeFocused();
  await expect(page.getByRole("link", { name: "Play Verdant Run 2025" })).toHaveAttribute("href", "/movies/201/play");

  await page.getByRole("button", { name: "Back to playlists" }).click();

  await expect(page).not.toHaveURL(/playlistsView=liked/);
  await expect(page).not.toHaveURL(/playlistsPage=2/);
  await expect(page).toHaveURL(/tab=playlists/);
  // Focus returns to the button that opened the view.
  await expect(page.getByRole("button", { name: "Liked movies" })).toBeFocused();
  await expect(page.getByRole("button", { name: "New playlist" })).toBeVisible();
});

test("playlists and liked views avoid horizontal overflow on a phone and skip no heading level", async ({ page }) => {
  await mockMoviesApi(page);

  await page.setViewportSize(VIEWPORTS.phone);
  await page.goto(moviesPlaylistsPath);

  await expect(page.getByRole("link", { name: "Friday Feature, 7 movies" })).toBeVisible();
  await expectNoOverflowingElements(page);
  await expectNoSkippedHeadingLevel(page);

  await page.getByRole("button", { name: "Liked movies" }).click();

  await expect(page.getByRole("link", { name: "Signal Fire 2024", exact: true })).toBeVisible();
  await expect(page.getByRole("navigation", { name: "pagination" })).toBeVisible();
  await expectNoOverflowingElements(page);
  await expectNoSkippedHeadingLevel(page);
});

// "View results" on the genre tiles (LibraryGenresTab). With TMDB's whole
// genre list, the tile grid pushes a picked genre's results under the first
// screen of a phone. "Science Fiction" is the third tile: the right-hand
// column of a phone, with a name that takes two lines there.
const movieGenres: MovieGenreWithCountType[] = [
  "Action",
  "Adventure",
  "Science Fiction",
  "Animation",
  "Comedy",
  "Crime",
  "Documentary",
  "Drama",
  "Family",
  "Fantasy",
  "History",
  "Horror",
  "Music",
  "Mystery",
  "Romance",
  "TV Movie",
  "Thriller",
  "War",
  "Western",
].map((name, index) => ({
  genre_id: 10 + index,
  genre_tag: name,
  movie_count: 25,
  backdrop_path: index % 2 === 0 ? nullableString(`/genre-${index}.jpg`) : nullableString(),
}));

async function mockMovieGenresApi(page: Page) {
  await mockApi(page, {
    routes: {
      "/api/movies/stats": { total_movies: 25 },
      "/api/tmdb/status": { available: true },
      "/api/movies/genres": { genres: movieGenres },
    },
    handle: async ({ route, url, method }) => {
      if (method !== "GET") return false;

      if (/^\/api\/movies\/genres\/\d+\/movies$/.test(url.pathname)) {
        await fulfillJSON(
          route,
          apiResponse(
            pagedList(url, "movies", moviePages[0], { total: 25, perPage: MOVIES_PER_PAGE }),
          ),
        );
        return true;
      }

      // The page scrolls under a resting pointer, which may then sit on a card.
      const preload = movieCardPreload(url.pathname, moviesById);
      if (preload === undefined) return false;
      await fulfillJSON(route, apiResponse(preload));
      return true;
    },
  });
}

/** The element's whole box is on screen and clear of the sticky app header. */
async function expectFullyInView(page: Page, locator: Locator, label: string) {
  // Retried: the jump scrolls smoothly.
  await expect(async () => {
    const [box, header] = await Promise.all([
      locator.boundingBox(),
      page.getByRole("banner").boundingBox(),
    ]);
    const viewport = page.viewportSize();
    if (!box || !header || !viewport) {
      throw new Error(`${label}, the app header and the viewport must all have a size`);
    }

    expect(box.y, `${label} starts under the app header`).toBeGreaterThanOrEqual(
      header.y + header.height,
    );
    expect(box.y + box.height, `${label} ends above the fold`).toBeLessThanOrEqual(
      viewport.height,
    );
    expect(box.x, `${label} starts inside the left edge`).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width, `${label} ends inside the right edge`).toBeLessThanOrEqual(
      viewport.width,
    );
  }).toPass({ timeout: 5000 });
}

for (const [device, viewport] of [
  ["phone", VIEWPORTS.phone],
  ["tablet", VIEWPORTS.tablet],
] as const) {
  test(`View results takes a ${device} from the picked genre tile to its results`, async ({ page }) => {
    await mockMovieGenresApi(page);
    await page.setViewportSize(viewport);
    await page.goto("/movies?tab=genres");

    const tile = page.getByRole("button", { name: "Action 25 movies" });
    const viewResults = page.getByRole("link", { name: "View results for Action" });
    const heading = page.getByRole("heading", { level: 2, name: "Action", exact: true });
    const firstCard = page.getByRole("link", { name: "Signal Fire 2024", exact: true });

    await expect(tile).toBeVisible();
    await expect(viewResults).toHaveCount(0);

    await tile.click();

    // Choosing a genre does not move focus and does not scroll to the
    // results: they start where the audit found them, under the tiles.
    await expect(firstCard).toBeAttached();
    await expect(tile).toBeFocused();
    expect(await page.evaluate(() => window.scrollY)).toBe(0);
    await expect(firstCard).not.toBeInViewport({ ratio: 1 });
    if (device === "phone") {
      expect((await heading.boundingBox())?.y).toBeGreaterThan(viewport.height);
    }

    await expectFullyInView(page, viewResults, "View results");
    const pickedUrl = page.url();

    // The next Tab stop after the picked tile.
    await page.keyboard.press("Tab");
    await expect(viewResults).toBeFocused();
    await page.keyboard.press("Enter");

    await expect(heading).toBeFocused();
    await expectFullyInView(page, heading, "the results heading");
    await expect(firstCard).toBeInViewport();
    expect(page.url()).toBe(pickedUrl);
  });
}

for (const { name, genreId, genre, viewport } of [
  // Its row ends below the first screen.
  { name: "the last tile on a phone", genreId: 28, genre: "Western", viewport: VIEWPORTS.phone },
  // Without the results the page ends one screen under the first row.
  {
    name: "the first tile on a short phone",
    genreId: 10,
    genre: "Action",
    viewport: { width: 360, height: 640 },
  },
]) {
  test(`clearing a genre from its results shows ${name}, which takes focus`, async ({ page }) => {
    await mockMovieGenresApi(page);
    await page.setViewportSize(viewport);
    await page.goto(`/movies?tab=genres&genreId=${genreId}`);

    const tile = page.getByRole("button", { name: `${genre} 25 movies` });
    await page.getByRole("link", { name: `View results for ${genre}` }).click();
    await expectFullyInView(
      page,
      page.getByRole("heading", { level: 2, name: genre, exact: true }),
      "the results heading",
    );
    await page.getByRole("button", { name: "Clear genre filter" }).click();

    await expect(tile).toBeFocused();
    await expectFullyInView(page, tile, "the tile");
  });
}

test("no genre name is cut on a small phone", async ({ page }) => {
  await mockMovieGenresApi(page);
  for (const width of [320, 360]) {
    await page.setViewportSize({ width, height: 800 });
    await page.goto("/movies?tab=genres");

    const tiles = page.getByRole("list", { name: "Movie genres" }).getByRole("button");
    await expect(tiles).toHaveCount(movieGenres.length);
    for (const { genre_tag } of movieGenres) {
      const name = tiles.getByText(genre_tag, { exact: true });
      expect(
        await name.evaluate(
          element =>
            element.scrollWidth <= element.clientWidth &&
            element.scrollHeight <= element.clientHeight,
        ),
        `${genre_tag} is shown whole at ${width}px`,
      ).toBe(true);
    }
    if (width === 360) {
      const name = tiles.getByText("Documentary", { exact: true });
      expect((await name.boundingBox())?.height, "Documentary takes one line").toBeLessThan(25);
    }
  }
});

test("View results jumps without a smooth scroll under reduced motion", async ({ page }) => {
  await mockMovieGenresApi(page);
  await page.setViewportSize(VIEWPORTS.phone);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/movies?tab=genres&genreId=10");

  const heading = page.getByRole("heading", { level: 2, name: "Action", exact: true });
  await expect(heading).toBeVisible();

  // The whole distance is covered by the time the press returns: read in the
  // page, in the same task as the click.
  const jump = await page
    .getByRole("link", { name: "View results for Action" })
    .evaluate((link: HTMLAnchorElement) => {
      const target = document.querySelector<HTMLElement>(link.hash);
      if (!target) throw new Error("the link names no element");
      const before = target.getBoundingClientRect().top;
      link.click();
      return { before, after: target.getBoundingClientRect().top, innerHeight: window.innerHeight };
    });

  expect(jump.before).toBeGreaterThan(jump.innerHeight);
  expect(jump.after).toBeLessThan(jump.innerHeight / 2);
  await expect(heading).toBeFocused();
});

test("View results fits a 360px phone above a two-line genre name and leaves the grid alone", async ({ page }) => {
  await mockMovieGenresApi(page);
  await page.setViewportSize({ width: 360, height: 800 });
  await page.goto("/movies?tab=genres");

  const grid = page.getByRole("list", { name: "Movie genres" });
  const tile = page.getByRole("button", { name: "Science Fiction 25 movies" });
  const tileName = tile.getByText("Science Fiction", { exact: true });
  const viewResults = page.getByRole("link", { name: "View results for Science Fiction" });

  await expect(tile).toBeVisible();
  const gridBefore = await grid.boundingBox();
  const tileBefore = await tile.boundingBox();

  await tile.click();

  await expect(viewResults).toBeVisible();
  await expectPageHasNoHorizontalScroll(page);
  await expectNoHorizontalOverflow(viewResults, "View results");

  // No row grew to make room for the link.
  expect(await grid.boundingBox()).toEqual(gridBefore);
  expect(await tile.boundingBox()).toEqual(tileBefore);

  const [linkBox, nameBox] = await Promise.all([viewResults.boundingBox(), tileName.boundingBox()]);
  if (!linkBox || !nameBox || !tileBefore) throw new Error("the link, the name and the tile must be rendered");
  // The name takes two lines here, the tallest band a tile draws.
  expect(nameBox.height).toBeGreaterThan(30);
  expect(linkBox.y + linkBox.height, "the link ends above the genre's name").toBeLessThanOrEqual(
    nameBox.y,
  );
  expect(linkBox.x, "the link starts inside its tile").toBeGreaterThanOrEqual(tileBefore.x);
  expect(linkBox.x + linkBox.width, "the link ends inside its tile").toBeLessThanOrEqual(
    tileBefore.x + tileBefore.width,
  );
  // Tall enough to press (WCAG 2.5.8), with its words in full.
  expect(linkBox.height).toBeGreaterThanOrEqual(24);
  expect(
    await viewResults
      .getByText("View results", { exact: true })
      .evaluate(words => words.scrollWidth <= words.clientWidth),
    "the link's words are not cut short",
  ).toBe(true);
});

test("the TV Shows library offers View results for a picked genre too", async ({ page }) => {
  const shows = [libraryShow(301, "Sky Relay", 2025, "/sky-relay.jpg")];
  const showsById = new Map(shows.map(show => [show.id, show]));

  await mockApi(page, {
    routes: {
      "/api/shows/stats": { total_shows: 1, total_seasons: 2, total_episodes: 12 },
      "/api/shows/genres": {
        genres: [
          {
            genre_id: 10,
            genre_tag: "Drama",
            show_count: 1,
            backdrop_path: nullableString("/drama-backdrop.jpg"),
          },
        ] satisfies ShowGenreWithCountType[],
      },
      "/api/shows/genres/10/shows": ({ url }) =>
        pagedList(url, "shows", shows, { total: 1, perPage: SHOWS_PER_PAGE }),
    },
    handle: async ({ route, url, method }) => {
      const preload = method === "GET" ? showCardPreload(url.pathname, showsById) : undefined;
      if (preload === undefined) return false;
      await fulfillJSON(route, apiResponse(preload));
      return true;
    },
  });
  await page.setViewportSize(VIEWPORTS.phone);
  await page.goto("/tv-shows?tab=genres");

  await page.getByRole("button", { name: "Drama 1 show" }).click();

  const viewResults = page.getByRole("link", { name: "View results for Drama" });
  await expect(viewResults).toBeVisible();
  await page.keyboard.press("Tab");
  await expect(viewResults).toBeFocused();
  await page.keyboard.press("Enter");

  await expect(page.getByRole("heading", { level: 2, name: "Drama", exact: true })).toBeFocused();
});
