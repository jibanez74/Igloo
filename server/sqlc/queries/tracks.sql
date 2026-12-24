-- name: GetTrackForDirectStream :one
SELECT file_path, file_name, mime_type
FROM tracks
WHERE id = ?
LIMIT 1;

-- name: GetTrack :one
SELECT
  id,
  title,
  sort_title,
  file_name,
  container,
  mime_type,
  codec,
  size,
  track_index,
  duration,
  disc,
  channels,
  channel_layout,
  bit_rate,
  profile,
  release_date,
  year,
  composer,
  copyright,
  language,
  spotify_id,
  apple_id,
  explicit,
  album_id,
  musician_id,
  created_at,
  updated_at
FROM tracks
WHERE id = ?
LIMIT 1;

-- name: TrackExists :one
SELECT
  EXISTS (
    SELECT 1
    FROM tracks
    WHERE id = ?
  );

-- name: ListMusicTrackScanIndex :many
SELECT c.id, c.file_path, c.size, f.mtime_ns, f.ctime_ns, f.device, f.inode, f.sha256
FROM tracks c
LEFT JOIN track_file_fingerprints f ON f.track_id = c.id;

-- name: ListMusicTrackScanIndexUnder :many
SELECT c.id, c.file_path, c.size, f.mtime_ns, f.ctime_ns, f.device, f.inode, f.sha256
FROM tracks c
LEFT JOIN track_file_fingerprints f ON f.track_id = c.id
WHERE c.file_path = sqlc.arg(path) OR (c.file_path >= sqlc.arg(lower) AND c.file_path < sqlc.arg(upper));

-- name: UpsertTrack :one
INSERT INTO tracks (
  title,
  sort_title,
  file_path,
  file_name,
  container,
  mime_type,
  codec,
  size,
  track_index,
  duration,
  disc,
  channels,
  channel_layout,
  bit_rate,
  profile,
  release_date,
  year,
  composer,
  copyright,
  language,
  album_id,
  musician_id
)
VALUES
  (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (file_path) DO UPDATE
SET
  title = excluded.title,
  sort_title = excluded.sort_title,
  file_name = excluded.file_name,
  container = excluded.container,
  mime_type = excluded.mime_type,
  codec = excluded.codec,
  size = excluded.size,
  track_index = excluded.track_index,
  duration = excluded.duration,
  disc = excluded.disc,
  channels = excluded.channels,
  channel_layout = excluded.channel_layout,
  bit_rate = excluded.bit_rate,
  profile = excluded.profile,
  release_date = excluded.release_date,
  year = excluded.year,
  composer = excluded.composer,
  copyright = excluded.copyright,
  language = excluded.language,
  spotify_id = NULL,
  apple_id = NULL,
  explicit = false,
  album_id = excluded.album_id,
  musician_id = excluded.musician_id,
  updated_at = CURRENT_TIMESTAMP
RETURNING id;

-- name: LinkMusicTrackApple :exec
-- iTunes files always carry their track number, so none is filled in.
UPDATE tracks
SET
  apple_id = sqlc.arg(apple_id),
  explicit = sqlc.arg(explicit),
  updated_at = CURRENT_TIMESTAMP
WHERE id = sqlc.arg(id)
  AND (apple_id IS NOT sqlc.arg(apple_id) OR explicit IS NOT sqlc.arg(explicit));

-- name: LinkMusicTrackSpotify :exec
-- Guarded so an unchanged link does not advance updated_at; a match never
-- changes an album's structure.
UPDATE tracks
SET
  spotify_id = sqlc.arg(spotify_id),
  explicit = CASE WHEN apple_id IS NULL THEN sqlc.arg(explicit) ELSE explicit END,
  updated_at = CURRENT_TIMESTAMP
WHERE id = sqlc.arg(id)
  AND (spotify_id IS NOT sqlc.arg(spotify_id) OR (apple_id IS NULL AND explicit IS NOT sqlc.arg(explicit)));

-- name: GetTracksByAlbumID :many
SELECT
  id,
  title,
  codec,
  mime_type,
  track_index,
  duration,
  disc,
  channel_layout,
  bit_rate,
  explicit,
  album_id,
  musician_id
FROM tracks
WHERE album_id = ?
-- Untagged tracks share track_index 0, so id keeps their order stable;
-- idx_track_album ends in the rowid, which serves the third term.
ORDER BY
  disc ASC,
  track_index ASC,
  id ASC;

-- name: GetTracksAlphabetical :many
-- The page comes from idx_track_alpha alone so skipped OFFSET rows cost an
-- index step each. CROSS JOIN keeps the page as the outer loop; otherwise the
-- planner walks every track in index order.
-- after_title and after_id name the track before the page; an empty title and 0
-- start the list. The test on letter alone is the one the index can seek by.
WITH after AS (
  SELECT
    CASE
      WHEN UPPER(SUBSTR(title, 1, 1)) BETWEEN 'A' AND 'Z' THEN UPPER(SUBSTR(title, 1, 1))
      ELSE '#'
    END AS letter,
    UPPER(title) AS upper_title,
    id
  FROM (
    SELECT
      CAST(sqlc.arg(after_title) AS TEXT) AS title,
      CAST(sqlc.arg(after_id) AS INTEGER) AS id
  )
)
SELECT
  t.id,
  t.title,
  t.duration,
  t.codec,
  t.mime_type,
  t.bit_rate,
  a.id AS album_id,
  a.title AS album_title,
  a.cover AS album_cover,
  m.id AS musician_id,
  m.name AS musician_name
FROM (
  SELECT id, letter, upper_title
  FROM (
    SELECT
      id,
      CASE
        WHEN UPPER(SUBSTR(title, 1, 1)) BETWEEN 'A' AND 'Z' THEN UPPER(SUBSTR(title, 1, 1))
        ELSE '#'
      END AS letter,
      UPPER(title) AS upper_title
    FROM tracks
  )
  WHERE letter >= (SELECT letter FROM after)
    AND (
      (SELECT id FROM after) = 0
      OR (letter, upper_title, id) > (SELECT letter, upper_title, id FROM after)
    )
  ORDER BY letter, upper_title, id
  LIMIT sqlc.arg(row_limit)
  OFFSET sqlc.arg(row_offset)
) AS page
CROSS JOIN tracks AS t
  ON t.id = page.id
LEFT JOIN albums AS a
  ON t.album_id = a.id
LEFT JOIN musicians AS m
  ON t.musician_id = m.id
ORDER BY page.letter, page.upper_title, page.id;

-- name: GetTracksCount :one
SELECT
  COUNT(*)
FROM tracks;

-- name: GetAlbumsCount :one
SELECT
  COUNT(*)
FROM albums;

-- name: GetMusiciansCount :one
SELECT
  COUNT(*)
FROM musicians;

-- name: GetMusicLibraryCounts :one
SELECT
  (SELECT COUNT(*) FROM tracks) AS tracks_count,
  (SELECT COUNT(*) FROM albums) AS albums_count,
  (SELECT COUNT(*) FROM musicians) AS musicians_count;

-- name: GetRandomTracks :many
-- The random pick runs over the bare tracks primary key so the joins run only
-- for chosen rows; the outer ORDER BY RANDOM() re-shuffles the winners.
-- exclude_ids stops an endless shuffle queue from re-sampling duplicates when
-- the library is smaller than the queue.
SELECT
  t.id,
  t.title,
  t.duration,
  t.codec,
  t.mime_type,
  t.bit_rate,
  a.id AS album_id,
  a.title AS album_title,
  a.cover AS album_cover,
  m.id AS musician_id,
  m.name AS musician_name
FROM tracks AS t
LEFT JOIN albums AS a
  ON t.album_id = a.id
LEFT JOIN musicians AS m
  ON t.musician_id = m.id
WHERE t.id IN (
  SELECT candidate.id
  FROM tracks AS candidate
  -- JSON array instead of sqlc.slice() keeps the SQL text constant and
  -- preparable; json_each('[]') yields no rows so NOT IN is true, where an
  -- empty slice renders `NOT IN (NULL)` and matches nothing.
  WHERE candidate.id NOT IN (
    SELECT value FROM json_each(CAST(sqlc.arg(exclude_ids) AS TEXT))
  )
  ORDER BY RANDOM()
  LIMIT sqlc.arg(row_limit)
)
ORDER BY RANDOM();

-- name: DeleteMissingTrack :execrows
DELETE FROM tracks WHERE id = ? AND file_path = ?;

-- name: MoveTrackFile :execrows
UPDATE tracks SET file_path = sqlc.arg(new_path), file_name = sqlc.arg(file_name)
WHERE id = sqlc.arg(id) AND file_path = sqlc.arg(file_path);

-- name: ForgetTrackFingerprintHash :execrows
-- A moved file whose name or folders can give it its title, album, artist or
-- numbers, or that moved into a disc folder (into_disc_folder), forgets its
-- content digest so the next run resolves it again. A disc tag outranks the
-- folder, so a tagged disc keeps its digest and provider pairing. The rest of
-- the fingerprint stays so a second move is recognized.
UPDATE track_file_fingerprints SET sha256 = zeroblob(32)
WHERE track_file_fingerprints.track_id = sqlc.arg(id) AND (
  (CAST(sqlc.arg(into_disc_folder) AS BOOLEAN) AND EXISTS (
    SELECT 1 FROM tracks t WHERE t.id = track_file_fingerprints.track_id AND t.disc = 0
  ))
  OR EXISTS (
    SELECT 1 FROM music_track_metadata m WHERE m.track_id = track_file_fingerprints.track_id AND m.path_dependent
  )
);
