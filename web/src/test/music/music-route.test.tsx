import { onlineManager, type QueryClient } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  ALBUMS_PER_PAGE,
  LIKED_TRACKS_PER_PAGE,
  MUSICIANS_PER_PAGE,
  TRACKS_INFINITE_KEY,
  TRACKS_INFINITE_PAGE_SIZE,
} from "@/lib/constants";
import { albumsPaginatedQueryOpts, musicStatsQueryOpts } from "@/lib/query-opts";
import { apiFailure, deferred, jsonResponse, stubApi } from "../helpers/api";
import { restoreMatchMedia, setReducedMotionPreference } from "../helpers/dom";
import { nullableInt64, nullableString, userSummary } from "../helpers/fixtures";
import { describeLibraryRouteMotion } from "../helpers/library-route";
import { playlistSummary, trackListItem } from "../helpers/music";
import { goOffline } from "../helpers/offline";
import { createTestQueryClient } from "../helpers/render";
import { renderRoute } from "../helpers/render-route";
import { audioPlayerActionsMock } from "../helpers/audio-player";

vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));
vi.mock("@/hooks/useAudioPlayerNowPlaying", () => import("../helpers/audio-player"));

function track(id: number, title: string) {
  return trackListItem({
    id,
    title,
    album_id: nullableInt64(10),
    album_title: nullableString("Blue Record"),
    musician_id: nullableInt64(20),
    musician_name: nullableString("The Band"),
  });
}

function lastTracksPage(tracks: ReturnType<typeof track>[]) {
  return {
    tracks,
    total: tracks.length,
    offset: 0,
    limit: TRACKS_INFINITE_PAGE_SIZE,
    has_more: false,
  };
}

type MockMusicFetchOptions = {
  spotifyAvailable?: boolean;
  albumSearchAvailable?: boolean;
  emptyMusicians?: boolean;
  emptyTracks?: boolean;
  emptyPlaylists?: boolean;
  emptyLikedTracks?: boolean;
  /** Fails the first tracks page while `current` is true. */
  tracksFailing?: { current: boolean };
  /** Answers the first tracks page instead, while it returns something. */
  firstTracksPage?: () => unknown;
  /** The first page says there is more; the next page fails once with a 503. */
  failFirstNextTracksPage?: boolean;
  /** The library's size when the first page answers; 3 by default. */
  firstTracksPageTotal?: number;
  /** The library's size by the time the next page answers; 3 by default. */
  nextTracksPageTotal?: number;
  failFirstPlaylistsRequest?: boolean;
  failFirstLikedTracksRequest?: boolean;
};

function mockMusicFetch(options: MockMusicFetchOptions = {}) {
  const spotifyAvailable = options.spotifyAvailable ?? true;
  const albumSearchAvailable = options.albumSearchAvailable ?? true;
  const emptyMusicians = options.emptyMusicians ?? false;
  let nextTracksPageRequestCount = 0;
  let playlistsRequestCount = 0;
  let likedTracksRequestCount = 0;
  stubApi(
    {
      "/api/spotify/status": { available: spotifyAvailable },
      "/api/music/album-search/status": { available: albumSearchAvailable },
      "/api/music/stats": {
        total_albums: 1,
        total_tracks: 5,
        total_musicians: 1,
      },
      [`/api/music/albums?page=1&per_page=${ALBUMS_PER_PAGE}`]: {
        albums: [
          {
            id: 1,
            title: "Blue Record",
            cover: nullableString(),
            musician: nullableString("The Band"),
            year: nullableInt64(2026),
          },
        ],
        total: 1,
        page: 1,
        per_page: ALBUMS_PER_PAGE,
        total_pages: 1,
      },
      [`/api/music/musicians?page=1&per_page=${MUSICIANS_PER_PAGE}`]: emptyMusicians
        ? {
            musicians: [],
            total: 0,
            page: 1,
            per_page: MUSICIANS_PER_PAGE,
            total_pages: 0,
          }
        : {
            musicians: [
              {
                id: 2,
                name: "Nina Simone",
                sort_name: "Simone, Nina",
                thumb: nullableString(),
                album_count: 1,
                track_count: 5,
              },
            ],
            total: 1,
            page: 1,
            per_page: MUSICIANS_PER_PAGE,
            total_pages: 1,
          },
      [`/api/music/tracks?limit=${TRACKS_INFINITE_PAGE_SIZE}&after=`]: async () => {
        const answer = await options.firstTracksPage?.();
        if (answer !== undefined) return answer;

        if (options.tracksFailing?.current) {
          return jsonResponse(apiFailure("The tracks library is temporarily unavailable."));
        }

        const hasMore = options.failFirstNextTracksPage === true;
        return {
          ...lastTracksPage(
            options.emptyTracks ? [] : [track(1, "Alabaster"), track(2, "Borrowed Light")],
          ),
          ...(hasMore
            ? { total: options.firstTracksPageTotal ?? 3, has_more: true, next_cursor: "after-2" }
            : {}),
        };
      },
      [`/api/music/tracks?limit=${TRACKS_INFINITE_PAGE_SIZE}&after=after-2`]:
        () => {
          nextTracksPageRequestCount += 1;

          if (nextTracksPageRequestCount === 1) {
            return jsonResponse(apiFailure("tracks page query failed"), 503);
          }

          return {
            tracks: [track(3, "Cascade")],
            total: options.nextTracksPageTotal ?? 3,
            offset: 0,
            limit: TRACKS_INFINITE_PAGE_SIZE,
            has_more: false,
          };
        },
      [`/api/music/tracks/liked?page=1&per_page=${LIKED_TRACKS_PER_PAGE}`]: () => {
        likedTracksRequestCount += 1;

        if (options.failFirstLikedTracksRequest && likedTracksRequestCount === 1) {
          return jsonResponse(apiFailure("Liked tracks are temporarily unavailable."));
        }

        const tracks = options.emptyLikedTracks ? [] : [track(2, "Borrowed Light")];
        return {
          tracks,
          total: tracks.length,
          page: 1,
          per_page: LIKED_TRACKS_PER_PAGE,
          total_pages: tracks.length === 0 ? 0 : 1,
          has_more: false,
        };
      },
      "/api/music/tracks/liked-ids": { liked_track_ids: [2] },
      "/api/music/playlists": () => {
        playlistsRequestCount += 1;

        if (options.failFirstPlaylistsRequest && playlistsRequestCount === 1) {
          return jsonResponse(apiFailure("Playlists are temporarily unavailable."));
        }

        if (options.emptyPlaylists) {
          return { playlists: [] };
        }

        return {
          playlists: [
            playlistSummary({ id: 30, name: "Morning Rotation", track_count: 3, total_duration: 540_000 }),
            playlistSummary({ id: 31, name: "Shared Discoveries",
              user_id: 2,
              track_count: 2,
              total_duration: 420_000,
              is_owner: false,
              can_edit: false,
              owner: userSummary({ id: 2, name: "Riley" }),
            }),
          ],
        };
      },
    },
    { user: { name: "Music User", email: "music@example.com" } },
  );
}

async function renderMusicRoute(
  initialEntry: string,
  options: MockMusicFetchOptions = {},
) {
  mockMusicFetch(options);

  return renderRoute(initialEntry);
}

afterEach(() => {
  vi.clearAllTimers();
  restoreMatchMedia();
});

describeLibraryRouteMotion({
  name: "music",
  render: () => renderMusicRoute("/music/"),
  heading: "Music Library",
  stats: "Library statistics: 1 album, 5 tracks, 1 musician",
  firstTab: "Albums",
  otherTab: "Musicians",
  otherTabContent: () => screen.getByText("Nina Simone"),
});

describe("musicians tab empty state", () => {
  it("renders and announces the empty musicians state", async () => {
    setReducedMotionPreference(true);

    await renderMusicRoute("/music/?tab=musicians", { emptyMusicians: true });

    expect(
      await screen.findByText("No musicians found in your library."),
    ).toBeInTheDocument();

    await waitFor(() => {
      const statusRegions = screen.getAllByRole("status");
      expect(
        statusRegions.some(
          region => region.textContent === "No musicians found",
        ),
      ).toBe(true);
    });
  });
});

describe("music route more menu", () => {
  it("opens the Request Album dialog from More options", async () => {
    const user = userEvent.setup();

    await renderMusicRoute("/music/");

    await user.click(screen.getByRole("button", { name: "More options" }));
    await user.click(
      await screen.findByRole("menuitem", { name: "Request Album" }),
    );

    expect(
      await screen.findByRole("dialog", { name: "Request Album" }),
    ).toBeInTheDocument();
    await waitFor(() => {
      expect(screen.getByLabelText("Album title")).toHaveFocus();
    });
  });

  // MusicBrainz answers album searches with no Spotify credentials; only
  // Request Track still needs Spotify.
  it("keeps Request Album when only Spotify is unavailable", async () => {
    const user = userEvent.setup();

    await renderMusicRoute("/music/", { spotifyAvailable: false });

    await user.click(screen.getByRole("button", { name: "More options" }));

    const requestAlbumItem = await screen.findByRole("menuitem", {
      name: "Request Album",
    });
    expect(requestAlbumItem).not.toHaveAttribute("aria-disabled");
    expect(
      screen.getByRole("menuitem", { name: /Request Track unavailable/i }),
    ).toHaveAttribute("aria-disabled", "true");
  });

  it("disables Request Album when album search is unavailable", async () => {
    const user = userEvent.setup();

    await renderMusicRoute("/music/", {
      albumSearchAvailable: false,
      spotifyAvailable: false,
    });

    await user.click(screen.getByRole("button", { name: "More options" }));

    const requestAlbumItem = await screen.findByRole("menuitem", {
      name: "Request Album unavailable. Album search is unavailable on this server.",
    });

    expect(requestAlbumItem).toHaveAttribute("aria-disabled", "true");
  });

  it("does not call a search unavailable while its status waits for the connection", async () => {
    const user = userEvent.setup();
    mockMusicFetch();
    const queryClient = createTestQueryClient();
    await queryClient.query(musicStatsQueryOpts());
    await queryClient.query(albumsPaginatedQueryOpts(1));
    goOffline();
    await renderRoute("/music/", { queryClient });

    await user.click(screen.getByRole("button", { name: "More options" }));
    for (const [item, provider] of [["Request Album", "Album"], ["Request Track", "Spotify"]]) {
      expect(
        await screen.findByRole("menuitem", {
          name: `${item} unavailable. ${provider} search status is still loading.`,
        }),
      ).toBeInTheDocument();
    }

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByRole("menuitem", { name: "Request Album" })).toBeInTheDocument();
    expect(await screen.findByRole("menuitem", { name: "Request Track" })).toBeInTheDocument();
  });
});

describe("music route tracks tab", () => {
  it("shows an API failure and loads tracks after retrying", async () => {
    const user = userEvent.setup();

    // Failing until Try again: the loader's warm-up and the tab's own mount
    // retry both see the failure.
    const tracksFailing = { current: true };
    await renderMusicRoute("/music/?tab=tracks", { tracksFailing });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "The tracks library is temporarily unavailable.",
    );
    expect(
      screen.queryByText("No tracks found in your library."),
    ).not.toBeInTheDocument();

    tracksFailing.current = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByRole("list", { name: "Tracks" })).toBeInTheDocument();
    expect(screen.getByText("Alabaster")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps the loaded tracks and offers Try again when a later page fails", async () => {
    const user = userEvent.setup();

    await renderMusicRoute("/music/?tab=tracks", {
      failFirstNextTracksPage: true,
    });

    // The first page is short, so the list asks for the next one at once.
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn’t load more tracks.",
    );
    expect(screen.getByRole("list", { name: "Tracks" })).toBeInTheDocument();
    expect(screen.getByText("Alabaster")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByText("Cascade")).toBeInTheDocument();
    expect(screen.getByText("Alabaster")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  // The list holds only the pages it has loaded. A row used to queue just
  // those, so playback stopped where the list stopped loading; it now names
  // the place they end and the queue goes on from there, as Play all does.
  it("starts a row's queue on the loaded tracks and says where they end", async () => {
    const user = userEvent.setup();
    await renderMusicRoute("/music/?tab=tracks", {
      failFirstNextTracksPage: true,
    });

    await user.click(
      await screen.findByRole("button", { name: "Play Borrowed Light" }),
    );

    const [tracks, options] = audioPlayerActionsMock.playTracks.mock.calls[0];
    expect(tracks.map((queued: { id: number }) => queued.id)).toEqual([1, 2]);
    expect(options).toEqual({ startTrackId: 2, libraryCursor: "after-2" });
  });

  // The place the first page ended would queue the second page again.
  it("tells a row's queue where the newest page ends", async () => {
    const user = userEvent.setup();
    await renderMusicRoute("/music/?tab=tracks", { failFirstNextTracksPage: true });
    await user.click(await screen.findByRole("button", { name: "Try again" }));

    await user.click(await screen.findByRole("button", { name: "Play Cascade" }));

    const [tracks, options] = audioPlayerActionsMock.playTracks.mock.calls[0];
    expect(tracks.map((queued: { id: number }) => queued.id)).toEqual([1, 2, 3]);
    expect(options).toEqual({ startTrackId: 3, libraryCursor: undefined });
  });

  const setSizes = () =>
    screen
      .getAllByRole("listitem")
      .filter(row => row.hasAttribute("aria-setsize"))
      .map(row => row.getAttribute("aria-setsize"));

  // The library shrank while the list loaded: the rows already listed stay,
  // and the newest count alone would put a row past the end of its own set.
  // It grew above the last page: the new tracks are not in the list, and the
  // newest count would promise rows after its end.
  it.each([
    ["shrank", 2],
    ["grew", 5],
  ])("counts the rows at the end of the list when the library %s", async (_how, total) => {
    const user = userEvent.setup();
    await renderMusicRoute("/music/?tab=tracks", {
      failFirstNextTracksPage: true,
      nextTracksPageTotal: total,
    });
    await user.click(await screen.findByRole("button", { name: "Try again" }));
    await screen.findByRole("button", { name: "Play Cascade" });

    expect(setSizes()).toEqual(["3", "3", "3"]);
  });

  it.each([
    ["the library's count", 9, "9"],
    ["never fewer than the rows it lists", 1, "2"],
  ])("counts %s while more pages follow", async (_what, total, size) => {
    await renderMusicRoute("/music/?tab=tracks", {
      failFirstNextTracksPage: true,
      firstTracksPageTotal: total,
    });
    await screen.findByRole("button", { name: "Try again" });

    expect(setSizes()).toEqual([size, size]);
  });

  describe("a refresh that fails while the rows are on screen", () => {
    const refreshTracks = (queryClient: QueryClient) =>
      queryClient.invalidateQueries({ queryKey: [TRACKS_INFINITE_KEY] });

    async function openThenFailRefresh(options: MockMusicFetchOptions = {}) {
      const firstPage = { answer: undefined as (() => unknown) | undefined };
      const { queryClient } = await renderMusicRoute("/music/?tab=tracks", {
        ...options,
        firstTracksPage: () => firstPage.answer?.(),
      });
      await screen.findByRole("tabpanel", { name: "Tracks" });
      firstPage.answer = () => jsonResponse(apiFailure("tracks query failed"), 503);
      await refreshTracks(queryClient);
      return { firstPage, queryClient };
    }

    it("keeps the rows and says so, and Try again brings them up to date", async () => {
      const user = userEvent.setup();
      const { firstPage } = await openThenFailRefresh();

      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t refresh tracks.");
      expect(screen.getByRole("button", { name: "Play Alabaster" })).toBeInTheDocument();

      firstPage.answer = () => lastTracksPage([track(2, "Borrowed Light")]);
      await user.click(screen.getByRole("button", { name: "Try again" }));

      await waitFor(() =>
        expect(screen.queryByRole("button", { name: "Play Alabaster" })).not.toBeInTheDocument(),
      );
      expect(screen.getByRole("button", { name: "Play Borrowed Light" })).toBeInTheDocument();
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      // The button went with the message.
      expect(screen.getByRole("tabpanel", { name: "Tracks" })).toHaveFocus();
    });

    it("leaves focus alone when the message goes away without it", async () => {
      const { firstPage, queryClient } = await openThenFailRefresh();
      await screen.findByRole("alert");
      expect(document.body).toHaveFocus();

      firstPage.answer = undefined;
      await refreshTracks(queryClient);

      await waitFor(() => expect(screen.queryByRole("alert")).not.toBeInTheDocument());
      expect(document.body).toHaveFocus();
    });

    it("says so above the empty state of a library that had no tracks", async () => {
      await openThenFailRefresh({ emptyTracks: true });

      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t refresh tracks.");
      expect(screen.getByText("No tracks found in your library.")).toBeInTheDocument();
    });

    it("does not call a refresh failed that follows a failed page", async () => {
      const firstPage = { answer: undefined as (() => unknown) | undefined };
      const { queryClient } = await renderMusicRoute("/music/?tab=tracks", {
        failFirstNextTracksPage: true,
        firstTracksPage: () => firstPage.answer?.(),
      });
      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load more tracks.");

      const { promise: held, resolve: release } = deferred<void>();
      firstPage.answer = () => held;
      const refreshed = refreshTracks(queryClient);

      await waitFor(() => expect(screen.queryByText("Couldn’t load more tracks.")).toBeNull());
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      release();
      await refreshed;
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });
  });

  it("labels the virtualized track list and track action menus", async () => {
    await renderMusicRoute("/music/?tab=tracks");

    const tracksList = await screen.findByRole("list", { name: "Tracks" });

    expect(tracksList).toBeInTheDocument();
    // The A–Z marks stay visible but presentational: a list may only own
    // list items, and the rows carry their position themselves.
    expect(within(tracksList).getByText("A")).toHaveAttribute("aria-hidden", "true");
    expect(within(tracksList).getByText("B")).toHaveAttribute("aria-hidden", "true");
    expect(
      screen.queryByRole("heading", { name: /Tracks starting with/ }),
    ).not.toBeInTheDocument();
    expect(tracksList.querySelectorAll("h1, h2, h3, h4, [role='heading']")).toHaveLength(0);
    const rows = within(tracksList).getAllByRole("listitem");
    expect(rows.length).toBeGreaterThan(0);
    // The first row of each letter announces the section the hidden mark
    // stands for; the rows after it do not repeat it.
    const firstA = rows.find(row => within(row).queryByText("Alabaster"));
    const firstB = rows.find(row => within(row).queryByText("Borrowed Light"));
    expect(firstA).toHaveTextContent("A section");
    expect(firstB).toHaveTextContent("B section");
    expect(within(firstA!).getByText("A section")).toHaveClass("sr-only");
    const secondRows = rows.filter(row => row !== firstA && row !== firstB);
    for (const row of secondRows) {
      expect(row).not.toHaveTextContent(/[A-Z#] section/);
    }
    expect(
      screen.getByRole("button", { name: "More actions for Alabaster" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "More actions for Borrowed Light" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Play all tracks" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Shuffle all tracks" })).toBeEnabled();

    // The row like buttons are named from /api/music/tracks/liked-ids (track 2).
    expect(
      await screen.findByRole("button", { name: "Remove Borrowed Light from liked" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Add Alabaster to liked" }),
    ).toBeInTheDocument();

    const trackRows = within(tracksList).getAllByRole("listitem");

    expect(trackRows).toHaveLength(2);
    expect(trackRows[0]).toHaveAttribute("aria-posinset", "1");
    expect(trackRows[0]).toHaveAttribute("aria-setsize", "2");
    expect(trackRows[1]).toHaveAttribute("aria-posinset", "2");
    expect(trackRows[1]).toHaveAttribute("aria-setsize", "2");
  });

  // A disabled media control drops out of iOS VoiceOver's focus order, so
  // the pending buttons stay focusable and guard against a second start.
  it.each([
    ["Play all tracks", "startPlayAllPlayback"],
    ["Shuffle all tracks", "startShufflePlayback"],
  ] as const)(
    "keeps %s focusable but inert while playback starts",
    async (name, action) => {
      const user = userEvent.setup();
      let finishStart!: () => void;
      audioPlayerActionsMock[action].mockImplementationOnce(
        () =>
          new Promise<void>(resolve => {
            finishStart = resolve;
          }),
      );

      await renderMusicRoute("/music/?tab=tracks");
      const button = await screen.findByRole("button", { name });

      await user.click(button);
      expect(button).toHaveAttribute("aria-disabled", "true");
      expect(button).toBeEnabled();

      await user.click(button);
      expect(audioPlayerActionsMock[action]).toHaveBeenCalledTimes(1);

      finishStart();
      await waitFor(() => {
        expect(button).toHaveAttribute("aria-disabled", "false");
      });
    },
  );
});

describe("music route playlists tab", () => {
  it("lists playlists with the owner badge and the toolbar actions", async () => {
    await renderMusicRoute("/music/?tab=playlists");

    const owned = await screen.findByRole("link", {
      name: "Morning Rotation, 3 tracks, 9m 0s",
    });
    const shared = screen.getByRole("link", {
      name: "Shared Discoveries, By Riley, 2 tracks, 7m 0s",
    });
    expect(screen.getByText("2 playlists")).toBeInTheDocument();

    // Only the caller's own playlists carry the Owner badge.
    expect(within(owned.closest("article")!).getByText("Owner")).toBeInTheDocument();
    expect(within(shared.closest("article")!).queryByText("Owner")).not.toBeInTheDocument();

    expect(
      screen.getByRole("button", { name: "View liked tracks" }),
    ).toHaveTextContent("Liked tracks");
    expect(
      screen.getByRole("button", { name: "Create new playlist" }),
    ).toHaveTextContent("New playlist");
  });

  it("moves focus to Back on entering liked tracks and back to Liked on leaving", async () => {
    const user = userEvent.setup();
    await renderMusicRoute("/music/?tab=playlists");

    await user.click(
      await screen.findByRole("button", { name: "View liked tracks" }),
    );
    const back = await screen.findByRole("button", { name: "Back to playlists" });
    await waitFor(() => expect(back).toHaveFocus());

    await user.click(back);
    const liked = await screen.findByRole("button", { name: "View liked tracks" });
    await waitFor(() => expect(liked).toHaveFocus());
  });

  it("renders the minimal empty state with the toolbar as the only call to action", async () => {
    await renderMusicRoute("/music/?tab=playlists", { emptyPlaylists: true });

    expect(
      await screen.findByText("No playlists yet. Use New playlist to group tracks."),
    ).toBeInTheDocument();
    expect(screen.getByText("0 playlists")).toBeInTheDocument();

    // One "New playlist" action: the toolbar button, not a second CTA in the
    // empty state (design-system §3.4).
    expect(screen.getAllByRole("button", { name: /playlist/i })).toHaveLength(1);
    expect(
      screen.queryByRole("button", { name: /create your first playlist/i }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "No playlists yet" }),
    ).not.toBeInTheDocument();

    await waitFor(() => {
      const statusRegions = screen.getAllByRole("status");
      expect(
        statusRegions.some(region => region.textContent === "No playlists yet"),
      ).toBe(true);
    });
  });

  it("renders the minimal empty state for liked tracks", async () => {
    await renderMusicRoute("/music/?tab=playlists&playlistsView=liked", {
      emptyLikedTracks: true,
    });

    expect(
      await screen.findByText(
        "No liked tracks yet. Tap the heart on any track to add it here.",
      ),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "No liked tracks yet" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Back to playlists" })).toBeInTheDocument();
  });

  it("shows a playlists failure instead of the empty state and recovers on retry", async () => {
    const user = userEvent.setup();

    await renderMusicRoute("/music/?tab=playlists", {
      failFirstPlaylistsRequest: true,
    });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Playlists are temporarily unavailable.",
    );
    expect(
      screen.queryByText("No playlists yet. Use New playlist to group tracks."),
    ).not.toBeInTheDocument();
    // The toolbar stays usable without a list; only the count waits for one.
    expect(screen.getByRole("button", { name: "View liked tracks" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Create new playlist" })).toBeInTheDocument();
    expect(screen.queryByText(/\d+ playlists?$/)).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(
      await screen.findByRole("link", { name: "Morning Rotation, 3 tracks, 9m 0s" }),
    ).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows a liked tracks failure under the header and recovers on retry", async () => {
    const user = userEvent.setup();

    await renderMusicRoute("/music/?tab=playlists&playlistsView=liked", {
      failFirstLikedTracksRequest: true,
    });

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Liked tracks are temporarily unavailable.",
    );
    expect(
      screen.queryByText(
        "No liked tracks yet. Tap the heart on any track to add it here.",
      ),
    ).not.toBeInTheDocument();
    expect(screen.queryByText("0 tracks")).not.toBeInTheDocument();
    // The header stays, so the user can still leave the failed view.
    expect(screen.getByRole("button", { name: "Back to playlists" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByText("Borrowed Light")).toBeInTheDocument();
    expect(screen.getByText("1 track")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});

describe("music route tracks tab empty state", () => {
  it("renders and announces the empty tracks state", async () => {
    await renderMusicRoute("/music/?tab=tracks", { emptyTracks: true });

    expect(
      await screen.findByText("No tracks found in your library."),
    ).toBeInTheDocument();

    await waitFor(() => {
      const statusRegions = screen.getAllByRole("status");
      expect(
        statusRegions.some(region => region.textContent === "No tracks found"),
      ).toBe(true);
    });
  });
});
