-- name: GetRemuxSafetyVerdict :one
-- The caller treats a stored-fingerprint mismatch as a miss.
SELECT
  fingerprint,
  safe,
  reason
FROM remux_safety_verdicts
WHERE movie_id = ?
  AND stream_index = ?;

-- name: UpsertRemuxSafetyVerdict :exec
INSERT INTO remux_safety_verdicts (
  movie_id,
  stream_index,
  fingerprint,
  safe,
  reason
)
VALUES
  (?, ?, ?, ?, ?)
ON CONFLICT (movie_id, stream_index) DO UPDATE
SET
  fingerprint = excluded.fingerprint,
  safe = excluded.safe,
  reason = excluded.reason;
