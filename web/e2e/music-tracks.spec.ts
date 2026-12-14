import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import {
  ALBUMS_PER_PAGE,
  MUSICIANS_PER_PAGE,
  TRACKS_INFINITE_PAGE_SIZE,
  VIRTUAL_LIST_TRACK_HEIGHT,
} from "../src/lib/constants";
import { VIEWPORTS, expectNoOverflowingElements } from "./e2e-layout";
import {
  apiResponse,
  expectApiRequest,
  fulfillJSON,
  nullableInt64,
  nullableString,
} from "./e2e-api";
import { mockApi } from "./e2e-mock-api";
import {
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

async function mockMusicApi(page: Page) {
  const trackOffsets: number[] = [];
  const albumRequests: URL[] = [];

  await mockApi(page, {
    user: { is_admin: true },
    handle: async ({ route, url }) => {
      if (url.pathname === "/api/music/stats") {
        await fulfillJSON(route, apiResponse({
          total_albums: 3,
          total_tracks: TOTAL_TRACKS,
          total_musicians: 1,
        }));
        return true;
      }

      // The library menu's request items read these on every tab.
      if (url.pathname === "/api/spotify/status" || url.pathname === "/api/music/album-search/status") {
        await fulfillJSON(route, apiResponse({ available: false }));
        return true;
      }

      if (url.pathname === "/api/music/albums") {
        const albumPage = Number(url.searchParams.get("page") ?? "1");
        const perPage = Number(
          url.searchParams.get("per_page") ?? String(ALBUMS_PER_PAGE),
        );
        albumRequests.push(url);

        await fulfillJSON(route, apiResponse({
          albums: albumPage === 2 ? [pageTwoAlbum] : [mockAlbum, coverlessAlbum],
          total: 3,
          page: albumPage,
          per_page: perPage,
          total_pages: 2,
        }));
        return true;
      }

      if (url.pathname === "/api/music/musicians") {
        await fulfillJSON(route, apiResponse({
          musicians: [mockMusician],
          total: 1,
          page: 1,
          per_page: MUSICIANS_PER_PAGE,
          total_pages: 1,
        }));
        return true;
      }

      if (url.pathname === "/api/music/playlists") {
        await fulfillJSON(route, apiResponse({
          playlists: [mockPlaylist],
        }));
        return true;
      }

      if (url.pathname === "/api/music/tracks/liked-ids") {
        await fulfillJSON(route, apiResponse({ liked_track_ids: [] }));
        return true;
      }

      // A started queue loads its track; the stream itself is irrelevant here,
      // it just must not count as an unexpected request.
      if (/^\/api\/music\/tracks\/\d+\/stream$/.test(url.pathname)) {
        await route.fulfill({
          status: 200,
          contentType: "audio/flac",
          body: Buffer.alloc(0),
        });
        return true;
      }

      if (url.pathname === "/api/music/tracks") {
        const limit = Number(
          url.searchParams.get("limit") ?? String(TRACKS_INFINITE_PAGE_SIZE),
        );
        const offset = Number(url.searchParams.get("offset") ?? "0");
        const trackCount = Math.max(0, Math.min(limit, TOTAL_TRACKS - offset));
        trackOffsets.push(offset);

        await fulfillJSON(route, apiResponse({
          tracks: Array.from({ length: trackCount }, (_, index) => track(offset + index + 1)),
          total: TOTAL_TRACKS,
          offset,
          limit,
          has_more: offset + limit < TOTAL_TRACKS,
        }));
        return true;
      }

      return false;
    },
  });

  return { trackOffsets, albumRequests };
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
});

test("tracks tab keeps fetching pages while the virtualized list grows", async ({ page }) => {
  const { trackOffsets } = await mockMusicApi(page);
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
      return trackOffsets;
    })
    .toContainEqual(TRACKS_INFINITE_PAGE_SIZE * 2);
  expect(trackOffsets.slice(0, 3)).toEqual([
    0,
    TRACKS_INFINITE_PAGE_SIZE,
    TRACKS_INFINITE_PAGE_SIZE * 2,
  ]);
  expect(trackOffsets).toEqual([...new Set(trackOffsets)]);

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

// A row used to queue only the pages the list had loaded, so playback ended
// where the list had stopped loading while Play all walked the whole library.
test("a track row plays on past the pages the list has loaded", async ({ page }) => {
  const { trackOffsets } = await mockMusicApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=tracks");

  await page.getByRole("button", { name: "Play Track 0003", exact: true }).click();

  const counter = page.getByText(/^Track \d+ of \d+$/);
  await expect(counter).toHaveText(`Track 3 of ${TRACKS_INFINITE_PAGE_SIZE}`);
  expect(trackOffsets).toEqual([0]);

  // The queue asks for the next page once fewer than ten tracks are left.
  const nearTheEnd = TRACKS_INFINITE_PAGE_SIZE - 8;
  for (let position = 3; position < nearTheEnd; position += 1) {
    await page.keyboard.press("n");
  }

  await expect(counter).toHaveText(
    `Track ${nearTheEnd} of ${TRACKS_INFINITE_PAGE_SIZE * 2}`,
  );
  expect(trackOffsets).toEqual([0, TRACKS_INFINITE_PAGE_SIZE]);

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
