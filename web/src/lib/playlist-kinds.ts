import type { QueryClient } from "@tanstack/react-query";
import {
  addMoviesToMoviePlaylist,
  addTracksToPlaylist,
  createMoviePlaylist,
  createPlaylist,
  deleteMoviePlaylist,
  deletePlaylist,
  updateMoviePlaylist,
  updatePlaylist,
} from "@/lib/api";
import {
  LIBRARY_NOUNS,
  MOVIE_PLAYLIST_DETAILS_KEY,
  MOVIE_PLAYLIST_MOVIES_KEY,
  MOVIE_PLAYLISTS_KEY,
  MOVIES_PLAYLISTS_TAB_SEARCH,
  MUSIC_PLAYLISTS_TAB_SEARCH,
  PLAYLIST_DETAILS_KEY,
  PLAYLIST_TRACKS_KEY,
  PLAYLISTS_KEY,
} from "@/lib/constants";
import type { ApiResponseType } from "@/types/api";
import type { BulkAddResponseType } from "@/types/music";
import type { components } from "@/types/openapi.gen";

export type PlaylistKind = "music" | "movie";

export type EditablePlaylist = Pick<
  components["schemas"]["Playlist"],
  "id" | "name" | "description" | "cover_image" | "is_public"
>;

export type CreatedPlaylist = Pick<components["schemas"]["Playlist"], "id" | "name">;

export type PlaylistPickerRow = {
  id: number;
  name: string;
  can_edit: boolean;
  item_count: number;
};

// The movie functions accept supersets (an optional movie_id).
type PlaylistCreateBody = { name: string; description?: string; is_public?: boolean };

type PlaylistUpdateBody = PlaylistCreateBody & { cover_image?: string };

type PlaylistMutationResult = Promise<ApiResponseType<Record<string, unknown>>>;

type PlaylistKindConfig = {
  create: (data: PlaylistCreateBody) => Promise<ApiResponseType<{ playlist: CreatedPlaylist }>>;
  update: (id: number, data: PlaylistUpdateBody) => PlaylistMutationResult;
  remove: (id: number) => PlaylistMutationResult;
  /** The server counts duplicates as skipped. */
  addItems: (
    playlistId: number,
    itemIds: number[],
  ) => Promise<ApiResponseType<BulkAddResponseType>>;
  listKey: string;
  detailsKey: string;
  itemsKey: string;
  itemNoun: { singular: string; plural: string };
  /** Reloaded after a rename so its head follows. */
  routeId: string;
  index: { to: "/music"; search: typeof MUSIC_PLAYLISTS_TAB_SEARCH }
    | { to: "/movies"; search: typeof MOVIES_PLAYLISTS_TAB_SEARCH };
  createDescription: string;
};

export const PLAYLIST_KINDS: Record<PlaylistKind, PlaylistKindConfig> = {
  music: {
    create: createPlaylist,
    update: updatePlaylist,
    remove: deletePlaylist,
    addItems: addTracksToPlaylist,
    listKey: PLAYLISTS_KEY,
    detailsKey: PLAYLIST_DETAILS_KEY,
    itemsKey: PLAYLIST_TRACKS_KEY,
    itemNoun: LIBRARY_NOUNS.track,
    routeId: "/_auth/_session/music/playlist/$id",
    index: { to: "/music", search: MUSIC_PLAYLISTS_TAB_SEARCH },
    createDescription: "Create a new playlist to organize your favorite tracks.",
  },
  movie: {
    create: createMoviePlaylist,
    update: updateMoviePlaylist,
    remove: deleteMoviePlaylist,
    addItems: addMoviesToMoviePlaylist,
    listKey: MOVIE_PLAYLISTS_KEY,
    detailsKey: MOVIE_PLAYLIST_DETAILS_KEY,
    itemsKey: MOVIE_PLAYLIST_MOVIES_KEY,
    itemNoun: LIBRARY_NOUNS.movie,
    routeId: "/_auth/_session/movies/playlist/$id",
    index: { to: "/movies", search: MOVIES_PLAYLISTS_TAB_SEARCH },
    createDescription: "Create a playlist for movies. Track playlists stay on the Music page.",
  },
};

/** The playlists list too: its cards carry the count. */
export function invalidatePlaylistContents(
  queryClient: QueryClient,
  kind: PlaylistKind,
  playlistIds: number[],
) {
  const { listKey, detailsKey, itemsKey } = PLAYLIST_KINDS[kind];
  return Promise.all([
    ...playlistIds.flatMap(id => [
      queryClient.invalidateQueries({ queryKey: [itemsKey, id] }),
      queryClient.invalidateQueries({ queryKey: [detailsKey, id] }),
    ]),
    queryClient.invalidateQueries({ queryKey: [listKey] }),
  ]);
}
