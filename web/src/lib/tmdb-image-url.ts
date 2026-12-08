import { TMDB_IMAGE_BASE } from "./constants";

/** A server path (`/api/static/...`) is returned as is: stored at one size. */
export function buildTmdbImageUrl(
  path: string | null | undefined,
  size: string,
): string {
  if (path == null || path === "") return "";
  if (path.startsWith("/api/")) return path;
  const normalized = path.startsWith("/") ? path : `/${path}`;
  return `${TMDB_IMAGE_BASE}/${size}${normalized}`;
}
