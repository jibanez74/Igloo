-- name: GetShowRemuxSafetyVerdict :one
-- The caller treats a stored-fingerprint mismatch as a miss.
SELECT
  fingerprint,
  safe,
  reason
FROM show_remux_safety_verdicts
WHERE file_id = ?
  AND stream_index = ?;

-- name: UpsertShowRemuxSafetyVerdict :exec
INSERT INTO show_remux_safety_verdicts (
  file_id,
  stream_index,
  fingerprint,
  safe,
  reason
)
VALUES
  (?, ?, ?, ?, ?)
ON CONFLICT (file_id, stream_index) DO UPDATE
SET
  fingerprint = excluded.fingerprint,
  safe = excluded.safe,
  reason = excluded.reason;
