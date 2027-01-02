import "@testing-library/jest-dom/vitest";
import { cleanup, configure } from "@testing-library/react";
import { format } from "node:util";
import { afterAll, afterEach, beforeEach, onTestFinished, vi } from "vitest";
import { trackTimers } from "./helpers/leftover-timers";
import { settleRouters, trackedRouters } from "./helpers/settle-routers";

// Route and dialog tests await React.lazy chunks whose first import pays a cold
// Vite transform, which on CI runners routinely outlasts testing-library's 1s
// default for findBy*/waitFor, and on a heavily loaded machine outlasted 5s.
// Mirrors the testTimeout headroom set for the same reason in vite.config.ts.
configure({ asyncUtilTimeout: 10000 });

// Any console.error or console.warn fails the test: React's act and key
// warnings, and apiRequest's warning for a request nothing answered, would
// otherwise only print. A test that expects one silences it with
// vi.spyOn(console, …).mockImplementation and asserts on that spy.
const violations: string[] = [];
for (const level of ["error", "warn"] as const) {
  console[level] = (...args: unknown[]) => {
    violations.push(`console.${level}: ${format(...args)}`);
  };
}

// jsdom starts forwarding to the original console before Vitest installs its
// own. Replace just these forwards and look up each method at call time for spies.
declare const jsdom: {
  virtualConsole: {
    removeAllListeners(event: string): void;
    forwardTo(target: Pick<Console, "error" | "warn">): void;
  };
};
for (const event of ["error", "warn", "jsdomError"]) {
  jsdom.virtualConsole.removeAllListeners(event);
}
jsdom.virtualConsole.forwardTo({
  error: (...args: unknown[]) => console.error(...args),
  warn: (...args: unknown[]) => console.warn(...args),
});

// jsdom's own fetch can reach nothing, so a request no stub answers would only
// show up as a network-error envelope; it fails the test instead. Assigned,
// not stubbed: vitest's unstub after each test restores this baseline.
globalThis.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
  const url = input instanceof Request ? input.url : String(input);
  violations.push(`request no fetch stub answered: ${init?.method ?? "GET"} ${url}`);
  return Promise.reject(new TypeError("fetch is not stubbed in this test"));
};

function failOnViolations(when: string) {
  const found = violations.splice(0);
  if (found.length > 0) throw new Error(`${when}:\n${found.join("\n\n")}`);
}

// Output that lands between tests (a late promise) belongs to no test; the
// file fails for it once its tests are done.
const betweenTests: string[] = [];
beforeEach(() => {
  betweenTests.push(...violations.splice(0));
  // Registered first, so it runs after the test's own onTestFinished callbacks.
  onTestFinished(() => {
    failOnViolations("During this test");
  });
});

// Runs after each file's own afterEach hooks. A test with no router cleans up
// without a wait, in the same tick as before. The hook's own limit has to
// outlast the wait for the routers, up to 15s under a fake clock, or a bare
// hook timeout would replace the message that names the route.
afterEach(async () => {
  try {
    if (trackedRouters.size > 0) await settleRouters();
  } finally {
    vi.useRealTimers();
    cleanup();
    vi.clearAllMocks();
    // The music player keeps its volume here, so a mute must not outlive its test.
    window.localStorage.clear();
  }
}, 30000);

// A timer still pending when a file ends must not fire after vitest has
// taken `window` and `document` away (helpers/leftover-timers.ts).
const timers = trackTimers();
afterAll(() => {
  timers.clearLeftovers();
  betweenTests.push(...violations.splice(0));
  if (betweenTests.length > 0) {
    throw new Error(`Between this file's tests:\n${betweenTests.join("\n\n")}`);
  }
});

// jsdom lays nothing out, so each of the following is a stub. It has its own
// matchMedia since 31.1, which answers for a fixed 1024 x 768 screen; the stub
// matches nothing until a test says so.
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
