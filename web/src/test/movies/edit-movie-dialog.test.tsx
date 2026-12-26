import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import EditMovieDialog from "@/components/movies/EditMovieDialog";
import {
  LIBRARY_MOVIE_DETAILS_KEY,
  MOVIES_LIBRARY_KEY,
  SEARCH_CATEGORY_KEYS,
} from "@/lib/constants";
import type { LibraryMovieDetailsMovieType, TmdbSearchResultType } from "@/types/movies";
import { apiFailure, apiSuccess } from "../helpers/api";
import { nullableInt64, nullableString } from "../helpers/fixtures";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import {
  expectRefetchedBeforeReload,
  recordRefreshOrder,
} from "../helpers/route-refresh";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";
import { goOffline } from "../helpers/offline";

const apiMocks = vi.hoisted(() => ({
  identifyMovie: vi.fn(),
  searchTmdbMovies: vi.fn(),
  updateMovieMetadata: vi.fn(),
}));
const routerMocks = vi.hoisted(() => ({
  invalidate: vi.fn(() => Promise.resolve()),
}));
const toastMocks = vi.hoisted(() => ({
  error: vi.fn(),
  info: vi.fn(),
  success: vi.fn(),
}));

vi.mock("@/lib/api", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  ...apiMocks,
}));

// The dialog reloads the movie route after a save so its head picks up a new
// title; the tests render without a router.
vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWith({
    useRouter: () => routerMocks,
  }),
);

vi.mock("sonner", () => ({ toast: toastMocks }));

function tmdbResult(
  overrides: Partial<TmdbSearchResultType> = {},
): TmdbSearchResultType {
  return {
    tmdb_id: 603,
    title: "The Matrix",
    release_date: "1999-03-31",
    overview: "A hacker learns the truth about reality.",
    poster_path: "/matrix.jpg",
    already_in_library: false,
    ...overrides,
  };
}

function buildMovie(
  overrides: Partial<LibraryMovieDetailsMovieType> = {},
): LibraryMovieDetailsMovieType {
  return {
    id: 17,
    title: "The Matrix",
    adult: false,
    tmdb_id: nullableInt64(603),
    imdb_id: nullableString("tt0133093"),
    poster_path: nullableString("/matrix.jpg"),
    backdrop_path: nullableString("/matrix-backdrop.jpg"),
    language: nullableString("en"),
    year: nullableInt64(1999),
    release_date: nullableString("1999-03-31"),
    overview: nullableString("A hacker learns the truth about reality."),
    tag_line: nullableString("Welcome to the Real World."),
    certification: nullableString("R"),
    critic_rating: { Float64: 8.7, Valid: true },
    audience_rating: { Float64: 8.6, Valid: true },
    revenue: { Float64: 463517383, Valid: true },
    budget: { Float64: 63000000, Valid: true },
    run_time: { Int64: 136, Valid: true },
    duration: { Float64: 8160, Valid: true },
    ...overrides,
  };
}

type DialogHarnessProps = {
  movieId: number;
  movie: LibraryMovieDetailsMovieType;
};

function getTmdbTitleInput() {
  return screen.getByLabelText<HTMLInputElement>("Title", {
    selector: "#tmdb-title",
  });
}

function getTmdbYearInput() {
  return screen.getByLabelText<HTMLInputElement>("Year", {
    selector: "#tmdb-year",
  });
}

function getTmdbIdInput() {
  return screen.getByLabelText<HTMLInputElement>("TMDB ID");
}

function getManualInput(label: string) {
  return screen.getByLabelText<HTMLInputElement>(label, {
    selector: "input",
  });
}

function getManualOverviewInput() {
  return screen.getByLabelText<HTMLTextAreaElement>("Overview");
}

async function openManualTab(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole("tab", { name: "Manual" }));
  await waitFor(() => {
    expect(getManualInput("Title")).toBeVisible();
  });
}

function renderDialog(options: Partial<DialogHarnessProps> = {}) {
  const queryClient = createTestQueryClient();
  const onOpenChange = vi.fn();
  let currentProps: DialogHarnessProps = {
    movie: options.movie ?? buildMovie(),
    movieId: options.movieId ?? options.movie?.id ?? 17,
  };

  function DialogHarness({ movieId, movie }: DialogHarnessProps) {
    const [open, setOpen] = useState(true);

    return (
      <EditMovieDialog
        movieId={movieId}
        movie={movie}
        open={open}
        onOpenChange={(nextOpen) => {
          onOpenChange(nextOpen);
          setOpen(nextOpen);
        }}
      />
    );
  }

  const view = renderWithQueryClient(
    <DialogHarness {...currentProps} />,
    { queryClient },
  );

  return {
    onOpenChange,
    queryClient,
    rerenderDialog(nextProps: Partial<DialogHarnessProps>) {
      currentProps = {
        ...currentProps,
        ...nextProps,
      };

      view.rerender(<DialogHarness {...currentProps} />);
    },
  };
}

describe("EditMovieDialog", () => {
  it("resets TMDB and manual initial values when switching movies while open", async () => {
    const user = userEvent.setup();
    const { rerenderDialog } = renderDialog();

    await user.clear(getTmdbTitleInput());
    await user.type(getTmdbTitleInput(), "Custom TMDB query");

    await openManualTab(user);
    await user.clear(getManualInput("Title"));
    await user.type(getManualInput("Title"), "Custom manual title");

    await user.click(screen.getByRole("tab", { name: "Identify with TMDB" }));

    rerenderDialog({
      movieId: 18,
      movie: buildMovie({
        id: 18,
        title: "Inception",
        tmdb_id: nullableInt64(27205),
        year: nullableInt64(2010),
        release_date: nullableString("2010-07-16"),
        overview: nullableString("A thief steals secrets through dreams."),
      }),
    });

    await waitFor(() => {
      expect(getTmdbTitleInput()).toHaveValue("Inception");
    });
    expect(getTmdbYearInput().value).toBe("2010");
    expect(getTmdbIdInput().value).toBe("27205");

    await openManualTab(user);
    expect(getManualInput("Title")).toHaveValue("Inception");
    expect(getManualInput("Year").value).toBe("2010");
    expect(getManualOverviewInput()).toHaveAccessibleName("Overview");
    expect(getManualOverviewInput()).toHaveValue(
      "A thief steals secrets through dreams.",
    );
  });

  it("updates clean manual fields when same-movie backing data refreshes", async () => {
    const user = userEvent.setup();
    const { rerenderDialog } = renderDialog();

    await openManualTab(user);

    rerenderDialog({
      movie: buildMovie({
        title: "The Matrix Reloaded",
        year: nullableInt64(2003),
        release_date: nullableString("2003-05-15"),
        overview: nullableString("Neo faces a new threat from the machines."),
        certification: nullableString("R"),
      }),
    });

    await waitFor(() => {
      expect(getManualInput("Title")).toHaveValue("The Matrix Reloaded");
    });
    expect(getManualInput("Year").value).toBe("2003");
    expect(getManualInput("Release Date")).toHaveValue("2003-05-15");
    expect(getManualOverviewInput()).toHaveValue(
      "Neo faces a new threat from the machines.",
    );
  });

  it("preserves dirty manual fields when same-movie backing data refreshes", async () => {
    const user = userEvent.setup();
    const { rerenderDialog } = renderDialog();

    await openManualTab(user);
    await user.clear(getManualInput("Title"));
    await user.type(getManualInput("Title"), "My Matrix Cut");

    rerenderDialog({
      movie: buildMovie({
        title: "The Matrix Reloaded",
        year: nullableInt64(2003),
        overview: nullableString("Neo faces a new threat from the machines."),
      }),
    });

    await waitFor(() => {
      expect(getManualInput("Year").value).toBe("2003");
    });
    expect(getManualInput("Title")).toHaveValue("My Matrix Cut");
    expect(getManualOverviewInput()).toHaveValue(
      "Neo faces a new threat from the machines.",
    );
  });

  it("shows the release date of a movie whose date also has a time", async () => {
    const user = userEvent.setup();
    renderDialog({
      movie: buildMovie({ release_date: nullableString("1999-03-31T12:00:00Z") }),
    });
    await openManualTab(user);

    expect(screen.getByLabelText("Release Date")).toHaveValue("1999-03-31");
    await user.click(screen.getByRole("button", { name: "Save Changes" }));
    expect(apiMocks.updateMovieMetadata).not.toHaveBeenCalled();
  });

  it("saves only fields changed from the current manual baseline", async () => {
    apiMocks.updateMovieMetadata.mockResolvedValue(apiSuccess({}));

    const user = userEvent.setup();
    const { rerenderDialog, onOpenChange, queryClient } = renderDialog();
    const refreshOrder = recordRefreshOrder(queryClient, routerMocks.invalidate);
    // Lists elsewhere that show the movie's title.
    const libraryPage = [MOVIES_LIBRARY_KEY, 1, 24, "asc"];
    const searchPage = [SEARCH_CATEGORY_KEYS.movies, "matrix", 1, 24];
    queryClient.setQueryData(libraryPage, apiSuccess({}));
    queryClient.setQueryData(searchPage, apiSuccess({}));

    await openManualTab(user);

    rerenderDialog({
      movie: buildMovie({
        title: "The Matrix Reloaded",
        year: nullableInt64(2003),
        overview: nullableString("Neo faces a new threat from the machines."),
      }),
    });

    await waitFor(() => {
      expect(getManualInput("Title")).toHaveValue("The Matrix Reloaded");
    });

    await user.clear(getManualInput("Title"));
    await user.type(getManualInput("Title"), "The Matrix Reloaded: Edited");
    await user.clear(getManualInput("Year"));
    await user.type(getManualInput("Year"), "2004");
    await user.click(screen.getByRole("button", { name: "Save Changes" }));

    await waitFor(() => {
      expect(apiMocks.updateMovieMetadata).toHaveBeenCalledWith(17, {
        title: "The Matrix Reloaded: Edited",
        year: 2004,
      });
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
    await waitFor(() => {
      expect(routerMocks.invalidate).toHaveBeenCalledOnce();
    });
    expectRefetchedBeforeReload(refreshOrder, [LIBRARY_MOVIE_DETAILS_KEY, 17]);
    expect(queryClient.getQueryState(libraryPage)?.isInvalidated).toBe(true);
    expect(queryClient.getQueryState(searchPage)?.isInvalidated).toBe(true);
  });

  it("supports keyboard selection when identifying a movie with TMDB", async () => {
    apiMocks.searchTmdbMovies.mockResolvedValue(
      apiSuccess({
        results: [
          tmdbResult(),
          tmdbResult({
            tmdb_id: 605,
            title: "The Matrix Revolutions",
            release_date: "2003-11-05",
          }),
        ],
      }),
    );
    apiMocks.identifyMovie.mockResolvedValue(apiSuccess({}));

    const user = userEvent.setup();
    const { onOpenChange, queryClient } = renderDialog();
    const refreshOrder = recordRefreshOrder(queryClient, routerMocks.invalidate);

    const titleInput = screen.getByLabelText("Title");
    const applyButton = screen.getByRole("button", { name: "Apply Selected" });

    await waitFor(() => {
      expect(titleInput).toHaveFocus();
    });
    // The prefilled title is selected from its end back to its start, so the
    // field shows the beginning of a long title instead of its tail.
    expect(titleInput).toHaveProperty("selectionStart", 0);
    expect(titleInput).toHaveProperty(
      "selectionEnd",
      (titleInput as HTMLInputElement).value.length,
    );
    expect(titleInput).toHaveProperty("selectionDirection", "backward");
    expect(applyButton).toBeDisabled();

    await user.click(screen.getByRole("button", { name: "Search TMDB" }));

    await waitFor(() => {
      expect(apiMocks.searchTmdbMovies).toHaveBeenCalledWith({
        title: "The Matrix",
        year: 1999,
        tmdb_id: 603,
      });
    });

    const resultRadios = await screen.findAllByRole("radio");

    await user.tab();
    expect(resultRadios[0]).toHaveFocus();

    await user.keyboard("{Space}");
    await waitFor(() => {
      expect(resultRadios[0]).toBeChecked();
      expect(applyButton).toBeEnabled();
    });

    await user.keyboard("{ArrowDown}");
    expect(resultRadios[1]).toHaveFocus();
    await waitFor(() => {
      expect(resultRadios[1]).toBeChecked();
    });

    await user.click(applyButton);

    await waitFor(() => {
      expect(apiMocks.identifyMovie).toHaveBeenCalledWith(17, 605);
    });
    await waitFor(() => {
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    expect(screen.queryByRole("dialog", { name: "Edit Movie" }))
      .not.toBeInTheDocument();
    expect(toastMocks.success).toHaveBeenCalledWith(
      "Movie identified successfully",
      undefined,
    );
    await waitFor(() => {
      expect(routerMocks.invalidate).toHaveBeenCalledOnce();
    });
    expectRefetchedBeforeReload(refreshOrder, [LIBRARY_MOVIE_DETAILS_KEY, 17]);
  });

  it("sends each changed manual field, and 0 for a year cleared", async () => {
    apiMocks.updateMovieMetadata.mockResolvedValue(apiSuccess({}));
    const user = userEvent.setup();
    renderDialog();
    await openManualTab(user);

    await user.clear(getManualInput("Year"));
    const replace = async (label: string, value: string) => {
      const input = getManualInput(label);
      await user.clear(input);
      await user.type(input, value);
    };
    await replace("Certification", "PG-13");
    await replace("Language", "ja");
    await replace("Tagline", "Free your mind.");
    await replace("Poster Path", "/new-poster.jpg");
    await replace("Backdrop Path", "/new-backdrop.jpg");
    getManualInput("Release Date").focus();
    await user.clear(getManualInput("Release Date"));
    await user.type(getManualInput("Release Date"), "1999-06-11");
    await user.clear(getManualOverviewInput());
    await user.type(getManualOverviewInput(), "Neo wakes up.");
    await user.click(screen.getByRole("button", { name: "Save Changes" }));

    await waitFor(() => expect(apiMocks.updateMovieMetadata).toHaveBeenCalledOnce());
    expect(apiMocks.updateMovieMetadata).toHaveBeenCalledWith(17, {
      year: 0,
      release_date: "1999-06-11",
      overview: "Neo wakes up.",
      tag_line: "Free your mind.",
      certification: "PG-13",
      poster_path: "/new-poster.jpg",
      backdrop_path: "/new-backdrop.jpg",
      language: "ja",
    });
  });

  it("saves nothing, and says so, when no field changed", async () => {
    const user = userEvent.setup();
    const { onOpenChange } = renderDialog();
    await openManualTab(user);

    await user.click(screen.getByRole("button", { name: "Save Changes" }));

    expect(toastMocks.info).toHaveBeenCalledWith("No changes to save", undefined);
    expect(apiMocks.updateMovieMetadata).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Save Changes" })).toBeEnabled();
  });

  it("keeps the dialog open with the edit when the server refuses it", async () => {
    apiMocks.updateMovieMetadata.mockResolvedValue(apiFailure("title is too long", 400));
    const user = userEvent.setup();
    const { onOpenChange } = renderDialog();
    await openManualTab(user);

    await user.clear(getManualInput("Title"));
    await user.type(getManualInput("Title"), "The Matrix: Director's Cut");
    await user.click(screen.getByRole("button", { name: "Save Changes" }));

    await waitFor(() => expect(toastMocks.error).toHaveBeenCalledOnce());
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(getManualInput("Title")).toHaveValue("The Matrix: Director's Cut");
    expect(screen.getByRole("button", { name: "Save Changes" })).toBeEnabled();
    expect(routerMocks.invalidate).not.toHaveBeenCalled();
  });

  async function startSave(tab: "TMDB" | "manual", user: ReturnType<typeof userEvent.setup>) {
    let answer: (value: unknown) => void = () => {};
    const held = new Promise(resolve => { answer = resolve; });
    apiMocks.searchTmdbMovies.mockResolvedValue(apiSuccess({ results: [tmdbResult()] }));
    apiMocks.identifyMovie.mockReturnValue(held);
    apiMocks.updateMovieMetadata.mockReturnValue(held);
    const view = renderDialog();

    if (tab === "TMDB") {
      await user.click(screen.getByRole("button", { name: "Search TMDB" }));
      await user.click(await screen.findByRole("radio"));
      goOffline();
      await user.click(screen.getByRole("button", { name: "Apply Selected" }));
    } else {
      await openManualTab(user);
      await user.type(getManualInput("Title"), " Again");
      goOffline();
      await user.click(screen.getByRole("button", { name: "Save Changes" }));
    }
    return { ...view, answer: (value: unknown) => answer(value) };
  }

  it.each([
    ["TMDB", "Apply Selected", "Applying…"],
    ["manual", "Save Changes", "Saving…"],
  ] as const)("holds the dialog while a %s save runs, even offline", async (tab, label, busyLabel) => {
    const user = userEvent.setup();
    const { onOpenChange, answer } = await startSave(tab, user);
    const dialog = screen.getByRole("dialog");

    await expectDialogHeld(user, dialog, busyLabel);
    // Another tab would take the saving one away, and focus with it.
    for (const other of screen.getAllByRole("tab")) expect(other).toBeDisabled();
    if (tab === "manual") {
      expect(getManualInput("Title")).toHaveAttribute("readonly");
      expect(screen.getByRole("textbox", { name: "Overview" })).toHaveAttribute("readonly");
    }
    expect(onOpenChange).not.toHaveBeenCalled();

    answer(apiFailure("offline"));
    await expectDialogReleased(dialog, label);
    expect(toastMocks.error).toHaveBeenCalledOnce();
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it.each(["TMDB", "manual"] as const)(
    "leaves another movie's dialog open when an earlier %s save lands",
    async tab => {
      const user = userEvent.setup();
      const { onOpenChange, rerenderDialog, answer } = await startSave(tab, user);

      // Back or Forward, with the dialog up.
      rerenderDialog({ movieId: 18, movie: buildMovie({ id: 18, title: "Inception" }) });
      answer(apiSuccess({}));

      await waitFor(() => expect(toastMocks.success).toHaveBeenCalledOnce());
      await act(() => new Promise(resolve => setTimeout(resolve, 0)));
      expect(onOpenChange).not.toHaveBeenCalled();
    },
  );
});
