import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import PlaylistFormDialog from "@/components/shared/PlaylistFormDialog";
import {
  MOVIE_PLAYLIST_DETAILS_KEY,
  PLAYLIST_DESCRIPTION_MAX_LENGTH,
  PLAYLIST_DETAILS_KEY,
  PLAYLIST_NAME_MAX_LENGTH,
  PLAYLISTS_KEY,
} from "@/lib/constants";
import { apiFailure, apiSuccess } from "../helpers/api";
import { expectDialogHeld } from "../helpers/held-dialog";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import {
  expectRefetchedBeforeReload,
  recordRefreshOrder,
} from "../helpers/route-refresh";
import { goOffline } from "../helpers/offline";

const apiMocks = vi.hoisted(() => ({
  createPlaylist: vi.fn(),
  updatePlaylist: vi.fn(),
  updateMoviePlaylist: vi.fn(),
}));
const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showValidationError: vi.fn(),
}));
const routerMocks = vi.hoisted(() => ({
  invalidate: vi.fn(() => Promise.resolve()),
}));

vi.mock("@/lib/api", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  ...apiMocks,
}));

vi.mock("@/lib/toast-helpers", async () => ({
  ...(await vi.importActual<typeof import("@/lib/toast-helpers")>("@/lib/toast-helpers")),
  ...toastMocks,
}));

// A rename reloads the playlist route so its head picks up the new name; the
// tests render without a router.
vi.mock("@tanstack/react-router", async () =>
  (await import("../helpers/router-link-mock")).routerWith({
    useRouter: () => routerMocks,
  }),
);

function renderCreateDialog(
  kind: "music" | "movie" = "music",
  queryClient = createTestQueryClient(),
) {
  const onOpenChange = vi.fn();
  renderWithQueryClient(
    <PlaylistFormDialog kind={kind} mode="create" open onOpenChange={onOpenChange} />,
    { queryClient },
  );
  return { onOpenChange };
}

describe("PlaylistFormDialog", () => {
  it("gives the description textarea an accessible name from the visible label", () => {
    renderCreateDialog();

    expect(
      screen.getByRole("textbox", { name: /^Description/ }),
    ).toHaveAccessibleName("Description (optional)");
  });

  it("keeps the cover, refetches the playlist and reloads its route after a rename", async () => {
    const user = userEvent.setup();
    const queryClient = createTestQueryClient();
    const refreshOrder = recordRefreshOrder(queryClient, routerMocks.invalidate);
    const onOpenChange = vi.fn();
    apiMocks.updatePlaylist.mockResolvedValue(apiSuccess({ playlist: { id: 7 } }));

    renderWithQueryClient(
      <PlaylistFormDialog
        kind="music"
        mode="edit"
        open
        onOpenChange={onOpenChange}
        playlist={{
          id: 7,
          name: "Road Trip",
          description: { String: "", Valid: false },
          cover_image: { String: "/covers/road-trip.jpg", Valid: true },
          is_public: false,
        }}
      />,
      { queryClient },
    );

    const nameInput = screen.getByRole("textbox", { name: /^Name/ });
    await user.clear(nameInput);
    await user.type(nameInput, "Night Drive");
    await user.click(screen.getByRole("button", { name: "Save Changes" }));

    await waitFor(() => {
      expect(routerMocks.invalidate).toHaveBeenCalledOnce();
    });
    expect(apiMocks.updatePlaylist).toHaveBeenCalledWith(7, {
      name: "Night Drive",
      description: undefined,
      cover_image: "/covers/road-trip.jpg",
      is_public: false,
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expectRefetchedBeforeReload(refreshOrder, [PLAYLIST_DETAILS_KEY, 7]);
  });

  // A movie playlist PUT is the same full replace, keyed and routed for the
  // movies library; movie_id is left out so the server keeps it.
  it("edits a movie playlist through the movie client, keys and route", async () => {
    const user = userEvent.setup();
    const queryClient = createTestQueryClient();
    const refreshOrder = recordRefreshOrder(queryClient, routerMocks.invalidate);
    const onOpenChange = vi.fn();
    apiMocks.updateMoviePlaylist.mockResolvedValue(apiSuccess({ playlist: { id: 11 } }));

    renderWithQueryClient(
      <PlaylistFormDialog
        kind="movie"
        mode="edit"
        open
        onOpenChange={onOpenChange}
        playlist={{
          id: 11,
          name: "Weekend Picks",
          description: { String: "Two for Saturday.", Valid: true },
          cover_image: { String: "", Valid: false },
          is_public: true,
        }}
      />,
      { queryClient },
    );

    const nameInput = screen.getByRole("textbox", { name: /^Name/ });
    await user.clear(nameInput);
    await user.type(nameInput, "Saturday Picks");
    await user.click(screen.getByRole("button", { name: "Save Changes" }));

    await waitFor(() => {
      expect(routerMocks.invalidate).toHaveBeenCalledOnce();
    });
    expect(apiMocks.updateMoviePlaylist).toHaveBeenCalledWith(11, {
      name: "Saturday Picks",
      description: "Two for Saturday.",
      cover_image: undefined,
      is_public: true,
    });
    expect(apiMocks.updatePlaylist).not.toHaveBeenCalled();
    expect(onOpenChange).toHaveBeenCalledWith(false);
    expectRefetchedBeforeReload(refreshOrder, [MOVIE_PLAYLIST_DETAILS_KEY, 11]);
    expect(routerMocks.invalidate).toHaveBeenCalledWith({
      filter: expect.any(Function),
    });
  });

  it("names the create dialog's purpose per library", () => {
    renderCreateDialog("movie");

    expect(
      screen.getByRole("dialog", { name: "Create New Playlist" }),
    ).toHaveAccessibleDescription(
      "Create a playlist for movies. Track playlists stay on the Music page.",
    );
  });

  it("creates a playlist from the trimmed name, leaving a blank description out", async () => {
    apiMocks.createPlaylist.mockResolvedValue({ error: false, data: {} });
    const user = userEvent.setup();
    const queryClient = createTestQueryClient();
    queryClient.setQueryData([PLAYLISTS_KEY], { error: false, data: {} });
    const { onOpenChange } = renderCreateDialog("music", queryClient);

    await user.type(screen.getByLabelText(/^Name/), "  Road Trip  ");
    await user.type(screen.getByRole("textbox", { name: /^Description/ }), "   ");
    await user.click(screen.getByRole("button", { name: "Create Playlist" }));

    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
    expect(apiMocks.createPlaylist).toHaveBeenCalledExactlyOnceWith({
      name: "Road Trip",
      description: undefined,
      is_public: false,
    });
    expect(queryClient.getQueryState([PLAYLISTS_KEY])?.isInvalidated).toBe(true);
  });

  it("reports the playlist the server created before it closes", async () => {
    const created = { id: 9, name: "Road Trip" };
    apiMocks.createPlaylist.mockResolvedValue(apiSuccess({ playlist: created }));
    const user = userEvent.setup();
    const calls: string[] = [];
    const onCreated = vi.fn(() => calls.push("created"));
    const onOpenChange = vi.fn(() => calls.push("closed"));
    renderWithQueryClient(
      <PlaylistFormDialog
        kind="music"
        mode="create"
        open
        onOpenChange={onOpenChange}
        onCreated={onCreated}
      />,
    );

    await user.type(screen.getByLabelText(/^Name/), "  Road Trip  {Enter}");

    await waitFor(() => expect(onOpenChange).toHaveBeenCalledWith(false));
    expect(onCreated).toHaveBeenCalledExactlyOnceWith(created);
    expect(calls).toEqual(["created", "closed"]);
  });

  it("reports nothing when the server refuses the playlist", async () => {
    apiMocks.createPlaylist.mockResolvedValue(apiFailure("playlist name already exists", 409));
    const user = userEvent.setup();
    const onCreated = vi.fn();
    renderWithQueryClient(
      <PlaylistFormDialog kind="music" mode="create" open onOpenChange={vi.fn()} onCreated={onCreated} />,
    );

    await user.type(screen.getByLabelText(/^Name/), "Road Trip{Enter}");

    await waitFor(() => expect(toastMocks.showActionFailed).toHaveBeenCalled());
    expect(onCreated).not.toHaveBeenCalled();
  });

  it("holds Create until the name has more than spaces", async () => {
    const user = userEvent.setup();
    renderCreateDialog();

    await user.type(screen.getByLabelText(/^Name/), "   ");
    expect(screen.getByRole("button", { name: "Create Playlist" })).toBeDisabled();
    await user.type(screen.getByLabelText(/^Name/), "x");
    expect(screen.getByRole("button", { name: "Create Playlist" })).toBeEnabled();
  });

  it.each([
    ["name", /^Name/, PLAYLIST_NAME_MAX_LENGTH],
    ["description", /^Description/, PLAYLIST_DESCRIPTION_MAX_LENGTH],
  ])("sends nothing for a %s over its limit", async (field, label, limit) => {
    const user = userEvent.setup();
    const { onOpenChange } = renderCreateDialog();

    screen.getByLabelText(/^Name/).focus();
    await user.paste("Road Trip");
    screen.getByLabelText(label).focus();
    await user.paste("x".repeat(limit + 1));
    await user.click(screen.getByRole("button", { name: "Create Playlist" }));

    expect(toastMocks.showValidationError).toHaveBeenCalledWith(
      `Playlist ${field} is too long (max ${limit} characters)`,
    );
    expect(apiMocks.createPlaylist).not.toHaveBeenCalled();
    expect(onOpenChange).not.toHaveBeenCalled();
  });

  it("keeps the dialog and the name when the server refuses the playlist", async () => {
    apiMocks.createPlaylist.mockResolvedValue(apiFailure("playlist name already exists", 409));
    const user = userEvent.setup();
    const { onOpenChange } = renderCreateDialog();

    await user.type(screen.getByLabelText(/^Name/), "Road Trip");
    await user.click(screen.getByRole("button", { name: "Create Playlist" }));

    await waitFor(() => expect(apiMocks.createPlaylist).toHaveBeenCalledOnce());
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Create Playlist" })).toBeEnabled(),
    );
    expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
      "create playlist",
      expect.objectContaining({ message: "playlist name already exists", status: 409 }),
    );
    expect(onOpenChange).not.toHaveBeenCalled();
    expect(screen.getByLabelText(/^Name/)).toHaveValue("Road Trip");
  });

  it("stays open while its save runs", async () => {
    const user = userEvent.setup();
    let answer: (value: unknown) => void = () => {};
    apiMocks.createPlaylist.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    const { onOpenChange } = renderCreateDialog();

    const name = screen.getByRole("textbox", { name: /^Name/ });
    await user.type(name, "Night Drive{Enter}");

    // Enter sent it from the field, which stays put and read-only.
    await user.type(name, "s{Enter}");
    expect(name).toHaveValue("Night Drive");
    expect(name).toHaveAttribute("readonly");
    expect(screen.getByRole("textbox", { name: /^Description/ })).toHaveAttribute("readonly");
    await expectDialogHeld(user, screen.getByRole("dialog"), "Creating...", { focus: name });
    expect(apiMocks.createPlaylist).toHaveBeenCalledOnce();
    expect(onOpenChange).not.toHaveBeenCalled();

    answer(apiFailure("not now"));
    await waitFor(() => expect(screen.getByRole("button", { name: "Cancel" })).toBeEnabled());
    await user.keyboard("{Escape}");
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it.each(["create", "edit"] as const)(
    "does not wait for the connection with the %s dialog held open",
    async mode => {
      const user = userEvent.setup();
      apiMocks.createPlaylist.mockResolvedValue(apiFailure("offline"));
      apiMocks.updatePlaylist.mockResolvedValue(apiFailure("offline"));
      const onOpenChange = vi.fn();
      const playlist = {
        id: 7,
        name: "Road Trip",
        description: { String: "", Valid: false },
        cover_image: { String: "", Valid: false },
        is_public: false,
      };
      renderWithQueryClient(
        <PlaylistFormDialog
          kind="music"
          open
          onOpenChange={onOpenChange}
          {...(mode === "edit" ? { mode, playlist } : { mode })}
        />,
      );

      goOffline();
      await user.type(screen.getByRole("textbox", { name: /^Name/ }), " Two{Enter}");

      await waitFor(() => expect(screen.getByRole("button", { name: "Cancel" })).toBeEnabled());
      await waitFor(() => expect(toastMocks.showActionFailed).toHaveBeenCalledOnce());
      await user.keyboard("{Escape}");
      expect(onOpenChange).toHaveBeenCalledWith(false);
    },
  );
});
