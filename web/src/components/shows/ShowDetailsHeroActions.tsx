import { Skeleton } from "@/components/ui/skeleton";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { Play } from "lucide-react";
import { buttonVariants } from "@/components/ui/button";
import { seasonPlayTarget } from "@/lib/episode-playback";
import { episodeCode } from "@/lib/format";
import { showSeasonEpisodesQueryOpts } from "@/lib/query-opts";
import { cn } from "@/lib/utils";

const ACTIONS_ROW_CLASS =
  "mt-6 flex flex-wrap items-center justify-center gap-2 sm:gap-3 lg:justify-start";

type ShowDetailsHeroActionsProps = {
  showId: number;
  selectedSeason: number;
};

/**
 * Reads the season query the list renders from, so it agrees with the rows.
 * While the season loads it holds the button's place, so the hero does not
 * grow.
 */
export default function ShowDetailsHeroActions({
  showId,
  selectedSeason,
}: ShowDetailsHeroActionsProps) {
  const { data, isPending } = useQuery(
    showSeasonEpisodesQueryOpts(showId, selectedSeason),
  );
  if (isPending) {
    return (
      <div className={ACTIONS_ROW_CLASS} aria-hidden="true">
        <Skeleton
          pulse
          className="h-11 flex-1 rounded-md sm:w-36 sm:flex-none"
        />
      </div>
    );
  }

  const episodes = data && !data.error ? data.data.episodes : [];
  const target = seasonPlayTarget(episodes);
  if (!target) return null;

  const code = episodeCode(selectedSeason, target.episode.episode_number);
  const verb = target.resume ? "Resume" : "Play";

  return (
    <div className={ACTIONS_ROW_CLASS}>
      <Link
        to="/tv-shows/$id/episodes/$episodeId/play"
        params={{ id: String(showId), episodeId: String(target.episode.id) }}
        search={{ start: 0, audio_track: 0 }}
        className={cn(
          buttonVariants({ variant: "accent", size: "xl" }),
          "flex-1 touch-manipulation sm:flex-none",
        )}
        aria-label={`${verb} ${code} ${target.episode.name}`}
      >
        <Play className="size-4 fill-current" aria-hidden="true" />
        {verb} {code}
      </Link>
    </div>
  );
}
