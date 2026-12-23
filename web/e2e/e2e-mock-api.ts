import type { Page, Route } from "@playwright/test";
import type { AuthUser } from "../src/types/user";
import { authUser } from "../src/test/helpers/fixtures";
import { apiResponse, fulfillIdleScanStatus, fulfillJSON } from "./e2e-api";

// One catch-all `**/api/**` route for the specs that stub every request
// themselves rather than reaching mock-api-server.ts. It answers what the
// authenticated shell asks for on every page, hands the rest to the spec, and
// records anything the spec did not expect; the shared `test` (e2e-test.ts)
// fails the test at teardown if anything was recorded.

type MockApiRequest = {
  route: Route;
  url: URL;
  method: string;
};

/** A body sent as is, with its own status, instead of the success envelope. */
class MockApiReply {
  readonly body: unknown;
  readonly status: number;

  constructor(body: unknown, status: number) {
    this.body = body;
    this.status = status;
  }
}

export function apiReply(body: unknown, status = 200) {
  return new MockApiReply(body, status);
}

/**
 * A `routes` answer: data for the success envelope, an `apiReply`, or a
 * function of the request returning either.
 */
type MockApiRoute =
  | ((request: MockApiRequest) => unknown)
  | object
  | string
  | number
  | boolean
  | null;

type MockApiOptions = {
  /** Overrides for the signed-in user. Admins also get the scan-status polls. */
  user?: Partial<AuthUser>;
  /**
   * Answers by pathname, keyed `"/path"` for a GET or `"METHOD /path"`;
   * checked before `handle`.
   */
  routes?: Record<string, MockApiRoute>;
  /** Answers one request and returns true, or returns false to leave it unexpected. */
  handle?: (request: MockApiRequest) => Promise<boolean>;
};

const PLACEHOLDER_IMAGE_PREFIXES = [
  "/api/tmdb/images/",
  "/api/youtube/thumbnails/",
  "/api/static/",
];

const PLACEHOLDER_IMAGE = `<svg xmlns="http://www.w3.org/2000/svg" width="160" height="240" viewBox="0 0 160 240"><rect width="160" height="240" fill="#f59e0b"/><rect x="14" y="14" width="132" height="212" rx="12" fill="#0f172a"/><circle cx="80" cy="78" r="26" fill="#f8fafc"/><rect x="34" y="146" width="92" height="14" rx="7" fill="#f8fafc"/><rect x="42" y="170" width="76" height="10" rx="5" fill="#fbbf24"/></svg>`;

// One list for the running test: specs run one at a time (workers: 1), and
// the shared `test` drains it before and after each test.
const unexpectedApiRequests: string[] = [];

/** Returns the requests no catch-all expected since the last call, and forgets them. */
export function takeUnexpectedApiRequests() {
  return unexpectedApiRequests.splice(0);
}

export async function mockApi(
  page: Page,
  { user = {}, routes = {}, handle }: MockApiOptions = {},
) {
  await page.route("**/api/**", async route => {
    const url = new URL(route.request().url());
    const method = route.request().method();

    if (method === "GET") {
      if (PLACEHOLDER_IMAGE_PREFIXES.some(prefix => url.pathname.startsWith(prefix))) {
        await route.fulfill({
          status: 200,
          contentType: "image/svg+xml",
          body: PLACEHOLDER_IMAGE,
        });
        return;
      }

      if (url.pathname === "/api/auth/user") {
        await fulfillJSON(route, authUser(user));
        return;
      }

      if (url.pathname === "/api/notifications/unread-count") {
        await fulfillJSON(route, apiResponse({ unread_count: 0 }));
        return;
      }

      if (user.is_admin && (await fulfillIdleScanStatus(route, url.pathname))) {
        return;
      }
    }

    const key = method === "GET" && url.pathname in routes
      ? url.pathname
      : `${method} ${url.pathname}`;
    if (key in routes) {
      const answer = routes[key];
      const data: unknown = await (typeof answer === "function"
        ? answer({ route, url, method })
        : answer);
      if (data instanceof MockApiReply) await fulfillJSON(route, data.body, data.status);
      else await fulfillJSON(route, apiResponse(data));
      return;
    }

    if (handle && (await handle({ route, url, method }))) {
      return;
    }

    const message = `Unexpected API request: ${method} ${url.pathname}${url.search}`;
    unexpectedApiRequests.push(message);
    await fulfillJSON(route, { error: true, message }, 500);
  });
}

/**
 * A `mockApi` handler for the audio stream a started queue requests: playback
 * itself is not under test, the request just must not count as unexpected.
 */
export async function fulfillEmptyTrackStream({
  route,
  url,
  method,
}: MockApiRequest) {
  if (method !== "GET" || !/^\/api\/music\/tracks\/\d+\/stream$/.test(url.pathname)) {
    return false;
  }

  await route.fulfill({ status: 200, contentType: "audio/flac", body: Buffer.alloc(0) });
  return true;
}

/** A silent WAV: 8-bit mono at 8 kHz. */
export function silentWav(durationSec: number) {
  const sampleRate = 8_000;
  const dataSize = sampleRate * durationSec;
  const wav = Buffer.alloc(44 + dataSize, 128);
  wav.write("RIFF", 0);
  wav.writeUInt32LE(36 + dataSize, 4);
  wav.write("WAVEfmt ", 8);
  wav.writeUInt32LE(16, 16);
  wav.writeUInt16LE(1, 20); // PCM
  wav.writeUInt16LE(1, 22); // channels
  wav.writeUInt32LE(sampleRate, 24);
  wav.writeUInt32LE(sampleRate, 28); // bytes per second
  wav.writeUInt16LE(1, 32); // bytes per sample
  wav.writeUInt16LE(8, 34); // bits per sample
  wav.write("data", 36);
  wav.writeUInt32LE(dataSize, 40);
  return wav;
}
