import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useRef, useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import RequestMovieDialog from "@/components/movies/RequestMovieDialog";
import { AUTH_USER_KEY, NOTIFICATIONS_UNREAD_COUNT_KEY } from "@/lib/constants";
import type { CreateNotificationResponseType } from "@/types/notifications";
import type { TmdbSearchResultType } from "@/types/movies";
import { apiFailure, apiSuccess } from "../helpers/api";
import { authUserData } from "../helpers/fixtures";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import { expectDialogHeld } from "../helpers/held-dialog";
import { goOffline } from "../helpers/offline";

const apiMocks = vi.hoisted(() => ({
  createNotification: vi.fn(),
  searchTmdbMovies: vi.fn(),
}));
const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showCreated: vi.fn((title: string, description?: string) => {
    const toast = document.createElement("div");
    toast.setAttribute("role", "status");
    toast.dataset.testid = "toast";
    toast.textContent = description
      ? `${title} created ${description}`
      : `${title} created`;
    document.body.append(toast);
  }),
  showInfo: vi.fn(),
}));

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWithAnchorLinks(),
);

vi.mock("@/lib/api", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  ...apiMocks,
}));

vi.mock("@/lib/toast-helpers", () => toastMocks);

function authUser() {
  return authUserData({
    id: 7,
    name: "Movie Fan",
    email: "movie-fan@example.com",
  });
}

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

function notificationResponse(): CreateNotificationResponseType {
  return { error: false };
}

function renderDialog() {
  const queryClient = createTestQueryClient();
  queryClient.setQueryData([AUTH_USER_KEY], apiSuccess({ user: authUser() }));
  const onOpenChange = vi.fn();

  function DialogHarness() {
    const [open, setOpen] = useState(true);
    const restoreFocusRef = useRef<HTMLButtonElement | null>(null);

    return (
      <>
        <button ref={restoreFocusRef} type="button" onClick={() => setOpen(true)}>
          More options
        </button>
        <RequestMovieDialog
          open={open}
          onOpenChange={(nextOpen) => {
            onOpenChange(nextOpen);
            setOpen(nextOpen);
          }}
          restoreFocusRef={restoreFocusRef}
        />
      </>
    );
  }

  renderWithQueryClient(<DialogHarness />, { queryClient });

  return { onOpenChange, queryClient };
}

afterEach(() => {
  document
    .querySelectorAll('[data-testid="toast"]')
    .forEach(element => element.remove());
});

describe("RequestMovieDialog", () => {
  it("focuses the title field and keeps Send Request disabled before selection", async () => {
    renderDialog();

    const titleInput = screen.getByLabelText("Title");

    await waitFor(() => {
      expect(titleInput).toHaveFocus();
    });
    expect(screen.getByRole("button", { name: "Send Request" })).toBeDisabled();
  });

  it("searches TMDB and submits a movie request notification", async () => {
    apiMocks.searchTmdbMovies.mockResolvedValue(
      apiSuccess({
        results: [
          tmdbResult({
            tmdb_id: 220289,
            title: "Coherence",
            release_date: "2014-09-19",
            overview: "Friends gather during a comet sighting.",
          }),
        ],
      }),
    );
    apiMocks.createNotification.mockResolvedValue(notificationResponse());

    const user = userEvent.setup();
    const { onOpenChange, queryClient } = renderDialog();
    queryClient.setQueryData([NOTIFICATIONS_UNREAD_COUNT_KEY], apiSuccess({ unread_count: 0 }));

    await user.type(screen.getByLabelText("Title"), "Coherence");
    await user.type(screen.getByLabelText("Year"), "2013");
    await user.click(screen.getByRole("button", { name: "Search TMDB" }));

    await waitFor(() => {
      expect(apiMocks.searchTmdbMovies).toHaveBeenCalledWith({
        title: "Coherence",
        year: 2013,
      });
    });

    const resultRadio = await screen.findByRole("radio", { name: /Coherence/i });
    expect(document.querySelector("[role=dialog] img")).toHaveAttribute(
      "srcset",
      expect.stringContaining("/w342/matrix.jpg 342w"),
    );
    const sendRequestButton = screen.getByRole("button", { name: "Send Request" });

    expect(sendRequestButton).toBeDisabled();

    await user.tab();
    expect(resultRadio).toHaveFocus();

    await user.keyboard("{Space}");
    await waitFor(() => {
      expect(resultRadio).toBeChecked();
      expect(sendRequestButton).toBeEnabled();
    });

    await user.click(sendRequestButton);

    await waitFor(() => {
      expect(apiMocks.createNotification).toHaveBeenCalledWith({
        title: "movie_request",
        message: [
          "Requester: Movie Fan <movie-fan@example.com>",
          "Movie: Coherence",
          "Year: 2014",
          "TMDB ID: 220289",
          "TMDB URL: https://www.themoviedb.org/movie/220289",
        ].join("\n"),
      });
    });

    await waitFor(() => {
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });
    expect(screen.queryByRole("dialog", { name: "Request Movie" }))
      .not.toBeInTheDocument();
    // An admin's own bell counts the request without waiting for its poll.
    expect(
      queryClient.getQueryState([NOTIFICATIONS_UNREAD_COUNT_KEY])?.isInvalidated,
    ).toBe(true);

    expect(
      await screen.findByText(
        /"Coherence" was sent to the admin notification queue/,
      ),
    ).toBeVisible();
    expect(toastMocks.showCreated).toHaveBeenCalledWith(
      "Movie request",
      "\"Coherence\" was sent to the admin notification queue.",
    );

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "More options" })).toHaveFocus();
    });
  });

  it("blocks sending a request when the movie already exists in the library", async () => {
    apiMocks.searchTmdbMovies.mockResolvedValue(
      apiSuccess({
        results: [
          tmdbResult({
            tmdb_id: 603,
            title: "The Matrix",
            already_in_library: false,
          }),
          tmdbResult({
            tmdb_id: 604,
            title: "The Matrix Reloaded",
            already_in_library: true,
            library_movie_id: 22,
          }),
        ],
      }),
    );

    const user = userEvent.setup();
    renderDialog();

    await user.type(screen.getByLabelText("Title"), "The Matrix");
    await user.click(screen.getByRole("button", { name: "Search TMDB" }));

    const resultRadios = await screen.findAllByRole("radio");
    const sendRequestButton = screen.getByRole("button", { name: "Send Request" });

    await user.tab();
    expect(resultRadios[0]).toHaveFocus();

    await user.keyboard("{Space}");
    await waitFor(() => {
      expect(resultRadios[0]).toBeChecked();
      expect(sendRequestButton).toBeEnabled();
    });

    await user.keyboard("{ArrowDown}");
    expect(resultRadios[1]).toHaveFocus();
    await waitFor(() => {
      expect(resultRadios[1]).toBeChecked();
      expect(sendRequestButton).toBeDisabled();
    });

    await user.tab();

    expect(screen.getByRole("link", { name: "Open existing movie" }))
      .toHaveFocus();
    expect(screen.getByRole("link", { name: "Open existing movie" }))
      .toHaveAttribute("href", "/movies/22");
    expect(sendRequestButton).toBeDisabled();
    expect(apiMocks.createNotification).not.toHaveBeenCalled();
  });

  it("holds the dialog and the pick while the request runs, even offline", async () => {
    const user = userEvent.setup();
    let answer: (value: unknown) => void = () => {};
    apiMocks.searchTmdbMovies.mockResolvedValue(
      apiSuccess({ results: [tmdbResult(), tmdbResult({
        tmdb_id: 604, title: "Reloaded", already_in_library: true, library_movie_id: 22,
      })] }),
    );
    apiMocks.createNotification.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    const { onOpenChange } = renderDialog();
    const dialog = screen.getByRole("dialog");

    await user.type(screen.getByLabelText("Title"), "The Matrix");
    await user.click(screen.getByRole("button", { name: "Search TMDB" }));
    const [first, second] = await screen.findAllByRole("radio");
    await user.click(first);
    goOffline();
    await user.click(screen.getByRole("button", { name: "Send Request" }));

    await expectDialogHeld(user, dialog, "Sending request…");
    // It would leave the page, and the dialog, during the request.
    const link = screen.getByRole("link", { name: "Open existing movie" });
    expect(link).toHaveAttribute("aria-disabled", "true");
    expect(link).not.toHaveAttribute("href");
    // A new search would clear the pick.
    expect(screen.getByRole("button", { name: "Search TMDB" })).toBeDisabled();
    await user.click(second);
    expect(first).toBeChecked();
    expect(apiMocks.createNotification).toHaveBeenCalledOnce();

    answer(apiFailure("offline"));
    await waitFor(() => expect(toastMocks.showActionFailed).toHaveBeenCalledOnce());
    expect(dialog).toHaveAttribute("data-state", "open");
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledExactlyOnceWith(false);
  });
});
