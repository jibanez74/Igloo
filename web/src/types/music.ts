import type { components } from "./openapi.gen";

type Schema = components["schemas"];

export type TrackItemVariant = "album" | "musician" | "library" | "playlist";

export type SimpleAlbumType = Schema["SimpleAlbum"];

export type TrackType = Schema["AlbumTrack"];

export type ArtistType = Schema["AlbumArtist"];

export type TrackGenreType = Schema["AlbumTrackGenre"];

export type AlbumDetailsResponseType = Schema["AlbumDetailsData"];

export type TrackListItemType = Schema["TrackListItem"];

export type TracksListResponseType = Schema["TracksData"];

export type LikedTracksResponseType = Schema["LikedTracksData"];

export type MusicStatsType = Schema["MusicStats"];

export type ShuffleTracksResponseType = Schema["ShuffleTracksData"];

export type AlbumsListResponseType = Schema["AlbumsData"];

export type LatestAlbumsResponseType = Schema["LatestAlbumsData"];

export type TrackLikeToggleResponseType = Schema["TrackLikeToggleData"];

export type LikedTrackIdsResponseType = Schema["LikedTrackIDsData"];

export type RecordedPlayResponseType = Schema["RecordedPlayData"];

export type SpotifyStatusType = Schema["SpotifyStatusData"];

export type AlbumSearchStatusType = Schema["AlbumSearchStatusData"];

export type AlbumSearchRequest = Schema["AlbumSearchRequest"];

export type AlbumSearchResultType = Schema["AlbumSearchResult"];

export type AlbumSearchResponseType = Schema["AlbumSearchResultsData"];

export type MusicMatchRequest = Schema["MusicMatchRequest"];

export type MusicMatchProvider = MusicMatchRequest["provider"];

export type MusicianMatchSearchRequest = Schema["MusicianMatchSearchRequest"];

export type MusicianMatchResultType = Schema["MusicianMatchResult"];

export type MusicianMatchResponseType = Schema["MusicianMatchResultsData"];

export type SpotifyTrackSearchRequest = Schema["SpotifySearchTracksRequest"];

export type SpotifyTrackSearchResultType = Schema["SpotifyTrackSearchResult"];

export type SpotifyTrackSearchResponseType =
  Schema["SpotifyTrackSearchResultsData"];

export type SimpleMusicianType = Schema["SimpleMusician"];

export type MusiciansListResponseType = Schema["MusiciansData"];

type VirtualItemLetter = {
  type: "letter";
  letter: string;
};

type VirtualItemTrack = {
  type: "track";
  track: TrackListItemType;
  trackIndex: number;
  sectionLetter?: string;
};

export type VirtualItem = VirtualItemLetter | VirtualItemTrack;

export type MusicianAlbumType = Schema["MusicianAlbum"];

export type MusicianTrackType = Schema["MusicianTrack"];

export type MusicianDetailsResponseType = Schema["MusicianDetailsData"];

export type PlaylistSummaryType = Schema["PlaylistSummary"];

export type PlaylistsListResponseType = Schema["MusicPlaylistsData"];

export type PlaylistTrackType = Schema["PlaylistTrack"];

export type PlaylistTracksResponseType = Schema["PlaylistTracksData"];

export type PlaylistDetailResponseType = Schema["MusicPlaylistDetailData"];

export type PlaylistMutationResponseType = Schema["MusicPlaylistMutationData"];

export type BulkAddResponseType = Schema["BulkAddData"];

export type CreatePlaylistRequest = Schema["CreatePlaylistRequest"];

export type UpdatePlaylistRequest = Schema["UpdatePlaylistRequest"];
