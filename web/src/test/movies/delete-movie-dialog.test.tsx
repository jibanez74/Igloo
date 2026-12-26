import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import DeleteMovieDialog from "@/components/movies/DeleteMovieDialog";
import {
  CONTINUE_WATCHING_KEY,
  LATEST_MOVIES_KEY,
  LIBRARY_MOVIE_DETAILS_KEY,
  MOVIES_LIBRARY_KEY,
  MOVIES_LIKED_KEY,
  MOVIES_STATS_KEY,
} from "@/lib/constants";
import { apiFailure, apiSuccess } from "../helpers/api";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";

const mocks = vi.hoisted(() => ({
  deleteMovie: vi.fn(),
  navigate: vi.fn(),
  router: { state: { location: { pathname: "/movies/7" } } },
  showActionFailed: vi.fn(),
  showDeleted: vi.fn(),
}));

vi.mock("@/lib/api", () => ({
  deleteMovie: mocks.deleteMovie,
}));

vi.mock("@/lib/toast-helpers", () => ({
  showActionFailed: mocks.showActionFailed,
  showDeleted: mocks.showDeleted,
}));

vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWith({
    useNavigate: () => mocks.navigate,
    useRouter: () => mocks.router,
  }),
);

const MOVIE_ID = 7;

function renderDialog() {
  const onOpenChange = vi.fn();
  const queryClient = createTestQueryClient();
  // Cached lists that can each hold the movie being deleted.
  const listKeys = [
    [MOVIES_LIBRARY_KEY, 1, "asc"],
    [MOVIES_STATS_KEY],
    [MOVIES_LIKED_KEY, 1],
    [LATEST_MOVIES_KEY],
    [CONTINUE_WATCHING_KEY],
  ];
  for (const key of listKeys) {
    queryClient.setQueryData(key, apiSuccess({}));
  }
  queryClient.setQueryData([LIBRARY_MOVIE_DETAILS_KEY, MOVIE_ID], apiSuccess({}));

  renderWithQueryClient(
    <DeleteMovieDialog
      movieId={MOVIE_ID}
      movieTitle="Heat"
      open
      onOpenChange={onOpenChange}
    />,
    { queryClient },
  );

  return { queryClient, listKeys, onOpenChange };
}

describe("DeleteMovieDialog", () => {
  beforeEach(() => {
    mocks.router.state.location.pathname = "/movies/7";
    mocks.navigate.mockResolvedValue(undefined);
  });

  it("drops the movie and marks every list that could show it stale", async () => {
    mocks.deleteMovie.mockResolvedValue({ error: false });
    const user = userEvent.setup();
    const { queryClient, listKeys } = renderDialog();

    await user.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(mocks.navigate).toHaveBeenCalledWith({ to: "/" });
    });
    await waitFor(() => {
      for (const key of listKeys) {
        expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
      }
    });
    expect(
      queryClient.getQueryData([LIBRARY_MOVIE_DETAILS_KEY, MOVIE_ID]),
    ).toBeUndefined();
    expect(mocks.showDeleted).toHaveBeenCalledWith('"Heat"');
  });

  it("keeps the caches and stays put when the server refuses", async () => {
    mocks.deleteMovie.mockResolvedValue(apiFailure("Movie is playing."));
    const user = userEvent.setup();
    const { queryClient, listKeys } = renderDialog();

    await user.click(screen.getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(mocks.showActionFailed).toHaveBeenCalledWith(
        "delete movie",
        expect.objectContaining({ error: true, message: "Movie is playing." }),
      );
    });
    expect(mocks.navigate).not.toHaveBeenCalled();
    for (const key of listKeys) {
      expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
    }
  });

  it("holds the dialog and the file choice while the delete runs", async () => {
    let answer: (value: unknown) => void = () => {};
    mocks.deleteMovie.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    const user = userEvent.setup();
    renderDialog();
    const dialog = screen.getByRole("alertdialog", { name: "Delete Movie" });

    await user.click(screen.getByRole("button", { name: "Delete" }));
    await expectDialogHeld(user, dialog, "Deleting...");
    const file = screen.getByRole("checkbox", { name: /delete the movie file/ });
    await user.click(file);
    expect(file).not.toBeChecked();
    expect(mocks.deleteMovie).toHaveBeenCalledExactlyOnceWith(MOVIE_ID, false);

    screen.getByRole("button", { name: "Deleting..." }).focus();
    answer(apiFailure("Movie is playing."));
    await expectDialogReleased(dialog, "Delete");
  });

  it("leaves a reader who went elsewhere during the delete where they are", async () => {
    let answer: (value: unknown) => void = () => {};
    mocks.deleteMovie.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    const user = userEvent.setup();
    const { queryClient, listKeys, onOpenChange } = renderDialog();
    await user.click(screen.getByRole("button", { name: "Delete" }));

    mocks.router.state.location.pathname = "/movies/8";
    answer({ error: false });

    await waitFor(() =>
      expect(queryClient.getQueryState(listKeys[0])?.isInvalidated).toBe(true),
    );
    expect(mocks.showDeleted).toHaveBeenCalledWith('"Heat"');
    expect(mocks.navigate).not.toHaveBeenCalled();
    // Their next page may still be loading, with this one on screen.
    expect(onOpenChange).toHaveBeenCalledExactlyOnceWith(false);
  });
});
