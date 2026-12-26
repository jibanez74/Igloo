import { onlineManager } from "@tanstack/react-query";
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import AddToPlaylistDialog from "@/components/shared/AddToPlaylistDialog";
import {
  FOCUS_VISIBLE_RING_CLASS,
  MOVIE_PLAYLIST_DETAILS_KEY,
  MOVIE_PLAYLIST_MOVIES_KEY,
  MOVIE_PLAYLISTS_KEY,
  PLAYLISTS_KEY,
} from "@/lib/constants";
import type { PlaylistKind } from "@/lib/playlist-kinds";
import type { ApiResponseType } from "@/types/api";
import type { MoviePlaylistsListResponseType } from "@/types/movies";
import type { PlaylistsListResponseType } from "@/types/music";
import { addMoviesToMoviePlaylist, addTracksToPlaylist } from "@/lib/api";
import { showActionFailed, showAdded, showInfo } from "@/lib/toast-helpers";
import { apiFailure, apiSuccess, deferred } from "../helpers/api";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";
import { moviePlaylistSummary } from "../helpers/movies";
import { playlistSummary } from "../helpers/music";
import { goOffline } from "../helpers/offline";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";

const getPlaylistsMock = vi.fn();
const getMoviePlaylistsMock = vi.fn();
const addTracksToPlaylistMock = vi.mocked(addTracksToPlaylist);
const addMoviesToMoviePlaylistMock = vi.mocked(addMoviesToMoviePlaylist);
const showAddedMock = vi.mocked(showAdded);
const showInfoMock = vi.mocked(showInfo);
const showActionFailedMock = vi.mocked(showActionFailed);

vi.mock("@/lib/api", async importOriginal => {
  const { mockApiRequest } = await import("../helpers/api");
  return {
    ...(await mockApiRequest(importOriginal, {
      "/api/music/playlists": () => getPlaylistsMock(),
      "/api/movies/playlists": () => getMoviePlaylistsMock(),
    })),
    addTracksToPlaylist: vi.fn(),
    addMoviesToMoviePlaylist: vi.fn(),
  };
});

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  showAdded: vi.fn(),
  showInfo: vi.fn(),
  showActionFailed: vi.fn(),
}));

function musicPlaylists(): ApiResponseType<PlaylistsListResponseType> {
  return apiSuccess({
    playlists: Array.from({ length: 6 }, (_, index) =>
      playlistSummary({
        id: index + 1,
        name: `Playlist ${index + 1}`,
        track_count: index,
      }),
    ),
  });
}

function moviePlaylists(): ApiResponseType<MoviePlaylistsListResponseType> {
  return apiSuccess({
    playlists: [
      moviePlaylistSummary({ id: 2, name: "Friday Feature", movie_count: 7 }),
      moviePlaylistSummary({ id: 3, name: "Solo Picks", movie_count: 1 }),
      // Shared for viewing only: the picker leaves it out.
      moviePlaylistSummary({
        id: 4,
        name: "Guest Picks",
        user_id: 2,
        is_owner: false,
        can_edit: false,
      }),
    ],
  });
}

function renderDialog(kind: PlaylistKind) {
  const queryClient = createTestQueryClient();
  const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");
  const onOpenChange = vi.fn();

  if (kind === "music") {
    const response = musicPlaylists();
    queryClient.setQueryData([PLAYLISTS_KEY], response);
    getPlaylistsMock.mockResolvedValue(response);
  } else {
    const response = moviePlaylists();
    queryClient.setQueryData([MOVIE_PLAYLISTS_KEY], response);
    getMoviePlaylistsMock.mockResolvedValue(response);
  }

  const view = renderWithQueryClient(
    <AddToPlaylistDialog
      kind={kind}
      open
      onOpenChange={onOpenChange}
      itemId={7}
      itemTitle="First Contact"
    />,
    { queryClient },
  );

  return { ...view, invalidateSpy, onOpenChange };
}

beforeEach(() => {
  getPlaylistsMock.mockReset();
  getMoviePlaylistsMock.mockReset();
  addTracksToPlaylistMock.mockReset();
  addMoviesToMoviePlaylistMock.mockReset();
});

describe("AddToPlaylistDialog", () => {
  it("offers Try again instead of the empty copy when the playlists fail to load", async () => {
    const user = userEvent.setup();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([PLAYLISTS_KEY], apiFailure("failed to list playlists", 500));
    getPlaylistsMock.mockResolvedValue(musicPlaylists());

    renderWithQueryClient(
      <AddToPlaylistDialog
        kind="music"
        open
        onOpenChange={vi.fn()}
        itemId={7}
        itemTitle="First Contact"
      />,
      { queryClient },
    );

    expect(screen.getByRole("alert")).toHaveTextContent(
      "Couldn’t load your playlists.",
    );
    expect(
      screen.queryByText("No playlists yet. Create one to get started."),
    ).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Try again" }));

    await waitFor(() => {
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
    expect(getPlaylistsMock).toHaveBeenCalled();
  });

  it("does not say there are no playlists while the list waits for the connection", async () => {
    goOffline();
    getPlaylistsMock.mockResolvedValue(musicPlaylists());

    renderWithQueryClient(
      <AddToPlaylistDialog
        kind="music"
        open
        onOpenChange={vi.fn()}
        itemId={7}
        itemTitle="First Contact"
      />,
    );

    const emptyCopy = "No playlists yet. Create one to get started.";
    expect(screen.queryByText(emptyCopy)).toBeNull();
    expect(screen.getByLabelText("Loading")).toBeInTheDocument();

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByRole("button", { name: /^Playlist 2/ })).toBeInTheDocument();
    expect(screen.queryByLabelText("Loading")).toBeNull();
  });

  it("gives the playlist search input an accessible name", () => {
    renderDialog("music");

    expect(screen.getByLabelText("Search playlists")).toBeInTheDocument();
  });

  it("says how many playlists the track went to, singular when it is one", async () => {
    const user = userEvent.setup();
    addTracksToPlaylistMock.mockResolvedValue(apiSuccess({ added: 1, skipped: 0 }));
    renderDialog("music");

    await user.click(screen.getByRole("button", { name: /^Playlist 2/ }));
    await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));

    await waitFor(() => {
      expect(showAddedMock).toHaveBeenCalledWith("Track", "to 1 playlist");
    });
    expect(addTracksToPlaylistMock).toHaveBeenCalledWith(2, [7]);
  });

  it("lists the movie playlists the viewer may edit, with their movie counts", () => {
    renderDialog("movie");

    expect(
      screen.getByRole("button", { name: "Friday Feature 7 movies" }),
    ).toHaveAttribute("aria-pressed", "false");
    expect(
      screen.getByRole("button", { name: "Solo Picks 1 movie" }),
    ).toBeInTheDocument();
    expect(screen.queryByText("Guest Picks")).not.toBeInTheDocument();
    // A row is a toggle button and is ringed like every other control.
    expect(
      screen.getByRole("button", { name: "Friday Feature 7 movies" }),
    ).toHaveClass(...FOCUS_VISIBLE_RING_CLASS.split(" "));
    // Three playlists is under the search threshold.
    expect(screen.queryByLabelText("Search playlists")).not.toBeInTheDocument();
  });

  it("adds a movie through the movie playlist client and refreshes that playlist", async () => {
    const user = userEvent.setup();
    // Answer only once the pending state has rendered: the dialog must still
    // close from that render, where its Cancel path is held.
    const response = deferred<ApiResponseType<{ added: number; skipped: number }>>();
    addMoviesToMoviePlaylistMock.mockReturnValue(response.promise);
    const { invalidateSpy, onOpenChange } = renderDialog("movie");

    await user.click(screen.getByRole("button", { name: /^Friday Feature/ }));
    await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));
    await screen.findByRole("button", { name: /Adding\.\.\./ });
    response.resolve(apiSuccess({ added: 1, skipped: 0 }));

    await waitFor(() => {
      expect(showAddedMock).toHaveBeenCalledWith("Movie", "to 1 playlist");
    });
    expect(addMoviesToMoviePlaylistMock).toHaveBeenCalledWith(2, [7]);
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: [MOVIE_PLAYLIST_MOVIES_KEY, 2],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: [MOVIE_PLAYLIST_DETAILS_KEY, 2],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: [MOVIE_PLAYLISTS_KEY],
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("says the movie was already there when the server skipped it", async () => {
    const user = userEvent.setup();
    addMoviesToMoviePlaylistMock.mockResolvedValue(apiSuccess({ added: 0, skipped: 1 }));
    const { invalidateSpy, onOpenChange } = renderDialog("movie");

    await user.click(screen.getByRole("button", { name: /^Solo Picks/ }));
    await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));

    await waitFor(() => {
      expect(showInfoMock).toHaveBeenCalledWith(
        "Movie already in selected playlists",
      );
    });
    expect(invalidateSpy).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  // The client answers failures as envelopes rather than throwing, so a
  // refused add must be told apart from a skipped duplicate.
  it("reports a refused add as a failure and keeps the dialog open", async () => {
    const user = userEvent.setup();
    const failure = apiFailure("internal_error", 500);
    addMoviesToMoviePlaylistMock.mockResolvedValue(failure);
    const { onOpenChange } = renderDialog("movie");

    await user.click(screen.getByRole("button", { name: /^Solo Picks/ }));
    await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));

    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "add movie to playlists",
        failure,
      );
    });
    expect(showInfoMock).not.toHaveBeenCalled();
    expect(showAddedMock).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(screen.getByRole("dialog", { name: "Add to Playlist" })).toBeInTheDocument();
  });

  it("holds the dialog while the add runs, even offline", async () => {
    const user = userEvent.setup();
    const held = deferred<ReturnType<typeof apiFailure>>();
    addMoviesToMoviePlaylistMock.mockReturnValue(held.promise);
    const { onOpenChange } = renderDialog("movie");
    const dialog = screen.getByRole("dialog", { name: "Add to Playlist" });
    const row = screen.getByRole("button", { name: /^Solo Picks/ });

    await user.click(row);
    goOffline();
    await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));
    await expectDialogHeld(user, dialog, "Adding...");
    // What is being sent does not change.
    expect(row).toHaveAttribute("aria-disabled", "true");
    await user.click(row);
    expect(row).toHaveAttribute("aria-pressed", "true");
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(addMoviesToMoviePlaylistMock).toHaveBeenCalledOnce();

    screen.getByRole("button", { name: "Adding..." }).focus();
    held.resolve(apiFailure("offline"));
    await expectDialogReleased(dialog, "Add to 1 Playlist");
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });
});
