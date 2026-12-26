import { APP_NAME } from "@/lib/constants";
import { seasonLabel } from "@/lib/format";
import type { ApiResponseType } from "@/types/api";

// Search results and link previews truncate around this length.
const DESCRIPTION_MAX_LENGTH = 160;

/** One line, cut between words: an overview or a biography runs to paragraphs. */
function clampDescription(text: string) {
  const line = text.replace(/\s+/g, " ").trim();
  if (line.length <= DESCRIPTION_MAX_LENGTH) return line;

  const cut = line.slice(0, DESCRIPTION_MAX_LENGTH - 1);
  // The character past the cut says whether its last word is whole.
  const lastSpace = line[cut.length] === " " ? cut.length : cut.lastIndexOf(" ");
  const clamped = cut.slice(0, lastSpace > 0 ? lastSpace : cut.length).trimEnd();
  // Without spaces the cut can fall inside a surrogate pair.
  return `${clamped.replace(/[\uD800-\uDBFF]$/, "")}…`;
}

export function documentTitle(title: string) {
  return `${title} - ${APP_NAME}`;
}

/**
 * Sets the description meta only when there is one, so a route without its
 * own keeps the parent's. Build static heads once at module level.
 */
export function routeHead(title: string, description?: string | null) {
  const content = clampDescription(description ?? "");
  return {
    meta: [
      { title: documentTitle(title) },
      ...(content ? [{ name: "description", content }] : []),
    ],
  };
}

/** Names a later page of a list; the first is the list itself. */
export function pagedTitle(title: string, page: number) {
  return page > 1 ? `${title}, page ${page}` : title;
}

type GenreList = { genres: { genre_id: number; genre_tag: string }[] };

/** The picked genre's name, unless the list did not load or lacks it. */
export function genreName(
  genres: ApiResponseType<GenreList>,
  genreId: number,
) {
  if (genres.error) return undefined;
  return genres.data.genres.find(genre => genre.genre_id === genreId)?.genre_tag;
}

/**
 * The head data a failed load leaves: null when the server has no such item,
 * undefined when it could not say, which is not a "not found".
 */
export function missingHeadData(failure: { status?: number }): null | undefined {
  return failure.status === 404 ? null : undefined;
}

/** The head of an item page without its item: null data means there is none. */
export function fallbackHead(noun: string, data: string | null | undefined) {
  return routeHead(data === null ? `${noun} not found` : noun);
}

export type MediaHeadData = { title: string; year: number | null; overview: string | null };

function mediaTitle(media: MediaHeadData) {
  return media.year ? `${media.title} (${media.year})` : media.title;
}

function mediaHead(media: MediaHeadData, title: string, verb: string) {
  return routeHead(
    title,
    media.overview || `${verb} ${media.title} in your ${APP_NAME} media library.`,
  );
}

export function listenHead(title: string, summary: string, place = "music library") {
  return routeHead(title, `Listen to ${title} - ${summary} in your ${APP_NAME} ${place}.`);
}

export function movieHead(movie: MediaHeadData | null | undefined) {
  if (!movie) return fallbackHead("Movie", movie);
  return mediaHead(movie, mediaTitle(movie), "Watch");
}

/** `season` only when the address names one. */
export function showHead(show: MediaHeadData | null | undefined, season?: number) {
  if (!show) return fallbackHead("TV Show", show);
  const title = mediaTitle(show);
  return mediaHead(
    show,
    season === undefined ? title : `${title}, ${seasonLabel(season)}`,
    "Browse",
  );
}
