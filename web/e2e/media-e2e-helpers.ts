import { readFileSync } from "node:fs";
import { expect, type Locator, type Page } from "@playwright/test";
import { getApiData } from "./e2e-api";
import { intEnv } from "./e2e-env";

// Shared player helpers. The locator, URL and request helpers serve the
// mocked player specs as well; the fetch/progress helpers below serve only the
// opt-in real-media suites (hls-transcode, direct-play-media), which run
// against a live instance via E2E_BASE_URL.

/** The player's play toggle, which appears once the chrome is ready. */
export function playButton(page: Page) {
  return page.getByRole("button", { name: "Play (Space or K)" });
}

function searchParamsOf(url: string) {
  const parsed = new URL(url, "http://localhost");
  return { pathname: parsed.pathname, ...Object.fromEntries(parsed.searchParams) };
}

/**
 * Waits until the page URL carries `params`. Routes canonicalize their search
 * after the first render, so a single read of `page.url()` can race them.
 */
export async function expectURLParams(page: Page, params: Record<string, string>) {
  await expect.poll(() => searchParamsOf(page.url())).toMatchObject(params);
}

/** Waits until the link points at `pathname` with `params` in its query. */
export async function expectHref(
  link: Locator,
  pathname: string,
  params: Record<string, string>,
) {
  await expect
    .poll(async () => searchParamsOf((await link.getAttribute("href")) ?? ""))
    .toMatchObject({ pathname, ...params });
}

/**
 * Holds the media's raw stream and HLS requests pending, so the player chrome
 * reaches its ready state from the metadata queries alone, and returns every
 * URL asked for. With `streamBody`, the raw stream is answered with that body
 * instead, e.g. bytes the browser cannot decode.
 */
export async function holdMediaRequests(
  page: Page,
  media: E2EMedia,
  { streamBody }: { streamBody?: string } = {},
) {
  const mediaRequests: string[] = [];
  const apiPath = mediaApiPath(media);

  await page.route(`**${apiPath}/stream*`, async route => {
    mediaRequests.push(route.request().url());
    if (streamBody !== undefined) {
      await route.fulfill({
        status: 200,
        contentType: "video/mp4",
        body: Buffer.from(streamBody),
      });
    }
  });
  // hls.js is happy with a pending manifest.
  await page.route(`**${apiPath}/hls/**`, route => {
    mediaRequests.push(route.request().url());
  });

  return mediaRequests;
}

/**
 * Opens the player at `playUrl` with the media's stream and HLS requests held
 * (see holdMediaRequests), and returns every URL the player asked for.
 */
export async function openHeldPlayer(
  page: Page,
  media: E2EMedia,
  playUrl: string,
  options?: Parameters<typeof holdMediaRequests>[2],
) {
  const mediaRequests = await holdMediaRequests(page, media, options);
  await page.goto(playUrl);
  return mediaRequests;
}

const clip = readFileSync(new URL("./fixtures/black-60s.mp4", import.meta.url));
/**
 * Seconds 40 to 60 of the clip begin here. An empty `free` box puts them a
 * whole 32 KB in: Chrome plays nothing of a smaller piece of a file.
 */
export const CLIP_SECOND_PART_AT = 32_768;

/**
 * Answers the media's direct stream with a 60-second, 64x36 black H.264 MP4
 * (no audio, every frame a keyframe) in byte ranges, so the element plays and
 * seeks for real.
 */
export async function serveClip(page: Page, media: E2EMedia) {
  // HLS stays held; the stream route below, added later, wins over the
  // held one. Without a 206 the browser cannot seek the file at all.
  await holdMediaRequests(page, media);
  await page.route(`**${mediaApiPath(media)}/stream*`, async route => {
    const range = /^bytes=(\d+)-(\d*)$/.exec(route.request().headers().range ?? "");
    const start = range ? Number(range[1]) : 0;
    const end = Math.min(range?.[2] ? Number(range[2]) : clip.length - 1, clip.length - 1);
    if (start > end) {
      await route.fulfill({
        status: 416,
        headers: { "Content-Range": `bytes */${clip.length}` },
      });
      return;
    }
    await route.fulfill({
      status: range ? 206 : 200,
      contentType: "video/mp4",
      headers: {
        "Accept-Ranges": "bytes",
        ...(range && { "Content-Range": `bytes ${start}-${end}/${clip.length}` }),
      },
      body: clip.subarray(start, end + 1),
    });
  });
}

/**
 * Every request for `pathname`, whether or not a route handler answers it, so
 * a test can prove the stream was (or was not) asked for.
 */
export function trackStreamRequests(page: Page, pathname: string) {
  const streamRequests: string[] = [];
  page.on("request", request => {
    if (new URL(request.url()).pathname === pathname) {
      streamRequests.push(request.url());
    }
  });
  return streamRequests;
}

/**
 * A movie or a TV episode under test. Movies and episodes expose the same
 * playback endpoints under different prefixes and play on different routes;
 * the helpers below resolve both from this pair.
 */
export type E2EMedia =
  | { kind: "movie"; id: number }
  | { kind: "episode"; id: number };

export function mediaApiPath(media: E2EMedia) {
  return media.kind === "movie"
    ? `/api/movies/${media.id}`
    : `/api/shows/episodes/${media.id}`;
}

/**
 * The player route for the media. An episode's route carries its show id,
 * which only the episode's playback header knows.
 */
export async function mediaPlayPath(page: Page, media: E2EMedia) {
  if (media.kind === "movie") return `/movies/${media.id}/play`;

  const header = await getApiData<{ show: { id: number } }>(
    page.context().request,
    mediaApiPath(media),
  );
  return `/tv-shows/${header.show.id}/episodes/${media.id}/play`;
}

export function fetchTechnicalDetails<T>(page: Page, media: E2EMedia) {
  return getApiData<T>(
    page.context().request,
    `${mediaApiPath(media)}/technical-details`,
  );
}

/**
 * The server answers 200 whenever the media exists, whether or not progress
 * was saved, so anything else means the configured id is wrong.
 */
export async function clearWatchProgress(page: Page, media: E2EMedia) {
  const response = await page.context().request.delete(
    `${mediaApiPath(media)}/watch-progress`,
    { failOnStatusCode: false },
  );
  expect(response.status(), `clear watch progress for ${mediaApiPath(media)}`).toBe(200);
}

/**
 * Leaves a player the way closing its tab would. An HLS player stops its
 * transcode session on `pagehide`, but a page Playwright closes never gets
 * one, so the session would hold its transcode permit until the server's
 * idle timeout reaps it minutes later, while the next test waits for a
 * permit. Navigating away fires `pagehide`. The stop leaves as a keepalive
 * request from the unloading page, which Playwright does not report, so this
 * cannot wait for it: the server's log shows it land, and the page's side is
 * held in vitest (movie-play-route.test.tsx, "movie play route HLS session").
 * Real-media describes call it after every test, failed ones included.
 */
export async function leavePlayer(page: Page) {
  if (page.isClosed() || !new URL(page.url()).pathname.endsWith("/play")) return;
  await page.goto("about:blank");
}

/**
 * Budgets for the opt-in real-media suites, which wait on ffmpeg and real
 * decoding. `test` is applied per describe so the suites keep it whatever
 * the config default is; `response` bounds each manifest, segment and
 * playback wait.
 */
export function realMediaTimeouts() {
  return {
    test: intEnv("E2E_HLS_TEST_TIMEOUT_MS", 600_000),
    response: intEnv("E2E_HLS_RESPONSE_TIMEOUT_MS", 240_000),
  };
}

// Both waits throw on MediaError rather than polling until the timeout: a
// decode or source failure can never satisfy the condition, so reporting the
// error code straight away beats a "waitForFunction timed out" after the
// suite's several-minute budget. Every lookup goes through
// document.querySelector so a page with more than one <video> cannot trip
// Playwright's strict-mode locator check partway through.
export async function expectVideoAdvances(page: Page, timeout: number) {
  await page.waitForFunction(
    () => {
      const video = document.querySelector("video");
      if (video instanceof HTMLVideoElement && video.error) {
        throw new Error(
          `media error ${video.error.code}: ${video.error.message || "no message"}`,
        );
      }
      return (
        video instanceof HTMLVideoElement &&
        video.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA &&
        Number.isFinite(video.duration) &&
        video.duration > 0
      );
    },
    undefined,
    { timeout },
  );

  const currentTime = await page.evaluate(
    () => document.querySelector("video")?.currentTime ?? 0,
  );

  await page.waitForFunction(
    previousTime => {
      const video = document.querySelector("video");
      if (video instanceof HTMLVideoElement && video.error) {
        throw new Error(
          `media error ${video.error.code}: ${video.error.message || "no message"}`,
        );
      }
      return (
        video instanceof HTMLVideoElement &&
        !video.paused &&
        video.currentTime >= Number(previousTime) + 2
      );
    },
    currentTime,
    { timeout },
  );
}
