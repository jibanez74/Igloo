import { useState } from "react";
import { createFileRoute } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { Film } from "lucide-react";
import {
  authUserFrom,
  authUserQueryOpts,
  libraryMovieDetailsQueryOpts,
  movieLikeStatusQueryOpts,
  movieTechnicalDetailsQueryOpts,
  movieWatchProgressQueryOpts,
  playbackSettingsFromResponse,
  playbackSettingsQueryOpts,
} from "@/lib/query-opts";
import {
  DETAIL_PAGE_CONTENT_ENTER_CLASS,
  TMDB_BACKDROP_SIZE,
  TMDB_POSTER_SIZE,
} from "@/lib/constants";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import {
  catalogYear,
  formatRuntimeMinutes,
  prepareYouTubeExtrasForDisplay,
} from "@/lib/format";
import { parseRouteId } from "@/lib/route-id";
import { crewSectionLabels, movieHasKeyCrew } from "@/lib/crew";
import { movieHead, type MediaHeadData } from "@/lib/route-head";
import {
  trimmedOrNull,
  unwrapFloat,
  unwrapInt,
  unwrapString,
} from "@/lib/nullable";
import MediaDetailGuard from "@/components/shared/MediaDetailGuard";
import DetailSkeleton from "@/components/shared/DetailSkeleton";
import CastSection from "@/components/shared/CastSection";
import DetailHero from "@/components/shared/DetailHero";
import DetailSkipLinks from "@/components/shared/DetailSkipLinks";
import MovieDetailsMetadataChips from "@/components/movies/MovieDetailsMetadataChips";
import MovieDetailsHeroActions from "@/components/movies/MovieDetailsHeroActions";
import MovieDetailsResumeProgress from "@/components/movies/MovieDetailsResumeProgress";
import OverviewSection from "@/components/shared/OverviewSection";
import MovieKeyCrewSection from "@/components/movies/MovieKeyCrewSection";
import MovieAboutSection from "@/components/movies/MovieAboutSection";
import ExtraVideosSection from "@/components/shared/ExtraVideosSection";
import MovieChaptersSection from "@/components/movies/MovieChaptersSection";
import {
  getAvailableModes,
  getPrimaryVideoStream,
  playbackDefaultsInput,
  resolvePlaybackSettings
} from "@/lib/playback";
import { useDevicePlaybackPreferences } from "@/hooks/useDevicePlaybackPreferences";
import { deriveMediaCapabilityBadges } from "@/lib/media-capabilities";
import type { PlaybackSettings } from "@/types/playback";
import { cn } from "@/lib/utils";
import type {
  LibraryMovieDetailsMovieType,
  LibraryMovieDetailsResponse,
} from "@/types/movies";
import type { CastSectionItem } from "@/components/shared/CastSection";

// The stored year, else the release date's; the page and its head both show it.
function movieReleaseYear(movie: LibraryMovieDetailsMovieType) {
  return (
    unwrapInt(movie.year) ?? catalogYear(unwrapString(movie.release_date))
  );
}

export const Route = createFileRoute("/_auth/movies/$id/")({
  loader: async ({ context, params }) => {
    const movieId = parseRouteId(params.id);
    if (movieId == null) return { movie: null };

    const [details] = await Promise.all([
      context.queryClient.query({
        ...libraryMovieDetailsQueryOpts(movieId),
        staleTime: "static",
      }),
      context.queryClient.query({
        ...movieTechnicalDetailsQueryOpts(movieId),
        staleTime: "static",
      }),
      context.queryClient.query({
        ...movieLikeStatusQueryOpts(movieId),
        staleTime: "static",
      }),
      context.queryClient.query({
        ...movieWatchProgressQueryOpts(movieId),
        staleTime: "static",
      }),
      // The Play link's default mode reads the server's playback settings.
      context.queryClient.query({
        ...playbackSettingsQueryOpts(),
        staleTime: "static",
      }),
    ]);

    const movie = details.error ? null : details.data.movie;
    const headData: MediaHeadData | null = movie
      ? {
          title: movie.title,
          year: movieReleaseYear(movie),
          overview: unwrapString(movie.overview),
        }
      : null;

    return { movie: headData };
  },
  head: ({ loaderData }) => movieHead(loaderData?.movie),
  pendingComponent: MovieDetailsSkeleton,
  component: MovieDetailsPage,
});

function libraryCastToCastSection(
  cast: LibraryMovieDetailsResponse["cast"],
): CastSectionItem[] {
  return cast.map(c => ({
    key: String(c.id),
    personId: c.tmdb_id,
    name: c.artist_name,
    character: c.character,
    profilePath: unwrapString(c.artist_profile),
  }));
}

// One skeleton serves the router's pending view, while the loader waits, and
// the guard's, so the two cannot drift apart (design-system §3.4).
function MovieDetailsSkeleton() {
  return <DetailSkeleton label="Loading movie details" withActions />;
}

function MovieDetailsPage() {
  const { id } = Route.useParams();
  const movieId = parseRouteId(id);

  // A malformed id never reaches the API: the query options disable
  // themselves for the zero sentinel, and the page goes straight to
  // not-found rather than sitting on a skeleton.
  const { data, isPending, isError, refetch } = useQuery(
    libraryMovieDetailsQueryOpts(movieId ?? 0),
  );

  const payload = data?.data;
  const movie = payload?.movie;

  return (
    <MediaDetailGuard
      onRetry={() => void refetch()}
      id={movieId}
      noun="movie"
      back="movies"
      isPending={isPending}
      isError={isError}
      data={data}
      payload={movie && payload ? payload : null}
      skeleton={<MovieDetailsSkeleton />}
    >
      {(loaded, id) => (
        <LibraryMovieDetailsContent key={id} movieId={id} payload={loaded} />
      )}
    </MediaDetailGuard>
  );
}

function LibraryMovieDetailsContent({
  movieId,
  payload,
}: {
  movieId: number;
  payload: LibraryMovieDetailsResponse;
}) {
  const [technicalDetailsOpen, setTechnicalDetailsOpen] = useState(false);
  const [playbackSettingsOpen, setPlaybackSettingsOpen] = useState(false);
  const [editOpen, setEditOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const { data: techData } = useQuery(movieTechnicalDetailsQueryOpts(movieId));
  const { data: userData } = useQuery(authUserQueryOpts());
  const user = authUserFrom(userData);
  const { data: playbackSettingsData } = useQuery(playbackSettingsQueryOpts());
  const serverPlaybackSettings =
    playbackSettingsFromResponse(playbackSettingsData);
  const devicePrefs = useDevicePlaybackPreferences(user?.id ?? 0);
  const userPlaybackPrefs = playbackDefaultsInput(
    devicePrefs,
    serverPlaybackSettings,
  );
  const videoStreams = techData?.data?.video_streams ?? [];
  const audioStreams = techData?.data?.audio_streams ?? [];
  const chapters = techData?.data?.chapters ?? [];
  const subtitleStreams = techData?.data?.subtitles ?? [];
  const videoStream = getPrimaryVideoStream(videoStreams);
  const mimeType = techData?.data?.movie?.mime_type;
  const availableModes = getAvailableModes({
    video: videoStream,
    videoStreamsLoaded: Boolean(techData?.data),
    audioStreams,
    mimeType: mimeType ?? undefined,
    maxTranscodeHeight: serverPlaybackSettings?.max_transcode_height,
  });
  const smartDefault: PlaybackSettings = resolvePlaybackSettings(
    null,
    availableModes,
    audioStreams,
    subtitleStreams,
    userPlaybackPrefs,
  );

  // Null until the user saves the Playback Settings dialog. Before a save the
  // play link tracks the smart default as queries load; after a save the
  // choice is only re-resolved against the current streams, never replaced.
  const [savedSettings, setSavedSettings] = useState<PlaybackSettings | null>(
    null,
  );
  const playbackSettings =
    savedSettings === null
      ? smartDefault
      : resolvePlaybackSettings(
          savedSettings,
          availableModes,
          audioStreams,
          subtitleStreams,
          userPlaybackPrefs,
        );

  const { movie, cast, crew, genres, production_companies, extra_videos } =
    payload;

  const youtubeExtraVideos = prepareYouTubeExtrasForDisplay(extra_videos);

  const posterPath = unwrapString(movie.poster_path);
  const backdropPath = unwrapString(movie.backdrop_path);
  const tagLine = unwrapString(movie.tag_line);
  const releaseDateStr = unwrapString(movie.release_date);
  const overview = unwrapString(movie.overview);
  const runTimeMins = unwrapInt(movie.run_time);
  // critic_rating holds TMDB's vote_average (the scanner's only source for
  // it), so the hero shows it as the TMDB badge every other page uses.
  const tmdbVoteAverage = unwrapFloat(movie.critic_rating);
  const certification = unwrapString(movie.certification);
  const language = unwrapString(movie.language);
  const budget = unwrapFloat(movie.budget);
  const revenue = unwrapFloat(movie.revenue);

  const posterUrl = buildTmdbImageUrl(posterPath, TMDB_POSTER_SIZE);
  const backdropUrl = buildTmdbImageUrl(backdropPath, TMDB_BACKDROP_SIZE);

  const releaseYear = movieReleaseYear(movie);

  const runtime = formatRuntimeMinutes(runTimeMins);

  const castForSection = libraryCastToCastSection(cast);

  const certificationLabel = trimmedOrNull(certification);

  const capabilityBadges = deriveMediaCapabilityBadges(techData?.data);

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
          crew.length > 0 && {
            href: "#crew-heading",
            label: crewSectionLabels(movieHasKeyCrew(crew)).skipLabel,
          },
          castForSection.length > 0 && {
            href: "#cast-heading",
            label: "Skip to cast",
          },
          chapters.length > 0 && {
            href: "#chapters-heading",
            label: "Skip to chapters",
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
        posterAlt={`Movie poster for ${movie.title}`}
        placeholderIcon={Film}
        titleId="movie-title"
        title={movie.title}
        year={releaseYear}
        dateTime={releaseDateStr}
        tagline={tagLine}
        genres={genres}
        metadataSlot={
          <MovieDetailsMetadataChips
            tmdbVoteAverage={tmdbVoteAverage}
            certificationLabel={certificationLabel}
            runtime={runtime}
            runTimeMins={runTimeMins}
            releaseDateStr={releaseDateStr}
            capabilityBadges={capabilityBadges}
          />
        }
        progressSlot={<MovieDetailsResumeProgress movieId={movieId} />}
        actionsSlot={
          <MovieDetailsHeroActions
            movieId={movieId}
            movie={movie}
            movieTitle={movie.title}
            user={user}
            playbackSettings={playbackSettings}
            onPlaybackSettingsChange={setSavedSettings}
            playbackSettingsOpen={playbackSettingsOpen}
            onPlaybackSettingsOpenChange={setPlaybackSettingsOpen}
            technicalDetailsOpen={technicalDetailsOpen}
            onTechnicalDetailsOpenChange={setTechnicalDetailsOpen}
            editOpen={editOpen}
            onEditOpenChange={setEditOpen}
            deleteOpen={deleteOpen}
            onDeleteOpenChange={setDeleteOpen}
          />
        }
      />

      <div
        className={cn(
          DETAIL_PAGE_CONTENT_ENTER_CLASS,
          "delay-150 motion-reduce:delay-0",
        )}
      >
        <OverviewSection overview={overview} />
        <MovieKeyCrewSection crew={crew} />

        {castForSection.length > 0 && <CastSection cast={castForSection} />}

        <MovieChaptersSection
          chapters={chapters}
          movieId={movieId}
          playbackSettings={playbackSettings}
        />

        <ExtraVideosSection
          videos={youtubeExtraVideos}
          returnTo={`/movies/${movieId}`}
        />

        <MovieAboutSection
          movieTitle={movie.title}
          language={language}
          budget={budget}
          revenue={revenue}
          companies={production_companies}
        />
      </div>
    </article>
  );
}
