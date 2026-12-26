import { describe, expect, it, vi } from "vitest";
import {
  albumDetailsQueryOpts,
  movieDetailsQueryOpts,
  moviePlaylistDetailsQueryOpts,
  musicianDetailsQueryOpts,
  personQueryOpts,
  playlistDetailsQueryOpts,
  showDetailsQueryOpts,
  watchRoomQueryOpts,
} from "@/lib/query-opts";
import { Route as MovieDetailsRoute } from "@/routes/_auth/_session/movies/$id/index";
import { Route as PlayMovieRoute } from "@/routes/_auth/_session/movies/$id/play";
import { Route as InTheatersRoute } from "@/routes/_auth/_session/movies/in-theaters.$id";
import { Route as MoviePlaylistRoute } from "@/routes/_auth/_session/movies/playlist.$id";
import { Route as AlbumRoute } from "@/routes/_auth/_session/music/album.$id";
import { Route as MusicianRoute } from "@/routes/_auth/_session/music/musician.$id";
import { Route as MusicPlaylistRoute } from "@/routes/_auth/_session/music/playlist.$id";
import { Route as PersonRoute } from "@/routes/_auth/_session/people/$id";
import { Route as TrailerRoute } from "@/routes/_auth/_session/trailer";
import { Route as ShowDetailsRoute } from "@/routes/_auth/_session/tv-shows/$id/index";
import { Route as PlayEpisodeRoute } from "@/routes/_auth/_session/tv-shows/$id/episodes/$episodeId/play";
import { Route as WatchRoomRoute } from "@/routes/_auth/_session/watch-rooms/$id";
import { apiSuccess, stubApi } from "../helpers/api";
import { createTestQueryClient } from "../helpers/render";

// Route loaders may be a function or a config object; these routes all use
// the function form, which is what the test calls.
type RouteWithHead = {
  options: {
    loader?: unknown;
    head?: (ctx: never) => unknown;
  };
};

function runLoader(route: RouteWithHead, ctx: Record<string, unknown>) {
  const loader = route.options.loader as (ctx: never) => unknown;

  return loader(ctx as never);
}

// A route's head runs even when its loader never produced data (a failed or
// redirected load), and a throw there is only logged, so each dynamic head has
// to fall back to a generic title on its own.
const DYNAMIC_ROUTES: [string, RouteWithHead, string][] = [
  ["library movie", MovieDetailsRoute, "Movie - Igloo"],
  ["in-theaters movie", InTheatersRoute, "Movie - Igloo"],
  ["movie playlist", MoviePlaylistRoute, "Movie Playlist - Igloo"],
  ["movie player", PlayMovieRoute, "Playing Movie - Igloo"],
  ["show", ShowDetailsRoute, "TV Show - Igloo"],
  ["episode player", PlayEpisodeRoute, "Playing Episode - Igloo"],
  ["album", AlbumRoute, "Album - Igloo"],
  ["musician", MusicianRoute, "Musician - Igloo"],
  ["music playlist", MusicPlaylistRoute, "Playlist - Igloo"],
  ["watch room", WatchRoomRoute, "Watch Room - Igloo"],
  ["trailer", TrailerRoute, "Trailer - Igloo"],
];

describe("dynamic route heads", () => {
  it.each(DYNAMIC_ROUTES)(
    "titles the %s route generically without loader data",
    (_name, route, title) => {
      const head = route.options.head?.({ loaderData: undefined, match: { search: {} } } as never);

      expect(head).toEqual({ meta: [{ title }] });
    },
  );
});

const FAILURE = { error: true, message: "Not found" } as const;

// Runs a route's loader against a query cache seeded with `seed`, then hands
// the result to its head, exactly as the router does after a load. Seeded data
// satisfies a static-staleTime query(), so nothing reaches the network.
async function headAfterLoad(
  route: RouteWithHead,
  seed: [queryKey: readonly unknown[], data: unknown][],
  loaderContext: Record<string, unknown>,
) {
  const queryClient = createTestQueryClient();
  for (const [queryKey, data] of seed) {
    queryClient.setQueryData(queryKey, data);
  }

  const loaderData = await runLoader(route, {
    context: { queryClient },
    ...loaderContext,
  });

  return route.options.head?.({ loaderData, match: { search: loaderContext.deps ?? {} } } as never);
}

describe("route loaders feed their head", () => {
  const playlistKey = playlistDetailsQueryOpts(7).queryKey;
  const playlist = apiSuccess({
    playlist: { id: 7, name: "Road Trip" },
    track_count: 12,
    duration: 2_700_000,
  });

  // The music playlist loader starts these without waiting on them.
  const holdPlaylistPrefetches = () =>
    stubApi(
      {
        "GET /api/music/playlists/7/tracks": () => new Promise(() => {}),
        "GET /api/music/tracks/liked-ids": () => new Promise(() => {}),
      },
      { user: null },
    );

  it("titles and describes a music playlist from its details", async () => {
    holdPlaylistPrefetches();
    expect(
      await headAfterLoad(MusicPlaylistRoute, [[playlistKey, playlist]], {
        params: { id: "7" },
      }),
    ).toEqual({
      meta: [
        { title: "Road Trip - Igloo" },
        {
          name: "description",
          content:
            "Listen to Road Trip - 12 tracks, 45m 0s in your Igloo playlist.",
        },
      ],
    });
  });

  it("titles a music playlist generically when its details failed", async () => {
    holdPlaylistPrefetches();
    expect(
      await headAfterLoad(MusicPlaylistRoute, [[playlistKey, FAILURE]], {
        params: { id: "7" },
      }),
    ).toEqual({ meta: [{ title: "Playlist - Igloo" }] });
  });

  const roomKey = watchRoomQueryOpts(5).queryKey;

  it("titles a watch room after its movie", async () => {
    expect(
      await headAfterLoad(
        WatchRoomRoute,
        [[roomKey, apiSuccess({ room: { movie_title: "Heat" } })]],
        { params: { id: 5 } },
      ),
    ).toEqual({
      meta: [
        { title: "Heat Watch Room - Igloo" },
        {
          name: "description",
          content: "Watch Heat together in a shared synchronized room.",
        },
      ],
    });
  });

  // Every item loader tells the two apart, so a dead bookmark says so and a
  // server that is down does not claim the item is gone.
  it.each<[string, RouteWithHead, readonly unknown[], Record<string, unknown>, string]>([
    ["movie playlist", MoviePlaylistRoute, moviePlaylistDetailsQueryOpts(7).queryKey, { params: { id: "7" }, cause: "stay", deps: { page: 1, sort: "asc" } }, "Movie Playlist"],
    ["music playlist", MusicPlaylistRoute, playlistKey, { params: { id: "7" } }, "Playlist"],
    ["show", ShowDetailsRoute, showDetailsQueryOpts(7).queryKey, { params: { id: "7" }, deps: {} }, "TV Show"],
    ["album", AlbumRoute, albumDetailsQueryOpts(7).queryKey, { params: { id: "7" } }, "Album"],
    ["musician", MusicianRoute, musicianDetailsQueryOpts(7).queryKey, { params: { id: "7" } }, "Musician"],
    ["person", PersonRoute, personQueryOpts(7).queryKey, { params: { id: "7" } }, "Person"],
    ["watch room", WatchRoomRoute, watchRoomQueryOpts(7).queryKey, { params: { id: 7 } }, "Watch Room"],
  ])("says a missing %s is not found, but not one that failed to load", async (_name, route, key, ctx, noun) => {
    vi.stubGlobal("fetch", vi.fn(() => new Promise(() => {})));

    expect(await headAfterLoad(route, [[key, { ...FAILURE, status: 404 }]], ctx)).toEqual({
      meta: [{ title: `${noun} not found - Igloo` }],
    });
    expect(await headAfterLoad(route, [[key, { ...FAILURE, status: 500 }]], ctx)).toEqual({
      meta: [{ title: `${noun} - Igloo` }],
    });
  });

  it("titles a watch room generically when the room failed to load", async () => {
    expect(
      await headAfterLoad(WatchRoomRoute, [[roomKey, FAILURE]], {
        params: { id: 5 },
      }),
    ).toEqual({ meta: [{ title: "Watch Room - Igloo" }] });
  });

  const tmdbKey = movieDetailsQueryOpts(550).queryKey;
  const fightClub = apiSuccess({ movie: { title: "Fight Club" } });

  it("titles a movie trailer after the movie", async () => {
    expect(
      await headAfterLoad(TrailerRoute, [[tmdbKey, fightClub]], {
        deps: { mediaType: "movie", tmdbId: 550, videoKey: undefined },
      }),
    ).toEqual({ meta: [{ title: "Fight Club - Trailer - Igloo" }] });
  });

  it("titles only a movie's trailer without loading a movie, as the page does", async () => {
    const queryClient = createTestQueryClient();
    const loaderData = await runLoader(TrailerRoute, {
      context: { queryClient },
      deps: { mediaType: "show", tmdbId: 550, videoKey: undefined },
    });

    expect(loaderData).toEqual({ movieTitle: null });
    expect(queryClient.getQueryCache().getAll()).toHaveLength(0);
    expect(TrailerRoute.options.head?.({ loaderData } as never)).toEqual({
      meta: [{ title: "Trailer - Igloo" }],
    });
  });

  it("leaves a direct video key untitled without loading a movie", async () => {
    const queryClient = createTestQueryClient();
    const loaderData = await runLoader(TrailerRoute, {
      context: { queryClient },
      deps: { mediaType: "movie", tmdbId: 550, videoKey: "abc123" },
    });

    expect(loaderData).toEqual({ movieTitle: null });
    expect(queryClient.getQueryCache().getAll()).toHaveLength(0);
  });
});

type RouteWithLoaderDeps = {
  options: { loaderDeps?: (ctx: { search: Record<string, unknown> }) => unknown };
};

describe("play route loader deps", () => {
  it.each([
    ["movie player", PlayMovieRoute as RouteWithLoaderDeps],
    ["episode player", PlayEpisodeRoute as RouteWithLoaderDeps],
  ])(
    "keys the %s loader on the start only while the URL has no mode",
    (_name, route) => {
      const loaderDeps = route.options.loaderDeps!;
      const playing = {
        mode: "remux",
        audio_track: 1,
        subtitle_track: 2,
        autoplay: true,
      };

      // An HLS rebase rewrites the start (and a hand-off drops its spent
      // autoplay flag); neither may rerun the loader.
      expect(loaderDeps({ search: { ...playing, start: 0 } })).toEqual(
        loaderDeps({ search: { ...playing, start: 600, autoplay: undefined } }),
      );
      expect(
        loaderDeps({ search: { audio_track: 0, start: 600 } }),
      ).toMatchObject({ mode: undefined, start: 600 });
    },
  );
});
