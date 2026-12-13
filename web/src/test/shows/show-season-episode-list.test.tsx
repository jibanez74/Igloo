import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import ShowSeasonEpisodeList from "@/components/shows/ShowSeasonEpisodeList";
import { CONTINUE_WATCHING_KEY, EPISODE_KEY } from "@/lib/constants";
import {
  type StubApiRoute,
  countFetchRequests,
  deferredResponse,
  jsonResponse,
  stubApi,
} from "../helpers/api";
import { nullableFloat64 } from "../helpers/fixtures";
import { renderWithQueryClient } from "../helpers/render";
import { linkSearch } from "../helpers/router-link-mock";
import {
  SHOW_ID,
  episode,
  episodeTmdbCandidates,
  seasonEpisodes,
} from "../helpers/show-details";

const showActionFailedMock = vi.fn();

// The rows link into the episode player; the component is rendered without a
// router here, so Link becomes a plain anchor that keeps the resolved href.
vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
);

vi.mock("@/lib/toast-helpers", async () => {
  const actual =
    await vi.importActual<typeof import("@/lib/toast-helpers")>(
      "@/lib/toast-helpers",
    );

  return {
    ...actual,
    showActionFailed: (...args: unknown[]) => showActionFailedMock(...args),
  };
});

function seasonWithProgress() {
  const season = seasonEpisodes(1);
  return {
    ...season,
    episodes: [
      episode(1, 1, {
        progress_sec: nullableFloat64(1200),
        duration_sec: nullableFloat64(2700),
      }),
      episode(1, 2, { watched: true }),
    ],
  };
}

const WATCHED_E1 = "PUT /api/shows/episodes/70101/watch-progress/watched";
const WATCHED_E2 = "PUT /api/shows/episodes/70102/watch-progress/watched";

/** Serves season `seasonNumber`'s episodes; the list renders without a session. */
function stubSeason(
  seasonNumber: number,
  season: StubApiRoute,
  routes: Record<string, StubApiRoute> = {},
) {
  return stubApi(
    {
      [`/api/shows/${SHOW_ID}/seasons/${seasonNumber}/episodes`]: season,
      ...routes,
    },
    { user: null },
  );
}

/**
 * jsdom runs no CSS animations, so Radix unmounts a closed menu or dialog at
 * once. This gives the ones matching `selector` an exit animation that lasts
 * until `endExitAnimation`.
 */
function holdExitAnimations(selector: string) {
  const realGetComputedStyle = window.getComputedStyle.bind(window);
  vi.spyOn(window, "getComputedStyle").mockImplementation((element, pseudo) => {
    const style = realGetComputedStyle(element, pseudo);
    if (!element.matches(selector)) return style;
    return new Proxy(style, {
      get: (target, property) => {
        if (property === "animationName") {
          return element.getAttribute("data-state") === "closed" ? "exit" : "none";
        }
        const value: unknown = Reflect.get(target, property);
        return typeof value === "function" ? value.bind(target) : value;
      },
    });
  });
}

function endExitAnimation(element: HTMLElement) {
  const event = new Event("animationend", { bubbles: true });
  Object.defineProperty(event, "animationName", { value: "exit" });
  act(() => {
    element.dispatchEvent(event);
  });
}

describe("ShowSeasonEpisodeList", () => {
  it("links every row to its episode player", async () => {
    stubSeason(1, seasonEpisodes(1));

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    const play = await screen.findByRole("link", {
      name: "Play S1 E2 S1 Episode 2",
    });
    expect(play).toHaveAttribute(
      "href",
      `/tv-shows/${SHOW_ID}/episodes/70102/play`,
    );
    expect(linkSearch(play)).toEqual({ start: 0, audio_track: 0 });
  });

  it("gives each row a More actions menu for an admin only", async () => {
    const user = userEvent.setup();
    stubSeason(1, seasonEpisodes(1));

    const { rerender } = renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );
    await screen.findByRole("link", { name: "Play S1 E2 S1 Episode 2" });
    expect(
      screen.queryByRole("button", { name: /More actions/ }),
    ).not.toBeInTheDocument();

    rerender(<ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} isAdmin />);
    expect(
      screen.getAllByRole("button", { name: /More actions/ }).map(button =>
        button.getAttribute("aria-label"),
      ),
    ).toEqual(["More actions for S1 E1", "More actions for S1 E2"]);

    await user.click(screen.getByRole("button", { name: "More actions for S1 E1" }));
    expect(
      within(await screen.findByRole("menu"))
        .getAllByRole("menuitem")
        .map(item => item.textContent),
    ).toEqual(["Fix Match…"]);
  });

  it("leaves focus in the Fix Match dialog when its menu finishes closing", async () => {
    const user = userEvent.setup();
    stubSeason(1, seasonEpisodes(1), {
      "/api/shows/episodes/70102/tmdb-candidates": episodeTmdbCandidates(),
    });

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} isAdmin />,
    );
    const trigger = await screen.findByRole("button", {
      name: "More actions for S1 E2",
    });
    await user.click(trigger);
    const menu = await screen.findByRole("menu");
    const focusTrigger = vi.spyOn(trigger, "focus");
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));

    const title = await screen.findByRole("heading", { name: "Fix Episode Match" });
    await waitFor(() => expect(title).toHaveFocus());
    // The element, not its role: the open dialog hides the menu from queries.
    await waitFor(() => expect(menu).not.toBeInTheDocument());
    // The closed menu hands focus back from a timer.
    await act(() => new Promise(resolve => setTimeout(resolve, 0)));

    expect(focusTrigger).not.toHaveBeenCalled();
    expect(title).toHaveFocus();
  });

  it("lets the dialog return focus when it closes before the menu has faded out", async () => {
    const user = userEvent.setup();
    holdExitAnimations('[role="menu"], [role="dialog"]');
    stubSeason(1, seasonEpisodes(1), {
      "/api/shows/episodes/70102/tmdb-candidates": episodeTmdbCandidates(),
    });

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} isAdmin />,
    );
    const trigger = await screen.findByRole("button", {
      name: "More actions for S1 E2",
    });
    await user.click(trigger);
    const menu = await screen.findByRole("menu");
    const focusTrigger = vi.spyOn(trigger, "focus");
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));
    const dialog = await screen.findByRole("dialog", { name: "Fix Episode Match" });
    await user.keyboard("{Escape}");
    expect(dialog).toHaveAttribute("data-state", "closed");

    // The menu is gone first, while the dialog still fades out over the page.
    expect(menu).toHaveAttribute("data-state", "closed");
    endExitAnimation(menu);
    expect(menu).not.toBeInTheDocument();
    await act(() => new Promise(resolve => setTimeout(resolve, 0)));
    expect(dialog).toBeInTheDocument();
    expect(focusTrigger).not.toHaveBeenCalled();

    endExitAnimation(dialog);
    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("returns focus from a menu reopened while it was still fading out", async () => {
    const user = userEvent.setup();
    holdExitAnimations('[role="menu"], [role="dialog"]');
    stubSeason(1, seasonEpisodes(1), {
      "/api/shows/episodes/70102/tmdb-candidates": episodeTmdbCandidates(),
    });

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} isAdmin />,
    );
    const trigger = await screen.findByRole("button", {
      name: "More actions for S1 E2",
    });
    await user.click(trigger);
    const menu = await screen.findByRole("menu");
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));
    const dialog = await screen.findByRole("dialog", { name: "Fix Episode Match" });
    await user.keyboard("{Escape}");
    endExitAnimation(dialog);
    await waitFor(() => expect(trigger).toHaveFocus());

    // The first close never finished, so its focus return never ran.
    expect(menu).toHaveAttribute("data-state", "closed");
    await user.keyboard("{Enter}");
    await waitFor(() => expect(menu).toHaveAttribute("data-state", "open"));
    // A menu that never unmounted does not take focus again by itself; this
    // stands in for hovering an item.
    const item = within(menu).getByRole("menuitem", { name: "Fix Match…" });
    act(() => {
      item.focus();
    });
    expect(item).toHaveFocus();
    await user.keyboard("{Escape}");
    endExitAnimation(menu);
    expect(menu).not.toBeInTheDocument();

    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("gives focus back to the trigger when Escape closes the menu", async () => {
    const user = userEvent.setup();
    stubSeason(1, seasonEpisodes(1));

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} isAdmin />,
    );
    const trigger = await screen.findByRole("button", {
      name: "More actions for S1 E2",
    });
    await user.click(trigger);
    await screen.findByRole("menu");
    await user.keyboard("{Escape}");

    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("shows resume progress and watched state from the season payload", async () => {
    stubSeason(1, seasonWithProgress());

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    const inProgress = await screen.findByRole("article", {
      name: /1\.\s*S1 Episode 1/,
    });
    expect(within(inProgress).getByText("25 min left")).toBeInTheDocument();
    // The abbreviated note is aria-hidden; the sr-only twin speaks it in full.
    expect(
      within(inProgress).getByText("25 minutes left"),
    ).toHaveClass("sr-only");
    expect(
      within(inProgress).getByRole("link", { name: /^Resume S1 E1/ }),
    ).toBeInTheDocument();
    expect(
      within(inProgress).getByRole("button", { name: "Mark S1 E1 as watched" }),
    ).toHaveAttribute("aria-pressed", "false");

    const watched = screen.getByRole("article", { name: /2\.\s*S1 Episode 2/ });
    expect(within(watched).getByText("Watched")).toBeInTheDocument();
    expect(within(watched).queryByText(/min left/)).not.toBeInTheDocument();
    expect(
      within(watched).getByRole("button", { name: "Mark S1 E2 as unwatched" }),
    ).toHaveAttribute("aria-pressed", "true");
  });

  it("marks an episode watched optimistically and keeps the server's answer", async () => {
    const user = userEvent.setup();
    const watchedRequest = deferredResponse();
    // The server owns the state: once marked, the season refetch that the
    // toggle triggers must return the watched row too.
    let markedWatched = false;
    const fetchMock = stubSeason(
      1,
      () => {
        const season = seasonWithProgress();
        return markedWatched
          ? {
              ...season,
              episodes: [
                episode(1, 1, { watched: true }),
                episode(1, 2, { watched: true }),
              ],
            }
          : season;
      },
      {
        [WATCHED_E1]: ({ init }) => {
          expect(JSON.parse(String(init?.body))).toEqual({ watched: true });
          return watchedRequest.promise;
        },
      },
    );

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    const row = await screen.findByRole("article", { name: /1\.\s*S1 Episode 1/ });
    expect(within(row).getByText("25 min left")).toBeInTheDocument();
    await user.click(
      within(row).getByRole("button", { name: "Mark S1 E1 as watched" }),
    );

    // The row flips before the server has answered: the request is still
    // pending, and the saved position goes with it, as the server would.
    await waitFor(() => {
      expect(
        within(row).getByRole("button", { name: "Mark S1 E1 as unwatched" }),
      ).toHaveAttribute("aria-pressed", "true");
    });
    expect(within(row).getByText("Watched")).toBeInTheDocument();
    expect(within(row).queryByText("25 min left")).not.toBeInTheDocument();
    expect(
      countFetchRequests(
        fetchMock,
        "/api/shows/episodes/70101/watch-progress/watched",
      ),
    ).toBe(1);

    markedWatched = true;
    watchedRequest.resolve(
      jsonResponse({ error: false, data: { episode_id: 70101, watched: true } }),
    );
    await waitFor(() =>
      expect(
        countFetchRequests(fetchMock, `/api/shows/${SHOW_ID}/seasons/1/episodes`),
      ).toBeGreaterThan(1),
    );
    expect(
      within(row).getByRole("button", { name: "Mark S1 E1 as unwatched" }),
    ).toHaveAttribute("aria-pressed", "true");
    expect(showActionFailedMock).not.toHaveBeenCalled();
  });

  it("refreshes Home's continue-watching row after marking an episode watched", async () => {
    const user = userEvent.setup();
    stubSeason(1, seasonWithProgress(), {
      [WATCHED_E1]: { episode_id: 70101, watched: true },
    });

    const { queryClient } = renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");

    const row = await screen.findByRole("article", { name: /1\.\s*S1 Episode 1/ });
    await user.click(
      within(row).getByRole("button", { name: "Mark S1 E1 as watched" }),
    );

    // A finished episode must leave the row rather than stay resumable there.
    await waitFor(() => {
      expect(invalidateSpy).toHaveBeenCalledWith(
        expect.objectContaining({ queryKey: [CONTINUE_WATCHING_KEY] }),
      );
    });
  });

  // E1's player offers E2 as up next from E1's own cached entry, so marking
  // E2 must date that entry or the card resumes E2 from its old position.
  it("marks the previous episode's up-next stale after marking an episode watched", async () => {
    const user = userEvent.setup();
    stubSeason(1, seasonWithProgress(), {
      [WATCHED_E1]: { episode_id: 70101, watched: true },
    });

    const { queryClient } = renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );
    const previousEpisodeKey = [EPISODE_KEY, 70001];
    queryClient.setQueryData(previousEpisodeKey, { error: false, data: {} });

    const row = await screen.findByRole("article", { name: /1\.\s*S1 Episode 1/ });
    await user.click(
      within(row).getByRole("button", { name: "Mark S1 E1 as watched" }),
    );

    await waitFor(() => {
      expect(queryClient.getQueryState(previousEpisodeKey)?.isInvalidated).toBe(true);
    });
  });

  it("rolls the row back and reports the failure when marking watched fails", async () => {
    const user = userEvent.setup();
    const watchedRequest = deferredResponse();
    stubSeason(1, seasonWithProgress(), {
      [WATCHED_E1]: () => watchedRequest.promise,
    });

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    const row = await screen.findByRole("article", { name: /1\.\s*S1 Episode 1/ });
    await user.click(
      within(row).getByRole("button", { name: "Mark S1 E1 as watched" }),
    );
    await waitFor(() => {
      expect(
        within(row).getByRole("button", { name: "Mark S1 E1 as unwatched" }),
      ).toHaveAttribute("aria-pressed", "true");
    });
    expect(within(row).queryByText("25 min left")).not.toBeInTheDocument();

    watchedRequest.resolve(jsonResponse({ error: true, message: "nope" }, 500));

    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "update watched status",
        expect.objectContaining({ error: true, message: "nope" }),
      );
    });
    expect(
      within(row).getByRole("button", { name: "Mark S1 E1 as watched" }),
    ).toHaveAttribute("aria-pressed", "false");
    expect(within(row).getByText("25 min left")).toBeInTheDocument();
    expect(within(row).queryByText("Watched")).not.toBeInTheDocument();
  });

  it("rolls back only its own row while another row's toggle is in flight", async () => {
    const user = userEvent.setup();
    const firstRequest = deferredResponse();
    const secondRequest = deferredResponse();
    stubSeason(1, seasonWithProgress(), {
      [WATCHED_E1]: () => firstRequest.promise,
      [WATCHED_E2]: () => secondRequest.promise,
    });

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    const first = await screen.findByRole("article", { name: /1\.\s*S1 Episode 1/ });
    const second = screen.getByRole("article", { name: /2\.\s*S1 Episode 2/ });
    await user.click(
      within(first).getByRole("button", { name: "Mark S1 E1 as watched" }),
    );
    await user.click(
      within(second).getByRole("button", { name: "Mark S1 E2 as unwatched" }),
    );
    await waitFor(() => {
      expect(
        within(second).getByRole("button", { name: "Mark S1 E2 as watched" }),
      ).toHaveAttribute("aria-pressed", "false");
    });

    firstRequest.resolve(jsonResponse({ error: true, message: "nope" }, 500));

    await waitFor(() => {
      expect(
        within(first).getByRole("button", { name: "Mark S1 E1 as watched" }),
      ).toHaveAttribute("aria-pressed", "false");
    });
    // The second row still shows its own pending change.
    expect(
      within(second).getByRole("button", { name: "Mark S1 E2 as watched" }),
    ).toHaveAttribute("aria-pressed", "false");
  });

  it("renders episode rows with number, runtime, air date, and overview", async () => {
    stubSeason(1, seasonEpisodes(1));

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    const list = await screen.findByRole("list", {
      name: /Season 1 episodes, 2 in this library/,
    });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(2);

    expect(
      within(rows[0]).getByRole("heading", { name: /1\.\s*S1 Episode 1/ }),
    ).toBeInTheDocument();
    expect(within(rows[0]).getByText("47 min")).toBeInTheDocument();
    expect(within(rows[0]).getByText("An episode happens.")).toBeInTheDocument();
    // formatDate builds a date-only value as a local date, so the visible day
    // is stable whatever timezone the runner sits in.
    expect(
      within(rows[0]).getByText("March 8, 2024", { selector: "time" }),
    ).toHaveAttribute("datetime", "2024-03-08");
  });

  it("names the season in its empty state", async () => {
    stubSeason(1, { season: seasonEpisodes(1).season, episodes: [] });

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    expect(await screen.findByText("No episodes yet")).toBeInTheDocument();
    expect(
      screen.getByText(/No episodes of Season 1 are in this library/),
    ).toBeInTheDocument();
    expect(
      await screen.findByText("Season 1: no episodes in this library", {
        selector: "[role='status']",
      }),
    ).toBeInTheDocument();
  });

  it("names each episode row after its heading", async () => {
    stubSeason(1, seasonEpisodes(1));

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    const row = await screen.findByRole("article", {
      name: /1\.\s*S1 Episode 1/,
    });
    // Episode titles sit one level under the season heading (h3).
    expect(
      within(row).getByRole("heading", { level: 4 }),
    ).toHaveTextContent(/S1 Episode 1/);
  });

  it("calls specials by name rather than by number", async () => {
    stubSeason(0, { season: seasonEpisodes(0).season, episodes: [] });

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={0} />,
    );

    expect(
      await screen.findByText(/No episodes of Specials are in this library/),
    ).toBeInTheDocument();
  });

  it("offers a retry that refetches after a load failure", async () => {
    const user = userEvent.setup();
    let attempt = 0;
    // Only the season is served: any other request fails the test.
    const fetchMock = stubSeason(1, () => {
      attempt += 1;
      if (attempt === 1) {
        return jsonResponse({ error: true, message: "server exploded" }, 500);
      }
      return seasonEpisodes(1);
    });

    renderWithQueryClient(
      <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} />,
    );

    // A 5xx message is internal server text, so the list words it itself.
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("Couldn’t load episodes.");
    expect(alert).not.toHaveTextContent("server exploded");

    await user.click(screen.getByRole("button", { name: "Try again" }));

    await waitFor(() => {
      expect(
        screen.getByRole("list", { name: /Season 1 episodes/ }),
      ).toBeInTheDocument();
    });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });
});
