import PersonLink from "@/components/shared/PersonLink";
import CrewDisclosure from "@/components/shared/CrewDisclosure";
import { DETAIL_SECTION_HEADING_CLASS } from "@/lib/constants";
import { crewSectionLabels } from "@/lib/crew";
import type { ShowCrewCreditType, ShowPersonType } from "@/types/shows";

type ShowCrewSectionProps = {
  creators: ShowPersonType[];
  crew: ShowCrewCreditType[];
};

/** Creators are billed first, then the aggregate crew behind a disclosure —
 *  the show analogue of the movie key-crew section. A show with crew but no
 *  creators has no billed summary, so its heading is "Crew". */
export default function ShowCrewSection({
  creators,
  crew,
}: ShowCrewSectionProps) {
  if (creators.length === 0 && crew.length === 0) return null;

  return (
    <section className="mt-6 text-left" aria-labelledby="crew-heading">
      <h2
        id="crew-heading"
        tabIndex={-1}
        className={DETAIL_SECTION_HEADING_CLASS}
      >
        {crewSectionLabels(creators.length > 0).heading}
      </h2>

      {creators.length > 0 && (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 sm:gap-6 md:grid-cols-3">
          {creators.map(creator => (
            <p key={creator.id} className="rounded-lg">
              <span className="block text-sm text-muted-foreground">
                Creator
              </span>
              <PersonLink personId={creator.tmdb_id} className="block font-semibold text-foreground">
                {creator.name}
              </PersonLink>
            </p>
          ))}
        </div>
      )}

      <CrewDisclosure
        credits={crew.map(c => ({
          key: c.credit_id,
          personId: c.tmdb_id,
          job: c.job,
          department: c.department,
          name: c.artist_name,
        }))}
      />
    </section>
  );
}
