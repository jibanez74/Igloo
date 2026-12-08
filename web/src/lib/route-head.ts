import { APP_NAME } from "@/lib/constants";

// Search results and link previews truncate around this length.
const DESCRIPTION_MAX_LENGTH = 160;

/**
 * Sets the description meta only when there is one, so a route without its
 * own keeps the parent's. Build static heads once at module level.
 */
export function routeHead(title: string, description?: string | null) {
  return {
    meta: [
      { title: `${title} - ${APP_NAME}` },
      ...(description
        ? [
            {
              name: "description",
              content: description.slice(0, DESCRIPTION_MAX_LENGTH),
            },
          ]
        : []),
    ],
  };
}

export type MediaHeadData = {
  title: string;
  year: number | null;
  overview: string | null;
};

type MediaHead = ReturnType<typeof routeHead>;

function mediaHead(
  media: MediaHeadData | null | undefined,
  fallback: MediaHead,
  verb: string,
) {
  if (!media) return fallback;

  return routeHead(
    media.year ? `${media.title} (${media.year})` : media.title,
    media.overview || `${verb} ${media.title} in your ${APP_NAME} media library.`,
  );
}

export function listenHead(
  title: string,
  summary: string,
  place = "music library",
) {
  return routeHead(
    title,
    `Listen to ${title} - ${summary} in your ${APP_NAME} ${place}.`,
  );
}

const MOVIE_FALLBACK_HEAD = routeHead("Movie");
const SHOW_FALLBACK_HEAD = routeHead("TV Show");

export function movieHead(movie: MediaHeadData | null | undefined) {
  return mediaHead(movie, MOVIE_FALLBACK_HEAD, "Watch");
}

export function showHead(show: MediaHeadData | null | undefined) {
  return mediaHead(show, SHOW_FALLBACK_HEAD, "Browse");
}
