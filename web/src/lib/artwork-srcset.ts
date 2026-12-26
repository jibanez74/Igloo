import { TMDB_IMAGE_BASE } from "./constants";

// The card size each source stores, and its half: where the width stands in
// the URL, the smaller copy, and the two widths.
const SIZES = [
  { full: `${TMDB_IMAGE_BASE}/w500/`, small: `${TMDB_IMAGE_BASE}/w342/`, widths: [342, 500] },
  { full: "/640x640bb.jpg", small: "/320x320bb.jpg", host: ".mzstatic.com/", widths: [320, 640] },
  { full: "-500.jpg", small: "-250.jpg", host: "//coverartarchive.org/", widths: [250, 500] },
] as const;

/**
 * `srcset` for card artwork whose source also keeps a smaller copy. Undefined
 * for one that has a single size: Spotify, or a copy under `/api/static/`.
 */
export function artworkSrcSet(url: string): string | undefined {
  const source = SIZES.find(size =>
    "host" in size ? url.includes(size.host) && url.endsWith(size.full) : url.startsWith(size.full),
  );
  if (!source) return undefined;
  const [small, full] = source.widths;
  return `${url.replace(source.full, source.small)} ${small}w, ${url} ${full}w`;
}

/**
 * `auto` is the width the lazy image is laid out at. The rest is for browsers
 * without it: the widest card of the library and music grids.
 */
export const CARD_IMAGE_WIDTHS =
  "auto, (min-width: 1024px) 20vw, (min-width: 768px) 25vw, (min-width: 640px) 33.33vw, 50vw";

/** The width `DetailHero` draws its poster at. */
export const HERO_POSTER_WIDTHS = "(min-width: 40rem) 8rem, 7rem";
