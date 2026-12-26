import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { showEpisodeTmdbCandidatesQueryOpts } from "@/lib/query-opts";
import ShowSeasonEpisodeList from "@/components/shows/ShowSeasonEpisodeList";
import { forgetEndedSession } from "@/lib/session";
import {
  type StubApiRequest,
  type StubApiRoute,
  apiFailure,
  apiSuccess,
  countFetchRequests,
  deferredResponse,
  jsonResponse,
  stubApi,
} from "../helpers/api";
import { nullableInt64 } from "../helpers/fixtures";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import {
  SHOW_ID,
  episodeTmdbCandidates,
  seasonEpisodes,
} from "../helpers/show-details";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";
import { goOffline } from "../helpers/offline";

const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showUpdated: vi.fn(),
}));

vi.mock("@/lib/toast-helpers", () => toastMocks);

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
);

const SEASON = `/api/shows/${SHOW_ID}/seasons/1/episodes`;
const CANDIDATES = "/api/shows/episodes/70102/tmdb-candidates";
const MATCH = "PUT /api/shows/episodes/70102/match";

function stubShow(routes: Record<string, StubApiRoute> = {}) {
  return stubApi(
    {
      [SEASON]: seasonEpisodes(1),
      [CANDIDATES]: episodeTmdbCandidates(),
      ...routes,
    },
    { user: null },
  );
}

async function openFixMatch(
  user: ReturnType<typeof userEvent.setup>,
  queryClient = createTestQueryClient(),
) {
  renderWithQueryClient(
    <ShowSeasonEpisodeList showId={SHOW_ID} seasonNumber={1} isAdmin />,
    { queryClient },
  );
  return reopenFixMatch(user);
}

async function reopenFixMatch(user: ReturnType<typeof userEvent.setup>) {
  await user.click(
    await screen.findByRole("button", { name: "More actions for S1 E2" }),
  );
  await user.click(await screen.findByRole("menuitem", { name: "Fix Match…" }));
  return screen.findByRole("dialog", { name: "Fix Episode Match" });
}

const radioNames = (dialog: HTMLElement) =>
  within(dialog)
    .queryAllByRole("radio")
    .map(radio => radio.getAttribute("aria-labelledby"))
    .map(id => document.getElementById(id ?? "")?.textContent);

const useThisMatch = (dialog: HTMLElement) =>
  within(dialog).getByRole("button", { name: "Use This Match" });

function bodyOf(request: StubApiRequest) {
  return JSON.parse(String(request.init?.body)) as unknown;
}

describe("EpisodeMatchDialog", () => {
  it("opens on the current match's season with that episode picked", async () => {
    const user = userEvent.setup();
    stubShow();

    const dialog = await openFixMatch(user);
    expect(
      within(dialog).getByRole("heading", { name: "Fix Episode Match" }),
    ).toHaveFocus();
    expect(dialog).toHaveAccessibleDescription(/for S1 E2 “S1 Episode 2”/);

    const radios = await within(dialog).findAllByRole("radio");
    expect(radioNames(dialog)).toEqual([
      "S1 E1 PilotMarch 1, 2024",
      "S1 E2 The ThawMarch 8, 2024",
      "S1 E3 Café Noir",
    ]);
    expect(within(dialog).getByLabelText("Season")).toHaveValue("1");
    expect(
      within(dialog).getByText("Current match: S1 E2 “The Thaw”."),
    ).toBeInTheDocument();
    expect(radios.map(radio => (radio as HTMLInputElement).checked)).toEqual([
      false,
      true,
      false,
    ]);
    expect(radios[1]).toHaveAccessibleDescription("The current match.");
    expect(radios[0]).not.toHaveAccessibleDescription();
    // The count reaches a screen reader through a live region.
    await waitFor(() =>
      expect(
        screen
          .getAllByRole("status")
          .some(region => region.textContent === "3 episodes listed"),
      ).toBe(true),
    );
  });

  it("narrows by season and by title, ignoring case and accents", async () => {
    const user = userEvent.setup();
    stubShow();

    const dialog = await openFixMatch(user);
    await within(dialog).findAllByRole("radio");

    await user.selectOptions(within(dialog).getByLabelText("Season"), "All seasons");
    // An episode TMDB has not named yet goes by its number.
    expect(radioNames(dialog)).toEqual([
      "S0 E1 The Thaw (Extended)December 25, 2024",
      "S1 E1 PilotMarch 1, 2024",
      "S1 E2 The ThawMarch 8, 2024",
      "S1 E3 Café Noir",
      "S2 E1 Episode 1March 1, 2025",
    ]);

    await user.type(within(dialog).getByLabelText("Title"), "CAFE N");
    expect(radioNames(dialog)).toEqual(["S1 E3 Café Noir"]);
    expect(within(dialog).getByText("1 episode")).toBeInTheDocument();
    // The picked episode is filtered out, so there is nothing to confirm.
    expect(useThisMatch(dialog)).toBeDisabled();

    await user.type(within(dialog).getByLabelText("Title"), "zzz");
    expect(radioNames(dialog)).toEqual([]);
    expect(within(dialog).getByText("0 episodes")).toBeInTheDocument();

    await user.clear(within(dialog).getByLabelText("Title"));
    await user.selectOptions(within(dialog).getByLabelText("Season"), "Specials");
    expect(radioNames(dialog)).toEqual(["S0 E1 The Thaw (Extended)December 25, 2024"]);
  });

  it("opens on the season TMDB lists the current match under, not the local one", async () => {
    const user = userEvent.setup();
    const candidates = episodeTmdbCandidates();
    stubShow({
      [CANDIDATES]: {
        ...candidates,
        episode: {
          ...candidates.episode,
          tmdb_id: nullableInt64(9001),
          tmdb_season_number: nullableInt64(0),
          tmdb_episode_number: nullableInt64(1),
        },
      },
    });

    const dialog = await openFixMatch(user);
    const radios = await within(dialog).findAllByRole("radio");
    expect(within(dialog).getByLabelText("Season")).toHaveValue("0");
    expect(radioNames(dialog)).toEqual(["S0 E1 The Thaw (Extended)December 25, 2024"]);
    expect(radios[0]).toBeChecked();
    expect(
      within(dialog).getByText("Current match: S0 E1 “The Thaw (Extended)”."),
    ).toBeInTheDocument();
  });

  it("opens on every season for an unmatched episode whose season TMDB does not list", async () => {
    const user = userEvent.setup();
    stubShow({
      [CANDIDATES]: episodeTmdbCandidates({
        episode: {
          id: 70102,
          season_number: 4,
          episode_number: 2,
          name: "S1 Episode 2",
          tmdb_id: nullableInt64(null),
          tmdb_season_number: nullableInt64(null),
          tmdb_episode_number: nullableInt64(null),
        },
      }),
    });

    const dialog = await openFixMatch(user);
    const radios = await within(dialog).findAllByRole("radio");
    expect(radios).toHaveLength(5);
    expect(within(dialog).getByLabelText("Season")).toHaveValue("all");
    expect(
      within(dialog).getByText("Not matched to a TMDB episode yet."),
    ).toBeInTheDocument();
    expect(radios.some(radio => (radio as HTMLInputElement).checked)).toBe(false);
    expect(useThisMatch(dialog)).toBeDisabled();
  });

  it("moves the pick with the arrow keys", async () => {
    const user = userEvent.setup();
    stubShow();

    const dialog = await openFixMatch(user);
    const radios = await within(dialog).findAllByRole("radio");
    radios[1].focus();
    await user.keyboard("{ArrowDown}");
    expect(radios[2]).toHaveFocus();
    expect(radios[2]).toBeChecked();
    await user.keyboard("{ArrowDown}");
    expect(radios[0]).toBeChecked();
  });

  it("saves the pick, closes, refetches the season and returns focus to the row's menu", async () => {
    const user = userEvent.setup();
    const match = vi.fn<(request: StubApiRequest) => unknown>(() => ({}));
    const fetchMock = stubShow({ [MATCH]: match });

    const dialog = await openFixMatch(user);
    await within(dialog).findAllByRole("radio");
    await user.selectOptions(within(dialog).getByLabelText("Season"), "Specials");
    await user.click(within(dialog).getByRole("radio"));
    await user.click(useThisMatch(dialog));

    await waitFor(() => expect(match).toHaveBeenCalledOnce());
    expect(bodyOf(match.mock.calls[0][0])).toEqual({
      tmdb_id: 9001,
      tmdb_season_number: 0,
      tmdb_episode_number: 1,
    });
    expect(toastMocks.showUpdated).toHaveBeenCalledWith(
      "Episode match",
      "S1 E2 now uses “The Thaw (Extended)”.",
    );
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "Fix Episode Match" }),
      ).not.toBeInTheDocument(),
    );
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "More actions for S1 E2" }),
      ).toHaveFocus(),
    );
    await waitFor(() => expect(countFetchRequests(fetchMock, SEASON)).toBe(2));
    // The next opening reads the new match, not the cached list.
    await reopenFixMatch(user);
    await waitFor(() => expect(countFetchRequests(fetchMock, CANDIDATES)).toBe(2));
  });

  it("keeps the dialog open with the server's reason when the match is refused", async () => {
    const user = userEvent.setup();
    const held = deferredResponse();
    stubShow({ [MATCH]: () => held.promise });

    const dialog = await openFixMatch(user);
    const [first, second] = await within(dialog).findAllByRole("radio");
    await user.click(first);
    goOffline();
    await user.click(useThisMatch(dialog));

    await expectDialogHeld(user, dialog, "Saving match…");
    // Another filter would hide the pick.
    await user.type(within(dialog).getByLabelText("Title"), "zzz");
    expect(within(dialog).getByLabelText("Title")).toHaveValue("");
    expect(within(dialog).getByLabelText("Season")).toHaveAttribute("aria-disabled", "true");
    await user.click(second);
    expect(first).toBeChecked();
    within(dialog).getByRole("button", { name: "Saving match…" }).focus();

    held.resolve(
      jsonResponse(apiFailure("TMDB has no such episode for this show"), 400),
    );

    await waitFor(() =>
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
        "fix episode match",
        expect.objectContaining({ error: true, status: 400 }),
      ),
    );
    await expectDialogReleased(dialog, "Use This Match");
    expect(toastMocks.showUpdated).not.toHaveBeenCalled();
  });

  it.each([
    ["fails", () => jsonResponse(apiFailure("TMDB is down"), 502)],
    ["comes back empty", () =>
      jsonResponse(apiSuccess({ ...episodeTmdbCandidates(), seasons: [] }))],
  ])("keeps the pick and the focus when a refresh of the list %s during the save", async (_how, answer) => {
    const user = userEvent.setup();
    const save = deferredResponse();
    const refresh = deferredResponse();
    let refreshes = false;
    stubShow({
      [CANDIDATES]: () => {
        if (!refreshes) return episodeTmdbCandidates();
        refreshes = false;
        return refresh.promise;
      },
      [MATCH]: () => save.promise,
    });
    const queryClient = createTestQueryClient();
    const dialog = await openFixMatch(user, queryClient);
    const [first] = await within(dialog).findAllByRole("radio");
    refreshes = true;
    void queryClient.invalidateQueries({
      queryKey: showEpisodeTmdbCandidatesQueryOpts(70102).queryKey,
    });
    await user.click(first);
    await user.click(useThisMatch(dialog));
    await act(async () => refresh.resolve(answer()));

    await expectDialogHeld(user, dialog, "Saving match…");
    expect(first).toBeChecked();
    expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();
    save.resolve(jsonResponse(apiSuccess({})));
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
  });

  // As when TMDB is down: it refuses the save, and then the list as well.
  it("keeps the pick, the filter and the focus when the list cannot be read after a refusal", async () => {
    const user = userEvent.setup();
    let down = false;
    const fetchMock = stubShow({
      [CANDIDATES]: () =>
        down ? jsonResponse(apiFailure("TMDB is down"), 502) : episodeTmdbCandidates(),
      [MATCH]: () => {
        down = true;
        return jsonResponse(apiFailure("TMDB is down"), 502);
      },
    });
    const dialog = await openFixMatch(user);
    await user.click((await within(dialog).findAllByRole("radio"))[0]);
    await user.type(within(dialog).getByLabelText("Title"), "p");
    await user.click(useThisMatch(dialog));

    await waitFor(() => expect(countFetchRequests(fetchMock, CANDIDATES)).toBe(2));
    await waitFor(() => expect(useThisMatch(dialog)).toHaveFocus());
    expect(within(dialog).getByLabelText("Title")).toHaveValue("p");
    expect(within(dialog).getAllByRole("radio")[0]).toBeChecked();
    expect(useThisMatch(dialog)).toBeEnabled();

    // The list may be out of date: it says so, and can be read again.
    expect(within(dialog).getByRole("alert")).toHaveTextContent(
      "Couldn’t load the TMDB episodes.",
    );
    const said = within(dialog).getByRole("alert");
    await user.click(within(dialog).getByRole("button", { name: "Try again" }));
    // A new alert, or a second failure would pass in silence.
    await waitFor(() => expect(said).not.toBeInTheDocument());
    expect(within(dialog).getByRole("alert")).toBeInTheDocument();
    const heading = within(dialog).getByRole("heading", { name: "Fix Episode Match" });
    expect(heading).toHaveFocus();

    down = false;
    await user.click(within(dialog).getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument());
    expect(within(dialog).getAllByRole("radio")[0]).toBeChecked();
    expect(heading).toHaveFocus();
  });

  // A refusal can mean TMDB's list changed under the dialog. The list is read
  // again, and the pick stays on its episode, not on the number it had.
  it("reloads the list after a refusal and keeps the pick on its episode", async () => {
    const user = userEvent.setup();
    const candidates = episodeTmdbCandidates();
    let renumbered = false;
    const fetchMock = stubShow({
      [CANDIDATES]: () =>
        renumbered
          ? {
              ...candidates,
              seasons: [
                {
                  season_number: 1,
                  name: "Season 1",
                  episodes: [
                    { tmdb_id: 1001, episode_number: 1, name: "Pilot", air_date: "" },
                    { tmdb_id: 1002, episode_number: 2, name: "The Thaw", air_date: "" },
                    { tmdb_id: 1004, episode_number: 3, name: "Interlude", air_date: "" },
                    { tmdb_id: 1003, episode_number: 4, name: "Café Noir", air_date: "" },
                  ],
                },
              ],
            }
          : candidates,
      [MATCH]: () => {
        renumbered = true;
        return jsonResponse(apiFailure("TMDB has no such episode for this show"), 400);
      },
    });

    const dialog = await openFixMatch(user);
    await user.click((await within(dialog).findAllByRole("radio"))[2]);
    await user.click(useThisMatch(dialog));

    await waitFor(() => expect(countFetchRequests(fetchMock, CANDIDATES)).toBe(2));
    await waitFor(() => expect(within(dialog).getAllByRole("radio")).toHaveLength(4));
    expect(radioNames(dialog)).toEqual([
      "S1 E1 Pilot",
      "S1 E2 The Thaw",
      "S1 E3 Interlude",
      "S1 E4 Café Noir",
    ]);
    const radios = within(dialog).getAllByRole("radio");
    expect(radios[3]).toBeChecked();
    expect(radios[2]).not.toBeChecked();
  });

  it("falls back from a season the reloaded list no longer has", async () => {
    const user = userEvent.setup();
    const candidates = episodeTmdbCandidates();
    let moved = false;
    stubShow({
      [CANDIDATES]: () =>
        moved
          ? {
              ...candidates,
              seasons: [
                {
                  season_number: 1,
                  name: "Season 1",
                  episodes: [
                    { tmdb_id: 1002, episode_number: 2, name: "The Thaw", air_date: "" },
                    { tmdb_id: 9001, episode_number: 4, name: "Extended", air_date: "" },
                  ],
                },
              ],
            }
          : candidates,
      [MATCH]: () => {
        moved = true;
        return jsonResponse(apiFailure("TMDB has no such episode for this show"), 400);
      },
    });

    const dialog = await openFixMatch(user);
    await within(dialog).findAllByRole("radio");
    await user.selectOptions(within(dialog).getByLabelText("Season"), "Specials");
    await user.click(within(dialog).getByRole("radio"));
    await user.click(useThisMatch(dialog));

    // Specials is gone: the filter returns to the current match's season, and
    // the pick is still the episode that moved there.
    await waitFor(() => expect(within(dialog).getAllByRole("radio")).toHaveLength(2));
    expect(within(dialog).getByLabelText("Season")).toHaveValue("1");
    expect(radioNames(dialog)).toEqual(["S1 E2 The Thaw", "S1 E4 Extended"]);
    expect(within(dialog).getAllByRole("radio")[1]).toBeChecked();
    expect(useThisMatch(dialog)).toBeEnabled();
  });

  it("shows the server's reason when the episodes cannot be listed, and retries", async () => {
    const user = userEvent.setup();
    let refused = true;
    stubShow({
      [CANDIDATES]: () =>
        refused
          ? jsonResponse(apiFailure("the show is not matched to TMDB"), 409)
          : episodeTmdbCandidates(),
    });

    const dialog = await openFixMatch(user);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "the show is not matched to TMDB",
    );
    expect(within(dialog).queryByRole("radio")).not.toBeInTheDocument();

    refused = false;
    await user.click(within(dialog).getByRole("button", { name: /retry|try again/i }));
    expect(await within(dialog).findAllByRole("radio")).toHaveLength(3);
  });

  it("says so when TMDB lists no episodes", async () => {
    const user = userEvent.setup();
    stubShow({ [CANDIDATES]: episodeTmdbCandidates({ seasons: [] }) });

    const dialog = await openFixMatch(user);
    expect(
      await within(dialog).findByText("TMDB lists no episodes for this show."),
    ).toBeInTheDocument();
    // The match it has is still stated.
    expect(
      within(dialog).getByText(
        "Current match: an episode TMDB no longer lists (it was S1 E2).",
      ),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("button", { name: "Use This Match" }),
    ).not.toBeInTheDocument();
  });

  // The server applies picks in the order TMDB answers them, so the later
  // pick must not be sent while the earlier one is still on its way.
  it("sends a pick made after leaving the page and coming back only once the earlier save lands", async () => {
    const user = userEvent.setup();
    const first = deferredResponse();
    const sent: unknown[] = [];
    stubShow({
      [MATCH]: request => {
        sent.push(bodyOf(request));
        return sent.length === 1
          ? first.promise
          : jsonResponse(apiSuccess({}));
      },
    });

    const queryClient = createTestQueryClient();
    let dialog = await openFixMatch(user, queryClient);
    await user.click((await within(dialog).findAllByRole("radio"))[0]);
    await user.click(useThisMatch(dialog));
    cleanup();

    dialog = await openFixMatch(user, queryClient);
    await user.click((await within(dialog).findAllByRole("radio"))[1]);
    await user.click(useThisMatch(dialog));
    await act(async () => {
      await new Promise(resolve => setTimeout(resolve, 0));
    });
    expect(sent).toEqual([
      { tmdb_id: 1001, tmdb_season_number: 1, tmdb_episode_number: 1 },
    ]);
    expect(
      within(dialog).getByRole("button", { name: "Saving match…" }),
    ).toHaveAttribute("aria-disabled", "true");

    first.resolve(jsonResponse(apiSuccess({})));

    await waitFor(() =>
      expect(sent).toEqual([
        { tmdb_id: 1001, tmdb_season_number: 1, tmdb_episode_number: 1 },
        { tmdb_id: 1002, tmdb_season_number: 1, tmdb_episode_number: 2 },
      ]),
    );
    await waitFor(() =>
      expect(
        screen.queryByRole("dialog", { name: "Fix Episode Match" }),
      ).not.toBeInTheDocument(),
    );
  });

  // TMDB's id says which episode it is; the numbers stored with the match are
  // where TMDB listed it then.
  it("finds the current match by its TMDB id after TMDB renumbered the season", async () => {
    const user = userEvent.setup();
    const candidates = episodeTmdbCandidates();
    stubShow({
      [CANDIDATES]: {
        ...candidates,
        episode: { ...candidates.episode, tmdb_id: nullableInt64(1003) },
      },
    });

    const dialog = await openFixMatch(user);
    const radios = await within(dialog).findAllByRole("radio");
    expect(
      within(dialog).getByText("Current match: S1 E3 “Café Noir”."),
    ).toBeInTheDocument();
    expect(radios[2]).toBeChecked();
    expect(radios[2]).toHaveAccessibleDescription("The current match.");
    expect(radios[1]).not.toBeChecked();
  });

  it("names a current match TMDB no longer lists", async () => {
    const user = userEvent.setup();
    const candidates = episodeTmdbCandidates();
    stubShow({
      [CANDIDATES]: {
        ...candidates,
        episode: {
          ...candidates.episode,
          tmdb_id: nullableInt64(4007),
          tmdb_season_number: nullableInt64(4),
          tmdb_episode_number: nullableInt64(7),
        },
      },
    });

    const dialog = await openFixMatch(user);
    const radios = await within(dialog).findAllByRole("radio");
    expect(
      within(dialog).getByText(
        "Current match: an episode TMDB no longer lists (it was S4 E7).",
      ),
    ).toBeInTheDocument();
    expect(within(dialog).getByLabelText("Season")).toHaveValue("1");
    expect(radios.some(radio => (radio as HTMLInputElement).checked)).toBe(false);
    expect(useThisMatch(dialog)).toBeDisabled();
  });

  // The next user must not see the previous one's result. The same-session case
  // shows that the one-task wait below is long enough for the toast.
  it.each([
    ["shows a save that lands in the same session", false],
    ["drops a save that lands after a sign-out", true],
  ])("%s", async (_name, signedOut) => {
    const user = userEvent.setup();
    const held = deferredResponse();
    const fetchMock = stubShow({ [MATCH]: () => held.promise });

    const dialog = await openFixMatch(user);
    await user.click((await within(dialog).findAllByRole("radio"))[0]);
    await user.click(useThisMatch(dialog));
    await waitFor(() =>
      expect(countFetchRequests(fetchMock, "/api/shows/episodes/70102/match")).toBe(1),
    );

    if (signedOut) forgetEndedSession();
    // One task covers the response body and the handler after it.
    await act(async () => {
      held.resolve(jsonResponse(apiSuccess({})));
      await new Promise(resolve => setTimeout(resolve, 0));
    });

    expect(toastMocks.showUpdated).toHaveBeenCalledTimes(signedOut ? 0 : 1);
    expect(toastMocks.showActionFailed).not.toHaveBeenCalled();
  });
});
