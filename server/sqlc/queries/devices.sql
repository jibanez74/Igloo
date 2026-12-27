-- name: CreateDevice :one
-- No row once the user is deleted or their password changed after
-- session_version was read: both revoke every device token, so one being issued
-- meanwhile must not appear.
INSERT INTO devices (
  user_id,
  name,
  platform,
  app_version,
  token_hash
)
SELECT
  u.id,
  CAST(sqlc.arg(name) AS TEXT),
  CAST(sqlc.arg(platform) AS TEXT),
  CAST(sqlc.narg(app_version) AS TEXT),
  CAST(sqlc.arg(token_hash) AS TEXT)
FROM users AS u
WHERE u.id = sqlc.arg(user_id)
  AND u.session_version = sqlc.arg(session_version)
RETURNING id, name, platform, app_version, created_at, last_used_at;

-- name: GetDeviceByTokenHash :one
SELECT id, user_id, last_used_at
FROM devices
WHERE token_hash = ?
LIMIT 1;

-- name: GetDevicesByUser :many
SELECT
  id,
  name,
  platform,
  app_version,
  created_at,
  last_used_at
FROM devices
WHERE user_id = ?
ORDER BY last_used_at DESC, id DESC;

-- name: UpdateDeviceLastUsed :exec
UPDATE devices
SET last_used_at = CURRENT_TIMESTAMP
WHERE id = ?;

-- name: RenameDevice :execrows
UPDATE devices
SET name = sqlc.arg(name)
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id);

-- name: DeleteDeviceForUser :execrows
DELETE FROM devices
WHERE id = sqlc.arg(id)
  AND user_id = sqlc.arg(user_id);

-- name: DeleteDevice :exec
DELETE FROM devices
WHERE id = ?;

-- name: DeleteDevicesUnusedSince :execrows
DELETE FROM devices
WHERE last_used_at < sqlc.arg(cutoff);

-- name: DeleteDevicesForUser :exec
-- A password change or reset revokes every device token the user holds.
DELETE FROM devices
WHERE user_id = ?;
