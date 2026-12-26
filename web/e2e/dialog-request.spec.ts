import type { Locator, Page } from "@playwright/test";
import { expect, test } from "./e2e-test";
import { apiReply, mockApi } from "./e2e-mock-api";
import { GLACIER_SESSIONS_ID, glacierSessions } from "./fixtures/music";
import { authUserData } from "../src/test/helpers/fixtures";

// What a dialog does while its request runs (docs/design-system.md §1.6). The
// focus half needs a real browser: jsdom leaves focus on a disabled button.

const ALBUM = `/api/music/albums/${GLACIER_SESSIONS_ID}`;

type DialogCase = {
  name: string;
  path: string;
  /** What it sends, held until the test answers it. */
  request: string;
  open: (page: Page) => Promise<Locator>;
  submit: string;
  submitting: string;
};

async function openAlbumMenuItem(page: Page, item: string) {
  await page.getByRole("button", { name: "More options" }).click();
  await page.getByRole("menuitem", { name: item }).click();
}

const DIALOGS: DialogCase[] = [
  {
    name: "a confirmation",
    path: `/music/album/${GLACIER_SESSIONS_ID}`,
    request: `DELETE ${ALBUM}`,
    open: async page => {
      await openAlbumMenuItem(page, "Delete Album");
      return page.getByRole("alertdialog", { name: "Delete Album" });
    },
    submit: "Delete Album",
    submitting: "Deleting...",
  },
  {
    name: "a picker",
    path: `/music/album/${GLACIER_SESSIONS_ID}`,
    request: `POST ${ALBUM}/match`,
    open: async page => {
      await openAlbumMenuItem(page, "Fix Match…");
      const dialog = page.getByRole("dialog", { name: "Fix Album Match" });
      await dialog.getByRole("button", { name: "Search" }).click();
      await dialog.getByRole("radio").first().press("Space");
      return dialog;
    },
    submit: "Use This Match",
    submitting: "Saving match...",
  },
  {
    name: "a form",
    path: "/settings/users",
    request: "POST /api/admin/users",
    open: async page => {
      await page.getByRole("button", { name: "Add user" }).click();
      const dialog = page.getByRole("dialog", { name: "Add user" });
      await dialog.getByRole("textbox", { name: "Name", exact: true }).fill("Iris Vale");
      await dialog.getByRole("textbox", { name: "Email" }).fill("iris@example.com");
      await dialog.getByRole("textbox", { name: "Password" }).fill("long enough password");
      return dialog;
    },
    submit: "Create user",
    submitting: "Creating...",
  },
];

async function mockHeldRequest(page: Page, request: string) {
  let sent = 0;
  let refuse = () => {};
  const answered = new Promise<void>(resolve => { refuse = resolve; });
  await mockApi(page, {
    user: { is_admin: true },
    routes: {
      [`/api/music/albums/details/${GLACIER_SESSIONS_ID}`]: glacierSessions,
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
      "/api/admin/users": { users: [authUserData({ is_admin: true })] },
      [`POST ${ALBUM}/match/search`]: {
        results: [
          {
            provider: "musicbrainz",
            provider_id: "group-glacier",
            provider_url: "https://musicbrainz.org/release-group/group-glacier",
            title: "Glacier Sessions",
            artist_names: ["Aurora Pines"],
            release_date: "2026-02-14",
            album_type: "album",
            cover_url: "",
            already_in_library: false,
          },
        ],
      },
      [request]: async () => {
        sent += 1;
        await answered;
        return apiReply({ error: true, message: "not now" });
      },
    },
  });
  return { refuse: () => refuse(), sent: () => sent };
}

for (const dialogCase of DIALOGS) {
  test(`${dialogCase.name} keeps the reader's place while its request runs`, async ({ page }) => {
    const held = await mockHeldRequest(page, dialogCase.request);
    await page.goto(dialogCase.path);
    const dialog = await dialogCase.open(page);

    await dialog.getByRole("button", { name: dialogCase.submit }).press("Enter");
    const button = dialog.getByRole("button", { name: dialogCase.submitting });
    await expect(button).toBeFocused();
    await expect(button).toHaveAttribute("aria-disabled", "true");
    await expect(dialog.getByRole("status").filter({ hasText: dialogCase.submitting })).toHaveCount(1);

    // Pressed again, dismissed, clicked outside: one request, one dialog.
    await page.keyboard.press("Enter");
    await page.keyboard.press("Escape");
    await expect(button).toBeFocused();
    await page.mouse.click(5, 5);
    await expect(dialog).toBeVisible();
    // Tab goes on from here and stays in the dialog.
    await page.keyboard.press("Tab");
    await expect(dialog.locator(":focus")).toHaveCount(1);
    await button.focus();
    expect(held.sent()).toBe(1);

    held.refuse();
    await expect(dialog.getByRole("button", { name: dialogCase.submit })).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(dialog).toBeHidden();
  });
}

test("Enter in a field sends its dialog once and stays in the field", async ({ page }) => {
  const form = DIALOGS[2];
  const held = await mockHeldRequest(page, form.request);
  await page.goto(form.path);
  const dialog = await form.open(page);
  const password = dialog.getByRole("textbox", { name: "Password" });

  await password.press("Enter");
  await expect(dialog.getByRole("button", { name: form.submitting })).toBeVisible();
  await password.press("Enter");
  await password.press("x");
  await expect(password).toBeFocused();
  await expect(password).toHaveValue("long enough password");
  expect(held.sent()).toBe(1);

  held.refuse();
  await expect(dialog.getByRole("alert")).toBeVisible();
  await expect(password).toBeFocused();
});
