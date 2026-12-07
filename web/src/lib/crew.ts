import type { LibraryMovieCrewType } from "@/types/movies";

const KEY_CREW_WRITERS_CAP = 3;

export function movieKeyCrew(crew: LibraryMovieCrewType[]) {
  return {
    director: crew.find(c => c.job === "Director"),
    writers: crew
      .filter(c => c.department === "Writing")
      .slice(0, KEY_CREW_WRITERS_CAP),
  };
}

export function movieHasKeyCrew(crew: LibraryMovieCrewType[]) {
  const { director, writers } = movieKeyCrew(crew);
  return Boolean(director) || writers.length > 0;
}

/** The heading and its skip link read the same word, so both come from here. */
export function crewSectionLabels(hasKeyCrew: boolean) {
  return hasKeyCrew
    ? { heading: "Key Crew", skipLabel: "Skip to key crew" }
    : { heading: "Crew", skipLabel: "Skip to crew" };
}
