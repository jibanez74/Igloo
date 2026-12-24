-- name: AddTrackToPlaylist :execrows
-- Zero rows affected means already in the playlist; the unique constraint
-- replaces a membership pre-check.
INSERT INTO playlist_tracks (
  playlist_id,
  track_id,
  position,
  added_by
)
VALUES
  (
    ?1,
    ?2,
    (
      SELECT COALESCE(MAX(position), -1) + 1
      FROM playlist_tracks AS pt2
      WHERE pt2.playlist_id = ?1
    ),
    ?3
  )
ON CONFLICT (playlist_id, track_id) DO NOTHING;

-- name: RemoveTrackFromPlaylist :execrows
DELETE FROM playlist_tracks
WHERE playlist_id = ?
  AND track_id = ?;

-- name: GetPlaylistTracksInfinite :many
SELECT
  pt.id AS playlist_track_id,
  pt.position,
  pt.added_at,
  pt.added_by,
  t.id,
  t.title,
  t.duration,
  t.codec,
  t.mime_type,
  t.bit_rate,
  t.album_id,
  t.musician_id,
  a.title AS album_title,
  a.cover AS album_cover,
  m.name AS musician_name
FROM playlist_tracks AS pt
INNER JOIN tracks AS t
  ON pt.track_id = t.id
LEFT JOIN albums AS a
  ON t.album_id = a.id
LEFT JOIN musicians AS m
  ON t.musician_id = m.id
WHERE pt.playlist_id = ?
ORDER BY pt.position ASC, pt.id ASC
LIMIT ?
OFFSET ?;

-- name: GetPlaylistRevision :one
SELECT
  p.updated_at,
  (
    SELECT COUNT(*)
    FROM playlist_tracks AS pt
    WHERE pt.playlist_id = p.id
  ) AS total
FROM playlists AS p
WHERE p.id = ?;

-- name: GetPlaylistTrackSummary :one
-- artwork: album covers of the first 24 tracks in playlist order, taken before
-- covers are looked at; the handler keeps the first four distinct.
SELECT
  COUNT(*) AS track_count,
  COALESCE(SUM(t.duration), 0) AS total_duration,
  CAST((
    SELECT json_group_array(first_track.cover)
    FROM (
      SELECT a.cover
      FROM (
        SELECT
          head_pt.track_id,
          head_pt.position,
          head_pt.id
        FROM playlist_tracks AS head_pt
        WHERE head_pt.playlist_id = sqlc.arg(playlist_id)
        ORDER BY
          head_pt.position ASC,
          head_pt.id ASC
        LIMIT 24
      ) AS head
      INNER JOIN tracks AS head_t
        ON head_t.id = head.track_id
      INNER JOIN albums AS a
        ON a.id = head_t.album_id
      WHERE a.cover <> ''
      ORDER BY
        head.position ASC,
        head.id ASC
    ) AS first_track
  ) AS TEXT) AS artwork
FROM playlist_tracks AS pt
INNER JOIN tracks AS t
  ON pt.track_id = t.id
WHERE pt.playlist_id = sqlc.arg(playlist_id);

-- name: ShiftPlaylistTrackPositions :exec
UPDATE playlist_tracks
SET position = position + sqlc.arg(offset)
WHERE playlist_id = sqlc.arg(playlist_id);

-- name: UpdateTrackPosition :exec
UPDATE playlist_tracks
SET position = ?
WHERE playlist_id = ?
  AND track_id = ?;
