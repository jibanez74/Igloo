import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryHistory, createRouter } from "@tanstack/react-router";
import { describe, expect, it, vi } from "vitest";
import { ALBUMS_PER_PAGE } from "@/lib/constants";
import { albumDetailsQueryOpts, likedTrackIdsQueryOpts } from "@/lib/query-opts";
import { routeTree } from "@/routeTree.gen";
import type { AlbumDetailsResponseType } from "@/types/music";
import {
  apiFailure,
  apiSuccess,
  countFetchRequests,
  deferredResponse,
  jsonResponse,
  requestURL,
  stubApi,
  type StubApiRoute,
} from "../helpers/api";
import { nullableInt64, nullableString } from "../helpers/fixtures";
import { createTestQueryClient } from "../helpers/render";
import { albumDetailsResponse, albumTrack } from "../helpers/music";
import { readDocumentHead, renderRoute } from "../helpers/render-route";
import { expectStaggerReplay, expectThreeStageStagger } from "../helpers/motion";
import { expectDialogReleased } from "../helpers/held-dialog";
import { goOffline } from "../helpers/offline";

vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));
vi.mock("@/hooks/useAudioPlayerNowPlaying", () => import("../helpers/audio-player"));

const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showDeleted: vi.fn(),
}));

vi.mock("@/lib/toast-helpers", () => toastMocks);

type MockAlbumDetailsFetchOptions = {
  deleteAlbumResponse?: {
    body: unknown;
    status?: number;
  };
  isAdmin?: boolean;
  additionalAlbums?: Array<[number, AlbumDetailsResponseType]>;
  /** Further routes, such as the music page a deletion lands on. */
  routes?: Record<string, StubApiRoute>;
};

function mockAlbumDetailsFetch({
  deleteAlbumResponse,
  isAdmin = false,
  additionalAlbums = [],
  routes: extraRoutes = {},
}: MockAlbumDetailsFetchOptions = {}) {
  const detailsById = new Map<number, AlbumDetailsResponseType>([
    [42, albumDetailsResponse(42, "Blue Record", "The Band", "Alabaster")],
    [43, albumDetailsResponse(43, "Red Record", "The Trio", "Ember")],
    ...additionalAlbums,
  ]);

  const routes: Record<string, StubApiRoute> = {
    "/api/music/tracks/liked-ids": { liked_track_ids: [420] },
    "DELETE /api/music/albums/42": () =>
      jsonResponse(
        deleteAlbumResponse?.body ?? { error: false },
        deleteAlbumResponse?.status ?? 200,
      ),
  };
  for (const [albumId, details] of detailsById) {
    routes[`/api/music/albums/details/${albumId}`] = details;
  }
  // An administrator's shell also polls the unread count and scan status.
  return stubApi({ ...routes, ...extraRoutes }, {
    user: { name: "Album User", email: "albums@example.com", is_admin: isAdmin },
    shell: isAdmin,
  });
}

async function renderAlbumDetailsRoute(
  initialEntry: string,
  options?: MockAlbumDetailsFetchOptions,
) {
  mockAlbumDetailsFetch(options);

  return renderRoute(initialEntry);
}

describe("album details route prefetch", () => {
  it("renders fresh prefetched details without requesting them again", async () => {
    const fetchMock = mockAlbumDetailsFetch();
    const queryClient = createTestQueryClient();
    const detailsUrl = "/api/music/albums/details/42";
    const likedIdsUrl = "/api/music/tracks/liked-ids";

    await queryClient.query(albumDetailsQueryOpts(42));
    expect(countFetchRequests(fetchMock, detailsUrl)).toBe(1);
    expect(countFetchRequests(fetchMock, likedIdsUrl)).toBe(0);

    await renderRoute("/music/album/42", { queryClient });

    expect(
      await screen.findByRole("heading", { level: 1, name: /Blue Record/i }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("button", { name: "Remove Alabaster from liked" }),
    ).toBeInTheDocument();
    expect(countFetchRequests(fetchMock, detailsUrl)).toBe(1);
    expect(countFetchRequests(fetchMock, likedIdsUrl)).toBe(1);
  });

  it("asks for the liked tracks while the page loads, before any row mounts", async () => {
    const fetchMock = mockAlbumDetailsFetch();
    const queryClient = createTestQueryClient();
    const router = createRouter({
      routeTree,
      context: { queryClient },
      history: createMemoryHistory({ initialEntries: ["/music/album/42"] }),
    });

    // Not renderRoute, which renders once the loaders are done: nothing
    // renders here, so the request can only come from a loader.
    await router.load();

    expect(
      countFetchRequests(fetchMock, "/api/music/tracks/liked-ids"),
    ).toBe(1);
    await waitFor(() => {
      expect(
        queryClient.getQueryData(likedTrackIdsQueryOpts().queryKey),
      ).toMatchObject({ error: false });
    });
  });
});

describe("album details route motion", () => {
  it("renders the album detail page with the three-stage stagger contract", async () => {
    const { container } = await renderAlbumDetailsRoute("/music/album/42");

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();

    expectThreeStageStagger(container, { exactBackdrop: true });
  });

  it("replays the detail-page stagger when navigating between album ids on the same route", async () => {
    const { container, router } = await renderAlbumDetailsRoute(
      "/music/album/42",
    );

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();
    expect(screen.getByText("Alabaster")).toBeInTheDocument();

    await expectStaggerReplay(
      container,
      () => router.navigate({ to: "/music/album/$id", params: { id: "43" } }),
      () => expect(screen.getByRole("heading", { name: /Red Record/i })).toBeInTheDocument(),
    );
    expect(screen.getByText("Ember")).toBeInTheDocument();
    expect(screen.queryByText("Alabaster")).not.toBeInTheDocument();
  });
});

describe("album details guards", () => {
  it("shows the not-found card with a way back for a malformed album id", async () => {
    await renderAlbumDetailsRoute("/music/album/abc");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("That album link is not valid.");
    expect(screen.getByRole("link", { name: "Back to Music" })).toHaveAttribute(
      "href",
      "/music",
    );
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });
});

describe("album details content", () => {
  it("links the hero artist name, artist badge, and details entry to the musician page", async () => {
    await renderAlbumDetailsRoute("/music/album/42");

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();

    const artistLinks = screen.getAllByRole("link", { name: "The Band" });
    // Hero name, artist badge pill, and the Album Details entry
    expect(artistLinks).toHaveLength(3);
    artistLinks.forEach((link) => {
      expect(link).toHaveAttribute("href", "/music/musician/142");
    });
  });

  it("titles the page with the album and its artist", async () => {
    await renderAlbumDetailsRoute("/music/album/42");

    await waitFor(() => {
      expect(readDocumentHead()).toMatchObject({
        title: "Blue Record by The Band - Igloo",
        description:
          "Listen to Blue Record by The Band - 1 track in your Igloo music library.",
        descriptionCount: 1,
      });
    });
  });

  it("renders disc headers and the liked state from liked-ids", async () => {
    const twoDiscs = albumDetailsResponse(42, "Blue Record", "The Band", "Alabaster");
    twoDiscs.tracks.push({
      ...albumTrack(421, 42, "Second Disc Opener", 1),
      disc: 2,
    });

    await renderAlbumDetailsRoute("/music/album/42", {
      additionalAlbums: [[42, twoDiscs]],
    });

    expect(
      await screen.findByRole("heading", { level: 1, name: "Blue Record" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Track List" })).toBeInTheDocument();
    expect(screen.getByText("Disc 1")).toBeInTheDocument();
    expect(screen.getByText("Disc 2")).toBeInTheDocument();

    // Track 420 is liked in the mock; the other row offers to like.
    expect(
      await screen.findByRole("button", { name: "Remove Alabaster from liked" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Add Second Disc Opener to liked" }),
    ).toBeInTheDocument();
  });

  it("hides the delete menu from non-admins", async () => {
    await renderAlbumDetailsRoute("/music/album/42");

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Play Album" })).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "More options" }),
    ).not.toBeInTheDocument();
  });

  it("keeps the hero artist name as plain text when it matches no album artist", async () => {
    const compilation = albumDetailsResponse(
      44,
      "Mixed Signals",
      "The Band",
      "Opening Track",
    );
    compilation.album.musician = nullableString("Various Artists");

    await renderAlbumDetailsRoute("/music/album/44", {
      additionalAlbums: [[44, compilation]],
    });

    expect(
      await screen.findByRole("heading", { name: /Mixed Signals/i }),
    ).toBeInTheDocument();

    expect(screen.getAllByText("Various Artists").length).toBeGreaterThan(0);
    expect(
      screen.queryByRole("link", { name: "Various Artists" }),
    ).not.toBeInTheDocument();
    // The badge for the actual artist still links
    expect(screen.getByRole("link", { name: "The Band" })).toHaveAttribute(
      "href",
      "/music/musician/144",
    );
  });

  it("shows an empty state and hides playback buttons for an album with no tracks", async () => {
    const emptyAlbum = albumDetailsResponse(
      45,
      "Silent Record",
      "The Band",
      "Unused",
    );
    emptyAlbum.tracks = [];
    emptyAlbum.track_genres = [];
    emptyAlbum.total_duration = 0;

    await renderAlbumDetailsRoute("/music/album/45", {
      isAdmin: true,
      additionalAlbums: [[45, emptyAlbum]],
    });

    expect(
      await screen.findByRole("heading", { name: /Silent Record/i }),
    ).toBeInTheDocument();

    expect(screen.getByText("No tracks in this album")).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Play Album" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Shuffle play album" }),
    ).not.toBeInTheDocument();
    // Admins keep the delete path for broken/empty albums
    expect(
      screen.getByRole("button", { name: "More options" }),
    ).toBeInTheDocument();
  });

  it("keeps the a11y contract: labeled pill lists, skip links, and page summary", async () => {
    await renderAlbumDetailsRoute("/music/album/42");

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();

    expect(
      screen.getByRole("list", { name: "Album details" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("list", { name: "Genres: Alternative" }),
    ).toBeInTheDocument();

    const durationTime = screen.getByText("3m 0s", { selector: "time" });
    expect(durationTime).toHaveAttribute("dateTime", "PT180S");
    // aria-label does not reliably name a <time>, so the spoken words live in
    // an sr-only span and the formatted value is hidden (§1.7).
    expect(durationTime).toHaveAttribute("aria-hidden", "true");
    expect(screen.getByText("Total duration 3m 0s")).toHaveClass("sr-only");

    const skipNav = screen.getByRole("navigation", {
      name: "Skip to section",
    });
    expect(skipNav).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Skip to track list" }),
    ).toHaveAttribute("href", "#tracklist-heading");

    const article = screen.getByRole("article");
    expect(article).toHaveAttribute("aria-describedby", "album-42-summary");
    const summary = document.getElementById("album-42-summary");
    expect(summary?.textContent).toContain("Blue Record by The Band");
    expect(summary?.textContent).toContain("1 track");
  });

  it("links to Spotify, labels a single and marks explicit tracks", async () => {
    const single = albumDetailsResponse(42, "Blue Record", "The Band", "Alabaster");
    single.album.album_type = nullableString("single");
    single.tracks[0].explicit = true;

    await renderAlbumDetailsRoute("/music/album/42", {
      additionalAlbums: [[42, single]],
    });

    expect(
      await screen.findByRole("heading", { level: 1, name: "Blue Record" }),
    ).toBeInTheDocument();
    const stats = within(screen.getByRole("list", { name: "Album details" }));
    expect(stats.getByText("Single")).toBeInTheDocument();

    const spotifyLink = within(
      screen.getByRole("region", { name: "Album Details" }),
    ).getByRole("link", { name: "Open on Spotify: Blue Record (opens in a new tab)" });
    expect(spotifyLink).toHaveAttribute(
      "href",
      "https://open.spotify.com/album/spotify-42",
    );
    expect(spotifyLink).toHaveAttribute("target", "_blank");
    expect(spotifyLink).toHaveAttribute("rel", "noopener noreferrer");

    // The marker is a visible "E" the screen reader hears as "Explicit".
    expect(screen.getByText("Explicit")).toHaveClass("sr-only");
  });

  it("links an Apple Music album to Apple Music instead of Spotify", async () => {
    const apple = albumDetailsResponse(42, "Blue Record", "The Band", "Alabaster");
    apple.album.spotify_id = nullableString(null);
    apple.album.spotify_url = null;
    apple.album.apple_id = nullableInt64(1432044881);
    apple.album.apple_url = "https://music.apple.com/us/album/1432044881";
    apple.tracks[0].explicit = true;

    await renderAlbumDetailsRoute("/music/album/42", {
      additionalAlbums: [[42, apple]],
    });

    expect(
      await screen.findByRole("heading", { level: 1, name: "Blue Record" }),
    ).toBeInTheDocument();
    const details = within(screen.getByRole("region", { name: "Album Details" }));
    const appleLink = details.getByRole("link", {
      name: "Open in Apple Music: Blue Record (opens in a new tab)",
    });
    expect(appleLink).toHaveTextContent("Open in Apple Music");
    expect(appleLink).toHaveAttribute("href", "https://music.apple.com/us/album/1432044881");
    expect(appleLink).toHaveAttribute("target", "_blank");
    expect(appleLink).toHaveAttribute("rel", "noopener noreferrer");
    expect(details.getByText("Apple Music")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /on Spotify/ })).not.toBeInTheDocument();
    expect(screen.getByText("Explicit")).toHaveClass("sr-only");
  });

  // MusicBrainz identifies the release beside whichever catalog matched it.
  it("links the album's MusicBrainz release beside its Apple Music page", async () => {
    const album = albumDetailsResponse(42, "Blue Record", "The Band", "Alabaster");
    album.album.spotify_id = nullableString(null);
    album.album.spotify_url = null;
    album.album.apple_url = "https://music.apple.com/us/album/1432044881";
    album.album.musicbrainz_url = "https://musicbrainz.org/release/4bbe0f83-844a-4c02-9d7e-91d006f2c24f";

    await renderAlbumDetailsRoute("/music/album/42", {
      additionalAlbums: [[42, album]],
    });

    expect(
      await screen.findByRole("heading", { level: 1, name: "Blue Record" }),
    ).toBeInTheDocument();
    const details = within(screen.getByRole("region", { name: "Album Details" }));
    const link = details.getByRole("link", {
      name: "Open on MusicBrainz: Blue Record (opens in a new tab)",
    });
    expect(link).toHaveTextContent("Open on MusicBrainz");
    expect(link).toHaveAttribute("href", "https://musicbrainz.org/release/4bbe0f83-844a-4c02-9d7e-91d006f2c24f");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(details.getByText("MusicBrainz")).toBeInTheDocument();
    expect(details.getByRole("link", { name: /in Apple Music/ })).toBeInTheDocument();
  });

  it("omits the Spotify link, type label and explicit markers for an unmatched album", async () => {
    const local = albumDetailsResponse(42, "Blue Record", "The Band", "Alabaster");
    local.album.spotify_id = nullableString(null);
    local.album.spotify_url = null;
    local.album.album_type = nullableString(null);

    await renderAlbumDetailsRoute("/music/album/42", {
      additionalAlbums: [[42, local]],
    });

    expect(
      await screen.findByRole("heading", { level: 1, name: "Blue Record" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("link", { name: /on Spotify/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("link", { name: /in Apple Music/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("link", { name: /on MusicBrainz/ }),
    ).not.toBeInTheDocument();
    const stats = within(screen.getByRole("list", { name: "Album details" }));
    expect(stats.queryByText("Single")).not.toBeInTheDocument();
    expect(screen.queryByText("Explicit")).not.toBeInTheDocument();
  });

  it("renders the enriched album details section", async () => {
    await renderAlbumDetailsRoute("/music/album/42");

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();

    const details = within(
      screen.getByRole("region", { name: "Album Details" }),
    );
    expect(details.getByText("Audio Quality")).toBeInTheDocument();
    expect(details.getByText("FLAC · 900 kbps · stereo")).toBeInTheDocument();
    expect(details.getByText("Genres")).toBeInTheDocument();
    expect(details.getByText("Alternative")).toBeInTheDocument();
    expect(details.getByText("Artist")).toBeInTheDocument();
    expect(details.getByRole("link", { name: "The Band" })).toHaveAttribute(
      "href",
      "/music/musician/142",
    );
    // Single disc album: no Discs entry
    expect(details.queryByText("Discs")).not.toBeInTheDocument();
  });
});

describe("album details deletion", () => {
  it("leaves the page before refreshing the library, so the deleted album is never refetched", async () => {
    const user = userEvent.setup();
    const fetchMock = mockAlbumDetailsFetch({
      isAdmin: true,
      // Deleting lands on the music page, which loads these.
      routes: {
        "/api/music/stats": { total_albums: 0, total_tracks: 0, total_musicians: 0 },
        [`/api/music/albums?page=1&per_page=${ALBUMS_PER_PAGE}`]: {
          albums: [],
          total: 0,
          page: 1,
          per_page: ALBUMS_PER_PAGE,
          total_pages: 0,
        },
        "/api/spotify/status": { available: false },
        "/api/music/album-search/status": { available: false },
      },
    });
    const { router, queryClient } = await renderRoute("/music/album/42");
    const detailsRequests = () =>
      fetchMock.mock.calls.filter(
        ([input]) => requestURL(input) === "/api/music/albums/details/42",
      ).length;

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();
    const requestsBeforeDelete = detailsRequests();

    await user.click(screen.getByRole("button", { name: "More options" }));
    await user.click(screen.getByRole("menuitem", { name: "Delete Album" }));
    await user.click(
      within(
        await screen.findByRole("alertdialog", { name: "Delete Album" }),
      ).getByRole("button", { name: "Delete Album" }),
    );

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/music");
    });
    await waitFor(() => {
      expect(
        queryClient.getQueryData(albumDetailsQueryOpts(42).queryKey),
      ).toBeUndefined();
    });
    expect(detailsRequests()).toBe(requestsBeforeDelete);
  });

  it("leaves a reader who went elsewhere during the delete where they are", async () => {
    const user = userEvent.setup();
    const held = deferredResponse();
    mockAlbumDetailsFetch({
      isAdmin: true,
      routes: {
        "DELETE /api/music/albums/42": () => held.promise,
        "/api/devices": { devices: [] },
      },
    });
    const { router, queryClient } = await renderRoute("/music/album/42");

    await user.click(await screen.findByRole("button", { name: "More options" }));
    await user.click(screen.getByRole("menuitem", { name: "Delete Album" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Delete Album" });
    await user.click(within(dialog).getByRole("button", { name: "Delete Album" }));
    await within(dialog).findByRole("button", { name: "Deleting..." });
    await act(() => router.navigate({ to: "/settings/account" }));

    held.resolve(jsonResponse(apiSuccess({})));
    await waitFor(() => expect(toastMocks.showDeleted).toHaveBeenCalledOnce());
    await waitFor(() =>
      expect(queryClient.getQueryData(albumDetailsQueryOpts(42).queryKey)).toBeUndefined(),
    );
    expect(router.state.location.pathname).toBe("/settings/account");
  });

  it("closes the confirmation of a deleted album while the next page is loading", async () => {
    const user = userEvent.setup();
    const held = deferredResponse();
    const next = deferredResponse();
    mockAlbumDetailsFetch({
      isAdmin: true,
      routes: {
        "DELETE /api/music/albums/42": () => held.promise,
        "/api/music/albums/details/43": () => next.promise,
      },
    });
    const { router } = await renderRoute("/music/album/42");

    await user.click(await screen.findByRole("button", { name: "More options" }));
    await user.click(screen.getByRole("menuitem", { name: "Delete Album" }));
    const dialog = await screen.findByRole("alertdialog", { name: "Delete Album" });
    await user.click(within(dialog).getByRole("button", { name: "Delete Album" }));
    await within(dialog).findByRole("button", { name: "Deleting..." });
    act(() => void router.navigate({ to: "/music/album/$id", params: { id: "43" } }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/music/album/43"));
    expect(dialog).toBeInTheDocument();

    held.resolve(jsonResponse(apiSuccess({})));
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(router.state.resolvedLocation?.pathname).toBe("/music/album/42");
    expect(router.state.location.pathname).toBe("/music/album/43");

    next.resolve(jsonResponse(apiFailure("album not found"), 404));
    await waitFor(() => expect(router.state.status).toBe("idle"));
  });

  it("keeps the delete dialog open and reenabled after an API error response", async () => {
    const user = userEvent.setup();
    const { router } = await renderAlbumDetailsRoute("/music/album/42", {
      isAdmin: true,
      deleteAlbumResponse: {
        body: {
          error: true,
          message: "Unable to delete album",
        },
      },
    });

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "More options" }));
    await user.click(screen.getByRole("menuitem", { name: "Delete Album" }));

    const dialog = await screen.findByRole("alertdialog", {
      name: "Delete Album",
    });
    const confirmButton = screen.getByRole("button", {
      name: "Delete Album",
    });
    const cancelButton = screen.getByRole("button", { name: "Cancel" });

    goOffline();
    await user.click(confirmButton);

    await waitFor(() => {
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
        "delete album",
        expect.objectContaining({ error: true, message: "Unable to delete album" }),
      );
    });

    expect(router.state.location.pathname).toBe("/music/album/42");
    expect(dialog).toBeInTheDocument();
    expect(cancelButton).toBeEnabled();
    await expectDialogReleased(dialog, "Delete Album");
  });
});

// A track can join a playlist from wherever it is listed, and the row's links
// only lead away from the page: an album row offers the artist, never the
// album it already sits on.
describe("album details track actions", () => {
  it("offers Add to Playlist and Go to Artist on each track row, but not Go to Album", async () => {
    const user = userEvent.setup();
    await renderAlbumDetailsRoute("/music/album/42");

    expect(
      await screen.findByRole("heading", { name: /Blue Record/i }),
    ).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: "More actions for Alabaster" }),
    );

    expect(
      await screen.findByRole("menuitem", { name: "Add to Playlist" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Go to Artist" })).toHaveAttribute(
      "href",
      "/music/musician/142",
    );
    expect(
      screen.queryByRole("menuitem", { name: "Go to Album" }),
    ).not.toBeInTheDocument();
  });
});
