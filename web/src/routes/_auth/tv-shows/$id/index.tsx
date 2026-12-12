import { createFileRoute, redirect, useNavigate } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Tv } from "lucide-react";
import {
  authUserFrom,
  authUserQueryOpts,
  showDetailsQueryOpts,
  showSeasonEpisodesQueryOpts,
} from "@/lib/query-opts";
import {
  DETAIL_PAGE_CONTENT_ENTER_CLASS,
  TMDB_BACKDROP_SIZE,
  TMDB_POSTER_SIZE,
} from "@/lib/constants";
import { showDetailsSearchSchema } from "@/lib/route-search";
import { parseRouteId } from "@/lib/route-id";
import { crewSectionLabels } from "@/lib/crew";
import { showHead, type MediaHeadData } from "@/lib/route-head";
import { loadOnEntry } from "@/lib/route-loads";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import { prepareYouTubeExtrasForDisplay } from "@/lib/format";
import {
  trimmedOrNull,
  unwrapFloat,
  unwrapInt,
  unwrapString,
} from "@/lib/nullable";
import { cn } from "@/lib/utils";
import MediaDetailGuard from "@/components/shared/MediaDetailGuard";
import CastSection from "@/components/shared/CastSection";
import ExtraVideosSection from "@/components/shared/ExtraVideosSection";
import DetailSkeleton from "@/components/shared/DetailSkeleton";
import DetailSkipLinks from "@/components/shared/DetailSkipLinks";
import DetailHero from "@/components/shared/DetailHero";
import OverviewSection from "@/components/shared/OverviewSection";
import ShowDetailsHeroActions from "@/components/shows/ShowDetailsHeroActions";
import ShowDetailsMetadataChips from "@/components/shows/ShowDetailsMetadataChips";
import ShowSeasonsSection, {
  ShowSeasonsSectionPlaceholder,
} from "@/components/shows/ShowSeasonsSection";
import ShowCrewSection from "@/components/shows/ShowCrewSection";
import ShowAboutSection from "@/components/shows/ShowAboutSection";
import type { CastSectionItem } from "@/components/shared/CastSection";
import type { ShowDetailsDataType } from "@/types/shows";

export const Route = createFileRoute("/_auth/tv-shows/$id/")({
  validateSearch: showDetailsSearchSchema,
  loaderDeps: ({ search: { season } }) => ({ season }),
  loader: async ({ context, cause, params, deps: { season } }) => {
    const showId = parseRouteId(params.id);
    if (showId == null) return { show: null };

    // A URL naming its season starts its episodes beside the details; query()
    // below joins the request in flight.
    if (season != null) {
      void context.queryClient.query({
        ...showSeasonEpisodesQueryOpts(showId, season),
        staleTime: "static",
      });
    }
    const details = await context.queryClient.query({
      ...showDetailsQueryOpts(showId),
      staleTime: "static",
    });

    if (details.error) return { show: null };
    const detailsShow = details.data?.show;
    const show: MediaHeadData | null = detailsShow
      ? {
          title: detailsShow.name,
          year: unwrapInt(detailsShow.premiere_year),
          overview: unwrapString(detailsShow.overview),
        }
      : null;

    // Resolved here so the page paints complete.
    const seasons = details.data?.seasons ?? [];
    if (seasons.length === 0) return { show };

    const selected =
      season != null && seasons.some(s => s.season_number === season)
        ? season
        : seasons[0].season_number;

    if (season != null && season !== selected) {
      throw redirect({
        to: "/tv-shows/$id",
        params,
        search: { season: selected },
        replace: true,
      });
    }

    await loadOnEntry(cause, [
      context.queryClient.query({
        ...showSeasonEpisodesQueryOpts(showId, selected),
        staleTime: "static",
      }),
    ]);

    return { show };
  },
  head: ({ loaderData }) => showHead(loaderData?.show),
  pendingComponent: ShowDetailsSkeleton,
  component: ShowDetailsPage,
});

function showCastToCastSection(
  cast: ShowDetailsDataType["cast"],
): CastSectionItem[] {
  // credit_id: TMDB can give one artist several roles on a show.
  return cast.map(c => ({
    key: c.credit_id,
    personId: c.tmdb_id,
    name: c.artist_name,
    character: c.character,
    profilePath: unwrapString(c.artist_profile),
    episodeCount: c.episode_count,
  }));
}

// The router's pending view and the guard's, so they cannot drift (§3.4).
function ShowDetailsSkeleton() {
  return (
    <DetailSkeleton label="Loading show details" withActions>
      <ShowSeasonsSectionPlaceholder />
    </DetailSkeleton>
  );
}

function ShowDetailsPage() {
  const { id } = Route.useParams();
  const showId = parseRouteId(id);

  // A malformed id disables the query (zero sentinel): straight to not-found.
  const { data, isPending, isError, refetch } = useQuery(
    showDetailsQueryOpts(showId ?? 0),
  );

  const payload = data?.data;
  const show = payload?.show;

  return (
    <MediaDetailGuard
      onRetry={() => void refetch()}
      id={showId}
      noun="show"
      back="shows"
      isPending={isPending}
      isError={isError}
      data={data}
      payload={show && payload ? payload : null}
      skeleton={<ShowDetailsSkeleton />}
    >
      {(loaded, id) => <ShowDetailsContent key={id} showId={id} payload={loaded} />}
    </MediaDetailGuard>
  );
}

function ShowDetailsContent({
  showId,
  payload,
}: {
  showId: number;
  payload: ShowDetailsDataType;
}) {
  const { season } = Route.useSearch();
  const navigate = useNavigate({ from: Route.fullPath });
  const { data: userData } = useQuery(authUserQueryOpts());
  const isAdmin = authUserFrom(userData)?.is_admin === true;

  const {
    show,
    seasons,
    cast,
    crew,
    creators,
    genres,
    networks,
    production_companies,
    extra_videos,
  } = payload;

  const selectedSeason =
    season != null && seasons.some(s => s.season_number === season)
      ? season
      : (seasons[0]?.season_number ?? 0);

  const posterPath = unwrapString(show.poster_path);
  const backdropPath = unwrapString(show.backdrop_path);
  const overview = unwrapString(show.overview);
  const tagline = unwrapString(show.tagline);
  const firstAirDate = unwrapString(show.first_air_date);
  const lastAirDate = unwrapString(show.last_air_date);
  const premiereYear = unwrapInt(show.premiere_year);
  const certificationLabel = trimmedOrNull(unwrapString(show.certification));
  const voteAverage = unwrapFloat(show.vote_average);

  const posterUrl = buildTmdbImageUrl(posterPath, TMDB_POSTER_SIZE);
  const backdropUrl = buildTmdbImageUrl(backdropPath, TMDB_BACKDROP_SIZE);

  const castForSection = showCastToCastSection(cast);
  const youtubeExtraVideos = prepareYouTubeExtrasForDisplay(extra_videos);

  // TMDB's counts cover the numbered run only.
  const numberedSeasons = seasons.filter(s => s.season_number > 0);
  const availableEpisodeCount = numberedSeasons.reduce(
    (total, s) => total + s.available_episode_count,
    0,
  );

  return (
    <article aria-labelledby="show-title" className="w-full min-w-0 pb-6 sm:pb-10">
      <DetailSkipLinks
        titleHref="#show-title"
        titleLabel="Skip to show info"
        sections={[
          { href: "#overview-heading", label: "Skip to overview" },
          seasons.length > 0 && {
            href: "#seasons-heading",
            label: "Skip to seasons",
          },
          (creators.length > 0 || crew.length > 0) && {
            href: "#crew-heading",
            label: crewSectionLabels(creators.length > 0).skipLabel,
          },
          castForSection.length > 0 && {
            href: "#cast-heading",
            label: "Skip to cast",
          },
          youtubeExtraVideos.length > 0 && {
            href: "#extra-videos-heading",
            label: "Skip to extra videos",
          },
          { href: "#details-heading", label: "Skip to about" },
        ]}
      />

      <DetailHero
        backdropUrl={backdropUrl}
        posterUrl={posterUrl}
        posterAlt={`Poster for ${show.name}`}
        placeholderIcon={Tv}
        titleId="show-title"
        title={show.name}
        year={premiereYear}
        dateTime={firstAirDate}
        tagline={tagline}
        genres={genres}
        metadataSlot={
          <ShowDetailsMetadataChips
            tmdbVoteAverage={voteAverage}
            certificationLabel={certificationLabel}
            status={unwrapString(show.status)}
            firstAirDate={firstAirDate}
            lastAirDate={lastAirDate}
            seasonCount={numberedSeasons.length}
            tmdbSeasonCount={unwrapInt(show.tmdb_season_count)}
            availableEpisodeCount={availableEpisodeCount}
            tmdbEpisodeCount={unwrapInt(show.tmdb_episode_count)}
          />
        }
        actionsSlot={
          seasons.length > 0 && (
            <ShowDetailsHeroActions
              showId={showId}
              selectedSeason={selectedSeason}
            />
          )
        }
      />

      <div
        className={cn(
          DETAIL_PAGE_CONTENT_ENTER_CLASS,
          "delay-150 motion-reduce:delay-0",
        )}
      >
        <OverviewSection overview={overview} />

        <ShowSeasonsSection
          showId={showId}
          seasons={seasons}
          selectedSeason={selectedSeason}
          onSelectSeason={seasonNumber => {
            void navigate({
              search: { season: seasonNumber },
              replace: true,
            });
          }}
          isAdmin={isAdmin}
        />

        <ShowCrewSection creators={creators} crew={crew} />

        {castForSection.length > 0 && <CastSection cast={castForSection} />}

        <ExtraVideosSection
          videos={youtubeExtraVideos}
          returnTo={
            seasons.length > 0
              ? `/tv-shows/${showId}?season=${selectedSeason}`
              : `/tv-shows/${showId}`
          }
        />

        <ShowAboutSection
          name={show.name}
          originalName={unwrapString(show.original_name)}
          status={unwrapString(show.status)}
          type={unwrapString(show.type)}
          language={unwrapString(show.language)}
          firstAirDate={firstAirDate}
          lastAirDate={lastAirDate}
          networks={networks}
          companies={production_companies}
        />
      </div>
    </article>
  );
}
