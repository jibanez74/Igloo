// jsdom shims that individual suites need to vary per test, unlike the global
// ones in src/test/setup.ts. `restoreMocks`/`unstubGlobals` in vite.config.ts
// undo spies and stubbed globals between tests, but `Object.defineProperty`
// writes are not tracked, so matchMedia callers must restore it themselves.

import { act } from "@testing-library/react";
import { expect, vi } from "vitest";
import { LIVE_ANNOUNCE_DELAY_MS } from "@/lib/constants";

const realMatchMedia = window.matchMedia;
const realMediaSession = Object.getOwnPropertyDescriptor(navigator, "mediaSession");
const realMediaMetadata = Object.getOwnPropertyDescriptor(globalThis, "MediaMetadata");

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

/** Stubs the MediaError code constants the player's error handler reads; jsdom has none. */
export function stubMediaError() {
  vi.stubGlobal("MediaError", {
    MEDIA_ERR_ABORTED: 1,
    MEDIA_ERR_NETWORK: 2,
    MEDIA_ERR_DECODE: 3,
    MEDIA_ERR_SRC_NOT_SUPPORTED: 4,
  });
}

/** Gives `video` a MediaError with `code`, without firing anything. */
export function setMediaError(video: HTMLElement, code: number) {
  Object.defineProperty(video, "error", { configurable: true, value: { code } });
}

/** Gives `video` a MediaError with `code` and fires its error event inside act. */
export function fireMediaError(video: HTMLElement, code: number) {
  setMediaError(video, code);
  act(() => {
    video.dispatchEvent(new Event("error"));
  });
}

export type MockMediaSession = {
  metadata: unknown;
  playbackState: string;
  setActionHandler: ReturnType<typeof vi.fn>;
  setPositionState: ReturnType<typeof vi.fn>;
};

/**
 * Installs and returns a navigator.mediaSession whose methods are spies. Pair
 * with `restoreMediaSession` in `afterEach`.
 */
export function mockMediaSession(): MockMediaSession {
  const mediaSession: MockMediaSession = {
    metadata: null,
    playbackState: "none",
    setActionHandler: vi.fn(),
    setPositionState: vi.fn(),
  };
  Object.defineProperty(navigator, "mediaSession", {
    configurable: true,
    value: mediaSession,
  });
  return mediaSession;
}

/**
 * The setPositionState reports, without the argument-less calls that clear
 * the timeline when a player takes the session over.
 */
export function positionReports(mediaSession: MockMediaSession) {
  return mediaSession.setPositionState.mock.calls.filter(call => call.length > 0);
}

/** Puts back the navigator.mediaSession and MediaMetadata found at import. */
export function restoreMediaSession() {
  for (const [object, key, descriptor] of [
    [navigator, "mediaSession", realMediaSession],
    [globalThis, "MediaMetadata", realMediaMetadata],
  ] as const) {
    if (descriptor) Object.defineProperty(object, key, descriptor);
    else Reflect.deleteProperty(object, key);
  }
}

/**
 * Deletes the Fullscreen API members a test defined on HTMLElement.prototype
 * and document. jsdom implements none of them, so this restores it.
 */
export function removeFullscreenStubs() {
  Reflect.deleteProperty(HTMLElement.prototype, "requestFullscreen");
  for (const key of ["exitFullscreen", "fullscreenEnabled", "fullscreenElement"]) {
    Reflect.deleteProperty(document, key);
  }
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
