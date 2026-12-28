-- name: CreateWatchRoom :one
INSERT INTO watch_rooms (
  owner_user_id,
  movie_id,
  playback_mode,
  audio_track,
  subtitle_track,
  audio_stream_index,
  audio_language,
  subtitle_stream_index,
  subtitle_language
)
VALUES
  (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: AddWatchRoomMember :exec
INSERT INTO watch_room_members (
  room_id,
  user_id
)
VALUES
  (?, ?);

-- name: GetWatchRoomByID :one
SELECT
  owner_user_id
FROM watch_rooms
WHERE id = ?
LIMIT 1;

-- name: GetWatchRoomsForUser :many
-- The movie_id foreign key cascades, so the inner join drops no room.
SELECT
  wr.id, wr.owner_user_id, wr.movie_id, wr.playback_mode, wr.created_at,
  m.title AS movie_title,
  m.poster_path AS movie_poster_path
FROM watch_rooms AS wr
INNER JOIN watch_room_members AS wrm
  ON wr.id = wrm.room_id
INNER JOIN movies AS m
  ON m.id = wr.movie_id
WHERE wrm.user_id = ?
-- created_at has one-second resolution; the id orders rooms created in the
-- same second.
ORDER BY wr.created_at DESC, wr.id DESC;

-- name: GetWatchRoomMembers :many
SELECT
  u.id,
  u.name,
  u.avatar
FROM watch_room_members AS wrm
INNER JOIN users AS u
  ON wrm.user_id = u.id
WHERE wrm.room_id = ?
-- The owner and first invitees join in the same second, owner first, so id
-- breaks the tie.
ORDER BY wrm.created_at ASC, wrm.id ASC;

-- name: GetWatchRoomMembersByRoomIDs :many
SELECT
  wrm.room_id,
  u.id,
  u.name,
  u.avatar
FROM watch_room_members AS wrm
INNER JOIN users AS u
  ON wrm.user_id = u.id
WHERE wrm.room_id IN (sqlc.slice(room_ids))
ORDER BY wrm.room_id ASC, wrm.created_at ASC, wrm.id ASC;

-- name: GetWatchRoomForMember :one
-- The auth check for every room media request; sql.ErrNoRows covers both "no
-- such room" and "not a member", which callers deliberately do not distinguish.
SELECT wr.*
FROM watch_rooms AS wr
INNER JOIN watch_room_members AS wrm
  ON wrm.room_id = wr.id
WHERE wr.id = ?
  AND wrm.user_id = ?
LIMIT 1;

-- name: GetWatchRoomForMemberWithSummary :one
-- Adds the member's presence summary and the movie's duration for the websocket
-- upgrade only; HTTP media requests keep the leaner GetWatchRoomForMember.
SELECT
  wr.*,
  u.name AS member_name,
  u.avatar AS member_avatar,
  m.duration AS movie_duration
FROM watch_rooms AS wr
INNER JOIN watch_room_members AS wrm
  ON wrm.room_id = wr.id
INNER JOIN users AS u
  ON u.id = wrm.user_id
INNER JOIN movies AS m
  ON m.id = wr.movie_id
WHERE wr.id = ?
  AND wrm.user_id = ?
LIMIT 1;

-- name: IsWatchRoomMember :one
-- No row means no such room.
SELECT
  EXISTS (
    SELECT 1
    FROM watch_room_members AS wrm
    WHERE wrm.room_id = wr.id
      AND wrm.user_id = sqlc.arg(user_id)
  ) AS is_member
FROM watch_rooms AS wr
WHERE wr.id = sqlc.arg(room_id);

-- name: DeleteWatchRoom :exec
DELETE FROM watch_rooms
WHERE id = ?;

-- name: CountUsersByIDs :one
SELECT
  COUNT(*)
FROM users
WHERE id IN (sqlc.slice(ids));

-- name: ListWatchRoomIDsByMovieID :many
SELECT id FROM watch_rooms
WHERE movie_id = ?
ORDER BY id;

-- name: ListWatchRoomIDsByOwnerID :many
-- Ids are read in the same transaction so live room state can be torn down
-- after commit.
SELECT id FROM watch_rooms
WHERE owner_user_id = ?
ORDER BY id;

-- name: ListWatchRoomMemberIDs :many
SELECT user_id FROM watch_room_members
WHERE room_id = ?
ORDER BY user_id;

-- name: RemoveWatchRoomMember :execrows
DELETE FROM watch_room_members
WHERE room_id = ?
  AND user_id = ?;

-- name: ListWatchRoomIDsByMemberID :many
SELECT room_id FROM watch_room_members AS wrm
INNER JOIN watch_rooms AS wr
  ON wr.id = wrm.room_id
WHERE wrm.user_id = ?
  AND wr.owner_user_id != wrm.user_id
ORDER BY room_id;

-- name: UpdateWatchRoomSettings :execrows
UPDATE watch_rooms
SET
  playback_mode = ?,
  audio_track = ?,
  subtitle_track = ?,
  audio_stream_index = ?,
  audio_language = ?,
  subtitle_stream_index = ?,
  subtitle_language = ?
WHERE id = ?;
