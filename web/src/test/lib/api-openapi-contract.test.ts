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
const HELPERS = new Set(["apiRequest", "getOffsetPage", "getPage", "onSessionExpired", "withQuery"]);

const BODY = {} as never;
const MOVIE = movieMediaRef(7);
const EPISODE = episodeMediaRef(9);

// Every endpoint wrapper, called with dummy arguments; a label's first word
// names the wrapper. A wrapper whose route is missing from the contract would
// be left out here with a comment naming it.
const WRAPPER_CALLS: [string, () => Promise<unknown>][] = [
  ["login", () => api.login("a@b.c", "secret")],
  ["logout", () => api.logout()],
  ["lookupQuickConnect", () => api.lookupQuickConnect("ABC123")],
  ["approveQuickConnect", () => api.approveQuickConnect("ABC123")],
  ["renameDevice", () => api.renameDevice(1, "TV")],
  ["revokeDevice", () => api.revokeDevice(1)],
  ["updateUserName", () => api.updateUserName("Ana")],
  ["updateUserEmail", () => api.updateUserEmail("a@b.c")],
  ["updateUserPassword", () => api.updateUserPassword("old", "new")],
  ["updateUserPin", () => api.updateUserPin("1234")],
  ["updateUserAvatar", () => api.updateUserAvatar("fox")],
  ["uploadUserAvatar", () => api.uploadUserAvatar(new File(["x"], "a.png"))],
  ["deleteUserAccount", () => api.deleteUserAccount()],
  ["createNotification", () => api.createNotification(BODY)],
  ["markNotificationRead", () => api.markNotificationRead(1)],
  ["markAllNotificationsRead", () => api.markAllNotificationsRead()],
  ["deleteNotification", () => api.deleteNotification(1)],
  ["searchTmdbMovies", () => api.searchTmdbMovies(BODY)],
  ["searchMusicAlbums", () => api.searchMusicAlbums(BODY)],
  ["searchAlbumMatches", () => api.searchAlbumMatches(1, BODY)],
  ["fixMusicMatch (album)", () => api.fixMusicMatch("album", 1, BODY)],
  ["fixMusicMatch (musician)", () => api.fixMusicMatch("musician", 1, BODY)],
  ["resetMusicMatch (album)", () => api.resetMusicMatch("album", 1)],
  ["resetMusicMatch (musician)", () => api.resetMusicMatch("musician", 1)],
  ["refreshMusicItem (album)", () => api.refreshMusicItem("album", 1)],
  ["refreshMusicItem (musician)", () => api.refreshMusicItem("musician", 1)],
  ["searchMusicianMatches", () => api.searchMusicianMatches(1, BODY)],
  ["searchSpotifyTracks", () => api.searchSpotifyTracks(BODY)],
  ["identifyMovie", () => api.identifyMovie(1, 2)],
  ["matchShowEpisode", () => api.matchShowEpisode(1, BODY)],
  ["updateMovieMetadata", () => api.updateMovieMetadata(1, BODY)],
  ["deleteMovie", () => api.deleteMovie(1, false)],
  ["toggleLikeMovie", () => api.toggleLikeMovie(1)],
  ["updateMediaWatchProgress (movie)", () => api.updateMediaWatchProgress(MOVIE, 1, 2, "s", 1)],
  ["updateMediaWatchProgress (episode)", () => api.updateMediaWatchProgress(EPISODE, 1, 2, "s", 1)],
  ["deleteMediaWatchProgress (movie)", () => api.deleteMediaWatchProgress(MOVIE)],
  ["deleteMediaWatchProgress (episode)", () => api.deleteMediaWatchProgress(EPISODE)],
  ["setMediaWatched (movie)", () => api.setMediaWatched(MOVIE, true)],
  ["setMediaWatched (episode)", () => api.setMediaWatched(EPISODE, true)],
  ["setMovieWatched", () => api.setMovieWatched(1, true)],
  ["deleteAlbum", () => api.deleteAlbum(1)],
  ["getTracksPaginated", () => api.getTracksPaginated(50, 0)],
  ["getShuffleTracks", () => api.getShuffleTracks(10, [1, 2])],
  ["toggleLikeTrack", () => api.toggleLikeTrack(1)],
  ["recordPlayEvent", () => api.recordPlayEvent(1, 30, true)],
  ["createPlaylist", () => api.createPlaylist(BODY)],
  ["updatePlaylist", () => api.updatePlaylist(1, BODY)],
  ["deletePlaylist", () => api.deletePlaylist(1)],
  ["addTracksToPlaylist", () => api.addTracksToPlaylist(1, [2])],
  ["removeTrackFromPlaylist", () => api.removeTrackFromPlaylist(1, 2)],
  ["reorderPlaylistTracks", () => api.reorderPlaylistTracks(1, [2])],
  ["createMoviePlaylist", () => api.createMoviePlaylist(BODY)],
  ["updateMoviePlaylist", () => api.updateMoviePlaylist(1, BODY)],
  ["deleteMoviePlaylist", () => api.deleteMoviePlaylist(1)],
  ["addMoviesToMoviePlaylist", () => api.addMoviesToMoviePlaylist(1, [2])],
  ["removeMovieFromMoviePlaylist", () => api.removeMovieFromMoviePlaylist(1, 2)],
  ["updateGeneralSettings", () => api.updateGeneralSettings(BODY)],
  ["updateLibrarySettings", () => api.updateLibrarySettings(BODY)],
  ["updatePlaybackSettings", () => api.updatePlaybackSettings(BODY)],
  ["updateTrailerPreferences", () => api.updateTrailerPreferences(BODY)],
  ["triggerScan (movies)", () => api.triggerScan("movies")],
  ["triggerScan (music)", () => api.triggerScan("music")],
  ["triggerScan (shows)", () => api.triggerScan("shows")],
  ["adminCreateUser", () => api.adminCreateUser(BODY)],
  ["adminUpdateUser", () => api.adminUpdateUser(1, BODY)],
  ["adminDeleteUser", () => api.adminDeleteUser(1)],
  ["adminResetUserPassword", () => api.adminResetUserPassword(1, "secret")],
  ["createWatchRoom", () => api.createWatchRoom(BODY)],
  ["getWatchRoom", () => api.getWatchRoom(1)],
  ["joinWatchRoom", () => api.joinWatchRoom(1)],
  ["updateWatchRoomMembers", () => api.updateWatchRoomMembers(1, BODY)],
  ["leaveWatchRoom", () => api.leaveWatchRoom(1)],
  ["deleteWatchRoom", () => api.deleteWatchRoom(1)],
];

describe("api.ts wrappers against docs/openapi.json", () => {
  it("lists every exported wrapper", () => {
    const wrappers = Object.keys(api).filter(name => !HELPERS.has(name));
    const listed = new Set(WRAPPER_CALLS.map(([label]) => label.split(" ")[0]));

    expect([...listed].sort()).toEqual(wrappers.sort());
  });

  it.each(WRAPPER_CALLS)("%s requests a documented route", async (_label, call) => {
    const fetchMock = vi.fn<typeof fetch>(() => jsonResponse(apiSuccess({})));
    vi.stubGlobal("fetch", fetchMock);

    await call();

    expect(fetchMock).toHaveBeenCalledOnce();
    const [input, init] = fetchMock.mock.calls[0];
    const method = init?.method ?? "GET";
    const path = new URL(requestURL(input), "http://localhost").pathname;
    expect(documentedRoute(method, path), `${method} ${path}`).toBeDefined();
  });
});
