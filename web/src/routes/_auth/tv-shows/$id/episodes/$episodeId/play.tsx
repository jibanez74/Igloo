import { useQuery, useQueryClient } from "@tanstack/react-query";
import { createFileRoute, redirect, useRouter } from "@tanstack/react-router";
import { Tv } from "lucide-react";
import VideoPlaybackPage from "@/components/playback/VideoPlaybackPage";
import { useLastSuccess } from "@/hooks/useLastSuccess";
import { TMDB_BACKDROP_SIZE, TMDB_POSTER_SIZE, TMDB_STILL_SIZE } from "@/lib/constants";
import { episodeUpNextPresentation } from "@/lib/episode-playback";
import { episodeTitle } from "@/lib/format";
import { episodeMediaRef } from "@/lib/media-ref";
import { unwrapString } from "@/lib/nullable";
import { loadPlayRoute } from "@/lib/play-route-loader";
import PlaybackRoutePending from "@/components/playback/PlaybackRoutePending";
import { showEpisodeQueryOpts } from "@/lib/query-opts";
import { parseRouteId } from "@/lib/route-id";
import { routeHead } from "@/lib/route-head";
import { sessionEndedSince, sessionStamp } from "@/lib/session";
import { playSearchSchema, type PlaySearchParams } from "@/lib/route-search";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import type { UpNextItem } from "@/types/playback";

const PLAY_EPISODE_FALLBACK_HEAD = routeHead("Playing Episode");

export const Route = createFileRoute(
  "/_auth/tv-shows/$id/episodes/$episodeId/play",
)({
  staticData: { immersive: true },
  validateSearch: playSearchSchema,
  // Start and autoplay only build the no-mode redirect: keyed on them always,
  // every HLS rebase and the flag's removal reran the loader and the head.
  loaderDeps: ({ search }) =>
    search.mode === undefined
      ? { mode: search.mode, start: search.start, autoplay: search.autoplay }
      : { mode: search.mode },
  loader: async ({ context, params, deps }) => {
    const episodeId = parseRouteId(params.episodeId);
    if (episodeId == null) return { title: null };

    const search = await loadPlayRoute({
      queryClient: context.queryClient,
      media: episodeMediaRef(episodeId),
      ensureDetails: () =>
        context.queryClient.query({
          ...showEpisodeQueryOpts(episodeId),
          staleTime: "static",
        }),
      deps,
    });
    if (search) {
      throw redirect({
        to: "/tv-shows/$id/episodes/$episodeId/play",
        params: { id: params.id, episodeId: params.episodeId },
        search,
        replace: true,
      });
    }

    // Cache only: a URL with a mode starts without waiting on the details.
    const details = context.queryClient.getQueryData(
      showEpisodeQueryOpts(episodeId).queryKey,
    );

    return {
      title:
        details && !details.error
          ? episodeTitle(
              details.data.show.name,
              details.data.season.season_number,
              details.data.episode.episode_number,
              details.data.episode.name,
            )
          : null,
    };
  },
  head: ({ loaderData }) =>
    loaderData?.title
      ? routeHead(`Playing ${loaderData.title}`)
      : PLAY_EPISODE_FALLBACK_HEAD,
  pendingComponent: PlaybackRoutePending,
  component: PlayEpisodePage,
});

function PlayEpisodePage() {
  const { id, episodeId: episodeIdParam } = Route.useParams();
  const search = Route.useSearch();
  const navigate = Route.useNavigate();
  const router = useRouter();
  const queryClient = useQueryClient();
  // A malformed id's disabled query never leaves pending.
  const parsedId = parseRouteId(episodeIdParam);
  const episodeId = parsedId ?? 0;

  const episodeQuery = useQuery(showEpisodeQueryOpts(episodeId));
  const { isPending, isError } = episodeQuery;
  // A failed background refetch must not turn a playing episode "not found".
  const data = useLastSuccess(episodeQuery.data, episodeId);
  const payload = data && !data.error ? data.data : null;
  const notFound =
    parsedId === null || Boolean(isError || data?.error);

  const seasonNumber = payload?.season.season_number;

  // The search is resolved before navigating, so the URL carries a mode: the
  // loader then skips its wait, whose pending screen would unmount the player
  // and drop fullscreen.
  const playNextEpisode = async (nextId: number, startSec: number) => {
    const session = sessionStamp();
    const fromPath = router.state.location.pathname;
    const resolved = await loadPlayRoute({
      queryClient,
      media: episodeMediaRef(nextId),
      ensureDetails: () =>
        queryClient.query({
          ...showEpisodeQueryOpts(nextId),
          staleTime: "static",
        }),
      deps: { start: startSec, autoplay: true },
    });
    // The viewer left the finished episode meanwhile.
    if (sessionEndedSince(session)) return;
    if (router.state.location.pathname !== fromPath) return;
    await navigate({
      to: "/tv-shows/$id/episodes/$episodeId/play",
      params: { id, episodeId: String(nextId) },
      search: resolved ?? { start: startSec, autoplay: true },
    });
  };

  // From its saved position, so the hand-off never stops on the resume dialog.
  // A push: Back returns to the episode that just ended.
  const nextEpisode = payload?.next_episode ?? null;
  const nextPresentation = nextEpisode
    ? episodeUpNextPresentation(nextEpisode)
    : null;
  const upNext: UpNextItem | null =
    nextEpisode && nextPresentation
      ? {
          title: nextPresentation.title,
          stillUrl: nextPresentation.stillUrl,
          resume: nextPresentation.resume,
          onPlay: () =>
            void playNextEpisode(nextEpisode.id, nextPresentation.startSec),
        }
      : null;

  return (
    // Unkeyed: the page keys its own session, under a fullscreen target that
    // stays across the hand-off.
    <VideoPlaybackPage
      media={episodeMediaRef(episodeId)}
      search={search}
      onNavigateSearch={(update) =>
        navigate({
          search: (prev: PlaySearchParams) => update(prev),
          replace: true,
        })
      }
      onBackFallback={() =>
        navigate({
          to: "/tv-shows/$id",
          params: { id },
          search: seasonNumber != null ? { season: seasonNumber } : {},
        })
      }
      title={
        payload
          ? episodeTitle(
              payload.show.name,
              payload.season.season_number,
              payload.episode.episode_number,
              payload.episode.name,
            )
          : "Episode"
      }
      artworkUrl={
        payload
          ? buildTmdbImageUrl(
              unwrapString(payload.show.poster_path),
              TMDB_POSTER_SIZE,
            )
          : null
      }
      posterUrl={
        payload
          ? buildTmdbImageUrl(
              unwrapString(payload.episode.still_path),
              TMDB_STILL_SIZE,
            ) ||
            buildTmdbImageUrl(
              unwrapString(payload.show.backdrop_path),
              TMDB_BACKDROP_SIZE,
            )
          : null
      }
      headerIcon={Tv}
      detailsPending={isPending}
      notFound={notFound}
      upNext={upNext}
    />
  );
}
