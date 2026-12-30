import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import { personProfile, personTitle } from "../src/test/helpers/people";
import { seasonEpisodes, showDetails } from "../src/test/helpers/show-details";
import { playbackSettings } from "../src/test/helpers/fixtures";
import { pagedList, nullableFloat64, nullableInt64, nullableString } from "./e2e-api";
import { mockApi } from "./e2e-mock-api";
import { expectPageHasNoHorizontalScroll, tabTo, VIEWPORTS } from "./e2e-layout";
import type { PersonData } from "../src/types/people";
import type { LibraryMovieDetailsResponse } from "../src/types/movies";

const movie: LibraryMovieDetailsResponse = {
  movie: { id: 711, title: "Library Movie", adult: false, tmdb_id: nullableInt64(10), imdb_id: nullableString(), poster_path: nullableString(), backdrop_path: nullableString(), language: nullableString("en"), year: nullableInt64(2024), release_date: nullableString("2024-01-01"), overview: nullableString("Movie overview."), tag_line: nullableString(), certification: nullableString(), critic_rating: nullableFloat64(), audience_rating: nullableFloat64(), revenue: nullableFloat64(), budget: nullableFloat64(), run_time: nullableInt64(100), duration: nullableFloat64(6000) },
  cast: [{ id: 1, tmdb_id: 9001, character: "Hero", cast_order: 0, artist_name: "Alex Vega", artist_profile: nullableString() }],
  crew: [], genres: [], production_companies: [], extra_videos: [],
};

async function mockPeople(page: Page, profile: PersonData | (() => PersonData) = personProfile()) {
  return mockApi(page, { routes: {
    "/api/movies/stats": { total_movies: 0 },
    "/api/movies/library": ({ url }) => pagedList(url, "movies", [], { total: 0, perPage: 24 }),
    "/api/shows/stats": { total_shows: 0, total_seasons: 0, total_episodes: 0 },
    "/api/shows/library": ({ url }) => pagedList(url, "shows", [], { total: 0, perPage: 24 }),
    "/api/music/stats": { total_albums: 0, total_tracks: 0, total_musicians: 0, total_duration: 0 },
    "/api/music/albums": ({ url }) => pagedList(url, "albums", [], { total: 0, perPage: 24 }),
    "/api/people/9001": () => (typeof profile === "function" ? profile() : profile),
    "/api/shows/details/401": showDetails(),
    "/api/shows/401/seasons/1/episodes": seasonEpisodes(1),
    "/api/shows/401/seasons/2/episodes": seasonEpisodes(2),
    "/api/movies/details/711": movie,
    "/api/movies/711/technical-details": { movie: { file_name: "movie.mkv", size: 1, container: "mkv", mime_type: "video/x-matroska", run_time: nullableInt64(100), duration: nullableFloat64(6000) }, video_streams: [], audio_streams: [], subtitles: [], chapters: [] },
    "/api/movies/711/like-status": { is_liked: false },
    "/api/movies/711/watch-progress": { progress_sec: 0, duration_sec: 6000, watched: false },
    "/api/settings/playback": { settings: playbackSettings() },
  } });
}

test("movie to person by keyboard, then to a library title", async ({ page }) => {
  await mockPeople(page);
  await page.goto("/movies/711");
  const actor = page.getByRole("link", { name: "Alex Vega as Hero" });
  await tabTo(page, actor);
  await expect(actor).toBeFocused();
  await expect.poll(() => actor.evaluate(element => getComputedStyle(element).boxShadow)).not.toBe("none");
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: "Alex Vega" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Back", exact: true })).toHaveAttribute("href", "/movies/711");
  await page.getByRole("region", { name: "Filmography" }).getByRole("link", { name: /Library Show/ }).click();
  await expect(page).toHaveURL(/\/tv-shows\/401$/);
  await expect(page.getByRole("heading", { level: 1, name: /Frost Harbor/ })).toBeVisible();
});

test("show to person preserves season return navigation", async ({ page }) => {
  await mockPeople(page);
  await page.goto("/tv-shows/401?season=2");
  await page.getByRole("link", { name: /Ada Contract as Captain, 10 episodes/ }).click();
  await expect(page.getByRole("heading", { level: 1, name: "Alex Vega" })).toBeVisible();
  await page.getByRole("link", { name: "Back", exact: true }).click();
  await expect(page).toHaveURL(/\/tv-shows\/401\?season=2$/);
  await expect(page.getByRole("tab", { name: "Season 2" })).toHaveAttribute("aria-selected", "true");
});

test("partial profile keeps local credits usable and retries enrichment", async ({ page }) => {
  let available = false;
  await mockPeople(page, () => personProfile({ enrichment_status: available ? "available" : "unavailable" }));
  await page.goto("/people/9001");
  await expect(page.getByText(/TMDB is temporarily unavailable/)).toBeVisible();
  await expect(page.getByRole("region", { name: "Filmography" }).getByRole("link", { name: /Library Movie/ })).toBeVisible();
  available = true;
  await page.getByRole("button", { name: "Try again" }).click();
  await expect(page.getByText(/TMDB is temporarily unavailable/)).toHaveCount(0);
  await page.getByRole("region", { name: "Filmography" }).getByRole("link", { name: /Library Movie/ }).click();
  await expect(page.getByRole("heading", { level: 1, name: /Library Movie/ })).toBeVisible();
});

for (const theme of ["light", "dark"]) {
  for (const [viewportName, viewport] of Object.entries({ phone: VIEWPORTS.phone, desktop: VIEWPORTS.desktop })) {
    test(`person layout and keyboard disclosure at ${viewportName} in ${theme}`, async ({ page }) => {
      await page.addInitScript(value => localStorage.setItem("igloo-theme", value), theme);
      await page.setViewportSize(viewport);
      await page.emulateMedia({ reducedMotion: "reduce" });
      const profile = personProfile({ filmography: Array.from({ length: 75 }, (_, i) => personTitle(i + 1, { title: `Career ${String(i).padStart(2, "0")}` })) });
      profile.person.name = "Alexandra Vega With An Exceptionally Long Professional Name";
      profile.person.biography = `${"A long career biography with many details. ".repeat(40)}\n\nFinal biography paragraph.`;
      if (viewportName === "phone") profile.person.profile_path = "";
      await mockPeople(page, profile);
      await page.goto("/people/9001");
      await expect(page.getByRole("heading", { level: 1, name: profile.person.name })).toBeVisible();
      await expectPageHasNoHorizontalScroll(page);
      await page.keyboard.press("Tab");
      const biographySkip = page.getByRole("link", { name: "Skip to biography" });
      await tabTo(page, biographySkip);
      await page.keyboard.press("Enter");
      await expect(page.getByRole("heading", { name: "Biography", exact: true })).toBeFocused();
      const more = page.getByRole("button", { name: /^(Read more|Show less)$/ });
      await tabTo(page, more);
      await page.keyboard.press("Enter");
      await expect(more).toHaveAttribute("aria-expanded", "true");
      await expect(page.getByText("Final biography paragraph.")).toBeVisible();
      await page.keyboard.press("Space");
      await expect(more).toHaveAttribute("aria-expanded", "false");
      await page.getByLabel("Media type").selectOption("tv");
      // The live region repeats this text once its 100 ms delay has passed.
      await expect(
        page.getByRole("paragraph").filter({ hasText: "No credits match these filters." }),
      ).toBeVisible();
      await expectPageHasNoHorizontalScroll(page);
      await page.getByLabel("Media type").selectOption("all");
      await expect(page.getByText("No credits match these filters.")).toHaveCount(0);
    });
  }
}

// The profile takes its form from the page's width: the docked sidebar leaves
// a tablet about as much of it as a large phone has.
for (const { label, viewport, collapsed, sideBySide } of [
  { label: "a tablet with the sidebar open", viewport: VIEWPORTS.tablet, collapsed: false, sideBySide: false },
  // 800 px, not 768: there the text column is 384 px, the very width the
  // name's size turns on, and a scrollbar takes it below.
  { label: "a tablet with the sidebar collapsed", viewport: { width: 800, height: 1024 }, collapsed: true, sideBySide: true },
  { label: "1024 px", viewport: { width: 1024, height: 768 }, collapsed: false, sideBySide: true },
  { label: "desktop", viewport: VIEWPORTS.desktop, collapsed: false, sideBySide: true },
]) {
  test(`the portrait is ${sideBySide ? "beside" : "above"} the name on ${label}`, async ({ page }) => {
    if (collapsed) {
      await page.addInitScript(() => localStorage.setItem("igloo-sidebar", "collapsed"));
    }
    await page.setViewportSize(viewport);
    await page.emulateMedia({ reducedMotion: "reduce" });
    const profile = personProfile();
    profile.person.name = "John Krasinski";
    await mockPeople(page, profile);
    await page.goto("/people/9001");

    const heading = page.getByRole("heading", { level: 1, name: "John Krasinski" });
    await expect(heading).toBeVisible();
    const portrait = (await page.getByRole("img", { name: "Photo of John Krasinski" }).first().boundingBox())!;
    const title = (await heading.boundingBox())!;
    if (sideBySide) {
      expect(title.x).toBeGreaterThanOrEqual(portrait.x + portrait.width);
      expect(title.y).toBeLessThan(portrait.y + portrait.height);
    } else {
      expect(title.y).toBeGreaterThanOrEqual(portrait.y + portrait.height);
    }

    // One box per line the surname is on, so a split word has two.
    const surname = await heading.evaluate(element => {
      const range = document.createRange();
      const text = element.firstChild!;
      range.setStart(text, "John ".length);
      range.setEnd(text, "John Krasinski".length);
      return { lines: range.getClientRects().length, overflow: element.scrollWidth - element.clientWidth };
    });
    expect(surname).toEqual({ lines: 1, overflow: 0 });
    await expect(heading).toHaveCSS("font-size", "48px");

    // Two columns of facts only where each has room for a date or a place.
    const facts = page.getByRole("region", { name: "Personal information" }).getByRole("term");
    const widths = await facts.evaluateAll(terms => terms.map(term => term.getBoundingClientRect().width));
    expect(widths.length).toBeGreaterThan(0);
    expect(Math.min(...widths)).toBeGreaterThanOrEqual(180);
    await expectPageHasNoHorizontalScroll(page);
  });
}

// Beside the portrait the text column is narrow, so the name is smaller there.
for (const { label, viewport, collapsed } of [
  { label: "a 700 px window", viewport: { width: 700, height: 900 }, collapsed: false },
  { label: "a tablet with the sidebar collapsed", viewport: VIEWPORTS.tablet, collapsed: true },
]) {
  test(`a long surname stays whole beside the portrait on ${label}`, async ({ page }) => {
    if (collapsed) {
      await page.addInitScript(() => localStorage.setItem("igloo-sidebar", "collapsed"));
    }
    await page.setViewportSize(viewport);
    await page.emulateMedia({ reducedMotion: "reduce" });
    const profile = personProfile();
    profile.person.name = "Olivia Featherstonehaugh";
    await mockPeople(page, profile);
    await page.goto("/people/9001");
    // The room a desktop browser's scrollbar takes; the test browser hides it.
    await page.addStyleTag({ content: "body { padding-right: 15px; }" });

    const heading = page.getByRole("heading", { level: 1, name: profile.person.name });
    await expect(heading).toBeVisible();
    const portrait = (await page.getByRole("img", { name: /^Photo of/ }).first().boundingBox())!;
    expect((await heading.boundingBox())!.x).toBeGreaterThanOrEqual(portrait.x + portrait.width);

    // One box per line a word is on, so a broken word has two.
    const lines = await heading.evaluate(element => {
      const text = element.firstChild!;
      return Array.from(element.textContent.matchAll(/\S+/g), word => {
        const range = document.createRange();
        range.setStart(text, word.index);
        range.setEnd(text, word.index + word[0].length);
        return range.getClientRects().length;
      });
    });
    expect(lines).toEqual([1, 1]);
    await expect(heading).toHaveCSS("font-size", "30px");
  });
}
