-- name: GetMusicProviderMatch :one
SELECT provider, status, reason
FROM music_provider_matches
WHERE entity_type = ? AND entity_id = ? AND provider = ?;

-- name: UpsertMusicProviderMatch :exec
INSERT INTO music_provider_matches (entity_type, entity_id, provider, status, reason, candidate, score, attempts, failed_at, retry_after)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (entity_type, entity_id, provider) DO UPDATE
SET status = excluded.status, reason = excluded.reason, candidate = excluded.candidate, score = excluded.score,
  attempts = excluded.attempts, failed_at = excluded.failed_at, retry_after = excluded.retry_after;

-- name: GetMusicProviderMatchFailure :one
-- The failure bookkeeping of the provider's failed outcome for the entity; no
-- row otherwise.
SELECT attempts, failed_at, retry_after
FROM music_provider_matches
WHERE entity_type = ? AND entity_id = ? AND provider = ? AND status = 'failed';

-- name: DeleteMusicProviderMatches :exec
-- Every provider's outcome for the entity.
DELETE FROM music_provider_matches WHERE entity_type = ? AND entity_id = ?;
