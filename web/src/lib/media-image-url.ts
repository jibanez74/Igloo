export function getMediaImageUrl(value: string | null | undefined) {
  if (value == null || typeof value !== "string") return null;

  const s = value.trim();
  if (!s) return null;
  if (s.startsWith("/api")) return s;
  if (s.startsWith("http://") || s.startsWith("https://")) return s;
  return null;
}
