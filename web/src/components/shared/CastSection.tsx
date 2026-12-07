import PersonLink from "@/components/shared/PersonLink";
import { User } from "lucide-react";
import ScrollRail from "@/components/shared/ScrollRail";
import {
  DETAIL_RAIL_HEADING_CLASS,
  FOCUS_VISIBLE_RING_CLASS,
  MOTION_MICRO_COLORS_CLASS,
  TMDB_PROFILE_SIZE,
} from "@/lib/constants";
import { pluralize } from "@/lib/format";
import { cn } from "@/lib/utils";
import { buildTmdbImageUrl } from "@/lib/tmdb-image-url";

/** One artist can have several roles on a show, so the key is explicit. */
export type CastSectionItem = {
  key: string;
  personId: number;
  name: string;
  character: string;
  profilePath: string | null;
  episodeCount?: number | null;
};

type CastSectionProps = {
  cast: CastSectionItem[];
};

const CAST_DISPLAY_LIMIT = 10;

export default function CastSection({ cast }: CastSectionProps) {
  if (!cast || cast.length === 0) {
    return null;
  }

  const displayedCast = cast.slice(0, CAST_DISPLAY_LIMIT);

  return (
    <section className="mt-8 sm:mt-10" aria-labelledby="cast-heading">
      <h2
        id="cast-heading"
        className={DETAIL_RAIL_HEADING_CLASS}
        tabIndex={-1}
      >
        Cast
      </h2>

      {displayedCast.length < cast.length && (
        <p className="sr-only">
          Showing {displayedCast.length} of {cast.length} cast members.
        </p>
      )}

      {/* list-none strips list semantics in Safari, hence the role. */}
      <ScrollRail label="cast" asChild>
        <ul
          tabIndex={0}
          className={cn("list-none gap-3 pb-4 sm:gap-4", FOCUS_VISIBLE_RING_CLASS)}
          role="list"
          aria-label={`Cast members, ${displayedCast.length} shown`}
        >
        {displayedCast.map(actor => {
          const episodeLabel =
            actor.episodeCount != null && actor.episodeCount > 0
              ? pluralize(actor.episodeCount, "episode")
              : null;

          return (
            <li
              key={actor.key}
              className={cn(
                MOTION_MICRO_COLORS_CLASS,
                "w-32 shrink-0 rounded-lg border border-primary/20 bg-muted/50 hover:border-primary/40",
              )}
            >
              <PersonLink
                personId={actor.personId}
                className="block overflow-hidden rounded-lg"
                label={
                  episodeLabel
                    ? `${actor.name} as ${actor.character}, ${episodeLabel}`
                    : `${actor.name} as ${actor.character}`
                }
              >
                {actor.profilePath ? (
                  // The link already speaks the name.
                  <img
                    src={buildTmdbImageUrl(actor.profilePath, TMDB_PROFILE_SIZE)}
                    alt=""
                    className="aspect-2/3 w-full object-cover"
                    loading="lazy"
                  />
                ) : (
                  <div
                    className="flex aspect-2/3 w-full items-center justify-center bg-accent"
                    role="img"
                    aria-label={`No photo available for ${actor.name}`}
                  >
                    <User
                      className="size-6 text-muted-foreground"
                      aria-hidden="true"
                    />
                  </div>
                )}
                <div className="p-2">
                  <p className="truncate text-sm font-semibold text-foreground">
                    {actor.name}
                  </p>
                  {/* The link above already speaks these. */}
                  <p
                    className="truncate text-xs text-muted-foreground"
                    aria-hidden="true"
                  >
                    {actor.character}
                  </p>
                  {episodeLabel && (
                    <p
                      className="truncate text-xs text-muted-foreground"
                      aria-hidden="true"
                    >
                      {episodeLabel}
                    </p>
                  )}
                </div>
              </PersonLink>
            </li>
          );
        })}
        </ul>
      </ScrollRail>
    </section>
  );
}
