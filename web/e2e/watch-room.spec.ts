import { expect, test, type BrowserIssues } from "./e2e-test";
import type { Browser, BrowserContext, Page, Response } from "@playwright/test";

import {
  intEnv,
  readE2EEnv,
  requireRealInstance,
  type E2EEnv,
} from "./e2e-env";
import {
  MOVIE_SEEK_STEP_SEC,
  WATCH_ROOM_SYNC_DRIFT_THRESHOLD_SEC,
} from "../src/lib/constants";
import { loginViaApi } from "./e2e-auth";
import { deleteUser } from "./e2e-users";
import { realMediaTimeouts } from "./media-e2e-helpers";
import {
  cleanupWatchRoom,
  createGuest,
  createWatchRoom,
  expectLive,
  expectWatchRoomChrome,
  fakeWatchRoomMedia,
  roomPauseButton,
  roomPlayButton,
  videoCurrentTime,
  type E2EGuest,
} from "./watch-room-e2e";

// Watch rooms against a real server: its socket, its membership rules and,
// for the HLS room, its media. The mocked twin is watch-room-mock.spec.ts.

type WatchRoomEnv = E2EEnv & {
  movieId: number | null;
  hlsMovieId: number | null;
  responseTimeoutMs: number;
};

function readWatchRoomEnv(): WatchRoomEnv {
  return {
    ...readE2EEnv(),
    movieId: intEnv("E2E_WATCH_ROOM_MOVIE_ID") || null,
    hlsMovieId: intEnv("E2E_WATCH_ROOM_HLS_MOVIE_ID") || null,
    responseTimeoutMs: intEnv("E2E_WATCH_ROOM_RESPONSE_TIMEOUT_MS", 30_000),
  };
}

const env = readWatchRoomEnv();

// A guest's player starts from another member's command, without a click of
// its own; real media needs the browser to allow that.
test.use({ launchOptions: { args: ["--autoplay-policy=no-user-gesture-required"] } });

const seekBar = (page: Page) => page.getByRole("slider", { name: "Seek through track" });

/** The bar tells the film's time, and the video's own clock has to run there. */
async function expectPlayingNear(page: Page, targetSec: number, timeout: number) {
  let lastSec = Infinity;
  await expect
    .poll(
      async () => {
        const shown = Number(await seekBar(page).inputValue()) - targetSec;
        const { loaded, currentSec } = await page.locator("video").evaluate(element => {
          const video = element as HTMLVideoElement;
          return { loaded: video.readyState >= 3 && !video.paused, currentSec: video.currentTime };
        });
        const inPlace = loaded && shown > 2 && shown < 90;
        const runs = inPlace && currentSec > lastSec;
        lastSec = inPlace ? currentSec : Infinity;
        return runs;
      },
      { timeout },
    )
    .toBe(true);
}

/**
 * An owner (the configured admin) and invitees, each in their own browser.
 * Every page they open is watched for browser issues. A setup that fails
 * partway takes back what it had made before the error goes on.
 */
async function openRoomParty(
  browser: Browser,
  guestCount: number,
  browserIssues: BrowserIssues,
) {
  const ownerContext = await browser.newContext({ baseURL: env.baseURL });
  ownerContext.on("page", page => browserIssues.track(page));
  const guests: E2EGuest[] = [];
  const guestContexts: BrowserContext[] = [];

  const party = {
    ownerContext,
    guests,
    guestContexts,
    async close(roomId: number | null) {
      // Pages first: a room page whose room closes, or whose guest is
      // deleted, would go Home and be signed out, all of it after the test.
      for (const context of [ownerContext, ...guestContexts]) {
        await Promise.all(context.pages().map(page => page.close()));
      }
      await cleanupWatchRoom(ownerContext.request, roomId);
      for (const guest of guests) {
        await deleteUser(ownerContext.request, guest.id, { allowMissing: true });
      }
      await Promise.all(guestContexts.map(context => context.close()));
      await ownerContext.close();
    },
  };

  try {
    await loginViaApi(ownerContext.request, env);
    for (let i = 0; i < guestCount; i += 1) {
      guests.push(await createGuest(ownerContext.request, `Watch Room Guest ${i + 1}`));
    }
    for (const guest of guests) {
      const context = await browser.newContext({ baseURL: env.baseURL });
      context.on("page", page => browserIssues.track(page));
      guestContexts.push(context);
      await loginViaApi(context.request, guest);
    }
  } catch (error) {
    // Best effort: the setup's own error is the one worth reporting.
    await party.close(null).catch(() => undefined);
    throw error;
  }

  return party;
}

test.describe("Watch room realtime playback", () => {
  requireRealInstance("watch rooms need a real websocket and media");
  test.describe.configure({ timeout: realMediaTimeouts().test });

  test("syncs direct-room playback controls across owner and guest browsers", async ({
    browser,
    browserIssues,
  }) => {
    test.skip(!env.movieId, "Set E2E_WATCH_ROOM_MOVIE_ID to run the direct-room test.");
    const party = await openRoomParty(browser, 1, browserIssues);
    let roomId: number | null = null;

    try {
      roomId = await createWatchRoom(party.ownerContext.request, env.movieId!, [
        party.guests[0].id,
      ]);
      const ownerPage = await party.ownerContext.newPage();
      const guestPage = await party.guestContexts[0].newPage();
      await fakeWatchRoomMedia(ownerPage);
      await fakeWatchRoomMedia(guestPage);

      await Promise.all([
        ownerPage.goto(`/watch-rooms/${roomId}`),
        guestPage.goto(`/watch-rooms/${roomId}`),
      ]);
      await expectLive(ownerPage, 2, env.responseTimeoutMs);
      await expectLive(guestPage, 2, env.responseTimeoutMs);
      await expectWatchRoomChrome(ownerPage);
      await expectWatchRoomChrome(guestPage);

      await roomPlayButton(ownerPage).click();
      await expect(
        roomPauseButton(guestPage),
      ).toBeVisible({ timeout: env.responseTimeoutMs });

      await ownerPage
        .getByRole("button", {
          name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds`,
        })
        .click();
      await expect
        .poll(() => videoCurrentTime(guestPage), {
          timeout: env.responseTimeoutMs,
        })
        .toBeGreaterThanOrEqual(MOVIE_SEEK_STEP_SEC - 0.5);

      await roomPauseButton(guestPage).click();
      await expect(
        roomPlayButton(ownerPage),
      ).toBeVisible({ timeout: env.responseTimeoutMs });

      await ownerPage
        .getByRole("button", { name: /close room for/i })
        .click();
      await ownerPage.getByRole("button", { name: "Close room" }).click();

      await expect(guestPage).toHaveURL(/\/$/, {
        timeout: env.responseTimeoutMs,
      });
      roomId = null;
    } finally {
      await party.close(roomId);
    }
  });

  test("edits invitees and lets a guest leave", async ({
    browser,
    browserIssues,
  }) => {
    test.skip(!env.movieId, "Set E2E_WATCH_ROOM_MOVIE_ID to run the members test.");
    const party = await openRoomParty(browser, 2, browserIssues);
    const [removed, added] = party.guests;
    let roomId: number | null = null;

    try {
      roomId = await createWatchRoom(party.ownerContext.request, env.movieId!, [removed.id]);
      const ownerPage = await party.ownerContext.newPage();
      const removedPage = await party.guestContexts[0].newPage();
      const addedPage = await party.guestContexts[1].newPage();
      for (const page of [ownerPage, removedPage, addedPage]) {
        await fakeWatchRoomMedia(page);
      }
      await Promise.all([
        ownerPage.goto(`/watch-rooms/${roomId}`),
        removedPage.goto(`/watch-rooms/${roomId}`),
      ]);
      await expectLive(ownerPage, 2, env.responseTimeoutMs);
      await expectLive(removedPage, 2, env.responseTimeoutMs);

      // The owner swaps the first guest for the second.
      await ownerPage.getByRole("button", { name: /^Edit invitees for/ }).click();
      const dialog = ownerPage.getByRole("dialog", { name: "Edit invitees" });
      await dialog.getByRole("checkbox", { name: `Invite ${removed.name}` }).click();
      await dialog.getByRole("checkbox", { name: `Invite ${added.name}` }).click();
      await dialog.getByRole("button", { name: "Save invitees" }).click();
      await expect(dialog).toBeHidden({ timeout: env.responseTimeoutMs });

      await expect(removedPage).toHaveURL(/\/$/, { timeout: env.responseTimeoutMs });
      await expect(ownerPage.getByText("1 connected now")).toBeVisible({
        timeout: env.responseTimeoutMs,
      });
      await expect(
        ownerPage.getByRole("complementary").getByText(added.name),
      ).toBeVisible();

      // The added guest joins, then leaves for good.
      await addedPage.goto(`/watch-rooms/${roomId}`);
      await expectLive(addedPage, 2, env.responseTimeoutMs);
      await addedPage.getByRole("button", { name: /^Leave room for/ }).click();
      await addedPage.getByRole("button", { name: "Leave room" }).click();
      await expect(addedPage).toHaveURL(/\/$/, { timeout: env.responseTimeoutMs });
      await expect(ownerPage.getByText("1 connected now")).toBeVisible({
        timeout: env.responseTimeoutMs,
      });
      await expect(
        ownerPage.getByRole("complementary").getByText(added.name),
      ).toBeHidden();
    } finally {
      await party.close(roomId);
    }
  });
});

test.describe("Watch room HLS playback with real media", () => {
  requireRealInstance("an HLS room needs a real transcode");
  test.describe.configure({ timeout: realMediaTimeouts().test });

  test("keeps two viewers of an HLS room on the same position", async ({
    browser,
    browserIssues,
  }) => {
    test.skip(!env.hlsMovieId, "Set E2E_WATCH_ROOM_HLS_MOVIE_ID to run the HLS-room test.");
    const party = await openRoomParty(browser, 1, browserIssues);
    let roomId: number | null = null;

    try {
      roomId = await createWatchRoom(
        party.ownerContext.request,
        env.hlsMovieId!,
        [party.guests[0].id],
        "720p_3mbps",
      );
      const ownerPage = await party.ownerContext.newPage();
      const guestPage = await party.guestContexts[0].newPage();
      await Promise.all([
        ownerPage.goto(`/watch-rooms/${roomId}`),
        guestPage.goto(`/watch-rooms/${roomId}`),
      ]);
      await expectLive(ownerPage, 2, env.responseTimeoutMs);
      await expectLive(guestPage, 2, env.responseTimeoutMs);

      await roomPlayButton(ownerPage).click();
      await expect
        .poll(() => videoCurrentTime(guestPage), { timeout: env.responseTimeoutMs })
        .toBeGreaterThan(2);

      await ownerPage
        .getByRole("button", { name: `Fast-forward ${MOVIE_SEEK_STEP_SEC} seconds` })
        .click();
      await expect
        .poll(
          async () => {
            const [owner, guest] = await Promise.all([
              videoCurrentTime(ownerPage),
              videoCurrentTime(guestPage),
            ]);
            return owner > MOVIE_SEEK_STEP_SEC ? Math.abs(owner - guest) : Infinity;
          },
          { timeout: env.responseTimeoutMs },
        )
        .toBeLessThan(WATCH_ROOM_SYNC_DRIFT_THRESHOLD_SEC);

      await roomPauseButton(guestPage).click();
      await expect(roomPlayButton(ownerPage)).toBeVisible({
        timeout: env.responseTimeoutMs,
      });
    } finally {
      await party.close(roomId);
    }
  });

  for (const mode of ["remux", "720p_3mbps"]) {
    test(`takes both viewers of a ${mode} room deep into the film and back to its start`, async ({
      browser,
      browserIssues,
    }) => {
      test.skip(!env.hlsMovieId, "Set E2E_WATCH_ROOM_HLS_MOVIE_ID to run the HLS-room test.");
      const party = await openRoomParty(browser, 1, browserIssues);
      let roomId: number | null = null;

      try {
        roomId = await createWatchRoom(
          party.ownerContext.request,
          env.hlsMovieId!,
          [party.guests[0].id],
          mode,
        );
        const ownerPage = await party.ownerContext.newPage();
        const guestPage = await party.guestContexts[0].newPage();
        const pages = [ownerPage, guestPage];
        await Promise.all(pages.map(page => page.goto(`/watch-rooms/${roomId}`)));
        for (const page of pages) await expectLive(page, 2, env.responseTimeoutMs);
        await roomPlayButton(ownerPage).click();
        await expect
          .poll(() => videoCurrentTime(guestPage), { timeout: env.responseTimeoutMs })
          .toBeGreaterThan(2);

        const filmSec = Number(await seekBar(ownerPage).getAttribute("max"));
        for (const target of [Math.floor(filmSec / 2), 0]) {
          const startSec = (response: Response) =>
            Number(response.headers()["x-igloo-actual-start"] ?? NaN);
          const opened = pages.map(page =>
            page.waitForResponse(
              response => Math.abs(startSec(response) - target) < 30,
              { timeout: env.responseTimeoutMs },
            ),
          );
          await seekBar(ownerPage).fill(String(target));
          for (const [index, page] of pages.entries()) {
            const streamStartSec = startSec(await opened[index]);
            await expectPlayingNear(page, target, env.responseTimeoutMs);
            // The element's clock starts with its stream.
            await expect
              .poll(async () => {
                const playedSec = streamStartSec + (await videoCurrentTime(page));
                return Math.abs(playedSec - Number(await seekBar(page).inputValue()));
              })
              .toBeLessThan(2);
          }
        }
      } finally {
        await party.close(roomId);
      }
    });
  }

  test("changes what both viewers of a playing room see, and keeps their place", async ({
    browser,
    browserIssues,
  }) => {
    test.skip(!env.movieId, "Set E2E_WATCH_ROOM_MOVIE_ID to run the settings test.");
    const party = await openRoomParty(browser, 1, browserIssues);
    let roomId: number | null = null;

    try {
      roomId = await createWatchRoom(party.ownerContext.request, env.movieId!, [
        party.guests[0].id,
      ]);
      const ownerPage = await party.ownerContext.newPage();
      const guestPage = await party.guestContexts[0].newPage();
      const pages = [ownerPage, guestPage];
      // The stream window that each page loaded last.
      const windows = pages.map(() => 0);
      pages.forEach((page, index) =>
        page.on("request", request => {
          const { pathname, searchParams } = new URL(request.url());
          if (pathname.endsWith("/playlist.m3u8")) windows[index] = Number(searchParams.get("window"));
        }),
      );
      await Promise.all(pages.map(page => page.goto(`/watch-rooms/${roomId}`)));
      for (const page of pages) await expectLive(page, 2, env.responseTimeoutMs);
      const target = 120;
      await seekBar(ownerPage).fill(String(target));
      await roomPlayButton(ownerPage).click();
      for (const page of pages) await expectPlayingNear(page, target, env.responseTimeoutMs);

      const settings = ownerPage.getByRole("button", { name: /^Playback settings for/ });
      for (const { mode, streams } of [
        { mode: "Original video, adjusted audio", streams: true },
        { mode: "720p", streams: true },
        { mode: "Original file", streams: false },
      ]) {
        const before = Math.max(...windows);
        await settings.click();
        const dialog = ownerPage.getByRole("dialog", { name: "Playback Settings" });
        await dialog.getByLabel("Playback").click();
        await ownerPage.getByRole("option", { name: mode }).click();
        await dialog.getByRole("button", { name: "Save for everyone" }).click();
        await expect(dialog).toBeHidden({ timeout: env.responseTimeoutMs });

        // Together, since a notice goes away.
        await Promise.all(
          pages.map(page =>
            expect(page.getByText(`Quality changed to ${mode}`)).toBeVisible(),
          ),
        );
        for (const page of pages) {
          await expectPlayingNear(page, target, env.responseTimeoutMs);
          // A stream starts near the room; the file has all of the film.
          const inElement = await videoCurrentTime(page);
          expect(inElement < target).toBe(streams);
        }
        if (streams) expect(Math.min(...windows)).toBeGreaterThan(before);
      }
    } finally {
      await party.close(roomId);
    }
  });
});
