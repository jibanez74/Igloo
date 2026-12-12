import { Skeleton } from "@/components/ui/skeleton";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import ScrollRail from "@/components/shared/ScrollRail";
import ShowSeasonEpisodeList, {
  EpisodeRowsPlaceholder,
} from "@/components/shows/ShowSeasonEpisodeList";
import {
  DETAIL_RAIL_HEADING_CLASS,
  LIBRARY_TAB_TRIGGER_CLASS,
} from "@/lib/constants";
import { seasonLabel } from "@/lib/format";
import { cn } from "@/lib/utils";
import type { ShowSeasonSummaryType } from "@/types/shows";

type ShowSeasonsSectionProps = {
  showId: number;
  seasons: ShowSeasonSummaryType[];
  selectedSeason: number;
  onSelectSeason: (seasonNumber: number) => void;
  isAdmin: boolean;
};

export default function ShowSeasonsSection({
  showId,
  seasons,
  selectedSeason,
  onSelectSeason,
  isAdmin,
}: ShowSeasonsSectionProps) {
  if (seasons.length === 0) return null;

  return (
    <section className="mt-8 sm:mt-10" aria-labelledby="seasons-heading">
      <h2
        id="seasons-heading"
        tabIndex={-1}
        className={DETAIL_RAIL_HEADING_CLASS}
      >
        Seasons
      </h2>

      {/* The episode list is the tabpanel every tab points at. */}
      <Tabs
        value={String(selectedSeason)}
        onValueChange={value => onSelectSeason(Number(value))}
      >
        {/* Scrolls rather than wraps (twenty seasons would push the list off
           screen). TabsList stays the rail's direct child for the Radix
           wiring. */}
        <ScrollRail label="seasons" className="pb-1" edgeInsetClassName="bottom-1">
          <TabsList className="h-auto w-max justify-start" aria-label="Seasons">
            {seasons.map(season => (
              <TabsTrigger
                key={season.id}
                value={String(season.season_number)}
                className={cn(LIBRARY_TAB_TRIGGER_CLASS, "flex-none")}
              >
                {seasonLabel(season.season_number)}
              </TabsTrigger>
            ))}
          </TabsList>
        </ScrollRail>

        <TabsContent value={String(selectedSeason)}>
          <ShowSeasonEpisodeList
            showId={showId}
            seasonNumber={selectedSeason}
            isAdmin={isAdmin}
          />
        </TabsContent>
      </Tabs>
    </section>
  );
}

export function ShowSeasonsSectionPlaceholder() {
  return (
    <div className="mt-8 space-y-4 sm:mt-10" aria-hidden="true">
      <Skeleton className="h-7 w-32 sm:h-8" />
      <Skeleton className="h-12 w-72 max-w-full rounded-lg" />
      <div className="mt-4">
        <EpisodeRowsPlaceholder />
      </div>
    </div>
  );
}
