import type { MovieDetailsType } from "@/types/movies";

/** Mirrors the server's `TmdbMovie.Certification()`: US first, else any. */
export function pickTmdbCertification(
  releaseDates: MovieDetailsType["release_dates"] | undefined,
): string | null {
  let firstCert: string | null = null;

  for (const result of releaseDates?.results ?? []) {
    for (const entry of result.release_dates ?? []) {
      const cert = entry.certification.trim();
      if (cert === "") {
        continue;
      }
      if (result.iso_3166_1 === "US") {
        return cert;
      }
      if (firstCert === null) {
        firstCert = cert;
      }
    }
  }

  return firstCert;
}
