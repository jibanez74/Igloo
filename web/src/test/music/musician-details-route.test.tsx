import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DETAIL_PAGE_CONTENT_ENTER_CLASS } from "@/lib/constants";
import { musicianDetailsQueryOpts } from "@/lib/query-opts";
import type { MusicianDetailsResponseType, MusicianTrackType } from "@/types/music";
import { countFetchRequests, stubApi, type StubApiRoute } from "../helpers/api";
import { nullableInt64, nullableString } from "../helpers/fixtures";
import { createTestQueryClient } from "../helpers/render";
import { readDocumentHead, renderRoute } from "../helpers/render-route";
import {
  getDetailMotionWrappers,
  getHeroMotionWrapper,
  getLowerMotionWrapper,
} from "../helpers/motion";
import {
  audioPlayerActionsMock,
  audioPlayerNowPlayingMock,
  resetNowPlayingMock,
} from "../helpers/audio-player";

vi.mock("@/hooks/useAudioPlayerActions", () => import("../helpers/audio-player"));
vi.mock("@/hooks/useAudioPlayerNowPlaying", () => import("../helpers/audio-player"));

function musicianTrack(
  id: number,
  title: string,
  albumId = 7,
  albumTitle = "Blue Record",
): MusicianTrackType {
  return {
    id,
    title,
    duration: 180,
    codec: "flac",
    bit_rate: 900000,
    album_id: nullableInt64(albumId),
    album_title: nullableString(albumTitle),
    album_cover: nullableString(""),
  };
}

type MusicianDetailsFixtureOptions = {
  id?: number;
  name?: string;
  sortName?: string;
  summary?: string;
  albumId?: number;
  albumTitle?: string;
  // Per-track album titles, for an artist whose tracks span several albums.
  // Falls back to albumTitle for any track it does not cover.
  trackAlbumTitles?: string[];
  trackIds?: number[];
  trackTitles?: string[];
  genres?: string[];
  // null for a musician Spotify never matched.
  spotifyUrl?: string | null;
  musicBrainzUrl?: string | null;
  thumb?: string;
  fanart?: string;
};

function musicianDetailsResponse({
  id = 20,
  name = "The Band",
  sortName = "Band, The",
  summary = "A focused test artist with two tracks.",
  albumId = 7,
  albumTitle = "Blue Record",
  trackAlbumTitles = [],
  trackIds = [1, 2],
  trackTitles = ["Alabaster", "Borrowed Light"],
  genres = ["Alternative"],
  spotifyUrl = `https://open.spotify.com/artist/spotify-${id}`,
  musicBrainzUrl = null,
  thumb = "",
  fanart = "",
}: MusicianDetailsFixtureOptions = {}): MusicianDetailsResponseType {
  const tracks = trackTitles.map((title, index) =>
    musicianTrack(
      trackIds[index] ?? id * 100 + index,
      title,
      albumId,
      trackAlbumTitles[index] ?? albumTitle,
    ),
  );

  return {
    musician: {
      id,
      name,
      sort_name: sortName,
      summary: nullableString(summary),
      spotify_id: nullableString(`spotify-${id}`),
      spotify_url: spotifyUrl,
      musicbrainz_url: musicBrainzUrl,
      match_locked: null,
      thumb: nullableString(thumb),
      fanart: nullableString(fanart),
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    },
    albums: [
      {
        id: albumId,
        title: albumTitle,
        cover: nullableString(""),
        year: nullableInt64(2026),
        release_date: nullableString("2026-01-01"),
        track_count: tracks.length,
      },
    ],
    tracks,
    genres,
    total_duration: tracks.reduce(
      (total, track) => total + track.duration * 1000,
      0,
    ),
  };
}

const silentMusician = musicianDetailsResponse({
  id: 23,
  name: "The Silent",
  sortName: "Silent, The",
  summary: "An artist with nothing scanned yet.",
  trackIds: [],
  trackTitles: [],
  spotifyUrl: null,
});
silentMusician.albums = [];

function mockMusicianDetailsFetch() {
  const detailsById = new Map<number, MusicianDetailsResponseType>([
    [20, musicianDetailsResponse()],
    [23, silentMusician],
    [
      21,
      musicianDetailsResponse({
        id: 21,
        name: "The Soloist",
        sortName: "Soloist, The",
        summary: "A second test artist for route motion.",
        albumId: 8,
        albumTitle: "Silver Record",
        trackIds: [3],
        trackTitles: ["Silver Path"],
        genres: ["Ambient"],
      }),
    ],
    [
      22,
      musicianDetailsResponse({
        id: 22,
        name: "The Journeyman",
        sortName: "Journeyman, The",
        summary: "An artist whose tracks span more than one album.",
        trackIds: [4, 5],
        trackTitles: ["Cobalt", "Driftwood"],
        trackAlbumTitles: ["Blue Record", "Dark Record"],
      }),
    ],
    [
      25,
      musicianDetailsResponse({
        id: 25,
        name: "The Pictured",
        musicBrainzUrl: "https://musicbrainz.org/artist/bc710bcf-8815-42cf-bad2-3f1d12246aeb",
        thumb: "https://r2.theaudiodb.com/images/thumb.jpg",
        fanart: "https://r2.theaudiodb.com/images/fanart.jpg",
      }),
    ],
    [
      26,
      musicianDetailsResponse({
        id: 26,
        name: "The Photographed",
        thumb: "https://r2.theaudiodb.com/images/only-thumb.jpg",
      }),
    ],
    [
      24,
      musicianDetailsResponse({
        id: 24,
        name: "The Prolific",
        sortName: "Prolific, The",
        trackIds: Array.from({ length: 300 }, (_, index) => 2400 + index),
        trackTitles: Array.from({ length: 300 }, (_, index) => `Take ${index + 1}`),
      }),
    ],
  ]);

  const routes: Record<string, StubApiRoute> = {
    "/api/music/tracks/liked-ids": { liked_track_ids: [2] },
  };
  for (const [musicianId, details] of detailsById) {
    routes[`/api/music/musicians/${musicianId}`] = details;
  }

  return stubApi(routes, {
    user: { name: "Musician User", email: "musicians@example.com" },
  });
}

async function renderMusicianDetailsRoute(initialEntry = "/music/musician/20") {
  mockMusicianDetailsFetch();

  return renderRoute(initialEntry);
}

afterEach(() => {
  resetNowPlayingMock();
});

describe("musician details route prefetch", () => {
  it("renders fresh prefetched details without requesting them again", async () => {
    const fetchMock = mockMusicianDetailsFetch();
    const queryClient = createTestQueryClient();
    const detailsUrl = "/api/music/musicians/20";
    const likedIdsUrl = "/api/music/tracks/liked-ids";

    await queryClient.query(musicianDetailsQueryOpts(20));
    expect(countFetchRequests(fetchMock, detailsUrl)).toBe(1);
    expect(countFetchRequests(fetchMock, likedIdsUrl)).toBe(0);

    await renderRoute("/music/musician/20", { queryClient });

    expect(
      await screen.findByRole("heading", { level: 1, name: "The Band" }),
    ).toBeInTheDocument();
    expect(
      await screen.findByRole("button", {
        name: "Remove Borrowed Light from liked",
      }),
    ).toBeInTheDocument();
    expect(countFetchRequests(fetchMock, detailsUrl)).toBe(1);
    expect(countFetchRequests(fetchMock, likedIdsUrl)).toBe(1);
  });
});

describe("musician details guards", () => {
  it("shows the not-found card with a way back for a malformed musician id", async () => {
    await renderMusicianDetailsRoute("/music/musician/abc");

    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("That musician link is not valid.");
    expect(screen.getByRole("link", { name: "Back to Music" })).toHaveAttribute(
      "href",
      "/music",
    );
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });
});

describe("musician details route accessibility", () => {
  it("describes the artist article with a non-focusable summary and keeps Play All in the tab order", async () => {
    const user = userEvent.setup();
    const { container } = await renderMusicianDetailsRoute();

    expect(
      await screen.findByRole("heading", { name: "The Band" }),
    ).toBeInTheDocument();

    const article = container.querySelector("article");
    expect(article).toHaveAttribute("aria-describedby", "musician-20-summary");

    const summary = document.getElementById("musician-20-summary");
    expect(summary).toHaveTextContent(
      "The Band. 1 album, 2 tracks. Total duration: 6m 0s. Genres: Alternative.",
    );
    expect(summary).not.toHaveAttribute("tabindex");

    const playAll = screen.getByRole("button", {
      name: "Play all 2 tracks by The Band",
    });

    for (
      let index = 0;
      index < 20 && document.activeElement !== playAll;
      index += 1
    ) {
      await user.tab();
      expect(document.activeElement).not.toBe(summary);
    }

    expect(playAll).toHaveFocus();
  });

  it("names the play actions with the singular noun for a one-track artist", async () => {
    await renderMusicianDetailsRoute("/music/musician/21");

    expect(
      await screen.findByRole("button", {
        name: "Play all 1 track by The Soloist",
      }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", {
        name: "Shuffle play all 1 track by The Soloist",
      }),
    ).toBeInTheDocument();
  });

  it("renders section skip links targeting the page headings", async () => {
    await renderMusicianDetailsRoute();

    expect(
      await screen.findByRole("heading", { name: "The Band" }),
    ).toBeInTheDocument();

    const skipNav = screen.getByRole("navigation", { name: "Skip to section" });
    const links = [
      { name: "Skip to musician info", href: "#musician-name" },
      { name: "Skip to discography", href: "#discography-heading" },
      { name: "Skip to all tracks", href: "#tracks-heading" },
    ];

    for (const { name, href } of links) {
      const link = screen.getByRole("link", { name });
      expect(skipNav).toContainElement(link);
      expect(link).toHaveAttribute("href", href);
      expect(document.getElementById(href.slice(1))).toHaveAttribute(
        "tabindex",
        "-1",
      );
    }
  });

  it("renders the discography with the shared album card and Badge-based chips", async () => {
    await renderMusicianDetailsRoute();

    expect(
      await screen.findByRole("heading", { name: "The Band" }),
    ).toBeInTheDocument();

    // Shared AlbumCard: full-label link plus the play overlay button.
    expect(
      screen.getByRole("link", { name: "Blue Record, 2026 · 2 tracks" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Play Blue Record, 2026 · 2 tracks" }),
    ).toBeInTheDocument();

    // Genre and stat chips render as Badge pills inside their labeled lists.
    const genreList = screen.getByRole("list", {
      name: "Genres: Alternative",
    });
    expect(
      genreList.querySelector('[data-slot="badge"]'),
    ).toHaveTextContent("Alternative");

    const statsList = screen.getByRole("list", {
      name: "Musician statistics",
    });
    expect(statsList.querySelectorAll('[data-slot="badge"]')).toHaveLength(3);
    expect(statsList.querySelector("time")).toHaveAttribute(
      "datetime",
      "PT360S",
    );
  });

  it("renders the hero copy, stats, Spotify block, sections and back link", async () => {
    await renderMusicianDetailsRoute();

    expect(
      await screen.findByRole("heading", { level: 1, name: "The Band" }),
    ).toBeInTheDocument();
    expect(
      screen.getByText("A focused test artist with two tracks."),
    ).toBeInTheDocument();

    const stats = within(screen.getByRole("list", { name: "Musician statistics" }));
    expect(stats.getByText("1 album")).toBeInTheDocument();
    expect(stats.getByText("2 tracks")).toBeInTheDocument();
    await waitFor(() => {
      expect(readDocumentHead()).toMatchObject({
        title: "The Band - Igloo",
        description:
          "Listen to The Band - 1 album, 2 tracks in your Igloo music library.",
      });
    });

    expect(screen.queryByText(/Spotify popularity|Followers/)).not.toBeInTheDocument();
    const spotifyLink = screen.getByRole("link", {
      name: "The Band on Spotify (opens in a new tab)",
    });
    expect(spotifyLink).toHaveAttribute(
      "href",
      "https://open.spotify.com/artist/spotify-20",
    );
    expect(spotifyLink).toHaveAttribute("target", "_blank");
    expect(spotifyLink).toHaveAttribute("rel", "noopener noreferrer");

    expect(screen.getByRole("heading", { name: "Discography" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "All Tracks" })).toBeInTheDocument();

    // Track 2 is liked in the mock; track 1 offers to like.
    expect(
      await screen.findByRole("button", { name: "Remove Borrowed Light from liked" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Add Alabaster to liked" }),
    ).toBeInTheDocument();

    expect(
      screen.getByRole("link", { name: "Back to Musicians library" }),
    ).toHaveAttribute("href", "/music?tab=musicians");
  });

  it("links the artist on MusicBrainz and spreads its background across the band", async () => {
    await renderMusicianDetailsRoute("/music/musician/25");

    await screen.findByRole("heading", { level: 1, name: "The Pictured" });
    const musicBrainzLink = screen.getByRole("link", {
      name: "The Pictured on MusicBrainz (opens in a new tab)",
    });
    expect(musicBrainzLink).toHaveAttribute(
      "href",
      "https://musicbrainz.org/artist/bc710bcf-8815-42cf-bad2-3f1d12246aeb",
    );
    expect(screen.getByRole("link", { name: "The Pictured on Spotify (opens in a new tab)" })).toBeInTheDocument();
    const band = document.querySelector('[data-slot="music-detail-band"] img');
    expect(band).toHaveAttribute("src", "https://r2.theaudiodb.com/images/fanart.jpg");
  });

  it("falls back to the photo in the band without a background, and shows no MusicBrainz link without an id", async () => {
    await renderMusicianDetailsRoute("/music/musician/26");

    await screen.findByRole("heading", { level: 1, name: "The Photographed" });
    const band = document.querySelector('[data-slot="music-detail-band"] img');
    expect(band).toHaveAttribute("src", "https://r2.theaudiodb.com/images/only-thumb.jpg");
    expect(screen.queryByRole("link", { name: /on MusicBrainz/ })).not.toBeInTheDocument();
  });

  it("hides the discography, tracks and playback actions for a musician with nothing scanned", async () => {
    await renderMusicianDetailsRoute("/music/musician/23");

    expect(
      await screen.findByRole("heading", { level: 1, name: "The Silent" }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "Discography" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("heading", { name: "All Tracks" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Play all/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Shuffle play/ })).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: /on Spotify/ })).not.toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Back to Musicians library" }),
    ).toBeInTheDocument();
  });

  // A long discography would otherwise build every row up front: the list
  // mounts the rows near the viewport, and each says where it sits among all
  // of the musician's tracks.
  it("mounts only a window of a long track list, each row placed in the whole", async () => {
    mockMusicianDetailsFetch();

    await renderRoute("/music/musician/24");

    const list = await screen.findByRole("list", { name: "All tracks" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows.length).toBeGreaterThan(0);
    expect(rows.length).toBeLessThan(40);
    expect(rows.map((row) => row.getAttribute("aria-posinset")).slice(0, 3)).toEqual([
      "1",
      "2",
      "3",
    ]);
    for (const row of rows) {
      expect(row).toHaveAttribute("aria-setsize", "300");
    }
    expect(within(rows[0]).getByText("Take 1")).toBeInTheDocument();
    expect(screen.queryByText("Take 300")).not.toBeInTheDocument();
    // The header still counts and plays every track, mounted or not.
    expect(
      screen.getByRole("button", { name: "Play all 300 tracks by The Prolific" }),
    ).toBeInTheDocument();
  });

  it("marks the currently playing track row with aria-current", async () => {
    audioPlayerNowPlayingMock.currentTrackId = 1;
    audioPlayerNowPlayingMock.isPlaying = true;

    const { container } = await renderMusicianDetailsRoute();

    expect(
      await screen.findByRole("heading", { name: "The Band" }),
    ).toBeInTheDocument();

    const currentRow = container.querySelector('[aria-current="true"]');
    expect(currentRow).not.toBeNull();
    expect(currentRow).toHaveTextContent("Alabaster");
  });

  // Row clicks go through playTrackFromList, which toggles play/pause itself
  // when the clicked track is already current (covered in
  // audio-player-queue.test.tsx). playQueue is reserved for the header's
  // start-over buttons.
  it("routes a row click through playTrackFromList rather than restarting the queue", async () => {
    audioPlayerNowPlayingMock.currentTrackId = 1;
    audioPlayerNowPlayingMock.isPlaying = true;

    await renderMusicianDetailsRoute();

    fireEvent.click(
      await screen.findByRole("button", { name: "Pause Alabaster" }),
    );

    expect(audioPlayerActionsMock.playTrackFromList).toHaveBeenCalledWith(
      expect.arrayContaining([expect.objectContaining({ id: 1 })]),
      1,
    );
    expect(audioPlayerActionsMock.playQueue).not.toHaveBeenCalled();
  });

  // A musician's tracks span every album they appear on, so the queue-wide
  // albumInfo cannot describe them: without the raw rows the player shows the
  // musician's name in the album slot and their photo as the cover for every
  // track, which is the defect the playlist header had.
  it("hands the header buttons each track's own album details", async () => {
    await renderMusicianDetailsRoute("/music/musician/22");

    expect(
      await screen.findByRole("heading", { name: "The Journeyman" }),
    ).toBeInTheDocument();

    fireEvent.click(
      await screen.findByRole("button", { name: /^Play all/ }),
    );

    const rawTracks = audioPlayerActionsMock.playQueue.mock.calls[0][2] ?? [];
    expect(rawTracks).toHaveLength(2);
    expect(rawTracks[0].album_title).toEqual(nullableString("Blue Record"));
    expect(rawTracks[1].album_title).toEqual(nullableString("Dark Record"));
    // The artist is the one field that genuinely is queue-wide here.
    expect(rawTracks[1].musician_name).toEqual(
      nullableString("The Journeyman"),
    );

    fireEvent.click(
      await screen.findByRole("button", { name: /^Shuffle/ }),
    );
    expect(audioPlayerActionsMock.shuffleQueue.mock.calls[0][2]).toEqual(
      rawTracks,
    );
  });
});

describe("musician details route motion", () => {
  it("renders the musician detail page with the three-stage stagger contract", async () => {
    const { container } = await renderMusicianDetailsRoute();

    expect(
      await screen.findByRole("heading", { name: "The Band" }),
    ).toBeInTheDocument();

    const wrappers = getDetailMotionWrappers(container);
    const heroWrapper = getHeroMotionWrapper(container);
    const lowerWrapper = getLowerMotionWrapper(container);
    const backdropWrapper = wrappers.find(
      (element) =>
        element !== heroWrapper &&
        element !== lowerWrapper &&
        element.className === DETAIL_PAGE_CONTENT_ENTER_CLASS,
    );

    expect(wrappers).toHaveLength(3);
    expect(backdropWrapper).toBeDefined();
    expect(heroWrapper?.className).toContain("delay-75 motion-reduce:delay-0");
    expect(lowerWrapper?.className).toContain(
      "delay-150 motion-reduce:delay-0",
    );
    expect(DETAIL_PAGE_CONTENT_ENTER_CLASS).toContain(
      "motion-reduce:animate-none",
    );
    expect(DETAIL_PAGE_CONTENT_ENTER_CLASS).toContain(
      "motion-reduce:opacity-100",
    );
    expect(DETAIL_PAGE_CONTENT_ENTER_CLASS).toContain(
      "motion-reduce:translate-y-0",
    );
  });

  it("replays the detail-page stagger when navigating between musician ids on the same route", async () => {
    const { container, router } = await renderMusicianDetailsRoute();

    expect(
      await screen.findByRole("heading", { name: "The Band" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Alabaster")).toBeInTheDocument();

    const firstHeroWrapper = getHeroMotionWrapper(container);
    expect(firstHeroWrapper).toBeDefined();

    await act(async () => {
      await router.navigate({
        to: "/music/musician/$id",
        params: { id: "21" },
      });
    });

    await waitFor(() => {
      expect(
        screen.getByRole("heading", { name: "The Soloist" }),
      ).toBeInTheDocument();
    });

    const secondHeroWrapper = getHeroMotionWrapper(container);

    expect(secondHeroWrapper).toBeDefined();
    expect(secondHeroWrapper).not.toBe(firstHeroWrapper);
    expect(screen.getByText("Silver Path")).toBeInTheDocument();
    expect(screen.queryByText("Alabaster")).not.toBeInTheDocument();
  });
});

// The mirror of the album page: a musician row links to the track's album,
// never back to the artist whose page it is on.
describe("musician details track actions", () => {
  it("offers Add to Playlist and Go to Album on each track row, but not Go to Artist", async () => {
    const user = userEvent.setup();
    await renderMusicianDetailsRoute();

    expect(
      await screen.findByRole("heading", { name: "The Band" }),
    ).toBeInTheDocument();

    await user.click(
      screen.getByRole("button", { name: "More actions for Alabaster" }),
    );

    expect(
      await screen.findByRole("menuitem", { name: "Add to Playlist" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Go to Album" })).toHaveAttribute(
      "href",
      "/music/album/7",
    );
    expect(
      screen.queryByRole("menuitem", { name: "Go to Artist" }),
    ).not.toBeInTheDocument();
  });
});
