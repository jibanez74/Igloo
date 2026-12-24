import { expect, test } from "../e2e-test";
import type { Page } from "@playwright/test";
import { loginPageViaApi } from "../e2e-auth";
import { failedRequests, signedOutIssueRules } from "../e2e-browser-issues";
import { VIEWPORTS } from "../e2e-layout";
import { MOCK_SHOW_ID } from "../fixtures/shows";
import { expectScreenshot, settle, THEMES, useTheme } from "./visual-helpers";

// Whole pages on the mock API server (mock-api-server.ts). The gallery proves
// a primitive did not move; these prove the pages built from primitives did
// not either, shell included.

// The mock server stamps some rows with the time it started.
const FROZEN_NOW = new Date("2026-01-15T12:00:00Z");

async function openPage(page: Page, path: string) {
  await page.clock.setFixedTime(FROZEN_NOW);
  await page.goto(path);
  await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
  await settle(page);
}

for (const theme of THEMES) {
  test.describe(`pages, ${theme}`, () => {
    test.beforeEach(async ({ page }) => {
      await useTheme(page, theme);
    });

    test("login", async ({ page, browserIssues }) => {
      browserIssues.ignore(signedOutIssueRules);
      await openPage(page, "/login");
      await expectScreenshot(page, `login-${theme}.png`);
    });

    test.describe("signed in", () => {
      test.beforeEach(async ({ page }) => {
        await loginPageViaApi(page);
      });

      test("movie library", async ({ page }) => {
        await openPage(page, "/movies");
        await expectScreenshot(page, `movies-${theme}.png`);
      });

      test("movie genres, with one selected", async ({ page }) => {
        await openPage(page, "/movies?tab=genres");
        await expect(page.getByRole("list", { name: "Movie genres" })).toBeVisible();

        // Pressed, a tile's band turns primary and the genre's movies load
        // beneath. The pointer leaves the tile so the shot has no hover state.
        const drama = page.getByRole("button", { name: "Drama 3 movies" });
        await drama.click();
        await expect(drama).toHaveAttribute("aria-pressed", "true");
        await expect(
          page.getByRole("button", { name: "Clear genre filter" }),
        ).toBeVisible();
        await page.mouse.move(0, 0);
        await settle(page);
        await expectScreenshot(page, `movies-genres-${theme}.png`);
      });

      test("movie playlists", async ({ page }) => {
        await openPage(page, "/movies?tab=playlists");
        await expect(page.getByText("3 playlists")).toBeVisible();
        await expectScreenshot(page, `movies-playlists-${theme}.png`);
      });

      test("movie library on a phone, with the navigation sheet", async ({
        page,
      }) => {
        await page.setViewportSize(VIEWPORTS.phone);
        await openPage(page, "/movies");
        await expectScreenshot(page, `movies-phone-${theme}.png`);

        await page.getByRole("button", { name: "Open navigation" }).click();
        await expect(
          page.getByRole("navigation", { name: "Main navigation" }),
        ).toBeVisible();
        await expectScreenshot(page, `nav-sheet-phone-${theme}.png`);
      });

      // The card every failed load ends at, with the one cause it names.
      test("load error card on a phone, offline", async ({
        page,
        context,
        browserIssues,
      }) => {
        let offline = false;
        browserIssues.ignore(
          failedRequests("net::ERR_INTERNET_DISCONNECTED", () => offline),
        );
        await page.setViewportSize(VIEWPORTS.phone);
        await openPage(page, "/movies");

        offline = true;
        await context.setOffline(true);
        await page.getByRole("button", { name: "Open navigation" }).click();
        await page.getByRole("link", { name: "TV Shows", exact: true }).click();
        await expect(page.getByRole("alert")).toHaveText(
          "Couldn’t load Igloo. You’re offline.",
        );
        await expect(page.getByRole("dialog")).toHaveCount(0);
        await expectScreenshot(page, `load-error-offline-phone-${theme}.png`);
      });

      test("TV show, with an episode's Fix Match dialog", async ({ page }) => {
        await openPage(page, `/tv-shows/${MOCK_SHOW_ID}`);
        await expect(
          page.getByRole("list", { name: /Season 1 episodes/ }),
        ).toBeVisible();
        await settle(page);
        await expectScreenshot(page, `show-details-${theme}.png`, {
          fullPage: true,
        });

        await page.getByRole("button", { name: "More actions for S1 E3" }).click();
        await page.getByRole("menuitem", { name: "Fix Match…" }).click();
        const dialog = page.getByRole("dialog", { name: "Fix Episode Match" });
        await expect(dialog.getByRole("radio")).toHaveCount(3);
        await expectScreenshot(page, `show-details-fix-match-${theme}.png`);
      });

      test("general settings", async ({ page }) => {
        await openPage(page, "/settings");
        await expectScreenshot(page, `settings-general-${theme}.png`, {
          fullPage: true,
        });
      });

      test("playback settings, with a select open", async ({ page }) => {
        await openPage(page, "/settings/playback");
        await expectScreenshot(page, `settings-playback-${theme}.png`, {
          fullPage: true,
        });

        await page.getByRole("combobox", { name: "Profile" }).click();
        await expect(page.getByRole("listbox")).toBeVisible();
        await expectScreenshot(page, `settings-playback-select-${theme}.png`);
      });

      test("account settings", async ({ page }) => {
        await openPage(page, "/settings/account");
        await expect(
          page.getByRole("heading", { name: "Profile information" }),
        ).toBeVisible();
        await expectScreenshot(page, `settings-account-${theme}.png`, {
          fullPage: true,
        });
      });

      test("library settings", async ({ page }) => {
        await openPage(page, "/settings/libraries");
        await expect(
          page.getByRole("heading", { name: "Library management" }),
        ).toBeVisible();
        await expectScreenshot(page, `settings-libraries-${theme}.png`, {
          fullPage: true,
        });
      });

      test("users settings, with the Add user dialog", async ({ page }) => {
        await openPage(page, "/settings/users");
        await expectScreenshot(page, `settings-users-${theme}.png`);

        await page.getByRole("button", { name: "Add user" }).click();
        await expect(page.getByRole("dialog", { name: "Add user" })).toBeVisible();
        await expectScreenshot(page, `settings-users-dialog-${theme}.png`);
      });
    });
  });
}
