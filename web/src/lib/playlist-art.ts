export const PLAYLIST_COLLAGE_SIZE = 4;

/** Two or three images would leave holes in the grid, so only the first. */
export function playlistArtUrls(coverUrl: string, artworkUrls: readonly string[]) {
  if (coverUrl !== "") return [coverUrl];
  if (artworkUrls.length >= PLAYLIST_COLLAGE_SIZE) {
    return artworkUrls.slice(0, PLAYLIST_COLLAGE_SIZE);
  }
  return artworkUrls.slice(0, 1);
}
