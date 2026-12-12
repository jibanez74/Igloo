-- name: GetShow :one
SELECT * FROM shows WHERE id = ?;

-- name: GetLatestShows :many
-- CURRENT_TIMESTAMP has second resolution, so id breaks bulk-scan ties.
SELECT id, name, poster_path, premiere_year FROM shows ORDER BY created_at DESC, id DESC LIMIT 12;

-- name: GetShowsCount :one
SELECT COUNT(*) FROM shows;

-- name: GetShowsLibraryCounts :one
-- show_seasons and show_episodes hold only what the scanner found on disk
-- (UpsertLocalShowEpisode is the sole writer; Prune* drops rows whose files are
-- gone), so COUNT(*) is the library total; TMDB's figures live in tmdb_*_count.
SELECT
  (SELECT COUNT(*) FROM shows) AS shows_count,
  (SELECT COUNT(*) FROM show_seasons) AS seasons_count,
  (SELECT COUNT(*) FROM show_episodes) AS episodes_count;

-- name: GetShowsLibraryAsc :many
-- id tie-breaker keeps LIMIT/OFFSET stable when names match.
SELECT id, name, poster_path, premiere_year, certification
FROM shows
ORDER BY LOWER(name) ASC, id ASC
LIMIT ? OFFSET ?;

-- name: GetShowsLibraryDesc :many
-- id tie-breaker keeps LIMIT/OFFSET stable when names match.
SELECT id, name, poster_path, premiere_year, certification
FROM shows
ORDER BY LOWER(name) DESC, id DESC
LIMIT ? OFFSET ?;

-- name: GetShowGenresWithCounts :many
SELECT
  g.id AS genre_id,
  g.tag AS genre_tag,
  COUNT(sg.show_id) AS show_count,
  CAST((
    SELECT json_group_array(candidate.backdrop_path)
    FROM (
      SELECT s.backdrop_path
      FROM show_genres AS sg2
      INNER JOIN shows AS s ON s.id = sg2.show_id
      WHERE sg2.genre_id = g.id AND s.backdrop_path <> ''
      ORDER BY sg2.show_id DESC
      LIMIT 8
    ) AS candidate
  ) AS TEXT) AS backdrop_candidates
FROM genres AS g
INNER JOIN show_genres AS sg ON sg.genre_id = g.id
WHERE g.genre_type = 'show'
GROUP BY g.id, g.tag
ORDER BY LOWER(g.tag) ASC;

-- name: CountShowsForGenre :one
SELECT COUNT(*) FROM show_genres WHERE genre_id = ?;

-- name: GetShowsByGenreAsc :many
SELECT s.id, s.name, s.poster_path, s.premiere_year, s.certification
FROM shows AS s
INNER JOIN show_genres AS sg ON sg.show_id = s.id
WHERE sg.genre_id = ?
ORDER BY LOWER(s.name) ASC, s.id ASC
LIMIT ? OFFSET ?;

-- name: GetShowsByGenreDesc :many
SELECT s.id, s.name, s.poster_path, s.premiere_year, s.certification
FROM shows AS s
INNER JOIN show_genres AS sg ON sg.show_id = s.id
WHERE sg.genre_id = ?
ORDER BY LOWER(s.name) DESC, s.id DESC
LIMIT ? OFFSET ?;

-- name: UpsertLocalShow :one
INSERT INTO shows (directory_path, local_name, premiere_year, name) VALUES (?, ?, ?, ?) ON CONFLICT (directory_path) DO UPDATE SET id = shows.id RETURNING *;

-- name: UpdateShowMetadata :exec
UPDATE shows SET name = ?, tmdb_id = ?, imdb_id = ?, original_name = ?, overview = ?, tagline = ?, language = ?, origin_countries = ?, first_air_date = ?, last_air_date = ?, status = ?, type = ?, adult = ?, poster_path_source = ?, backdrop_path_source = ?, homepage = ?, vote_average = ?, vote_count = ?, popularity = ?, certification = ?, tmdb_season_count = ?, tmdb_episode_count = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: MarkShowRetry :exec
INSERT INTO show_tmdb_retries (show_id) VALUES (?) ON CONFLICT (show_id) DO UPDATE SET attempts = 0, last_attempt_at = NULL;

-- name: RecordShowTmdbMiss :exec
INSERT INTO show_tmdb_retries (show_id, attempts, last_attempt_at) VALUES (?, 1, ?)
ON CONFLICT (show_id) DO UPDATE SET attempts = show_tmdb_retries.attempts + 1, last_attempt_at = excluded.last_attempt_at;

-- name: ClearShowRetry :exec
DELETE FROM show_tmdb_retries WHERE show_id = ?;

-- name: GetShowSeason :one
SELECT * FROM show_seasons WHERE id = ?;

-- name: UpsertLocalShowSeason :one
INSERT INTO show_seasons (show_id, season_number, name) VALUES (?, ?, ?) ON CONFLICT (show_id, season_number) DO UPDATE SET id = show_seasons.id RETURNING *;

-- name: UpdateShowSeasonMetadata :exec
UPDATE show_seasons SET name = ?, tmdb_id = ?, overview = ?, air_date = ?, poster_path_source = ?, vote_average = ?, tmdb_episode_count = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: MarkShowSeasonRetry :exec
INSERT INTO show_season_tmdb_retries (season_id) VALUES (?) ON CONFLICT (season_id) DO NOTHING;

-- name: RecordShowSeasonTmdbMiss :exec
INSERT INTO show_season_tmdb_retries (season_id, attempts, last_attempt_at) VALUES (?, 1, ?)
ON CONFLICT (season_id) DO UPDATE SET attempts = show_season_tmdb_retries.attempts + 1, last_attempt_at = excluded.last_attempt_at;

-- name: ClearShowSeasonRetry :exec
DELETE FROM show_season_tmdb_retries WHERE season_id = ?;

-- name: GetShowEpisode :one
SELECT * FROM show_episodes WHERE id = ?;

-- name: GetShowEpisodeMatchContext :one
-- What a manual TMDB match needs to know about a local episode.
SELECT
  e.id,
  e.episode_number,
  e.name,
  e.tmdb_id,
  e.tmdb_season_number,
  e.tmdb_episode_number,
  se.season_number,
  sh.tmdb_id AS show_tmdb_id
FROM show_episodes e
JOIN show_seasons se ON se.id = e.season_id
JOIN shows sh ON sh.id = se.show_id
WHERE e.id = ?;

-- name: UpsertLocalShowEpisode :one
INSERT INTO show_episodes (season_id, episode_number, name) VALUES (?, ?, ?) ON CONFLICT (season_id, episode_number) DO UPDATE SET id = show_episodes.id RETURNING *;

-- name: NameUnmatchedShowEpisode :exec
UPDATE show_episodes SET name = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND tmdb_id IS NULL;

-- name: UpdateShowEpisodeMetadata :exec
UPDATE show_episodes SET name = ?, tmdb_id = ?, tmdb_season_number = ?, tmdb_episode_number = ?, overview = ?, air_date = ?, still_path_source = ?, production_code = ?, tmdb_runtime = ?, vote_average = ?, vote_count = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?;

-- name: MarkShowEpisodeRetry :exec
INSERT INTO show_episode_tmdb_retries (episode_id) VALUES (?) ON CONFLICT (episode_id) DO UPDATE SET attempts = 0, last_attempt_at = NULL;

-- name: EnsureShowEpisodeRetry :exec
INSERT INTO show_episode_tmdb_retries (episode_id) VALUES (?) ON CONFLICT (episode_id) DO NOTHING;

-- name: RecordShowEpisodeTmdbMiss :exec
UPDATE show_episode_tmdb_retries SET attempts = attempts + 1, last_attempt_at = ? WHERE episode_id = ?;

-- name: CountShowEpisodeRetry :one
SELECT COUNT(*) FROM show_episode_tmdb_retries WHERE episode_id = ?;

-- name: ClearShowEpisodeRetry :exec
DELETE FROM show_episode_tmdb_retries WHERE episode_id = ?;

-- name: GetShowSeasons :many
SELECT * FROM show_seasons WHERE show_id = ? ORDER BY season_number;

-- name: GetShowEpisodes :many
SELECT * FROM show_episodes WHERE season_id = ? ORDER BY episode_number;

-- name: GetPendingShows :many
-- The season and episode branches are uncorrelated so each list is built once
-- from its retry table (CROSS JOIN keeps the small retry table outermost)
-- instead of walking every season and episode; the OR builds them only when a
-- show has no show-level retry row.
SELECT sqlc.embed(s), r.show_id IS NOT NULL AS pending_retry, r.attempts AS retry_attempts, r.last_attempt_at
FROM shows s LEFT JOIN show_tmdb_retries r ON r.show_id = s.id
WHERE s.id > sqlc.arg(after_id) AND (
 r.show_id IS NOT NULL OR
 s.id IN (SELECT se.show_id FROM show_season_tmdb_retries sr CROSS JOIN show_seasons se ON se.id = sr.season_id) OR
 s.id IN (SELECT se.show_id FROM show_episode_tmdb_retries er CROSS JOIN show_episodes e ON e.id = er.episode_id CROSS JOIN show_seasons se ON se.id = e.season_id))
 ORDER BY s.id LIMIT 100;

-- name: GetShowPendingSeasons :many
SELECT r.season_id, r.attempts, r.last_attempt_at FROM show_season_tmdb_retries r JOIN show_seasons se ON se.id = r.season_id WHERE se.show_id = ?;

-- name: GetShowPendingEpisodes :many
SELECT r.episode_id, r.attempts, r.last_attempt_at, e.tmdb_id FROM show_episode_tmdb_retries r JOIN show_episodes e ON e.id = r.episode_id JOIN show_seasons se ON se.id = e.season_id WHERE se.show_id = ?;

-- The names of the files behind a show's episodes, for the episode titles they
-- carry. file_episodes is how many episodes the file holds.
-- name: GetShowEpisodeFileNames :many
SELECT l.episode_id, l.episode_order, f.file_name,
 (SELECT COUNT(*) FROM show_episode_files n WHERE n.file_id = f.id) AS file_episodes
FROM show_seasons se JOIN show_files f ON f.season_id = se.id JOIN show_episode_files l ON l.file_id = f.id
WHERE se.show_id = ? ORDER BY l.episode_id, f.id;

-- name: GetShowEpisodeCopies :many
SELECT e.name, e.episode_number, e.tmdb_id, l.episode_order, f.file_name,
 (SELECT COUNT(*) FROM show_episode_files n WHERE n.file_id = f.id) AS file_episodes
FROM show_episode_files l JOIN show_files f ON f.id = l.file_id JOIN show_episodes e ON e.id = l.episode_id
WHERE l.episode_id = ? ORDER BY l.file_id;

-- The TMDB episodes a show's local episodes already hold.
-- name: GetShowEpisodeTmdbClaims :many
SELECT e.id, e.tmdb_id FROM show_episodes e JOIN show_seasons se ON se.id = e.season_id
WHERE se.show_id = ? AND e.tmdb_id IS NOT NULL ORDER BY e.id;

-- name: CountShowEpisodeTmdbHolders :one
SELECT COUNT(*) FROM show_episodes e JOIN show_seasons se ON se.id = e.season_id
WHERE se.show_id = ? AND e.tmdb_id = ? AND e.id <> sqlc.arg(except_episode_id);

-- name: CountShowRetries :one
SELECT (SELECT COUNT(*) FROM show_tmdb_retries) + (SELECT COUNT(*) FROM show_season_tmdb_retries) + (SELECT COUNT(*) FROM show_episode_tmdb_retries);

-- name: GetShowFileByPath :one
SELECT * FROM show_files WHERE file_path = ?;

-- name: UpsertShowFile :one
INSERT INTO show_files (season_id, file_path, file_name, size, container, mime_type, duration) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (file_path) DO UPDATE SET size = excluded.size, container = excluded.container, mime_type = excluded.mime_type, duration = excluded.duration, updated_at = CURRENT_TIMESTAMP RETURNING *;

-- name: LinkShowEpisodeFile :exec
INSERT INTO show_episode_files (episode_id, file_id, season_id, episode_order) VALUES (?, ?, ?, ?);

-- name: DeleteShowFileLinks :exec
DELETE FROM show_episode_files WHERE file_id = ?;

-- name: GetShowScanEpisodeLinks :many
SELECT file_id, episode_id FROM show_episode_files ORDER BY file_id, episode_order;

-- name: GetShowScanEpisodeLinksUnder :many
SELECT l.file_id, l.episode_id FROM show_episode_files l JOIN show_files f ON f.id = l.file_id
WHERE f.file_path = sqlc.arg(path) OR (f.file_path >= sqlc.arg(lower) AND f.file_path < sqlc.arg(upper))
ORDER BY l.file_id, l.episode_order;

-- name: UpsertShowFingerprint :exec
INSERT INTO show_file_fingerprints (file_id, mtime_ns, ctime_ns, device, inode) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (file_id) DO UPDATE SET mtime_ns = excluded.mtime_ns, ctime_ns = excluded.ctime_ns, device = excluded.device, inode = excluded.inode;

-- name: GetShowScanIndex :many
SELECT f.id, f.season_id, f.file_path, f.size, fp.mtime_ns, fp.ctime_ns, fp.device, fp.inode FROM show_files f LEFT JOIN show_file_fingerprints fp ON fp.file_id = f.id;

-- name: GetShowScanIndexUnder :many
SELECT f.id, f.season_id, f.file_path, f.size, fp.mtime_ns, fp.ctime_ns, fp.device, fp.inode FROM show_files f LEFT JOIN show_file_fingerprints fp ON fp.file_id = f.id
WHERE f.file_path = sqlc.arg(path) OR (f.file_path >= sqlc.arg(lower) AND f.file_path < sqlc.arg(upper));

-- name: DeleteMissingShowFile :one
DELETE FROM show_files WHERE id = ? AND file_path = ? RETURNING season_id;

-- Pruning is scoped to the touched season: a full-table NOT EXISTS per file did
-- not scale.
-- name: PruneShowSeasonEpisodes :exec
DELETE FROM show_episodes WHERE show_episodes.season_id = ? AND NOT EXISTS (SELECT 1 FROM show_episode_files l WHERE l.episode_id = show_episodes.id);

-- name: PruneShowSeason :one
DELETE FROM show_seasons WHERE show_seasons.id = ? AND NOT EXISTS (SELECT 1 FROM show_files f WHERE f.season_id = show_seasons.id) RETURNING show_id;

-- name: PruneShow :exec
DELETE FROM shows WHERE shows.id = ? AND NOT EXISTS (SELECT 1 FROM show_seasons s WHERE s.show_id = shows.id);

-- name: DeleteShowFileVideoStreams :exec
DELETE FROM show_video_streams
WHERE file_id = ?;

-- name: InsertShowVideoStream :exec
INSERT INTO show_video_streams (
  file_id,
  stream_index,
  codec,
  codec_profile,
  codec_level,
  bit_rate,
  width,
  height,
  coded_width,
  coded_height,
  aspect_ratio,
  frame_rate,
  avg_frame_rate,
  bit_depth,
  pixel_format,
  color_range,
  color_space,
  color_primaries,
  color_transfer,
  field_order,
  rotation,
  dv_profile,
  dv_bl_signal_compatibility_id,
  language,
  title
)
VALUES
  (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeleteShowFileAudioStreams :exec
DELETE FROM show_audio_streams
WHERE file_id = ?;

-- name: InsertShowAudioStream :exec
INSERT INTO show_audio_streams (
  file_id,
  stream_index,
  codec,
  codec_profile,
  bit_rate,
  sample_rate,
  channels,
  channel_layout,
  language,
  title,
  is_default
)
VALUES
  (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeleteShowFileSubtitles :exec
DELETE FROM show_subtitles
WHERE file_id = ?;

-- name: InsertShowSubtitle :exec
INSERT INTO show_subtitles (
  file_id,
  stream_index,
  codec,
  language,
  title,
  is_forced,
  is_default
)
VALUES
  (?, ?, ?, ?, ?, ?, ?);

-- name: DeleteShowFileChapters :exec
DELETE FROM show_chapters
WHERE file_id = ?;

-- name: InsertShowChapter :exec
INSERT INTO show_chapters (
  file_id,
  title,
  start_time
)
VALUES
  (?, ?, ?);

-- name: UpsertNetwork :one
INSERT INTO networks (tmdb_id, name, logo_source, country) VALUES (?, ?, ?, ?) ON CONFLICT (tmdb_id) DO UPDATE SET name = excluded.name, logo_source = excluded.logo_source, country = excluded.country RETURNING id;

-- name: DeleteShowCast :exec
DELETE FROM show_cast WHERE show_id = ?;

-- name: CreateShowCast :exec
INSERT INTO show_cast (show_id, artist_id, character, cast_order, credit_id, episode_count) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowCrew :exec
DELETE FROM show_crew WHERE show_id = ?;

-- name: CreateShowCrew :exec
INSERT INTO show_crew (show_id, artist_id, department, job, credit_id, episode_count) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowGenre :exec
DELETE FROM show_genres WHERE show_id = ?;

-- name: CreateShowGenre :exec
INSERT INTO show_genres (show_id, genre_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowProductionCompany :exec
DELETE FROM show_production_companies WHERE show_id = ?;

-- name: CreateShowProductionCompany :exec
INSERT INTO show_production_companies (show_id, production_company_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowNetwork :exec
DELETE FROM show_networks WHERE show_id = ?;

-- name: CreateShowNetwork :exec
INSERT INTO show_networks (show_id, network_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowCreator :exec
DELETE FROM show_creators WHERE show_id = ?;

-- name: CreateShowCreator :exec
INSERT INTO show_creators (show_id, artist_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowExtraVideo :exec
DELETE FROM show_extra_videos WHERE show_id = ?;

-- name: CreateShowExtraVideo :exec
INSERT INTO show_extra_videos (show_id, extra_video_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowSeasonCast :exec
DELETE FROM show_season_cast WHERE season_id = ?;

-- name: CreateShowSeasonCast :exec
INSERT INTO show_season_cast (season_id, artist_id, character, cast_order, credit_id, episode_count) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowSeasonCrew :exec
DELETE FROM show_season_crew WHERE season_id = ?;

-- name: CreateShowSeasonCrew :exec
INSERT INTO show_season_crew (season_id, artist_id, department, job, credit_id, episode_count) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowSeasonExtraVideo :exec
DELETE FROM show_season_extra_videos WHERE season_id = ?;

-- name: CreateShowSeasonExtraVideo :exec
INSERT INTO show_season_extra_videos (season_id, extra_video_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowEpisodeCrew :exec
DELETE FROM show_episode_crew WHERE episode_id = ?;

-- name: CreateShowEpisodeCrew :exec
INSERT INTO show_episode_crew (episode_id, artist_id, department, job, credit_id, episode_count) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: DeleteShowEpisodeGuestCast :exec
DELETE FROM show_episode_guest_cast WHERE episode_id = ?;

-- name: CreateShowEpisodeGuestCast :exec
INSERT INTO show_episode_guest_cast (episode_id, artist_id, character, cast_order, credit_id, episode_count) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING;

-- name: GetShowDetails :one
-- Explicit projections never expose directory_path or local_name; seasons are
-- addressed by number, not internal id.
SELECT
  id,
  name,
  original_name,
  premiere_year,
  tmdb_id,
  overview,
  tagline,
  language,
  origin_countries,
  first_air_date,
  last_air_date,
  status,
  type,
  poster_path,
  backdrop_path,
  vote_average,
  vote_count,
  certification,
  tmdb_season_count,
  tmdb_episode_count
FROM shows
WHERE id = ?
LIMIT 1;

-- name: GetShowSeasonSummaries :many
-- Pruning deletes episodes that lost their last file, so the stored count is
-- the available count. Specials (season 0) sort last.
SELECT
  s.id,
  s.season_number,
  s.name,
  s.overview,
  s.air_date,
  s.poster_path,
  s.tmdb_episode_count,
  COUNT(e.id) AS available_episode_count
FROM show_seasons AS s
LEFT JOIN show_episodes AS e
  ON e.season_id = s.id
WHERE s.show_id = ?
GROUP BY s.id
ORDER BY
  s.season_number = 0,
  s.season_number;

-- name: GetShowSeasonSummaryByNumber :one
SELECT
  s.id,
  s.season_number,
  s.name,
  s.overview,
  s.air_date,
  s.poster_path,
  s.tmdb_episode_count,
  COUNT(e.id) AS available_episode_count
FROM show_seasons AS s
LEFT JOIN show_episodes AS e
  ON e.season_id = s.id
WHERE s.show_id = ?
  AND s.season_number = ?
GROUP BY s.id;

-- name: GetShowEpisodesBySeasonNumber :many
-- Addressed by (show_id, season_number) so the route never exposes an internal
-- season id. No file data: one file can back several episodes. The CAST keeps
-- sqlc typing `watched` as a plain bool across the LEFT JOIN.
SELECT
  e.id,
  e.episode_number,
  e.name,
  e.overview,
  e.air_date,
  e.still_path,
  e.tmdb_runtime,
  e.vote_average,
  e.vote_count,
  wp.progress_sec,
  wp.duration_sec,
  CAST((wp.watched IS NOT NULL AND wp.watched) AS BOOLEAN) AS watched
FROM show_episodes AS e
INNER JOIN show_seasons AS s
  ON s.id = e.season_id
LEFT JOIN show_episode_watch_progress AS wp
  ON wp.episode_id = e.id
  AND wp.user_id = sqlc.arg(user_id)
WHERE s.show_id = sqlc.arg(show_id)
  AND s.season_number = sqlc.arg(season_number)
ORDER BY e.episode_number;

-- name: GetShowEpisodePlaybackDetails :one
SELECT
  e.id,
  e.episode_number,
  e.name,
  e.overview,
  e.air_date,
  e.still_path,
  e.tmdb_runtime,
  e.vote_average,
  e.vote_count,
  s.season_number,
  s.name AS season_name,
  sh.id AS show_id,
  sh.name AS show_name,
  sh.poster_path AS show_poster_path,
  sh.backdrop_path AS show_backdrop_path
FROM show_episodes AS e
INNER JOIN show_seasons AS s
  ON s.id = e.season_id
INNER JOIN shows AS sh
  ON sh.id = s.show_id
WHERE e.id = ?
LIMIT 1;

-- name: GetShowNextEpisode :one
-- Next episode in season-listing order (specials last). The candidate's
-- selected file must differ from the one that just played, which skips
-- metadata-only episodes and siblings of a combined file.
SELECT
  n.id,
  ns.season_number,
  n.episode_number,
  n.name,
  n.still_path,
  wp.progress_sec,
  wp.duration_sec,
  CAST((wp.watched IS NOT NULL AND wp.watched) AS BOOLEAN) AS watched
FROM show_episodes AS c
INNER JOIN show_seasons AS cs
  ON cs.id = c.season_id
INNER JOIN show_seasons AS ns
  ON ns.show_id = cs.show_id
INNER JOIN show_episodes AS n
  ON n.season_id = ns.id
LEFT JOIN show_episode_watch_progress AS wp
  ON wp.episode_id = n.id
  AND wp.user_id = sqlc.arg(user_id)
WHERE c.id = sqlc.arg(episode_id)
  AND (
    (ns.season_number = 0) > (cs.season_number = 0)
    OR (
      (ns.season_number = 0) = (cs.season_number = 0)
      AND (
        ns.season_number > cs.season_number
        OR (
          ns.season_number = cs.season_number
          AND n.episode_number > c.episode_number
        )
      )
    )
  )
  -- The EXISTS matters: an episode with no file has a NULL MIN, and NULL IS NOT
  -- <id> is true.
  AND EXISTS (
    SELECT 1
    FROM show_episode_files AS nl
    WHERE nl.episode_id = n.id
  )
  -- Playback resolves an episode to its lowest file id (GetShowFileForEpisode),
  -- so that selected file must differ. IS NOT, not <>, so a current episode
  -- with no file still names a next one.
  AND (
    SELECT MIN(nl.file_id)
    FROM show_episode_files AS nl
    WHERE nl.episode_id = n.id
  ) IS NOT (
    SELECT MIN(cl.file_id)
    FROM show_episode_files AS cl
    WHERE cl.episode_id = c.id
  )
ORDER BY
  ns.season_number = 0,
  ns.season_number,
  n.episode_number
LIMIT 1;

-- name: GetShowFileForEpisode :one
-- The lowest file id is the deterministic playback target for duplicate copies;
-- a combined file is returned whole. Ordering on l.file_id lets the
-- (episode_id, file_id) primary key supply the order.
SELECT
  f.id,
  f.season_id,
  f.file_path,
  f.file_name,
  f.size,
  f.container,
  f.mime_type,
  f.duration,
  f.updated_at
FROM show_episode_files AS l
INNER JOIN show_files AS f
  ON f.id = l.file_id
WHERE l.episode_id = ?
ORDER BY l.file_id
LIMIT 1;

-- name: GetShowFileEpisodeIDs :many
-- Read before a deletion cascades the links away, so runtime caches can be
-- evicted after commit.
SELECT episode_id
FROM show_episode_files
WHERE file_id = ?
ORDER BY episode_order;

-- name: GetShowVideoStreamsByFileID :many
SELECT
  id,
  file_id,
  stream_index,
  codec,
  codec_profile,
  codec_level,
  bit_rate,
  width,
  height,
  coded_width,
  coded_height,
  aspect_ratio,
  frame_rate,
  avg_frame_rate,
  bit_depth,
  pixel_format,
  color_range,
  color_space,
  color_primaries,
  color_transfer,
  field_order,
  rotation,
  dv_profile,
  dv_bl_signal_compatibility_id,
  language,
  title
FROM show_video_streams
WHERE file_id = ?
ORDER BY stream_index;

-- name: GetShowAudioStreamsByFileID :many
SELECT
  id,
  file_id,
  stream_index,
  codec,
  codec_profile,
  bit_rate,
  sample_rate,
  channels,
  channel_layout,
  language,
  title,
  is_default
FROM show_audio_streams
WHERE file_id = ?
ORDER BY stream_index;

-- name: GetShowSubtitlesByFileID :many
SELECT
  id,
  file_id,
  stream_index,
  codec,
  language,
  title,
  is_forced,
  is_default
FROM show_subtitles
WHERE file_id = ?
ORDER BY stream_index;

-- name: GetShowChaptersByFileID :many
SELECT
  id,
  title,
  start_time,
  file_id
FROM show_chapters
WHERE file_id = ?
ORDER BY start_time;

-- name: GetCastByShowID :many
-- credit_id is the stable identity (show_cast has no row id; one artist can
-- have several roles). Capped at 100 rows, following cast_order; the cap is
-- part of the HTTP contract (docs/openapi.json).
SELECT
  sc.credit_id,
  sc.artist_id,
  sc.character,
  sc.cast_order,
  sc.episode_count,
  a.tmdb_id,
  a.name AS artist_name,
  a.profile AS artist_profile
FROM show_cast AS sc
INNER JOIN artist AS a
  ON a.id = sc.artist_id
WHERE sc.show_id = ?
ORDER BY
  sc.cast_order,
  a.name
LIMIT 100;

-- name: GetCrewByShowID :many
-- Same 100-row cap as GetCastByShowID.
SELECT
  sc.credit_id,
  sc.artist_id,
  sc.department,
  sc.job,
  sc.episode_count,
  a.tmdb_id,
  a.name AS artist_name,
  a.profile AS artist_profile
FROM show_crew AS sc
INNER JOIN artist AS a
  ON a.id = sc.artist_id
WHERE sc.show_id = ?
ORDER BY
  sc.department,
  sc.job,
  a.name
LIMIT 100;

-- name: GetCreatorsByShowID :many
SELECT
  a.id,
  a.tmdb_id,
  a.name,
  a.profile
FROM artist AS a
INNER JOIN show_creators AS sc
  ON sc.artist_id = a.id
WHERE sc.show_id = ?
ORDER BY a.name;

-- name: GetGenresByShowID :many
SELECT
  g.id,
  g.tag
FROM genres AS g
INNER JOIN show_genres AS sg
  ON sg.genre_id = g.id
WHERE sg.show_id = ?
ORDER BY g.tag;

-- name: GetNetworksByShowID :many
SELECT
  n.id,
  n.name,
  n.logo,
  n.country
FROM networks AS n
INNER JOIN show_networks AS sn
  ON sn.network_id = n.id
WHERE sn.show_id = ?
ORDER BY n.name;

-- name: GetProductionCompaniesByShowID :many
SELECT
  pc.id,
  pc.name
FROM production_companies AS pc
INNER JOIN show_production_companies AS spc
  ON spc.production_company_id = pc.id
WHERE spc.show_id = ?
ORDER BY pc.name;

-- name: GetShowExtraVideos :many
SELECT
  ev.id,
  ev.title,
  ev.key,
  ev.type,
  ev.site
FROM extra_videos AS ev
INNER JOIN show_extra_videos AS sev
  ON sev.extra_video_id = ev.id
WHERE sev.show_id = ?
ORDER BY
  ev.type,
  ev.title;

-- name: MoveShowFile :execrows
UPDATE show_files SET file_path = sqlc.arg(new_path), file_name = sqlc.arg(file_name)
WHERE id = sqlc.arg(id) AND file_path = sqlc.arg(file_path);

-- name: MoveShowDirectory :one
-- A renamed show folder keeps its show, seasons, episodes and watch progress; a
-- folder that already has a show is left alone. The caller rolls the move back
-- for a matched show the new name contradicts.
UPDATE shows SET
 directory_path = sqlc.arg(new_path),
 local_name = sqlc.arg(local_name),
 premiere_year = sqlc.arg(premiere_year),
 name = CASE WHEN tmdb_id IS NULL THEN sqlc.arg(local_name) ELSE name END,
 updated_at = CURRENT_TIMESTAMP
WHERE shows.directory_path = sqlc.arg(directory_path)
 AND NOT EXISTS (SELECT 1 FROM shows AS taken WHERE taken.directory_path = sqlc.arg(new_path))
RETURNING id, tmdb_id, first_air_date;
