import { expect, test } from "./e2e-test";
import type { Page, Route } from "@playwright/test";
import type { TrackBrowserIssuesOptions } from "./e2e-browser-issues";
import {
  apiResponse,
  fulfillJSON,
  gateRoute,
  nullableInt64,
  nullableString,
  pagedList,
} from "./e2e-api";
import { expectPageHasNoHorizontalScroll, VIEWPORTS } from "./e2e-layout";
import { mockApi, silentWav } from "./e2e-mock-api";
import { SHOWS_PER_PAGE } from "../src/lib/constants";
import { GLACIER_SESSIONS_ID, glacierSessions } from "./fixtures/music";

type MockRoutes = NonNullable<Parameters<typeof mockApi>[1]>["routes"];

// The load error card (`AppLoadError` at start, `ShellLoadError` once the
// shell is up) and what leads to it: a session check without an answer and a
// page script that does not load.

/** An admin's album page, with an empty TV Shows page to go to. */
async function openAlbum(
  page: Page,
  routes: MockRoutes = {},
  viewport: { width: number; height: number } = VIEWPORTS.desktop,
) {
  await mockApi(page, {
    user: { is_admin: true },
    routes: {
      ...routes,
      [`/api/music/albums/details/${GLACIER_SESSIONS_ID}`]: glacierSessions,
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
      "/api/shows/stats": { total_shows: 0, total_seasons: 0, total_episodes: 0 },
      "/api/shows/library": ({ url }: { url: URL }) =>
        pagedList(url, "shows", [], { total: 0, perPage: SHOWS_PER_PAGE }),
    },
    handle: async ({ route, url }) => {
      if (!/^\/api\/music\/tracks\/\d+\/stream$/.test(url.pathname)) return false;
      await route.fulfill({ contentType: "audio/wav", body: silentWav(120) });
      return true;
    },
  });
  await page.clock.install();
  await page.setViewportSize(viewport);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();
}

/**
 * Past the minute in which the shell's guard answers from the cache, counted
 * from now and without firing the timers in between.
 */
async function ageSessionCheck(page: Page) {
  const now = await page.evaluate(() => Date.now());
  await page.clock.setSystemTime(now + 61_000);
}

/**
 * The requests a test fails on purpose and the app's reports of them. The
 * dev server's build words the last two differently from the built app.
 */
function failedRequests(errorText: string, failing: () => boolean): TrackBrowserIssuesOptions {
  return {
    ignoreRequestFailure: request => failing() && request.failure()?.errorText === errorText,
    ignoreConsole: (_type, text) =>
      failing() &&
      (text === `Failed to load resource: ${errorText}` ||
        text.startsWith("apiRequest failed: ") ||
        text.includes("ApiFailureError: ") ||
        text.startsWith("Warning: Error in route match")),
  };
}

const refuse = (route: Route) => route.abort("connectionrefused");

/**
 * Presses Try again from the keyboard and holds its session check past the
 * router's 1 s pendingMs. The loading view then takes the card's place and
 * the browser drops the focus of the hidden button.
 */
async function retryFromKeyboardAndFail(page: Page, loadingText: string) {
  const alert = page.getByRole("alert");
  const tryAgain = page.getByRole("button", { name: "Try again" });
  await expect(alert).toHaveText("Couldn’t load Igloo.");
  const check = await gateRoute(page, "**/api/auth/user", refuse);

  await tryAgain.focus();
  await page.keyboard.press("Enter");
  await expect.poll(check.requested).toBe(true);
  await page.clock.runFor(2_000);
  await expect(page.getByText(loadingText)).toBeVisible();
  await expect(tryAgain).toBeHidden();

  check.release();
  await expect(alert).toHaveText("Couldn’t load Igloo.");
  await expect(tryAgain).toBeFocused();

  // A retry that fails at once puts a new card in the old one's place.
  const failed = page.waitForEvent("requestfailed");
  await page.keyboard.press("Enter");
  await failed;
  await expect(alert).toHaveText("Couldn’t load Igloo.");
  await expect(tryAgain).toBeFocused();
}

/**
 * The page took the card's place: its landmark holds the focus the button
 * had, so the next Tab goes into the page and not to the top of the document.
 */
async function retryLandsInPage(page: Page) {
  await expect(page.getByRole("heading", { level: 1, name: "TV Show Library" })).toBeVisible();
  const main = page.locator("#main");
  await expect(main).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(main.locator(":focus")).toHaveCount(1);
}

test("the keyboard stays on Try again when a retry fails, with the shell up", async ({
  page,
  browserIssues,
}) => {
  let serverDown = false;
  browserIssues.ignore(failedRequests("net::ERR_CONNECTION_REFUSED", () => serverDown));
  await openAlbum(page);
  await ageSessionCheck(page);

  serverDown = true;
  await page.route("**/api/auth/user", refuse);
  await page.getByRole("link", { name: "TV Shows" }).first().click();

  await retryFromKeyboardAndFail(page, "Loading...");
  await expect(page.getByRole("search")).toBeVisible();
});

// Back and Forward in the browser's toolbar send the page no press.
test("a later card leaves the keyboard alone after a retry that worked", async ({
  page,
  browserIssues,
}) => {
  let serverDown = false;
  browserIssues.ignore(failedRequests("net::ERR_CONNECTION_REFUSED", () => serverDown));
  await openAlbum(page);
  await ageSessionCheck(page);
  const tryAgain = page.getByRole("button", { name: "Try again" });

  serverDown = true;
  await page.route("**/api/auth/user", refuse);
  await page.getByRole("link", { name: "TV Shows" }).first().click();
  await expect(tryAgain).toBeVisible();
  await page.unroute("**/api/auth/user", refuse);
  await tryAgain.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "TV Show Library" })).toBeVisible();

  await page.goBack();
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();
  await ageSessionCheck(page);
  await page.route("**/api/auth/user", refuse);
  await page.goForward();

  await expect(page.getByRole("alert")).toHaveText("Couldn’t load Igloo.");
  await expect(page).toHaveURL(/\/tv-shows$/);
  await expect(tryAgain).toBeVisible();
  await expect(tryAgain).not.toBeFocused();
});

test("the keyboard stays on Try again when a retry fails, at start", async ({
  page,
  browserIssues,
}) => {
  browserIssues.ignore(failedRequests("net::ERR_CONNECTION_REFUSED", () => true));
  await page.clock.install();
  await page.route("**/api/auth/user", refuse);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/");

  await retryFromKeyboardAndFail(page, "Starting Igloo...");
});

// The pointer over a link runs the guard of that link's page. A check
// without an answer says nothing about who is signed in.
test("a hover while the server is away keeps the reader's name and admin controls", async ({
  page,
  browserIssues,
}) => {
  let serverDown = false;
  browserIssues.ignore(failedRequests("net::ERR_CONNECTION_REFUSED", () => serverDown));
  await openAlbum(page);
  const account = page.getByRole("button", { name: "Account: Test User" });
  const adminMenu = page.getByRole("button", { name: "More options" });
  await expect(account).toBeVisible();
  await expect(adminMenu).toBeVisible();
  await ageSessionCheck(page);

  serverDown = true;
  await page.route("**/api/auth/user", refuse);
  const reported = page.waitForEvent("console", message =>
    message.text().startsWith("apiRequest failed: /api/auth/user"),
  );
  await page.getByRole("link", { name: "TV Shows" }).first().hover();
  await reported;
  // The pending view's timer among them, were there one to show.
  await page.clock.runFor(2_000);

  await expect(page).toHaveURL(new RegExp(`/music/album/${GLACIER_SESSIONS_ID}$`));
  await expect(account).toBeVisible();
  await expect(adminMenu).toBeVisible();

  // The page itself still gets the failure, and the name stays beside it.
  await page.getByRole("link", { name: "TV Shows" }).first().click();
  await expect(page.getByRole("alert")).toHaveText("Couldn’t load Igloo.");
  await expect(account).toBeVisible();

  await page.unroute("**/api/auth/user", refuse);
  serverDown = false;
  await page.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByRole("heading", { level: 1, name: "TV Show Library" })).toBeVisible();
  await expect(account).toBeVisible();
});

test("opening a page offline says so at once, and opens it when the connection is back", async ({
  page,
  context,
  browserIssues,
}) => {
  let offline = false;
  browserIssues.ignore(failedRequests("net::ERR_INTERNET_DISCONNECTED", () => offline));
  await openAlbum(page);
  await ageSessionCheck(page);

  offline = true;
  await context.setOffline(true);
  // The stubs would answer without a connection.
  const disconnected = (route: Route) => route.abort("internetdisconnected");
  await page.route("**/api/**", disconnected);
  await page.getByRole("link", { name: "TV Shows" }).first().click();

  await expect(page.getByRole("alert")).toHaveText("Couldn’t load Igloo. You’re offline.");
  await expect(page).toHaveURL(/\/tv-shows$/);
  await expect(page.getByRole("button", { name: "Account: Test User" })).toBeVisible();

  await page.unroute("**/api/**", disconnected);
  await context.setOffline(false);
  await expect(page.getByRole("heading", { level: 1, name: "TV Show Library" })).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);
  offline = false;
});

// For a minute after a check the guard answers from its cache, and the
// page's own requests wait for the connection.
test("a page opened offline shortly after a check says so too, and cached pages still open", async ({
  page,
  context,
  browserIssues,
}) => {
  let offline = false;
  browserIssues.ignore(failedRequests("net::ERR_INTERNET_DISCONNECTED", () => offline));
  await openAlbum(page);
  const disconnected = (route: Route) => route.abort("internetdisconnected");
  const disconnect = async () => {
    offline = true;
    await context.setOffline(true);
    await page.route("**/api/**", disconnected);
  };
  const tvShows = page.getByRole("heading", { level: 1, name: "TV Show Library" });

  await disconnect();
  await page.getByRole("link", { name: "TV Shows" }).first().click();

  await expect(page.getByRole("alert")).toHaveText("Couldn’t load Igloo. You’re offline.");
  await expect(page).toHaveURL(/\/tv-shows$/);
  await expect(page.getByRole("search")).toBeVisible();
  // The pending view's timer, were the page still waiting.
  await page.clock.runFor(2_000);
  await expect(page.getByText("Loading...")).toHaveCount(0);

  await page.unroute("**/api/**", disconnected);
  await context.setOffline(false);
  await expect(tvShows).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);

  await disconnect();
  await page.goBack();
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();
  await page.getByRole("link", { name: "TV Shows" }).first().click();
  await expect(tvShows).toBeVisible();
  await expect(page.getByRole("alert")).toHaveCount(0);
});

test("the keyboard goes on from the page after a retry that worked, with the shell up", async ({
  page,
  browserIssues,
}) => {
  let serverDown = false;
  browserIssues.ignore(failedRequests("net::ERR_CONNECTION_REFUSED", () => serverDown));
  await openAlbum(page);
  await ageSessionCheck(page);
  serverDown = true;
  await page.route("**/api/auth/user", refuse);
  await page.getByRole("link", { name: "TV Shows" }).first().click();
  const tryAgain = page.getByRole("button", { name: "Try again" });
  await expect(tryAgain).toBeVisible();

  await page.unroute("**/api/auth/user", refuse);
  await tryAgain.focus();
  await page.keyboard.press("Enter");

  await retryLandsInPage(page);
});

test("the keyboard goes on from the page after a retry that worked, at start", async ({
  page,
  browserIssues,
}) => {
  browserIssues.ignore(failedRequests("net::ERR_CONNECTION_REFUSED", () => true));
  await mockApi(page, {
    routes: {
      "/api/shows/stats": { total_shows: 0, total_seasons: 0, total_episodes: 0 },
      "/api/shows/library": ({ url }: { url: URL }) =>
        pagedList(url, "shows", [], { total: 0, perPage: SHOWS_PER_PAGE }),
    },
  });
  await page.route("**/api/auth/user", refuse);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/tv-shows");
  const tryAgain = page.getByRole("button", { name: "Try again" });
  await expect(tryAgain).toBeVisible();

  await page.unroute("**/api/auth/user", refuse);
  await tryAgain.focus();
  await page.keyboard.press("Enter");

  await retryLandsInPage(page);
});

/** A home page whose Continue Watching row leads to a movie's player. */
const HOME_WITH_A_MOVIE_TO_RESUME: MockRoutes = {
  "/api/watch-rooms": { rooms: [] },
  "/api/continue-watching": {
    items: [
      {
        kind: "movie",
        id: 104,
        title: "Ember Line",
        poster_path: nullableString("/ember-line.jpg"),
        backdrop_path: nullableString("/ember-line-backdrop.jpg"),
        overview: nullableString("A signal crew races a wildfire."),
        year: nullableInt64(2026),
        progress_sec: 1830,
        duration_sec: 5400,
      },
    ],
  },
  "/api/movies/latest": { movies: [] },
  "/api/shows/latest": { shows: [] },
  "/api/music/albums/latest": { albums: [] },
  "/api/tmdb/movies/in-theaters": { movies: [] },
  // Enough for the play page's loader to finish without a movie.
  "/api/movies/details/104": { movie: null },
  "/api/movies/104/technical-details": null,
  "/api/settings/playback": null,
};

test.describe("a page script the server no longer has", () => {
  test.skip(
    process.env.E2E_PRODUCTION !== "1",
    "Only the built app loads its pages through Vite's import helper",
  );

  // What a server update leaves behind for a tab that was open. The router's
  // own answer reloads the document, and the music with it.
  test("keeps the music and offers to reload Igloo", async ({ page, browserIssues }) => {
    let scriptMissing = false;
    browserIssues.ignore({
      ignoreConsole: (_type, text) =>
        scriptMissing &&
        (text === "Failed to load resource: the server responded with a status of 404 (Not Found)" ||
          text.includes("Missing script: ") ||
          text.includes("Error in route match")),
    });
    await openAlbum(page);
    await page.getByRole("button", { name: "Play Northern Drift" }).click();
    // Marked, so a player that was replaced does not count as the same one.
    await page.locator("audio").evaluate(audio => audio.setAttribute("data-first-player", ""));
    const playhead = () =>
      page.locator("audio[data-first-player]").evaluate((audio: HTMLAudioElement) =>
        audio.paused ? 0 : audio.currentTime,
      );
    await expect.poll(playhead).toBeGreaterThan(0);
    await page.getByRole("button", { name: "Minimize player (Escape)" }).click();
    let documentLoads = 0;
    page.on("load", () => {
      documentLoads += 1;
    });

    scriptMissing = true;
    const pageScript = /\/assets\/tv-shows-[^/]+\.js$/;
    await page.route(pageScript, route =>
      route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found" }),
    );
    await page.getByRole("link", { name: "TV Shows" }).first().click();

    await expect(page.getByRole("alert")).toHaveText("Couldn’t load this page.");
    await expect(page.getByRole("button", { name: "Try again" })).toHaveCount(0);
    await expect(page.getByRole("region", { name: "Audio player" })).toBeVisible();
    const before = await playhead();
    expect(before).toBeGreaterThan(0);
    await expect.poll(playhead).toBeGreaterThan(before);
    expect(documentLoads).toBe(0);

    // The reload finds the new version's page.
    await page.unroute(pageScript);
    scriptMissing = false;
    await page.getByRole("button", { name: "Reload Igloo" }).click();
    await expect(page.getByRole("heading", { level: 1, name: "TV Show Library" })).toBeVisible();
    expect(documentLoads).toBe(1);
  });

  // A video page pauses the music as soon as its loading view shows, and
  // leaves it paused. Its card comes without sidebar and header, so the mini
  // player under it is the way back to the music.
  test("leaves the paused music in reach under a video page's card", async ({
    page,
    browserIssues,
  }) => {
    let scriptMissing = false;
    browserIssues.ignore({
      ignoreConsole: (_type, text) =>
        scriptMissing &&
        (text === "Failed to load resource: the server responded with a status of 404 (Not Found)" ||
          text.includes("Missing script: ")),
    });
    await openAlbum(page, HOME_WITH_A_MOVIE_TO_RESUME);
    await page.getByRole("button", { name: "Play Northern Drift" }).click();
    const audio = page.locator("audio");
    const playhead = () => audio.evaluate((element: HTMLAudioElement) => element.currentTime);
    const paused = () => audio.evaluate((element: HTMLAudioElement) => element.paused);
    await expect.poll(playhead).toBeGreaterThan(0);
    await page.getByRole("button", { name: "Minimize player (Escape)" }).click();
    await page.getByRole("link", { name: "Home" }).first().click();
    const watching = page.getByRole("region", { name: "Continue Watching" });
    await expect(watching).toBeVisible();

    // The loading view's own script is still there: only the player changed.
    scriptMissing = true;
    await page.route(/\/assets\/VideoPlaybackPage-[^/]+\.js$/, route =>
      route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found" }),
    );
    const settings = await gateRoute(page, "**/api/settings/playback", route =>
      fulfillJSON(route, apiResponse(null)),
    );
    // From the keyboard: the pointer over the card would warm its details page.
    await watching.getByRole("link", { name: "Resume Ember Line 2026" }).focus();
    await page.keyboard.press("Enter");
    await expect.poll(settings.requested).toBe(true);
    await page.clock.runFor(2_000);
    await expect(page.getByText("Loading...")).toBeVisible();
    await expect.poll(paused).toBe(true);
    settings.release();

    await expect(page.getByRole("alert")).toHaveText("Couldn’t load this page.");
    await expect(page.getByRole("button", { name: "Reload Igloo" })).toBeVisible();
    const player = page.getByRole("region", { name: "Audio player" });
    await expect(player).toBeVisible();
    const position = await playhead();
    expect(position).toBeGreaterThan(0);
    await player.getByRole("button", { name: /^Play/ }).click();
    await expect.poll(paused).toBe(false);
    await expect.poll(playhead).toBeGreaterThan(position);

    // The loading view took the music's keys while it showed.
    await page.keyboard.press("k");
    await expect.poll(paused).toBe(true);
  });

  // That card has the window to itself: no sidebar or header, and no page
  // padding or room for the mini player but its own.
  for (const [name, viewport] of [
    ["a narrow phone", { width: 320, height: 568 }],
    ["a phone on its side", { width: 568, height: 320 }],
  ] as const) {
    test(`keeps a video page's card off the edges and clear of the mini player on ${name}`, async ({
      page,
      browserIssues,
    }) => {
      let scriptMissing = false;
      browserIssues.ignore({
        ignoreConsole: (_type, text) =>
          scriptMissing &&
          (text === "Failed to load resource: the server responded with a status of 404 (Not Found)" ||
            text.includes("Missing script: ")),
      });
      await openAlbum(page, HOME_WITH_A_MOVIE_TO_RESUME, viewport);
      await page.getByRole("button", { name: "Play Northern Drift" }).click();
      await expect
        .poll(() => page.locator("audio").evaluate((audio: HTMLAudioElement) => audio.currentTime))
        .toBeGreaterThan(0);
      await page.getByRole("button", { name: /^Minimize player/ }).click();
      await page.getByRole("button", { name: "Open navigation" }).click();
      await page.getByRole("link", { name: "Home", exact: true }).click();
      const watching = page.getByRole("region", { name: "Continue Watching" });
      await expect(watching).toBeVisible();

      scriptMissing = true;
      await page.route(/\/assets\/VideoPlaybackPage-[^/]+\.js$/, route =>
        route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found" }),
      );
      await watching.getByRole("link", { name: "Resume Ember Line 2026" }).focus();
      await page.keyboard.press("Enter");

      const alert = page.getByRole("alert");
      await expect(alert).toHaveText("Couldn’t load this page.");
      await expect(page.locator("[data-immersive]")).toBeVisible();
      const reload = page.getByRole("button", { name: "Reload Igloo" });
      const player = page.getByRole("region", { name: "Audio player" });
      await expect(player).toBeVisible();
      await expectPageHasNoHorizontalScroll(page);
      // The page's end, where a card taller than the room above the mini
      // player needs the room under it to scroll into.
      await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
      const card = await alert.locator("xpath=ancestor::div[contains(@class, 'rounded-xl')]").boundingBox();
      const button = await reload.boundingBox();
      const bar = await player.boundingBox();
      // The shell's page padding below `sm`.
      expect(card!.x).toBeGreaterThanOrEqual(16);
      expect(card!.x + card!.width).toBeLessThanOrEqual(viewport.width - 16);
      expect(card!.y + card!.height).toBeLessThanOrEqual(bar!.y);
      expect(button!.y + button!.height).toBeLessThanOrEqual(bar!.y);
    });
  }
});
