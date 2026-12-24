import { expect, test } from "./e2e-test";
import type { BrowserContext, Page } from "@playwright/test";
import type { AuthUser } from "../src/types/user";
import {
  apiResponse,
  fulfillJSON,
  gateRoute,
  getApiData,
  nullableInt64,
  nullableString,
} from "./e2e-api";
import { isApiResourceEcho, isSessionEndedResponse } from "./e2e-browser-issues";
import { ageSessionCheck, loginViaApi, submitLogin } from "./e2e-auth";
import { readE2EEnv, requireMockApi, type Credentials } from "./e2e-env";
import { silentWav } from "./e2e-mock-api";
import { createUser } from "./e2e-users";
import { playButton, serveClip } from "./media-e2e-helpers";
import { createWatchRoom, expectLive, fakeWatchRoomMedia } from "./watch-room-e2e";
import { GLACIER_SESSIONS_ID, glacierSessions } from "./fixtures/music";
import { MOCK_MOVIE_ID } from "./fixtures/movies";

// Two tabs of one browser share the session cookie: a sign-in in the second
// one changes who the first one belongs to.

requireMockApi();

const FIRST_ROW = "Ember Line";
const SECOND_ROW = "Quiet Harbour";
const secondUser = {
  name: "Second Reader",
  email: "second-reader@example.test",
  password: "SecondReaderPass",
};

/**
 * A tab signed in as the admin at `path`, and a second tab on the sign-in
 * form, opened before anyone was signed in.
 */
async function openTwoTabs(page: Page, context: BrowserContext, path: string) {
  const loginTab = await context.newPage();
  await loginTab.goto("/login");
  // Its own check is over by then: later it would find the admin's cookie.
  await expect(loginTab.getByRole("button", { name: "Sign in" })).toBeVisible();
  await loginViaApi(context.request);
  const { user: admin } = await getApiData<{ user: AuthUser }>(context.request, "/api/auth/user");
  const second = await createUser(context.request, secondUser);

  await page.route("**/api/continue-watching", async route => {
    const { user } = await getApiData<{ user: AuthUser }>(context.request, "/api/auth/user");
    const title = user.id === admin.id ? FIRST_ROW : SECOND_ROW;
    await fulfillJSON(
      route,
      apiResponse({
        items: [
          {
            kind: "movie",
            id: 104,
            title,
            poster_path: nullableString(),
            backdrop_path: nullableString(),
            overview: nullableString(),
            year: nullableInt64(2026),
            progress_sec: 1830,
            duration_sec: 5400,
          },
        ],
      }),
    );
  });

  let documentLoads = 0;
  page.on("domcontentloaded", () => {
    documentLoads += 1;
  });
  await page.goto(path);
  await expect.poll(() => documentLoads).toBe(1);

  return {
    admin,
    second,
    documentLoads: () => documentLoads,
    signInElsewhere: async (credentials: Credentials) => {
      await submitLogin(loginTab, credentials.email, credentials.password);
      await expect(loginTab.getByRole("button", { name: /^Account: / })).toBeVisible();
    },
  };
}

const account = (page: Page, name: string) =>
  page.getByRole("button", { name: `Account: ${name}` });

/** Every state of the page that shows the second user beside the first one's row. */
async function watchForMixedPage(page: Page) {
  const mixed: string[] = [];
  await page.exposeFunction("reportMixedPage", (text: string) => mixed.push(text));
  await page.addInitScript(
    ({ name, row }) => {
      new MutationObserver(() => {
        const text = document.body?.textContent ?? "";
        if (text.includes(name) && text.includes(row)) {
          void (window as unknown as { reportMixedPage(text: string): void }).reportMixedPage(text);
        }
      }).observe(document, { childList: true, subtree: true, characterData: true });
    },
    { name: secondUser.name, row: FIRST_ROW },
  );
  return mixed;
}

test("the first tab starts over at Home as the new user, without a row of the first one", async ({
  page,
  context,
}) => {
  const mixed = await watchForMixedPage(page);
  const { admin, signInElsewhere } = await openTwoTabs(page, context, "/");
  await expect(account(page, admin.name)).toBeVisible();
  await expect(page.getByText(FIRST_ROW).first()).toBeVisible();

  // Slow, so an old row under the new name would show meanwhile.
  const rows = await gateRoute(page, "**/api/continue-watching");
  await signInElsewhere(secondUser);
  await expect.poll(rows.requested).toBe(true);
  await expect(page.getByText(FIRST_ROW)).toHaveCount(0);
  rows.release();

  await expect(account(page, secondUser.name)).toBeVisible();
  await expect(page.getByText(SECOND_ROW).first()).toBeVisible();
  expect(mixed).toEqual([]);
});

// Without the other tab's word, the check of the next navigation finds out.
test("a navigation past the minute starts over too", async ({ page, context }) => {
  await context.addInitScript(() => {
    BroadcastChannel.prototype.postMessage = () => {};
  });
  await page.clock.install();
  const mixed = await watchForMixedPage(page);
  const { admin, signInElsewhere } = await openTwoTabs(page, context, "/");
  await expect(page.getByText(FIRST_ROW).first()).toBeVisible();
  const rows = await gateRoute(page, "**/api/continue-watching");
  await signInElsewhere(secondUser);
  await expect(account(page, admin.name)).toBeVisible();

  await ageSessionCheck(page);
  await page.getByRole("link", { name: "Movies", exact: true }).click();

  await expect.poll(rows.requested).toBe(true);
  await expect(page.getByText(FIRST_ROW)).toHaveCount(0);
  rows.release();
  await expect(account(page, secondUser.name)).toBeVisible();
  await expect(page.getByText(SECOND_ROW).first()).toBeVisible();
  expect(mixed).toEqual([]);
});

test.describe("music", () => {
  async function playAlbum(page: Page, context: BrowserContext) {
    await page.route(`**/api/music/albums/details/${GLACIER_SESSIONS_ID}`, route =>
      fulfillJSON(route, apiResponse(glacierSessions)),
    );
    await page.route("**/api/music/tracks/liked-ids", route =>
      fulfillJSON(route, apiResponse({ liked_track_ids: [] })),
    );
    await page.route("**/api/music/album-search/status", route =>
      fulfillJSON(route, apiResponse({ available: false })),
    );
    await page.route("**/api/music/tracks/*/stream", route =>
      route.fulfill({ contentType: "audio/wav", body: silentWav(120) }),
    );
    const tabs = await openTwoTabs(page, context, `/music/album/${GLACIER_SESSIONS_ID}`);
    await page.getByRole("button", { name: "Play Northern Drift" }).click();
    const playhead = () =>
      page.locator("audio").evaluate((audio: HTMLAudioElement) => audio.currentTime);
    await expect.poll(playhead).toBeGreaterThan(0);
    await page.getByRole("button", { name: "Minimize player (Escape)" }).click();
    return { ...tabs, playhead };
  }

  test("stops, and its queue goes, when another user signs in", async ({ page, context }) => {
    const { signInElsewhere } = await playAlbum(page, context);

    await signInElsewhere(secondUser);

    await expect(account(page, secondUser.name)).toBeVisible();
    await expect(page).toHaveURL(url => url.pathname === "/");
    await expect(page.locator("audio")).toHaveCount(0);
    await expect(page.getByRole("region", { name: "Audio player" })).toHaveCount(0);
  });

  test("plays on when the same user signs in again", async ({ page, context }) => {
    const { admin, signInElsewhere, documentLoads, playhead } = await playAlbum(page, context);
    const checks: string[] = [];
    page.on("request", request => {
      if (request.url().endsWith("/api/auth/user")) checks.push(request.url());
    });

    await signInElsewhere(readE2EEnv());

    const before = await playhead();
    await expect.poll(playhead).toBeGreaterThan(before + 0.5);
    await expect(account(page, admin.name)).toBeVisible();
    await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();
    expect(documentLoads()).toBe(1);
    expect(checks).toEqual([]);
  });
});

test("a playing video stops without saving its position for the new user", async ({
  page,
  context,
}) => {
  const movie = { kind: "movie", id: MOCK_MOVIE_ID } as const;
  await serveClip(page, movie);
  const { admin, second, signInElsewhere } = await openTwoTabs(
    page,
    context,
    `/movies/${MOCK_MOVIE_ID}/play?mode=direct&audio_track=0&subtitle_track=off&start=0`,
  );
  const video = page.locator("video");
  const playhead = () => video.evaluate((element: HTMLVideoElement) => element.currentTime);
  await playButton(page).click();
  await expect.poll(playhead).toBeGreaterThan(0);
  // Far enough in that every exit saves.
  await video.evaluate((element: HTMLVideoElement) => {
    element.currentTime = 35;
  });
  await expect.poll(playhead).toBeGreaterThan(35);
  const savers = async () => {
    const saved = await getApiData<{ user_ids: number[] }>(
      context.request,
      "/api/e2e/progress-savers",
    );
    return saved.user_ids;
  };
  // A pause saves, so the list does see this player.
  await video.evaluate((element: HTMLVideoElement) => element.pause());
  await expect.poll(savers).toEqual([admin.id]);
  await playButton(page).click();
  await expect.poll(playhead).toBeGreaterThan(37);

  await signInElsewhere(secondUser);

  await expect(account(page, secondUser.name)).toBeVisible();
  await expect(page).toHaveURL(url => url.pathname === "/");
  await expect(video).toHaveCount(0);
  expect(await savers()).not.toContain(second.id);
});

// Clearing the cookie stands in for the server ending the session. The reload
// drops all but the browser's own history entry.
for (const [who, opened] of [
  ["the same user", "/settings/account"],
  ["another user", "/"],
] as const) {
  test(`one tab: after its session ended and a reload, ${who} who signs in gets ${opened}`, async ({
    page,
    context,
    browserIssues,
  }) => {
    browserIssues.ignore({
      ignoreConsole: (_type, text, message) => isApiResourceEcho(text, message),
      ignoreResponse: isSessionEndedResponse,
    });
    await loginViaApi(context.request);
    await createUser(context.request, secondUser);
    await page.goto("/settings/account");
    await expect(page.getByText("Profile information")).toBeVisible();
    await context.clearCookies();
    await page.getByRole("button", { name: /^Notifications/ }).click();
    await expect(page).toHaveURL(url => url.pathname === "/login");
    await expect(page.getByRole("button", { name: "Sign in" })).toBeVisible();
    await page.reload();
    expect(new URL(page.url()).searchParams.get("redirect")).toBe("/settings/account");

    const { email, password } = who === "the same user" ? readE2EEnv() : secondUser;
    await submitLogin(page, email, password);

    await expect(page).toHaveURL(url => url.pathname === opened);
    await expect(page.getByRole("button", { name: /^Account: / })).toBeVisible();
  });
}

test("the first tab leaves the first user's watch room", async ({ page, context }) => {
  await fakeWatchRoomMedia(page);
  await loginViaApi(context.request);
  const roomId = await createWatchRoom(context.request, MOCK_MOVIE_ID, []);
  await context.clearCookies();
  const { signInElsewhere } = await openTwoTabs(page, context, `/watch-rooms/${roomId}`);
  await expectLive(page, 1);

  await signInElsewhere(secondUser);

  await expect(account(page, secondUser.name)).toBeVisible();
  await expect(page).toHaveURL(url => url.pathname === "/");
});
