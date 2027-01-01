import { expect, test } from "./e2e-test";
import type { Page } from "@playwright/test";
import {
  VIEWPORTS,
  cardFor,
  expectNoOverflowingElements,
  expectNoSkippedHeadingLevel,
  tapCenter,
} from "./e2e-layout";
import {
  ALBUMS_PER_PAGE,
  LIKED_TRACKS_PER_PAGE,
  MOVIES_PER_PAGE,
  MUSICIANS_PER_PAGE,
  TRACKS_INFINITE_PAGE_SIZE,
} from "../src/lib/constants";
import {
  apiResponse,
  expectApiRequest,
  fulfillJSON,
  nullableInt64,
  nullableString,
  pagedList,
} from "./e2e-api";
import { apiReply, mockApi } from "./e2e-mock-api";
import { libraryMovie } from "./fixtures/movies";
import {
  glacierSessions,
  playlist as playlistRow,
  playlistDetail,
  playlistSummary,
  simpleAlbum,
  simpleMusician,
  trackListItem,
} from "./fixtures/music";

type AlbumSearchRequest = { title: string; artist?: string };

type CreateNotificationRequest = { title: string; message: string };

// The Request Album search's answer: a MusicBrainz release group the
// library lacks, and one it holds.
const albumSearchResults = [
  {
    provider: "musicbrainz",
    provider_id: "1dc4c347-a1db-32aa-b14f-bc9cc507b843",
    provider_url: "https://musicbrainz.org/release-group/1dc4c347-a1db-32aa-b14f-bc9cc507b843",
    title: "Parachutes",
    artist_names: ["Coldplay"],
    release_date: "2000-07-10",
    album_type: "album",
    cover_url: "",
    already_in_library: false,
  },
  {
    provider: "musicbrainz",
    provider_id: "b5f5c2bb-2a44-4c8d-8a1b-0e7c2f7a6c11",
    provider_url: "https://musicbrainz.org/release-group/b5f5c2bb-2a44-4c8d-8a1b-0e7c2f7a6c11",
    title: "First Mock Album",
    artist_names: ["Aurora Pines"],
    release_date: "2021",
    album_type: "album (live)",
    cover_url: "",
    already_in_library: true,
    library_album_id: 1,
  },
];

type CreatePlaylistRequest = {
  name: string;
  description?: string;
  is_public: boolean;
};

const mockAlbums = [
  simpleAlbum({
    id: 1,
    title: "First Mock Album",
    musician: nullableString("Aurora Pines"),
  }),
];

const pageOneMusicians = [
  simpleMusician({ id: 1, name: "Aurora Pines", album_count: 2, track_count: 18 }),
  simpleMusician({ id: 2, name: "Midnight Static", album_count: 1, track_count: 9 }),
];

const pageTwoMusicians = [
  simpleMusician({ id: 3, name: "Northern Signal", album_count: 3, track_count: 27 }),
];

function blueRecordTrack(id: number, title: string) {
  return trackListItem({
    id,
    title,
    album_id: nullableInt64(10),
    album_title: nullableString("Blue Record"),
    musician_id: nullableInt64(20),
    musician_name: nullableString("The Band"),
  });
}

const mockTracks = [
  blueRecordTrack(1, "Alabaster"),
  blueRecordTrack(2, "Borrowed Light"),
];

const likedTrackPages = {
  1: [
    trackListItem({
      id: 40,
      title: "Heartline",
      duration: 210,
      album_id: nullableInt64(41),
      album_title: nullableString("Warm Static"),
      musician_id: nullableInt64(42),
      musician_name: nullableString("Amber Field"),
    }),
  ],
  2: [
    trackListItem({
      id: 41,
      title: "Second Favorite",
      duration: 195,
      album_id: nullableInt64(43),
      album_title: nullableString("Late Catalog"),
      musician_id: nullableInt64(44),
      musician_name: nullableString("Cedar Room"),
    }),
  ],
};

const mockPlaylists = [
  playlistSummary({
    id: 30,
    name: "Morning Rotation",
    description: nullableString("Daily tracks for the first pass"),
    track_count: 3,
    total_duration: 540000,
  }),
  // The first playlist has no artwork; this one has four album covers.
  playlistSummary({
    id: 31,
    user_id: 2,
    name: "Shared Discoveries",
    description: nullableString("Tracks shared by another listener"),
    track_count: 4,
    total_duration: 420000,
    is_owner: false,
    can_edit: false,
    owner: { id: 2, name: "Riley Collaborator", avatar: null },
    artwork: [1, 2, 3, 4].map(n => `/api/static/music/albums/${n}/cover.jpg`),
  }),
];

type MockMusicIndexOptions = {
  /**
   * Also answer what the Movies sidebar link preloads on hover, and record
   * any in-theaters request instead of failing it.
   */
  preloadTargets?: boolean;
};

async function mockMusicIndexApi(
  page: Page,
  { preloadTargets = false }: MockMusicIndexOptions = {},
) {
  const playlists = [...mockPlaylists];
  const playlistTracks = new Map<number, Set<number>>();
  const addedTracks: { playlistId: number; trackIds: number[] }[] = [];
  const musicianRequests: URL[] = [];
  const movieRequests: URL[] = [];
  const inTheatersRequests: URL[] = [];
  const createdPlaylists: CreatePlaylistRequest[] = [];
  const albumSearches: AlbumSearchRequest[] = [];
  const notifications: CreateNotificationRequest[] = [];

  await mockApi(page, {
    user: { is_admin: true },
    routes: {
      "/api/music/stats": {
        total_albums: 6,
        total_tracks: 54,
        total_musicians: 3,
      },
      "/api/spotify/status": { available: true },
      "/api/music/album-search/status": { available: true },
      "POST /api/music/album-search": ({ route }) => {
        albumSearches.push(route.request().postDataJSON() as AlbumSearchRequest);
        return { results: albumSearchResults };
      },
      "POST /api/notifications": ({ route }) => {
        notifications.push(route.request().postDataJSON() as CreateNotificationRequest);
        return apiReply({ error: false }, 201);
      },
      "/api/music/albums": ({ url }) =>
        pagedList(url, "albums", mockAlbums, { total: mockAlbums.length, perPage: ALBUMS_PER_PAGE }),
      "/api/music/musicians": ({ url }) => {
        const musicianPage = Number(url.searchParams.get("page") ?? "1");
        const perPage = Number(
          url.searchParams.get("per_page") ?? String(MUSICIANS_PER_PAGE),
        );
        musicianRequests.push(url);

        return {
          musicians: musicianPage === 2 ? pageTwoMusicians : pageOneMusicians,
          total: 3,
          page: musicianPage,
          per_page: perPage,
          total_pages: 2,
        };
      },
      ...(preloadTargets
        ? {
            "/api/movies/stats": ({ url }: { url: URL }) => {
              movieRequests.push(url);
              return { total_movies: 1 };
            },
            "/api/movies/library": ({ url }: { url: URL }) => {
              movieRequests.push(url);
              return pagedList(
                url,
                "movies",
                [libraryMovie(101, "Signal Fire", 2024)],
                { total: 1, perPage: MOVIES_PER_PAGE },
              );
            },
            "/api/tmdb/movies/in-theaters": ({ url }: { url: URL }) => {
              inTheatersRequests.push(url);
              return { movies: [] };
            },
          }
        : {}),
      "/api/music/playlists": { playlists },
      "POST /api/music/playlists": ({ route }) => {
        const body = route.request().postDataJSON() as CreatePlaylistRequest;
        createdPlaylists.push(body);

        const playlist = playlistSummary({
          id: 100 + playlists.length,
          name: body.name,
          description: nullableString(body.description ?? ""),
          is_public: body.is_public,
        });

        playlists.push(playlist);
        return { playlist };
      },
      "/api/music/tracks/liked-ids": { liked_track_ids: [2, 40, 41] },
      "/api/music/tracks/liked": ({ url }) => {
        const likedTracksPage = Number(url.searchParams.get("page") ?? "1");
        const perPage = Number(
          url.searchParams.get("per_page") ?? String(LIKED_TRACKS_PER_PAGE),
        );

        return {
          tracks: likedTrackPages[likedTracksPage as keyof typeof likedTrackPages] ?? [],
          total: 2,
          page: likedTracksPage,
          per_page: perPage,
          total_pages: 2,
          has_more: likedTracksPage < 2,
        };
      },
      "/api/music/tracks": ({ url }) => ({
        tracks: mockTracks,
        total: mockTracks.length,
        offset: Number(url.searchParams.get("offset") ?? "0"),
        limit: Number(
          url.searchParams.get("limit") ?? String(TRACKS_INFINITE_PAGE_SIZE),
        ),
        has_more: false,
      }),
    },
    handle: async ({ route, url, method }) => {
      const addTracks = url.pathname.match(/^\/api\/music\/playlists\/(\d+)\/tracks$/);
      if (addTracks && method === "POST") {
        const playlistId = Number(addTracks[1]);
        const { track_ids } = route.request().postDataJSON() as { track_ids: number[] };
        addedTracks.push({ playlistId, trackIds: track_ids });
        // Like the server, a track already in the playlist is skipped.
        const held = playlistTracks.get(playlistId) ?? new Set<number>();
        const fresh = track_ids.filter(id => !held.has(id));
        fresh.forEach(id => held.add(id));
        playlistTracks.set(playlistId, held);
        await fulfillJSON(route, apiResponse({
          added: fresh.length,
          skipped: track_ids.length - fresh.length,
        }));
        return true;
      }

      // Hovering a card warms its page (details and first tracks page), and
      // a card this mock created can land under the pointer as its dialog
      // closes.
      const createdPage = url.pathname.match(
        /^\/api\/music\/playlists\/(\d+)(\/tracks)?$/,
      );
      const created = createdPage
        ? playlists.find(row => row.id === Number(createdPage[1]) && row.id >= 100)
        : undefined;
      if (createdPage && created && method === "GET") {
        await fulfillJSON(
          route,
          apiResponse(
            createdPage[2]
              ? { tracks: [], total: 0, has_more: false, next_offset: 0 }
              : playlistDetail({
                  playlist: playlistRow({ id: created.id, name: created.name }),
                }),
          ),
        );
        return true;
      }

      return false;
    },
  });

  return {
    musicianRequests,
    movieRequests,
    inTheatersRequests,
    createdPlaylists,
    addedTracks,
    albumSearches,
    notifications,
  };
}

test("musicians tab renders accessible count text and URL-backed pagination", async ({ page }) => {
  const { musicianRequests } = await mockMusicIndexApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=musicians");

  const musiciansTab = page.getByRole("tab", { name: "Musicians" });
  await expect(musiciansTab).toHaveAttribute("aria-selected", "true");

  await expect(page.getByRole("link", { name: "Aurora Pines, 2 albums, 18 tracks" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Midnight Static, 1 album, 9 tracks" })).toBeVisible();

  await page.getByRole("button", { name: "Go to next page" }).click();

  await expect(page).toHaveURL(/musiciansPage=2/);
  await expectApiRequest(musicianRequests, "/api/music/musicians", {
    page: "2",
    per_page: String(MUSICIANS_PER_PAGE),
  });
  await expect(page.getByRole("link", { name: "Northern Signal, 3 albums, 27 tracks" })).toBeVisible();
  await expect(page.getByRole("heading", { level: 2, name: "All musicians" })).toBeFocused();
});

// The columns follow the page's width, so the docked sidebar takes columns
// away instead of cutting the names.
for (const { label, viewport, collapsed, columns } of [
  { label: "a phone", viewport: VIEWPORTS.phone, collapsed: false, columns: 2 },
  { label: "a tablet with the sidebar open", viewport: VIEWPORTS.tablet, collapsed: false, columns: 3 },
  // 800 px, not 768: there the page is 672 px, the very width four columns
  // start at, and a scrollbar takes it below.
  { label: "a tablet with the sidebar collapsed", viewport: { width: 800, height: 1024 }, collapsed: true, columns: 4 },
  { label: "desktop", viewport: VIEWPORTS.desktop, collapsed: false, columns: 5 },
]) {
  test(`musician names are readable in ${columns} columns on ${label}`, async ({ page }) => {
    const names = [
      "Abel Pintos",
      "Ace Frehley",
      "Alejandro Fernández",
      "Aterciopelados",
      "Christian Nodal",
      "Joaquín Sabina",
      "The Smashing Pumpkins",
      "The Academy of Ancient Music and the Choir of Christ Church Cathedral, Oxford",
    ];
    await mockMusicIndexApi(page);
    await page.route(/\/api\/music\/musicians\?/, async route => {
      const musicians = names.map((name, index) => simpleMusician({ id: index + 1, name }));
      await fulfillJSON(
        route,
        apiResponse(
          pagedList(new URL(route.request().url()), "musicians", musicians, {
            total: musicians.length,
            perPage: MUSICIANS_PER_PAGE,
          }),
        ),
      );
    });
    if (collapsed) {
      await page.addInitScript(() => localStorage.setItem("igloo-sidebar", "collapsed"));
    }
    await page.setViewportSize(viewport);
    await page.goto("/music?tab=musicians");

    const headings = page.getByRole("tabpanel").getByRole("heading", { level: 3 });
    await expect(headings).toHaveCount(names.length);
    const boxes = await headings.evaluateAll(elements =>
      elements.map(element => ({
        name: element.textContent,
        x: Math.round(element.getBoundingClientRect().x),
        lines: Math.round(
          element.clientHeight / Number.parseFloat(getComputedStyle(element).lineHeight),
        ),
        cut:
          element.scrollWidth > element.clientWidth ||
          element.scrollHeight > element.clientHeight,
      })),
    );
    expect(new Set(boxes.map(box => box.x)).size).toBe(columns);
    // Only the name too long for two lines may end in an ellipsis.
    expect(boxes.slice(0, -1).filter(box => box.cut)).toEqual([]);
    expect(boxes.at(-1)).toMatchObject({ lines: 2, cut: true });
    // One word: a second line would mean it was broken.
    expect(boxes.find(box => box.name === "Aterciopelados")?.lines).toBe(1);
    await expectNoOverflowingElements(page);
  });
}

test("musicians tab shows an inline error with a working retry", async ({ page }) => {
  await mockMusicIndexApi(page);

  let failNextMusiciansRequest = true;
  await page.route(/\/api\/music\/musicians\?/, async route => {
    if (!failNextMusiciansRequest) {
      await route.fallback();
      return;
    }

    failNextMusiciansRequest = false;
    await fulfillJSON(route, {
      error: true,
      message: "Music library is unavailable",
    });
  });

  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=musicians");

  const alert = page.getByRole("alert");
  await expect(alert).toContainText("Music library is unavailable");

  await alert.getByRole("button", { name: "Try again" }).click();

  await expect(page.getByRole("link", { name: "Aurora Pines, 2 albums, 18 tracks" })).toBeVisible();
  await expect(alert).toBeHidden();
});


test("Home sidebar links do not preload in-theaters data from music", async ({ page }) => {
  const { movieRequests, inTheatersRequests } =
    await mockMusicIndexApi(page, { preloadTargets: true });
  // The router preloads a link only after the pointer rests on it for its
  // preload delay; the clock holds each hover well past it.
  await page.clock.install();
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=musicians");
  await expect(page.getByRole("link", { name: "Aurora Pines, 2 albums, 18 tracks" })).toBeVisible();

  const mainNavigation = page.getByRole("navigation", { name: "Main navigation" });
  await page.getByRole("link", { name: /Igloo.*Home/ }).hover();
  await page.clock.runFor(500);
  await mainNavigation.getByRole("link", { name: "Home", exact: true }).hover();
  await page.clock.runFor(500);

  // Positive control: the other links preload on intent, so resting on Movies
  // the same way must reach its loader. Only then does an empty in-theaters
  // log prove the Home links opted out rather than that preloading never ran.
  await mainNavigation.getByRole("link", { name: "Movies", exact: true }).hover();
  await page.clock.runFor(500);
  await expectApiRequest(movieRequests, "/api/movies/stats", {});
  await expectApiRequest(movieRequests, "/api/movies/library", { page: "1" });

  expect(inTheatersRequests).toEqual([]);
});

test("music tabs avoid horizontal overflow on a phone and skip no heading level", async ({ page }) => {
  await mockMusicIndexApi(page);
  await page.setViewportSize(VIEWPORTS.phone);
  await page.goto("/music?tab=albums");

  await expect(page.getByRole("link", { name: "First Mock Album by Aurora Pines" })).toBeVisible();
  await expectNoOverflowingElements(page);
  await expectNoSkippedHeadingLevel(page);

  // Three figures do not fit beside the title at 390px: "More options" stays
  // on the title's line, at its end, and the counts take the line under it.
  const titleBox = await page
    .getByRole("heading", { level: 1, name: "Music Library" })
    .boundingBox();
  const statsBox = await page
    .getByRole("region", { name: /^Library statistics: / })
    .boundingBox();
  const moreBox = await page.getByRole("button", { name: "More options" }).boundingBox();
  expect(titleBox).not.toBeNull();
  expect(statsBox).not.toBeNull();
  expect(moreBox).not.toBeNull();
  const moreMiddle = moreBox!.y + moreBox!.height / 2;
  expect(moreMiddle).toBeGreaterThan(titleBox!.y);
  expect(moreMiddle).toBeLessThan(titleBox!.y + titleBox!.height);
  expect(moreBox!.x).toBeGreaterThanOrEqual(titleBox!.x + titleBox!.width);
  expect(statsBox!.y).toBeGreaterThanOrEqual(titleBox!.y + titleBox!.height);

  await page.getByRole("tab", { name: "Musicians" }).click();
  await expect(page.getByRole("link", { name: "Aurora Pines, 2 albums, 18 tracks" })).toBeVisible();
  await expect(page.getByRole("navigation", { name: "pagination" })).toBeVisible();
  await expectNoOverflowingElements(page);
  await expectNoSkippedHeadingLevel(page);

  await page.getByRole("tab", { name: "Tracks" }).click();
  await expect(page.getByRole("button", { name: "Add Alabaster to liked" })).toBeVisible();
  await expectNoOverflowingElements(page);
  await expectNoSkippedHeadingLevel(page);

  await page.getByRole("tab", { name: "Playlists" }).click();
  await expect(page.getByRole("link", { name: "Morning Rotation, 3 tracks, 9m 0s" })).toBeVisible();
  await expectNoOverflowingElements(page);
  await expectNoSkippedHeadingLevel(page);

  await page.getByRole("button", { name: "View liked tracks" }).click();
  await expect(page.getByRole("button", { name: "Remove Heartline from liked" })).toBeVisible();
  await expect(page.getByRole("navigation", { name: "pagination" })).toBeVisible();
  await expectNoOverflowingElements(page);
  await expectNoSkippedHeadingLevel(page);
});

test("tracks tab opens a track's action menu with playlist, album and artist targets", async ({ page }) => {
  await mockMusicIndexApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=tracks");

  await expect(page.getByRole("tab", { name: "Tracks" })).toHaveAttribute("aria-selected", "true");

  const moreActions = page.getByRole("button", { name: "More actions for Alabaster" });
  await moreActions.click();

  await expect(page.getByRole("menuitem", { name: "Add to Playlist" })).toBeVisible();
  const goToAlbum = page.getByRole("menuitem", { name: "Go to Album" });
  const goToArtist = page.getByRole("menuitem", { name: "Go to Artist" });
  await expect(goToAlbum).toHaveAttribute("href", "/music/album/10");
  await expect(goToArtist).toHaveAttribute("href", "/music/musician/20");

  // Escape closes the menu and hands focus back to the trigger.
  await page.keyboard.press("Escape");
  await expect(goToAlbum).toBeHidden();
  await expect(moreActions).toBeFocused();
});

test("a track's Add to Playlist adds it to an editable playlist, and says when it is already there", async ({
  page,
}) => {
  const { addedTracks } = await mockMusicIndexApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=tracks");

  const moreActions = page.getByRole("button", { name: "More actions for Alabaster" });
  const dialog = page.getByRole("dialog", { name: "Add to Playlist" });

  const addToMorningRotation = async () => {
    await moreActions.click();
    await page.getByRole("menuitem", { name: "Add to Playlist" }).click();
    await expect(dialog).toBeVisible();
    // Only playlists the viewer may edit are offered.
    await expect(dialog.getByRole("button", { name: /^Shared Discoveries/ })).toHaveCount(0);
    await dialog.getByRole("button", { name: "Morning Rotation 3 tracks" }).click();
    await dialog.getByRole("button", { name: "Add to 1 Playlist" }).click();
  };

  await addToMorningRotation();
  await expect.poll(() => addedTracks).toEqual([{ playlistId: 30, trackIds: [1] }]);
  await expect(page.getByText("Track added to 1 playlist")).toBeVisible();
  await expect(dialog).toBeHidden();

  // The same track again: the server skips it, and the dialog stays open on
  // the choice rather than claiming it was added.
  await addToMorningRotation();
  await expect.poll(() => addedTracks).toHaveLength(2);
  await expect(page.getByText("Track already in selected playlists")).toBeVisible();
  await expect(dialog).toBeVisible();
});

test("playlists tab creates a playlist from the toolbar dialog", async ({ page }) => {
  const { createdPlaylists } = await mockMusicIndexApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=playlists");

  await expect(page.getByRole("tab", { name: "Playlists" })).toHaveAttribute("aria-selected", "true");
  const plainPlaylist = "Morning Rotation, 3 tracks, 9m 0s";
  const collagePlaylist = "Shared Discoveries, By Riley Collaborator, 4 tracks, 7m 0s";
  await expect(page.getByRole("link", { name: plainPlaylist })).toBeVisible();
  // Four album covers make a collage; a playlist without artwork keeps its icon.
  await expect(cardFor(page, collagePlaylist).locator("img")).toHaveCount(4);
  await expect(cardFor(page, plainPlaylist).locator("img")).toHaveCount(0);

  const createPlaylistButton = page.getByRole("button", { name: "Create new playlist" });
  await createPlaylistButton.click();

  const dialog = page.getByRole("dialog", { name: "Create New Playlist" });
  await expect(dialog).toBeVisible();

  await dialog.getByLabel("Name").fill("Fresh Queue");
  await dialog.getByLabel("Description").fill("Songs to sort later");
  await dialog.getByRole("button", { name: "Create Playlist" }).click();

  await expect.poll(() => createdPlaylists).toEqual([
    {
      name: "Fresh Queue",
      description: "Songs to sort later",
      is_public: false,
    },
  ]);
  await expect(dialog).toBeHidden();
  await expect(createPlaylistButton).toBeFocused();

  // The list refetches and shows what the server now holds.
  await expect(page.getByRole("link", { name: /^Fresh Queue, / })).toBeVisible();
  await expect(page.getByText("3 playlists", { exact: true })).toBeVisible();
});

test("playlists tab opens liked tracks subview with URL-backed pagination", async ({ page }) => {
  await mockMusicIndexApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music?tab=playlists");

  await page.getByRole("button", { name: "View liked tracks" }).click();

  await expect(page).toHaveURL(/tab=playlists/);
  await expect(page).toHaveURL(/playlistsView=liked/);
  await expect(page.getByRole("button", { name: "Back to playlists" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Liked Tracks" })).toBeVisible();
  await expect(page.getByText("2 tracks")).toBeVisible();
  await expect(page.getByText("Heartline")).toBeVisible();
  await expect(page.getByRole("button", { name: "Remove Heartline from liked" })).toBeVisible();
  await expect(page.getByRole("button", { name: "More actions for Heartline" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Play Heartline" })).toBeVisible();
  await expect(page.getByRole("navigation", { name: "pagination" })).toBeVisible();

  await page.getByRole("button", { name: "Go to next page" }).click();

  await expect(page).toHaveURL(/likedTracksPage=2/);
  await expect(page.getByText("Second Favorite")).toBeVisible();
  await expect(page.getByRole("heading", { level: 2, name: "Liked Tracks" })).toBeFocused();
  await expect(page.getByRole("button", { name: "Remove Second Favorite from liked" })).toBeVisible();

  await page.getByRole("button", { name: "Back to playlists" }).click();

  await expect(page).not.toHaveURL(/playlistsView=liked/);
  await expect(page).not.toHaveURL(/likedTracksPage=2/);
  await expect(page).toHaveURL(/tab=playlists/);
  await expect(page.getByRole("button", { name: "View liked tracks" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Create new playlist" })).toBeVisible();
});

test("Request Album searches MusicBrainz and files the picked album for an admin", async ({ page }) => {
  const { albumSearches, notifications } = await mockMusicIndexApi(page);
  await page.setViewportSize(VIEWPORTS.desktop);
  await page.goto("/music");

  const moreOptions = page.getByRole("button", { name: "More options" });
  await moreOptions.click();
  await page.getByRole("menuitem", { name: "Request Album" }).click();

  const dialog = page.getByRole("dialog", { name: "Request Album" });
  await expect(dialog.getByLabel("Album title")).toBeFocused();
  await dialog.getByLabel("Album title").fill("Parachutes");
  await dialog.getByLabel("Artist (optional)").fill("Coldplay");
  await dialog.getByRole("button", { name: "Search", exact: true }).click();

  await expect.poll(() => albumSearches).toEqual([{ title: "Parachutes", artist: "Coldplay" }]);
  // The live region repeats this text once its 100 ms delay has passed.
  await expect(
    dialog.getByRole("paragraph").filter({ hasText: "2 results found" }),
  ).toBeVisible();
  await expect(
    dialog.getByText("This album is already in your library. Submitting will open the existing album page."),
  ).toBeVisible();
  const parachutes = dialog.getByRole("radio", { name: /Parachutes/ });
  await expect(dialog.getByText("MusicBrainz ID: 1dc4c347-a1db-32aa-b14f-bc9cc507b843")).toBeVisible();

  // The radio itself is visually hidden; its card, the label, is what a
  // person clicks.
  await dialog.getByText("Coldplay", { exact: true }).click();
  await expect(parachutes).toBeChecked();
  await dialog.getByRole("button", { name: "Send Request" }).click();

  await expect.poll(() => notifications.map(notification => notification.title)).toEqual(["album_request"]);
  const lines = notifications[0].message.split("\n");
  expect(lines.slice(1)).toEqual([
    "Album: Parachutes",
    "Artists: Coldplay",
    "Release date: 2000-07-10",
    "MusicBrainz ID: 1dc4c347-a1db-32aa-b14f-bc9cc507b843",
    "MusicBrainz URL: https://musicbrainz.org/release-group/1dc4c347-a1db-32aa-b14f-bc9cc507b843",
  ]);
  await expect(dialog).toBeHidden();
  await expect(page.getByText('"Parachutes" was sent to the admin notification queue.')).toBeVisible();
  await expect(moreOptions).toBeFocused();
});

test.describe("on a touch phone", () => {
  test.use({ viewport: VIEWPORTS.phone, hasTouch: true, isMobile: true });

  test("a tap in the middle of a cover opens the album, and the keyboard still shows its play control", async ({ page }) => {
    await mockMusicIndexApi(page);
    await page.route("**/api/music/albums/details/1", route =>
      fulfillJSON(route, apiResponse({
        ...glacierSessions,
        album: { ...glacierSessions.album, id: 1, title: "First Mock Album" },
      })));

    await page.goto("/music");

    const play = page.getByRole("button", { name: "Play First Mock Album by Aurora Pines" });
    // Focus on the card's link leaves the control hidden; its own shows it.
    await page.getByRole("link", { name: "First Mock Album by Aurora Pines" }).focus();
    await expect(play).toHaveCSS("width", "1px");
    await page.keyboard.press("Tab");
    await expect(play).toBeFocused();
    await expect(play).toHaveCSS("width", "48px");
    await expect(play).toHaveCSS("opacity", "1");
    await play.blur();
    await expect(play).toHaveCSS("width", "1px");

    await tapCenter(page, play);

    await expect(page).toHaveURL(/\/music\/album\/1$/);
    await expect(page.getByRole("heading", { level: 1, name: "First Mock Album" })).toBeVisible();
  });
});
