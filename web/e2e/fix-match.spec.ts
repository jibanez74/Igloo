import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import { VIEWPORTS } from "./e2e-layout";
import { apiResponse, fulfillJSON } from "./e2e-api";
import { mockApi } from "./e2e-mock-api";
import {
  AURORA_PINES_ID,
  GLACIER_SESSIONS_ID,
  auroraPines,
  glacierSessions,
} from "./fixtures/music";
import type { AlbumSearchResultType, MusicMatchRequest } from "../src/types/music";

function albumMatch(fields: Partial<AlbumSearchResultType>): AlbumSearchResultType {
  return {
    provider: "musicbrainz",
    provider_id: "group-glacier",
    provider_url: "https://musicbrainz.org/release-group/group-glacier",
    title: "Glacier Sessions",
    artist_names: ["Aurora Pines"],
    release_date: "2026-02-14",
    album_type: "album",
    total_tracks: 3,
    cover_url: "",
    already_in_library: false,
    ...fields,
  };
}

/**
 * The album and artist pages for an admin, whose Fix match applies the pick:
 * the details then come back locked on its provider. Every write is recorded.
 */
async function mockFixMatchApi(page: Page) {
  let albumLock: MusicMatchRequest["provider"] | null = null;
  let artistLock: MusicMatchRequest["provider"] | null = null;
  const writes: string[] = [];

  await mockApi(page, {
    user: { is_admin: true },
    handle: async ({ route, url, method }) => {
      const albumPath = `/api/music/albums/${GLACIER_SESSIONS_ID}`;
      const artistPath = `/api/music/musicians/${AURORA_PINES_ID}`;
      if (url.pathname === `/api/music/albums/details/${GLACIER_SESSIONS_ID}` && method === "GET") {
        await fulfillJSON(
          route,
          apiResponse({ ...glacierSessions, album: { ...glacierSessions.album, match_locked: albumLock } }),
        );
        return true;
      }
      if (url.pathname === artistPath && method === "GET") {
        await fulfillJSON(
          route,
          apiResponse({ ...auroraPines, musician: { ...auroraPines.musician, match_locked: artistLock } }),
        );
        return true;
      }
      if (url.pathname === "/api/music/tracks/liked-ids" && method === "GET") {
        await fulfillJSON(route, apiResponse({ liked_track_ids: [] }));
        return true;
      }
      if (url.pathname === `${albumPath}/match/search` && method === "POST") {
        writes.push(`search album ${route.request().postData()}`);
        await fulfillJSON(
          route,
          apiResponse({
            results: [
              albumMatch({ already_in_library: true, library_album_id: GLACIER_SESSIONS_ID }),
              albumMatch({
                provider: "spotify",
                provider_id: "sp-glacier-deluxe",
                provider_url: "https://open.spotify.com/album/sp-glacier-deluxe",
                title: "Glacier Sessions (Deluxe)",
                total_tracks: 14,
              }),
            ],
          }),
        );
        return true;
      }
      if (url.pathname === `${albumPath}/match` && method === "POST") {
        const body = route.request().postDataJSON() as MusicMatchRequest;
        writes.push(`fix album ${body.provider} ${body.provider_id}`);
        albumLock = body.provider;
        await fulfillJSON(route, { error: false, message: "Album match fixed" });
        return true;
      }
      if (url.pathname === `${albumPath}/match` && method === "DELETE") {
        writes.push("reset album");
        albumLock = null;
        await fulfillJSON(route, { error: false, message: "Album match reset" });
        return true;
      }
      if (url.pathname === `${artistPath}/match/search` && method === "POST") {
        writes.push(`search artist ${route.request().postData()}`);
        await fulfillJSON(
          route,
          apiResponse({
            results: [
              {
                provider: "musicbrainz",
                provider_id: "mb-aurora",
                provider_url: "https://musicbrainz.org/artist/mb-aurora",
                name: "Aurora Pines",
                details: "ambient duo · Group · NO",
                image_url: "",
              },
            ],
          }),
        );
        return true;
      }
      if (url.pathname === `${artistPath}/match` && method === "POST") {
        const body = route.request().postDataJSON() as MusicMatchRequest;
        writes.push(`fix artist ${body.provider} ${body.provider_id}`);
        artistLock = body.provider;
        await fulfillJSON(route, { error: false, message: "Musician match fixed" });
        return true;
      }
      if (url.pathname === `${artistPath}/refresh` && method === "POST") {
        writes.push("refresh artist");
        await fulfillJSON(route, { error: false, message: "Musician refresh queued" });
        return true;
      }
      return false;
    },
  });

  return writes;
}

test("an admin fixes an album's match from the keyboard, then resets it", async ({ page }) => {
  const writes = await mockFixMatchApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/album/${GLACIER_SESSIONS_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Glacier Sessions" })).toBeVisible();

  const moreOptions = page.getByRole("button", { name: "More options" });
  await moreOptions.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("menuitem", { name: "Reset to Automatic" })).toHaveCount(0);
  await page.getByRole("menuitem", { name: "Fix Match…" }).press("Enter");

  const dialog = page.getByRole("dialog", { name: "Fix Album Match" });
  await expect(dialog.getByLabel("Album title")).toBeFocused();
  await expect(dialog.getByLabel("Album title")).toHaveValue("Glacier Sessions");
  await expect(dialog.getByLabel("Artist (optional)")).toHaveValue("Aurora Pines");
  await dialog.getByRole("button", { name: "Search" }).click();

  const results = dialog.getByRole("radio");
  await expect(results).toHaveCount(2);
  await expect(results.first()).toHaveAccessibleDescription("The current match.");
  await results.first().focus();
  await page.keyboard.press("ArrowDown");
  await expect(results.nth(1)).toBeChecked();
  await dialog.getByRole("button", { name: "Use This Match" }).click();

  await expect(dialog).toBeHidden();
  await expect(moreOptions).toBeFocused();
  await moreOptions.click();
  await page.getByRole("menuitem", { name: "Reset to Automatic" }).click();
  await moreOptions.click();
  await expect(page.getByRole("menuitem", { name: "Fix Match…" })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: "Reset to Automatic" })).toHaveCount(0);

  expect(writes).toEqual([
    'search album {"title":"Glacier Sessions","artist":"Aurora Pines"}',
    "fix album spotify sp-glacier-deluxe",
    "reset album",
  ]);
});

test("an admin fixes an artist's match and refreshes it", async ({ page }) => {
  const writes = await mockFixMatchApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/music/musician/${AURORA_PINES_ID}`);
  await expect(page.getByRole("heading", { level: 1, name: "Aurora Pines" })).toBeVisible();

  const moreOptions = page.getByRole("button", { name: "More options" });
  await moreOptions.click();
  await page.getByRole("menuitem", { name: "Fix Match…" }).click();
  const dialog = page.getByRole("dialog", { name: "Fix Artist Match" });
  await dialog.getByRole("button", { name: "Search" }).click();
  await expect(dialog.getByText("ambient duo · Group · NO")).toBeVisible();
  await dialog.getByRole("radio").focus();
  await page.keyboard.press("Space");
  await expect(dialog.getByRole("radio")).toBeChecked();
  await dialog.getByRole("button", { name: "Use This Match" }).click();
  await expect(dialog).toBeHidden();

  await moreOptions.click();
  await expect(page.getByRole("menuitem", { name: "Reset to Automatic" })).toBeVisible();
  await page.getByRole("menuitem", { name: "Refresh Metadata" }).click();
  await expect(page.getByText("Refresh started")).toBeVisible();

  expect(writes).toEqual([
    'search artist {"name":"Aurora Pines"}',
    "fix artist musicbrainz mb-aurora",
    "refresh artist",
  ]);
});
