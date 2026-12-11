import { afterEach, expect } from "vitest";
import { jsonResponse, requestURL } from "./api";
import { authUser } from "./fixtures";

// The app reads a rejected fetch as a network error, so an unexpected request
// would not fail the test by itself; each test checks the list when it ends.
const unexpected: string[] = [];
afterEach(() => {
  expect(unexpected.splice(0), "requests the home shell does not answer").toEqual([]);
});

/**
 * An authenticated Home page with empty libraries and no notifications. Any
 * other request is rejected and fails the test.
 */
export function homeShellResponse(input: RequestInfo | URL) {
  const url = requestURL(input);
  switch (url) {
    case "/api/auth/user":
      return jsonResponse(authUser());
    case "/api/watch-rooms":
      return jsonResponse({ error: false, data: { rooms: [] } });
    case "/api/continue-watching":
      return jsonResponse({ error: false, data: { items: [] } });
    case "/api/movies/latest":
    case "/api/tmdb/movies/in-theaters":
      return jsonResponse({ error: false, data: { movies: [] } });
    case "/api/shows/latest":
      return jsonResponse({ error: false, data: { shows: [] } });
    case "/api/music/albums/latest":
      return jsonResponse({ error: false, data: { albums: [] } });
    case "/api/notifications/unread-count":
      return jsonResponse({ error: false, data: { unread_count: 0 } });
    default:
      unexpected.push(url);
      return Promise.reject(new TypeError(`Unexpected request: ${url}`));
  }
}
