-- name: GetAlbumByID :one
SELECT
  *
FROM albums
WHERE id = ?
LIMIT 1;

-- name: GetAlbumBySpotifyID :one
SELECT id, spotify_id, cover_source
FROM albums
WHERE spotify_id = ?
LIMIT 1;

-- name: GetAlbumsBySpotifyIDs :many
-- Batch form of GetAlbumBySpotifyID for the album search's Spotify results:
-- it only needs the library id per match, not the whole album row.
SELECT
  id,
  spotify_id
FROM albums
WHERE spotify_id IN (sqlc.slice(spotify_ids));

-- name: GetAlbumsWithoutSpotifyIDByIdentityKeys :many
-- Name fallback for the same results: library albums without a Spotify id, by
-- the (title, artist) alias keys derived from a page of results. The pairs
-- arrive as a JSON array of two-element arrays, like GetRandomTracks's
-- exclusions, so the statement stays preparable; each pair is a primary-key
-- probe of music_album_identity.
SELECT i.title_key, i.artist_key, i.album_id
FROM json_each(CAST(sqlc.arg(identity_keys) AS TEXT)) AS k
JOIN music_album_identity AS i
  ON i.title_key = json_extract(k.value, '$[0]')
  AND i.artist_key = json_extract(k.value, '$[1]')
JOIN albums AS a
  ON a.id = i.album_id
WHERE a.spotify_id IS NULL;

-- name: GetAlbumsByReleaseGroupIDs :many
-- The album search's MusicBrainz results in the library, by release group.
-- The column is not unique, and the caller keeps the last row of a group, so
-- the oldest album with tracks answers for it: one its last track left keeps
-- its row and group, and would open an empty page.
SELECT
  id,
  musicbrainz_release_group_id
FROM albums
WHERE musicbrainz_release_group_id IN (sqlc.slice(group_ids))
ORDER BY EXISTS (SELECT 1 FROM tracks WHERE tracks.album_id = albums.id), id DESC;

-- name: GetAlbumsWithoutReleaseGroupByIdentityKeys :many
-- Name fallback for the MusicBrainz results, as
-- GetAlbumsWithoutSpotifyIDByIdentityKeys is for Spotify's: library albums
-- with no release group, by the (title, artist) alias keys of the results.
SELECT i.title_key, i.artist_key, i.album_id
FROM json_each(CAST(sqlc.arg(identity_keys) AS TEXT)) AS k
JOIN music_album_identity AS i
  ON i.title_key = json_extract(k.value, '$[0]')
  AND i.artist_key = json_extract(k.value, '$[1]')
JOIN albums AS a
  ON a.id = i.album_id
WHERE a.musicbrainz_release_group_id IS NULL;

-- name: GetLatestAlbums :many
SELECT
  id,
  title,
  cover,
  musician,
  year
FROM albums
-- A scan imports many albums in one second, so the id orders them; read
-- backwards, the ascending idx_albums_created_at yields both terms.
ORDER BY created_at DESC, id DESC
LIMIT 12;

-- name: GetAlbumsAlphabetical :many
-- Returns albums sorted alphabetically by title with pagination.
-- Non-alphabetic titles (numbers, symbols) are grouped under '#' and sorted first.
SELECT
  id,
  title,
  cover,
  musician,
  year
FROM albums
ORDER BY
  CASE
    WHEN UPPER(SUBSTR(title, 1, 1)) BETWEEN 'A' AND 'Z' THEN UPPER(SUBSTR(title, 1, 1))
    ELSE '#'
  END,
  UPPER(title),
  id
LIMIT ?
OFFSET ?;

-- name: UpdateAlbumCover :one
UPDATE albums
SET
  cover_source = ?,
  updated_at = CURRENT_TIMESTAMP
WHERE id = ?
RETURNING id, spotify_id, cover_source;

-- name: UpsertAlbum :one
INSERT INTO albums (
  title,
  sort_title,
  spotify_id,
  musician,
  release_date,
  year,
  total_tracks,
  cover_source
)
VALUES
  (?, ?, ?, ?, ?, ?, ?, ?)
-- Matches idx_albums_title_musician, which treats a missing musician as '' so an
-- untagged album cannot be inserted twice.
ON CONFLICT (title, COALESCE(musician, '')) DO UPDATE
SET
  sort_title = excluded.sort_title,
  spotify_id = COALESCE(excluded.spotify_id, albums.spotify_id),
  release_date = COALESCE(excluded.release_date, albums.release_date),
  year = COALESCE(excluded.year, albums.year),
  total_tracks = COALESCE(excluded.total_tracks, albums.total_tracks),
  cover_source = COALESCE(excluded.cover_source, albums.cover_source),
  updated_at = CURRENT_TIMESTAMP
RETURNING id, spotify_id, cover_source;

-- name: DeleteAlbum :one
-- RETURNING doubles as the existence check: no row means no such album.
DELETE FROM albums
WHERE id = ?
RETURNING title;
