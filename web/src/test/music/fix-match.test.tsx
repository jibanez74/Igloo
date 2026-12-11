import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type {
  AlbumDetailsResponseType,
  AlbumSearchResultType,
  MusicianDetailsResponseType,
  MusicianMatchResultType,
} from "@/types/music";
import { forgetEndedSession } from "@/lib/session";
import {
  countFetchRequests,
  deferredResponse,
  jsonResponse,
  stubApi,
  type StubApiRequest,
  type StubApiRoute,
} from "../helpers/api";
import { nullableString } from "../helpers/fixtures";
import { albumDetailsResponse } from "../helpers/music";
import { renderRoute } from "../helpers/render-route";
import { scanStatuses } from "../helpers/scan-status";

vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));
vi.mock("@/hooks/useAudioPlayerNowPlaying", () => import("../helpers/audio-player"));

const toastMocks = vi.hoisted(() => ({
  showActionFailed: vi.fn(),
  showDeleted: vi.fn(),
  showInfo: vi.fn(),
  showSuccess: vi.fn(),
  showUpdated: vi.fn(),
}));

vi.mock("@/lib/toast-helpers", () => toastMocks);

function albumMatch(
  overrides: Partial<AlbumSearchResultType> = {},
): AlbumSearchResultType {
  return {
    provider: "musicbrainz",
    provider_id: "group-own",
    provider_url: "https://musicbrainz.org/release-group/group-own",
    title: "Blue Record",
    artist_names: ["The Band"],
    release_date: "2026-01-02",
    album_type: "album",
    cover_url: "",
    already_in_library: false,
    ...overrides,
  };
}

function musicianDetails(
  matchLocked: MusicianDetailsResponseType["musician"]["match_locked"] = null,
): MusicianDetailsResponseType {
  return {
    musician: {
      id: 20,
      name: "The Band",
      sort_name: "Band, The",
      summary: nullableString(""),
      spotify_id: nullableString(""),
      spotify_url: null,
      musicbrainz_url: null,
      match_locked: matchLocked,
      thumb: nullableString(""),
      fanart: nullableString(""),
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    },
    albums: [],
    tracks: [],
    genres: [],
    total_duration: 0,
  };
}

function lockedAlbum(
  matchLocked: AlbumDetailsResponseType["album"]["match_locked"],
) {
  const details = albumDetailsResponse(42, "Blue Record", "The Band", "Alabaster");
  details.album.match_locked = matchLocked;
  return details;
}

function stubMusic({
  isAdmin = true,
  album = lockedAlbum(null),
  routes = {},
}: {
  isAdmin?: boolean;
  album?: AlbumDetailsResponseType;
  routes?: Record<string, StubApiRoute>;
} = {}) {
  const adminRoutes: Record<string, StubApiRoute> = isAdmin
    ? {
        "/api/notifications/unread-count": { unread_count: 0 },
        "/api/settings/scan": scanStatuses(),
      }
    : {};
  return stubApi(
    {
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
      "/api/music/albums/details/42": album,
      ...adminRoutes,
      ...routes,
    },
    { user: { name: "Admin", email: "admin@example.com", is_admin: isAdmin } },
  );
}

function bodyOf(request: StubApiRequest) {
  return JSON.parse(String(request.init?.body)) as unknown;
}

async function openMenu(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByRole("button", { name: "More options" }));
  return screen.findByRole("menu");
}

describe("album Fix match", () => {
  it("offers Fix match and Refresh, and Reset only for a fixed match", async () => {
    const user = userEvent.setup();
    stubMusic();
    await renderRoute("/music/album/42");

    const menu = await openMenu(user);
    expect(
      within(menu)
        .getAllByRole("menuitem")
        .map(item => item.textContent),
    ).toEqual(["Fix Match…", "Refresh Metadata", "Delete Album"]);
  });

  it("shows Reset to Automatic for a fixed album and resets it", async () => {
    const user = userEvent.setup();
    const reset = vi.fn(() => ({}));
    const fetchMock = stubMusic({
      album: lockedAlbum("spotify"),
      routes: { "DELETE /api/music/albums/42/match": reset },
    });
    await renderRoute("/music/album/42");

    const menu = await openMenu(user);
    await user.click(within(menu).getByRole("menuitem", { name: "Reset to Automatic" }));

    await waitFor(() => expect(reset).toHaveBeenCalledOnce());
    expect(toastMocks.showSuccess).toHaveBeenCalledWith(
      "Match reset",
      '"Blue Record" is matched automatically again.',
    );
    // The reset drops the fixed values: the details come again.
    await waitFor(() =>
      expect(countFetchRequests(fetchMock, "/api/music/albums/details/42")).toBe(2),
    );
  });

  it("queues a refresh", async () => {
    const user = userEvent.setup();
    const refresh = vi.fn(() => ({}));
    stubMusic({ routes: { "POST /api/music/albums/42/refresh": refresh } });
    await renderRoute("/music/album/42");

    const menu = await openMenu(user);
    await user.click(within(menu).getByRole("menuitem", { name: "Refresh Metadata" }));

    await waitFor(() => expect(refresh).toHaveBeenCalledOnce());
    expect(toastMocks.showSuccess).toHaveBeenCalledWith(
      "Refresh started",
      '"Blue Record" is looked up again ahead of the rest of the library.',
    );
  });

  it("searches with the album's title and artist, marks the current match, and applies the pick", async () => {
    const user = userEvent.setup();
    const search = vi.fn<(request: StubApiRequest) => unknown>(() => ({
      results: [
        albumMatch({ already_in_library: true, library_album_id: 42 }),
        albumMatch({
          provider: "spotify",
          provider_id: "sp-held",
          provider_url: "https://open.spotify.com/album/sp-held",
          already_in_library: true,
          library_album_id: 7,
        }),
        albumMatch({
          provider: "spotify",
          provider_id: "sp-free",
          provider_url: "https://open.spotify.com/album/sp-free",
          album_type: "",
          total_tracks: 12,
        }),
      ],
    }));
    const fix = vi.fn<(request: StubApiRequest) => unknown>(() => ({}));
    const fetchMock = stubMusic({
      routes: {
        "POST /api/music/albums/42/match/search": search,
        "POST /api/music/albums/42/match": fix,
      },
    });
    await renderRoute("/music/album/42");

    const menu = await openMenu(user);
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));
    const dialog = await screen.findByRole("dialog", { name: "Fix Album Match" });
    expect(within(dialog).getByLabelText("Album title")).toHaveValue("Blue Record");
    expect(within(dialog).getByLabelText("Artist (optional)")).toHaveValue("The Band");

    await user.click(within(dialog).getByRole("button", { name: "Search" }));
    expect(search).toHaveBeenCalledOnce();
    expect(bodyOf(search.mock.calls[0][0])).toEqual({
      title: "Blue Record",
      artist: "The Band",
    });
    const results = await within(dialog).findAllByRole("radio");
    expect(results).toHaveLength(3);
    expect(results[0]).toHaveAccessibleDescription("The current match.");
    expect(results[1]).toHaveAccessibleDescription(
      "Another album in your library has this match.",
    );
    // A pick no library album holds carries no note, and an untyped one reads as an album.
    expect(within(dialog).getAllByText(/in your library has this match|The current match/)).toHaveLength(2);
    expect(within(dialog).getByText("album - 12 tracks")).toBeInTheDocument();
    // The count reaches a screen reader through a live region.
    await waitFor(() =>
      expect(
        screen
          .getAllByRole("status")
          .some(region => region.textContent === "3 results found"),
      ).toBe(true),
    );

    await user.click(results[2]);
    await user.click(within(dialog).getByRole("button", { name: "Use This Match" }));

    await waitFor(() => expect(fix).toHaveBeenCalledOnce());
    expect(bodyOf(fix.mock.calls[0][0])).toEqual({
      provider: "spotify",
      provider_id: "sp-free",
    });
    expect(toastMocks.showUpdated).toHaveBeenCalledWith(
      "Album match",
      '"Blue Record" now uses the Spotify match.',
    );
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Fix Album Match" })).not.toBeInTheDocument(),
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "More options" })).toHaveFocus(),
    );
    await waitFor(() =>
      expect(countFetchRequests(fetchMock, "/api/music/albums/details/42")).toBe(2),
    );
  });

  it("keeps the dialog open with the server's reason when the fix is refused", async () => {
    const user = userEvent.setup();
    stubMusic({
      routes: {
        "POST /api/music/albums/42/match/search": { results: [albumMatch()] },
        "POST /api/music/albums/42/match": () =>
          jsonResponse(
            { error: true, message: "another album already has this Spotify match" },
            409,
          ),
      },
    });
    await renderRoute("/music/album/42");

    const menu = await openMenu(user);
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));
    const dialog = await screen.findByRole("dialog", { name: "Fix Album Match" });
    await user.click(within(dialog).getByRole("button", { name: "Search" }));
    await user.click(await within(dialog).findByRole("radio"));
    await user.click(within(dialog).getByRole("button", { name: "Use This Match" }));

    await waitFor(() =>
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
        "fix album match",
        expect.objectContaining({ error: true, status: 409 }),
      ),
    );
    expect(dialog).toBeInTheDocument();
    expect(within(dialog).getByRole("button", { name: "Use This Match" })).toBeEnabled();
  });

  it("leaves a reopened dialog open when an earlier fix lands", async () => {
    const user = userEvent.setup();
    const held = deferredResponse();
    const fetchMock = stubMusic({
      routes: {
        "POST /api/music/albums/42/match/search": { results: [albumMatch()] },
        "POST /api/music/albums/42/match": () => held.promise,
      },
    });
    await renderRoute("/music/album/42");

    let menu = await openMenu(user);
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));
    let dialog = await screen.findByRole("dialog", { name: "Fix Album Match" });
    await user.click(within(dialog).getByRole("button", { name: "Search" }));
    await user.click(await within(dialog).findByRole("radio"));
    await user.click(within(dialog).getByRole("button", { name: "Use This Match" }));

    // Closed while the fix is on its way, and opened again.
    await user.keyboard("{Escape}");
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Fix Album Match" })).not.toBeInTheDocument(),
    );
    menu = await openMenu(user);
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));
    dialog = await screen.findByRole("dialog", { name: "Fix Album Match" });

    held.resolve(jsonResponse({ error: false, data: {} }));

    await waitFor(() => expect(toastMocks.showUpdated).toHaveBeenCalledOnce());
    await waitFor(() =>
      expect(countFetchRequests(fetchMock, "/api/music/albums/details/42")).toBe(2),
    );
    expect(screen.getByRole("dialog", { name: "Fix Album Match" })).toBe(dialog);
  });

  // The next user must not see the previous one's result.
  it("drops a fix that lands after a sign-out", async () => {
    const user = userEvent.setup();
    const held = deferredResponse();
    const fetchMock = stubMusic({
      routes: {
        "POST /api/music/albums/42/match/search": { results: [albumMatch()] },
        "POST /api/music/albums/42/match": () => held.promise,
      },
    });
    await renderRoute("/music/album/42");

    const menu = await openMenu(user);
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));
    const dialog = await screen.findByRole("dialog", { name: "Fix Album Match" });
    await user.click(within(dialog).getByRole("button", { name: "Search" }));
    await user.click(await within(dialog).findByRole("radio"));
    await user.click(within(dialog).getByRole("button", { name: "Use This Match" }));
    await waitFor(() =>
      expect(countFetchRequests(fetchMock, "/api/music/albums/42/match")).toBe(1),
    );

    forgetEndedSession();
    // One task covers the response body and the handler after it; the same
    // wait shows the toast when the session is still the same.
    await act(async () => {
      held.resolve(jsonResponse({ error: false, data: {} }));
      await new Promise(resolve => setTimeout(resolve, 0));
    });

    expect(toastMocks.showUpdated).not.toHaveBeenCalled();
    expect(toastMocks.showActionFailed).not.toHaveBeenCalled();
  });

  it("hides the menu from non-admins", async () => {
    stubMusic({ isAdmin: false });
    await renderRoute("/music/album/42");

    await screen.findByRole("heading", { level: 1, name: /Blue Record/ });
    expect(screen.queryByRole("button", { name: "More options" })).not.toBeInTheDocument();
  });
});

describe("artist Fix match", () => {
  function musicianMatch(
    overrides: Partial<MusicianMatchResultType> = {},
  ): MusicianMatchResultType {
    return {
      provider: "musicbrainz",
      provider_id: "mb-1",
      provider_url: "https://musicbrainz.org/artist/mb-1",
      name: "The Band",
      details: "Canadian-American rock group · Group · CA",
      image_url: "",
      ...overrides,
    };
  }

  it("gives an admin a menu even for an artist with no tracks, and applies a pick", async () => {
    const user = userEvent.setup();
    const search = vi.fn<(request: StubApiRequest) => unknown>(() => ({
      results: [
        musicianMatch(),
        musicianMatch({
          provider: "spotify",
          provider_id: "sp-1",
          provider_url: "https://open.spotify.com/artist/sp-1",
          details: "",
          image_url: "https://i.scdn.co/image/band",
        }),
      ],
    }));
    const fix = vi.fn<(request: StubApiRequest) => unknown>(() => ({}));
    stubMusic({
      routes: {
        "/api/music/musicians/20": musicianDetails("musicbrainz"),
        "POST /api/music/musicians/20/match/search": search,
        "POST /api/music/musicians/20/match": fix,
      },
    });
    await renderRoute("/music/musician/20");

    const menu = await openMenu(user);
    expect(
      within(menu)
        .getAllByRole("menuitem")
        .map(item => item.textContent),
    ).toEqual(["Fix Match…", "Refresh Metadata", "Reset to Automatic"]);
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));

    const dialog = await screen.findByRole("dialog", { name: "Fix Artist Match" });
    expect(within(dialog).getByLabelText("Artist name")).toHaveValue("The Band");
    await user.click(within(dialog).getByRole("button", { name: "Search" }));
    expect(bodyOf(search.mock.calls[0][0])).toEqual({ name: "The Band" });

    const results = await within(dialog).findAllByRole("radio");
    expect(within(dialog).getByText("Canadian-American rock group · Group · CA")).toBeInTheDocument();
    expect(within(dialog).getByText("MusicBrainz ID: mb-1")).toBeInTheDocument();
    await user.click(results[0]);
    await user.click(within(dialog).getByRole("button", { name: "Use This Match" }));

    await waitFor(() => expect(fix).toHaveBeenCalledOnce());
    expect(bodyOf(fix.mock.calls[0][0])).toEqual({
      provider: "musicbrainz",
      provider_id: "mb-1",
    });
    expect(toastMocks.showUpdated).toHaveBeenCalledWith(
      "Artist match",
      '"The Band" now uses the MusicBrainz match.',
    );
  });

  it("reports a failed artist search and lists nothing", async () => {
    const user = userEvent.setup();
    stubMusic({
      routes: {
        "/api/music/musicians/20": musicianDetails(),
        "POST /api/music/musicians/20/match/search": () =>
          jsonResponse({ error: true, message: "MusicBrainz is down" }, 503),
      },
    });
    await renderRoute("/music/musician/20");

    const menu = await openMenu(user);
    await user.click(within(menu).getByRole("menuitem", { name: "Fix Match…" }));
    const dialog = await screen.findByRole("dialog", { name: "Fix Artist Match" });
    await user.click(within(dialog).getByRole("button", { name: "Search" }));

    await waitFor(() =>
      expect(toastMocks.showActionFailed).toHaveBeenCalledWith(
        "search artists",
        expect.objectContaining({ error: true, status: 503 }),
      ),
    );
    expect(within(dialog).queryByRole("radio")).not.toBeInTheDocument();
  });

  it("hides the menu from non-admins", async () => {
    stubMusic({
      isAdmin: false,
      routes: { "/api/music/musicians/20": musicianDetails() },
    });
    await renderRoute("/music/musician/20");

    await screen.findByRole("heading", { level: 1, name: /The Band/ });
    expect(screen.queryByRole("button", { name: "More options" })).not.toBeInTheDocument();
  });
});
