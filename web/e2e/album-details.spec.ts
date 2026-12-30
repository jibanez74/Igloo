import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import {
  BREAKPOINTS,
  VIEWPORTS,
  expectFlushUnderAppHeader,
  expectNoOverflowingElements,
} from "./e2e-layout";
import { apiResponse, fulfillJSON, gateRoute, pagedList } from "./e2e-api";
import { ageSessionCheck } from "./e2e-auth";
import { failedRequests } from "./e2e-browser-issues";
import { SHOWS_PER_PAGE } from "../src/lib/constants";
import { fulfillEmptyTrackStream, mockApi, silentWav } from "./e2e-mock-api";
import {
  AURORA_PINES_ID,
  GLACIER_SESSIONS_ID,
  auroraPines,
  glacierSessions,
} from "./fixtures/music";

// The `sm` breakpoint, where the mini bar gains its like, volume, expand and
// close buttons.
const SM_VIEWPORT = { width: 640, height: 900 };

async function mockAlbumDetailsApi(page: Page, album = glacierSessions) {
  const likedTrackIds = new Set([101]);

  await mockApi(page, {
    routes: {
      [`/api/music/albums/details/${GLACIER_SESSIONS_ID}`]: album,
      [`/api/music/musicians/${AURORA_PINES_ID}`]: auroraPines,
      "/api/music/tracks/liked-ids": () => ({ liked_track_ids: [...likedTrackIds] }),
    },
    handle: async request => {
      const { route, url, method } = request;
      const likeMatch = url.pathname.match(/^\/api\/music\/tracks\/(\d+)\/like$/);
      if (likeMatch && method === "POST") {
        const trackId = Number(likeMatch[1]);
        if (likedTrackIds.has(trackId)) {
          likedTrackIds.delete(trackId);
        } else {
          likedTrackIds.add(trackId);
        }
        await fulfillJSON(
          route,
          apiResponse({ track_id: trackId, is_liked: likedTrackIds.has(trackId) }),
        );
        return true;
      }

      return fulfillEmptyTrackStream(request);
    },
  });
}

test("audio player like button toggles the current track's liked state", async ({ page }) => {
  await mockAlbumDetailsApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);

  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();

  // Starting playback opens the expanded player with the like button
  // (track 101 is pre-liked in the mock).
  await page.getByRole("button", { name: "Play Northern Drift" }).click();
  const dialog = page.getByRole("dialog");
  const expandedLike = dialog.getByRole("button", { name: "Remove Northern Drift from liked" });
  await expect(expandedLike).toBeVisible();
  await expect(expandedLike).toHaveAttribute("aria-pressed", "true");

  // Unlike from the expanded player.
  await expandedLike.click();
  const expandedUnliked = dialog.getByRole("button", { name: "Add Northern Drift to liked" });
  await expect(expandedUnliked).toBeVisible();
  await expect(expandedUnliked).toHaveAttribute("aria-pressed", "false");

  // The mini bar has its own like button and stays in sync.
  await dialog.getByRole("button", { name: "Minimize player (Escape)" }).click();
  const miniBar = page.getByRole("region", { name: "Audio player" });
  const miniLike = miniBar.getByRole("button", { name: "Add Northern Drift to liked" });
  await expect(miniLike).toBeVisible();

  // Like again from the mini bar; the track row shares the cache and flips too.
  await miniLike.click();
  await expect(
    miniBar.getByRole("button", { name: "Remove Northern Drift from liked" }),
  ).toBeVisible();
  await expect(
    page.getByRole("main").getByRole("button", { name: "Remove Northern Drift from liked" }),
  ).toBeVisible();

  // On a phone the mini bar gives the like button up so the title keeps room
  // to read; the liked state stays visible on the track row, and the bar
  // must not push past the viewport.
  await page.setViewportSize(VIEWPORTS.phone);
  await expect(
    miniBar.getByRole("button", { name: "Remove Northern Drift from liked" }),
  ).toBeHidden();
  await expect(
    page.getByRole("main").getByRole("button", { name: "Remove Northern Drift from liked" }),
  ).toBeVisible();
  await expectNoOverflowingElements(page);
});

// Below `md` the progress bar runs under the row; it joins the row only from
// `md`, where the title still gets room to read beside it.
test("the mini bar leaves the title room to read at every width", async ({ page }) => {
  await mockAlbumDetailsApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await page.getByRole("button", { name: "Play Northern Drift" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Minimize player (Escape)" }).click();

  const miniBar = page.getByRole("region", { name: "Audio player" });
  await expect(miniBar).toBeVisible();

  for (const [viewport, inline] of [
    [VIEWPORTS.phone, false],
    [SM_VIEWPORT, false],
    [{ width: 767, height: 900 }, false],
    [VIEWPORTS.tablet, true],
    [VIEWPORTS.desktop, true],
  ] as const) {
    await page.setViewportSize(viewport);
    const label = `${viewport.width}px`;
    // One read, so the bar's slide-in cannot move it between the boxes.
    await expect
      .poll(
        () =>
          miniBar.evaluate(bar => {
            const expand = bar.querySelector("button[aria-label^='Expand player.']")!;
            const title = expand.querySelector("p")!.getBoundingClientRect();
            const row = expand.parentElement!.getBoundingClientRect();
            // The range input is the seek hit area, taller than the drawn strip.
            const progress = [...bar.querySelectorAll("[aria-label='Playback progress'] input")]
              .map(input => input.getBoundingClientRect())
              .filter(box => box.height > 0);
            // The shell's bottom padding is what keeps content clear of the bar.
            const clearance = parseFloat(getComputedStyle(document.getElementById("main")!).paddingBottom);
            return {
              clearsContent: bar.getBoundingClientRect().height <= clearance,
              titleFits: title.width >= 100,
              // Inline, the progress bar shares the row; otherwise it sits under it.
              inline: progress.length === 1 && progress[0].top < row.bottom,
              stacked: progress.length === 1 && progress[0].top >= row.bottom,
            };
          }),
        { message: label },
      )
      .toEqual({ clearsContent: true, titleFits: true, inline, stacked: !inline });
    await expectNoOverflowingElements(page);
  }
});

for (const viewport of [{ width: 360, height: 800 }, VIEWPORTS.phone]) {
  for (const { label, title } of [
    {
      label: "a long album title",
      title: "The Rise and Fall of Ziggy Stardust and the Spiders from Mars",
    },
    { label: "an album title without spaces", title: "Supercalifragilistic".repeat(4) },
  ]) {
    test(`${label} leaves the player's header buttons whole at ${viewport.width}px`, async ({
      page,
    }) => {
      await mockAlbumDetailsApi(page, {
        ...glacierSessions,
        album: { ...glacierSessions.album, title },
      });

      await page.setViewportSize(viewport);
      await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
      await page.getByRole("button", { name: "Play Northern Drift" }).click();

      const dialog = page.getByRole("dialog");
      const minimize = dialog.getByRole("button", { name: /^Minimize player/ });
      const close = dialog.getByRole("button", { name: "Stop playback and close player" });
      const albumTitle = dialog.getByText(title, { exact: true });

      // Retried: the entrance zooms the dialog in, so its boxes start smaller.
      await expect(async () => {
        const [left, right, text] = await Promise.all([
          minimize.boundingBox(),
          close.boundingBox(),
          albumTitle.boundingBox(),
        ]);
        if (!left || !right || !text) throw new Error("the header must be rendered");
        expect(left, "Minimize").toMatchObject({ width: 40, height: 40 });
        expect(right, "Close").toMatchObject({ width: 40, height: 40 });
        expect(text.x, "the title clears Minimize").toBeGreaterThan(left.x + left.width);
        expect(text.x + text.width, "the title clears Close").toBeLessThan(right.x);
        expect(text.x + text.width / 2, "the title is centred").toBeCloseTo(viewport.width / 2, 0);
      }).toPass({ timeout: 5000 });
      await expect(minimize).toBeInViewport({ ratio: 1 });
      await expect(close).toBeInViewport({ ratio: 1 });
      // A box can fit while its text spills out of it.
      expect(await albumTitle.evaluate(line => line.scrollWidth <= line.clientWidth)).toBe(true);
      await expectNoOverflowingElements(page);
    });
  }
}

test("the player says which format the browser cannot play", async ({ page }) => {
  // Chromium rejects a source of this type without fetching it.
  await mockAlbumDetailsApi(page, {
    ...glacierSessions,
    tracks: glacierSessions.tracks.map(track => ({ ...track, mime_type: "audio/ac3" })),
  });

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await page.getByRole("button", { name: "Play Northern Drift" }).click();

  const dialog = page.getByRole("dialog");
  await expect(dialog.getByText("AC3 audio isn't supported in this browser.")).toBeVisible();
  await expect(dialog.getByRole("button", { name: "Play", exact: true })).toBeVisible();

  await dialog.getByRole("button", { name: "Minimize player (Escape)" }).click();
  const miniBar = page.getByRole("region", { name: "Audio player" });
  const failedTrack = miniBar.getByRole("button", {
    name: "Expand player. Can't play Northern Drift. AC3 audio isn't supported in this browser.",
  });
  await expect(failedTrack).toBeVisible();

  // The row toggles the current track. A rejected source leaves `paused`
  // false, so a plain toggle would pause, then play() with nothing loaded;
  // each click must load the track again instead, and be rejected again.
  type Counts = { loads: number; rejections: number };
  await page.evaluate(() => {
    const audio = document.querySelector("audio");
    const counts: Counts = { loads: 0, rejections: 0 };
    (window as unknown as { counts: Counts }).counts = counts;
    audio?.addEventListener("loadstart", () => counts.loads++);
    // The <source>'s error does not bubble, so listen while it captures.
    audio?.addEventListener("error", () => counts.rejections++, { capture: true });
  });
  const counts = () => page.evaluate(() => (window as unknown as { counts: Counts }).counts);
  const row = page.getByRole("button", { name: "Play Northern Drift", exact: true });
  for (const attempt of [1, 2]) {
    await row.click();
    await expect.poll(counts).toEqual({ loads: attempt, rejections: attempt });
    await expect(failedTrack).toBeVisible();
    await expect(row).toBeVisible();
  }

  // The mini bar truncates the line; the format must stay clear of the "…",
  // which is drawn over the end of the line.
  for (const viewport of [VIEWPORTS.phone, SM_VIEWPORT, VIEWPORTS.tablet]) {
    await page.setViewportSize(viewport);
    const formatFits = await miniBar.getByText(/AC3/).evaluate(line => {
      const text = line.firstChild;
      const at = text?.textContent?.indexOf("AC3") ?? -1;
      if (!text || at < 0) return false;
      const range = document.createRange();
      range.setStart(text, at);
      range.setEnd(text, at + "AC3".length);
      const ellipsis = document.createElement("span");
      ellipsis.textContent = "…";
      line.append(ellipsis);
      const ellipsisWidth = ellipsis.getBoundingClientRect().width;
      ellipsis.remove();
      return (
        range.getBoundingClientRect().right <=
        line.getBoundingClientRect().right - ellipsisWidth
      );
    });
    expect(formatFits, `${viewport.width}px`).toBe(true);
  }
});

test("AIFF plays as WAV where the browser has no AIFF", async ({ page }) => {
  await mockAlbumDetailsApi(page, {
    ...glacierSessions,
    tracks: glacierSessions.tracks.map(track => ({ ...track, mime_type: "audio/aiff" })),
  });
  await page.route("**/api/music/tracks/*/stream?format=wav", route =>
    route.fulfill({ contentType: "audio/wav", body: silentWav(2) }),
  );

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await page.getByRole("button", { name: "Play Northern Drift" }).click();

  await expect(page.getByRole("dialog").getByRole("button", { name: "Pause" })).toBeVisible();
  await expect
    .poll(() => page.locator("audio").evaluate((audio: HTMLAudioElement) => audio.currentTime))
    .toBeGreaterThan(0);
});

// The mini bar spans the full width over the fixed sidebar, whose footer
// holds the account block (and Logout inside it); a pointer must still reach
// it while music plays.
test("the sidebar's account block stays clickable above the mini bar", async ({ page }) => {
  await mockAlbumDetailsApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();

  await page.getByRole("button", { name: "Play Northern Drift" }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Minimize player (Escape)" }).click();
  const miniBar = page.getByRole("region", { name: "Audio player" });
  await expect(miniBar).toBeVisible();

  const account = page.getByRole("button", { name: /^Account: / });
  // A trial click runs Playwright's hit-target check without opening it.
  await account.click({ trial: true, timeout: 5_000 });
  const accountBox = await account.boundingBox();
  const barBox = await miniBar.boundingBox();
  expect(accountBox && barBox && accountBox.y + accountBox.height <= barBox.y).toBe(true);

  // Its menu opens upward, clear of the bar, and Logout in it can be reached.
  await account.click();
  const logout = page.getByRole("menuitem", { name: "Logout" });
  await logout.click({ trial: true, timeout: 5_000 });
  const logoutBox = await logout.boundingBox();
  expect(logoutBox && barBox && logoutBox.y + logoutBox.height <= barBox.y).toBe(true);
  await page.keyboard.press("Escape");
});

test("artist links navigate to the musician details page", async ({ page }) => {
  await mockAlbumDetailsApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);

  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();

  // The hero name is the first of the artist links; the rest share its target.
  await page.getByRole("link", { name: "Aurora Pines" }).first().click();
  await expect(page).toHaveURL(`/music/musician/${AURORA_PINES_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Aurora Pines" })).toBeVisible();
});

test("a slow detail load shows the page's skeleton inside the app shell", async ({ page }) => {
  await mockAlbumDetailsApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();

  const musician = await gateRoute(page, `**/api/music/musicians/${AURORA_PINES_ID}`);
  await page.getByRole("link", { name: "Aurora Pines" }).first().click();

  // Past the router's pendingMs the musician route renders its own skeleton
  // in the content area; the header and sidebar stay, and the boot splash
  // never stands in for a navigation.
  await expect(page.getByRole("status", { name: "Loading musician details" })).toBeVisible();
  await expect(page.getByRole("search")).toBeVisible();
  await expect(page.getByRole("link", { name: "Music" })).toBeVisible();
  await expect(page.getByText("Starting Igloo...")).toHaveCount(0);

  musician.release();
  await expect(page.getByRole("heading", { level: 1, name: "Aurora Pines" })).toBeVisible();
});

test("a slow auth re-check on navigation keeps the shell and the current page", async ({ page }) => {
  test.skip(
    process.env.E2E_PRODUCTION !== "1",
    "The check outlasts the wait for the next page's loading view, and React's development build reports a view shown before its script has loaded",
  );
  await mockAlbumDetailsApi(page);
  await page.clock.install();

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();

  // Once the session check is a minute old, _session's beforeLoad checks again
  // before the navigation. The shell and the page must stay up meanwhile, with
  // neither the boot splash nor a pending view.
  await ageSessionCheck(page);
  const authCheck = await gateRoute(page, "**/api/auth/user");
  await page.getByRole("link", { name: "Aurora Pines" }).first().click();
  await expect.poll(authCheck.requested).toBe(true);

  // Held well past the router's 1 s pendingMs: the page's fake clock fires
  // every timer due in the next 2 s, the router's pending timer among them.
  await page.clock.runFor(2_000);
  await expect(page.getByText("Starting Igloo...")).toHaveCount(0);
  await expect(page.getByRole("search")).toBeVisible();
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();

  authCheck.release();
  await expect(page.getByRole("heading", { level: 1, name: "Aurora Pines" })).toBeVisible();
});

// With the server gone, nothing it serves can load: neither the auth check
// nor a route chunk. The shell's error card must not depend on one (in the
// production build a failed chunk makes the router reload the page onto the
// browser's offline screen).
test("an unreachable server on navigation shows the shell's load error and keeps the music, and Try again recovers", async ({
  page,
  browserIssues,
}) => {
  // While the server is down, refused requests and the app's reports of them
  // are what the test causes; nothing else is allowed, then or after.
  let serverDown = false;
  browserIssues.ignore(failedRequests("net::ERR_CONNECTION_REFUSED", () => serverDown));
  await mockAlbumDetailsApi(page);
  await page.route(/\/api\/music\/tracks\/\d+\/stream$/, route =>
    route.fulfill({ contentType: "audio/wav", body: silentWav(120) }),
  );
  await page.clock.install();

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();
  await page.getByRole("button", { name: "Play Northern Drift" }).click();
  // Marked, so a player that was replaced does not count as the same one.
  await page.locator("audio").evaluate(audio => audio.setAttribute("data-first-player", ""));
  const playhead = () =>
    page.locator("audio[data-first-player]").evaluate((audio: HTMLAudioElement) =>
      audio.paused ? 0 : audio.currentTime,
    );
  const expectMusicToPlayOn = async () => {
    const before = await playhead();
    expect(before).toBeGreaterThan(0);
    await expect.poll(playhead).toBeGreaterThan(before);
  };
  await expect.poll(playhead).toBeGreaterThan(0);
  await page.getByRole("button", { name: "Minimize player (Escape)" }).click();
  const miniBar = page.getByRole("region", { name: "Audio player" });
  await expect(miniBar).toBeVisible();

  // The session check that fails first is the one the guard waits for once
  // the last check is a minute old.
  await ageSessionCheck(page);

  // Registered last, so it answers before the API mock.
  serverDown = true;
  await page.route("**/*", route => route.abort("connectionrefused"));
  // A route this visit has not loaded, so its chunk is missing too.
  await page.getByRole("link", { name: "TV Shows" }).first().click();

  await expect(page.getByRole("alert")).toHaveText("Couldn’t load Igloo.");
  await expect(page).toHaveURL(/\/tv-shows/);
  await expect(miniBar).toBeVisible();
  await expectMusicToPlayOn();

  await page.unroute("**/*");
  serverDown = false;
  // The retry loads the TV Shows page for real, from an empty library.
  await page.route(/\/api\/shows\/(stats|library)(\?|$)/, async route => {
    const url = new URL(route.request().url());
    await fulfillJSON(
      route,
      apiResponse(
        url.pathname.endsWith("/stats")
          ? { total_shows: 0, total_seasons: 0, total_episodes: 0 }
          : pagedList(url, "shows", [], { total: 0, perPage: SHOWS_PER_PAGE }),
      ),
    );
  });
  await page.getByRole("button", { name: "Try again" }).click();

  await expect(page.getByRole("button", { name: /^Account: / })).toBeVisible();
  await expect(page.getByRole("heading", { level: 1, name: "TV Show Library" })).toBeVisible();
  await expect(page.getByText("Couldn’t load Igloo.")).toHaveCount(0);
  await expect(miniBar).toBeVisible();
  await expectMusicToPlayOn();
});

test("album details holds its layout at every breakpoint", async ({ page }) => {
  await mockAlbumDetailsApi(page);

  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  const title = page.getByRole("heading", { level: 1, name: "Glacier Sessions" });
  await expect(title).toBeVisible();

  for (const { label, size } of BREAKPOINTS) {
    await test.step(label, async () => {
      await page.setViewportSize(size);

      await expect(title).toBeVisible();
      await expect(page.getByRole("button", { name: "Play Album", exact: true })).toBeVisible();
      await expect(page.getByRole("button", { name: "Shuffle play album" })).toBeVisible();
      await expectNoOverflowingElements(page);
      // The artwork band runs from the app header down, edge to edge.
      await expectFlushUnderAppHeader(
        page,
        page.locator('[data-slot="music-detail-band"]'),
      );
    });
  }
});
