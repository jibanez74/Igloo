import { expect, test } from "./e2e-test";
import type { Locator, Page } from "@playwright/test";

import type { AdminUserType } from "../src/types/user";
import type {
  DevicePlaybackPreferences,
  TrailerPreferencesData,
} from "../src/types/playback";
import type {
  PlaybackSettingsResponseType,
  PlaybackSettingsType,
  UpdatePlaybackSettingsRequest,
} from "../src/types/settings";
import { PLAYBACK_PREFERENCES_STORAGE_PREFIX } from "../src/lib/playback-preferences";
import { fulfillJSON, getApiData, putApiData } from "./e2e-api";
import { loginPageViaApi, logoutViaApi } from "./e2e-auth";
import { expectedRefusalRules } from "./e2e-browser-issues";
import { isRealInstance, requireRealInstance } from "./e2e-env";
import { expectPageHasNoHorizontalScroll, VIEWPORTS } from "./e2e-layout";
import { createUser, deleteUser } from "./e2e-users";

async function readDevicePreferences(page: Page) {
  return page.evaluate(prefix => {
    const key = Object.keys(localStorage).find(name =>
      name.startsWith(prefix),
    );
    return key
      ? (JSON.parse(localStorage.getItem(key) ?? "null") as
          | DevicePlaybackPreferences
          | null)
      : null;
  }, PLAYBACK_PREFERENCES_STORAGE_PREFIX);
}

const DOWNLOAD_SPEED_VALIDATION_MESSAGE =
  /Download speed must be between 0 and 10000 Mbps\./;

async function fetchPlaybackSettings(page: Page) {
  const data = await getApiData<PlaybackSettingsResponseType>(
    page.context().request,
    "/api/settings/playback",
  );
  return data.settings;
}

function restorePlaybackSettings(page: Page, settings: PlaybackSettingsType) {
  return putApiData(page.context().request, "/api/settings/playback", {
    server_upload_mbps: settings.server_upload_mbps,
    hardware_acceleration_device: settings.hardware_acceleration_device,
  } satisfies UpdatePlaybackSettingsRequest);
}

const TRAILER_PREFERENCES_PATH = "/api/user/preferences/trailers";

function fetchTrailerPreferences(page: Page) {
  return getApiData<TrailerPreferencesData>(
    page.context().request,
    TRAILER_PREFERENCES_PATH,
  );
}

type RegularUser = AdminUserType & { password: string };

/** A disposable non-admin account, created through the page's admin session. */
async function createRegularUser(page: Page): Promise<RegularUser> {
  const stamp = Date.now();
  const password = `PlaybackPass${stamp}!`;
  const user = await createUser(page.context().request, {
    name: `Playback Settings User ${stamp}`,
    email: `playback-settings-${stamp}@example.com`,
    password,
  });
  return { ...user, password };
}

async function signBackInAsAdmin(page: Page, user: RegularUser | null) {
  await logoutViaApi(page.context().request);
  await loginPageViaApi(page);
  if (user) {
    await deleteUser(page.context().request, user.id);
  }
}

async function expectTabMovesFocus(page: Page, next: Locator) {
  await page.keyboard.press("Tab");
  await expect(next).toBeFocused();
}

test.describe("Playback settings", () => {
  test("saves server playback settings and applies device preferences instantly", async ({
    page,
  }) => {
    await loginPageViaApi(page);
    const baselineSettings = await fetchPlaybackSettings(page);

    try {
      await page.goto("/settings/playback");
      await expect(
        page.getByRole("heading", { name: "Streaming & bandwidth" }),
      ).toBeVisible();
      await expect(
        page.getByRole("heading", { name: "Stream defaults" }),
      ).toBeVisible();
      await expect(
        page.getByRole("combobox", { name: "Hardware acceleration" }),
      ).toBeVisible();
      await expect(page.getByRole("tab", { name: "Playback" })).toBeVisible();

      const downloadInput = page.getByRole("spinbutton", {
        name: "Download speed (Mbps)",
      });
      const serverInput = page.getByRole("spinbutton", {
        name: "Server upload bandwidth (Mbps)",
      });

      await expect(downloadInput).toBeVisible();
      await expect(serverInput).toBeVisible();
      await expect(downloadInput).toHaveAccessibleDescription(/Leave blank/);
      await expect(serverInput).toHaveAccessibleDescription(/Leave blank/);

      await downloadInput.focus();
      await expect(downloadInput).toBeFocused();
      await expectTabMovesFocus(
        page,
        page.getByRole("combobox", { name: "Profile" }),
      );
      await expectTabMovesFocus(
        page,
        page.getByRole("combobox", { name: "Audio language" }),
      );
      await expectTabMovesFocus(
        page,
        page.getByRole("combobox", { name: "Subtitle language" }),
      );
      // The account-scoped trailer card sits between the device cards and
      // the admin Server card.
      await expectTabMovesFocus(
        page,
        page.getByRole("switch", { name: "Play trailers before movies" }),
      );
      await expectTabMovesFocus(
        page,
        page.getByRole("combobox", { name: "Number of trailers" }),
      );
      await expectTabMovesFocus(
        page,
        page.getByRole("combobox", { name: "Trailer source" }),
      );
      await expectTabMovesFocus(page, serverInput);
      await expectTabMovesFocus(
        page,
        page.getByRole("combobox", { name: "Hardware acceleration" }),
      );
      // Nothing to save or reset yet, so both are disabled and Tab skips them.
      await expect(page.getByRole("button", { name: "Reset" })).toBeDisabled();
      await expect(
        page.getByRole("button", { name: "Save settings" }),
      ).toBeDisabled();

      await downloadInput.fill("100");
      await serverInput.fill("5");
      await page.getByRole("combobox", { name: "Hardware acceleration" }).focus();
      await expectTabMovesFocus(page, page.getByRole("button", { name: "Reset" }));
      await expectTabMovesFocus(
        page,
        page.getByRole("button", { name: "Save settings" }),
      );
      // The recommendation tracks the download speed immediately; the server
      // cap only counts once it is actually saved, below.
      await expect(page.getByText("Recommended: 2160p · 16 Mbps")).toBeVisible();

      await page
        .getByRole("combobox", { name: "Hardware acceleration" })
        .click();
      await page.getByRole("option", { name: "NVIDIA NVENC" }).click();

      await page.setViewportSize({ width: 360, height: 800 });
      await expect(page.getByRole("button", { name: "Reset" })).toBeVisible();
      await expect(
        page.getByRole("button", { name: "Save settings" }),
      ).toBeVisible();
      await expectPageHasNoHorizontalScroll(page);
      await page.setViewportSize(VIEWPORTS.desktop);

      const putResponsePromise = page.waitForResponse(response => {
        const url = new URL(response.url());
        return (
          url.pathname === "/api/settings/playback" &&
          response.request().method() === "PUT"
        );
      });
      await page.getByRole("button", { name: "Save settings" }).click();

      const putResponse = await putResponsePromise;
      expect(putResponse.status()).toBe(200);
      // Only server-owned fields travel over the wire now.
      const putBody =
        putResponse.request().postDataJSON() as UpdatePlaybackSettingsRequest;
      expect(putBody).toMatchObject({
        server_upload_mbps: 5,
        hardware_acceleration_device: "nvidia",
      });
      expect(putBody).not.toHaveProperty("download_mbps");

      await expect(page.getByText("Playback settings saved")).toBeVisible();
      // Save disabled itself while it held focus. A real browser then drops
      // focus on the page body unless the bar hands it on (jsdom keeps it on
      // the disabled button, so only this run can see the loss).
      await expect(page.getByText("No unsaved changes")).toBeFocused();
      const savedSettings = await fetchPlaybackSettings(page);
      expect(savedSettings.server_upload_mbps).toBe(5);
      expect(savedSettings.hardware_acceleration_device).toBe("nvidia");

      // Saved, the server cap now clamps this device's recommendation.
      await expect(page.getByText("Recommended: 1080p · 4 Mbps")).toBeVisible();

      // The device half never touched the API; it is in local storage and
      // survives a reload.
      await page
        .getByRole("combobox", { name: "Subtitle language" })
        .click();
      await page.getByRole("option", { name: "Always off" }).click();

      await expect
        .poll(async () => (await readDevicePreferences(page))?.downloadMbps)
        .toBe(100);
      await expect
        .poll(
          async () =>
            (await readDevicePreferences(page))?.preferredSubtitleLanguage,
        )
        .toBe("off");

      await page.reload();
      await expect(downloadInput).toHaveValue("100");
      await expect(
        page.getByRole("combobox", { name: "Subtitle language" }),
      ).toHaveText("Always off");
    } finally {
      // Only a real instance keeps what the test saved; the mock resets before
      // each test, and a restore failing here would hide the test's own error.
      if (isRealInstance) await restorePlaybackSettings(page, baselineSettings);
    }
  });

  test("saves trailer pre-roll preferences to the account as they change", async ({
    page,
  }) => {
    let regularUser: RegularUser | null = null;

    await loginPageViaApi(page);

    try {
      // A fresh account, so the defaults hold however a real instance's
      // admin has set its own trailers, and nothing is left on it.
      regularUser = await createRegularUser(page);
      await logoutViaApi(page.context().request);
      await loginPageViaApi(page, regularUser);
      const baseline = await fetchTrailerPreferences(page);
      expect(baseline.enabled).toBe(false);

      await page.goto("/settings/playback");
      await expect(
        page.getByRole("heading", { name: "Trailers before movies" }),
      ).toBeVisible();
      await expect(page.getByText(/Saved to your account, so it follows/)).toBeVisible();

      const toggle = page.getByRole("switch", { name: "Play trailers before movies" });
      await expect(toggle).toHaveAttribute("aria-checked", "false");
      await toggle.click();
      await expect(toggle).toHaveAttribute("aria-checked", "true");
      await expect(
        page.getByText("Trailers before movies turned on. Saved to your account."),
      ).toBeVisible();
      // The switch is not disabled while it saves: that dropped focus in
      // Chromium on every toggle.
      await expect(toggle).toBeFocused();

      // Nor are the selects: each list hands focus back to its trigger.
      const count = page.getByRole("combobox", { name: "Number of trailers" });
      await count.click();
      await page.getByRole("option", { name: "3 trailers" }).click();
      await expect(
        page.getByText("Trailer count set to 3. Saved to your account."),
      ).toBeVisible();
      await expect(count).toBeFocused();

      const source = page.getByRole("combobox", { name: "Trailer source" });
      await source.click();
      await page.getByRole("option", { name: "In theaters" }).click();
      await expect(
        page.getByText("Trailer source set to In theaters. Saved to your account."),
      ).toBeVisible();
      await expect(source).toBeFocused();

      await expect.poll(() => fetchTrailerPreferences(page)).toEqual({
        enabled: true,
        count: 3,
        source: "theaters",
      });

      // The account holds the values, so a reload shows them again.
      await page.reload();
      await expect(
        page.getByRole("switch", { name: "Play trailers before movies" }),
      ).toHaveAttribute("aria-checked", "true");
      await expect(
        page.getByRole("combobox", { name: "Number of trailers" }),
      ).toHaveText("3 trailers");
      await expect(
        page.getByRole("combobox", { name: "Trailer source" }),
      ).toHaveText("In theaters");
    } finally {
      await signBackInAsAdmin(page, regularUser);
    }
  });

  test("keeps the server form's edits when the server refuses them", async ({
    page,
    browserIssues,
  }) => {
    browserIssues.ignore(
      expectedRefusalRules({ method: "PUT", path: "/api/settings/playback", status: 400 }),
    );
    await loginPageViaApi(page);
    const baselineSettings = await fetchPlaybackSettings(page);
    // The form blocks every value the server's own checks refuse, so the
    // refusal is stubbed; nothing reaches a real instance either.
    await page.route("**/api/settings/playback", async route => {
      if (route.request().method() !== "PUT") {
        await route.fallback();
        return;
      }
      await fulfillJSON(
        route,
        { error: true, message: "invalid hardware acceleration device" },
        400,
      );
    });

    await page.goto("/settings/playback");
    const serverInput = page.getByRole("spinbutton", {
      name: "Server upload bandwidth (Mbps)",
    });
    await serverInput.fill("5");
    await page.getByRole("combobox", { name: "Hardware acceleration" }).click();
    await page.getByRole("option", { name: "NVIDIA NVENC" }).click();
    const save = page.getByRole("button", { name: "Save settings" });
    await save.click();

    await expect(page.getByText("Failed to save playback settings")).toBeVisible();
    await expect(page.getByText("invalid hardware acceleration device")).toBeVisible();
    // Still dirty, so it can be corrected and saved again.
    await expect(serverInput).toHaveValue("5");
    await expect(
      page.getByRole("combobox", { name: "Hardware acceleration" }),
    ).toHaveText("NVIDIA NVENC");
    await expect(save).toBeEnabled();
    await expect(page.getByText("No unsaved changes")).toHaveCount(0);
    expect(await fetchPlaybackSettings(page)).toEqual(baselineSettings);
  });

  test("rejects an out-of-range download speed without storing it", async ({
    page,
  }) => {
    let playbackPutCount = 0;

    page.on("request", request => {
      const url = new URL(request.url());
      if (
        url.pathname === "/api/settings/playback" &&
        request.method() === "PUT"
      ) {
        playbackPutCount += 1;
      }
    });

    await loginPageViaApi(page);

    await page.goto("/settings/playback");
    const downloadInput = page.getByRole("spinbutton", {
      name: "Download speed (Mbps)",
    });
    const validationStatus = page.getByText(DOWNLOAD_SPEED_VALIDATION_MESSAGE);

    await downloadInput.fill("0");
    await expect(validationStatus).toBeVisible();
    await expect(downloadInput).toHaveAttribute("aria-invalid", "true");
    await expect(downloadInput).toHaveAccessibleDescription(
      DOWNLOAD_SPEED_VALIDATION_MESSAGE,
    );
    // Device preferences never hit the API, and an invalid value is not stored.
    expect(playbackPutCount).toBe(0);
    expect((await readDevicePreferences(page))?.downloadMbps ?? null).toBeNull();

    await downloadInput.fill("5");
    await expect(validationStatus).toHaveCount(0);
    await expect(downloadInput).not.toHaveAttribute("aria-invalid", "true");
    await expect
      .poll(async () => (await readDevicePreferences(page))?.downloadMbps)
      .toBe(5);

    // The upper bound is enforced too, and the last valid value stays stored.
    await downloadInput.fill("10001");
    await expect(validationStatus).toBeVisible();
    await expect(downloadInput).toHaveAttribute("aria-invalid", "true");
    expect((await readDevicePreferences(page))?.downloadMbps).toBe(5);
    expect(playbackPutCount).toBe(0);
  });

  // Regression for the cross-tab clobbering in docs/ls-review.md: each tab
  // caches its own snapshot, so a merge against a stale one used to write the
  // other tab's field away.
  test("keeps preferences set in another tab", async ({ page, context, browserIssues }) => {
    await loginPageViaApi(page);

    const second = await context.newPage();
    browserIssues.track(second);
    // Tab two never hears tab one's `storage` event, as when its write comes
    // before the event is delivered: only a merge against storage itself,
    // not tab two's cached snapshot, keeps tab one's field.
    await second.addInitScript(() => {
      window.addEventListener("storage", event => event.stopImmediatePropagation(), true);
    });

    try {
      await page.goto("/settings/playback");
      await expect(
        page.getByRole("heading", { name: "Streaming & bandwidth" }),
      ).toBeVisible();

      await second.goto("/settings/playback");
      await expect(
        second.getByRole("heading", { name: "Stream defaults" }),
      ).toBeVisible();

      // Tab one sets the audio language.
      await page.getByRole("combobox", { name: "Audio language" }).click();
      await page.getByRole("option", { name: "English", exact: true }).click();
      await expect
        .poll(async () => (await readDevicePreferences(page))?.preferredAudioLanguage)
        .toBe("en");

      // Tab two, holding a snapshot from before that write, sets a different field.
      await second.getByRole("spinbutton", { name: "Download speed (Mbps)" }).fill("30");
      await expect
        .poll(async () => (await readDevicePreferences(second))?.downloadMbps)
        .toBe(30);

      // Both survive, and tab two shows the language tab one chose.
      const stored = await readDevicePreferences(second);
      expect(stored?.preferredAudioLanguage).toBe("en");
      expect(stored?.downloadMbps).toBe(30);
      await expect(
        second.getByRole("combobox", { name: "Audio language" }),
      ).toHaveText("English");
    } finally {
      await second.close();
    }
  });

  test("gives regular users device-only settings with no save bar", async ({
    page,
  }) => {
    let regularUser: RegularUser | null = null;
    let playbackPutSent = false;

    page.on("request", request => {
      const url = new URL(request.url());
      if (
        url.pathname === "/api/settings/playback" &&
        request.method() === "PUT"
      ) {
        playbackPutSent = true;
      }
    });

    await loginPageViaApi(page);

    try {
      regularUser = await createRegularUser(page);
      await logoutViaApi(page.context().request);
      await loginPageViaApi(page, regularUser);

      await page.goto("/settings/playback");
      await expect(page.getByRole("tab", { name: "Playback" })).toBeVisible();
      await expect(
        page.getByRole("spinbutton", {
          name: "Server upload bandwidth (Mbps)",
        }),
      ).toHaveCount(0);
      await expect(
        page.getByRole("combobox", { name: "Hardware acceleration" }),
      ).toHaveCount(0);
      await expect(
        page.getByText(
          "Set by the server administrator. Affects your recommendation",
        ),
      ).toBeVisible();

      // Nothing on this tab writes to the server for a regular user.
      await expect(
        page.getByRole("button", { name: "Save settings" }),
      ).toHaveCount(0);
      await expect(page.getByRole("button", { name: "Reset" })).toHaveCount(0);

      await page
        .getByRole("spinbutton", { name: "Download speed (Mbps)" })
        .fill("30");

      await expect
        .poll(async () => (await readDevicePreferences(page))?.downloadMbps)
        .toBe(30);
      expect(playbackPutSent).toBe(false);
    } finally {
      await signBackInAsAdmin(page, regularUser);
    }
  });

  test("rejects a regular user's direct write to the server settings", async ({
    page,
  }) => {
    requireRealInstance("the mock server's admin check is not the one under test");
    let regularUser: RegularUser | null = null;

    await loginPageViaApi(page);

    try {
      regularUser = await createRegularUser(page);
      await logoutViaApi(page.context().request);
      await loginPageViaApi(page, regularUser);

      // RequireAdmin rejects a direct PUT regardless of which field it carries.
      for (const data of [
        { server_upload_mbps: 9 },
        { hardware_acceleration_device: "nvidia" as const },
      ] satisfies UpdatePlaybackSettingsRequest[]) {
        const forbidden = await page.context().request.put(
          "/api/settings/playback",
          { data, failOnStatusCode: false },
        );
        expect(forbidden.status()).toBe(403);
      }
    } finally {
      await signBackInAsAdmin(page, regularUser);
    }
  });
});
