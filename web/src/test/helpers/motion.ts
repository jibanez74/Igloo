// Locators for the three-stage entrance stagger the detail pages share
// (movie, show, album, musician). The wrappers are plain divs carrying the
// animation utilities, so there is no role or label to query them by.

import { act, waitFor } from "@testing-library/react";
import { expect } from "vitest";
import { DETAIL_PAGE_CONTENT_ENTER_CLASS } from "@/lib/constants";

/**
 * The utilities every staggered detail-page wrapper carries. Matched as a
 * set: the order of classes in a string is the linter's, not a contract.
 */
const DETAIL_PAGE_ANIMATION_MARKERS = [
  "animate-in",
  "fade-in",
  "slide-in-from-bottom-2",
];

export function getDetailMotionWrappers(container: HTMLElement) {
  return Array.from(container.querySelectorAll("div")).filter(element =>
    DETAIL_PAGE_ANIMATION_MARKERS.every(marker =>
      element.classList.contains(marker),
    ),
  );
}

/** The second stage of the stagger. */
export function getHeroMotionWrapper(container: HTMLElement) {
  return getDetailMotionWrappers(container).find(element =>
    element.className.includes("delay-75"),
  );
}

/** The third stage of the stagger. */
export function getLowerMotionWrapper(container: HTMLElement) {
  return getDetailMotionWrappers(container).find(element =>
    element.className.includes("delay-150"),
  );
}

/**
 * An undelayed backdrop, then the hero and the lower section at 75 and 150
 * ms. `exactBackdrop`: the backdrop wrapper carries the enter class and
 * nothing else.
 */
export function expectThreeStageStagger(
  container: HTMLElement,
  { exactBackdrop = false } = {},
) {
  const wrappers = getDetailMotionWrappers(container);
  const heroWrapper = getHeroMotionWrapper(container);
  const lowerWrapper = getLowerMotionWrapper(container);

  expect(wrappers).toHaveLength(3);
  expect(
    wrappers.find(
      element =>
        element !== heroWrapper &&
        element !== lowerWrapper &&
        (exactBackdrop
          ? element.className === DETAIL_PAGE_CONTENT_ENTER_CLASS
          : element.className.startsWith(DETAIL_PAGE_CONTENT_ENTER_CLASS) &&
            !element.className.includes("delay-")),
    ),
  ).toBeDefined();
  expect(heroWrapper?.className).toContain("delay-75 motion-reduce:delay-0");
  expect(lowerWrapper?.className).toContain("delay-150 motion-reduce:delay-0");
}

/**
 * Navigates to another item on the same route and expects a new hero
 * wrapper, so the stagger plays again. `expectNext` asserts the new page.
 */
export async function expectStaggerReplay(
  container: HTMLElement,
  navigate: () => Promise<unknown>,
  expectNext: () => void,
) {
  const firstHeroWrapper = getHeroMotionWrapper(container);
  expect(firstHeroWrapper).toBeDefined();

  await act(async () => {
    await navigate();
  });
  await waitFor(expectNext);

  const secondHeroWrapper = getHeroMotionWrapper(container);
  expect(secondHeroWrapper).toBeDefined();
  expect(secondHeroWrapper).not.toBe(firstHeroWrapper);
}
