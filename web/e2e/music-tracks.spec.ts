import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import {
  ALBUMS_PER_PAGE,
  MUSICIANS_PER_PAGE,
  TRACKS_INFINITE_PAGE_SIZE,
  VIRTUAL_LIST_TRACK_HEIGHT,
} from "../src/lib/constants";
import {
  VIEWPORTS,
  expectNoHorizontalOverflow,
  expectNoOverflowingElements,
  expectPageHasNoHorizontalScroll,
  tabTo,
} from "./e2e-layout";
import {
  apiResponse,
  expectApiRequest,
  gateRoute,
  nullableInt64,
  nullableString,
  pagedList,
} from "./e2e-api";
import { apiReply, fulfillEmptyTrackStream, mockApi } from "./e2e-mock-api";
import {
  playlist,
  playlistSummary,
  simpleAlbum,
  simpleMusician,
  trackListItem,
} from "./fixtures/music";

const TOTAL_TRACKS = 2267;

function track(id: number) {
  return trackListItem({
    id,
    title: `Track ${id.toString().padStart(4, "0")}`,
    album_id: nullableInt64(1),
    album_title: nullableString("Mock Album"),
    musician_id: nullableInt64(1),
    musician_name: nullableString("Mock Artist"),
  });
}

const mockAlbum = simpleAlbum({
  id: 1,
  title: "Mock Album",
  cover: nullableString("/api/static/albums/mock-album.svg"),
  musician: nullableString("Mock Artist"),
});

const coverlessAlbum = simpleAlbum({
  id: 2,
  title: "Coverless Album",
  musician: nullableString("No Cover Artist"),
});

const pageTwoAlbum = simpleAlbum({
  id: 3,
  title: "Page Two Album",
  cover: nullableString("/api/static/albums/page-two-album.svg"),
  musician: nullableString("Second Page Artist"),
});

const mockMusician = simpleMusician({
  id: 1,
  name: "Mock Artist",
  album_count: 1,
  track_count: TOTAL_TRACKS,
});

const mockPlaylist = playlistSummary({
  id: 1,
  name: "Mock Playlist",
  description: nullableString("A deterministic playlist for music E2E tests"),
  track_count: 2,
  total_duration: 360000,
});

type MockRoutes = NonNullable<Parameters<typeof mockApi>[1]>["routes"];

/** `routes` answers before, and instead of, the routes below. */
async function mockMusicApi(page: Page, routes: MockRoutes = {}) {
  const trackCursors: string[] = [];
  let trackIds = Array.from({ length: TOTAL_TRACKS }, (_, index) => index + 1);
  const tracksApi = { failing: false };
  const albumRequests: URL[] = [];

  await mockApi(page, {
    user: { is_admin: true },
    routes: {
      "/api/music/stats": {
        total_albums: 3,
        total_tracks: TOTAL_TRACKS,
        total_musicians: 1,
      },
      // The library menu's request items read these on every tab.
      "/api/spotify/status": { available: false },
      "/api/music/album-search/status": { available: false },
      "/api/music/albums": ({ url }) => {
        const albumPage = Number(url.searchParams.get("page") ?? "1");
        const perPage = Number(
          url.searchParams.get("per_page") ?? String(ALBUMS_PER_PAGE),
        );
        albumRequests.push(url);

        return {
          albums: albumPage === 2 ? [pageTwoAlbum] : [mockAlbum, coverlessAlbum],
          total: 3,
          page: albumPage,
          per_page: perPage,
          total_pages: 2,
        };
      },
      "/api/music/musicians": ({ url }) =>
        pagedList(url, "musicians", [mockMusician], { total: 1, perPage: MUSICIANS_PER_PAGE }),
      "/api/music/playlists": { playlists: [mockPlaylist] },
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
      "/api/music/tracks": ({ url }) => {
        const limit = Number(
          url.searchParams.get("limit") ?? String(TRACKS_INFINITE_PAGE_SIZE),
        );
        const after = url.searchParams.get("after") ?? "";
        trackCursors.push(after);
        if (tracksApi.failing) {
          return apiReply({ error: true, message: "Failed to fetch tracks" }, 500);
        }
        const rest = trackIds.filter(id => id > Number(after));
        const hasMore = rest.length > limit;

        return {
          tracks: rest.slice(0, limit).map(track),
          total: trackIds.length,
          offset: 0,
          limit,
          has_more: hasMore,
          ...(hasMore ? { next_cursor: String(rest[limit - 1]) } : {}),
        };
      },
      ...routes,
    },
    // A started queue loads its track.
    handle: fulfillEmptyTrackStream,
  });

  const deleteTracks = (first: number, last: number) => {
    trackIds = trackIds.filter(id => id < first || id > last);
  };

  return { trackCursors, deleteTracks, albumRequests, tracksApi };
}

test("music library shell and URL-backed tabs render accessibly", async ({ page }) => {
  await mockMusicApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music");

  await expect(page).toHaveTitle("Music Library - Igloo");
  await expect(page.getByRole("heading", { name: "Music Library", level: 1 })).toBeVisible();
  await expect(
    page.getByLabel(`Library statistics: 3 albums, ${TOTAL_TRACKS} tracks, 1 musician`, { exact: true }),
  ).toBeVisible();

  const tablist = page.getByRole("tablist");
  await expect(tablist).toBeVisible();

  const tabs = page.getByRole("tab");
  await expect(tabs).toHaveCount(4);

  const musiciansTab = page.getByRole("tab", { name: "Musicians" });
  const albumsTab = page.getByRole("tab", { name: "Albums" });
  const tracksTab = page.getByRole("tab", { name: "Tracks" });
  const playlistsTab = page.getByRole("tab", { name: "Playlists" });

  await expect(albumsTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("tabpanel")).toBeVisible();
  await expect(page.getByRole("link", { name: "Mock Album by Mock Artist" })).toBeVisible();

  await musiciansTab.click();
  await expect(page).toHaveURL(/tab=musicians/);
  await expect(musiciansTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("link", { name: `Mock Artist, 1 album, ${TOTAL_TRACKS} tracks` })).toBeVisible();

  await albumsTab.click();
  // Albums is the default tab, so the route strips it from the address.
  await expect(page).not.toHaveURL(/tab=/);
  await expect(albumsTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("link", { name: "Mock Album by Mock Artist" })).toBeVisible();

  await tracksTab.click();
  await expect(page).toHaveURL(/tab=tracks/);
  await expect(tracksTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("list", { name: "Tracks" })).toBeVisible();

  await playlistsTab.click();
  await expect(page).toHaveURL(/tab=playlists/);
  await expect(playlistsTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("link", { name: "Mock Playlist, 2 tracks, 6m 0s" })).toBeVisible();
});

test("albums tab renders accessible album cards and URL-backed pagination", async ({ page }) => {
  const { albumRequests } = await mockMusicApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music");

  const albumsTab = page.getByRole("tab", { name: "Albums" });
  await expect(albumsTab).toHaveAttribute("aria-selected", "true");

  const mockAlbumLink = page.getByRole("link", { name: "Mock Album by Mock Artist" });
  await expect(mockAlbumLink).toBeVisible();
  // The link already names the album, so its cover is decorative (alt="").
  await expect(mockAlbumLink.locator("img")).toBeVisible();
  await expect(mockAlbumLink.locator("img")).toHaveAttribute("alt", "");

  const coverlessAlbumLink = page.getByRole("link", { name: "Coverless Album by No Cover Artist" });
  await expect(coverlessAlbumLink).toBeVisible();
  await expect(coverlessAlbumLink.locator("img")).toHaveCount(0);
  await expect(coverlessAlbumLink.locator("svg")).toBeVisible();

  await page.getByRole("button", { name: "Go to next page" }).click();

  await expect(page).toHaveURL(/albumsPage=2/);
  await expectApiRequest(albumRequests, "/api/music/albums", {
    page: "2",
    per_page: String(ALBUMS_PER_PAGE),
  });
  await expect(page.getByRole("link", { name: "Page Two Album by Second Page Artist" })).toBeVisible();
  await expect(page.getByRole("heading", { level: 2, name: "All albums" })).toBeFocused();
});

test("tracks tab keeps fetching pages while the virtualized list grows", async ({ page }) => {
  const { trackCursors } = await mockMusicApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=tracks");

  await expect(page.getByRole("list", { name: "Tracks" })).toBeVisible();
  const loadedStatus = page.getByText(new RegExp(`\\d+ of ${TOTAL_TRACKS} tracks loaded`)).first();
  await expect(loadedStatus).toBeVisible();
  await expect
    .poll(async () => {
      const statusText = await loadedStatus.textContent();
      return Number(statusText?.match(/^\d+/)?.[0] ?? 0);
    })
    .toBeGreaterThanOrEqual(TRACKS_INFINITE_PAGE_SIZE);
  await expectNoOverflowingElements(page);

  // The list is window-virtualized and asks for the next page once the last
  // rendered row comes within ten of the loaded count, so scrolling the window
  // to the bottom on every attempt walks it a page at a time.
  await expect
    .poll(async () => {
      await page.evaluate(() =>
        window.scrollTo(0, document.documentElement.scrollHeight),
      );
      return trackCursors;
    })
    .toContainEqual(String(TRACKS_INFINITE_PAGE_SIZE * 2));
  expect(trackCursors.slice(0, 3)).toEqual([
    "",
    String(TRACKS_INFINITE_PAGE_SIZE),
    String(TRACKS_INFINITE_PAGE_SIZE * 2),
  ]);
  expect(trackCursors).toEqual([...new Set(trackCursors)]);

  await page.evaluate(() => window.scrollTo(0, 0));

  await expect(page.getByRole("button", { name: "More actions for Track 0001" })).toBeVisible();
  await expectNoOverflowingElements(page);

  // Every row starts with its 40 px cover tile and still measures the fixed
  // height the virtual list places rows by; a taller row would overlap the
  // one below it.
  const covers = page
    .getByRole("list", { name: "Tracks" })
    .locator('[data-slot="track-cover"]');
  await expect(covers.first()).toBeVisible();
  const rowSizes = await covers.evaluateAll(tiles =>
    tiles.map(tile => {
      const cover = tile.getBoundingClientRect();
      const row = tile.parentElement!.getBoundingClientRect();
      return { cover: [cover.width, cover.height], row: row.height };
    }),
  );
  expect(rowSizes.length).toBeGreaterThan(5);
  for (const size of rowSizes) {
    expect(size).toEqual({ cover: [40, 40], row: VIRTUAL_LIST_TRACK_HEIGHT });
  }
});

// Pages used to go by a count of rows: ten tracks deleted above the reader
// moved the rest up, and the next page started ten too far down.
test("tracks deleted while the list loads leave no other track out", async ({ page }) => {
  const { trackCursors, deleteTracks } = await mockMusicApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=tracks");
  await expect(page.getByRole("button", { name: "Play Track 0001", exact: true })).toBeVisible();
  expect(trackCursors).toEqual([""]);

  deleteTracks(1, 10);
  await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));

  const nextRow = page.getByRole("listitem").filter({ hasText: "Track 0051" });
  await expect(nextRow).toHaveAttribute("aria-posinset", "51");
  await expect(nextRow).toHaveAttribute("aria-setsize", String(TOTAL_TRACKS - 10));
});

// The rows stayed without a word, as if they were up to date.
test("a refresh that fails says so above the rows, and Try again brings them up to date", async ({
  page,
  browserIssues,
}) => {
  // The failed refresh is the point of the test, so its 500s are expected.
  browserIssues.ignore({
    ignoreConsole: (_type, text) =>
      text ===
        "Failed to load resource: the server responded with a status of 500 (Internal Server Error)" ||
      text.startsWith("Failed to refresh music library:"),
    ignoreResponse: response => new URL(response.url()).pathname === "/api/music/tracks",
  });
  const { deleteTracks, tracksApi } = await mockMusicApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=tracks");
  const firstRow = page.getByRole("button", { name: "Play Track 0001", exact: true });
  await expect(firstRow).toBeVisible();

  deleteTracks(1, 1);
  tracksApi.failing = true;
  await page.getByRole("button", { name: "More options" }).click();
  await page.getByRole("menuitem", { name: "Refresh Library" }).click();

  const alert = page.getByRole("alert").filter({ hasText: "Couldn’t refresh tracks." });
  await expect(alert).toBeVisible({ timeout: 15_000 });
  await expect(firstRow).toBeVisible();

  tracksApi.failing = false;
  await alert.getByRole("button", { name: "Try again" }).press("Enter");

  await expect(alert).toHaveCount(0);
  await expect(firstRow).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Play Track 0002", exact: true })).toBeVisible();
  // The button went with the message.
  await expect(page.getByRole("tabpanel", { name: "Tracks" })).toBeFocused();
});

// A row used to queue only the pages the list had loaded, so playback ended
// where the list had stopped loading while Play all walked the whole library.
test("a track row plays on past the pages the list has loaded", async ({ page }) => {
  const { trackCursors } = await mockMusicApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=tracks");

  await page.getByRole("button", { name: "Play Track 0003", exact: true }).click();

  const counter = page.getByText(/^Track \d+ of \d+$/);
  await expect(counter).toHaveText(`Track 3 of ${TRACKS_INFINITE_PAGE_SIZE}`);
  expect(trackCursors).toEqual([""]);

  // The queue asks for the next page once fewer than ten tracks are left.
  const nearTheEnd = TRACKS_INFINITE_PAGE_SIZE - 8;
  for (let position = 3; position < nearTheEnd; position += 1) {
    await page.keyboard.press("n");
  }

  await expect(counter).toHaveText(
    `Track ${nearTheEnd} of ${TRACKS_INFINITE_PAGE_SIZE * 2}`,
  );
  expect(trackCursors).toEqual(["", String(TRACKS_INFINITE_PAGE_SIZE)]);

  // And on past the last row the list had loaded, which is where it stopped.
  const pastTheLoaded = TRACKS_INFINITE_PAGE_SIZE + 3;
  for (let position = nearTheEnd; position < pastTheLoaded; position += 1) {
    await page.keyboard.press("n");
  }
  await expect(counter).toHaveText(
    `Track ${pastTheLoaded} of ${TRACKS_INFINITE_PAGE_SIZE * 2}`,
  );
  await expect(
    page.getByRole("heading", { name: "Track 0053", exact: true }),
  ).toBeVisible();
});

// The picker only said to create a playlist first: the reader had to leave
// the track, find the Playlists tab, create one and come back.
test("a first playlist is created from a track's Add to Playlist, by keyboard on a small phone", async ({
  page,
}) => {
  let created: ReturnType<typeof playlistSummary>[] = [];
  const addRequests: unknown[] = [];
  await mockMusicApi(page, {
    "/api/music/playlists": () => ({ playlists: created }),
    "POST /api/music/playlists": ({ route }) => {
      const { name } = route.request().postDataJSON() as { name: string };
      created = [playlistSummary({ id: 9, name })];
      return apiReply(apiResponse({ playlist: playlist({ id: 9, name }) }), 201);
    },
    "POST /api/music/playlists/9/tracks": ({ route }) => {
      addRequests.push(route.request().postDataJSON());
      return { added: 1, skipped: 0 };
    },
  });
  await page.setViewportSize({ width: 360, height: 800 });
  await page.goto("/music?tab=tracks");

  const trackMenu = page.getByRole("button", { name: "More actions for Track 0001" });
  await expect(trackMenu).toBeVisible();
  await tabTo(page, trackMenu);
  await page.keyboard.press("Enter");
  await expect(page.getByRole("menuitem", { name: "Add to Playlist" })).toBeFocused();

  // The list is read when the picker opens, so focus has settled on the title
  // by the time it answers: held here so the order is the same on every run.
  const playlistsGate = await gateRoute(page, /\/api\/music\/playlists$/);
  await page.keyboard.press("Enter");
  const picker = page.getByRole("dialog", { name: "Add to Playlist" });
  await expect(picker.getByRole("heading", { name: "Add to Playlist" })).toBeFocused();
  playlistsGate.release();

  const newPlaylist = picker.getByRole("button", { name: "New playlist" });
  await expect(newPlaylist).toBeVisible();
  // Said as well as shown: focus is on the title, before the empty box.
  await expect(
    picker.getByRole("status").filter({ hasText: "No playlists yet. Create one to get started." }),
  ).toHaveCount(1);
  await expect(picker.getByRole("button", { name: "Add to Playlists" })).toBeDisabled();
  await expectNoHorizontalOverflow(picker, "the empty picker");
  await expectNoHorizontalOverflow(newPlaylist, "New playlist");
  await expectPageHasNoHorizontalScroll(page);
  // Inside the picker's box as well, not only inside the viewport.
  expect(await picker.evaluate(dialog => dialog.scrollWidth <= dialog.clientWidth)).toBe(true);

  // The button is the first stop after the title.
  await page.keyboard.press("Tab");
  await expect(newPlaylist).toBeFocused();
  await page.keyboard.press("Enter");

  const form = page.getByRole("dialog", { name: "Create New Playlist" });
  const name = form.getByRole("textbox", { name: /^Name/ });
  await expect(name).toBeFocused();
  // One card at a time: the picker waits out of sight, still mounted.
  const cards = page.locator('[data-slot="dialog-content"]');
  await expect(cards).toHaveCount(2);
  await expect(cards.first()).toBeHidden();
  await expectNoHorizontalOverflow(form, "the create form");
  await expectPageHasNoHorizontalScroll(page);

  // Leaving the form puts the reader back on the button, in the same picker.
  await page.keyboard.type("Not this one");
  await page.keyboard.press("Escape");
  await expect(form).toHaveCount(0);
  await expect(picker).toBeVisible();
  await expect(newPlaylist).toBeFocused();

  await page.keyboard.press("Enter");
  await expect(name).toBeFocused();
  await expect(name).toHaveValue("");
  await page.keyboard.type("Road Trip");
  await page.keyboard.press("Enter");

  // Created, listed, selected and focused; nothing is added yet.
  await expect(form).toHaveCount(0);
  const row = picker.getByRole("button", { name: "Road Trip 0 tracks" });
  await expect(row).toBeFocused();
  await expect(row).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByText("Playlist created")).toBeVisible();
  await expect(
    picker.getByRole("status").filter({ hasText: "Road Trip selected. 1 playlist selected." }),
  ).toHaveCount(1);
  await expect(picker.getByText('Add "Track 0001" to one or more playlists.')).toBeVisible();
  await expect(newPlaylist).toHaveCount(0);
  await expectNoHorizontalOverflow(picker, "the picker with its new playlist");
  expect(addRequests).toEqual([]);

  await page.keyboard.press("Tab");
  await expect(picker.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(picker.getByRole("button", { name: "Add to 1 Playlist" })).toBeFocused();
  await page.keyboard.press("Enter");

  await expect(page.getByText("Track added to 1 playlist")).toBeVisible();
  await expect(picker).toHaveCount(0);
  expect(addRequests).toEqual([{ track_ids: [1] }]);
  // The picker gives focus back to what opened it, two dialogs later.
  await expect(trackMenu).toBeFocused();
});
