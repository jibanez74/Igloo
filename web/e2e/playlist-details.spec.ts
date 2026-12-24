import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import { PLAYLIST_TRACKS_PAGE_SIZE } from "../src/lib/constants";
import { gateRoute, nullableInt64, nullableString } from "./e2e-api";
import { VIEWPORTS } from "./e2e-layout";
import { apiReply, fulfillEmptyTrackStream, mockApi } from "./e2e-mock-api";
import { playlist, playlistDetail, playlistTrack } from "./fixtures/music";

const PLAYLIST_ID = 55;
// Deliberately more than one page: the header buttons used to queue only the
// pages the virtual list had scrolled in, so a playlist this size shuffled just
// its first page while the button promised all 120.
const TOTAL_TRACKS = 120;
const TRACKS_PATH = `/api/music/playlists/${PLAYLIST_ID}/tracks`;
const PAGE_OFFSETS = Array.from(
  { length: Math.ceil(TOTAL_TRACKS / PLAYLIST_TRACKS_PAGE_SIZE) },
  (_, index) => index * PLAYLIST_TRACKS_PAGE_SIZE,
);

function longHaulTrack(position: number) {
  return playlistTrack({
    id: 1000 + position,
    title: `Track ${position}`,
    position,
    playlist_track_id: 9000 + position,
    added_by: nullableInt64(1),
    duration: 200_000,
    album_id: nullableInt64(300 + (position % 3)),
    musician_id: nullableInt64(400 + (position % 3)),
    album_title: nullableString(`Album ${position % 3}`),
    musician_name: nullableString(`Artist ${position % 3}`),
  });
}

/** A tracks response holding the whole playlist. */
function onePageOfTracks<T>(tracks: T[]) {
  return { tracks, total: tracks.length, has_more: false, next_offset: tracks.length };
}

const allPlaylistTracks = Array.from({ length: TOTAL_TRACKS }, (_, index) =>
  longHaulTrack(index + 1),
);

const REMOVED_TRACK = allPlaylistTracks[1];

const playlistDetails = playlistDetail({
  playlist: playlist({
    id: PLAYLIST_ID,
    name: "Long Haul",
    description: nullableString("A playlist that spans several pages."),
  }),
  track_count: TOTAL_TRACKS,
  duration: TOTAL_TRACKS * 200_000,
});

type MockOptions = {
  // Serve an error envelope for this offset, as a mid-drain network blip does.
  failAtOffset?: number;
  // Move the last track to the front just before this offset is first read, as
  // a collaborator's edit does.
  editAtOffset?: number;
};

async function mockPlaylistApi(page: Page, options: MockOptions = {}) {
  const trackPageRequests: number[] = [];
  // Per test: a rename edits it, and the next details fetch must see the edit.
  const details = structuredClone(playlistDetails);
  let tracks = allPlaylistTracks;

  await mockApi(page, {
    routes: {
      [`/api/music/playlists/${PLAYLIST_ID}`]: details,
      [`PUT /api/music/playlists/${PLAYLIST_ID}`]: ({ route }) => {
        const body = route.request().postDataJSON() as { name: string };
        details.playlist.name = body.name;
        return { playlist: details.playlist };
      },
      [TRACKS_PATH]: ({ url }) => {
        const offset = Number(url.searchParams.get("offset") ?? 0);
        const limit = Number(url.searchParams.get("limit") ?? PLAYLIST_TRACKS_PAGE_SIZE);
        if (offset === options.editAtOffset) {
          tracks = [...allPlaylistTracks.slice(-1), ...allPlaylistTracks.slice(0, -1)];
        }
        const slice = tracks.slice(offset, offset + limit);

        trackPageRequests.push(offset);

        if (offset === options.failAtOffset) {
          return apiReply({ error: true, message: "Failed to fetch playlist tracks" }, 500);
        }

        return {
          tracks: slice,
          total: tracks.length,
          updated_at: `2026-12-23 10:00:00.${tracks === allPlaylistTracks ? "000" : "001"}`,
          has_more: offset + slice.length < tracks.length,
          next_offset: offset + slice.length,
        };
      },
      [`DELETE ${TRACKS_PATH}/${REMOVED_TRACK.id}`]: () => {
        tracks = tracks.filter(track => track.id !== REMOVED_TRACK.id);
        details.track_count = tracks.length;
        details.duration -= REMOVED_TRACK.duration;
        return apiReply({ error: false, message: "Track removed from playlist" });
      },
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
    },
    // Playback starts as soon as a queue is built.
    handle: fulfillEmptyTrackStream,
  });

  return { trackPageRequests };
}

function trackCounter(page: Page) {
  return page.getByText(/^Track \d+ of \d+$/);
}

// The play button of whichever row the virtual list has put nearest the middle
// of the screen: which rows are mounted depends on the scroll position.
function rowInTheMiddle(page: Page) {
  return page.evaluate(() => {
    const middle = window.innerHeight / 2;
    const offCentre = (button: HTMLElement) =>
      Math.abs(button.getBoundingClientRect().top - middle);
    const buttons = [
      ...document.querySelectorAll<HTMLElement>('button[aria-label^="Play Track "]'),
    ].filter((button) => offCentre(button) < middle);
    buttons.sort((a, b) => offCentre(a) - offCentre(b));
    return buttons[0]?.getAttribute("aria-label") ?? "";
  });
}

async function openPlaylist(page: Page) {
  await page.goto(`/music/playlist/${PLAYLIST_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Long Haul" })).toBeVisible();
}

test("shuffle queues every track in a multi-page playlist and starts off the first one", async ({ page }) => {
  const { trackPageRequests } = await mockPlaylistApi(page);

  await openPlaylist(page);

  const shuffle = page.getByRole("button", { name: `Shuffle all ${TOTAL_TRACKS} tracks` });
  await expect(shuffle).toBeVisible();

  // Only the first page has been fetched at this point.
  await expect.poll(() => trackPageRequests).toEqual([0]);

  // Pin Math.random so the shuffle is deterministic: always drawing index 0
  // rotates the queue left by one, so "Track 1" moves to the end and "Track 2"
  // opens. Without a real shuffle the first track would still be "Track 1".
  await page.evaluate(() => {
    Math.random = () => 0;
  });

  await shuffle.click();

  // The counter's denominator is the real proof: the queue holds the whole
  // playlist, not just the page the list had loaded.
  await expect(trackCounter(page)).toHaveText(`Track 1 of ${TOTAL_TRACKS}`);
  await expect(page.getByRole("heading", { level: 1, name: "Track 2" })).toBeVisible();

  // Track 2 -> position 2 -> "Album 2" / "Artist 2". The player used to show
  // the playlist's own name in both slots for every track in the queue.
  // exact, or these also match the dialog's own sr-only title ("Now playing:
  // Track 2 by Artist 2") - which, note, is itself the assertion in miniature.
  const player = page.getByRole("dialog");
  await expect(player.getByText("Album 2", { exact: true })).toBeVisible();
  await expect(player.getByText("Artist 2", { exact: true })).toBeVisible();
  await expect(player.getByText("Long Haul", { exact: true })).toHaveCount(0);

  // Getting there required draining the remaining pages.
  expect(trackPageRequests).toEqual(PAGE_OFFSETS);
});

test("play all queues every track too", async ({ page }) => {
  const { trackPageRequests } = await mockPlaylistApi(page);

  await openPlaylist(page);

  await page.getByRole("button", { name: `Play all ${TOTAL_TRACKS} tracks` }).click();

  await expect(trackCounter(page)).toHaveText(`Track 1 of ${TOTAL_TRACKS}`);
  await expect(page.getByRole("heading", { level: 1, name: "Track 1" })).toBeVisible();
  expect(trackPageRequests).toEqual(PAGE_OFFSETS);
});

// A row used to queue only the pages the list had loaded: the counter read
// "Track 3 of 50" and playback stopped at the fiftieth track.
test("a row plays on through the whole playlist", async ({ page }) => {
  const { trackPageRequests } = await mockPlaylistApi(page);

  await openPlaylist(page);

  await page.getByRole("button", { name: "Play Track 3", exact: true }).click();

  await expect(trackCounter(page)).toHaveText(`Track 3 of ${TOTAL_TRACKS}`);
  await expect(page.getByRole("heading", { level: 1, name: "Track 3" })).toBeVisible();
  expect(trackPageRequests).toEqual(PAGE_OFFSETS);
});

// The last page landing swaps the virtual list for the draggable one an
// editor gets. Its chunk used to load behind a spinner, which collapsed the
// page and threw a reader who pressed a row deep in the list back to the top.
test("a row deep in an editable playlist keeps the reader's place", async ({ page }) => {
  await mockPlaylistApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);

  await openPlaylist(page);
  await expect(page.getByRole("button", { name: "Play Track 1", exact: true })).toBeVisible();

  await page.evaluate(() => window.scrollBy(0, 1500));
  await expect.poll(() => rowInTheMiddle(page)).not.toBe("");
  const label = await rowInTheMiddle(page);
  const position = label.replace("Play Track ", "");
  const scrolledTo = await page.evaluate(() => window.scrollY);
  expect(scrolledTo).toBeGreaterThan(1000);

  // By keyboard: a pointer click may scroll the page itself to reach the row,
  // which is the very thing measured here.
  await page.getByRole("button", { name: label, exact: true }).press("Enter");

  // The whole playlist is queued, so every page landed and the lists swapped.
  await expect(trackCounter(page)).toHaveText(`Track ${position} of ${TOTAL_TRACKS}`);
  // Back to the page behind the expanded player.
  await page.keyboard.press("Escape");
  await expect(page.getByRole("button", { name: "Drag to reorder" })).toHaveCount(TOTAL_TRACKS);

  // Within a row of where it was: the collapse sent it to 0.
  const scrolledNow = await page.evaluate(() => window.scrollY);
  expect(Math.abs(scrolledNow - scrolledTo)).toBeLessThan(80);
});

// The swap to the draggable list replaces every row, and a removed control
// drops focus to the body.
test("a focused row control keeps focus when the list becomes sortable", async ({ page }) => {
  await mockPlaylistApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  const lastPage = await gateRoute(
    page,
    new RegExp(`${TRACKS_PATH}\\?.*\\boffset=${2 * PLAYLIST_TRACKS_PAGE_SIZE}(&|$)`),
  );

  await openPlaylist(page);
  await expect(page.getByRole("button", { name: "Play Track 1", exact: true })).toBeVisible();
  // One screen at a time: each page has to land before the next is asked for.
  await expect
    .poll(
      async () => {
        await page.evaluate(() => window.scrollBy(0, 600));
        return lastPage.requested();
      },
      { intervals: [100] },
    )
    .toBe(true);

  const label = (await rowInTheMiddle(page)).replace("Play ", "More actions for ");
  const control = page.getByRole("button", { name: label, exact: true });
  await control.focus();
  const scrolledTo = await page.evaluate(() => window.scrollY);
  expect(scrolledTo).toBeGreaterThan(1000);

  lastPage.release();
  await expect(page.getByRole("button", { name: "Drag to reorder" })).toHaveCount(TOTAL_TRACKS);

  await expect(control).toBeFocused();
  expect(await page.evaluate(() => window.scrollY)).toBe(scrolledTo);
});

// The row takes its menu button along, and focus fell to the document: the
// next Tab started at the top of the page.
test("a track removed with the keyboard leaves focus on the Tracks heading", async ({ page }) => {
  await mockPlaylistApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await openPlaylist(page);
  await page.evaluate(() => window.scrollTo(0, 300));
  const scrolledTo = await page.evaluate(() => window.scrollY);

  await page
    .getByRole("button", { name: `More actions for ${REMOVED_TRACK.title}`, exact: true })
    .press("Enter");
  await page.getByRole("menuitem", { name: "Remove from Playlist" }).press("Enter");

  await expect(
    page.getByRole("button", { name: `Play ${REMOVED_TRACK.title}`, exact: true }),
  ).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Tracks" })).toBeFocused();
  expect(await page.evaluate(() => window.scrollY)).toBe(scrolledTo);
  await page.keyboard.press("Tab");
  await expect(
    page.locator(`[data-track-id="${allPlaylistTracks[0].id}"] button`).first(),
  ).toBeFocused();
});

// The track moved to the front falls between two pages: only a list read again
// from the start has it.
test("a reorder made elsewhere while the pages load keeps every track and the reader's place", async ({
  page,
}) => {
  const { trackPageRequests } = await mockPlaylistApi(page, { editAtOffset: 100 });
  await page.setViewportSize(VIEWPORTS.desktop);

  await openPlaylist(page);
  await expect(page.getByRole("button", { name: "Play Track 1", exact: true })).toBeVisible();

  await page.evaluate(() => window.scrollBy(0, 1500));
  await expect.poll(() => rowInTheMiddle(page)).not.toBe("");
  const label = await rowInTheMiddle(page);
  const position = Number(label.replace("Play Track ", ""));
  const scrolledTo = await page.evaluate(() => window.scrollY);

  const row = page.getByRole("button", { name: label, exact: true });
  await row.press("Enter");
  await expect(trackCounter(page)).toHaveText(`Track ${position} of ${TOTAL_TRACKS}`);
  expect(trackPageRequests).toEqual([0, 50, 100, 0, 50, 100]);

  await page.keyboard.press("Escape");
  const handles = page.getByRole("button", { name: "Drag to reorder" });
  await expect(handles).toHaveCount(TOTAL_TRACKS);
  await expect(page.getByRole("button", { name: `Play Track ${TOTAL_TRACKS}`, exact: true })).toHaveCount(1);
  const scrolledNow = await page.evaluate(() => window.scrollY);
  expect(Math.abs(scrolledNow - scrolledTo)).toBeLessThan(80);
});

test("playback starts on the loaded page while the rest downloads behind it", async ({
  page,
}) => {
  const { trackPageRequests } = await mockPlaylistApi(page);
  // Hold the second page, so the test can watch playback start on what is
  // already loaded while the drain is still waiting on the network.
  const secondPage = await gateRoute(
    page,
    new RegExp(`${TRACKS_PATH}\\?.*\\boffset=${PLAYLIST_TRACKS_PAGE_SIZE}(&|$)`),
  );

  await openPlaylist(page);

  await page.getByRole("button", { name: `Play all ${TOTAL_TRACKS} tracks` }).click();

  // The first note must not wait on the drain: a long playlist is dozens of
  // sequential round trips, and the header buttons used to sit disabled behind
  // all of them.
  // (The header buttons are behind the expanded player at this point, so the
  // counter is what proves playback began on the first page alone.)
  await expect(trackCounter(page)).toHaveText(`Track 1 of ${PLAYLIST_TRACKS_PAGE_SIZE}`);
  await expect.poll(secondPage.requested).toBe(true);

  // ...and the rest still lands.
  secondPage.release();
  await expect(trackCounter(page)).toHaveText(`Track 1 of ${TOTAL_TRACKS}`);
  expect(trackPageRequests).toEqual(PAGE_OFFSETS);
});

test("says so when a page of the drain fails instead of quietly playing a short queue", async ({
  page,
  browserIssues,
}) => {
  // The failed page is the point of the test, so its 500 is expected.
  browserIssues.ignore({
    ignoreConsole: (_type, text) =>
      text ===
      "Failed to load resource: the server responded with a status of 500 (Internal Server Error)",
    ignoreResponse: response => {
      const url = new URL(response.url());
      return (
        url.pathname === TRACKS_PATH &&
        url.searchParams.get("offset") === String(PLAYLIST_TRACKS_PAGE_SIZE)
      );
    },
  });
  await mockPlaylistApi(page, {
    failAtOffset: PLAYLIST_TRACKS_PAGE_SIZE,
  });

  await openPlaylist(page);

  await page.getByRole("button", { name: `Shuffle all ${TOTAL_TRACKS} tracks` }).click();

  // The button promised 120. Playing 50 without a word is the defect this whole
  // feature was audited for, so a failed page has to surface.
  await expect(page.getByText("Failed to shuffle playlist")).toBeVisible();
  await expect(
    page.getByText(`Only ${PLAYLIST_TRACKS_PAGE_SIZE} of ${TOTAL_TRACKS} tracks could be loaded.`),
  ).toBeVisible();
  await expect(trackCounter(page)).toHaveText(`Track 1 of ${PLAYLIST_TRACKS_PAGE_SIZE}`);
});

test("renaming the playlist retitles the tab", async ({ page }) => {
  await mockPlaylistApi(page);

  await openPlaylist(page);

  // The head is built from the loader's data, not the rendered page.
  await expect(page).toHaveTitle("Long Haul - Igloo");
  await expect(page.locator('meta[name="description"]')).toHaveAttribute(
    "content",
    `Listen to Long Haul - ${TOTAL_TRACKS} tracks, 6h 40m in your Igloo playlist.`,
  );

  await page.getByRole("button", { name: "Edit playlist" }).click();
  const dialog = page.getByRole("dialog", { name: "Edit Playlist" });
  const nameInput = dialog.getByRole("textbox", { name: /^Name/ });
  await nameInput.fill("Night Drive");
  await dialog.getByRole("button", { name: "Save Changes" }).click();

  await expect(page.getByRole("heading", { level: 1, name: "Night Drive" })).toBeVisible();
  // The head only reruns on a router load: the dialog has to refetch the
  // details and then reload the route, or the tab keeps the old name.
  await expect(page).toHaveTitle("Night Drive - Igloo");
});

test.describe("dragging a track", () => {
  const SHORT_PLAYLIST_ID = 56;
  // Few enough rows, all on one page, that an owner gets the draggable list.
  const shortTracks = Array.from({ length: 6 }, (_, index) => longHaulTrack(index + 1));
  const shortDetails = playlistDetail({
    playlist: playlist({ id: SHORT_PLAYLIST_ID, name: "Short Hop" }),
    track_count: shortTracks.length,
    duration: shortTracks.length * 200_000,
  });

  async function mockShortPlaylistApi(page: Page) {
    const reorders: number[][] = [];

    const base = `/api/music/playlists/${SHORT_PLAYLIST_ID}`;
    await mockApi(page, {
      routes: {
        [base]: shortDetails,
        [`${base}/tracks`]: onePageOfTracks(shortTracks),
        [`PUT ${base}/tracks/reorder`]: ({ route }) => {
          const body = route.request().postDataJSON() as { track_ids: number[] };
          reorders.push(body.track_ids);
          return apiReply({ error: false, message: "Playlist reordered" });
        },
        "/api/music/tracks/liked-ids": { liked_track_ids: [] },
      },
    });

    return { reorders };
  }

  // Presses a row's handle and lets go over another row, the way a mouse
  // does: past the sensor's 8px activation distance first, then in steps.
  async function dragRow(page: Page, from: number, to: number) {
    const handles = page.getByRole("button", { name: "Drag to reorder" });
    const start = await handles.nth(from).boundingBox();
    const end = await handles.nth(to).boundingBox();
    if (!start || !end) throw new Error("drag handle not laid out");

    const x = start.x + start.width / 2;
    const startY = start.y + start.height / 2;
    await page.mouse.move(x, startY);
    await page.mouse.down();
    await page.mouse.move(x, startY + (end.y > start.y ? 12 : -12), { steps: 4 });
    await page.mouse.move(x, end.y + end.height / 2, { steps: 12 });
    await page.mouse.up();
  }

  test("a track dropped further down lands on the row under the pointer", async ({ page }) => {
    const { reorders } = await mockShortPlaylistApi(page);

    // Tall enough that every row's handle is on screen without scrolling.
    await page.setViewportSize(VIEWPORTS.desktop);
    await page.goto(`/music/playlist/${SHORT_PLAYLIST_ID}`);
    await expect(page.getByRole("heading", { level: 1, name: "Short Hop" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Drag to reorder" })).toHaveCount(6);

    await dragRow(page, 0, 2);

    await expect.poll(() => reorders).toEqual([[1002, 1003, 1001, 1004, 1005, 1006]]);
  });

  test("a track dropped further up lands on the row under the pointer", async ({ page }) => {
    const { reorders } = await mockShortPlaylistApi(page);

    // Tall enough that every row's handle is on screen without scrolling.
    await page.setViewportSize(VIEWPORTS.desktop);
    await page.goto(`/music/playlist/${SHORT_PLAYLIST_ID}`);
    await expect(page.getByRole("heading", { level: 1, name: "Short Hop" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Drag to reorder" })).toHaveCount(6);

    await dragRow(page, 4, 1);

    await expect.poll(() => reorders).toEqual([[1001, 1005, 1002, 1003, 1004, 1006]]);
  });
});

test.describe("header art", () => {
  const COLLAGE_PLAYLIST_ID = 57;
  const covers = [1, 2, 3, 4].map(n => `/api/static/albums/${n}.jpg`);

  test("draws a 2×2 collage of album covers for a playlist without its own cover", async ({ page }) => {
    const tracks = Array.from({ length: 4 }, (_, index) => longHaulTrack(index + 1));
    const details = playlistDetail({
      playlist: playlist({ id: COLLAGE_PLAYLIST_ID, name: "Four Corners" }),
      track_count: tracks.length,
      duration: tracks.length * 200_000,
      artwork: covers,
    });

    const base = `/api/music/playlists/${COLLAGE_PLAYLIST_ID}`;
    await mockApi(page, {
      routes: {
        [base]: details,
        [`${base}/tracks`]: onePageOfTracks(tracks),
        "/api/music/tracks/liked-ids": { liked_track_ids: [] },
      },
    });

    await page.goto(`/music/playlist/${COLLAGE_PLAYLIST_ID}`);

    const collage = page.getByRole("img", { name: "Playlist cover for Four Corners" });
    await expect(collage).toBeVisible();
    const cells = collage.locator("img");
    await expect(cells).toHaveCount(4);
    for (const [slot, cover] of covers.entries()) {
      await expect(cells.nth(slot)).toHaveAttribute("src", cover);
      // Loaded, not the broken-image fallback that swaps in the placeholder.
      await expect
        .poll(() => cells.nth(slot).evaluate(img => (img as HTMLImageElement).naturalWidth))
        .toBeGreaterThan(0);
    }

    // The grid fills the square: each cell is a quarter of the box.
    const box = await collage.boundingBox();
    const cell = await cells.first().boundingBox();
    expect(box).not.toBeNull();
    expect(cell).not.toBeNull();
    expect(Math.abs(cell!.width * 2 - box!.width)).toBeLessThanOrEqual(1);
    expect(Math.abs(cell!.height * 2 - box!.height)).toBeLessThanOrEqual(1);
  });
});
