import { CalendarRange, Film, Layers } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import TmdbScoreBadge from "@/components/shared/TmdbScoreBadge";
import { catalogYear, pluralize } from "@/lib/format";

type ShowDetailsMetadataChipsProps = {
  tmdbVoteAverage: number | null;
  certificationLabel: string | null;
  status: string | null;
  firstAirDate: string | null;
  lastAirDate: string | null;
  seasonCount: number;
  tmdbSeasonCount: number | null;
  availableEpisodeCount: number;
  tmdbEpisodeCount: number | null;
};

/** Never an `aria-label` on the list item: its role does not support one. */
export default function ShowDetailsMetadataChips({
  tmdbVoteAverage,
  certificationLabel,
  status,
  firstAirDate,
  lastAirDate,
  seasonCount,
  tmdbSeasonCount,
  availableEpisodeCount,
  tmdbEpisodeCount,
}: ShowDetailsMetadataChipsProps) {
  const seasonsPartial = tmdbSeasonCount != null && tmdbSeasonCount > seasonCount;
  const seasonsText = seasonsPartial
    ? `${seasonCount} of ${pluralize(tmdbSeasonCount, "season")}`
    : pluralize(seasonCount, "season");

  const episodesPartial =
    tmdbEpisodeCount != null && tmdbEpisodeCount > availableEpisodeCount;
  const episodesText = episodesPartial
    ? `${availableEpisodeCount} of ${pluralize(tmdbEpisodeCount, "episode")}`
    : pluralize(availableEpisodeCount, "episode");

  // Not `new Date`: a date-only value parses at UTC midnight, a year early west
  // of UTC in January.
  const firstYear = catalogYear(firstAirDate);
  const lastYear = catalogYear(lastAirDate);
  const spansYears = lastYear != null && lastYear !== firstYear;
  const airRange =
    firstYear != null
      ? spansYears
        ? `${firstYear}–${lastYear}`
        : String(firstYear)
      : null;
  const spokenAirRange = spansYears
    ? `Aired ${firstYear} to ${lastYear}`
    : `Aired ${firstYear}`;

  return (
    <ul
      className="mt-4 flex list-none flex-wrap items-center justify-center gap-2 sm:gap-3 lg:justify-start"
      aria-label="Show details"
    >
      {tmdbVoteAverage != null && tmdbVoteAverage > 0 && (
        <li>
          <TmdbScoreBadge score={tmdbVoteAverage} />
        </li>
      )}
      {certificationLabel && (
        <li>
          <Badge
            variant="over-media"
            size="lg"
            className="font-semibold"
          >
            <span className="sr-only">{`Rated ${certificationLabel}`}</span>
            <span aria-hidden="true">{certificationLabel}</span>
          </Badge>
        </li>
      )}
      {status && (
        <li>
          <Badge variant="over-media" size="lg">
            <span className="sr-only">{`Series status: ${status}`}</span>
            <span aria-hidden="true">{status}</span>
          </Badge>
        </li>
      )}
      <li className="flex items-center gap-1.5 text-white/80">
        <Layers className="size-4" aria-hidden="true" />
        <span className="sr-only">
          {seasonsPartial
            ? `${seasonsText} available in this library`
            : `${seasonsText} in this library`}
        </span>
        <span aria-hidden="true">{seasonsText}</span>
      </li>
      <li className="flex items-center gap-1.5 text-white/80">
        <Film className="size-4" aria-hidden="true" />
        <span className="sr-only">
          {episodesPartial
            ? `${episodesText} available in this library`
            : `${episodesText} in this library`}
        </span>
        <span aria-hidden="true">{episodesText}</span>
      </li>
      {airRange && (
        <li className="flex items-center gap-1.5 text-white/80">
          <CalendarRange className="size-4" aria-hidden="true" />
          <span className="sr-only">{spokenAirRange}</span>
          <span aria-hidden="true">{airRange}</span>
        </li>
      )}
    </ul>
  );
}
