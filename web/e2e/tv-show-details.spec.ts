import { expect, test } from "./e2e-test";
import type { Locator, Page } from "@playwright/test";
import {
  SHOW_ID,
  episode,
  episodeTmdbCandidates,
  seasonEpisodes,
  showDetails,
} from "../src/test/helpers/show-details";
import type { MatchShowEpisodeRequest } from "../src/types/shows";
import {
  expectPageHasNoHorizontalScroll,
  pixelContrast,
  tabTo,
  VIEWPORTS,
  type Rgb,
} from "./e2e-layout";
import { apiResponse, fulfillJSON, gateRoute, nullableInt64, nullableString } from "./e2e-api";
import { apiReply, mockApi } from "./e2e-mock-api";
import { decodePng } from "./visual/png";

// The page's content, seasons and URL state are unit-tested
// (src/test/shows/show-details-route.test.tsx and the show component tests);
// this covers what needs a browser: the layout at real widths and the season
// tabs under a real keyboard.

async function mockShowDetailsApi(page: Page) {
  await mockApi(page, {
    routes: { [`/api/shows/details/${SHOW_ID}`]: showDetails() },
    handle: async ({ route, url, method }) => {
      if (method !== "GET") {
        return false;
      }

      const episodesMatch = url.pathname.match(
        /^\/api\/shows\/(\d+)\/seasons\/(\d+)\/episodes$/,
      );
      if (episodesMatch) {
        // Validate the show id too: a season fixture served for any id would
        // hide an episode URL built against the wrong show.
        if (Number(episodesMatch[1]) !== SHOW_ID) {
          await fulfillJSON(route, { error: true, message: "show not found" }, 404);
          return true;
        }

        await fulfillJSON(route, apiResponse(seasonEpisodes(Number(episodesMatch[2]))));
        return true;
      }

      return false;
    },
  });
}

/**
 * The show page for an admin, whose Fix Match applies the pick to S1 E2: the
 * season and the candidates then come back on the picked episode. Every write
 * is recorded.
 */
async function mockEpisodeMatchApi(page: Page) {
  const FINALE = "The Thaw (Extended)";
  let matched = false;
  const writes: string[] = [];

  await mockApi(page, {
    user: { is_admin: true },
    routes: {
      [`/api/shows/details/${SHOW_ID}`]: showDetails(),
      [`/api/shows/${SHOW_ID}/seasons/1/episodes`]: () => ({
        ...seasonEpisodes(1),
        episodes: [episode(1, 1), episode(1, 2, matched ? { name: FINALE } : {})],
      }),
      "/api/shows/episodes/70102/tmdb-candidates": () => {
        const candidates = episodeTmdbCandidates();
        return {
          ...candidates,
          episode: {
            ...candidates.episode,
            tmdb_id: nullableInt64(matched ? 9001 : 1002),
            tmdb_season_number: nullableInt64(matched ? 0 : 1),
            tmdb_episode_number: nullableInt64(matched ? 1 : 2),
          },
        };
      },
      "PUT /api/shows/episodes/70102/match": ({ route }) => {
        const body = route.request().postDataJSON() as MatchShowEpisodeRequest;
        writes.push(`match S${body.tmdb_season_number} E${body.tmdb_episode_number}`);
        matched = true;
        return apiReply({ error: false, message: "episode matched successfully" });
      },
    },
  });

  return writes;
}

test("an admin fixes an episode's match from the keyboard", async ({ page }) => {
  const writes = await mockEpisodeMatchApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/tv-shows/${SHOW_ID}`);
  await expect(
    page.getByRole("list", { name: /Season 1 episodes, 2 in this library/ }),
  ).toBeVisible();

  const moreActions = page.getByRole("button", { name: "More actions for S1 E2" });
  await moreActions.focus();
  await page.keyboard.press("Enter");
  await page.getByRole("menuitem", { name: "Fix Match…" }).press("Enter");

  const dialog = page.getByRole("dialog", { name: "Fix Episode Match" });
  await expect(dialog.getByRole("heading", { name: "Fix Episode Match" })).toBeFocused();
  await expect(dialog.getByText("Current match: S1 E2 “The Thaw”.")).toBeVisible();
  const results = dialog.getByRole("radio");
  await expect(results).toHaveCount(3);
  await expect(results.nth(1)).toBeChecked();
  await expect(results.nth(1)).toHaveAccessibleDescription("The current match.");

  // Title, then Season, then the picked radio: the order the dialog reads in.
  await page.keyboard.press("Tab");
  await expect(dialog.getByLabel("Title")).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(dialog.getByLabel("Season")).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(results.nth(1)).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(results.nth(2)).toBeChecked();

  await dialog.getByLabel("Season").selectOption("Specials");
  await expect(results).toHaveCount(1);
  await expect(dialog.getByRole("button", { name: "Use This Match" })).toBeDisabled();
  await results.focus();
  await page.keyboard.press("Space");
  await expect(results).toBeChecked();
  await dialog.getByRole("button", { name: "Use This Match" }).focus();
  await page.evaluate(() => {
    const moves: string[] = [];
    document.addEventListener("focusin", event => {
      moves.push((event.target as HTMLElement).textContent.trim());
    });
    Object.assign(window, { focusMoves: moves });
  });
  await page.keyboard.press("Enter");

  await expect(dialog).toBeHidden();
  await expect(moreActions).toBeFocused();
  // The button held focus during the save, so it moved once: to the row's menu.
  const focusMoves = await page.evaluate(
    () => (window as unknown as { focusMoves: string[] }).focusMoves,
  );
  expect(focusMoves).toEqual([""]);
  await expect(page.getByRole("article", { name: /2\.\s*The Thaw \(Extended\)/ })).toBeVisible();
  await expect(page.getByText("S1 E2 now uses “The Thaw (Extended)”.")).toBeVisible();

  // The next opening starts from the new match.
  await moreActions.click();
  await page.getByRole("menuitem", { name: "Fix Match…" }).click();
  await expect(dialog.getByText("Current match: S0 E1 “The Thaw (Extended)”.")).toBeVisible();
  await expect(dialog.getByLabel("Season")).toHaveValue("0");

  expect(writes).toEqual(["match S0 E1"]);
});

test("the episode match dialog fits a phone", async ({ page }) => {
  await mockEpisodeMatchApi(page);
  await page.setViewportSize(VIEWPORTS.phone);
  await page.goto(`/tv-shows/${SHOW_ID}`);

  await page.getByRole("button", { name: "More actions for S1 E2" }).click();
  await page.getByRole("menuitem", { name: "Fix Match…" }).click();
  const dialog = page.getByRole("dialog", { name: "Fix Episode Match" });
  await expect(dialog.getByRole("radio")).toHaveCount(3);
  await dialog.getByLabel("Season").selectOption("All seasons");
  await expect(dialog.getByRole("radio")).toHaveCount(5);

  await expectPageHasNoHorizontalScroll(page);
  const box = await dialog.boundingBox();
  expect(box && box.x >= 0 && box.x + box.width <= VIEWPORTS.phone.width).toBe(true);
  await expect(dialog.getByRole("button", { name: "Use This Match" })).toBeInViewport();
});

/** The pixels from a radio card's left edge inward, along the middle of its label. */
async function cardEdge(page: Page, card: Locator): Promise<Rgb[]> {
  // Taken before the boxes are read: it finishes the dialog's opening zoom
  // and the card's color transition, so boxes and pixels are the settled ones.
  const shot = decodePng(await page.screenshot({ animations: "disabled", scale: "css" }));
  const box = await card.boundingBox();
  const label = await card.locator("label").boundingBox();
  if (!box || !label) throw new Error("the card to measure has no box");
  const y = Math.round(label.y + label.height / 2);
  return Array.from({ length: 8 }, (_, offset): Rgb => {
    const at = (y * shot.width + Math.round(box.x) + offset) * shot.channels;
    return [shot.data[at], shot.data[at + 1], shot.data[at + 2]];
  });
}

// A radio card's pick and its focus are each seen, and told apart
// (design-system §2.2): in forced colors, which replace the border and the
// tint that show the pick, and in both themes, where the shared ring at half
// strength faded into the card.
for (const mode of ["light", "dark", "forced colors"] as const) {
  test(`a match card shows its pick and its focus in ${mode}`, async ({ page }) => {
    const forcedColors = mode === "forced colors";
    await page.emulateMedia({ forcedColors: forcedColors ? "active" : "none" });
    if (!forcedColors) {
      await page.addInitScript(value => localStorage.setItem("igloo-theme", value), mode);
    }
    await mockEpisodeMatchApi(page);
    await page.setViewportSize(VIEWPORTS.desktop);
    await page.goto(`/tv-shows/${SHOW_ID}`);
    await page.getByRole("button", { name: "More actions for S1 E2" }).click();
    await page.getByRole("menuitem", { name: "Fix Match…" }).click();
    const dialog = page.getByRole("dialog", { name: "Fix Episode Match" });
    await expect(dialog.getByRole("heading", { name: "Fix Episode Match" })).toBeFocused();
    const radio = dialog.getByRole("radio").nth(2);
    const card = dialog.locator('[data-slot="radio-card"]').nth(2);
    await expect(radio).not.toBeChecked();

    // One card in its four states, so only the state differs between them.
    const rest = await cardEdge(page, card);
    // Keyboard focus that picks nothing: a key, then a focus from script.
    await page.keyboard.press("Tab");
    await radio.focus();
    const focused = await cardEdge(page, card);
    await page.keyboard.press("Space");
    await expect(radio).toBeChecked();
    const pickedAndFocused = await cardEdge(page, card);
    await radio.blur();
    const picked = await cardEdge(page, card);

    if (forcedColors) {
      // What is drawn over the card's surface, pixel by pixel from its edge.
      const surface = rest[7].join();
      const lines = (edge: Rgb[]) =>
        edge.map(pixel => (pixel.join() === surface ? "." : "#")).join("");
      expect(lines(rest), "the border").toBe("#.......");
      expect(lines(picked), "a frame three times as thick").toBe("###.....");
      expect(lines(focused), "the border, then the outline").toBe("#...##..");
      expect(lines(pickedAndFocused), "the frame, then the outline").toBe("###.##..");
      return;
    }

    // From the card's edge: its 1px border, 2px of its surface, the 3px ring.
    const [BORDER, GAP, RING, SURFACE] = [0, 2, 4, 7];
    for (const [state, edge] of [
      ["at rest", rest],
      ["picked", picked],
    ] as const) {
      expect(edge[RING], `${state}: no ring`).toEqual(edge[SURFACE]);
    }
    for (const [state, edge] of [
      ["focused", focused],
      ["picked and focused", pickedAndFocused],
    ] as const) {
      expect(
        pixelContrast(edge[RING], edge[SURFACE]),
        `${state}: ring ${edge[RING].join()} against the card ${edge[SURFACE].join()}`,
      ).toBeGreaterThanOrEqual(3);
      expect(edge[GAP], `${state}: the card shows between its border and the ring`).toEqual(
        edge[SURFACE],
      );
    }
    // The ring has the pick's color, so the border must still tell the two apart.
    expect(
      pixelContrast(pickedAndFocused[BORDER], focused[BORDER]),
      `a focused card's border, picked ${pickedAndFocused[BORDER].join()} against unpicked ${focused[BORDER].join()}`,
    ).toBeGreaterThanOrEqual(3);
  });
}

test("a click just inside a match card's border picks it", async ({ page }) => {
  await mockEpisodeMatchApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(`/tv-shows/${SHOW_ID}`);
  await page.getByRole("button", { name: "More actions for S1 E2" }).click();
  await page.getByRole("menuitem", { name: "Fix Match…" }).click();
  const dialog = page.getByRole("dialog", { name: "Fix Episode Match" });
  const radio = dialog.getByRole("radio").nth(2);
  await expect(radio).not.toBeChecked();
  // Settles the dialog's opening zoom, so the box read next is the final one.
  await page.screenshot({ animations: "disabled" });
  const box = await dialog.locator('[data-slot="radio-card"]').nth(2).boundingBox();
  if (!box) throw new Error("the card to click has no box");

  // Past the 1px border, in the 2px the focus ring keeps clear of it.
  await page.mouse.click(Math.round(box.x) + 2, box.y + box.height / 2);
  await expect(radio).toBeChecked();

  // What covers those 2px lies behind the card's content, which takes its own clicks.
  await dialog.getByText("S1 E1", { exact: true }).click();
  await expect(dialog.getByRole("radio").nth(0)).toBeChecked();
});

for (const { label, viewport } of [
  { label: "desktop", viewport: VIEWPORTS.desktop },
  { label: "phone", viewport: VIEWPORTS.phone },
]) {
  test(`show details holds its layout at ${label} width`, async ({ page }) => {
    await mockShowDetailsApi(page);

    await page.setViewportSize(viewport);
    await page.goto(`/tv-shows/${SHOW_ID}`);

    await expect(
      page.getByRole("heading", { level: 1, name: /Frost Harbor/ }),
    ).toBeVisible();
    await expect(
      page.getByRole("list", { name: /Season 1 episodes, 2 in this library/ }),
    ).toBeVisible();

    await expectPageHasNoHorizontalScroll(page);
  });
}

// A row takes its form from the list's width. The compact one stacks its
// actions, so an admin's three do not squeeze the text.
for (const { label, viewport, collapsed, compact } of [
  { label: "a phone", viewport: VIEWPORTS.phone, collapsed: false, compact: true },
  { label: "a tablet with the sidebar open", viewport: VIEWPORTS.tablet, collapsed: false, compact: true },
  { label: "a tablet with the sidebar collapsed", viewport: VIEWPORTS.tablet, collapsed: true, compact: false },
  { label: "desktop", viewport: VIEWPORTS.desktop, collapsed: false, compact: false },
]) {
  test(`an admin's episode row is ${compact ? "compact" : "roomy"} on ${label}`, async ({ page }) => {
    await mockApi(page, {
      user: { is_admin: true },
      routes: {
        [`/api/shows/details/${SHOW_ID}`]: showDetails(),
        [`/api/shows/${SHOW_ID}/seasons/1/episodes`]: {
          ...seasonEpisodes(1),
          episodes: [
            episode(1, 1, {
              name: "If You're So Smart, Why Aren't You Rich?",
              overview: nullableString(
                "When a genius game designer is cheated out of his royalties, he returns with riddles.",
              ),
            }),
          ],
        },
      },
    });
    if (collapsed) {
      await page.addInitScript(() => localStorage.setItem("igloo-sidebar", "collapsed"));
    }
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize(viewport);
    await page.goto(`/tv-shows/${SHOW_ID}`);

    const row = page.getByRole("article", { name: /If You're So Smart/ });
    const text = (await row.getByRole("heading", { level: 4 }).boundingBox())!;
    // The phone has about 126 px; 120 leaves room for a scrollbar.
    expect(text.width).toBeGreaterThanOrEqual(120);

    const still = (await row.locator("img").boundingBox())!;
    expect(Math.abs(still.height - (still.width * 9) / 16)).toBeLessThanOrEqual(1);

    const play = (await row.getByRole("link", { name: /^Play S1 E1/ }).boundingBox())!;
    const more = (await row.getByRole("button", { name: "More actions for S1 E1" }).boundingBox())!;
    expect(play.width).toBeGreaterThanOrEqual(40);
    expect(play.height).toBeGreaterThanOrEqual(40);
    if (compact) {
      expect(more.y).toBeGreaterThanOrEqual(play.y + play.height);
    } else {
      expect(more.x).toBeGreaterThanOrEqual(play.x + play.width);
      expect(more.y).toBeCloseTo(play.y, 0);
    }
    await expectPageHasNoHorizontalScroll(page);
  });
}

test("season tabs are reachable and operable from the keyboard", async ({
  page,
}) => {
  await mockShowDetailsApi(page);

  await page.goto(`/tv-shows/${SHOW_ID}`);

  const season1 = page.getByRole("tab", { name: "Season 1" });
  const season2 = page.getByRole("tab", { name: "Season 2" });
  await expect(season1).toBeVisible();

  // Use the skip links to reach seasons without focusing library or playback
  // links, whose preload requests this details mock does not serve.
  await page.keyboard.press("Tab");
  await expect(page.getByRole("link", { name: "Skip to page content" })).toBeFocused();
  await page.keyboard.press("Enter");
  await tabTo(page, page.getByRole("link", { name: "Skip to seasons" }));
  await page.keyboard.press("Enter");

  // Only the selected tab is in the Tab order (roving tabindex).
  await tabTo(page, season1);

  // Radix tabs move selection with the arrow keys.
  await page.keyboard.press("ArrowRight");
  await expect(season2).toBeFocused();
  await expect(season2).toHaveAttribute("aria-selected", "true");
  await expect(page).toHaveURL(new RegExp(`/tv-shows/${SHOW_ID}\\?season=2$`));

  // The episode list is the tabpanel the selected tab controls.
  const panel = page.getByRole("tabpanel");
  await expect(
    panel.getByRole("list", { name: /Season 2 episodes, 1 in this library/ }),
  ).toBeVisible();
  await expect(season2).toHaveAttribute(
    "aria-controls",
    (await panel.getAttribute("id")) ?? "",
  );
});

test("a season switch keeps the page while that season's episodes load", async ({
  page,
}) => {
  await mockShowDetailsApi(page);

  // The page's entrance slide would move the tab strip on its own; without it
  // positions are final as soon as they render.
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto(`/tv-shows/${SHOW_ID}`);
  await expect(
    page.getByRole("list", { name: /Season 1 episodes/ }),
  ).toBeVisible();

  // The hero's Play button reads the selected season, so its row must hold
  // its height while the new season loads: the tab strip below must not move.
  const season2Tab = page.getByRole("tab", { name: "Season 2" });
  const tabTop = async () => (await season2Tab.boundingBox())?.y ?? Number.NaN;
  const settledTop = await tabTop();

  const season2Episodes = await gateRoute(
    page,
    new RegExp(`/api/shows/${SHOW_ID}/seasons/2/episodes$`),
  );
  await season2Tab.click();

  // The loader does not hold the switch: the tab and URL move at once and the
  // episode list shows its own loading state under the unchanged hero.
  await expect(page.getByRole("tab", { name: "Season 2" })).toHaveAttribute(
    "aria-selected",
    "true",
  );
  await expect(page.getByRole("status", { name: "Loading episodes" })).toBeVisible();
  await expect(
    page.getByRole("heading", { level: 1, name: /Frost Harbor/ }),
  ).toBeVisible();
  await expect.poll(tabTop).toBeCloseTo(settledTop, 0);

  season2Episodes.release();
  await expect(
    page.getByRole("list", { name: /Season 2 episodes, 1 in this library/ }),
  ).toBeVisible();
  // Episode rows carry their own Play links; the hero's comes first.
  await expect(page.getByRole("link", { name: /^(Play|Resume) S2/ }).first()).toBeVisible();
  await expect.poll(tabTop).toBeCloseTo(settledTop, 0);
});
