import { expect, test } from "./e2e-test";
import type { Locator, Page } from "@playwright/test";
import { MOVIES_PER_PAGE } from "../src/lib/constants";
import type {
  AddMoviesToPlaylistRequest,
  LibraryMovieDetailsResponse,
  MovieTechnicalDetailsResponse,
} from "../src/types/movies";
import {
  apiResponse,
  fulfillJSON,
  nullableFloat64,
  nullableInt64,
  nullableString,
  pagedList,
} from "./e2e-api";
import {
  BREAKPOINTS,
  VIEWPORTS,
  expectFlushUnderAppHeader,
} from "./e2e-layout";
import { mockApi } from "./e2e-mock-api";
import { expectHref, playButton } from "./media-e2e-helpers";
import { mockYouTubePlayer } from "./mock-youtube-player";
import { libraryMovie, moviePlaylist, noWatchProgress } from "./fixtures/movies";
import { playbackSettings } from "../src/test/helpers/fixtures";
import {
  audioStream,
  subtitleStream,
  videoStream,
} from "../src/test/helpers/tech-details";

// The details page's sections are unit-tested (src/test/movies/
// movie-details-route.test.tsx); this covers what needs a browser: keyboard
// navigation from the index, the hero's breakpoints, Chromium's direct-play
// verdict in the play links, the playback settings dialog, and the extra
// video player.

const moviesAllPath = "/movies";
const movieId = 711;
const moviePath = `/movies/${movieId}`;
const playPath = `${moviePath}/play`;
const chapterStartSeconds = 372;
const extraVideoKey = "signal-fire-trailer";

const signalFire = libraryMovie(
  movieId,
  "Signal Fire",
  2024,
  "/signal-fire-poster.jpg",
);

const movieDetailsPayload = {
  movie: {
    id: movieId,
    title: signalFire.title,
    adult: false,
    tmdb_id: nullableInt64(1711),
    imdb_id: nullableString("tt1711000"),
    poster_path: signalFire.poster_path,
    backdrop_path: nullableString("/signal-fire-backdrop.jpg"),
    language: nullableString("en"),
    year: signalFire.year,
    release_date: nullableString("2024-07-04T12:00:00Z"),
    overview: nullableString(
      "A rescue pilot returns to a coastal town and uncovers the wildfire cover-up that drove her family apart.",
    ),
    tag_line: nullableString("Some fires never fade."),
    certification: signalFire.certification,
    critic_rating: nullableFloat64(8.7),
    audience_rating: nullableFloat64(8.2),
    revenue: nullableFloat64(215000000),
    budget: nullableFloat64(95000000),
    run_time: nullableInt64(126),
    duration: nullableFloat64(7560),
  },
  cast: [
    {
      id: 1,
      character: "Mara Voss",
      cast_order: 0,
      tmdb_id: 9001,
      artist_name: "Alex Vega",
      artist_profile: nullableString("/alex-vega.jpg"),
    },
  ],
  crew: [
    { tmdb_id: 9001, id: 10, job: "Director", department: "Directing", artist_name: "Jordan Lee" },
  ],
  genres: [{ id: 30, tag: "Thriller" }],
  production_companies: [{ id: 20, name: "Northwind Pictures" }],
  extra_videos: [
    {
      id: 30,
      title: "Official Trailer",
      key: extraVideoKey,
      type: "trailer",
      site: "youtube",
    },
  ],
} satisfies LibraryMovieDetailsResponse;

function audio(id: number, streamIndex: number, language: string, title: string) {
  return audioStream({
    id,
    movie_id: movieId,
    stream_index: streamIndex,
    language: nullableString(language),
    title: nullableString(title),
    is_default: streamIndex === 1,
  });
}

function subtitle(id: number, streamIndex: number, codec: string, title: string) {
  return subtitleStream({
    id,
    movie_id: movieId,
    stream_index: streamIndex,
    codec,
    language: nullableString("en"),
    title: nullableString(title),
  });
}

// 1080p H.264 High and AAC LC in MP4: Chromium plays it as-is, so direct play
// is the default. The Spanish track, the image-based subtitle and the one the
// server cannot decode exercise the playback settings dialog.
const technicalDetailsPayload = {
  movie: {
    file_name: "signal-fire.mp4",
    size: 5_100_000_000,
    container: "mp4",
    mime_type: "video/mp4",
    run_time: nullableInt64(126),
    duration: nullableFloat64(7560),
  },
  video_streams: [
    videoStream({
      id: 40,
      movie_id: movieId,
      codec_profile: nullableString("High"),
      bit_rate: 6000000,
      color_range: nullableString("tv"),
      color_space: nullableString("bt709"),
      color_primaries: nullableString("bt709"),
      color_transfer: nullableString("bt709"),
      field_order: nullableString("progressive"),
      language: nullableString("en"),
    }),
  ],
  audio_streams: [
    audio(41, 1, "en", "English Stereo"),
    audio(42, 2, "es", "Spanish Stereo"),
  ],
  subtitles: [
    subtitle(60, 3, "subrip", "English"),
    subtitle(61, 4, "hdmv_pgs_subtitle", "English Signs"),
    subtitle(62, 5, "hdmv_text_subtitle", "English Text"),
  ],
  chapters: [
    {
      id: 50,
      title: "Opening Credits",
      start_time: chapterStartSeconds,
      movie_id: movieId,
    },
  ],
} satisfies MovieTechnicalDetailsResponse;

async function mockMovieDetailsApi(
  page: Page,
  { admin = false }: { admin?: boolean } = {},
) {
  // Per test: a metadata edit changes it, and the refetch must see the edit.
  const details = structuredClone(movieDetailsPayload);
  const playlistAddRequests: { playlistId: number; body: AddMoviesToPlaylistRequest }[] = [];
  const likeRequests: number[] = [];
  let liked = false;

  await mockApi(page, {
    // Only admins get the Edit action on the details page.
    user: admin ? { is_admin: true } : {},
    routes: {
      [`PATCH /api/movies/${movieId}`]: ({ route }) => {
        const body = route.request().postDataJSON() as { title?: string };
        if (body.title !== undefined) details.movie.title = body.title;
        return {};
      },
      [`POST /api/movies/${movieId}/like`]: () => {
        likeRequests.push(movieId);
        liked = !liked;
        return { movie_id: movieId, is_liked: liked };
      },
      "/api/movies/stats": { total_movies: 1 },
      "/api/tmdb/status": { available: false },
      "/api/movies/playlists": {
        playlists: [
          moviePlaylist(501, "Friday Feature", 7, true, "Movies queued for the end of the week"),
          moviePlaylist(502, "Guest Picks", 3, false, "Shared picks from another account"),
        ],
      },
      "/api/movies/library": ({ url }) => pagedList(url, "movies", [signalFire], {
        total: 1,
        perPage: MOVIES_PER_PAGE,
      }),
      [`/api/movies/details/${movieId}`]: () => details,
      [`/api/movies/${movieId}/technical-details`]: technicalDetailsPayload,
      "/api/movies/liked": ({ url }) => pagedList(url, "movies", liked ? [signalFire] : [], {
        total: liked ? 1 : 0,
        perPage: MOVIES_PER_PAGE,
      }),
      [`/api/movies/${movieId}/like-status`]: () => ({ is_liked: liked }),
      [`/api/movies/${movieId}/watch-progress`]: noWatchProgress,
      "/api/settings/playback": { settings: playbackSettings({ profiles: [] }) },
      // The Watch Together dialog lists who can be invited.
      "/api/users": { users: [] },
    },
    handle: async ({ route, url, method }) => {
      const playlistAdd = url.pathname.match(/^\/api\/movies\/playlists\/(\d+)\/movies$/);
      if (playlistAdd && method === "POST") {
        const body = route.request().postDataJSON() as AddMoviesToPlaylistRequest;
        playlistAddRequests.push({ playlistId: Number(playlistAdd[1]), body });
        await fulfillJSON(route, apiResponse({ added: body.movie_ids.length, skipped: 0 }));
        return true;
      }
      return false;
    },
  });

  return { playlistAddRequests, likeRequests };
}

async function openPlaybackSettings(page: Page) {
  await page.getByRole("button", { name: "More options" }).click();
  await page.getByRole("menuitem", { name: "Playback Settings" }).click();

  const dialog = page.getByRole("dialog", { name: "Playback Settings" });
  await expect(dialog).toBeVisible();
  return dialog;
}

// A select's list opens over its field, the picked item on top of it. The
// lists of this dialog once opened half a screen away: they were portalled
// into the dialog, whose centring transform moves anything `fixed` inside.
async function expectListOverField(page: Page, trigger: Locator) {
  const list = page.getByRole("listbox");
  await expect(list).toBeVisible();

  const field = await trigger.boundingBox();
  const box = await list.boundingBox();
  if (!field || !box) throw new Error("select field or list has no box");

  const centerX = field.x + field.width / 2;
  const centerY = field.y + field.height / 2;
  expect(centerX).toBeGreaterThan(box.x);
  expect(centerX).toBeLessThan(box.x + box.width);
  expect(centerY).toBeGreaterThan(box.y);
  expect(centerY).toBeLessThan(box.y + box.height);
}

async function pickOption(page: Page, trigger: Locator, option: string) {
  await trigger.click();
  await expectListOverField(page, trigger);
  await page.getByRole("listbox").getByRole("option", { name: option, exact: true }).click();
}

test("opens a movie from the index by keyboard and defaults its play links to direct play", async ({
  page,
}) => {
  await mockMovieDetailsApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(moviesAllPath);

  await expect(page).toHaveTitle("Movies - Igloo");

  const movieTitleLink = page.getByRole("link", {
    name: "Signal Fire 2024",
    exact: true,
  });
  await expect(movieTitleLink).toBeVisible();
  await movieTitleLink.focus();
  await page.keyboard.press("Enter");

  await expect(page).toHaveTitle("Signal Fire (2024) - Igloo");
  // critic_rating is TMDB's vote_average, worn as the one rating badge.
  await expect(page.getByRole("list", { name: "Movie details" })).toContainText(
    "TMDB user score: 8.7 out of 10",
  );
  await expect(page).toHaveURL(new RegExp(`${moviePath}/?$`));
  await expect(
    page.getByRole("heading", { name: /Signal Fire/i, level: 1 }),
  ).toBeVisible();

  // The hero drops the poster at lg+ (backdrop-as-hero); it only renders on
  // small viewports.
  const heroPoster = page.getByRole("img", {
    name: "Movie poster for Signal Fire",
  });
  await expect(heroPoster).toBeHidden();
  await page.setViewportSize(VIEWPORTS.phone);
  await expect(heroPoster).toBeVisible();
  await page.setViewportSize(VIEWPORTS.desktop);
  await expect(heroPoster).toBeHidden();

  // The file is direct-play eligible in Chromium, so the play and chapter
  // links start the original file with its first audio track.
  const directPlay = { mode: "direct", audio_track: "0", subtitle_track: "off" };
  await expectHref(page.getByRole("link", { name: "Play", exact: true }), playPath, directPlay);
  await expectHref(page.getByRole("link", { name: /Opening Credits/i }), playPath, {
    ...directPlay,
    start: String(chapterStartSeconds),
  });
});

// The hero used to sit one page-padding below the app header, leaving a strip
// of page background between the two.
test("the hero runs from the app header down, edge to edge, at every breakpoint", async ({
  page,
}) => {
  await mockMovieDetailsApi(page);

  await page.goto(moviePath);
  await expect(
    page.getByRole("heading", { name: /Signal Fire/i, level: 1 }),
  ).toBeVisible();

  for (const { label, size } of BREAKPOINTS) {
    await test.step(label, async () => {
      await page.setViewportSize(size);
      await expectFlushUnderAppHeader(
        page,
        page.locator('[data-slot="detail-hero"]'),
      );
    });
  }
});

test("playback settings dialog saves a selection that drives the play links", async ({
  page,
}) => {
  await mockMovieDetailsApi(page);

  await page.goto(moviePath);
  await expect(
    page.getByRole("heading", { name: /Signal Fire/i, level: 1 }),
  ).toBeVisible();

  const moreOptionsButton = page.getByRole("button", { name: "More options" });
  const playLink = page.getByRole("link", { name: "Play", exact: true });
  const chapterLink = page.getByRole("link", { name: /Opening Credits/i });

  let dialog = await openPlaybackSettings(page);
  await expect(dialog.getByLabel("Playback")).toContainText("Original file — plays as-is");
  await pickOption(page, dialog.getByLabel("Playback"), "720p — lower bandwidth");
  await pickOption(page, dialog.getByLabel("Subtitles"), "English");
  await dialog.getByRole("button", { name: "Done" }).click();

  await expect(dialog).toBeHidden();
  // Closing the dialog must return focus to the menu trigger.
  await expect(moreOptionsButton).toBeFocused();
  await expectHref(playLink, playPath, {
    mode: "720p_3mbps",
    audio_track: "0",
    subtitle_track: "0",
  });

  // Reopening shows the saved selection as the draft. Direct play can only
  // deliver the container's first audio track, so choosing Spanish moves the
  // mode to remux; explicitly choosing no subtitles must stay authoritative in
  // every generated link.
  dialog = await openPlaybackSettings(page);
  await expect(dialog.getByLabel("Playback")).toContainText("720p — lower bandwidth");
  await pickOption(page, dialog.getByLabel("Playback"), "Original file — plays as-is");
  await pickOption(page, dialog.getByLabel("Audio Track"), "Spanish · Stereo");
  await expect(dialog.getByLabel("Playback")).toContainText("Original video, adjusted audio");
  await pickOption(page, dialog.getByLabel("Subtitles"), "None");
  await dialog.getByRole("button", { name: "Done" }).click();
  await expect(dialog).toBeHidden();

  const remuxSpanish = { mode: "remux", audio_track: "1", subtitle_track: "off" };
  await expectHref(playLink, playPath, remuxSpanish);
  await expectHref(chapterLink, playPath, {
    ...remuxSpanish,
    start: String(chapterStartSeconds),
  });
});

// The WebVTT route answers 415 for both, so the player would show no cues.
test("playback settings dialog disables the subtitle tracks the player cannot show", async ({
  page,
}) => {
  await mockMovieDetailsApi(page);

  await page.goto(moviePath);
  const dialog = await openPlaybackSettings(page);
  await dialog.getByLabel("Subtitles").click();

  const list = page.getByRole("listbox");
  await expect(list.getByRole("option", { name: /English Signs \(image-based\)$/ })).toBeDisabled();
  await expect(list.getByRole("option", { name: /English Text \(not supported\)$/ })).toBeDisabled();
  await expect(list.getByRole("option", { name: "English", exact: true })).toBeEnabled();
});

test("plays an extra video in the YouTube player and returns to the details page", async ({
  page,
}) => {
  await mockMovieDetailsApi(page);
  await mockYouTubePlayer(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto(moviePath);

  await expect(page).toHaveTitle("Signal Fire (2024) - Igloo");
  await page.getByRole("link", { name: /Official Trailer/i }).click();

  // The clip opens the shared trailer dialog with the YouTube player.
  await expect(page).toHaveURL(
    `/trailer?videoKey=${extraVideoKey}&returnTo=${encodeURIComponent(moviePath)}`,
  );
  await expect(page.getByRole("dialog", { name: "Trailer" })).toBeVisible();

  // Starting playback flips the control to Pause, proving the player is playing.
  await playButton(page).click();
  await expect(
    page.getByRole("button", { name: "Pause (Space or K)" }),
  ).toBeVisible();

  // Closing the player returns to the originating movie details page.
  await page.keyboard.press("Escape");
  await expect(page).toHaveURL(moviePath);
  await expect(
    page.getByRole("heading", { name: /Signal Fire/i, level: 1 }),
  ).toBeVisible();
});

// The menu's dialogs are lazy chunks. Shown late, one lost focus to the More
// button for 100 to 200 ms, and a screen reader read that button before the
// dialog. Without motion the menu is gone at once, so a dialog has the least
// time.
const menuDialogs = [
  { item: "Playback Settings", role: "dialog", name: "Playback Settings" },
  { item: "Watch Together", role: "dialog", name: "Watch together" },
  { item: "Add to Playlist", role: "dialog", name: "Add to Playlist" },
  { item: "Edit", role: "dialog", name: "Edit Movie" },
  { item: "Technical Details", role: "dialog", name: "Technical details" },
  { item: "Delete", role: "alertdialog", name: "Delete Movie" },
] as const;

for (const { item, role, name } of menuDialogs) {
  for (const reducedMotion of ["no-preference", "reduce"] as const) {
    test(`${item} takes focus from the menu without a stop on More options, motion: ${reducedMotion}`, async ({
      page,
    }) => {
      await page.emulateMedia({ reducedMotion });
      // An admin's menu has all six.
      await mockMovieDetailsApi(page, { admin: true });
      await page.goto(`/movies/${movieId}`);
      const more = page.getByRole("button", { name: "More options" });
      // Focus on the button is what loads the chunks, before the menu opens.
      await more.focus();
      await page.keyboard.press("Enter");
      await expect(page.getByRole("menuitem", { name: "Playback Settings" })).toBeFocused();
      await page.evaluate(() => {
        const stops: string[] = [];
        (window as unknown as { focusStops: string[] }).focusStops = stops;
        document.addEventListener("focusin", event => {
          const target = event.target as HTMLElement;
          stops.push(target.getAttribute("aria-label") ?? target.textContent ?? "");
        });
      });
      await page.getByRole("menuitem", { name: item, exact: true }).press("Enter");

      const dialog = page.getByRole(role, { name });
      await expect(dialog).toBeVisible();
      // The menu hands focus back only once it has faded out.
      await expect(page.getByRole("menu")).toHaveCount(0);
      await expect(dialog.locator(":focus")).toHaveCount(1);
      expect(
        await page.evaluate(() => (window as unknown as { focusStops: string[] }).focusStops),
      ).not.toContain("More options");

      await page.keyboard.press("Escape");
      await expect(more).toBeFocused();
    });
  }
}

test("adds the movie to a playlist from the More menu", async ({ page }) => {
  const { playlistAddRequests } = await mockMovieDetailsApi(page);

  await page.goto(moviePath);
  const moreOptionsButton = page.getByRole("button", { name: "More options" });
  await moreOptionsButton.click();
  await page.getByRole("menuitem", { name: "Add to Playlist" }).click();

  const dialog = page.getByRole("dialog", { name: "Add to Playlist" });
  await expect(dialog).toContainText('Add "Signal Fire" to one or more playlists.');
  // Only playlists the viewer may edit are offered.
  await expect(dialog.getByRole("button", { name: "Guest Picks 3 movies" })).toHaveCount(0);
  const addButton = dialog.getByRole("button", { name: "Add to Playlists" });
  await expect(addButton).toBeDisabled();
  await dialog.getByRole("button", { name: "Friday Feature 7 movies" }).click();
  await dialog.getByRole("button", { name: "Add to 1 Playlist" }).click();

  await expect.poll(() => playlistAddRequests).toEqual([
    { playlistId: 501, body: { movie_ids: [movieId] } },
  ]);
  await expect(page.getByText("Movie added to 1 playlist")).toBeVisible();
  await expect(dialog).toBeHidden();
  await expect(moreOptionsButton).toBeFocused();
});

test("editing the title retitles the tab", async ({ page }) => {
  await mockMovieDetailsApi(page, { admin: true });

  await page.goto(moviePath);
  await expect(page).toHaveTitle("Signal Fire (2024) - Igloo");

  await page.getByRole("button", { name: "More options" }).click();
  await page.getByRole("menuitem", { name: "Edit" }).click();
  const dialog = page.getByRole("dialog", { name: "Edit Movie" });
  await dialog.getByRole("tab", { name: "Manual" }).click();
  await dialog.getByLabel("Title", { exact: true }).fill("Signal Fire: Director's Cut");
  await dialog.getByRole("button", { name: "Save Changes" }).click();

  await expect(
    page.getByRole("heading", { level: 1, name: /Director's Cut/ }),
  ).toBeVisible();
  // The head only reruns on a router load: the dialog has to refetch the
  // details and then reload the route, or the tab keeps the old title.
  await expect(page).toHaveTitle("Signal Fire: Director's Cut (2024) - Igloo");
});

// The Liked view is cached from before the like, so this also proves the like
// marks that list stale rather than leaving it to its stale time.
test("liking a movie from its page adds it to the Liked view", async ({ page }) => {
  const { likeRequests } = await mockMovieDetailsApi(page);

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/movies?tab=playlists&playlistsView=liked");
  await expect(page.getByRole("heading", { level: 2, name: "Liked Movies" })).toBeVisible();
  await expect(page.getByText("0 movies", { exact: true })).toBeVisible();

  await page.getByRole("tab", { name: "All Movies" }).click();
  // The card's play control covers its centre, so open it by keyboard.
  await page.getByRole("link", { name: "Signal Fire 2024", exact: true }).focus();
  await page.keyboard.press("Enter");
  await expect(page.getByRole("heading", { level: 1, name: /Signal Fire/ })).toBeVisible();

  const like = page.getByRole("button", { name: "Like", exact: true });
  await expect(like).toHaveAttribute("aria-pressed", "false");
  await like.click();

  const unlike = page.getByRole("button", { name: "Liked", exact: true });
  await expect(unlike).toHaveAttribute("aria-pressed", "true");
  await expect(unlike).toHaveText("Liked");
  await expect.poll(() => likeRequests).toEqual([movieId]);

  await page.getByRole("list", { name: "Library" }).getByRole("link", { name: "Movies" }).click();
  await page.getByRole("tab", { name: "Playlists" }).click();
  await page.getByRole("button", { name: "Liked movies" }).click();
  await expect(page).toHaveURL(/playlistsView=liked/);
  await expect(page.getByText("1 movie", { exact: true })).toBeVisible();
  await expect(page.getByRole("link", { name: "Signal Fire 2024", exact: true })).toBeVisible();
});
