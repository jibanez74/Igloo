import { noop, useQueryClient } from "@tanstack/react-query";
import { Tv } from "lucide-react";
import PosterCard from "@/components/shared/PosterCard";
import { TMDB_POSTER_SIZE } from "@/lib/constants";
import { episodeCode, watchProgressPercent } from "@/lib/format";
import { showDetailsQueryOpts } from "@/lib/query-opts";
import { unwrapString } from "@/lib/nullable";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import type { ContinueWatchingEpisodeItemType } from "@/types/home";

type ContinueWatchingEpisodeCardProps = {
  episode: ContinueWatchingEpisodeItemType;
};

/**
 * An in-progress episode in the home "Continue Watching" row. It wears the
 * show's poster so the row keeps one aspect ratio, and names the episode in the
 * subtitle. Play goes straight to the episode; where it starts is the player's
 * resume dialog to offer, exactly as it is for a movie.
 */
export default function ContinueWatchingEpisodeCard({
  episode,
}: ContinueWatchingEpisodeCardProps) {
  const queryClient = useQueryClient();

  const handlePrefetch = () =>
    queryClient.query(showDetailsQueryOpts(episode.show_id)).catch(noop);

  const code = episodeCode(episode.season_number, episode.episode_number);
  const subtitle = `${code} · ${episode.episode_name}`;
  const progressPct = watchProgressPercent(
    episode.progress_sec,
    episode.duration_sec,
  );

  const posterUrl = buildTmdbImageUrl(
    unwrapString(episode.poster_path),
    TMDB_POSTER_SIZE,
  );

  return (
    <PosterCard
      detailsLink={{
        to: "/tv-shows/$id",
        params: { id: String(episode.show_id) },
      }}
      playLink={{
        to: "/tv-shows/$id/episodes/$episodeId/play",
        params: {
          id: String(episode.show_id),
          episodeId: String(episode.id),
        },
      }}
      posterUrl={posterUrl}
      fallbackIcon={Tv}
      title={episode.title}
      subtitle={subtitle}
      detailsLabel={`${episode.title}, ${subtitle}, ${progressPct}% watched`}
      playLabel={`Resume ${episode.title} ${subtitle}`}
      watchProgress={{
        progressSec: episode.progress_sec,
        durationSec: episode.duration_sec,
      }}
      onPrefetch={handlePrefetch}
    />
  );
}
