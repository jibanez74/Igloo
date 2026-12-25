import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useRef, useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import RequestAlbumDialog from "@/components/music/RequestAlbumDialog";
import RequestTrackDialog from "@/components/music/RequestTrackDialog";
import { AUTH_USER_KEY } from "@/lib/constants";
import type { CreateNotificationResponseType } from "@/types/notifications";
import type { AlbumSearchResultType, SpotifyTrackSearchResultType } from "@/types/music";
import { apiFailure, apiSuccess } from "../helpers/api";
import { authUserData } from "../helpers/fixtures";
import { createTestQueryClient, renderWithQueryClient } from "../helpers/render";
import { expectDialogHeld, expectDialogReleased } from "../helpers/held-dialog";
import { goOffline } from "../helpers/offline";

const apiMocks = vi.hoisted(() => ({
  createNotification: vi.fn(),
  searchMusicAlbums: vi.fn(),
  searchSpotifyTracks: vi.fn(),
}));
const routerMocks = vi.hoisted(() => ({
  navigate: vi.fn(),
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
  (await import("../helpers/router-link-mock")).routerWith({
    useNavigate: () => routerMocks.navigate,
  }),
);

vi.mock("@/lib/api", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/api")>()),
  ...apiMocks,
}));

vi.mock("@/lib/toast-helpers", () => toastMocks);

function authUser() {
  return authUserData({
    id: 9,
    name: "Music Fan",
    email: "music-fan@example.com",
  });
}

function notificationResponse(): CreateNotificationResponseType {
  return { error: false };
}

function albumResult(
  overrides: Partial<AlbumSearchResultType> = {},
): AlbumSearchResultType {
  return {
    provider: "musicbrainz",
    provider_id: "group123",
    provider_url: "https://musicbrainz.org/release-group/group123",
    title: "Blue Record",
    artist_names: ["The Band"],
    release_date: "2026-01-02",
    album_type: "album",
    cover_url: "https://coverartarchive.org/release-group/group123/front-250",
    already_in_library: false,
    ...overrides,
  };
}

function spotifyTrackResult(
  overrides: Partial<SpotifyTrackSearchResultType> = {},
): SpotifyTrackSearchResultType {
  return {
    spotify_id: "track123",
    title: "Blue Light",
    artist_names: ["The Band"],
    album_name: "Blue Record",
    release_date: "2026-01-02",
    duration_ms: 215000,
    cover_url: "https://i.scdn.co/image/cover.jpg",
    spotify_url: "https://open.spotify.com/track/track123",
    ...overrides,
  };
}

function renderDialog(Dialog: typeof RequestAlbumDialog) {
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
        <Dialog
          open={open}
          onOpenChange={nextOpen => {
            onOpenChange(nextOpen);
            setOpen(nextOpen);
          }}
          restoreFocusRef={restoreFocusRef}
        />
      </>
    );
  }

  renderWithQueryClient(<DialogHarness />, { queryClient });

  return { onOpenChange };
}

afterEach(() => {
  document
    .querySelectorAll('[data-testid="toast"]')
    .forEach(element => element.remove());
});

// The two dialogs are one component configured twice, so the shared behaviour
// is asserted once against both.
const CASES = [
  {
    name: "RequestAlbumDialog",
    Dialog: RequestAlbumDialog,
    titleLabel: "Album title",
    dialogName: "Request Album",
    searchButton: "Search",
    searchAction: "search albums",
    searchMock: apiMocks.searchMusicAlbums,
    notificationTitle: "album_request",
    toastTitle: "Album request",
    query: "Hazel City",
    results: () => [
      albumResult({
        provider_id: "group456",
        provider_url: "https://musicbrainz.org/release-group/group456",
        title: "Hazel City",
        artist_names: ["Nina Vega"],
        release_date: "2025-09-12",
      }),
    ],
    message: [
      "Requester: Music Fan <music-fan@example.com>",
      "Album: Hazel City",
      "Artists: Nina Vega",
      "Release date: 2025-09-12",
      "MusicBrainz ID: group456",
      "MusicBrainz URL: https://musicbrainz.org/release-group/group456",
    ].join("\n"),
    rejectResults: () => [albumResult()],
    rejectRadio: /Blue Record/i,
  },
  {
    name: "RequestTrackDialog",
    Dialog: RequestTrackDialog,
    titleLabel: "Track title",
    dialogName: "Request Track",
    searchButton: "Search Spotify",
    searchAction: "search Spotify",
    searchMock: apiMocks.searchSpotifyTracks,
    notificationTitle: "track_request",
    toastTitle: "Track request",
    query: "Hazel City",
    results: () => [
      spotifyTrackResult({
        spotify_id: "track456",
        title: "Hazel City",
        artist_names: ["Nina Vega"],
        album_name: "City Lights",
        spotify_url: "https://open.spotify.com/track/track456",
      }),
    ],
    message: [
      "Requester: Music Fan <music-fan@example.com>",
      "Track: Hazel City",
      "Artists: Nina Vega",
      "Album: City Lights",
      "Spotify ID: track456",
      "Spotify URL: https://open.spotify.com/track/track456",
    ].join("\n"),
    rejectResults: () => [spotifyTrackResult()],
    rejectRadio: /Blue Light/i,
  },
] as const;

describe.each(CASES)("$name", (testCase) => {
  it("focuses the title field and keeps Send Request disabled before selection", async () => {
    renderDialog(testCase.Dialog);

    const titleInput = screen.getByLabelText(testCase.titleLabel);

    await waitFor(() => {
      expect(titleInput).toHaveFocus();
    });
    expect(screen.getByRole("button", { name: "Send Request" })).toBeDisabled();
  });

  it("searches and submits the request notification", async () => {
    testCase.searchMock.mockResolvedValue(
      apiSuccess({ results: testCase.results() }),
    );
    apiMocks.createNotification.mockResolvedValue(notificationResponse());

    const user = userEvent.setup();
    const { onOpenChange } = renderDialog(testCase.Dialog);

    await user.type(screen.getByLabelText(testCase.titleLabel), testCase.query);
    await user.click(screen.getByRole("button", { name: testCase.searchButton }));

    await waitFor(() => {
      expect(testCase.searchMock).toHaveBeenCalledWith({
        title: testCase.query,
      });
    });

    const resultRadio = await screen.findByRole("radio", {
      name: /Hazel City/i,
    });
    const sendRequestButton = screen.getByRole("button", {
      name: "Send Request",
    });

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
        title: testCase.notificationTitle,
        message: testCase.message,
      });
    });

    await waitFor(() => {
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });
    expect(
      screen.queryByRole("dialog", { name: testCase.dialogName }),
    ).not.toBeInTheDocument();

    expect(
      await screen.findByText(
        /"Hazel City" was sent to the admin notification queue/,
      ),
    ).toBeVisible();
    expect(toastMocks.showCreated).toHaveBeenCalledWith(
      testCase.toastTitle,
      '"Hazel City" was sent to the admin notification queue.',
    );

    await waitFor(() => {
      expect(screen.getByRole("button", { name: "More options" })).toHaveFocus();
    });
  });

  it("clears the search loading state when the search rejects", async () => {
    testCase.searchMock.mockRejectedValue(new Error("network down"));

    const user = userEvent.setup();
    renderDialog(testCase.Dialog);

    await user.type(screen.getByLabelText(testCase.titleLabel), "Blue");
    await user.click(screen.getByRole("button", { name: testCase.searchButton }));

    await waitFor(() => {
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
        testCase.searchAction,
        "Unable to complete this search right now.",
      );
    });
    expect(screen.getByRole("button", { name: testCase.searchButton })).toBeEnabled();
  });

  it("clears the confirm loading state when sending the request rejects", async () => {
    testCase.searchMock.mockResolvedValue(
      apiSuccess({ results: testCase.rejectResults() }),
    );
    apiMocks.createNotification.mockRejectedValue(new Error("network down"));

    const user = userEvent.setup();
    renderDialog(testCase.Dialog);

    await user.type(screen.getByLabelText(testCase.titleLabel), "Blue");
    await user.click(screen.getByRole("button", { name: testCase.searchButton }));
    await user.click(
      await screen.findByRole("radio", { name: testCase.rejectRadio }),
    );
    await user.click(screen.getByRole("button", { name: "Send Request" }));

    await waitFor(() => {
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
        "send request",
        "Unable to complete this action right now.",
      );
    });
    expect(screen.getByRole("button", { name: "Send Request" })).toBeEnabled();
    expect(
      screen.getByRole("dialog", { name: testCase.dialogName }),
    ).toBeInTheDocument();
  });

  it("holds the dialog while the request runs, even offline", async () => {
    const user = userEvent.setup();
    let answer: (value: unknown) => void = () => {};
    testCase.searchMock.mockResolvedValue(apiSuccess({ results: testCase.results() }));
    apiMocks.createNotification.mockReturnValue(new Promise(resolve => { answer = resolve; }));
    renderDialog(testCase.Dialog);
    const dialog = screen.getByRole("dialog");

    await user.type(screen.getByLabelText(testCase.titleLabel), testCase.query);
    await user.click(screen.getByRole("button", { name: testCase.searchButton }));
    await user.click(await screen.findByRole("radio"));
    goOffline();
    await user.click(screen.getByRole("button", { name: "Send Request" }));

    await expectDialogHeld(user, dialog, "Sending request...");
    expect(screen.getByRole("button", { name: testCase.searchButton })).toBeDisabled();
    expect(apiMocks.createNotification).toHaveBeenCalledOnce();

    answer(apiFailure("offline"));
    await expectDialogReleased(dialog, "Send Request");
  });
});

// The branches only the album dialog has.
describe("RequestAlbumDialog", () => {
  it("sends the artist when one is typed", async () => {
    apiMocks.searchMusicAlbums.mockResolvedValue(apiSuccess({ results: [] }));

    const user = userEvent.setup();
    renderDialog(RequestAlbumDialog);

    await user.type(screen.getByLabelText("Album title"), " Parachutes ");
    await user.type(screen.getByLabelText("Artist (optional)"), " Coldplay ");
    await user.click(screen.getByRole("button", { name: "Search" }));

    await waitFor(() => {
      expect(apiMocks.searchMusicAlbums).toHaveBeenCalledWith({
        title: "Parachutes",
        artist: "Coldplay",
      });
    });
    expect(toastMocks.showInfo).toHaveBeenCalledWith("No album matches found");
  });

  // Spotify answers when MusicBrainz finds nothing; its albums carry a track
  // count and its own id lines.
  it("files a Spotify result with Spotify's lines and its track count", async () => {
    apiMocks.searchMusicAlbums.mockResolvedValue(
      apiSuccess({
        results: [
          albumResult({
            provider: "spotify",
            provider_id: "album456",
            provider_url: "https://open.spotify.com/album/album456",
            title: "Hazel City",
            artist_names: ["Nina Vega"],
            release_date: "2025-09-12",
            total_tracks: 12,
          }),
        ],
      }),
    );
    apiMocks.createNotification.mockResolvedValue(notificationResponse());

    const user = userEvent.setup();
    renderDialog(RequestAlbumDialog);

    await user.type(screen.getByLabelText("Album title"), "Hazel City");
    await user.click(screen.getByRole("button", { name: "Search" }));
    const radio = await screen.findByRole("radio", { name: /Hazel City/i });
    expect(radio).toHaveAccessibleName(/12 tracks/);
    expect(radio).toHaveAccessibleName(/Spotify ID: album456/);

    await user.click(radio);
    await user.click(screen.getByRole("button", { name: "Send Request" }));

    await waitFor(() => {
      expect(apiMocks.createNotification).toHaveBeenCalledWith({
        title: "album_request",
        message: [
          "Requester: Music Fan <music-fan@example.com>",
          "Album: Hazel City",
          "Artists: Nina Vega",
          "Release date: 2025-09-12",
          "Total tracks: 12",
          "Spotify ID: album456",
          "Spotify URL: https://open.spotify.com/album/album456",
        ].join("\n"),
      });
    });
  });

  it("opens the existing album instead of creating a request", async () => {
    apiMocks.searchMusicAlbums.mockResolvedValue(
      apiSuccess({
        results: [
          albumResult({
            provider_id: "group111",
            title: "Green Light",
            artist_names: ["Mia June"],
            already_in_library: false,
          }),
          albumResult({
            provider_id: "group222",
            already_in_library: true,
            library_album_id: 33,
          }),
        ],
      }),
    );

    const user = userEvent.setup();
    const { onOpenChange } = renderDialog(RequestAlbumDialog);

    await user.type(screen.getByLabelText("Album title"), "Blue Record");
    await user.click(screen.getByRole("button", { name: "Search" }));

    const resultRadios = await screen.findAllByRole("radio");
    const sendRequestButton = screen.getByRole("button", {
      name: "Send Request",
    });

    await user.tab();
    expect(resultRadios[0]).toHaveFocus();

    await user.keyboard("{ArrowDown}");
    expect(resultRadios[1]).toHaveFocus();
    await waitFor(() => {
      expect(resultRadios[1]).toBeChecked();
      expect(sendRequestButton).toBeEnabled();
    });

    expect(screen.getByText(/already in your library/i)).toBeInTheDocument();

    await user.click(sendRequestButton);

    await waitFor(() => {
      expect(onOpenChange).toHaveBeenCalledWith(false);
    });
    expect(routerMocks.navigate).toHaveBeenCalledWith({
      to: "/music/album/$id",
      params: { id: "33" },
    });
    expect(apiMocks.createNotification).not.toHaveBeenCalled();
  });
});
