import { TMDB_STILL_SIZE } from "@/lib/constants";
import { episodeCode } from "@/lib/format";
import { unwrapFloat, unwrapString } from "@/lib/nullable";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import { hasEligibleResumeProgress } from "@/lib/video-playback";
import type { ShowEpisodeType, ShowEpisodeUpNextType } from "@/types/shows";

type EpisodeResumeProgress = {
  progressSec: number;
  durationSec: number;
};

/** Same eligibility rule as the movie hero and the resume dialog. */
export function episodeResumeProgress(
  episode: Pick<ShowEpisodeType, "progress_sec" | "duration_sec" | "watched">,
): EpisodeResumeProgress | null {
  if (episode.watched) return null;

  const progressSec = unwrapFloat(episode.progress_sec);
  const durationSec = unwrapFloat(episode.duration_sec);
  if (
    progressSec === null ||
    durationSec === null ||
    !hasEligibleResumeProgress(progressSec, durationSec)
  ) {
    return null;
  }

  return { progressSec, durationSec };
}

type EpisodeUpNextPresentation = {
  title: string;
  stillUrl: string | null;
  resume: boolean;
  startSec: number;
};

export function episodeUpNextPresentation(
  episode: ShowEpisodeUpNextType,
): EpisodeUpNextPresentation {
  const resume = episodeResumeProgress(episode);

  return {
    title: `${episodeCode(episode.season_number, episode.episode_number)} · ${episode.name}`,
    stillUrl: buildTmdbImageUrl(
      unwrapString(episode.still_path),
      TMDB_STILL_SIZE,
    ),
    resume: resume !== null,
    startSec: Math.floor(resume?.progressSec ?? 0),
  };
}

type SeasonPlayTarget = {
  episode: ShowEpisodeType;
  resume: boolean;
};

/** First resumable, else first unwatched, else first episode. */
export function seasonPlayTarget(
  episodes: ShowEpisodeType[],
): SeasonPlayTarget | null {
  if (episodes.length === 0) return null;

  const inProgress = episodes.find(
    (episode) => episodeResumeProgress(episode) !== null,
  );
  if (inProgress) return { episode: inProgress, resume: true };

  const unwatched = episodes.find((episode) => !episode.watched);
  return { episode: unwatched ?? episodes[0], resume: false };
}
