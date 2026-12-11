// jsdom shims that individual suites need to vary per test, unlike the global
// ones in src/test/setup.ts. `restoreMocks`/`unstubGlobals` in vite.config.ts
// undo spies and stubbed globals between tests, but `Object.defineProperty`
// writes are not tracked, so matchMedia callers must restore it themselves.

import { act } from "@testing-library/react";
import { expect, vi } from "vitest";
import { LIVE_ANNOUNCE_DELAY_MS } from "@/lib/constants";

const realMatchMedia = window.matchMedia;

/**
 * Makes `(prefers-reduced-motion: reduce)` answer `prefersReducedMotion` and
 * every other query answer false. Pair with `restoreMatchMedia` in `afterEach`.
 */
export function setReducedMotionPreference(prefersReducedMotion: boolean) {
  setMatchingMediaQueries(
    ...(prefersReducedMotion ? ["(prefers-reduced-motion: reduce)"] : []),
  );
}

/**
 * Makes the given media queries match and every other query not. Pair with
 * `restoreMatchMedia` in `afterEach`.
 */
export function setMatchingMediaQueries(...queries: string[]) {
  Object.defineProperty(window, "matchMedia", {
    writable: true,
    value: vi.fn().mockImplementation((query: string) => ({
      matches: queries.includes(query),
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    })),
  });
}

/** Puts back the matchMedia installed by setup.ts. */
export function restoreMatchMedia() {
  Object.defineProperty(window, "matchMedia", {
    writable: true,
    value: realMatchMedia,
  });
}

/**
 * Stubs the media transport methods jsdom does not implement. Returns nothing:
 * `restoreMocks` puts the prototype methods back after each test.
 */
export function stubMediaElement() {
  vi.spyOn(window.HTMLMediaElement.prototype, "load").mockImplementation(
    () => {},
  );
  vi.spyOn(window.HTMLMediaElement.prototype, "play").mockImplementation(() =>
    Promise.resolve(),
  );
  vi.spyOn(window.HTMLMediaElement.prototype, "pause").mockImplementation(
    () => {},
  );
}

/**
 * Asserts that `element` carries none of `classNames`.
 *
 * `expect(element).not.toHaveClass("a", "b")` does not say that: jest-dom
 * negates "has all of them", so it passes as soon as one class is missing,
 * and a regression that brings one of the others back goes unnoticed.
 */
export function expectNoClass(
  element: Element | null | undefined,
  ...classNames: string[]
) {
  for (const className of classNames) {
    expect(element, `must not have ${className}`).not.toHaveClass(className);
  }
}

/**
 * Lets LiveAnnouncer's delay pass on the real clock, so a test can assert that
 * an announcement did not land: one that was coming has landed by then.
 */
export async function waitOutLiveAnnounceDelay() {
  await act(
    () => new Promise(resolve => setTimeout(resolve, LIVE_ANNOUNCE_DELAY_MS + 50)),
  );
}

/**
 * Resolves after the next animation frame. A focus move deferred by one
 * `requestAnimationFrame` (focusDialogRestoreTarget) has run by then.
 */
export async function nextAnimationFrame() {
  await act(() => new Promise<void>(resolve => requestAnimationFrame(() => resolve())));
}
