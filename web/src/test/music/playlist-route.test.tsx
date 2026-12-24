import { onlineManager, type QueryClient } from "@tanstack/react-query";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { PLAYLIST_TRACKS_KEY, PLAYLIST_TRACKS_PAGE_SIZE } from "@/lib/constants";
import { playlistDetailsQueryOpts, playlistTracksInfiniteQueryOpts } from "@/lib/query-opts";
import { showActionFailed, showRemoved } from "@/lib/toast-helpers";
import type { components } from "@/types/openapi.gen";
import { apiFailure, deferred, jsonResponse, requestURL, stubApi, type StubApiRoute } from "../helpers/api";
import { audioPlayerActionsMock } from "../helpers/audio-player";
import { layOutTrackRows, pressKey } from "../helpers/drag";
import { nullableInt64, nullableString, userSummary } from "../helpers/fixtures";
import {
  musicianDetailsResponse,
  playlist,
  playlistDetail,
  playlistTrack,
} from "../helpers/music";
import { goOffline } from "../helpers/offline";
import { createTestQueryClient } from "../helpers/render";
import { readDocumentHead, renderRoute } from "../helpers/render-route";

vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));
vi.mock("@/hooks/useAudioPlayerNowPlaying", () => import("../helpers/audio-player"));

const showActionFailedMock = vi.mocked(showActionFailed);
const showRemovedMock = vi.mocked(showRemoved);

vi.mock("@/lib/toast-helpers", async importOriginal => ({
  ...(await importOriginal<typeof import("@/lib/toast-helpers")>()),
  showActionFailed: vi.fn(),
  showRemoved: vi.fn(),
}));

const TRACKS_PAGE_URL = (offset: number) =>
  `/api/music/playlists/21/tracks?limit=${PLAYLIST_TRACKS_PAGE_SIZE}&offset=${offset}`;

type Schema = components["schemas"];

type MockPlaylist = {
  detail: Schema["MusicPlaylistDetailData"];
  tracks: Schema["PlaylistTrack"][];
};

function roadTrip(
  fields: Partial<Schema["MusicPlaylistDetailData"]> = {},
  tracks = [
    playlistTrack({ id: 1, title: "Alabaster", position: 1, duration: 180 }),
    playlistTrack({ id: 2, title: "Borrowed Light", position: 2, duration: 240 }),
  ],
): MockPlaylist {
  return {
    detail: playlistDetail({
      playlist: playlist({
        id: 21,
        name: "Road Trip",
        description: nullableString("Songs for the long way round."),
      }),
      track_count: tracks.length,
      duration: tracks.reduce((sum, track) => sum + track.duration, 0),
      ...fields,
    }),
    tracks,
  };
}

/** The whole playlist as one page of tracks. */
function tracksPage(mock: MockPlaylist) {
  return {
    tracks: mock.tracks,
    total: mock.tracks.length,
    has_more: false,
    next_offset: mock.tracks.length,
  };
}

/** `routes` take precedence: a page URL with its query beats the default. */
function mockPlaylistFetch(
  mock: MockPlaylist,
  routes: Record<string, StubApiRoute> = {},
) {
  return stubApi({
    "DELETE /api/music/playlists/21": () =>
      jsonResponse({ error: false, message: "Playlist deleted successfully" }),
    "GET /api/music/playlists/21": () => mock.detail,
    "/api/music/playlists/21/tracks": () => tracksPage(mock),
    "/api/music/tracks/liked-ids": { liked_track_ids: [] },
    ...routes,
  });
}

describe("music playlist route", () => {
  it("renders the header, the owner actions and the tracks", async () => {
    mockPlaylistFetch(roadTrip());

    await renderRoute("/music/playlist/21");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Road Trip" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Songs for the long way round.")).toBeInTheDocument();

    const stats = screen.getByRole("list", { name: "Playlist statistics" });
    expect(within(stats).getByText("2 tracks")).toBeInTheDocument();
    expect(within(stats).getByText("Owner")).toBeInTheDocument();
    expect(within(stats).queryByText(/^By /)).not.toBeInTheDocument();

    expect(screen.getByRole("button", { name: "Play all 2 tracks" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Edit playlist" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete playlist" })).toBeInTheDocument();

    expect(await screen.findByText("Alabaster")).toBeInTheDocument();
    expect(screen.getByText("Borrowed Light")).toBeInTheDocument();

    await waitFor(() => {
      expect(readDocumentHead().title).toBe("Road Trip - Igloo");
    });
  });

  const cover = (name: string) => `/api/static/albums/${name}.jpg`;

  it.each([
    {
      case: "draws a collage of four album covers when the playlist has no cover",
      fields: { artwork: ["a", "b", "c", "d", "e"].map(cover) },
      cells: ["a", "b", "c", "d"].map(cover),
    },
    {
      case: "shows the first album cover alone when fewer than four have one",
      fields: { artwork: ["a", "b"].map(cover) },
      cells: [cover("a")],
    },
    {
      case: "shows the playlist's own cover over its tracks' artwork",
      fields: {
        playlist: playlist({
          id: 21,
          name: "Road Trip",
          cover_image: nullableString(cover("own")),
        }),
        artwork: ["a", "b", "c", "d"].map(cover),
      },
      cells: [cover("own")],
    },
  ])("$case", async ({ fields, cells }) => {
    mockPlaylistFetch(roadTrip(fields));

    await renderRoute("/music/playlist/21");

    const art = await screen.findByRole("img", { name: "Playlist cover for Road Trip" });
    const sources = (
      art.tagName === "IMG" ? [art] : Array.from(art.querySelectorAll("img"))
    ).map(image => image.getAttribute("src"));
    expect(sources).toEqual(cells);
  });

  it("shows the placeholder when neither the playlist nor its tracks have artwork", async () => {
    mockPlaylistFetch(roadTrip());

    await renderRoute("/music/playlist/21");

    expect(
      await screen.findByRole("img", { name: "No cover available" }),
    ).toBeInTheDocument();
  });

  it("names the owner instead of Edit and Delete for a viewer who does not own the playlist", async () => {
    mockPlaylistFetch(
      roadTrip({
        is_owner: false,
        can_edit: false,
        owner: userSummary({ id: 2, name: "Riley" }),
      }),
    );

    await renderRoute("/music/playlist/21");

    expect(
      await screen.findByRole("heading", { level: 1, name: "Road Trip" }),
    ).toBeInTheDocument();
    expect(await screen.findByText("Alabaster")).toBeInTheDocument();
    const stats = screen.getByRole("list", { name: "Playlist statistics" });
    expect(within(stats).getByText("By Riley")).toBeInTheDocument();
    expect(screen.queryByText("Owner")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit playlist" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete playlist" })).not.toBeInTheDocument();
  });

  it("deletes the playlist after confirming and returns to the playlists tab", async () => {
    // Deleting returns to the music page's Playlists tab, which loads these.
    const fetchMock = mockPlaylistFetch(roadTrip(), {
      "/api/music/stats": { total_albums: 1, total_tracks: 2, total_musicians: 1 },
      "/api/music/playlists": { playlists: [] },
      "/api/spotify/status": { available: false },
      "/api/music/album-search/status": { available: false },
    });
    const user = userEvent.setup();

    const { router, queryClient } = await renderRoute("/music/playlist/21");

    await user.click(await screen.findByRole("button", { name: "Delete playlist" }));

    const confirm = await screen.findByRole("alertdialog", { name: "Delete playlist" });
    expect(confirm).toHaveTextContent("Are you sure you want to delete “Road Trip”?");
    await user.click(within(confirm).getByRole("button", { name: "Delete" }));

    await waitFor(() => {
      expect(router.state.location.pathname).toBe("/music");
    });
    expect(router.state.location.search).toMatchObject({ tab: "playlists" });
    expect(
      fetchMock.mock.calls.some(
        ([input, init]) =>
          requestURL(input) === "/api/music/playlists/21" &&
          (init)?.method === "DELETE",
      ),
    ).toBe(true);
    // Once its page is gone, nothing of the deleted playlist stays cached for
    // Back to render again.
    await waitFor(() => {
      expect(
        queryClient.getQueryData(playlistDetailsQueryOpts(21).queryKey),
      ).toBeUndefined();
    });
    expect(
      queryClient.getQueriesData({ queryKey: [PLAYLIST_TRACKS_KEY, 21] }),
    ).toEqual([]);
  });

  it("shows the empty copy and no Play pair for a playlist without tracks", async () => {
    mockPlaylistFetch(roadTrip({}, []));

    await renderRoute("/music/playlist/21");

    expect(
      await screen.findByText("No tracks in this playlist yet."),
    ).toBeInTheDocument();
    expect(screen.getByText("0 tracks")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Play all/ })).not.toBeInTheDocument();
  });

  it("offers Try again instead of the empty copy when the tracks fail to load", async () => {
    const user = userEvent.setup();
    const mock = roadTrip();
    // Failing until Try again: the loader's warm-up and the list's own
    // mount retry both see the failure.
    let failTracks = true;
    mockPlaylistFetch(mock, {
      [TRACKS_PAGE_URL(0)]: () =>
        failTracks
          ? jsonResponse({ error: true, message: "tracks query failed" }, 503)
          : tracksPage(mock),
    });

    await renderRoute("/music/playlist/21");

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn’t load this playlist’s tracks.",
    );
    expect(
      screen.queryByText("No tracks in this playlist yet."),
    ).not.toBeInTheDocument();

    failTracks = false;
    await user.click(screen.getByRole("button", { name: "Try again" }));

    expect(await screen.findByText("Alabaster")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("keeps loading while the tracks wait for the connection", async () => {
    const user = userEvent.setup();
    mockPlaylistFetch(roadTrip());
    const queryClient = createTestQueryClient();
    await queryClient.query(playlistDetailsQueryOpts(21));
    goOffline();
    await renderRoute("/music/playlist/21", { queryClient });

    expect(screen.getByLabelText("Loading")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Play all 2 tracks" }));
    expect(showActionFailedMock).toHaveBeenLastCalledWith(
      "play playlist",
      "The tracks are not loaded yet.",
    );

    act(() => onlineManager.setOnline(true));
    expect(await screen.findByText("Alabaster")).toBeInTheDocument();
    expect(screen.queryByLabelText("Loading")).toBeNull();
  });

  // A viewer's playlist renders through the virtual list, which mounts only a
  // window of rows; each still says where it sits in the whole playlist.
  it("gives the virtual list's rows their place in the whole playlist", async () => {
    const tracks = [
      playlistTrack({ id: 1, title: "Alabaster", position: 1, duration: 180 }),
      playlistTrack({ id: 2, title: "Borrowed Light", position: 2, duration: 240 }),
      playlistTrack({ id: 3, title: "Cinder", position: 3, duration: 200 }),
    ];
    const mock = roadTrip({ track_count: 40, is_owner: false, can_edit: false }, tracks);
    mockPlaylistFetch(mock, {
      [TRACKS_PAGE_URL(0)]: { tracks, total: 40, has_more: true, next_offset: 3 },
    });

    await renderRoute("/music/playlist/21");

    const list = await screen.findByRole("list", { name: "Playlist tracks" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows).toHaveLength(3);
    expect(rows.map((row) => row.getAttribute("aria-posinset"))).toEqual(["1", "2", "3"]);
    for (const row of rows) {
      expect(row).toHaveAttribute("aria-setsize", "40");
    }
    expect(within(rows[0]).getByText("Alabaster")).toBeInTheDocument();
  });

  it("stops loading the rest after a failed page and says how much was queued", async () => {
    const user = userEvent.setup();
    const mock = roadTrip({ track_count: 3 });
    mockPlaylistFetch(mock, {
      [TRACKS_PAGE_URL(0)]: { tracks: mock.tracks, total: 3, has_more: true, next_offset: 2 },
      [TRACKS_PAGE_URL(2)]: () =>
        jsonResponse({ error: true, message: "tracks query failed" }, 503),
    });

    await renderRoute("/music/playlist/21");
    expect(await screen.findByText("Alabaster")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Play all 3 tracks" }));

    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "play playlist",
        "Only 2 of 3 tracks could be loaded.",
      );
    });
    expect(screen.getByText("Alabaster")).toBeInTheDocument();
  });

  // The row's own track plays whatever the later pages do, so their failure
  // is not worded as a failed play.
  it("says the rest could not be loaded when a page fails after a row started", async () => {
    const user = userEvent.setup();
    audioPlayerActionsMock.playTracks.mockReturnValueOnce(7);
    const mock = roadTrip({ track_count: 3 });
    mockPlaylistFetch(mock, {
      [TRACKS_PAGE_URL(0)]: { tracks: mock.tracks, total: 3, has_more: true, next_offset: 2 },
      [TRACKS_PAGE_URL(2)]: () =>
        jsonResponse({ error: true, message: "tracks query failed" }, 503),
    });

    await renderRoute("/music/playlist/21");
    await user.click(await screen.findByRole("button", { name: "Play Alabaster" }));

    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "load the rest of the playlist",
        "Only 2 of 3 tracks could be loaded.",
      );
    });
  });

  describe("loading the rest of a playing playlist", () => {
    const pages = [
      [
        playlistTrack({ id: 1, title: "Alabaster", position: 1 }),
        playlistTrack({ id: 2, title: "Borrowed Light", position: 2 }),
      ],
      [playlistTrack({ id: 3, title: "Cinder", position: 3 })],
      [playlistTrack({ id: 4, title: "Driftwood", position: 4 })],
    ];
    const offsets = [0, 2, 3];

    afterEach(() => {
      audioPlayerActionsMock.isQueueLive.mockImplementation(() => true);
    });

    // Three pages. Every page after the first waits until it is released:
    // in jsdom every row counts as visible, so the list's own loader would
    // otherwise fetch the whole playlist before Play is pressed and leave the
    // button nothing to drain. release() frees them all, releasePage one.
    function mockPagedPlaylist() {
      const gates = new Map(
        offsets.slice(1).map((offset) => {
          let open = () => {};
          const opened = new Promise<void>((resolve) => {
            open = resolve;
          });
          return [offset, { open, opened }] as const;
        }),
      );
      const releasePage = (offset: number) => gates.get(offset)!.open();
      const release = () => gates.forEach((gate) => gate.open());
      const fetchMock = mockPlaylistFetch(
        roadTrip({ track_count: 4 }, pages.flat()),
        Object.fromEntries(
          offsets.map((offset, index) => {
            const last = index === offsets.length - 1;
            const page = () => ({
              tracks: pages[index],
              total: 4,
              has_more: !last,
              next_offset: last ? 4 : offsets[index + 1],
            });
            return [
              TRACKS_PAGE_URL(offset),
              () => (index === 0 ? page() : gates.get(offset)!.opened.then(page)),
            ];
          }),
        ),
      );
      const requested = (offset: number) =>
        fetchMock.mock.calls.some(([input]) => requestURL(input) === TRACKS_PAGE_URL(offset));
      return { release, releasePage, requested };
    }

    const startPlayAll = async () => {
      const user = userEvent.setup();
      const view = await renderRoute("/music/playlist/21");
      expect(await screen.findByText("Alabaster")).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Play all 4 tracks" }));
      return view;
    };

    // The control for the test below: every page is queued while the queue
    // they are for is still the one playing.
    it("queues every page while the queue is still playing", async () => {
      audioPlayerActionsMock.playTracks.mockReturnValueOnce(7);
      const { release } = mockPagedPlaylist();

      await startPlayAll();
      release();

      await waitFor(() => {
        expect(audioPlayerActionsMock.extendQueue).toHaveBeenCalledTimes(1);
      });
      const [queued, queueId] = audioPlayerActionsMock.extendQueue.mock.calls[0];
      expect(queued.map((track) => track.id)).toEqual([1, 2, 3, 4]);
      expect(queueId).toBe(7);
      expect(showActionFailedMock).not.toHaveBeenCalled();
    });

    // A row used to queue only the pages the list had loaded, so a long
    // playlist stopped there while Play All on the same page played it all.
    it("queues every page after a row starts the playlist", async () => {
      audioPlayerActionsMock.playTracks.mockReturnValueOnce(7);
      const { release } = mockPagedPlaylist();
      const user = userEvent.setup();
      await renderRoute("/music/playlist/21");

      await user.click(
        await screen.findByRole("button", { name: "Play Borrowed Light" }),
      );

      const [started, startOptions] = audioPlayerActionsMock.playTracks.mock.calls[0];
      expect(started.map((track) => track.id)).toEqual([1, 2]);
      expect(startOptions).toEqual({ startTrackId: 2 });

      release();

      await waitFor(() => {
        expect(audioPlayerActionsMock.extendQueue).toHaveBeenCalledTimes(1);
      });
      const [queued, queueId, extendOptions] =
        audioPlayerActionsMock.extendQueue.mock.calls[0];
      expect(queued.map((track) => track.id)).toEqual([1, 2, 3, 4]);
      expect(queueId).toBe(7);
      // The rows play in the playlist's order.
      expect(extendOptions).toEqual({ reshuffleTail: false });
      expect(showActionFailedMock).not.toHaveBeenCalled();
    });

    // The click on the playing row pauses it; no queue started to extend.
    it("queues nothing more when the row only toggles the playing track", async () => {
      audioPlayerActionsMock.playTracks.mockReturnValueOnce(null);
      const { release } = mockPagedPlaylist();
      const user = userEvent.setup();
      await renderRoute("/music/playlist/21");

      await user.click(
        await screen.findByRole("button", { name: "Play Borrowed Light" }),
      );
      release();
      // The list's own loader brings the last page in either way.
      expect(await screen.findByText("Driftwood")).toBeInTheDocument();

      expect(audioPlayerActionsMock.extendQueue).not.toHaveBeenCalled();
    });

    // Replacing the queue (another start, Stop, or a sign-out, which stops the
    // player) leaves nothing to load the rest for: the drain ends at the next
    // page, adds nothing, and says nothing about a shortfall.
    it("stops at the next page once the queue has been replaced", async () => {
      let live = true;
      audioPlayerActionsMock.playTracks.mockReturnValueOnce(7);
      audioPlayerActionsMock.isQueueLive.mockImplementation(
        (queueId) => live && queueId === 7,
      );
      const { release } = mockPagedPlaylist();

      await startPlayAll();
      const playAll = screen.getByRole("button", { name: "Play all 4 tracks" });
      expect(within(playAll).getByRole("status")).toBeInTheDocument();
      live = false;
      release();

      // The button stops spinning once the drain is over.
      await waitFor(() => {
        expect(within(playAll).queryByRole("status")).toBeNull();
      });
      expect(audioPlayerActionsMock.extendQueue).not.toHaveBeenCalled();
      expect(showActionFailedMock).not.toHaveBeenCalled();
      expect(audioPlayerActionsMock.isQueueLive).toHaveBeenCalledWith(7);
    });

    // The queue outlives the page: a reader who presses Play all and walks
    // away still gets the whole playlist, and no failure toast for a page that
    // was only cancelled because the page's own query observer went away.
    // Left while page 3 is in flight: a cancelled page inside the loop adds
    // no page, which is what used to end the drain short.
    it("keeps loading the rest after the reader leaves the page", async () => {
      audioPlayerActionsMock.playTracks.mockReturnValueOnce(7);
      const { releasePage, requested } = mockPagedPlaylist();

      const { unmount } = await startPlayAll();
      releasePage(2);
      await waitFor(() => expect(requested(3)).toBe(true));
      unmount();
      releasePage(3);

      await waitFor(() => {
        expect(audioPlayerActionsMock.extendQueue).toHaveBeenCalledTimes(1);
      });
      const [queued] = audioPlayerActionsMock.extendQueue.mock.calls[0];
      expect(queued.map((track) => track.id)).toEqual([1, 2, 3, 4]);
      expect(showActionFailedMock).not.toHaveBeenCalled();
    });

    // An edit while the rest loads (here a removal) refetches the tracks,
    // which cancels the page in flight. The drain waits for that refetch and
    // asks for the page again: the whole playlist is queued, and no shortfall
    // toast is shown for a load that never failed. Edited while page 3 is in
    // flight, inside the loop: the refetch hands back the two pages it
    // reloaded, which used to read as a round that added no page.
    it("keeps loading the rest when an edit refetches the tracks", async () => {
      audioPlayerActionsMock.playTracks.mockReturnValueOnce(7);
      const { releasePage, requested } = mockPagedPlaylist();

      const { queryClient } = await startPlayAll();
      releasePage(2);
      await waitFor(() => expect(requested(3)).toBe(true));
      // What a removal's or a reorder's onSuccess does.
      await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });
      releasePage(3);

      await waitFor(() => {
        expect(audioPlayerActionsMock.extendQueue).toHaveBeenCalledTimes(1);
      });
      const [queued] = audioPlayerActionsMock.extendQueue.mock.calls[0];
      expect(queued.map((track) => track.id)).toEqual([1, 2, 3, 4]);
      expect(showActionFailedMock).not.toHaveBeenCalled();
    });

    // Unmounted so only the drain asks for pages: on a mounted page the list's
    // own loader fetches every visible page too, which would hide whether the
    // drain stopped.
    it("asks for no page after the one in flight once the queue is replaced", async () => {
      let live = true;
      audioPlayerActionsMock.playTracks.mockReturnValueOnce(7);
      audioPlayerActionsMock.isQueueLive.mockImplementation(
        (queueId) => live && queueId === 7,
      );
      const { release, requested } = mockPagedPlaylist();

      const { unmount } = await startPlayAll();
      unmount();
      live = false;
      release();

      // Asked once between pages, which ends the drain, and once after it.
      await waitFor(() => {
        expect(audioPlayerActionsMock.isQueueLive).toHaveBeenCalledTimes(2);
      });
      expect(requested(3)).toBe(false);
      expect(audioPlayerActionsMock.extendQueue).not.toHaveBeenCalled();
      expect(showActionFailedMock).not.toHaveBeenCalled();
    });
  });

  describe("an edit made elsewhere while the pages load", () => {
    const TITLES = ["Alabaster", "Borrowed Light", "Cinder", "Driftwood", "Ember", "Fathom"];
    const PAGE_ROWS = 2;

    type Edit = (ids: number[], options?: { keepUpdatedAt: boolean }) => void;

    // Two tracks a page, out of a list `beforePage` can edit just before a page
    // is read. Later pages wait for release(), or the list's own loader would
    // read them all before Play is pressed.
    function mockEditedPlaylist(
      beforePage: (offset: number, edit: Edit) => Promise<Response> | void,
      routes: Record<string, StubApiRoute> = {},
    ) {
      let ids = TITLES.map((_, index) => index + 1);
      let revision = 0;
      let release = () => {};
      const released = new Promise<void>(resolve => {
        release = resolve;
      });
      const offsets: number[] = [];
      const mock = roadTrip(
        {},
        TITLES.map((title, index) => playlistTrack({ id: index + 1, title, position: index })),
      );
      mockPlaylistFetch(mock, {
        "/api/music/playlists/21/tracks": async ({ search }) => {
          const offset = Number(search.get("offset"));
          offsets.push(offset);
          if (offset > 0) await released;
          const reply = beforePage(offset, (next, options) => {
            ids = next;
            if (!options?.keepUpdatedAt) revision += 1;
          });
          if (reply) return reply;

          const rows = ids.slice(offset, offset + PAGE_ROWS);
          return {
            tracks: rows.map(id => mock.tracks[id - 1]),
            total: ids.length,
            updated_at: `2026-12-23 10:00:00.00${revision}`,
            has_more: offset + rows.length < ids.length,
            next_offset: offset + rows.length,
          };
        },
        ...routes,
      });
      return { offsets, release };
    }

    const editOnce = (at: number, ids: number[], options?: { keepUpdatedAt: boolean }) => {
      let edited = false;
      return (offset: number, edit: Edit) => {
        if (offset !== at || edited) return;
        edited = true;
        edit(ids, options);
      };
    };

    const startPlayAll = async () => {
      const user = userEvent.setup();
      audioPlayerActionsMock.playTracks.mockReturnValueOnce(7);
      const view = await renderRoute("/music/playlist/21");
      expect(await screen.findByText("Alabaster")).toBeInTheDocument();
      await user.click(screen.getByRole("button", { name: "Play all 6 tracks" }));
      return view;
    };

    const queuedIds = async () => {
      await waitFor(() => {
        expect(audioPlayerActionsMock.extendQueue).toHaveBeenCalledTimes(1);
      });
      return audioPlayerActionsMock.extendQueue.mock.calls[0][0].map(track => track.id);
    };

    const expectListed = (ids: number[]) =>
      waitFor(() => {
        const rows = screen.getAllByText(new RegExp(`^(${TITLES.join("|")})$`));
        expect(rows.map(row => row.textContent)).toEqual(ids.map(id => TITLES[id - 1]));
      });

    it.each([
      { edit: "a removal", ids: [2, 3, 4, 5, 6] },
      { edit: "a reorder", ids: [6, 1, 4, 3, 2, 5] },
      // The scanner drops a deleted file's track without touching the playlist.
      {
        edit: "a track deleted from the library",
        ids: [1, 3, 4, 5, 6],
        options: { keepUpdatedAt: true },
      },
    ])("lists and queues the whole playlist once, in its new order, after $edit", async ({
      ids,
      options,
    }) => {
      const { offsets, release } = mockEditedPlaylist(editOnce(4, ids, options));

      await startPlayAll();
      release();

      expect(await queuedIds()).toEqual(ids);
      await expectListed(ids);
      // The page that met the edit, then every row again from the start.
      expect(offsets).toEqual([0, 2, 4, 0, 2, 4]);
      expect(showActionFailedMock).not.toHaveBeenCalled();
    });

    it("queues the edited playlist after the reader leaves the page", async () => {
      const ids = [6, 1, 4, 3, 2, 5];
      const { release } = mockEditedPlaylist(editOnce(4, ids));

      const { unmount } = await startPlayAll();
      unmount();
      release();

      expect(await queuedIds()).toEqual(ids);
      expect(showActionFailedMock).not.toHaveBeenCalled();
    });

    // More pages follow, so the list is still the virtual one.
    it("removes the track whose menu is open when the rows move under it", async () => {
      const user = userEvent.setup();
      const removed: string[] = [];
      const move = editOnce(2, [6, 1, 2, 3, 4, 5]);
      const { release } = mockEditedPlaylist(
        (offset, edit) => {
          move(offset, edit);
          if (offset === 4) return new Promise<Response>(() => {});
        },
        {
          "DELETE /api/music/playlists/21/tracks/2": ({ path }) => {
            removed.push(path);
            return jsonResponse({ error: false, message: "Track removed" });
          },
        },
      );

      await renderRoute("/music/playlist/21");
      await user.click(
        await screen.findByRole("button", { name: "More actions for Borrowed Light" }),
      );
      const remove = await screen.findByRole("menuitem", { name: /Remove from Playlist/ });
      release();
      await waitFor(() => expect(screen.getByText("Fathom")).toBeInTheDocument());
      await user.click(remove);

      await waitFor(() => {
        expect(removed).toEqual(["/api/music/playlists/21/tracks/2"]);
      });
    });

    it("counts each loaded track once when a page fails after an edit", async () => {
      // Alabaster moves from the first page to the second.
      const move = editOnce(2, [2, 3, 1, 4, 5, 6]);
      const { release } = mockEditedPlaylist((offset, edit) => {
        move(offset, edit);
        if (offset === 4) return jsonResponse(apiFailure("tracks query failed"), 503);
      });

      await startPlayAll();
      release();

      expect(await queuedIds()).toEqual([2, 3, 1, 4]);
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "play playlist",
        "Only 4 of 6 tracks could be loaded.",
      );
    });

    it("reads the list again when an edit lands while it is refetched", async () => {
      let refetching = false;
      const ids = [2, 3, 4, 5, 6];
      const removal = editOnce(2, ids);
      const { offsets, release } = mockEditedPlaylist((offset, edit) => {
        if (refetching) removal(offset, edit);
      });
      release();
      const { queryClient } = await renderRoute("/music/playlist/21");
      await expectListed([1, 2, 3, 4, 5, 6]);
      offsets.length = 0;
      refetching = true;

      await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });

      await expectListed(ids);
      expect(offsets).toEqual([0, 2, 0, 2, 4]);
    });

    it("starts over again when a second edit lands while it starts over", async () => {
      const orders = [[2, 1, 3, 4, 5, 6], [6, 1, 4, 3, 2, 5]];
      const ids = orders[1];
      const { offsets, release } = mockEditedPlaylist((offset, edit) => {
        const next = offset === 2 ? orders.shift() : undefined;
        if (next) edit(next);
      });

      const { queryClient } = await startPlayAll();
      release();

      expect(await queuedIds()).toEqual(ids);
      await expectListed(ids);
      expect(offsets).toEqual([0, 2, 0, 2, 0, 2, 4]);

      const { queryKey, select } = playlistTracksInfiniteQueryOpts(21);
      const cached = queryClient.getQueryData<Parameters<NonNullable<typeof select>>[0]>(queryKey)!;
      const current = select!(cached);
      expect(cached.pages.length).toBeGreaterThan(current.pages.length);
      expect(current.pageParams).toHaveLength(current.pages.length);
    });

    it("gives up while the edits keep coming, and loads the rest on Try again", async () => {
      const user = userEvent.setup();
      let editing = true;
      const { offsets, release } = mockEditedPlaylist((offset, edit) => {
        if (editing && offset > 0) edit([1, 2, 3, 4, 5, 6]);
      });
      release();

      await renderRoute("/music/playlist/21");

      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load more tracks.");
      // The first read and nine restarts.
      expect(offsets).toEqual(Array.from({ length: 10 }, () => [0, 2]).flat());
      await expectListed([1, 2]);

      editing = false;
      await user.click(screen.getByRole("button", { name: "Try again" }));
      await expectListed([1, 2, 3, 4, 5, 6]);
    });
  });

  describe("a page left open while the playlist changes", () => {
    const TITLES = ["Alabaster", "Borrowed Light", "Cinder", "Driftwood"];
    const LONG_TITLE = "Embers";
    const PAGE_ROWS = 2;
    const DETAILS = "details";

    // Two tracks a page. `reads` logs each answer: a page's offset, or DETAILS.
    function mockChangingPlaylist() {
      const all = [...TITLES, LONG_TITLE].map((title, index) =>
        playlistTrack({
          id: index + 1,
          title,
          position: index,
          duration: title === LONG_TITLE ? 180_000 : 60_000,
        }),
      );
      const server = {
        name: "Road Trip",
        ids: [1, 2, 3, 4],
        updatedAt: "2026-12-23 10:00:00.000",
        failTracks: false,
        headerCount: undefined as number | undefined,
        beforeHeader: undefined as (() => Promise<void>) | undefined,
        beforeRemoval: undefined as (() => Promise<void>) | undefined,
        canEdit: true,
        beforePage: undefined as ((offset: number) => Promise<void> | undefined) | undefined,
        /** Holds an answer the server has already read. */
        delayPage: undefined as ((offset: number) => Promise<void> | undefined) | undefined,
      };
      const reads: (number | typeof DETAILS)[] = [];
      mockPlaylistFetch(roadTrip({}, all), {
        "GET /api/music/playlists/21": async () => {
          await server.beforeHeader?.();
          reads.push(DETAILS);
          return playlistDetail({
            playlist: playlist({ id: 21, name: server.name, updated_at: server.updatedAt }),
            track_count: server.headerCount ?? server.ids.length,
            duration: server.ids.reduce((sum, id) => sum + all[id - 1].duration, 0),
            is_owner: server.canEdit,
            can_edit: server.canEdit,
          });
        },
        "DELETE /api/music/playlists/21/tracks/2": async () => {
          await server.beforeRemoval?.();
          Object.assign(server, removal);
          return jsonResponse({ error: false, message: "Track removed" });
        },
        "/api/music/playlists/21/tracks": async ({ search }) => {
          const offset = Number(search.get("offset"));
          await server.beforePage?.(offset);
          reads.push(offset);
          if (server.failTracks) return jsonResponse(apiFailure("tracks query failed"), 503);
          const rows = server.ids.slice(offset, offset + PAGE_ROWS);
          const page = {
            tracks: rows.map(id => all[id - 1]),
            total: server.ids.length,
            updated_at: server.updatedAt,
            has_more: offset + rows.length < server.ids.length,
            next_offset: offset + rows.length,
          };
          await server.delayPage?.(offset);
          return page;
        },
      });
      return { server, reads };
    }

    const listed = () =>
      screen.getAllByText(new RegExp(`^(${TITLES.join("|")})$`)).map(row => row.textContent);
    const expectStats = (tracks: string, duration: string) =>
      waitFor(() => {
        const stats = within(screen.getByRole("list", { name: "Playlist statistics" }));
        expect(stats.getByText(tracks)).toBeInTheDocument();
        expect(stats.getByText(duration)).toBeInTheDocument();
      });

    const openWhole = async () => {
      const view = await renderRoute("/music/playlist/21");
      await waitFor(() => expect(listed()).toEqual(TITLES));
      await screen.findAllByRole("button", { name: "Drag to reorder" });
      return view;
    };

    const removal = { ids: [1, 3, 4], updatedAt: "2026-12-23 10:00:00.500" };
    // The scanner drops a deleted file's track without touching the playlist.
    const libraryDeletion = { ids: [1, 3, 4] };

    it.each([
      { change: "a removal", next: removal },
      { change: "a track deleted from the library", next: libraryDeletion },
    ])("counts the rows on screen in the header after $change", async ({ next }) => {
      const { server, reads } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      await expectStats("4 tracks", "4m 0s");
      reads.length = 0;

      Object.assign(server, next);
      await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });

      await expectStats("3 tracks", "3m 0s");
      expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]);
      expect(reads).toEqual([0, 2]);
    });

    it("gives the header's numbers, both of them, while pages are missing", async () => {
      const { server } = mockChangingPlaylist();
      server.beforePage = offset => (offset === 2 ? new Promise(() => {}) : undefined);

      const { queryClient } = await renderRoute("/music/playlist/21");

      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Borrowed Light"]));
      await expectStats("4 tracks", "4m 0s");

      Object.assign(server, removal);
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      await expectStats("3 tracks", "3m 0s");
    });

    // Coming back to the tab reads only the header again.
    it.each([
      { change: "a removal", next: removal },
      { change: "a track deleted from the library", next: libraryDeletion },
    ])("reads the rows again when only the header was read after $change", async ({ next }) => {
      const { server, reads } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      reads.length = 0;

      Object.assign(server, next);
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));

      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
      await expectStats("3 tracks", "3m 0s");
      expect(reads).toEqual([DETAILS, 0, 2]);
    });

    it("reads the rows again when another track has taken the place of one", async () => {
      const { server, reads } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      await expectStats("4 tracks", "4m 0s");
      reads.length = 0;

      Object.assign(server, { ids: [1, 5, 3, 4], updatedAt: removal.updatedAt });
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));

      expect(await screen.findByText(LONG_TITLE)).toBeInTheDocument();
      await expectStats("4 tracks", "6m 0s");
      expect(reads).toEqual([DETAILS, 0, 2]);
    });

    it("tries the rows again for the next edit after a refresh that failed", async () => {
      const { server } = mockChangingPlaylist();
      const { queryClient } = await openWhole();

      Object.assign(server, removal, { failTracks: true });
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t refresh");
      const shuffle = screen.getByRole("button", { name: /^Shuffle all/ });
      shuffle.focus();

      Object.assign(server, { ids: [1, 3], updatedAt: "2026-12-23 10:00:00.900", failTracks: false });
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));

      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder"]));
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(shuffle).toHaveFocus();
    });

    it("asks for the rows once for each header that disagrees with them", async () => {
      const { server, reads } = mockChangingPlaylist();
      server.headerCount = 3;
      const { queryClient } = await openWhole();
      const settled = () => waitFor(() => expect(queryClient.isFetching()).toBe(0));
      await settled();
      reads.length = 0;

      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      await waitFor(() => expect(reads).toEqual([DETAILS, 0, 2]));
      await settled();
      expect(reads).toEqual([DETAILS, 0, 2]);

      server.failTracks = true;
      reads.length = 0;
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t refresh");
      await settled();
      expect(reads).toEqual([DETAILS, 0]);
    });

    it("lets a page that is loading finish when the header has another count", async () => {
      const { server, reads } = mockChangingPlaylist();
      const { promise: held, resolve: release } = deferred<void>();
      server.beforePage = offset => (offset === 2 ? held : undefined);
      const { queryClient } = await renderRoute("/music/playlist/21");
      await screen.findByRole("button", { name: "Play Borrowed Light" });
      await waitFor(() => expect(reads.toSorted()).toEqual([0, DETAILS]));
      reads.length = 0;

      Object.assign(server, removal, { name: "Night Drive" });
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      await screen.findByRole("heading", { level: 1, name: "Night Drive" });
      release();

      // The page finds the edit itself and starts over.
      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
      await waitFor(() => expect(queryClient.isFetching()).toBe(0));
      expect(reads).toEqual([DETAILS, 2, 0, 2]);
    });

    it.each([
      { change: "a removal", next: removal },
      { change: "a track deleted from the library", next: libraryDeletion },
    ])("reads the rows again when a page read before $change arrives after the header", async ({ next }) => {
      const { server, reads } = mockChangingPlaylist();
      const { promise: held, resolve: release } = deferred<void>();
      server.delayPage = offset => (offset === 2 ? held : undefined);
      const { queryClient } = await renderRoute("/music/playlist/21");
      await waitFor(() => expect(reads.toSorted()).toEqual([0, 2, DETAILS]));
      reads.length = 0;

      Object.assign(server, next, { name: "Night Drive", delayPage: undefined });
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      await screen.findByRole("heading", { level: 1, name: "Night Drive" });
      expect(reads).toEqual([DETAILS]);
      release();

      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
      await expectStats("3 tracks", "3m 0s");
      await waitFor(() => expect(queryClient.isFetching()).toBe(0));
      expect(reads).toEqual([DETAILS, 0, 2]);
    });

    it("does not repeat a refresh that failed after the header came", async () => {
      const { server, reads } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      const { promise: held, resolve: release } = deferred<void>();
      Object.assign(server, removal, { failTracks: true, beforePage: () => held });
      reads.length = 0;

      const refreshed = queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      release();
      await refreshed;

      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t refresh");
      await waitFor(() => expect(queryClient.isFetching()).toBe(0));
      expect(reads).toEqual([DETAILS, 0]);
    });

    it("takes focus from Play All when a refresh finds the playlist empty", async () => {
      const { server } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      screen.getByRole("button", { name: /^Play all/ }).focus();

      Object.assign(server, { ids: [], updatedAt: removal.updatedAt });
      await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });

      await waitFor(() => expect(screen.queryByRole("button", { name: /^Play all/ })).toBeNull());
      expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
    });

    it.each([
      { control: "a button of the last row", open: false },
      { control: "the open menu of the last row", open: true },
    ])("takes focus from $control when a refresh finds the playlist empty", async ({ open }) => {
      const user = userEvent.setup();
      const { server } = mockChangingPlaylist();
      server.ids = [1];
      const { queryClient } = await renderRoute("/music/playlist/21");
      const more = await screen.findByRole("button", { name: "More actions for Alabaster" });
      more.focus();
      if (open) {
        await user.click(more);
        await screen.findByRole("menu");
      }

      Object.assign(server, { ids: [], updatedAt: removal.updatedAt });
      await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });

      await screen.findByText("No tracks in this playlist yet.");
      expect(screen.queryByRole("menu")).toBeNull();
      expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
    });

    describe("a row that goes away with focus inside it", () => {
      const removeElsewhere = async (server: object, queryClient: QueryClient) => {
        Object.assign(server, removal);
        await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });
        await waitFor(() => expect(screen.queryByText("Borrowed Light")).toBeNull());
      };

      it.each([
        { control: "a button", open: false },
        { control: "the open menu", open: true },
      ])("gives the Tracks heading focus from $control of a track removed elsewhere", async ({ open }) => {
        const user = userEvent.setup();
        const { server } = mockChangingPlaylist();
        const { queryClient } = await openWhole();
        const more = screen.getByRole("button", { name: "More actions for Borrowed Light" });
        more.focus();
        if (open) {
          await user.click(more);
          await screen.findByRole("menu");
        }

        await removeElsewhere(server, queryClient);

        expect(screen.queryByRole("menu")).toBeNull();
        expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
      });

      it("gives the Tracks heading focus in a list that is not whole yet", async () => {
        const { server } = mockChangingPlaylist();
        server.beforePage = offset => (offset === 2 ? new Promise(() => {}) : undefined);
        const { queryClient } = await renderRoute("/music/playlist/21");
        (await screen.findByRole("button", { name: "Play Borrowed Light" })).focus();

        await removeElsewhere(server, queryClient);

        expect(screen.queryByRole("button", { name: "Drag to reorder" })).toBeNull();
        expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
      });

      // The menu has closed and its button has focus again when the row goes.
      it("gives the Tracks heading focus when the reader removes the track", async () => {
        const user = userEvent.setup();
        const { server } = mockChangingPlaylist();
        const { promise: held, resolve: release } = deferred<void>();
        server.beforeRemoval = () => held;
        await openWhole();
        const more = screen.getByRole("button", { name: "More actions for Borrowed Light" });
        more.focus();

        await user.keyboard("{Enter}");
        await screen.findByRole("menuitem", { name: /Remove from Playlist/ });
        await user.keyboard("{End}{Enter}");
        await waitFor(() => expect(more).toHaveFocus());
        release();

        await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
        expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
      });

      // A viewer's list stays the virtual one. The page that finds the removal
      // starts over, and the page read before it is still in the cache.
      it("gives the Tracks heading focus when a later page finds the track removed", async () => {
        const { server } = mockChangingPlaylist();
        const { promise: held, resolve: release } = deferred<void>();
        Object.assign(server, { canEdit: false, beforePage: (offset: number) => (offset === 2 ? held : undefined) });
        await renderRoute("/music/playlist/21");
        (await screen.findByRole("button", { name: "Play Borrowed Light" })).focus();

        Object.assign(server, removal);
        release();

        await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
        expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
      });

      // The artist's page has a Tracks heading of its own, further down.
      it.each(["the keyboard", "the mouse"])(
        "leaves focus to the artist's page when %s follows Go to Artist",
        async (input) => {
          const user = userEvent.setup();
          const tracks = [
            playlistTrack({ id: 1, title: "Alabaster", position: 1, musician_id: nullableInt64(20) }),
          ];
          mockPlaylistFetch(roadTrip({}, tracks), {
            "/api/music/musicians/20": musicianDetailsResponse(),
          });
          await renderRoute("/music/playlist/21");
          await screen.findByRole("button", { name: "Drag to reorder" });
          screen.getByRole("button", { name: "More actions for Alabaster" }).focus();

          await user.keyboard("{Enter}");
          const link = await screen.findByRole("menuitem", { name: "Go to Artist" });
          if (input === "the mouse") await user.click(link);
          else {
            link.focus();
            await user.keyboard("{Enter}");
          }

          const heading = await screen.findByRole("heading", { name: "All Tracks" });
          await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
          expect(heading).not.toHaveFocus();
        },
      );

      it("leaves focus to the artist's page when the reader leaves with focus on Try again", async () => {
        const mock = roadTrip();
        let failTracks = false;
        mockPlaylistFetch(mock, {
          [TRACKS_PAGE_URL(0)]: () =>
            failTracks ? jsonResponse(apiFailure("tracks query failed"), 503) : tracksPage(mock),
          "/api/music/musicians/20": musicianDetailsResponse(),
        });
        const { queryClient, router } = await renderRoute("/music/playlist/21");
        await screen.findByRole("button", { name: "Play Alabaster" });
        failTracks = true;
        await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });
        (await screen.findByRole("button", { name: "Try again" })).focus();

        await act(() => router.navigate({ to: "/music/musician/$id", params: { id: "20" } }));

        expect(await screen.findByRole("heading", { name: "All Tracks" })).not.toHaveFocus();
      });

      // Here the row goes after the menu has closed and before its button has
      // focus again.
      it("gives the Tracks heading focus when the removal lands as the menu closes", async () => {
        const user = userEvent.setup();
        mockChangingPlaylist();
        await openWhole();
        screen.getByRole("button", { name: "More actions for Borrowed Light" }).focus();

        await user.keyboard("{Enter}");
        await screen.findByRole("menuitem", { name: /Remove from Playlist/ });
        await user.keyboard("{End}{Enter}");

        await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
        expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
      });

      it("leaves focus on another row", async () => {
        const { server } = mockChangingPlaylist();
        const { queryClient } = await openWhole();
        const play = screen.getByRole("button", { name: "Play Cinder" });
        play.focus();

        await removeElsewhere(server, queryClient);

        expect(play).toHaveFocus();
      });

      // The virtual list lets go of rows as the page scrolls; their tracks are
      // still in the playlist, and the reader is reading on.
      it("leaves focus alone when the virtual list lets go of the focused row", async () => {
        const tracks = Array.from({ length: 40 }, (_, index) =>
          playlistTrack({ id: index + 1, title: `Track ${index + 1}`, position: index + 1 }),
        );
        mockPlaylistFetch(roadTrip({ track_count: 40, is_owner: false, can_edit: false }, tracks), {
          [TRACKS_PAGE_URL(0)]: { tracks, total: 40, has_more: false, next_offset: 40 },
        });
        await renderRoute("/music/playlist/21");
        const play = await screen.findByRole("button", { name: "Play Track 1" });
        play.focus();

        onTestFinished(() => void Reflect.deleteProperty(window, "scrollY"));
        Object.defineProperty(window, "scrollY", { value: 2000, configurable: true });
        act(() => void window.dispatchEvent(new Event("scroll")));

        await waitFor(() => expect(play).not.toBeInTheDocument());
        expect(screen.getByRole("button", { name: "Play Track 40" })).toBeInTheDocument();
        expect(document.body).toHaveFocus();
      });

      it("leaves focus alone when it was nowhere", async () => {
        const { server } = mockChangingPlaylist();
        const { queryClient } = await openWhole();
        expect(document.body).toHaveFocus();

        await removeElsewhere(server, queryClient);

        expect(document.body).toHaveFocus();
      });
    });

    // The rows are back first, and the last header, which nothing has been
    // compared with yet, is from before the edit.
    it.each([
      { header: "is being read", online: true },
      { header: "waits for the connection", online: false },
    ])("judges the rows only after a header that $header", async ({ online }) => {
      onTestFinished(() => onlineManager.setOnline(true));
      const { server, reads } = mockChangingPlaylist();
      const { promise: page, resolve: releasePage } = deferred<void>();
      server.beforePage = offset => (offset === 2 ? page : undefined);
      const { queryClient } = await renderRoute("/music/playlist/21");
      await screen.findByRole("button", { name: "Play Borrowed Light" });
      server.name = "Night Drive";
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      await screen.findByRole("heading", { level: 1, name: "Night Drive" });
      reads.length = 0;
      const { promise: header, resolve: releaseHeader } = deferred<void>();
      onlineManager.setOnline(online);

      Object.assign(server, removal, { beforeHeader: () => header });
      const refreshed = queryClient.invalidateQueries(playlistDetailsQueryOpts(21));
      releasePage();
      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
      await waitFor(() => expect(queryClient.isFetching(playlistTracksInfiniteQueryOpts(21))).toBe(0));
      onlineManager.setOnline(true);
      releaseHeader();
      await refreshed;

      await waitFor(() => expect(queryClient.isFetching()).toBe(0));
      await expectStats("3 tracks", "3m 0s");
      expect(reads).toEqual([2, 0, 2, DETAILS]);
    });

    it("does not read the rows again for a new name", async () => {
      const { server, reads } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      reads.length = 0;

      Object.assign(server, { name: "Night Drive", updatedAt: removal.updatedAt });
      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));

      await screen.findByRole("heading", { level: 1, name: "Night Drive" });
      await waitFor(() => expect(queryClient.isFetching()).toBe(0));
      expect(reads).toEqual([DETAILS]);
    });

    it("reads nothing twice when both are refreshed at once", async () => {
      const { server, reads } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      reads.length = 0;
      const { promise: held, resolve: release } = deferred<void>();
      server.beforePage = offset => (offset === 2 ? held : undefined);

      Object.assign(server, removal);
      const refreshed = Promise.all([
        queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] }),
        queryClient.invalidateQueries(playlistDetailsQueryOpts(21)),
      ]);
      // The header has the edit while the rows are still on their way.
      await waitFor(() => {
        const details = queryClient.getQueryData(playlistDetailsQueryOpts(21).queryKey);
        expect(details).toMatchObject({ data: { track_count: 3 } });
      });
      await expectStats("4 tracks", "4m 0s");
      release();
      await refreshed;

      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
      expect(reads.toSorted()).toEqual([0, 2, DETAILS]);
    });

    it("keeps the rows and says so when their refresh fails, and Try again brings them up to date", async () => {
      const user = userEvent.setup();
      const { server } = mockChangingPlaylist();
      const { queryClient } = await openWhole();

      Object.assign(server, removal, { failTracks: true });
      await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });

      expect(await screen.findByRole("alert")).toHaveTextContent(
        "Couldn’t refresh this playlist’s tracks.",
      );
      expect(listed()).toEqual(TITLES);

      server.failTracks = false;
      await user.click(screen.getByRole("button", { name: "Try again" }));

      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder", "Driftwood"]));
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      // The button went with the message.
      expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
    });

    it("takes focus from Try again when a refresh nobody asked for removes it", async () => {
      const { server } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      server.failTracks = true;
      const refresh = () =>
        queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });
      await refresh();
      (await screen.findByRole("button", { name: "Try again" })).focus();

      server.failTracks = false;
      await refresh();

      await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
      expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
    });

    it("leaves focus alone when the message goes away without it", async () => {
      const { server } = mockChangingPlaylist();
      const { queryClient } = await openWhole();
      server.failTracks = true;
      const refresh = () =>
        queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });
      await refresh();
      await screen.findByRole("alert");
      expect(document.body).toHaveFocus();

      server.failTracks = false;
      await refresh();

      await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
      expect(document.body).toHaveFocus();
    });

    async function openWithFailedPage() {
      const mock = mockChangingPlaylist();
      mock.server.beforePage = offset => {
        mock.server.failTracks = offset === 2;
        return undefined;
      };
      const { queryClient } = await renderRoute("/music/playlist/21");
      expect(await screen.findByRole("alert")).toHaveTextContent("Couldn’t load more tracks.");
      return { ...mock, queryClient };
    }

    it("takes focus from a failed page's Try again when a refresh removes it", async () => {
      const { server, queryClient } = await openWithFailedPage();
      screen.getByRole("button", { name: "Try again" }).focus();
      const { promise: held, resolve: release } = deferred<void>();
      Object.assign(server, removal, { failTracks: false, beforePage: () => held });

      await queryClient.invalidateQueries(playlistDetailsQueryOpts(21));

      await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
      expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
      release();
      await waitFor(() => expect(listed()).toEqual(["Alabaster", "Cinder"]));
    });

    it("does not call a refresh failed that waits for the connection", async () => {
      const { server, reads, queryClient } = await openWithFailedPage();
      Object.assign(server, { failTracks: false, beforePage: undefined });
      reads.length = 0;
      onTestFinished(() => onlineManager.setOnline(true));
      onlineManager.setOnline(false);

      void queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });

      await waitFor(() => expect(screen.queryByText("Couldn’t load more tracks.")).toBeNull());
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(reads).toEqual([]);
    });

    it("does not call a refresh failed that follows a failed page", async () => {
      const { server, queryClient } = await openWithFailedPage();

      const { promise: held, resolve: release } = deferred<void>();
      server.failTracks = false;
      server.beforePage = () => held;
      const refreshed = queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });

      await waitFor(() => expect(screen.queryByText("Couldn’t load more tracks.")).toBeNull());
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      release();
      await refreshed;
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    });

    describe("when the virtual and the sortable list take turns", () => {
      async function openWithLastPageHeld() {
        const { server } = mockChangingPlaylist();
        const { promise: held, resolve: release } = deferred<void>();
        server.beforePage = offset => (offset === 2 ? held : undefined);
        await renderRoute("/music/playlist/21");
        await screen.findByRole("button", { name: "Play Borrowed Light" });
        return async () => {
          release();
          await screen.findAllByRole("button", { name: "Drag to reorder" });
        };
      }

      it.each(["Play Borrowed Light", "More actions for Borrowed Light", "Add Borrowed Light to liked"])(
        "keeps focus on %s",
        async name => {
          const becomeSortable = await openWithLastPageHeld();
          const before = await screen.findByRole("button", { name });
          before.focus();

          await becomeSortable();

          expect(before).not.toBeInTheDocument();
          expect(screen.getByRole("button", { name })).toHaveFocus();
        },
      );

      it("gives focus to the button of a menu that closes with its row", async () => {
        const user = userEvent.setup();
        const becomeSortable = await openWithLastPageHeld();
        await user.click(screen.getByRole("button", { name: "More actions for Borrowed Light" }));
        await screen.findByRole("menu");

        await becomeSortable();

        await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
        expect(screen.getByRole("button", { name: "More actions for Borrowed Light" })).toHaveFocus();
      });

      // Somebody adds a track to a playlist that had one full page.
      it("gives focus to the Tracks heading when a new page follows", async () => {
        const { server } = mockChangingPlaylist();
        server.ids = [1, 2];
        server.beforePage = offset => (offset === 2 ? new Promise(() => {}) : undefined);
        const { queryClient } = await renderRoute("/music/playlist/21");
        await screen.findAllByRole("button", { name: "Drag to reorder" });
        screen.getByRole("button", { name: "Play Alabaster" }).focus();

        Object.assign(server, { ids: [1, 2, 3], updatedAt: removal.updatedAt });
        await queryClient.invalidateQueries({ queryKey: [PLAYLIST_TRACKS_KEY, 21] });

        await waitFor(() => {
          expect(screen.queryByRole("button", { name: "Drag to reorder" })).toBeNull();
        });
        expect(screen.getByRole("heading", { name: "Tracks" })).toHaveFocus();
      });

      it("leaves focus alone when it is not on a row", async () => {
        const becomeSortable = await openWithLastPageHeld();
        const playAll = screen.getByRole("button", { name: "Play all 4 tracks" });
        playAll.focus();

        await becomeSortable();

        expect(playAll).toHaveFocus();
      });
    });
  });

  it("reports a refused track removal instead of confirming it", async () => {
    const user = userEvent.setup();
    mockPlaylistFetch(roadTrip(), {
      "DELETE /api/music/playlists/21/tracks/1": () =>
        jsonResponse({ error: true, message: "You can't edit this playlist." }, 403),
    });

    await renderRoute("/music/playlist/21");
    await user.click(
      await screen.findByRole("button", { name: "More actions for Alabaster" }),
    );
    await user.click(
      await screen.findByRole("menuitem", { name: /Remove from Playlist/ }),
    );

    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "remove track",
        expect.objectContaining({ error: true, status: 403 }),
      );
    });
    expect(showRemovedMock).not.toHaveBeenCalled();
  });

  it("refreshes the header's details after removing a track", async () => {
    const user = userEvent.setup();
    const fetchMock = mockPlaylistFetch(roadTrip(), {
      "DELETE /api/music/playlists/21/tracks/1": () =>
        jsonResponse({ error: false, message: "Track removed" }),
    });
    const detailsRequests = () =>
      fetchMock.mock.calls.filter(
        ([input, init]) =>
          requestURL(input) === "/api/music/playlists/21" &&
          (init?.method ?? "GET") === "GET",
      ).length;

    await renderRoute("/music/playlist/21");
    await user.click(
      await screen.findByRole("button", { name: "More actions for Alabaster" }),
    );
    const before = detailsRequests();
    await user.click(
      await screen.findByRole("menuitem", { name: /Remove from Playlist/ }),
    );

    await waitFor(() => {
      expect(showRemovedMock).toHaveBeenCalledWith("Track", "from playlist");
    });
    await waitFor(() => {
      expect(detailsRequests()).toBeGreaterThan(before);
    });
  });

  it("falls back to the server's order when a reorder is refused", async () => {
    const reorderRequests: unknown[] = [];
    mockPlaylistFetch(roadTrip(), {
      "/api/music/playlists/21/tracks/reorder": ({ init }) => {
        reorderRequests.push(JSON.parse(String(init?.body)));
        return jsonResponse(apiFailure("You can't edit this playlist."), 403);
      },
    });

    await renderRoute("/music/playlist/21");
    await screen.findByText("Alabaster");
    layOutTrackRows(["Alabaster", "Borrowed Light"]);
    const titlesInOrder = () =>
      screen
        .getAllByText(/^(Alabaster|Borrowed Light)$/)
        .map(element => element.textContent);

    const handle = (
      await screen.findAllByRole("button", { name: "Drag to reorder" })
    )[1];
    handle.focus();
    pressKey(handle, "Space");
    await screen.findByText(/^Picked up Borrowed Light/);
    pressKey(handle, "ArrowUp");
    await screen.findByText("Borrowed Light is over Alabaster");
    pressKey(handle, "Space");

    await waitFor(() => {
      expect(reorderRequests).toEqual([{ track_ids: [2, 1] }]);
    });
    await waitFor(() => {
      expect(showActionFailedMock).toHaveBeenCalledWith(
        "reorder tracks",
        expect.objectContaining({ status: 403 }),
      );
    });
    await waitFor(() => {
      expect(titlesInOrder()).toEqual(["Alabaster", "Borrowed Light"]);
    });
  });

  it("keeps a saved reorder once the server's list comes back", async () => {
    const mock = roadTrip();
    let saved = false;
    mockPlaylistFetch(mock, {
      "/api/music/playlists/21/tracks/reorder": () => {
        saved = true;
        return jsonResponse({ error: false, message: "Tracks reordered" });
      },
      [TRACKS_PAGE_URL(0)]: () =>
        saved
          ? {
              tracks: [...mock.tracks].reverse(),
              total: 2,
              has_more: false,
              next_offset: 2,
            }
          : tracksPage(mock),
    });

    await renderRoute("/music/playlist/21");
    await screen.findByText("Alabaster");
    layOutTrackRows(["Alabaster", "Borrowed Light"]);
    const titlesInOrder = () =>
      screen
        .getAllByText(/^(Alabaster|Borrowed Light)$/)
        .map(element => element.textContent);

    const handle = (
      await screen.findAllByRole("button", { name: "Drag to reorder" })
    )[1];
    handle.focus();
    pressKey(handle, "Space");
    await screen.findByText(/^Picked up Borrowed Light/);
    pressKey(handle, "ArrowUp");
    await screen.findByText("Borrowed Light is over Alabaster");
    pressKey(handle, "Space");

    await waitFor(() => expect(saved).toBe(true));
    await waitFor(() => {
      expect(titlesInOrder()).toEqual(["Borrowed Light", "Alabaster"]);
    });
    expect(showActionFailedMock).not.toHaveBeenCalled();
  });

  // A collaborator's edit between two page reads moves a track onto both, and
  // the server refuses a reorder that repeats one.
  it("lists and reorders a track two pages repeat only once", async () => {
    const [alabaster, borrowed] = roadTrip().tracks;
    const cinder = playlistTrack({ id: 3, title: "Cinder", position: 3, duration: 200 });
    const reorderRequests: unknown[] = [];
    mockPlaylistFetch(roadTrip({}, [alabaster, borrowed, cinder]), {
      [TRACKS_PAGE_URL(0)]: { tracks: [alabaster, borrowed], total: 3, has_more: true, next_offset: 2 },
      [TRACKS_PAGE_URL(2)]: { tracks: [borrowed, cinder], total: 3, has_more: false, next_offset: 4 },
      "/api/music/playlists/21/tracks/reorder": ({ init }) => {
        reorderRequests.push(JSON.parse(String(init?.body)));
        return jsonResponse({ error: false, message: "Tracks reordered" });
      },
    });

    await renderRoute("/music/playlist/21");
    const handles = await screen.findAllByRole("button", { name: "Drag to reorder" });
    expect(handles).toHaveLength(3);
    layOutTrackRows(["Alabaster", "Borrowed Light", "Cinder"]);

    handles[2].focus();
    pressKey(handles[2], "Space");
    await screen.findByText(/^Picked up Cinder/);
    pressKey(handles[2], "ArrowUp");
    await screen.findByText("Cinder is over Borrowed Light");
    pressKey(handles[2], "Space");

    await waitFor(() => {
      expect(reorderRequests).toEqual([{ track_ids: [1, 3, 2] }]);
    });
  });

  it("keeps loading past a page that only repeats tracks", async () => {
    const { tracks } = roadTrip();
    const cinder = playlistTrack({ id: 3, title: "Cinder", position: 3, duration: 200 });
    mockPlaylistFetch(roadTrip({}, [...tracks, cinder]), {
      [TRACKS_PAGE_URL(0)]: { tracks, total: 5, has_more: true, next_offset: 2 },
      [TRACKS_PAGE_URL(2)]: { tracks, total: 5, has_more: true, next_offset: 4 },
      [TRACKS_PAGE_URL(4)]: { tracks: [cinder], total: 5, has_more: false, next_offset: 5 },
    });

    await renderRoute("/music/playlist/21");
    await screen.findByText("Alabaster");

    // Looked up afresh: the last page replaces every row.
    await waitFor(() => expect(screen.getByText("Cinder")).toBeInTheDocument());
    expect(screen.getAllByText("Alabaster")).toHaveLength(1);
  });

  it("refreshes the header's artwork after a saved reorder", async () => {
    const cover = (name: string) => `/api/static/albums/${name}.jpg`;
    const mock = roadTrip({ artwork: [cover("alabaster"), cover("borrowed")] });
    let saved = false;
    mockPlaylistFetch(mock, {
      "/api/music/playlists/21/tracks/reorder": () => {
        saved = true;
        return jsonResponse({ error: false, message: "Tracks reordered" });
      },
      // The server builds artwork in playlist order.
      "GET /api/music/playlists/21": () =>
        saved
          ? { ...mock.detail, artwork: [cover("borrowed"), cover("alabaster")] }
          : mock.detail,
    });

    await renderRoute("/music/playlist/21");
    await screen.findByText("Alabaster");
    const art = () => screen.getByRole("img", { name: "Playlist cover for Road Trip" });
    expect(art()).toHaveAttribute("src", cover("alabaster"));
    layOutTrackRows(["Alabaster", "Borrowed Light"]);

    const handle = (
      await screen.findAllByRole("button", { name: "Drag to reorder" })
    )[1];
    handle.focus();
    pressKey(handle, "Space");
    await screen.findByText(/^Picked up Borrowed Light/);
    pressKey(handle, "ArrowUp");
    await screen.findByText("Borrowed Light is over Alabaster");
    pressKey(handle, "Space");

    await waitFor(() => expect(saved).toBe(true));
    await waitFor(() => {
      expect(art()).toHaveAttribute("src", cover("borrowed"));
    });
  });

  it("rejects a malformed playlist id without asking the API", async () => {
    const fetchMock = mockPlaylistFetch(roadTrip());

    await renderRoute("/music/playlist/abc");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("That playlist link is not valid.");
    expect(
      within(alert.parentElement as HTMLElement)
        .getByRole("link", { name: "Back to Playlists" })
        .getAttribute("href"),
    ).toContain("tab=playlists");
    expect(
      fetchMock.mock.calls.some(([input]) =>
        requestURL(input).startsWith("/api/music/playlists/"),
      ),
    ).toBe(false);
  });

  // A private playlist the viewer was not shared answers 403 "access denied";
  // the reader gets a sentence and a way back, never the server's constant.
  it("words a private playlist as no access, with a way back", async () => {
    stubApi({
      "/api/music/playlists/21": () =>
        jsonResponse({ error: true, message: "access denied" }, 403),
      // The tracks load beside the playlist and are refused the same way.
      "/api/music/playlists/21/tracks": () =>
        jsonResponse({ error: true, message: "access denied" }, 403),
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
    });

    await renderRoute("/music/playlist/21");

    expect(
      await screen.findByRole("heading", { level: 1, name: "No access" }),
    ).toBeInTheDocument();
    const alert = screen.getByRole("alert");
    expect(alert).toHaveTextContent("You don't have access to this playlist.");
    expect(screen.queryByText(/access denied/)).not.toBeInTheDocument();
  });

  it("says a missing playlist was not found", async () => {
    stubApi({
      "/api/music/playlists/21": () =>
        jsonResponse({ error: true, message: "playlist not found" }, 404),
      // The tracks load beside the playlist and are missing the same way.
      "/api/music/playlists/21/tracks": () =>
        jsonResponse({ error: true, message: "playlist not found" }, 404),
      "/api/music/tracks/liked-ids": { liked_track_ids: [] },
    });

    await renderRoute("/music/playlist/21");

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "We couldn't find that playlist.",
    );
  });
});
