import { noop, useQueryClient } from "@tanstack/react-query";
import { Tv } from "lucide-react";
import PosterCard from "@/components/shared/PosterCard";
import { TMDB_POSTER_SIZE } from "@/lib/constants";
import { showDetailsQueryOpts } from "@/lib/query-opts";
import { unwrapInt, unwrapString } from "@/lib/nullable";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";
import type { LatestShowType } from "@/types/shows";

type ShowCardProps = {
  show: LatestShowType;
};

// A show has nothing single to play, so no play link.
export default function ShowCard({ show }: ShowCardProps) {
  const { id, name, poster_path, premiere_year } = show;
  const queryClient = useQueryClient();

  const handlePrefetch = () =>
    queryClient.query(showDetailsQueryOpts(id)).catch(noop);

  const posterUrl = buildTmdbImageUrl(
    unwrapString(poster_path),
    TMDB_POSTER_SIZE,
  );

  const premiereYear = unwrapInt(premiere_year);
  const cardAriaLabel = premiereYear == null ? name : `${name} ${premiereYear}`;

  return (
    <PosterCard
      detailsLink={{ to: "/tv-shows/$id", params: { id: String(id) } }}
      posterUrl={posterUrl}
      fallbackIcon={Tv}
      title={name}
      subtitle={premiereYear == null ? undefined : String(premiereYear)}
      detailsLabel={cardAriaLabel}
      onPrefetch={handlePrefetch}
    />
  );
}
