import { YOUTUBE_THUMBNAIL_BASE } from "./constants";

export function buildYouTubeThumbnailUrl(
  key: string | null | undefined,
): string {
  if (key == null || key === "") return "";
  return `${YOUTUBE_THUMBNAIL_BASE}/${encodeURIComponent(key)}`;
}
