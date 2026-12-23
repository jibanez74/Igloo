-- name: CreatePlaylist :one
-- Every write here stamps updated_at with milliseconds: the lists sort by it,
-- and a client paging through a playlist compares it to notice an edit.
INSERT INTO playlists (
  user_id,
  name,
  description,
  cover_image,
  is_public,
  content_type,
  updated_at
)
VALUES
  (?, ?, ?, ?, ?, 'track', strftime('%Y-%m-%d %H:%M:%f', 'now'))
RETURNING *;

-- name: GetPlaylistWithAccess :one
-- One seek per authorization decision; collaborator_can_edit is NULL when the
-- user is not a collaborator.
SELECT
  p.*,
  pc.can_edit AS collaborator_can_edit
FROM playlists AS p
LEFT JOIN playlist_collaborators AS pc
  ON pc.playlist_id = p.id
  AND pc.user_id = sqlc.arg(user_id)
WHERE p.id = sqlc.arg(playlist_id);

-- name: GetPlaylistsWithCollaboratorAccess :many
-- Owned and collaborated playlists are separate indexed lookups glued with
-- UNION ALL (an OR would scan every user's playlists); disjoint because the
-- collaborator branch excludes owned ones. Track count and duration are
-- correlated subqueries on purpose: the grouped form had no user correlation,
-- so SQLite scanned the whole tracks table to annotate a handful of rows.
-- artwork: covers of the first 24 tracks in playlist order, taken before covers
-- are looked at so a long playlist without covers is a short
-- idx_playlist_tracks_position walk; the handler keeps four distinct.
SELECT
  accessible.*,
  (
    SELECT COUNT(*)
    FROM playlist_tracks AS pt
    WHERE pt.playlist_id = accessible.id
  ) AS track_count,
  (
    SELECT COALESCE(SUM(t.duration), 0)
    FROM playlist_tracks AS pt
    INNER JOIN tracks AS t
      ON t.id = pt.track_id
    WHERE pt.playlist_id = accessible.id
  ) AS total_duration,
  CAST((
    SELECT json_group_array(first_track.cover)
    FROM (
      SELECT a.cover
      FROM (
        SELECT
          pt.track_id,
          pt.position,
          pt.id
        FROM playlist_tracks AS pt
        WHERE pt.playlist_id = accessible.id
        ORDER BY
          pt.position ASC,
          pt.id ASC
        LIMIT 24
      ) AS head
      INNER JOIN tracks AS t
        ON t.id = head.track_id
      INNER JOIN albums AS a
        ON a.id = t.album_id
      WHERE a.cover <> ''
      ORDER BY
        head.position ASC,
        head.id ASC
    ) AS first_track
  ) AS TEXT) AS artwork,
  owner.name AS owner_name,
  owner.avatar AS owner_avatar
FROM (
  SELECT
    p.*,
    CAST(1 AS BOOLEAN) AS is_owner,
    CAST(1 AS BOOLEAN) AS can_edit
  FROM playlists AS p
  WHERE p.user_id = sqlc.arg(requesting_user_id)
    AND p.content_type = 'track'
  UNION ALL
  SELECT
    p.*,
    CAST(0 AS BOOLEAN) AS is_owner,
    pc.can_edit
  FROM playlist_collaborators AS pc
  INNER JOIN playlists AS p
    ON p.id = pc.playlist_id
  WHERE pc.user_id = sqlc.arg(requesting_user_id)
    AND p.content_type = 'track'
    AND p.user_id <> sqlc.arg(requesting_user_id)
) AS accessible
INNER JOIN users AS owner
  ON owner.id = accessible.user_id
ORDER BY accessible.updated_at DESC, accessible.id DESC;

-- name: UpdatePlaylist :one
UPDATE playlists
SET
  name = ?,
  description = ?,
  cover_image = ?,
  is_public = ?,
  updated_at = strftime('%Y-%m-%d %H:%M:%f', 'now')
WHERE id = ?
RETURNING *;

-- name: DeletePlaylist :exec
DELETE FROM playlists
WHERE id = ?
  AND user_id = ?;

-- name: UpdatePlaylistTimestamp :exec
UPDATE playlists
SET updated_at = strftime('%Y-%m-%d %H:%M:%f', 'now')
WHERE id = ?;

-- name: CreateMoviePlaylist :one
INSERT INTO playlists (
  user_id,
  name,
  description,
  cover_image,
  is_public,
  content_type,
  movie_id,
  updated_at
)
VALUES
  (?, ?, ?, ?, ?, 'movie', ?, strftime('%Y-%m-%d %H:%M:%f', 'now'))
RETURNING *;

-- name: UpdateMoviePlaylist :one
UPDATE playlists
SET
  name = ?,
  description = ?,
  cover_image = ?,
  is_public = ?,
  movie_id = ?,
  updated_at = strftime('%Y-%m-%d %H:%M:%f', 'now')
WHERE id = ?
  AND user_id = ?
  AND content_type = 'movie'
RETURNING *;

-- name: GetMoviePlaylistsWithCollaboratorAccess :many
-- The movie twin of GetPlaylistsWithCollaboratorAccess; artwork holds posters
-- of the first 24 movies in added order.
SELECT
  accessible.*,
  (
    SELECT COUNT(*)
    FROM playlist_movies AS pm
    WHERE pm.playlist_id = accessible.id
  ) AS movie_count,
  CAST((
    SELECT json_group_array(first_movie.poster_path)
    FROM (
      SELECT m.poster_path
      FROM (
        SELECT
          pm.movie_id,
          pm.position,
          pm.id
        FROM playlist_movies AS pm
        WHERE pm.playlist_id = accessible.id
        ORDER BY
          pm.position ASC,
          pm.id ASC
        LIMIT 24
      ) AS head
      INNER JOIN movies AS m
        ON m.id = head.movie_id
      WHERE m.poster_path <> ''
      ORDER BY
        head.position ASC,
        head.id ASC
    ) AS first_movie
  ) AS TEXT) AS artwork,
  owner.name AS owner_name,
  owner.avatar AS owner_avatar
FROM (
  SELECT
    p.*,
    CAST(1 AS BOOLEAN) AS is_owner,
    CAST(1 AS BOOLEAN) AS can_edit
  FROM playlists AS p
  WHERE p.user_id = sqlc.arg(requesting_user_id)
    AND p.content_type = 'movie'
  UNION ALL
  SELECT
    p.*,
    CAST(0 AS BOOLEAN) AS is_owner,
    pc.can_edit
  FROM playlist_collaborators AS pc
  INNER JOIN playlists AS p
    ON p.id = pc.playlist_id
  WHERE pc.user_id = sqlc.arg(requesting_user_id)
    AND p.content_type = 'movie'
    AND p.user_id <> sqlc.arg(requesting_user_id)
) AS accessible
INNER JOIN users AS owner
  ON owner.id = accessible.user_id
ORDER BY accessible.updated_at DESC, accessible.id DESC;
