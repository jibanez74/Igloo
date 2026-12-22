-- name: UpsertTrackFileFingerprint :execrows
INSERT INTO track_file_fingerprints (track_id, mtime_ns, ctime_ns, device, inode, sha256)
SELECT id, sqlc.arg(mtime_ns), sqlc.arg(ctime_ns), sqlc.arg(device), sqlc.arg(inode), sqlc.arg(sha256)
FROM tracks
WHERE file_path = sqlc.arg(file_path)
ON CONFLICT (track_id) DO UPDATE SET
 mtime_ns = excluded.mtime_ns,
 ctime_ns = excluded.ctime_ns,
 device = excluded.device,
 inode = excluded.inode,
 sha256 = excluded.sha256;

-- name: UpsertMovieFileFingerprint :execrows
INSERT INTO movie_file_fingerprints (movie_id, mtime_ns, ctime_ns, device, inode)
SELECT id, sqlc.arg(mtime_ns), sqlc.arg(ctime_ns), sqlc.arg(device), sqlc.arg(inode)
FROM movies
WHERE file_path = sqlc.arg(file_path)
ON CONFLICT (movie_id) DO UPDATE SET
 mtime_ns = excluded.mtime_ns,
 ctime_ns = excluded.ctime_ns,
 device = excluded.device,
 inode = excluded.inode;

-- name: DeleteMovieRemuxSafetyVerdicts :exec
DELETE FROM remux_safety_verdicts WHERE movie_id = ?;

-- name: GetMovieEnrichmentBaseline :one
SELECT m.id, m.file_path, m.tmdb_id, m.size, f.mtime_ns, f.ctime_ns, f.device, f.inode,
 EXISTS (SELECT 1 FROM movie_tmdb_retries AS r WHERE r.movie_id = m.id) AS pending_retry
FROM movies AS m JOIN movie_file_fingerprints AS f ON f.movie_id = m.id
WHERE m.file_path = ?;
