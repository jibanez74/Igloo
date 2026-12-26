import { createFileRoute } from "@tanstack/react-router";
import {
  continueWatchingQueryOpts,
  latestMoviesQueryOpts,
  latestShowsQueryOpts,
  latestAlbumsQueryOpts,
  inTheatersQueryOpts,
  watchRoomsQueryOpts,
} from "@/lib/query-opts";
import ContinueWatching from "@/components/home/ContinueWatching";
import HomeBillboard from "@/components/home/HomeBillboard";
import LatestAlbums from "@/components/home/LatestAlbums";
import LatestMovies from "@/components/home/LatestMovies";
import LatestShows from "@/components/home/LatestShows";
import MoviesInTheaters from "@/components/home/MoviesInTheaters";
import WatchRooms from "@/components/watch-room/WatchRooms";
import { routeHead } from "@/lib/route-head";
import { loadStatic, warmStatic } from "@/lib/route-loads";

const HOME_HEAD = routeHead(
  "Home",
  "Welcome to Igloo - explore your personal media library with recently added movies, TV shows, music, and more.",
);

export const Route = createFileRoute("/_auth/_session/")({
  head: () => HOME_HEAD,
  loader: async ({ context }) => {
    const { queryClient } = context;

    // Not waited for: the server may have to ask TMDB, and the row is the
    // page's last.
    void warmStatic(queryClient, inTheatersQueryOpts());

    await Promise.all([
      loadStatic(queryClient, watchRoomsQueryOpts()),
      loadStatic(queryClient, continueWatchingQueryOpts()),
      loadStatic(queryClient, latestMoviesQueryOpts()),
      loadStatic(queryClient, latestShowsQueryOpts()),
      loadStatic(queryClient, latestAlbumsQueryOpts()),
    ]);
  },
  component: HomePage,
});

function HomePage() {
  return (
    <div className="min-w-0">
      {/* The billboard leads with a title's own name, not the page's. */}
      <h1 className="sr-only">Home</h1>
      <HomeBillboard />
      <WatchRooms />
      <ContinueWatching />
      <LatestMovies />
      <LatestShows />
      <LatestAlbums />
      <MoviesInTheaters />
    </div>
  );
}
