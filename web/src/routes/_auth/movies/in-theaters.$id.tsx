import type { ComponentProps } from "react";
import { createFileRoute, Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Film, Play } from "lucide-react";
import { movieDetailsQueryOpts } from "@/lib/query-opts";
import {
  DETAIL_PAGE_CONTENT_ENTER_CLASS,
  TMDB_BACKDROP_SIZE,
  TMDB_POSTER_SIZE,
} from "@/lib/constants";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import { pickTmdbCertification } from "@/lib/tmdb-certification";
import { parseRouteId } from "@/lib/route-id";
import { crewSectionLabels, movieHasKeyCrew } from "@/lib/crew";
import {
  catalogYear,
  formatRuntimeMinutes,
  prepareYouTubeExtrasForDisplay,
} from "@/lib/format";
import { movieHead } from "@/lib/route-head";
import MediaDetailGuard from "@/components/shared/MediaDetailGuard";
import DetailSkeleton from "@/components/shared/DetailSkeleton";
import CastSection from "@/components/shared/CastSection";
import DetailHero from "@/components/shared/DetailHero";
import DetailSkipLinks from "@/components/shared/DetailSkipLinks";
import MovieDetailsMetadataChips from "@/components/movies/MovieDetailsMetadataChips";
import OverviewSection from "@/components/shared/OverviewSection";
import MovieKeyCrewSection from "@/components/movies/MovieKeyCrewSection";
import MovieAboutSection from "@/components/movies/MovieAboutSection";
import ExtraVideosSection from "@/components/shared/ExtraVideosSection";
import { buttonVariants } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import type {
  CrewMemberType,
  LibraryMovieCrewType,
  LibraryMovieProductionCompanyType,
  MovieDetailsType,
} from "@/types/movies";

export const Route = createFileRoute("/_auth/movies/in-theaters/$id")({
  // Loaded up front so the head has the title. A failure envelope (TMDB not
  // configured, unknown id) is cached like before and the page's guard
  // renders it; a malformed id never reaches TMDB.
  loader: async ({ context, params }) => {
    const movieId = parseRouteId(params.id);
    if (movieId == null) return { movie: null };

    const res = await context.queryClient.query({
      ...movieDetailsQueryOpts(movieId),
      staleTime: "static",
    });
    const movie = res.error ? null : res.data.movie;

    return {
      movie: movie
        ? {
            title: movie.title,
            year: catalogYear(movie.release_date),
            overview: movie.overview || null,
          }
        : null,
    };
  },
  head: ({ loaderData }) => movieHead(loaderData?.movie),
  pendingComponent: MovieDetailsSkeleton,
  component: MovieDetailsPage,
});

function tmdbCrewToLibraryCrew(
  crew: CrewMemberType[],
): LibraryMovieCrewType[] {
  return crew.map((c, index) => ({
    id: index,
    tmdb_id: c.id,
    job: c.job,
    department: c.department,
    artist_name: c.name,
  }));
}

// TMDB's own videos, not library extras: their type and site are TMDB's
// strings ("Trailer", "YouTube"), which the library contract narrows to its
// own enums. The extras section reads them case-insensitively either way.
type TheaterExtraVideo = ComponentProps<typeof ExtraVideosSection>["videos"][number];

function tmdbYouTubeResultsToExtras(
  results: NonNullable<MovieDetailsType["videos"]["results"]>,
): TheaterExtraVideo[] {
  const mapped: TheaterExtraVideo[] = [];
  let id = 1;
  for (const v of results) {
    if (v.site !== "YouTube") {
      continue;
    }

    mapped.push({
      id,
      title: v.name,
      key: v.key,
      type: v.type,
      site: v.site,
    });
    id += 1;
  }

  return prepareYouTubeExtrasForDisplay(mapped);
}

function tmdbProductionCompaniesToLibrary(
  companies: NonNullable<MovieDetailsType["production_companies"]>,
): LibraryMovieProductionCompanyType[] {
  return companies.map(pc => ({ id: pc.id, name: pc.name }));
}

// One skeleton serves the router's pending view, while the loader waits, and
// the guard's, so the two cannot drift apart (design-system §3.4).
function MovieDetailsSkeleton() {
  return <DetailSkeleton label="Loading movie details" withActions />;
}

function MovieDetailsPage() {
  const { id } = Route.useParams();
  const movieId = parseRouteId(id);

  const { data, isPending, isError, refetch } = useQuery({
    ...movieDetailsQueryOpts(movieId ?? 0),
    enabled: movieId != null,
  });
  const movie = data?.data?.movie;

  // A malformed id never reaches TMDB: the query stays disabled and the page
  // goes straight to not-found rather than sitting on a skeleton.
  return (
    <MediaDetailGuard
      onRetry={() => void refetch()}
      id={movieId}
      noun="movie"
      back="home"
      isPending={isPending}
      isError={isError}
      data={data}
      payload={movie ?? null}
      skeleton={<MovieDetailsSkeleton />}
    >
      {loaded => <MovieDetailsContent movie={loaded} />}
    </MediaDetailGuard>
  );
}

function MovieDetailsContent({ movie }: { movie: MovieDetailsType }) {
  const backdropUrl = buildTmdbImageUrl(
    movie.backdrop_path,
    TMDB_BACKDROP_SIZE,
  );
  const posterUrl = buildTmdbImageUrl(movie.poster_path, TMDB_POSTER_SIZE);

  const releaseDateStr = movie.release_date || null;
  const releaseYear = catalogYear(releaseDateStr);

  const runtime = formatRuntimeMinutes(movie.runtime);
  const certificationLabel = pickTmdbCertification(movie.release_dates);

  const trailer = movie.videos?.results?.find(
    v => v.type === "Trailer" && v.site === "YouTube",
  );

  const crewForSection = tmdbCrewToLibraryCrew(
    movie.credits?.crew ?? [],
  );
  const castList = (movie.credits?.cast ?? []).map((c, index) => ({
    key: String(index),
    personId: c.id,
    name: c.name,
    character: c.character,
    profilePath: c.profile_path ?? null,
  }));
  const youtubeExtraVideos = tmdbYouTubeResultsToExtras(
    movie.videos?.results ?? [],
  );
  const productionCompanies = tmdbProductionCompaniesToLibrary(
    movie.production_companies ?? [],
  );

  const genresForList =
    movie.genres?.map(g => ({ id: g.id, tag: g.name })) ?? [];

  const trailerReturnPath = `/movies/in-theaters/${movie.id}`;

  return (
    <article
      aria-labelledby="movie-title"
      className="w-full min-w-0 pb-6 sm:pb-10"
    >
      <DetailSkipLinks
        titleHref="#movie-title"
        titleLabel="Skip to movie info"
        sections={[
          { href: "#overview-heading", label: "Skip to overview" },
          crewForSection.length > 0 && {
            href: "#crew-heading",
            label: crewSectionLabels(movieHasKeyCrew(crewForSection)).skipLabel,
          },
          castList.length > 0 && { href: "#cast-heading", label: "Skip to cast" },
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
        posterAlt={`Movie poster for ${movie.title}`}
        placeholderIcon={Film}
        titleId="movie-title"
        title={movie.title}
        year={releaseYear}
        dateTime={releaseDateStr}
        tagline={movie.tagline || null}
        genres={genresForList}
        metadataSlot={
          <MovieDetailsMetadataChips
            certificationLabel={certificationLabel}
            runtime={runtime}
            runTimeMins={movie.runtime ?? null}
            releaseDateStr={releaseDateStr}
            tmdbVoteAverage={
              movie.vote_average > 0 ? movie.vote_average : null
            }
          />
        }
        actionsSlot={
          trailer ? (
            <div className="mt-6 flex flex-wrap items-center justify-center gap-2 sm:gap-3 lg:justify-start">
              <Link
                to="/trailer"
                search={{
                  mediaType: "movie",
                  tmdbId: movie.id,
                  returnTo: trailerReturnPath,
                }}
                mask={{
                  to: "/movies/in-theaters/$id",
                  params: { id: String(movie.id) },
                }}
                className={cn(
                  buttonVariants({ variant: "accent", size: "xl" }),
                  "min-w-34 touch-manipulation sm:min-w-0",
                )}
              >
                <Play className="size-4 fill-current" aria-hidden="true" />
                Play Trailer
              </Link>
            </div>
          ) : undefined
        }
      />

      <div
        className={cn(
          DETAIL_PAGE_CONTENT_ENTER_CLASS,
          "delay-150 motion-reduce:delay-0",
        )}
      >
        <OverviewSection overview={movie.overview || null} />
        <MovieKeyCrewSection crew={crewForSection} />

        {castList.length > 0 && <CastSection cast={castList} />}

        <ExtraVideosSection
          videos={youtubeExtraVideos}
          returnTo={trailerReturnPath}
        />

        <MovieAboutSection
          movieTitle={movie.title}
          status={movie.status || null}
          language={movie.original_language || null}
          budget={movie.budget}
          revenue={movie.revenue}
          companies={productionCompanies}
        />
      </div>
    </article>
  );
}
