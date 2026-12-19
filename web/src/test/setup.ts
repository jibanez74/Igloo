import "@testing-library/jest-dom/vitest";
import { cleanup, configure } from "@testing-library/react";
import { format } from "node:util";
import { afterAll, afterEach, beforeEach, vi } from "vitest";
import { trackTimers } from "./helpers/leftover-timers";

// Route and dialog tests await React.lazy chunks whose first import pays a cold
// Vite transform, which on CI runners routinely outlasts testing-library's 1s
// default for findBy*/waitFor, and on a heavily loaded machine outlasted 5s.
// Mirrors the testTimeout headroom set for the same reason in vite.config.ts.
configure({ asyncUtilTimeout: 10000 });

// Any console.error or console.warn fails the test: React's act and key
// warnings, and apiRequest's warning for a request nothing answered, would
// otherwise only print. A test that expects one silences it with
// vi.spyOn(console, …).mockImplementation and asserts on that spy.
const consoleCalls: string[] = [];
for (const level of ["error", "warn"] as const) {
  const print = console[level];
  console[level] = (...args: unknown[]) => {
    consoleCalls.push(`console.${level}: ${format(...args)}`);
    print(...args);
  };
}

// jsdom's own fetch can reach nothing, so a request no stub answers only shows
// up as a network-error envelope. Until a test stubs fetch (stubApi), it
// fails the test instead; vitest unstubs globals before each test.
const unstubbedRequests: string[] = [];
beforeEach(() => {
  vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) => {
    const url = input instanceof Request ? input.url : String(input);
    unstubbedRequests.push(`${init?.method ?? "GET"} ${url}`);
    return Promise.reject(new TypeError("fetch is not stubbed in this test"));
  });
});

// Runs after each file's own afterEach hooks.
afterEach(() => {
  vi.useRealTimers();
  cleanup();
  vi.clearAllMocks();
  // The music player keeps its volume here, so a mute must not outlive its test.
  window.localStorage.clear();

  const requests = unstubbedRequests.splice(0);
  const calls = consoleCalls.splice(0);
  if (requests.length > 0) {
    throw new Error(`Requests no fetch stub answered:\n${requests.join("\n")}`);
  }
  if (calls.length > 0) {
    throw new Error(`Unexpected console output:\n${calls.join("\n\n")}`);
  }
});

// A timer still pending when a file ends must not fire after vitest has
// taken `window` and `document` away (helpers/leftover-timers.ts).
const timers = trackTimers();
afterAll(() => {
  timers.clearLeftovers();
});

// jsdom implements none of the following, so each is a stub rather than a
// fallback: matchMedia, scrollIntoView, scrollTo, and ResizeObserver are all
// undefined under jsdom 29.
Object.defineProperty(window, "matchMedia", {
  writable: true,
  value: vi.fn().mockImplementation((query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    addListener: vi.fn(),
    removeListener: vi.fn(),
    dispatchEvent: vi.fn(),
  })),
});

window.HTMLElement.prototype.scrollIntoView = vi.fn();

// Route transitions and list virtualization call scrollTo; jsdom logs a loud
// "Not implemented" for it otherwise.
Object.defineProperty(window, "scrollTo", {
  writable: true,
  value: vi.fn(),
});

// jsdom's canPlayType answers "" for everything, which would make the
// direct-play probe refuse every file in unit tests. Answer "" for native HLS
// manifests (jsdom has no MediaSource, so anything else would make
// browserCapabilities.nativeHls true and move the player off its hls.js path)
// and "probably" otherwise (so the static direct-play rules stay decisive).
// Tests of the detection itself pass their own environment to
// detectBrowserCapabilities.
window.HTMLMediaElement.prototype.canPlayType = (type: string) =>
  type.toLowerCase().includes("mpegurl") ? "" : "probably";

// jsdom has no `error`; a browser reports null until a load fails.
Object.defineProperty(window.HTMLMediaElement.prototype, "error", {
  configurable: true,
  get: () => null,
});

class ResizeObserverMock {
  observe = vi.fn();
  unobserve = vi.fn();
  disconnect = vi.fn();
}

Object.defineProperty(window, "ResizeObserver", {
  writable: true,
  value: ResizeObserverMock,
});
Object.defineProperty(globalThis, "ResizeObserver", {
  writable: true,
  value: ResizeObserverMock,
});
