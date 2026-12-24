import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import { loginPageViaApi } from "./e2e-auth";
import { requireMockApi } from "./e2e-env";
import {
  playButton,
  serveClip,
  type E2EMedia,
} from "./media-e2e-helpers";
import { MOCK_MOVIE_ID } from "./fixtures/movies";
import { MOCK_EPISODE_ID, MOCK_SHOW_ID } from "./fixtures/shows";

// The player's keyboard map on a real <video>: serveClip's file plays, seeks,
// mutes and goes fullscreen for real. The hook's key-to-action table is
// unit-tested in vitest; this proves the keys reach the element through the
// page. Positions stay under 30 seconds, so no progress is saved.

const directSearch = "mode=direct&audio_track=0&subtitle_track=off&start=0";
// HTMLMediaElement.HAVE_METADATA; the test runner has no media globals.
const HAVE_METADATA = 1;

const players: { label: string; media: E2EMedia; playPath: string }[] = [
  {
    label: "movie",
    media: { kind: "movie", id: MOCK_MOVIE_ID },
    playPath: `/movies/${MOCK_MOVIE_ID}/play`,
  },
  {
    label: "episode",
    media: { kind: "episode", id: MOCK_EPISODE_ID },
    playPath: `/tv-shows/${MOCK_SHOW_ID}/episodes/${MOCK_EPISODE_ID}/play`,
  },
];

requireMockApi();

test.beforeEach(async ({ page }) => {
  await loginPageViaApi(page);
});

function videoState(page: Page) {
  return page.locator("video").evaluate((video: HTMLVideoElement) => ({
    paused: video.paused,
    currentTime: video.currentTime,
    muted: video.muted,
    volume: video.volume,
    seeking: video.seeking,
  }));
}

for (const { label, media, playPath } of players) {
  test.describe(`${label} player`, () => {
    /** Opens the player on the clip and waits until it takes seek keys. */
    async function openPlayer(page: Page) {
      await serveClip(page, media);
      await page.goto(`${playPath}?${directSearch}`);

      await expect(playButton(page)).toBeVisible();
      await expect
        .poll(() =>
          page.locator("video").evaluate((video: HTMLVideoElement) => video.readyState),
        )
        .toBeGreaterThanOrEqual(HAVE_METADATA);
    }

    test("Space plays the video and K pauses it", async ({ page }) => {
      await openPlayer(page);
      expect((await videoState(page)).paused).toBe(true);

      const before = (await videoState(page)).currentTime;
      await page.keyboard.press("Space");
      // Playing, not just unpaused: the media clock moves.
      await expect.poll(async () => (await videoState(page)).currentTime).toBeGreaterThan(before);
      expect((await videoState(page)).paused).toBe(false);
      await expect(page.getByRole("button", { name: "Pause (Space or K)" })).toBeVisible();

      await page.keyboard.press("k");
      await expect.poll(async () => (await videoState(page)).paused).toBe(true);
      await expect(playButton(page)).toBeVisible();
    });

    test("Right/L and Left/J seek ten seconds", async ({ page }) => {
      await openPlayer(page);

      // Each back step starts at 20, so a jump to the start cannot pass.
      for (const [key, seconds] of [
        ["ArrowRight", 10],
        ["l", 20],
        ["j", 10],
        ["l", 20],
        ["ArrowLeft", 10],
      ] as const) {
        await page.keyboard.press(key);
        await expect
          .poll(async () => {
            const { currentTime, seeking } = await videoState(page);
            return { currentTime, seeking };
          }, key)
          .toEqual({ currentTime: seconds, seeking: false });
      }
    });

    test("M mutes and unmutes the video", async ({ page }) => {
      await openPlayer(page);
      expect((await videoState(page)).muted).toBe(false);

      await page.keyboard.press("m");
      await expect.poll(async () => (await videoState(page)).muted).toBe(true);

      await page.keyboard.press("m");
      await expect.poll(async () => (await videoState(page)).muted).toBe(false);
    });

    test("Down and Up step the volume by a tenth", async ({ page }) => {
      await openPlayer(page);
      expect((await videoState(page)).volume).toBe(1);

      await page.keyboard.press("ArrowDown");
      await expect.poll(async () => (await videoState(page)).volume).toBeCloseTo(0.9);
      await page.keyboard.press("ArrowDown");
      await expect.poll(async () => (await videoState(page)).volume).toBeCloseTo(0.8);

      // Below the ceiling, so an oversized step would show.
      await page.keyboard.press("ArrowUp");
      await expect.poll(async () => (await videoState(page)).volume).toBeCloseTo(0.9);
    });

    test("F enters and leaves fullscreen", async ({ page }) => {
      await openPlayer(page);
      const inFullscreen = () => page.evaluate(() => document.fullscreenElement !== null);

      await page.keyboard.press("f");
      await expect.poll(inFullscreen).toBe(true);

      await page.keyboard.press("f");
      await expect.poll(inFullscreen).toBe(false);
    });
  });
}
