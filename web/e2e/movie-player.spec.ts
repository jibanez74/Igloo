import { expect, test } from "./e2e-test";
import type { ConsoleMessage, Page, Response, Route } from "@playwright/test";
import type {
  LibraryMovieDetailsResponse,
  MovieTechnicalDetailsResponse,
} from "../src/types/movies";
import { gateRoute, nullableString, readJSON } from "./e2e-api";
import { loginPageViaApi } from "./e2e-auth";
import { isApiResourceEcho } from "./e2e-browser-issues";
import { requireMockApi } from "./e2e-env";
import { expectPageHasNoHorizontalScroll, VIEWPORTS } from "./e2e-layout";
import {
  CLIP_SECOND_PART_AT,
  expectURLParams,
  holdMediaRequests,
  openHeldPlayer,
  playButton,
  serveClip,
} from "./media-e2e-helpers";
import { MOCK_MOVIE_ID } from "./fixtures/movies";

// Drives the movie play route against the mock API server. The stream and HLS
// requests are held pending: the player chrome reaches its ready state from
// the metadata queries alone, and with the media stuck at HAVE_NOTHING a seek
// sets the element's default playback start position, which currentTime
// reads back — enough to prove the chapter-seek flow without real media.

const movie = { kind: "movie", id: MOCK_MOVIE_ID } as const;
const moviePath = `/movies/${MOCK_MOVIE_ID}`;
const movieApiPath = `/api/movies/${MOCK_MOVIE_ID}`;

requireMockApi();

test.beforeEach(async ({ page }) => {
  await loginPageViaApi(page);
});

function openMoviePlayer(
  page: Page,
  search: string,
  options?: Parameters<typeof openHeldPlayer>[3],
) {
  return openHeldPlayer(page, movie, `${moviePath}/play?${search}`, options);
}

/**
 * Holds the technical details until `release()`, then answers with the mock
 * server's body after `mutate` has edited it.
 */
function gateTechnicalDetails(
  page: Page,
  mutate: (details: MovieTechnicalDetailsResponse) => void,
) {
  return gateRoute(page, `**${movieApiPath}/technical-details`, async (route: Route) => {
    const response = await route.fetch();
    const body = await readJSON<MovieTechnicalDetailsResponse>(response);
    mutate(body.data!);
    await route.fulfill({ response, json: body });
  });
}

/** While a gate holds, the player shows its placeholder and asks for no media. */
async function expectPreparingPlayback(page: Page, mediaRequests: string[]) {
  await expect(page.getByText("Preparing playback...")).toBeVisible();
  await expect(page.locator("video")).toHaveCount(0);
  expect(mediaRequests).toEqual([]);
}

for (const { label, mode, expectedRequestPath } of [
  {
    label: "direct",
    mode: "direct",
    expectedRequestPath: `${movieApiPath}/stream`,
  },
  {
    label: "HLS",
    mode: "720p_3mbps",
    expectedRequestPath: `${movieApiPath}/hls/720p_3mbps/playlist.m3u8`,
  },
]) {
  test(`${label} playback waits for the server's playback settings`, async ({
    page,
  }) => {
    // The server's settings decide which modes the file offers, so the
    // player waits for them whatever the device has stored.
    const playbackSettings = await gateRoute(page, "**/api/settings/playback");
    const technicalDetails = page.waitForResponse(`**${movieApiPath}/technical-details`);
    const mediaRequests = await openMoviePlayer(page, `mode=${mode}&audio_track=0&start=0`);

    // With the technical details in (body and all), only the settings can
    // still hold playback back.
    await (await technicalDetails).finished();
    await expect.poll(playbackSettings.requested).toBe(true);
    await expectPreparingPlayback(page, mediaRequests);

    playbackSettings.release();

    await expect.poll(() => mediaRequests.length).toBe(1);
    expect(new URL(mediaRequests[0]).pathname).toBe(expectedRequestPath);
  });
}

test("Play on the movie's page opens the player on its stream", async ({ page }) => {
  const mediaRequests = await holdMediaRequests(page, movie);
  await page.goto(moviePath);

  await page.getByRole("link", { name: "Play", exact: true }).click();

  await expect(page).toHaveURL(url => url.pathname === `${moviePath}/play`);
  await expect(playButton(page)).toBeVisible();
  await expect.poll(() => mediaRequests.length).toBeGreaterThan(0);
  expect(new URL(mediaRequests[0]).pathname).toBe(`${movieApiPath}/stream`);
});

for (const viewport of [{ width: 360, height: 800 }, VIEWPORTS.phone]) {
  test(`a long movie title leaves Back whole at ${viewport.width}px`, async ({ page }) => {
    const title = "13 Hours: The Secret Soldiers of Benghazi";
    await page.route(`**/api/movies/details/${MOCK_MOVIE_ID}`, async route => {
      const response = await route.fetch();
      const body = await readJSON<LibraryMovieDetailsResponse>(response);
      body.data!.movie.title = title;
      await route.fulfill({ response, json: body });
    });
    await page.setViewportSize(viewport);
    await openMoviePlayer(page, "mode=direct&audio_track=0&subtitle_track=off&start=0");
    await expect(playButton(page)).toBeVisible();

    const back = page.getByRole("button", { name: "Back to previous page" });
    const expectHeaderFits = async () => {
      await expect(back).toBeInViewport({ ratio: 1 });
      expect(await back.boundingBox()).toMatchObject({ width: 40, height: 40 });
      await expectPageHasNoHorizontalScroll(page);
      await expect(
        page.getByRole("heading", { level: 1, name: title, exact: true }),
      ).toBeVisible();
    };
    await expectHeaderFits();

    // The fullscreen chrome is the header's other form.
    await page.getByRole("button", { name: /^Fullscreen/ }).click();
    await expect(page.getByRole("button", { name: /^Exit fullscreen/ })).toBeVisible();
    await expectHeaderFits();
  });
}

for (const { label, search } of [
  { label: "an omitted subtitle track", search: "mode=direct&audio_track=0&start=0" },
  { label: "the loader's default-settings redirect", search: "start=0" },
]) {
  test(`${label} settles on the canonical subtitle-off URL`, async ({ page }) => {
    await openMoviePlayer(page, search);

    await expect(playButton(page)).toBeVisible();
    await expectURLParams(page, {
      mode: "direct",
      audio_track: "0",
      subtitle_track: "off",
    });
  });
}

test("cold non-first audio waits for metadata and never requests the raw stream", async ({
  page,
}) => {
  const technicalDetails = await gateTechnicalDetails(page, details => {
    details.audio_streams.push({
      ...details.audio_streams[0],
      id: 2,
      stream_index: 2,
      language: nullableString("spa"),
      title: nullableString("Spanish"),
    });
  });
  const mediaRequests = await openMoviePlayer(
    page,
    "mode=direct&audio_track=1&subtitle_track=off&start=0",
  );

  await expect.poll(technicalDetails.requested).toBe(true);
  await expectPreparingPlayback(page, mediaRequests);

  technicalDetails.release();

  // Direct play can only deliver the first audio track, so the player goes
  // straight to remux instead of asking for the raw file first.
  await expect.poll(() => mediaRequests.length).toBe(1);
  const requestUrl = new URL(mediaRequests[0]);
  expect(requestUrl.pathname).toBe(`${movieApiPath}/hls/remux/playlist.m3u8`);
  expect(requestUrl.searchParams.get("audio_track")).toBe("1");
});

test("cold direct deep link to an ineligible file never requests the raw stream", async ({
  page,
}) => {
  // A bookmarked ?mode=direct link to an MKV must wait for the technical
  // details to learn the browser cannot play it, rather than optimistically
  // asking for the raw file.
  const technicalDetails = await gateTechnicalDetails(page, details => {
    details.movie.container = "mkv";
    details.movie.mime_type = "video/x-matroska";
  });
  const mediaRequests = await openMoviePlayer(
    page,
    "mode=direct&audio_track=0&subtitle_track=off&start=0",
  );

  await expect.poll(technicalDetails.requested).toBe(true);
  await expectPreparingPlayback(page, mediaRequests);

  technicalDetails.release();

  await expectURLParams(page, { mode: "remux" });
  await expect.poll(() => mediaRequests.length).toBe(1);
  expect(new URL(mediaRequests[0]).pathname).toBe(
    `${movieApiPath}/hls/remux/playlist.m3u8`,
  );
  // The pre-emptive mode resolution is silent: it must not read as an
  // error-driven fallback announcement.
  await expect(page.getByText(/can't be played directly/)).toHaveCount(0);
});

test("failed direct play falls back to remux once at the preserved position", async ({
  page,
}) => {
  // The mock movie is direct-play eligible (MP4, H.264 High 4.1, AAC LC —
  // Chromium's canPlayType approves it), but the bytes are not a video, so the
  // media element raises a source or decode error and the player must switch
  // to remux exactly once, keeping the position and tracks.
  const mediaRequests = await openMoviePlayer(
    page,
    "mode=direct&audio_track=0&subtitle_track=off&start=120",
    { streamBody: "this is not an mp4 file" },
  );

  await expectURLParams(page, {
    mode: "remux",
    start: "120",
    audio_track: "0",
    subtitle_track: "off",
  });

  // The switch is announced, not silently swallowed.
  await expect(
    page
      .getByRole("region", { name: /^Notifications/ })
      .getByText(/can't be played directly by your browser/),
  ).toBeVisible();

  // One direct attempt (the browser may ask for more than one byte range of
  // it), then only remux manifests: no bounce back to the raw stream.
  await expect
    .poll(() => mediaRequests.filter(url => url.includes("/hls/")).length)
    .toBeGreaterThan(0);
  await expectURLParams(page, { mode: "remux" });
  const paths = mediaRequests.map(url => new URL(url).pathname);
  const switchedAt = paths.findIndex(path => path.includes("/hls/"));
  expect(switchedAt).toBeGreaterThan(0);
  expect(new Set(paths.slice(0, switchedAt))).toEqual(new Set([`${movieApiPath}/stream`]));
  expect(new Set(paths.slice(switchedAt))).toEqual(
    new Set([`${movieApiPath}/hls/remux/playlist.m3u8`]),
  );
});

test("HLS seek navigation preserves canonical subtitle-off", async ({ page }) => {
  await openMoviePlayer(page, "mode=720p_3mbps&audio_track=0&subtitle_track=off&start=0");
  await expect(playButton(page)).toBeVisible();

  await page.getByRole("button", { name: "Chapters, 2 chapters" }).click();
  await page.getByRole("menuitem", { name: /The Journey/ }).click();

  await expectURLParams(page, { start: "372", subtitle_track: "off" });
});

test("selecting a chapter seeks to its start and announces the jump", async ({
  page,
}) => {
  await openMoviePlayer(page, "mode=direct&audio_track=0&subtitle_track=off&start=0");
  await expect(playButton(page)).toBeVisible();

  await page.getByRole("button", { name: "Chapters, 2 chapters" }).click();
  await page.getByRole("menuitem", { name: /The Journey/ }).click();

  await expect
    .poll(() =>
      page
        .locator("video")
        .evaluate(video => (video as HTMLVideoElement).currentTime),
    )
    .toBe(372);

  // The announcement lands in an assertive sr-only live region (1px clipped),
  // so assert attachment rather than visibility.
  await expect(
    page.getByText("Jumped to chapter: The Journey"),
  ).toBeAttached();

  // Reopening the menu shows the active chapter marker moved to chapter 2.
  await page.getByRole("button", { name: "Chapters, 2 chapters" }).click();
  await expect(
    page.getByRole("menuitem", {
      name: "Chapter 2 of 2, The Journey, starts at 6 minutes 12 seconds, current chapter",
    }),
  ).toHaveAttribute("aria-current", "true");
  await expect(
    page.getByRole("menuitem", { name: /Opening Credits/ }),
  ).not.toHaveAttribute("aria-current", "true");

  await page.keyboard.press("Escape");
});

/**
 * Makes this page's browser answer the HEVC copy probe as `decodes`, before
 * the app's module-load probe runs. The H.264 probe keeps the real answer.
 */
async function stubHevcDecoding(page: Page, decodes: boolean) {
  await page.addInitScript(hevc => {
    const realIsTypeSupported = MediaSource.isTypeSupported.bind(MediaSource);
    MediaSource.isTypeSupported = (type: string) =>
      type.includes("hvc1") ? hevc : realIsTypeSupported(type);
  }, decodes);
}

function makeHevcSource(details: MovieTechnicalDetailsResponse) {
  details.movie.container = "mkv";
  details.movie.mime_type = "video/x-matroska";
  Object.assign(details.video_streams[0], {
    codec: "hevc",
    codec_profile: nullableString("Main 10"),
    bit_depth: { Int64: 10, Valid: true },
    pixel_format: nullableString("yuv420p10le"),
    color_transfer: nullableString(""),
    dv_bl_signal_compatibility_id: { Int64: 0, Valid: false },
  });
}

test("a remux of an HEVC file the browser decodes declares video_codecs=hevc", async ({
  page,
}) => {
  await stubHevcDecoding(page, true);
  const technicalDetails = await gateTechnicalDetails(page, makeHevcSource);
  const mediaRequests = await openMoviePlayer(
    page,
    "mode=remux&audio_track=0&subtitle_track=off&start=0",
  );
  technicalDetails.release();

  await expect.poll(() => mediaRequests.length).toBe(1);
  const requestUrl = new URL(mediaRequests[0]);
  expect(requestUrl.pathname).toBe(`${movieApiPath}/hls/remux/playlist.m3u8`);
  expect(requestUrl.searchParams.get("video_codecs")).toBe("hevc");
  await expectURLParams(page, { mode: "remux" });
});

test("an HEVC file the browser cannot decode plays a transcode with no declaration", async ({
  page,
}) => {
  await stubHevcDecoding(page, false);
  const technicalDetails = await gateTechnicalDetails(page, makeHevcSource);
  const mediaRequests = await openMoviePlayer(
    page,
    "mode=remux&audio_track=0&subtitle_track=off&start=0",
  );
  technicalDetails.release();

  // Remux is not offered, so the player resolves to a transcode.
  await expect.poll(() => mediaRequests.length).toBe(1);
  const requestUrl = new URL(mediaRequests[0]);
  expect(requestUrl.pathname).not.toBe(`${movieApiPath}/hls/remux/playlist.m3u8`);
  expect(requestUrl.pathname).toMatch(/\/hls\/\d+p_\d+mbps\/playlist\.m3u8$/);
  expect(requestUrl.searchParams.has("video_codecs")).toBe(false);
});

const fileChangedAnswers = {
  ignoreConsole: (_type: string, text: string, message: ConsoleMessage) =>
    isApiResourceEcho(text, message),
  ignoreResponse: (response: Response) => response.status() === 409,
};
const FILE_CHANGED = /This video's file was changed on the server, so playback stopped/;

/**
 * From the call on, the file is refused to every playback that has begun. A
 * direct player still waits for its second part then.
 */
async function changeFile(page: Page) {
  const begun = new Set<string | null>();
  let isChanged = false;
  let refuse = () => {};
  const refused = new Promise<void>(resolve => {
    refuse = resolve;
  });
  await page.route(`**${movieApiPath}/**`, async route => {
    const url = new URL(route.request().url());
    if (!/\/stream$|\/playlist\.m3u8$/.test(url.pathname)) return route.fallback();
    const playback = url.searchParams.get("playback_session");
    if (!isChanged) {
      begun.add(playback);
      const headers = route.request().headers();
      if (!headers.range) return route.fallback();
      if (headers.range === "bytes=0-") {
        const range = `bytes=0-${CLIP_SECOND_PART_AT - 1}`;
        return route.fallback({ headers: { ...headers, range } });
      }
      await refused;
    }
    if (!begun.has(playback)) return route.fallback();
    await route.fulfill({
      status: 409,
      json: { error: true, message: "this video's file was changed on the server" },
    });
  });
  return () => {
    isChanged = true;
    refuse();
  };
}

function videoTime(page: Page) {
  return page.locator("video").evaluate(video => (video as HTMLVideoElement).currentTime);
}

test("a file changed under direct play stops it, and Try again plays the new one", async ({
  page,
  browserIssues,
}) => {
  browserIssues.ignore(fileChangedAnswers);
  await serveClip(page, movie);
  const change = await changeFile(page);
  await page.goto(`${moviePath}/play?mode=direct&audio_track=0&subtitle_track=off&start=20`);
  await playButton(page).click();
  await expect.poll(() => videoTime(page)).toBeGreaterThan(20.5);

  change();
  await page.locator("video").evaluate(video => {
    (video as HTMLVideoElement).currentTime = 45;
  });
  await expect(page.getByText(FILE_CHANGED)).toBeVisible();

  await page.getByRole("button", { name: "Try again" }).click();
  await expect(playButton(page)).toBeVisible();
  await expect(page.getByText(FILE_CHANGED)).toHaveCount(0);
  await playButton(page).click();
  // From where the viewer was, not from the beginning.
  await expect.poll(() => videoTime(page)).toBeGreaterThan(45.5);
});

test("a stream whose file was changed says so instead of moving to the new one", async ({
  page,
  browserIssues,
}) => {
  browserIssues.ignore(fileChangedAnswers);
  const mediaRequests = await holdMediaRequests(page, movie);
  const change = await changeFile(page);
  await page.goto(`${moviePath}/play?mode=720p_3mbps&audio_track=0&subtitle_track=off&start=0`);
  await expect.poll(() => mediaRequests.length).toBeGreaterThan(0);

  change();
  await page.getByRole("button", { name: "Chapters, 2 chapters" }).click();
  await page.getByRole("menuitem", { name: /The Journey/ }).click();

  await expect(page.getByText(FILE_CHANGED)).toBeVisible();
});
