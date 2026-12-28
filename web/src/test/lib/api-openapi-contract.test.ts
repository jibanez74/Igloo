import { describe, expect, it, vi } from "vitest";
import * as api from "@/lib/api";
import { episodeMediaRef, movieMediaRef } from "@/lib/media-ref";
import { apiSuccess, jsonResponse, requestURL } from "../helpers/api";
import { readWebFile } from "../helpers/public-files";

type OpenApiSpec = { paths: Record<string, Record<string, unknown>> };

const spec = JSON.parse(readWebFile("../docs/openapi.json")) as OpenApiSpec;

// Each `{param}` matches one path segment; everything else is literal.
const specRoutes = Object.entries(spec.paths).map(([template, operations]) => ({
  template,
  methods: Object.keys(operations).map(method => method.toUpperCase()),
  pattern: new RegExp(
    `^${template
      .split(/\{[^}]+\}/)
      .map(part => part.replace(/[.*+?^$()|[\]\\]/g, "\\$&"))
      .join("[^/]+")}$`,
  ),
}));

function documentedRoute(method: string, path: string) {
  return specRoutes.find(route => route.pattern.test(path) && route.methods.includes(method))
    ?.template;
}

// Transport and paging helpers, not endpoints of their own.
const HELPERS = new Set([
  "NETWORK_ERROR",
  "apiRequest",
  "getOffsetPage",
  "getPage",
  "onSessionExpired",
  "withQuery",
]);

const BODY = {} as never;
const MOVIE = movieMediaRef(7);
const EPISODE = episodeMediaRef(9);

// Every endpoint wrapper, called with dummy arguments, and the request it
// must send; a label's first word names the wrapper. A wrapper whose route is missing from the contract would
// be left out here with a comment naming it.
const WRAPPER_CALLS: [string, string, () => Promise<unknown>][] = [
  ["login", "POST /api/auth/login", () => api.login("a@b.c", "secret")],
  ["logout", "DELETE /api/auth/logout", () => api.logout()],
  ["lookupQuickConnect", "POST /api/quick-connect/lookup", () => api.lookupQuickConnect("ABC123")],
  [
    "approveQuickConnect",
    "POST /api/quick-connect/approve",
    () => api.approveQuickConnect("ABC123"),
  ],
  ["renameDevice", "PATCH /api/devices/1", () => api.renameDevice(1, "TV")],
  ["revokeDevice", "DELETE /api/devices/1", () => api.revokeDevice(1)],
  ["updateUserName", "PUT /api/user/name", () => api.updateUserName("Ana")],
  ["updateUserEmail", "PUT /api/user/email", () => api.updateUserEmail("a@b.c")],
  ["updateUserPassword", "PUT /api/user/password", () => api.updateUserPassword("old", "new")],
  ["updateUserPin", "PUT /api/user/pin", () => api.updateUserPin("1234")],
  ["updateUserAvatar", "PUT /api/user/avatar", () => api.updateUserAvatar("fox")],
  [
    "uploadUserAvatar",
    "POST /api/user/avatar/upload",
    () => api.uploadUserAvatar(new File(["x"], "a.png")),
  ],
  ["deleteUserAccount", "DELETE /api/user", () => api.deleteUserAccount()],
  ["createNotification", "POST /api/notifications", () => api.createNotification(BODY)],
  ["markNotificationRead", "POST /api/notifications/1/read", () => api.markNotificationRead(1)],
  [
    "markAllNotificationsRead",
    "POST /api/notifications/read-all",
    () => api.markAllNotificationsRead(),
  ],
  ["deleteNotification", "DELETE /api/notifications/1", () => api.deleteNotification(1)],
  ["searchTmdbMovies", "POST /api/tmdb/movies/search", () => api.searchTmdbMovies(BODY)],
  ["searchMusicAlbums", "POST /api/music/album-search", () => api.searchMusicAlbums(BODY)],
  [
    "searchAlbumMatches",
    "POST /api/music/albums/1/match/search",
    () => api.searchAlbumMatches(1, BODY),
  ],
  [
    "fixMusicMatch (album)",
    "POST /api/music/albums/1/match",
    () => api.fixMusicMatch("album", 1, BODY),
  ],
  [
    "fixMusicMatch (musician)",
    "POST /api/music/musicians/1/match",
    () => api.fixMusicMatch("musician", 1, BODY),
  ],
  [
    "resetMusicMatch (album)",
    "DELETE /api/music/albums/1/match",
    () => api.resetMusicMatch("album", 1),
  ],
  [
    "resetMusicMatch (musician)",
    "DELETE /api/music/musicians/1/match",
    () => api.resetMusicMatch("musician", 1),
  ],
  [
    "refreshMusicItem (album)",
    "POST /api/music/albums/1/refresh",
    () => api.refreshMusicItem("album", 1),
  ],
  [
    "refreshMusicItem (musician)",
    "POST /api/music/musicians/1/refresh",
    () => api.refreshMusicItem("musician", 1),
  ],
  [
    "searchMusicianMatches",
    "POST /api/music/musicians/1/match/search",
    () => api.searchMusicianMatches(1, BODY),
  ],
  ["searchSpotifyTracks", "POST /api/spotify/tracks/search", () => api.searchSpotifyTracks(BODY)],
  ["identifyMovie", "PUT /api/movies/1/identify", () => api.identifyMovie(1, 2)],
  ["matchShowEpisode", "PUT /api/shows/episodes/1/match", () => api.matchShowEpisode(1, BODY)],
  ["updateMovieMetadata", "PATCH /api/movies/1", () => api.updateMovieMetadata(1, BODY)],
  ["deleteMovie", "DELETE /api/movies/1", () => api.deleteMovie(1, false)],
  ["toggleLikeMovie", "POST /api/movies/1/like", () => api.toggleLikeMovie(1)],
  [
    "updateMediaWatchProgress (movie)",
    "PUT /api/movies/7/watch-progress",
    () => api.updateMediaWatchProgress(MOVIE, 1, 2, "s", 1),
  ],
  [
    "updateMediaWatchProgress (episode)",
    "PUT /api/shows/episodes/9/watch-progress",
    () => api.updateMediaWatchProgress(EPISODE, 1, 2, "s", 1),
  ],
  [
    "deleteMediaWatchProgress (movie)",
    "DELETE /api/movies/7/watch-progress",
    () => api.deleteMediaWatchProgress(MOVIE),
  ],
  [
    "deleteMediaWatchProgress (episode)",
    "DELETE /api/shows/episodes/9/watch-progress",
    () => api.deleteMediaWatchProgress(EPISODE),
  ],
  [
    "setMediaWatched (movie)",
    "PUT /api/movies/7/watch-progress/watched",
    () => api.setMediaWatched(MOVIE, true),
  ],
  [
    "setMediaWatched (episode)",
    "PUT /api/shows/episodes/9/watch-progress/watched",
    () => api.setMediaWatched(EPISODE, true),
  ],
  [
    "setMovieWatched",
    "PUT /api/movies/1/watch-progress/watched",
    () => api.setMovieWatched(1, true),
  ],
  ["deleteAlbum", "DELETE /api/music/albums/1", () => api.deleteAlbum(1)],
  ["getTracksPaginated", "GET /api/music/tracks", () => api.getTracksPaginated(50, "")],
  ["getShuffleTracks", "GET /api/music/tracks/shuffle", () => api.getShuffleTracks(10, [1, 2])],
  ["toggleLikeTrack", "POST /api/music/tracks/1/like", () => api.toggleLikeTrack(1)],
  ["recordPlayEvent", "POST /api/music/user-stats/play", () => api.recordPlayEvent(1, 30)],
  ["createPlaylist", "POST /api/music/playlists", () => api.createPlaylist(BODY)],
  ["updatePlaylist", "PUT /api/music/playlists/1", () => api.updatePlaylist(1, BODY)],
  ["deletePlaylist", "DELETE /api/music/playlists/1", () => api.deletePlaylist(1)],
  [
    "addTracksToPlaylist",
    "POST /api/music/playlists/1/tracks",
    () => api.addTracksToPlaylist(1, [2]),
  ],
  [
    "removeTrackFromPlaylist",
    "DELETE /api/music/playlists/1/tracks/2",
    () => api.removeTrackFromPlaylist(1, 2),
  ],
  [
    "reorderPlaylistTracks",
    "PUT /api/music/playlists/1/tracks/reorder",
    () => api.reorderPlaylistTracks(1, [2]),
  ],
  ["createMoviePlaylist", "POST /api/movies/playlists", () => api.createMoviePlaylist(BODY)],
  ["updateMoviePlaylist", "PUT /api/movies/playlists/1", () => api.updateMoviePlaylist(1, BODY)],
  ["deleteMoviePlaylist", "DELETE /api/movies/playlists/1", () => api.deleteMoviePlaylist(1)],
  [
    "addMoviesToMoviePlaylist",
    "POST /api/movies/playlists/1/movies",
    () => api.addMoviesToMoviePlaylist(1, [2]),
  ],
  [
    "removeMovieFromMoviePlaylist",
    "DELETE /api/movies/playlists/1/movies/2",
    () => api.removeMovieFromMoviePlaylist(1, 2),
  ],
  ["updateGeneralSettings", "PUT /api/settings/general", () => api.updateGeneralSettings(BODY)],
  ["updateLibrarySettings", "PUT /api/settings/libraries", () => api.updateLibrarySettings(BODY)],
  ["updatePlaybackSettings", "PUT /api/settings/playback", () => api.updatePlaybackSettings(BODY)],
  [
    "updateTrailerPreferences",
    "PUT /api/user/preferences/trailers",
    () => api.updateTrailerPreferences(BODY),
  ],
  ["triggerScan (movies)", "POST /api/settings/scan/movies", () => api.triggerScan("movies")],
  ["triggerScan (music)", "POST /api/settings/scan/music", () => api.triggerScan("music")],
  ["triggerScan (shows)", "POST /api/settings/scan/shows", () => api.triggerScan("shows")],
  ["adminCreateUser", "POST /api/admin/users", () => api.adminCreateUser(BODY)],
  ["adminUpdateUser", "PATCH /api/admin/users/1", () => api.adminUpdateUser(1, BODY)],
  ["adminDeleteUser", "DELETE /api/admin/users/1", () => api.adminDeleteUser(1)],
  [
    "adminResetUserPassword",
    "PUT /api/admin/users/1/password",
    () => api.adminResetUserPassword(1, "secret"),
  ],
  ["createWatchRoom", "POST /api/watch-rooms", () => api.createWatchRoom(BODY)],
  [
    "getMovieTechnicalDetails",
    "GET /api/movies/1/technical-details",
    () => api.getMovieTechnicalDetails(1),
  ],
  ["getWatchRoom", "GET /api/watch-rooms/1", () => api.getWatchRoom(1)],
  ["joinWatchRoom", "POST /api/watch-rooms/1/join", () => api.joinWatchRoom(1)],
  [
    "updateWatchRoomMembers",
    "PUT /api/watch-rooms/1/members",
    () => api.updateWatchRoomMembers(1, BODY),
  ],
  [
    "updateWatchRoomSettings",
    "PUT /api/watch-rooms/1/settings",
    () => api.updateWatchRoomSettings(1, BODY),
  ],
  ["leaveWatchRoom", "POST /api/watch-rooms/1/leave", () => api.leaveWatchRoom(1)],
  ["deleteWatchRoom", "DELETE /api/watch-rooms/1", () => api.deleteWatchRoom(1)],
];

describe("api.ts wrappers against docs/openapi.json", () => {
  it("lists every exported wrapper", () => {
    const wrappers = Object.keys(api).filter(name => !HELPERS.has(name));
    const listed = new Set(WRAPPER_CALLS.map(([label]) => label.split(" ")[0]));

    expect([...listed].sort()).toEqual(wrappers.sort());
  });

  it.each(WRAPPER_CALLS)("%s sends %s, a documented route", async (_label, expected, call) => {
    const fetchMock = vi.fn<typeof fetch>(() => jsonResponse(apiSuccess({})));
    vi.stubGlobal("fetch", fetchMock);

    await call();

    expect(fetchMock).toHaveBeenCalledOnce();
    const [input, init] = fetchMock.mock.calls[0];
    const method = init?.method ?? "GET";
    const path = new URL(requestURL(input), "http://localhost").pathname;
    expect(`${method} ${path}`).toBe(expected);
    expect(documentedRoute(method, path), expected).toBeDefined();
  });
});
