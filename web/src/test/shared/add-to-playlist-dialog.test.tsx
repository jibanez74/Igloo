import { onlineManager, type QueryClient } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { beforeEach, describe, expect, it, vi, type Mock } from "vitest";
import AddToPlaylistDialog from "@/components/shared/AddToPlaylistDialog";
import {
  FOCUS_VISIBLE_RING_CLASS,
  LIVE_ANNOUNCE_DELAY_MS,
  MOVIE_PLAYLIST_DETAILS_KEY,
  MOVIE_PLAYLIST_MOVIES_KEY,
  MOVIE_PLAYLISTS_KEY,
  PLAYLISTS_KEY,
} from "@/lib/constants";
import { PLAYLIST_KINDS, type PlaylistKind } from "@/lib/playlist-kinds";
import type { ApiResponseType } from "@/types/api";
import type { MoviePlaylistsListResponseType } from "@/types/movies";
import type { PlaylistsListResponseType } from "@/types/music";
import {
  addMoviesToMoviePlaylist,
  addTracksToPlaylist,
  createMoviePlaylist,
  createPlaylist,
} from "@/lib/api";
import { showActionFailed, showAdded, showCreated, showInfo } from "@/lib/toast-helpers";
import { apiFailure, apiSuccess, deferred } from "../helpers/api";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";
import { moviePlaylist, moviePlaylistSummary } from "../helpers/movies";
import { playlist, playlistSummary } from "../helpers/music";
import { goOffline } from "../helpers/offline";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";

const getPlaylistsMock = vi.fn();
const getMoviePlaylistsMock = vi.fn();
const addTracksToPlaylistMock = vi.mocked(addTracksToPlaylist);
const addMoviesToMoviePlaylistMock = vi.mocked(addMoviesToMoviePlaylist);
const createPlaylistMock = vi.mocked(createPlaylist);
const createMoviePlaylistMock = vi.mocked(createMoviePlaylist);
const showAddedMock = vi.mocked(showAdded);
const showCreatedMock = vi.mocked(showCreated);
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
    createPlaylist: vi.fn(),
    createMoviePlaylist: vi.fn(),
  };
});

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  showAdded: vi.fn(),
  showCreated: vi.fn(),
  showInfo: vi.fn(),
  showActionFailed: vi.fn(),
}));

// The create form reloads a renamed playlist's route; the tests render
// without a router.
vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWith({
    useRouter: () => ({ invalidate: vi.fn() }),
  }),
);

const EMPTY_COPY = "No playlists yet. Create one to get started.";

type EmptyPicker = {
  kind: PlaylistKind;
  list: Mock;
  create: Mock;
  add: Mock;
  /** A first answer with no playlist the viewer may edit. */
  nothingEditable: () => unknown;
  created: () => unknown;
  listed: () => unknown;
  row: string;
  item: string;
};

// One row per library: the picker is shared, so each case runs for both.
const EMPTY_PICKERS: EmptyPicker[] = [
  {
    kind: "music",
    list: getPlaylistsMock,
    create: createPlaylistMock,
    add: addTracksToPlaylistMock,
    // Shared for viewing only: still nothing to add to.
    nothingEditable: () =>
      apiSuccess({
        playlists: [playlistSummary({ id: 4, name: "Guest Mix", is_owner: false, can_edit: false })],
      }),
    created: () => apiSuccess({ playlist: playlist({ id: 9, name: "Road Trip" }) }),
    listed: () => apiSuccess({ playlists: [playlistSummary({ id: 9, name: "Road Trip" })] }),
    row: "Road Trip 0 tracks",
    item: "Track",
  },
  {
    kind: "movie",
    list: getMoviePlaylistsMock,
    create: createMoviePlaylistMock,
    add: addMoviesToMoviePlaylistMock,
    nothingEditable: () => apiSuccess({ playlists: [] }),
    created: () => apiSuccess({ playlist: moviePlaylist({ id: 9, name: "Road Trip" }) }),
    listed: () => apiSuccess({ playlists: [moviePlaylistSummary({ id: 9, name: "Road Trip" })] }),
    row: "Road Trip 0 movies",
    item: "Movie",
  },
];

function renderEmptyPicker({ kind, list, nothingEditable }: EmptyPicker) {
  list.mockResolvedValueOnce(nothingEditable());
  const onOpenChange = vi.fn();
  const queryClient = createTestQueryClient();
  renderWithQueryClient(
    <AddToPlaylistDialog
      kind={kind}
      open
      onOpenChange={onOpenChange}
      itemId={7}
      itemTitle="First Contact"
    />,
    { queryClient },
  );
  return { onOpenChange, queryClient };
}

/** The empty box's own line: the live region says the same words. */
function emptyCopy() {
  return screen.queryByText(EMPTY_COPY, { selector: "p" });
}

function announcements() {
  return screen.getAllByRole("status").map(region => region.textContent);
}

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

  return { ...view, queryClient, invalidateSpy, onOpenChange };
}

beforeEach(() => {
  getPlaylistsMock.mockReset();
  getMoviePlaylistsMock.mockReset();
  addTracksToPlaylistMock.mockReset();
  addMoviesToMoviePlaylistMock.mockReset();
  createPlaylistMock.mockReset();
  createMoviePlaylistMock.mockReset();
  showCreatedMock.mockReset();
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
    expect(screen.queryByRole("button", { name: "New playlist" })).not.toBeInTheDocument();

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
    expect(screen.queryByRole("button", { name: "New playlist" })).toBeNull();
    expect(screen.getByLabelText("Loading")).toBeInTheDocument();

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByRole("button", { name: /^Playlist 2/ })).toBeInTheDocument();
    expect(screen.queryByLabelText("Loading")).toBeNull();
  });

  it("starts on its title while the list loads, so the rows arrive after focus", async () => {
    const user = userEvent.setup();
    const list = deferred<unknown>();
    getPlaylistsMock.mockReturnValue(list.promise);
    renderWithQueryClient(
      <AddToPlaylistDialog
        kind="music"
        open
        onOpenChange={vi.fn()}
        itemId={7}
        itemTitle="First Contact"
      />,
    );

    const title = screen.getByRole("heading", { name: "Add to Playlist" });
    expect(title).toHaveFocus();

    list.resolve(musicPlaylists());
    const search = await screen.findByLabelText("Search playlists");
    expect(title).toHaveFocus();
    await user.tab();
    expect(search).toHaveFocus();
  });

  it("starts on the first control when the list is already there", () => {
    renderDialog("movie");

    expect(screen.getByRole("button", { name: /^Friday Feature/ })).toHaveFocus();
  });

  it("announces a search that matches nothing, each time it happens", async () => {
    const user = userEvent.setup();
    const noMatch = "No playlists match your search.";
    renderDialog("music");

    // The selection's own line must not keep the search's from being said.
    await user.click(screen.getByRole("button", { name: /^Playlist 2/ }));
    await waitFor(() =>
      expect(announcements()).toContain("Playlist 2 selected. 1 playlist selected."),
    );

    const search = screen.getByLabelText("Search playlists");
    await user.type(search, "zz");
    await waitFor(() => expect(announcements()).toContain(noMatch));
    const firstRegion = announcements().indexOf(noMatch);

    await user.clear(search);
    await user.type(search, "zz");
    // The other region of the pair: said again, not left standing.
    await waitFor(() => expect(announcements().indexOf(noMatch)).toBe(1 - firstRegion));
  });

  it("keeps the rows and the selection when the list cannot be read again", async () => {
    const user = userEvent.setup();
    const { queryClient } = renderDialog("movie");
    const row = screen.getByRole("button", { name: /^Solo Picks/ });
    await user.click(row);

    getMoviePlaylistsMock.mockResolvedValue(apiFailure("failed to list playlists", 500));
    await act(() => queryClient.refetchQueries({ queryKey: [MOVIE_PLAYLISTS_KEY] }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load your playlists.");
    expect(row).toBeInTheDocument();
    expect(row).toHaveFocus();
    expect(row).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: /^Friday Feature/ })).toBeInTheDocument();
    expect(screen.queryByText("Guest Picks")).not.toBeInTheDocument();

    await user.click(row);
    expect(screen.getByRole("button", { name: "Add to Playlists" })).toBeDisabled();
  });

  it("says how many playlists are listed when they arrive after focus", async () => {
    const list = deferred<unknown>();
    getPlaylistsMock.mockReturnValue(list.promise);
    renderWithQueryClient(
      <AddToPlaylistDialog
        kind="music"
        open
        onOpenChange={vi.fn()}
        itemId={7}
        itemTitle="First Contact"
      />,
    );
    expect(screen.getByRole("heading", { name: "Add to Playlist" })).toHaveFocus();

    list.resolve(musicPlaylists());
    await waitFor(() => expect(announcements()).toContain("6 playlists listed."));
  });

  it("says nothing of the list when it was there at the opening", async () => {
    const user = userEvent.setup();
    renderDialog("music");

    // Its own line comes through, so the region had the time to speak.
    await user.click(screen.getByRole("button", { name: /^Playlist 2/ }));
    await waitFor(() =>
      expect(announcements()).toContain("Playlist 2 selected. 1 playlist selected."),
    );
    expect(announcements()).not.toContain("6 playlists listed.");
  });

  describe("after a failed load", () => {
    function renderFailedPicker() {
      const queryClient = createTestQueryClient();
      queryClient.setQueryData([PLAYLISTS_KEY], apiFailure("failed to list playlists", 500));
      const answer = deferred<unknown>();
      getPlaylistsMock.mockReturnValue(answer.promise);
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
      const retry = screen.getByRole("button", { name: "Try again" });
      retry.focus();
      return { answer, retry, queryClient };
    }

    // The alert goes, and the pressed button with it.
    it("moves focus to the title and says the list has come when Try again works", async () => {
      const user = userEvent.setup();
      const { answer } = renderFailedPicker();

      await user.keyboard("{Enter}");
      answer.resolve(musicPlaylists());

      await waitFor(() =>
        expect(screen.getByRole("heading", { name: "Add to Playlist" })).toHaveFocus(),
      );
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      await waitFor(() => expect(announcements()).toContain("6 playlists listed."));
    });

    it("leaves focus where the reader went while Try again ran", async () => {
      const user = userEvent.setup();
      const { answer } = renderFailedPicker();

      await user.keyboard("{Enter}");
      await user.tab();
      const cancel = screen.getByRole("button", { name: "Cancel" });
      expect(cancel).toHaveFocus();
      answer.resolve(musicPlaylists());

      await screen.findByLabelText("Search playlists");
      await waitFor(() => expect(announcements()).toContain("6 playlists listed."));
      expect(cancel).toHaveFocus();
    });

    it("keeps focus on Try again when the retry fails too", async () => {
      const user = userEvent.setup();
      const { answer, retry } = renderFailedPicker();

      await user.keyboard("{Enter}");
      await waitFor(() => expect(getPlaylistsMock).toHaveBeenCalledOnce());
      await act(async () => {
        answer.resolve(apiFailure("failed to list playlists", 500));
        await answer.promise;
      });

      expect(screen.getByRole("alert")).toHaveTextContent("Couldn’t load your playlists.");
      expect(retry).toBeInTheDocument();
      expect(retry).toHaveFocus();
      // The alert has not changed, so the live region says that it failed.
      await waitFor(() => expect(announcements()).toContain("Couldn’t load your playlists."));
    });

    it("says that the list is empty when it comes after a Try again that failed", async () => {
      const user = userEvent.setup();
      const { answer, queryClient } = renderFailedPicker();
      await user.keyboard("{Enter}");
      await waitFor(() => expect(getPlaylistsMock).toHaveBeenCalledOnce());
      await act(async () => {
        answer.resolve(apiFailure("failed to list playlists", 500));
        await answer.promise;
      });
      await waitFor(() => expect(announcements()).toContain("Couldn’t load your playlists."));

      getPlaylistsMock.mockResolvedValue(apiSuccess({ playlists: [] }));
      await act(() => queryClient.refetchQueries({ queryKey: [PLAYLISTS_KEY] }));

      await waitFor(() => expect(announcements()).toContain(EMPTY_COPY));
    });

    it("moves focus to the title when a refetch of its own takes Try again away", async () => {
      const { queryClient } = renderFailedPicker();
      getPlaylistsMock.mockResolvedValue(musicPlaylists());

      await act(() => queryClient.refetchQueries({ queryKey: [PLAYLISTS_KEY] }));

      await waitFor(() =>
        expect(screen.getByRole("heading", { name: "Add to Playlist" })).toHaveFocus(),
      );
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
  });

  // The track menus keep the picker mounted, and it fades out after a close.
  // jsdom runs no CSS animations, so the closing dialog gets one here.
  function holdExitAnimation() {
    const realGetComputedStyle = window.getComputedStyle.bind(window);
    vi.spyOn(window, "getComputedStyle").mockImplementation((element, pseudo) => {
      const style = realGetComputedStyle(element, pseudo);
      if (!element.matches('[role="dialog"]')) return style;
      // Radix reads the style object it took at the opening.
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

  function renderKeptPicker(queryClient: QueryClient) {
    const KeptPicker = () => {
      const [open, setOpen] = useState(true);
      return (
        <>
          <button type="button" onClick={() => setOpen(true)}>
            Open again
          </button>
          <AddToPlaylistDialog
            kind="music"
            open={open}
            onOpenChange={setOpen}
            itemId={7}
            itemTitle="First Contact"
          />
        </>
      );
    };
    renderWithQueryClient(<KeptPicker />, { queryClient });
  }

  it("keeps the search field under focus while the picker fades out", async () => {
    const user = userEvent.setup();
    holdExitAnimation();
    const response = musicPlaylists();
    getPlaylistsMock.mockResolvedValue(response);
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([PLAYLISTS_KEY], response);
    renderKeptPicker(queryClient);
    const dialog = screen.getByRole("dialog", { name: "Add to Playlist" });
    const search = screen.getByLabelText("Search playlists");

    // Also when the list no longer asks for a search.
    getPlaylistsMock.mockResolvedValue(
      apiSuccess({ playlists: [playlistSummary({ id: 1, name: "Playlist 1", track_count: 9 })] }),
    );
    await act(() => queryClient.refetchQueries({ queryKey: [PLAYLISTS_KEY] }));
    await screen.findByRole("button", { name: "Playlist 1 9 tracks" });
    await user.click(search);
    await user.keyboard("{Escape}");

    expect(dialog).toHaveAttribute("data-state", "closed");
    expect(search).toBeInTheDocument();
    expect(search).toHaveFocus();
  });

  // Closing empties the selection, which disables the Add button under focus.
  it("leaves focus alone while the picker fades out", async () => {
    const user = userEvent.setup();
    holdExitAnimation();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([PLAYLISTS_KEY], musicPlaylists());
    renderKeptPicker(queryClient);
    const dialog = screen.getByRole("dialog", { name: "Add to Playlist" });
    await user.click(screen.getByRole("button", { name: /^Playlist 2/ }));
    const add = screen.getByRole("button", { name: "Add to 1 Playlist" });
    add.focus();

    await user.keyboard("{Escape}");

    expect(dialog).toHaveAttribute("data-state", "closed");
    expect(add).toBeDisabled();
    expect(screen.getByRole("heading", { name: "Add to Playlist", hidden: true })).not.toHaveFocus();
  });

  it("does not open with the line of a retry that failed after the last close", async () => {
    const user = userEvent.setup();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([PLAYLISTS_KEY], apiFailure("failed to list playlists", 500));
    const answer = deferred<unknown>();
    getPlaylistsMock.mockReturnValue(answer.promise);
    renderKeptPicker(queryClient);

    await user.click(screen.getByRole("button", { name: "Try again" }));
    await waitFor(() => expect(getPlaylistsMock).toHaveBeenCalledOnce());
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await act(async () => {
      answer.resolve(apiFailure("failed to list playlists", 500));
      await answer.promise;
    });
    // The list has come since.
    act(() => {
      queryClient.setQueryData([PLAYLISTS_KEY], musicPlaylists());
    });
    await user.click(screen.getByRole("button", { name: "Open again", hidden: true }));

    await screen.findByRole("button", { name: /^Playlist 2/ });
    // The region gets the time to speak; a newer line would only replace it.
    await act(() => new Promise(resolve => setTimeout(resolve, LIVE_ANNOUNCE_DELAY_MS * 2)));
    expect(announcements()).not.toContain("Couldn’t load your playlists.");
  });

  it("says the rows that are shown again when a second Try again works", async () => {
    const user = userEvent.setup();
    const { queryClient } = renderDialog("music");
    const cue = "1 playlist listed.";
    await user.type(screen.getByLabelText("Search playlists"), "Playlist 2");

    const retry = async () => {
      getPlaylistsMock.mockResolvedValueOnce(apiFailure("failed to list playlists", 500));
      await act(() => queryClient.refetchQueries({ queryKey: [PLAYLISTS_KEY] }));
      getPlaylistsMock.mockResolvedValueOnce(musicPlaylists());
      await user.click(await screen.findByRole("button", { name: "Try again" }));
      await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
    };

    await retry();
    await waitFor(() => expect(announcements()).toContain(cue));
    const firstRegion = announcements().indexOf(cue);

    await retry();
    // The other region of the pair: said again, not left standing.
    await waitFor(() => expect(announcements().indexOf(cue)).toBe(1 - firstRegion));
  });

  describe("when the list no longer has a selected playlist", () => {
    async function renderAfterDrop() {
      const user = userEvent.setup();
      addMoviesToMoviePlaylistMock.mockResolvedValue(apiSuccess({ added: 1, skipped: 0 }));
      const { queryClient } = renderDialog("movie");
      const kept = screen.getByRole("button", { name: /^Friday Feature/ });

      await user.click(kept);
      await user.click(screen.getByRole("button", { name: /^Solo Picks/ }));
      expect(screen.getByRole("button", { name: "Add to 2 Playlists" })).toBeEnabled();

      getMoviePlaylistsMock.mockResolvedValue(
        apiSuccess({
          playlists: [moviePlaylistSummary({ id: 2, name: "Friday Feature", movie_count: 7 })],
        }),
      );
      await act(() => queryClient.refetchQueries({ queryKey: [MOVIE_PLAYLISTS_KEY] }));
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: /^Solo Picks/ })).not.toBeInTheDocument(),
      );
      return { user, kept };
    }

    it("sends only the playlists that are listed", async () => {
      const { user } = await renderAfterDrop();

      await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));

      await waitFor(() => expect(showAddedMock).toHaveBeenCalledWith("Movie", "to 1 playlist"));
      expect(addMoviesToMoviePlaylistMock).toHaveBeenCalledOnce();
      expect(addMoviesToMoviePlaylistMock).toHaveBeenCalledWith(2, [7]);
    });

    it("leaves it out of the count that is said", async () => {
      const { user, kept } = await renderAfterDrop();

      await user.click(kept);

      await waitFor(() =>
        expect(announcements()).toContain("Friday Feature deselected. 0 playlists selected."),
      );
      expect(screen.getByRole("button", { name: "Add to Playlists" })).toBeDisabled();
    });
  });

  // The button is disabled then, and would drop the focus it holds.
  it("moves focus to the title when a refetch takes the last selected playlist away", async () => {
    const user = userEvent.setup();
    const { queryClient } = renderDialog("movie");
    await user.click(screen.getByRole("button", { name: /^Solo Picks/ }));
    const add = screen.getByRole("button", { name: "Add to 1 Playlist" });
    add.focus();

    getMoviePlaylistsMock.mockResolvedValue(
      apiSuccess({
        playlists: [moviePlaylistSummary({ id: 2, name: "Friday Feature", movie_count: 7 })],
      }),
    );
    await act(() => queryClient.refetchQueries({ queryKey: [MOVIE_PLAYLISTS_KEY] }));

    await waitFor(() =>
      expect(screen.getByRole("heading", { name: "Add to Playlist" })).toHaveFocus(),
    );
    expect(screen.getByRole("button", { name: "Add to Playlists" })).toBeDisabled();
  });

  it("shows no search field for a short list", () => {
    renderDialog("movie");

    expect(screen.queryByLabelText("Search playlists")).not.toBeInTheDocument();
  });

  it("keeps the search field under focus when a refetch shortens the list", async () => {
    const user = userEvent.setup();
    const { queryClient } = renderDialog("music");
    const search = screen.getByLabelText("Search playlists");
    await user.type(search, "Playlist 2");
    expect(screen.getAllByRole("button", { name: /^Playlist \d/ })).toHaveLength(1);

    getPlaylistsMock.mockResolvedValue(
      apiSuccess({
        playlists: [1, 2, 3].map(id =>
          playlistSummary({ id, name: `Playlist ${id}`, track_count: 9 }),
        ),
      }),
    );
    await act(() => queryClient.refetchQueries({ queryKey: [PLAYLISTS_KEY] }));

    await screen.findByRole("button", { name: "Playlist 2 9 tracks" });
    expect(search).toBeInTheDocument();
    expect(search).toHaveFocus();
    expect(search).toHaveValue("Playlist 2");
    expect(screen.getAllByRole("button", { name: /^Playlist \d/ })).toHaveLength(1);

    // Emptied, it is still there to type in.
    await user.clear(search);
    expect(search).toHaveFocus();
    expect(screen.getAllByRole("button", { name: /^Playlist \d/ })).toHaveLength(3);
  });

  it("holds the search while the add runs", async () => {
    const user = userEvent.setup();
    const held = deferred<ReturnType<typeof apiFailure>>();
    addTracksToPlaylistMock.mockReturnValue(held.promise);
    renderDialog("music");
    const search = screen.getByLabelText("Search playlists");

    await user.click(screen.getByRole("button", { name: /^Playlist 2/ }));
    await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));
    await screen.findByRole("button", { name: "Adding..." });

    // Read-only, not disabled: it may be what holds focus.
    expect(search).toBeEnabled();
    expect(search).toHaveAttribute("readonly");
    await user.type(search, "zz");
    expect(search).toHaveValue("");
    expect(screen.getAllByRole("button", { name: /^Playlist \d/ })).toHaveLength(6);

    held.resolve(apiFailure("internal_error", 500));
    await waitFor(() => expect(search).not.toHaveAttribute("readonly"));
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

  describe("with no playlist to add to", () => {
    it.each(EMPTY_PICKERS)("offers New playlist in the empty $kind picker", async picker => {
      renderEmptyPicker(picker);

      expect(await screen.findByRole("button", { name: "New playlist" })).toBeInTheDocument();
      expect(emptyCopy()).toBeInTheDocument();
      // The list can answer after focus has settled on Cancel, so it is said too.
      await waitFor(() => expect(announcements()).toContain(EMPTY_COPY));
      expect(screen.getByRole("button", { name: "Add to Playlists" })).toBeDisabled();
    });

    it("keeps New playlist out of a picker that lists playlists", () => {
      renderDialog("movie");

      expect(screen.getByRole("button", { name: /^Friday Feature/ })).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "New playlist" })).not.toBeInTheDocument();
    });

    it("keeps New playlist out of a search that matches nothing", async () => {
      const user = userEvent.setup();
      renderDialog("music");

      await user.type(screen.getByLabelText("Search playlists"), "zzz");

      expect(screen.getByText("No playlists match your search.")).toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "New playlist" })).not.toBeInTheDocument();
      expect(announcements()).not.toContain(EMPTY_COPY);
    });

    it.each(EMPTY_PICKERS)(
      "creates a $kind playlist there, selects it and adds only on Add",
      async picker => {
        const user = userEvent.setup();
        const { onOpenChange } = renderEmptyPicker(picker);
        // The list the form asks for again stays out until the test lets it in.
        const listedAgain = deferred<unknown>();
        picker.list.mockReturnValueOnce(listedAgain.promise);
        picker.create.mockResolvedValue(picker.created());

        await user.click(await screen.findByRole("button", { name: "New playlist" }));
        const form = screen.getByRole("dialog", { name: "Create New Playlist" });
        expect(form).toHaveAccessibleDescription(PLAYLIST_KINDS[picker.kind].createDescription);
        await user.type(within(form).getByLabelText(/^Name/), "Road Trip{Enter}");

        // Back in the picker, with the new playlist listed, pressed and focused.
        const row = await screen.findByRole("button", { name: picker.row });
        expect(form).not.toBeInTheDocument();
        expect(row).toHaveAttribute("aria-pressed", "true");
        await waitFor(() => expect(row).toHaveFocus());
        expect(screen.getByRole("dialog", { name: "Add to Playlist" })).toHaveAccessibleDescription(
          'Add "First Contact" to one or more playlists.',
        );
        expect(emptyCopy()).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "New playlist" })).not.toBeInTheDocument();
        await waitFor(() =>
          expect(announcements()).toContain("Road Trip selected. 1 playlist selected."),
        );
        expect(picker.create).toHaveBeenCalledExactlyOnceWith({
          name: "Road Trip",
          description: undefined,
          is_public: false,
        });
        expect(showCreatedMock).toHaveBeenCalledOnce();
        expect(picker.add).not.toHaveBeenCalled();
        expect(onOpenChange).not.toHaveBeenCalled();

        // The list read again keeps the row, its press and its focus.
        listedAgain.resolve(picker.listed());
        await waitFor(() => expect(picker.list).toHaveBeenCalledTimes(2));
        await act(() => listedAgain.promise);
        expect(screen.getAllByRole("button", { name: picker.row })).toEqual([row]);
        expect(row).toHaveAttribute("aria-pressed", "true");
        expect(row).toHaveFocus();

        // The add refreshes the list once more.
        picker.list.mockResolvedValue(picker.listed());
        picker.add.mockResolvedValue(apiSuccess({ added: 1, skipped: 0 }));
        await user.click(screen.getByRole("button", { name: "Add to 1 Playlist" }));

        await waitFor(() => {
          expect(showAddedMock).toHaveBeenCalledWith(picker.item, "to 1 playlist");
        });
        expect(picker.add).toHaveBeenCalledExactlyOnceWith(9, [7]);
        expect(onOpenChange).toHaveBeenCalledExactlyOnceWith(false);
      },
    );

    it("keeps the created playlist listed when the list cannot be read again", async () => {
      const user = userEvent.setup();
      const picker = EMPTY_PICKERS[0];
      renderEmptyPicker(picker);
      picker.list.mockResolvedValueOnce(apiFailure("failed to list playlists", 500));
      picker.create.mockResolvedValue(picker.created());

      await user.click(await screen.findByRole("button", { name: "New playlist" }));
      const form = screen.getByRole("dialog", { name: "Create New Playlist" });
      await user.type(within(form).getByLabelText(/^Name/), "Road Trip{Enter}");

      // The selection stays in sight, so it can be read and taken back.
      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load your playlists.");
      const row = screen.getByRole("button", { name: picker.row });
      expect(row).toHaveAttribute("aria-pressed", "true");
      await waitFor(() => expect(row).toHaveFocus());
      expect(screen.queryByRole("button", { name: "New playlist" })).not.toBeInTheDocument();

      await user.click(row);
      expect(row).toHaveAttribute("aria-pressed", "false");
      expect(screen.getByRole("button", { name: "Add to Playlists" })).toBeDisabled();

      picker.list.mockResolvedValue(picker.listed());
      await user.click(screen.getByRole("button", { name: "Try again" }));
      await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
      expect(screen.getAllByRole("button", { name: picker.row })).toHaveLength(1);
    });

    it.each([
      ["Cancel", (user: ReturnType<typeof userEvent.setup>, form: HTMLElement) =>
        user.click(within(form).getByRole("button", { name: "Cancel" }))],
      ["Escape", (user: ReturnType<typeof userEvent.setup>) => user.keyboard("{Escape}")],
      // The form's own overlay is the last one; an overlay has no role or name.
      ["a press outside it", (user: ReturnType<typeof userEvent.setup>) =>
        user.click(Array.from(document.querySelectorAll('[data-slot="dialog-overlay"]')).at(-1)!)],
    ] as const)("returns to the unchanged picker when the form is left with %s", async (_, leave) => {
      const user = userEvent.setup();
      const picker = EMPTY_PICKERS[0];
      const { onOpenChange } = renderEmptyPicker(picker);

      await user.click(await screen.findByRole("button", { name: "New playlist" }));
      const form = screen.getByRole("dialog", { name: "Create New Playlist" });
      await user.type(within(form).getByLabelText(/^Name/), "Road Trip");
      await leave(user, form);

      expect(form).not.toBeInTheDocument();
      const create = screen.getByRole("button", { name: "New playlist" });
      await waitFor(() => expect(create).toHaveFocus());
      expect(screen.getByRole("dialog", { name: "Add to Playlist" })).toBeInTheDocument();
      expect(emptyCopy()).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Add to Playlists" })).toBeDisabled();
      expect(picker.create).not.toHaveBeenCalled();
      expect(picker.list).toHaveBeenCalledOnce();
      expect(onOpenChange).not.toHaveBeenCalled();
    });

    // The list is read again behind the open form, and the button goes.
    it.each([
      ["brought playlists", () => musicPlaylists()],
      ["failed", () => apiFailure("failed to list playlists", 500)],
    ])("returns focus to the picker's title when a refetch %s meanwhile", async (_, answer) => {
      const user = userEvent.setup();
      const picker = EMPTY_PICKERS[0];
      const { queryClient } = renderEmptyPicker(picker);

      await user.click(await screen.findByRole("button", { name: "New playlist" }));
      const form = screen.getByRole("dialog", { name: "Create New Playlist" });
      picker.list.mockResolvedValue(answer());
      await act(() => queryClient.refetchQueries({ queryKey: [PLAYLISTS_KEY] }));
      await user.keyboard("{Escape}");

      expect(form).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "New playlist" })).not.toBeInTheDocument();
      await waitFor(() =>
        expect(screen.getByRole("heading", { name: "Add to Playlist" })).toHaveFocus(),
      );
    });

    it("leaves the form open over the empty picker when the server refuses the playlist", async () => {
      const user = userEvent.setup();
      const picker = EMPTY_PICKERS[1];
      const { onOpenChange } = renderEmptyPicker(picker);
      const failure = apiFailure("playlist name already exists", 409);
      picker.create.mockResolvedValue(failure);

      await user.click(await screen.findByRole("button", { name: "New playlist" }));
      const form = screen.getByRole("dialog", { name: "Create New Playlist" });
      await user.type(within(form).getByLabelText(/^Name/), "Road Trip{Enter}");

      await waitFor(() => {
        expect(showActionFailedMock).toHaveBeenCalledWith("create playlist", failure);
      });
      expect(form).toBeInTheDocument();
      expect(within(form).getByLabelText(/^Name/)).toHaveValue("Road Trip");
      expect(screen.queryByRole("button", { name: picker.row })).not.toBeInTheDocument();
      expect(onOpenChange).not.toHaveBeenCalled();
    });
  });
});
