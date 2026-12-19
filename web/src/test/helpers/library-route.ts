import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import {
  CONTENT_FADE_TRANSITION_MS,
  MOTION_SECTION_ENTER_CLASS,
  MOTION_SECTION_ENTER_DELAYED_CLASS,
} from "@/lib/constants";
import { setReducedMotionPreference } from "./dom";

type LibraryRoute = {
  /** Names the describe block: "movies", "tv shows", "music". */
  name: string;
  /** Stubs the route's API and renders it on its first tab. */
  render: () => Promise<unknown>;
  heading: string;
  /** The statistics region's accessible name. */
  stats: string;
  firstTab: string;
  /** Text the first tab shows as soon as the route has rendered, if checked. */
  firstTabText?: string;
  otherTab: string;
  /** Finds what `otherTab` shows once it has loaded. */
  otherTabContent: () => HTMLElement;
};

// The library routes (movies, TV shows, music) share their header and tab
// motion: one set of tests, run by each route's own test file.
export function describeLibraryRouteMotion(route: LibraryRoute) {
  describe(`${route.name} route motion`, () => {
    it("switches tabs without waiting when reduced motion is enabled", async () => {
      setReducedMotionPreference(true);
      const user = userEvent.setup();
      const setTimeoutSpy = vi.spyOn(window, "setTimeout");

      await route.render();

      if (route.firstTabText) {
        expect(screen.getByText(route.firstTabText)).toBeInTheDocument();
      }

      await user.click(screen.getByRole("tab", { name: route.otherTab }));

      await waitFor(() => {
        expect(route.otherTabContent()).toBeInTheDocument();
      });
      expect(
        setTimeoutSpy.mock.calls.some(([, delay]) => delay === CONTENT_FADE_TRANSITION_MS),
      ).toBe(false);
    });

    it("applies section entrance contracts without changing tab panel fade behavior", async () => {
      await route.render();

      const heading = await screen.findByRole("heading", { name: route.heading });
      const stats = screen.getByRole("region", { name: route.stats });
      const tabsRoot = screen.getByRole("tablist").closest('[data-slot="tabs"]');

      expect(heading.closest("header")?.className).toContain(MOTION_SECTION_ENTER_CLASS);
      // The counts and the More menu sit in the header's own row, so they
      // arrive with the title and not as a row of their own after it.
      expect(stats.closest("header")).toBe(heading.closest("header"));
      expect(
        within(heading.closest("header")!).getByRole("button", { name: "More options" }),
      ).toBeInTheDocument();
      expect(tabsRoot?.className).toContain(MOTION_SECTION_ENTER_DELAYED_CLASS);
      expect(
        screen.getByRole("tabpanel", { name: route.firstTab }).firstElementChild?.className,
      ).toContain(MOTION_SECTION_ENTER_CLASS);
    });
  });
}
