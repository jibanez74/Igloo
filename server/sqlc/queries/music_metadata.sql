-- name: FindMusicArtistIdentity :one
SELECT e.id, e.spotify_id, e.thumb_source FROM musicians e JOIN music_artist_identity i ON i.musician_id=e.id WHERE i.identity_key = ?;

-- name: SaveMusicArtistIdentity :exec
INSERT INTO music_artist_identity(identity_key, musician_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: FindMusicAlbumIdentity :one
SELECT e.id, e.spotify_id, e.cover_source FROM albums e JOIN music_album_identity i ON i.album_id=e.id WHERE i.title_key = ? AND i.artist_key = ?;

-- name: SaveMusicAlbumIdentity :exec
INSERT INTO music_album_identity(title_key, artist_key, album_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: FindMusicGenreIdentity :one
SELECT e.id FROM genres e JOIN music_genre_identity i ON i.genre_id=e.id WHERE i.identity_key = ?;

-- name: SaveMusicGenreIdentity :exec
INSERT INTO music_genre_identity(identity_key, genre_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: SaveMusicTrackMetadata :exec
INSERT INTO music_track_metadata(track_id,artist_tag,artist_key,featured_key,artist_sort,album_sort,apple_track_id,apple_album_id,
artists_tag,mb_recording_id,mb_release_id,mb_release_group_id,mb_artist_ids,mb_album_artist_ids,isrc,label,compilation,track_total,disc_total,picture_stream)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(track_id) DO UPDATE SET artist_tag=excluded.artist_tag,artist_key=excluded.artist_key,featured_key=excluded.featured_key,artist_sort=excluded.artist_sort,album_sort=excluded.album_sort,
apple_track_id=excluded.apple_track_id,apple_album_id=excluded.apple_album_id,artists_tag=excluded.artists_tag,
mb_recording_id=excluded.mb_recording_id,mb_release_id=excluded.mb_release_id,mb_release_group_id=excluded.mb_release_group_id,
mb_artist_ids=excluded.mb_artist_ids,mb_album_artist_ids=excluded.mb_album_artist_ids,isrc=excluded.isrc,label=excluded.label,
compilation=excluded.compilation,track_total=excluded.track_total,disc_total=excluded.disc_total,picture_stream=excluded.picture_stream;

-- name: DeleteMusicCreditMetadata :exec
DELETE FROM music_credit_metadata WHERE track_id=?;

-- name: SaveMusicCreditMetadata :exec
INSERT OR IGNORE INTO music_credit_metadata(track_id,musician_id,sort_name) VALUES(?,?,?);

-- name: DeleteMusicCreditIDs :exec
DELETE FROM music_credit_ids WHERE track_id=?;

-- name: SaveMusicCreditID :exec
INSERT OR IGNORE INTO music_credit_ids(track_id,musician_id,musicbrainz_id) VALUES(?,?,?);

-- name: SaveMusicAlbumDate :exec
INSERT INTO music_album_metadata(album_id,spotify_date) VALUES(?,?)
ON CONFLICT(album_id) DO UPDATE SET spotify_date=excluded.spotify_date;

-- name: ReconcileMusicArtistSort :exec
UPDATE musicians SET sort_name=COALESCE((SELECT vote FROM (SELECT MIN(sort_name COLLATE BINARY) AS vote FROM music_credit_metadata
WHERE musician_id=musicians.id AND sort_name<>'' GROUP BY track_id) GROUP BY vote
ORDER BY COUNT(*) DESC, vote COLLATE BINARY LIMIT 1), name), updated_at = CURRENT_TIMESTAMP
WHERE id=? AND sort_name IS NOT COALESCE((SELECT vote FROM (SELECT MIN(sort_name COLLATE BINARY) AS vote FROM music_credit_metadata
WHERE musician_id=musicians.id AND sort_name<>'' GROUP BY track_id) GROUP BY vote
ORDER BY COUNT(*) DESC, vote COLLATE BINARY LIMIT 1), name);

-- name: ReconcileMusicAlbumSort :exec
UPDATE albums SET sort_title=COALESCE((SELECT m.album_sort FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.album_sort<>'' GROUP BY m.album_sort ORDER BY COUNT(*) DESC,m.album_sort COLLATE BINARY LIMIT 1),title), updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND sort_title IS NOT COALESCE((SELECT m.album_sort FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.album_sort<>'' GROUP BY m.album_sort ORDER BY COUNT(*) DESC,m.album_sort COLLATE BINARY LIMIT 1),title);

-- name: ReconcileMusicAlbumDate :exec
UPDATE albums SET release_date=COALESCE((SELECT t.release_date FROM tracks t WHERE t.album_id=albums.id AND t.release_date IS NOT NULL
GROUP BY t.release_date ORDER BY COUNT(*) DESC,t.release_date LIMIT 1),(SELECT COALESCE(spotify_date,musicbrainz_date) FROM music_album_metadata WHERE album_id=albums.id)), updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND release_date IS NOT COALESCE((SELECT t.release_date FROM tracks t WHERE t.album_id=albums.id AND t.release_date IS NOT NULL
GROUP BY t.release_date ORDER BY COUNT(*) DESC,t.release_date LIMIT 1),(SELECT COALESCE(spotify_date,musicbrainz_date) FROM music_album_metadata WHERE album_id=albums.id));

-- name: ReconcileMusicArtistMusicBrainzID :exec
-- The id most of the artist's credits carry, ties to the lowest, else the one
-- the background worker found.
UPDATE musicians SET musicbrainz_id=COALESCE((SELECT musicbrainz_id FROM music_credit_ids WHERE musician_id=musicians.id
GROUP BY musicbrainz_id ORDER BY COUNT(*) DESC,musicbrainz_id LIMIT 1),(SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id=musicians.id)), updated_at = CURRENT_TIMESTAMP
WHERE id=? AND musicbrainz_id IS NOT COALESCE((SELECT musicbrainz_id FROM music_credit_ids WHERE musician_id=musicians.id
GROUP BY musicbrainz_id ORDER BY COUNT(*) DESC,musicbrainz_id LIMIT 1),(SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id=musicians.id));

-- name: ReconcileMusicAlbumReleaseID :exec
-- The release most of the album's tracks carry, ties to the lowest, else the
-- one the MusicBrainz lookup matched; ReconcileMusicAlbumReleaseGroupID is the
-- same for the release group.
UPDATE albums SET musicbrainz_release_id=COALESCE((SELECT m.mb_release_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.mb_release_id IS NOT NULL GROUP BY m.mb_release_id ORDER BY COUNT(*) DESC,m.mb_release_id LIMIT 1),(SELECT musicbrainz_release_id FROM music_album_metadata WHERE album_id=albums.id)), updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND musicbrainz_release_id IS NOT COALESCE((SELECT m.mb_release_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.mb_release_id IS NOT NULL GROUP BY m.mb_release_id ORDER BY COUNT(*) DESC,m.mb_release_id LIMIT 1),(SELECT musicbrainz_release_id FROM music_album_metadata WHERE album_id=albums.id));

-- name: ReconcileMusicAlbumReleaseGroupID :exec
UPDATE albums SET musicbrainz_release_group_id=COALESCE((SELECT m.mb_release_group_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.mb_release_group_id IS NOT NULL GROUP BY m.mb_release_group_id ORDER BY COUNT(*) DESC,m.mb_release_group_id LIMIT 1),(SELECT musicbrainz_release_group_id FROM music_album_metadata WHERE album_id=albums.id)), updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND musicbrainz_release_group_id IS NOT COALESCE((SELECT m.mb_release_group_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.mb_release_group_id IS NOT NULL GROUP BY m.mb_release_group_id ORDER BY COUNT(*) DESC,m.mb_release_group_id LIMIT 1),(SELECT musicbrainz_release_group_id FROM music_album_metadata WHERE album_id=albums.id));

-- name: SaveMusicAlbumProviderType :exec
-- An unknown type keeps the one stored, as UpdateMusicAlbumEnrichment keeps
-- its counts.
INSERT INTO music_album_metadata(album_id,provider_album_type) VALUES(sqlc.arg(album_id),sqlc.narg(provider_album_type))
ON CONFLICT(album_id) DO UPDATE SET provider_album_type=COALESCE(excluded.provider_album_type, music_album_metadata.provider_album_type);

-- name: ReconcileMusicAlbumType :exec
-- Local wins: an album most of whose tracks carry the compilation flag is a
-- compilation whatever its provider says; any other takes the type Apple or
-- Spotify gives, else the MusicBrainz one.
UPDATE albums SET album_type=CASE WHEN (SELECT 2*COALESCE(SUM(m.compilation),0)>COUNT(*) FROM tracks t LEFT JOIN music_track_metadata m ON m.track_id=t.id
WHERE t.album_id=albums.id) THEN 'compilation' ELSE (SELECT COALESCE(provider_album_type,musicbrainz_album_type) FROM music_album_metadata WHERE album_id=albums.id) END, updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND album_type IS NOT CASE WHEN (SELECT 2*COALESCE(SUM(m.compilation),0)>COUNT(*) FROM tracks t LEFT JOIN music_track_metadata m ON m.track_id=t.id
WHERE t.album_id=albums.id) THEN 'compilation' ELSE (SELECT COALESCE(provider_album_type,musicbrainz_album_type) FROM music_album_metadata WHERE album_id=albums.id) END;

-- name: ReconcileMusicAlbumYear :exec
UPDATE albums SET year=CAST(substr(release_date,1,4) AS INTEGER), updated_at = CURRENT_TIMESTAMP WHERE id=? AND year IS NOT CAST(substr(release_date,1,4) AS INTEGER);

-- name: MusicTrackAffected :many
-- The album and artists a track contributes to, read before a rewrite or delete
-- so both sides can be reconciled. One row per artist (album_id repeats); a
-- single row with a NULL musician_id means no artists; no rows means no track.
SELECT t.album_id, tm.musician_id FROM tracks t LEFT JOIN track_musicians tm ON tm.track_id=t.id
WHERE t.file_path=? ORDER BY tm.musician_id;

-- name: MoveMusicArtistAliases :exec
UPDATE music_artist_identity SET musician_id=sqlc.arg(owner) WHERE musician_id=sqlc.arg(redundant);

-- name: MoveMusicArtistTracks :exec
UPDATE tracks SET musician_id=sqlc.arg(owner) WHERE musician_id=sqlc.arg(redundant);

-- name: MoveMusicArtistGenres :exec
INSERT OR IGNORE INTO musician_genres(musician_id,genre_id,source)
SELECT sqlc.arg(owner),genre_id,source FROM musician_genres WHERE musician_genres.musician_id=sqlc.arg(redundant);

-- name: DeleteMergedMusicArtist :exec
DELETE FROM musicians WHERE id=?;

-- name: MusicArtistRetryCandidates :many
SELECT e.id, e.name FROM musicians e LEFT JOIN music_provider_matches m
ON m.entity_type='musician' AND m.entity_id=e.id AND m.provider='spotify'
WHERE e.id>sqlc.arg(after_id) AND (m.status IS NULL OR m.status='failed' OR EXISTS(SELECT 1 FROM music_spotify_adoptions p WHERE p.musician_id=e.id))
AND (m.retry_after IS NULL OR m.retry_after<=unixepoch())
AND (EXISTS(SELECT 1 FROM track_musicians t WHERE t.musician_id=e.id)
OR EXISTS(SELECT 1 FROM music_spotify_adoptions p
    JOIN music_artist_identity ai ON ai.musician_id=p.musician_id
    JOIN music_album_identity al ON al.artist_key=ai.identity_key
    JOIN tracks t ON t.album_id=al.album_id WHERE p.musician_id=e.id))
ORDER BY e.id LIMIT 100;

-- name: MusicArtistRetryCandidatesIn :many
-- MusicArtistRetryCandidates limited to the artists a run of watcher-detected
-- changes touched; the set is small, so it is one unpaged query.
SELECT e.id, e.name FROM musicians e LEFT JOIN music_provider_matches m
ON m.entity_type='musician' AND m.entity_id=e.id AND m.provider='spotify'
WHERE e.id IN (sqlc.slice(ids)) AND (m.status IS NULL OR m.status='failed' OR EXISTS(SELECT 1 FROM music_spotify_adoptions p WHERE p.musician_id=e.id))
AND (m.retry_after IS NULL OR m.retry_after<=unixepoch())
AND (EXISTS(SELECT 1 FROM track_musicians t WHERE t.musician_id=e.id)
OR EXISTS(SELECT 1 FROM music_spotify_adoptions p
    JOIN music_artist_identity ai ON ai.musician_id=p.musician_id
    JOIN music_album_identity al ON al.artist_key=ai.identity_key
    JOIN tracks t ON t.album_id=al.album_id WHERE p.musician_id=e.id))
ORDER BY e.id;

-- name: CountMusicArtistRetryCandidates :one
SELECT COUNT(*) FROM musicians e LEFT JOIN music_provider_matches m
ON m.entity_type='musician' AND m.entity_id=e.id AND m.provider='spotify'
WHERE (m.status IS NULL OR m.status='failed' OR EXISTS(SELECT 1 FROM music_spotify_adoptions p WHERE p.musician_id=e.id))
AND (m.retry_after IS NULL OR m.retry_after<=unixepoch())
AND (EXISTS(SELECT 1 FROM track_musicians t WHERE t.musician_id=e.id)
OR EXISTS(SELECT 1 FROM music_spotify_adoptions p
    JOIN music_artist_identity ai ON ai.musician_id=p.musician_id
    JOIN music_album_identity al ON al.artist_key=ai.identity_key
    JOIN tracks t ON t.album_id=al.album_id WHERE p.musician_id=e.id));

-- name: MoveMusicAlbumAliases :exec
UPDATE music_album_identity SET album_id=sqlc.arg(owner) WHERE album_id=sqlc.arg(redundant);

-- name: MoveMusicAlbumTracks :exec
UPDATE tracks SET album_id=sqlc.arg(owner) WHERE album_id=sqlc.arg(redundant);

-- name: MoveMusicAlbumGenres :exec
INSERT OR IGNORE INTO album_genres(album_id,genre_id,source)
SELECT sqlc.arg(owner),genre_id,source FROM album_genres WHERE album_genres.album_id=sqlc.arg(redundant);

-- name: DeleteMergedMusicAlbum :exec
DELETE FROM albums WHERE id=?;

-- name: MusicAlbumRetryCandidates :many
-- Albums for Spotify to search: a failed search, an album Apple handed over
-- because it no longer lists it that Spotify has not searched since, or one
-- neither provider has settled yet, unless that one waits for Apple: lookups
-- are on and one of its files carries an Apple collection id. Each provider
-- holds at most one outcome per album, so the two joins add no rows.
SELECT e.id, e.title, e.musician, e.year FROM albums e LEFT JOIN music_provider_matches m ON m.entity_type='album' AND m.entity_id=e.id AND m.provider='spotify'
LEFT JOIN music_provider_matches a ON a.entity_type='album' AND a.entity_id=e.id AND a.provider='apple'
WHERE e.id>sqlc.arg(after_id)
AND ((m.status='failed' AND (m.retry_after IS NULL OR m.retry_after<=unixepoch())) OR (m.status IS NULL AND a.reason='not_listed')
OR (m.status IS NULL AND a.status IS NULL AND NOT (CAST(sqlc.arg(apple_enabled) AS BOOLEAN) AND EXISTS(SELECT 1 FROM tracks t
    JOIN music_track_metadata h ON h.track_id=t.id WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))))
AND EXISTS(SELECT 1 FROM tracks t WHERE t.album_id=e.id)
ORDER BY e.id LIMIT 100;

-- name: MusicAlbumRetryCandidatesIn :many
-- MusicAlbumRetryCandidates limited to the albums a run of watcher-detected
-- changes touched. The ids arrive as a JSON array rather than sqlc.slice():
-- sqlc numbers apple_enabled ?2, and an expanded slice renumbers the
-- anonymous placeholders before it, so ?2 would bind the second album id.
SELECT e.id, e.title, e.musician, e.year FROM albums e LEFT JOIN music_provider_matches m ON m.entity_type='album' AND m.entity_id=e.id AND m.provider='spotify'
LEFT JOIN music_provider_matches a ON a.entity_type='album' AND a.entity_id=e.id AND a.provider='apple'
WHERE e.id IN (SELECT value FROM json_each(CAST(sqlc.arg(ids) AS TEXT)))
AND ((m.status='failed' AND (m.retry_after IS NULL OR m.retry_after<=unixepoch())) OR (m.status IS NULL AND a.reason='not_listed')
OR (m.status IS NULL AND a.status IS NULL AND NOT (CAST(sqlc.arg(apple_enabled) AS BOOLEAN) AND EXISTS(SELECT 1 FROM tracks t
    JOIN music_track_metadata h ON h.track_id=t.id WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))))
AND EXISTS(SELECT 1 FROM tracks t WHERE t.album_id=e.id)
ORDER BY e.id;

-- name: CountMusicAlbumRetryCandidates :one
SELECT COUNT(*) FROM albums e LEFT JOIN music_provider_matches m ON m.entity_type='album' AND m.entity_id=e.id AND m.provider='spotify'
LEFT JOIN music_provider_matches a ON a.entity_type='album' AND a.entity_id=e.id AND a.provider='apple'
WHERE ((m.status='failed' AND (m.retry_after IS NULL OR m.retry_after<=unixepoch())) OR (m.status IS NULL AND a.reason='not_listed')
OR (m.status IS NULL AND a.status IS NULL AND NOT (CAST(sqlc.arg(apple_enabled) AS BOOLEAN) AND EXISTS(SELECT 1 FROM tracks t
    JOIN music_track_metadata h ON h.track_id=t.id WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))))
AND EXISTS(SELECT 1 FROM tracks t WHERE t.album_id=e.id);

-- name: MoveMusicArtistCredits :exec
INSERT OR IGNORE INTO track_musicians(track_id,musician_id)
SELECT track_id,sqlc.arg(owner) FROM track_musicians WHERE track_musicians.musician_id=sqlc.arg(redundant);

-- name: MoveMusicArtistContributions :exec
INSERT OR IGNORE INTO music_credit_metadata(track_id,musician_id,sort_name)
SELECT track_id,sqlc.arg(owner),sort_name FROM music_credit_metadata WHERE music_credit_metadata.musician_id=sqlc.arg(redundant);

-- name: MoveMusicArtistCreditIDs :exec
-- After MoveMusicArtistCredits: each row needs the owner's credit.
INSERT OR IGNORE INTO music_credit_ids(track_id,musician_id,musicbrainz_id)
SELECT track_id,sqlc.arg(owner),musicbrainz_id FROM music_credit_ids WHERE music_credit_ids.musician_id=sqlc.arg(redundant);

-- name: MoveMusicAlbumFallback :exec
-- The owner's own date and type win; a row it holds only for its local cover
-- still takes the redundant album's. The MusicBrainz values move together,
-- from one match.
INSERT INTO music_album_metadata(album_id,spotify_date,provider_album_type,musicbrainz_release_id,musicbrainz_release_group_id,
musicbrainz_date,musicbrainz_album_type,musicbrainz_total_tracks)
SELECT sqlc.arg(owner),spotify_date,provider_album_type,musicbrainz_release_id,musicbrainz_release_group_id,
musicbrainz_date,musicbrainz_album_type,musicbrainz_total_tracks FROM music_album_metadata WHERE music_album_metadata.album_id=sqlc.arg(redundant)
ON CONFLICT(album_id) DO UPDATE SET spotify_date=COALESCE(music_album_metadata.spotify_date, excluded.spotify_date),
provider_album_type=COALESCE(music_album_metadata.provider_album_type, excluded.provider_album_type),
musicbrainz_release_id=COALESCE(music_album_metadata.musicbrainz_release_id, excluded.musicbrainz_release_id),
musicbrainz_release_group_id=CASE WHEN music_album_metadata.musicbrainz_release_id IS NULL
  THEN excluded.musicbrainz_release_group_id ELSE music_album_metadata.musicbrainz_release_group_id END,
musicbrainz_date=CASE WHEN music_album_metadata.musicbrainz_release_id IS NULL
  THEN excluded.musicbrainz_date ELSE music_album_metadata.musicbrainz_date END,
musicbrainz_album_type=CASE WHEN music_album_metadata.musicbrainz_release_id IS NULL
  THEN excluded.musicbrainz_album_type ELSE music_album_metadata.musicbrainz_album_type END,
musicbrainz_total_tracks=CASE WHEN music_album_metadata.musicbrainz_release_id IS NULL
  THEN excluded.musicbrainz_total_tracks ELSE music_album_metadata.musicbrainz_total_tracks END;

-- name: MusicArtistTrackMetadata :many
-- The range and order ride idx_track_musicians_musician_track, so keep them on tm.
SELECT m.track_id, m.artist_tag, m.artist_sort, m.artists_tag, m.mb_artist_ids, t.container FROM track_musicians tm
JOIN music_track_metadata m ON m.track_id=tm.track_id JOIN tracks t ON t.id=tm.track_id
WHERE tm.musician_id=? AND tm.track_id>sqlc.arg(after_id) ORDER BY tm.track_id LIMIT 100;

-- name: UpdateMusicTrackPrimaryArtist :exec
-- Guarded so an unchanged primary artist does not fire the search triggers.
UPDATE tracks SET musician_id = sqlc.arg(musician_id) WHERE id = sqlc.arg(id) AND musician_id IS NOT sqlc.arg(musician_id);

-- name: MusicArtistIdentityKeys :many
SELECT identity_key FROM music_artist_identity WHERE musician_id=?;

-- name: MusicArtistTrackIDs :many
SELECT track_id FROM track_musicians WHERE musician_id=?;

-- name: MusicAlbumTrackIDs :many
SELECT id FROM tracks WHERE album_id=?;

-- name: UpdateMusicAlbumEnrichment :exec
-- COALESCE like UpsertAlbum: the scanner maps a zero track count to NULL, so
-- an unguarded SET would erase the count a previous match stored. The album
-- type goes through SaveMusicAlbumProviderType and ReconcileMusicAlbumType.
UPDATE albums SET
 total_tracks = COALESCE(sqlc.narg(total_tracks), total_tracks),
 updated_at = CURRENT_TIMESTAMP
WHERE id = sqlc.arg(id);

-- name: MusicTrackLinkAlbumCandidates :many
-- Matched albums with a track still to pair with Spotify's track list: no
-- Spotify 'track' outcome yet, or a failed one. Unmatched tracks are final, so an
-- album whose extras are not on Spotify drops out once they are recorded.
SELECT e.id, e.title, e.musician, e.spotify_id FROM albums e
WHERE e.id>sqlc.arg(after_id) AND e.spotify_id IS NOT NULL
AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches m ON m.entity_type='track' AND m.entity_id=t.id AND m.provider='spotify'
WHERE t.album_id=e.id AND (m.status IS NULL OR (m.status='failed' AND (m.retry_after IS NULL OR m.retry_after<=unixepoch()))))
ORDER BY e.id LIMIT 100;

-- name: MusicTrackLinkAlbumCandidatesIn :many
-- MusicTrackLinkAlbumCandidates limited to the albums a run of
-- watcher-detected changes touched.
SELECT e.id, e.title, e.musician, e.spotify_id FROM albums e
WHERE e.id IN (sqlc.slice(ids)) AND e.spotify_id IS NOT NULL
AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches m ON m.entity_type='track' AND m.entity_id=t.id AND m.provider='spotify'
WHERE t.album_id=e.id AND (m.status IS NULL OR (m.status='failed' AND (m.retry_after IS NULL OR m.retry_after<=unixepoch()))))
ORDER BY e.id;

-- name: CountMusicTrackLinkAlbumCandidates :one
SELECT COUNT(*) FROM albums e
WHERE e.spotify_id IS NOT NULL
AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches m ON m.entity_type='track' AND m.entity_id=t.id AND m.provider='spotify'
WHERE t.album_id=e.id AND (m.status IS NULL OR (m.status='failed' AND (m.retry_after IS NULL OR m.retry_after<=unixepoch()))));

-- name: MusicAlbumTracksToLink :many
-- Every track of the album with its Spotify outcome: one without an outcome, or with
-- a failed one, is paired; a matched one holds its Spotify track.
SELECT t.id, t.title, t.disc, t.track_index, t.duration, t.spotify_id, m.status FROM tracks t
LEFT JOIN music_provider_matches m ON m.entity_type='track' AND m.entity_id=t.id AND m.provider='spotify'
WHERE t.album_id=?
ORDER BY t.disc, t.track_index, t.id;

-- name: ClearMusicAlbumSpotify :exec
-- Drops what a match its tracks contradicted stored on the album; the next
-- three statements drop its date and type and its tracks' pairings and
-- outcomes, and reconciling the album then rebuilds both from its tracks and
-- its MusicBrainz match, whose track count it takes back here.
UPDATE albums SET spotify_id=NULL, cover_source=NULL,
total_tracks=(SELECT musicbrainz_total_tracks FROM music_album_metadata WHERE album_id=albums.id), updated_at=CURRENT_TIMESTAMP WHERE id=?;

-- name: ClearMusicAlbumSpotifyFallback :exec
UPDATE music_album_metadata SET spotify_date=NULL, provider_album_type=NULL WHERE album_id=?;

-- name: ClearMusicAlbumTrackLinks :exec
UPDATE tracks SET spotify_id=NULL, explicit=false, updated_at=CURRENT_TIMESTAMP
WHERE album_id=? AND (spotify_id IS NOT NULL OR explicit);

-- name: DeleteMusicAlbumTrackMatches :exec
DELETE FROM music_provider_matches WHERE entity_type='track' AND provider='spotify' AND entity_id IN (SELECT id FROM tracks WHERE album_id=?);

-- name: MusicCompoundReconciliationCandidates :many
-- Driven from musicians so the keyset cursor rides the primary key, like
-- MusicArtistRetryCandidates. Joining from music_provider_matches instead forced
-- a temp b-tree sort of every remaining candidate on each 100-row page.
SELECT e.id FROM musicians e
WHERE e.id>sqlc.arg(after_id)
AND EXISTS (SELECT 1 FROM music_provider_matches m WHERE m.entity_type='musician' AND m.entity_id=e.id
AND m.provider='spotify' AND m.status='unmatched' AND m.reason IN ('no_results','score_below_threshold'))
AND EXISTS (SELECT 1 FROM track_musicians tm JOIN music_track_metadata local ON local.track_id=tm.track_id
JOIN music_artist_identity i ON i.musician_id=tm.musician_id AND i.identity_key IN (local.artist_key, local.featured_key)
WHERE tm.musician_id=e.id AND (instr(i.identity_key,' & ')>0 OR instr(i.identity_key,',')>0))
ORDER BY e.id LIMIT 100;

-- name: MusicCompoundReconciliationCandidatesIn :many
-- MusicCompoundReconciliationCandidates limited to the artists a run of
-- watcher-detected changes touched.
SELECT e.id FROM musicians e
WHERE e.id IN (sqlc.slice(ids))
AND EXISTS (SELECT 1 FROM music_provider_matches m WHERE m.entity_type='musician' AND m.entity_id=e.id
AND m.provider='spotify' AND m.status='unmatched' AND m.reason IN ('no_results','score_below_threshold'))
AND EXISTS (SELECT 1 FROM track_musicians tm JOIN music_track_metadata local ON local.track_id=tm.track_id
JOIN music_artist_identity i ON i.musician_id=tm.musician_id AND i.identity_key IN (local.artist_key, local.featured_key)
WHERE tm.musician_id=e.id AND (instr(i.identity_key,' & ')>0 OR instr(i.identity_key,',')>0))
ORDER BY e.id;

-- name: SetMusicArtistSpotifyID :exec
UPDATE musicians SET spotify_id=?, updated_at = CURRENT_TIMESTAMP WHERE id=?;

-- name: SetMusicAlbumSpotifyID :exec
UPDATE albums SET spotify_id=?, updated_at = CURRENT_TIMESTAMP WHERE id=?;

-- name: GetMusicSpotifyAdoption :one
SELECT spotify_id FROM music_spotify_adoptions WHERE musician_id=?;

-- name: SaveMusicSpotifyAdoption :exec
INSERT INTO music_spotify_adoptions(musician_id, spotify_id) VALUES (?, ?)
ON CONFLICT(musician_id) DO NOTHING;

-- name: DeleteMusicSpotifyAdoption :exec
DELETE FROM music_spotify_adoptions WHERE musician_id=?;

-- name: MusicAlbumIdentityKeys :many
SELECT title_key, artist_key FROM music_album_identity WHERE album_id=?;

-- name: MusicAppleAlbumCandidates :many
-- Albums for the Apple pass: one neither Apple nor Spotify has settled whose
-- files carry an Apple collection id, and an Apple-matched one with tracks
-- Apple has still to pair (files added or changed since it matched).
SELECT e.id, e.apple_id FROM albums e
WHERE e.id>sqlc.arg(after_id)
AND ((NOT EXISTS(SELECT 1 FROM music_provider_matches m WHERE m.entity_type='album' AND m.entity_id=e.id
    AND m.provider IN ('apple','spotify'))
    AND EXISTS(SELECT 1 FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
    WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))
OR (e.apple_id IS NOT NULL AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches tm
    ON tm.entity_type='track' AND tm.entity_id=t.id AND tm.provider='apple' WHERE t.album_id=e.id AND tm.entity_id IS NULL)))
ORDER BY e.id LIMIT 100;

-- name: MusicAppleAlbumCandidatesIn :many
-- MusicAppleAlbumCandidates limited to the albums a run of watcher-detected
-- changes touched.
SELECT e.id, e.apple_id FROM albums e
WHERE e.id IN (sqlc.slice(ids))
AND ((NOT EXISTS(SELECT 1 FROM music_provider_matches m WHERE m.entity_type='album' AND m.entity_id=e.id
    AND m.provider IN ('apple','spotify'))
    AND EXISTS(SELECT 1 FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
    WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))
OR (e.apple_id IS NOT NULL AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches tm
    ON tm.entity_type='track' AND tm.entity_id=t.id AND tm.provider='apple' WHERE t.album_id=e.id AND tm.entity_id IS NULL)))
ORDER BY e.id;

-- name: CountMusicAppleAlbumCandidates :one
SELECT COUNT(*) FROM albums e
WHERE (NOT EXISTS(SELECT 1 FROM music_provider_matches m WHERE m.entity_type='album' AND m.entity_id=e.id
    AND m.provider IN ('apple','spotify'))
    AND EXISTS(SELECT 1 FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
    WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))
OR (e.apple_id IS NOT NULL AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches tm
    ON tm.entity_type='track' AND tm.entity_id=t.id AND tm.provider='apple' WHERE t.album_id=e.id AND tm.entity_id IS NULL));

-- name: MusicAlbumAppleCollections :many
-- The album's Apple collection ids, the one most of its tracks carry first.
SELECT h.apple_album_id FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
WHERE t.album_id=? AND h.apple_album_id IS NOT NULL
GROUP BY h.apple_album_id ORDER BY COUNT(*) DESC, h.apple_album_id;

-- name: MusicAlbumHasAppleHint :one
SELECT EXISTS(SELECT 1 FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
WHERE t.album_id=? AND h.apple_album_id IS NOT NULL);

-- name: MusicAlbumTracksToPairApple :many
-- The album's tracks without an Apple outcome, with the Apple track id each file
-- carries.
SELECT t.id, h.apple_track_id FROM tracks t
LEFT JOIN music_track_metadata h ON h.track_id=t.id
LEFT JOIN music_provider_matches m ON m.entity_type='track' AND m.entity_id=t.id AND m.provider='apple'
WHERE t.album_id=? AND m.entity_id IS NULL ORDER BY t.id;

-- name: GetAlbumByAppleID :one
SELECT id FROM albums WHERE apple_id=? LIMIT 1;

-- name: SetMusicAlbumAppleID :exec
UPDATE albums SET apple_id=?, updated_at=CURRENT_TIMESTAMP WHERE id=?;

-- name: ListMusicAlbumIDs :many
-- One page of the albums a full local-art pass reads.
SELECT id FROM albums WHERE id > sqlc.arg(after_id) ORDER BY id LIMIT sqlc.arg(page_size);

-- name: ListMusicAlbumArtTracks :many
-- An album's tracks in play order, with the picture each embeds and the
-- fingerprint that tells when the file changed: its modification time and
-- content digest.
SELECT t.id, t.file_path, t.size, f.mtime_ns, f.sha256, m.picture_stream
FROM tracks t
LEFT JOIN music_track_metadata m ON m.track_id = t.id
LEFT JOIN track_file_fingerprints f ON f.track_id = t.id
WHERE t.album_id = ?
ORDER BY t.disc, t.track_index, t.id;

-- name: ListMusicTrackAlbumsUnder :many
-- The album of every track beneath a folder; lower and upper bound its
-- children as in ListMusicTrackScanIndexUnder.
SELECT file_path, album_id FROM tracks
WHERE file_path >= sqlc.arg(lower) AND file_path < sqlc.arg(upper);

-- name: GetMusicAlbumLocalCover :one
SELECT a.cover_local, m.local_cover_fingerprint
FROM albums a
LEFT JOIN music_album_metadata m ON m.album_id = a.id
WHERE a.id = ?;

-- name: SetMusicAlbumLocalCover :execrows
-- Writes nothing for an album deleted since it was read.
UPDATE albums SET cover_local = sqlc.narg(cover_local), updated_at = CURRENT_TIMESTAMP
WHERE id = sqlc.arg(id) AND cover_local IS NOT sqlc.narg(cover_local);

-- name: SaveMusicAlbumLocalCoverFingerprint :exec
INSERT INTO music_album_metadata(album_id, local_cover_fingerprint)
SELECT sqlc.arg(album_id), sqlc.narg(fingerprint) WHERE EXISTS (SELECT 1 FROM albums WHERE id = sqlc.arg(album_id))
ON CONFLICT(album_id) DO UPDATE SET local_cover_fingerprint = excluded.local_cover_fingerprint;

-- name: ListMusicAlbumsWithLocalCover :many
-- The albums whose art copies a full pass keeps.
SELECT id FROM albums WHERE cover_local IS NOT NULL;

-- name: GetMusicAlbumMusicBrainzLookup :one
-- What the MusicBrainz stage reads for one album: its title, artist, year and
-- track count, the release, release group and album artist ids most of its
-- tracks carry, its MusicBrainz outcome, and the release and group that
-- outcome stored.
SELECT a.id, a.title, a.musician, a.year, a.total_tracks, a.apple_id, a.spotify_id,
CAST((SELECT COUNT(*) FROM tracks t WHERE t.album_id=a.id) AS INTEGER) AS track_count,
CAST(COALESCE((SELECT m.mb_release_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id AND m.mb_release_id IS NOT NULL GROUP BY m.mb_release_id ORDER BY COUNT(*) DESC,m.mb_release_id LIMIT 1),'') AS TEXT) AS tag_release_id,
CAST(COALESCE((SELECT m.mb_release_group_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id AND m.mb_release_group_id IS NOT NULL GROUP BY m.mb_release_group_id ORDER BY COUNT(*) DESC,m.mb_release_group_id LIMIT 1),'') AS TEXT) AS tag_release_group_id,
CAST(COALESCE((SELECT m.mb_album_artist_ids FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id AND m.mb_album_artist_ids IS NOT NULL GROUP BY m.mb_album_artist_ids ORDER BY COUNT(*) DESC,m.mb_album_artist_ids LIMIT 1),'') AS TEXT) AS tag_album_artist_ids,
o.status, o.candidate, o.retry_after,
md.musicbrainz_release_id AS matched_release_id, md.musicbrainz_release_group_id AS matched_release_group_id,
md.musicbrainz_total_tracks AS matched_total_tracks
FROM albums a
LEFT JOIN music_provider_matches o ON o.entity_type='album' AND o.entity_id=a.id AND o.provider='musicbrainz'
LEFT JOIN music_album_metadata md ON md.album_id=a.id
WHERE a.id=?;

-- name: SaveMusicAlbumMusicBrainz :exec
-- The release a MusicBrainz lookup matched, or none; nothing for an album
-- deleted since it was read.
INSERT INTO music_album_metadata(album_id,musicbrainz_release_id,musicbrainz_release_group_id,musicbrainz_date,musicbrainz_album_type,musicbrainz_total_tracks)
SELECT sqlc.arg(album_id),sqlc.narg(release_id),sqlc.narg(release_group_id),sqlc.narg(release_date),sqlc.narg(album_type),sqlc.narg(total_tracks)
WHERE EXISTS (SELECT 1 FROM albums WHERE id=sqlc.arg(album_id))
ON CONFLICT(album_id) DO UPDATE SET musicbrainz_release_id=excluded.musicbrainz_release_id,
musicbrainz_release_group_id=excluded.musicbrainz_release_group_id, musicbrainz_date=excluded.musicbrainz_date,
musicbrainz_album_type=excluded.musicbrainz_album_type, musicbrainz_total_tracks=excluded.musicbrainz_total_tracks;

-- name: SetMusicAlbumMusicBrainzTotal :exec
-- The track count of the album's MusicBrainz release, or none, for an album
-- neither Apple nor Spotify matched: their counts win, and theirs are the only
-- other source.
UPDATE albums SET total_tracks=sqlc.narg(total_tracks), updated_at=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(id) AND apple_id IS NULL AND spotify_id IS NULL AND total_tracks IS NOT sqlc.narg(total_tracks);

-- name: GetMusicAlbumCoverArtLookup :one
-- What the cover-art stage reads for one album: its covers and release group,
-- the covers the stage found, and its Cover Art Archive and fanart.tv
-- outcomes.
SELECT a.id, a.cover_source, a.cover_local, a.musicbrainz_release_group_id,
md.caa_cover, md.fanarttv_cover, md.art_cover,
caa.status AS caa_status, caa.candidate AS caa_candidate, caa.retry_after AS caa_retry_after,
ftv.status AS fanarttv_status, ftv.candidate AS fanarttv_candidate, ftv.retry_after AS fanarttv_retry_after
FROM albums a
LEFT JOIN music_album_metadata md ON md.album_id=a.id
LEFT JOIN music_provider_matches caa ON caa.entity_type='album' AND caa.entity_id=a.id AND caa.provider='coverartarchive'
LEFT JOIN music_provider_matches ftv ON ftv.entity_type='album' AND ftv.entity_id=a.id AND ftv.provider='fanarttv'
WHERE a.id=?;

-- name: SaveMusicAlbumCoverArt :exec
-- The covers the Cover Art Archive and fanart.tv have for the album's release
-- group; nothing for an album deleted since it was read.
INSERT INTO music_album_metadata(album_id,caa_cover,fanarttv_cover)
SELECT sqlc.arg(album_id),sqlc.narg(caa_cover),sqlc.narg(fanarttv_cover)
WHERE EXISTS (SELECT 1 FROM albums WHERE id=sqlc.arg(album_id))
ON CONFLICT(album_id) DO UPDATE SET caa_cover=excluded.caa_cover, fanarttv_cover=excluded.fanarttv_cover;

-- name: ApplyMusicAlbumArtCover :exec
-- Gives the album the cover the cover-art stage found, the Cover Art
-- Archive's first, unless a scan's provider set another since the stage last
-- gave it one.
UPDATE albums SET cover_source=(SELECT COALESCE(caa_cover,fanarttv_cover) FROM music_album_metadata WHERE album_id=albums.id),
updated_at=CURRENT_TIMESTAMP
WHERE id=? AND (cover_source IS NULL OR cover_source IS (SELECT art_cover FROM music_album_metadata WHERE album_id=albums.id))
AND cover_source IS NOT (SELECT COALESCE(caa_cover,fanarttv_cover) FROM music_album_metadata WHERE album_id=albums.id);

-- name: SetMusicAlbumArtCover :exec
-- Records the cover ApplyMusicAlbumArtCover gave the album, when it holds it.
UPDATE music_album_metadata SET art_cover=COALESCE(caa_cover,fanarttv_cover)
WHERE album_id=sqlc.arg(album_id) AND (SELECT cover_source FROM albums WHERE id=sqlc.arg(album_id)) IS COALESCE(caa_cover,fanarttv_cover);

-- name: ListMusicianIDs :many
SELECT id FROM musicians ORDER BY id;

-- name: ListMusicAlbumsMusicianIDs :many
-- The artists credited on the albums whose ids are the JSON array.
SELECT DISTINCT musician_id FROM musician_albums
WHERE album_id IN (SELECT value FROM json_each(CAST(sqlc.arg(album_ids) AS TEXT)))
ORDER BY musician_id;

-- name: ListMusicianAlbumIDs :many
SELECT album_id FROM musician_albums WHERE musician_id=? ORDER BY album_id;

-- name: ListMusicAlbumMusicians :many
SELECT m.id, m.name FROM musician_albums ma JOIN musicians m ON m.id=ma.musician_id
WHERE ma.album_id=? ORDER BY m.id;

-- name: GetMusicianLookup :one
-- What the artist stages read for one artist: its name, MusicBrainz id and
-- photo, what TheAudioDB and fanart.tv had, and its MusicBrainz, TheAudioDB
-- and fanart.tv outcomes.
SELECT m.id, m.name, m.musicbrainz_id, m.thumb_source, m.fanart_source, m.summary,
mm.audiodb_thumb, mm.audiodb_fanart, mm.fanarttv_thumb, mm.fanarttv_fanart,
mb.status AS mb_status, mb.candidate AS mb_candidate, mb.retry_after AS mb_retry_after,
adb.status AS audiodb_status, adb.candidate AS audiodb_candidate, adb.retry_after AS audiodb_retry_after,
ftv.status AS fanarttv_status, ftv.candidate AS fanarttv_candidate, ftv.retry_after AS fanarttv_retry_after
FROM musicians m
LEFT JOIN music_musician_metadata mm ON mm.musician_id=m.id
LEFT JOIN music_provider_matches mb ON mb.entity_type='musician' AND mb.entity_id=m.id AND mb.provider='musicbrainz'
LEFT JOIN music_provider_matches adb ON adb.entity_type='musician' AND adb.entity_id=m.id AND adb.provider='theaudiodb'
LEFT JOIN music_provider_matches ftv ON ftv.entity_type='musician' AND ftv.entity_id=m.id AND ftv.provider='fanarttv'
WHERE m.id=?;

-- name: SaveMusicianMusicBrainzID :exec
-- The MusicBrainz artist the worker found for the artist; nothing for an
-- artist deleted since it was read.
INSERT INTO music_musician_metadata(musician_id,musicbrainz_id)
SELECT sqlc.arg(musician_id),sqlc.narg(musicbrainz_id)
WHERE EXISTS (SELECT 1 FROM musicians WHERE id=sqlc.arg(musician_id))
ON CONFLICT(musician_id) DO UPDATE SET musicbrainz_id=excluded.musicbrainz_id;

-- name: SaveMusicianAudioDB :exec
INSERT INTO music_musician_metadata(musician_id,audiodb_thumb,audiodb_fanart)
SELECT sqlc.arg(musician_id),sqlc.narg(thumb),sqlc.narg(fanart)
WHERE EXISTS (SELECT 1 FROM musicians WHERE id=sqlc.arg(musician_id))
ON CONFLICT(musician_id) DO UPDATE SET audiodb_thumb=excluded.audiodb_thumb, audiodb_fanart=excluded.audiodb_fanart;

-- name: SaveMusicianFanartTV :exec
INSERT INTO music_musician_metadata(musician_id,fanarttv_thumb,fanarttv_fanart)
SELECT sqlc.arg(musician_id),sqlc.narg(thumb),sqlc.narg(fanart)
WHERE EXISTS (SELECT 1 FROM musicians WHERE id=sqlc.arg(musician_id))
ON CONFLICT(musician_id) DO UPDATE SET fanarttv_thumb=excluded.fanarttv_thumb, fanarttv_fanart=excluded.fanarttv_fanart;

-- name: SetMusicianSummary :exec
-- The artist's biography, which only TheAudioDB gives.
UPDATE musicians SET summary=sqlc.narg(summary), updated_at=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(id) AND summary IS NOT sqlc.narg(summary);

-- name: ApplyMusicianArt :exec
-- Gives the artist the photo and background the artist-art stage found,
-- TheAudioDB's first. A photo a scan's provider set since the stage last gave
-- one stays; only the stage sets backgrounds.
UPDATE musicians SET
thumb_source=CASE WHEN thumb_source IS NULL OR thumb_source IS (SELECT art_thumb FROM music_musician_metadata WHERE musician_id=musicians.id)
  THEN (SELECT COALESCE(audiodb_thumb,fanarttv_thumb) FROM music_musician_metadata WHERE musician_id=musicians.id) ELSE thumb_source END,
fanart_source=(SELECT COALESCE(audiodb_fanart,fanarttv_fanart) FROM music_musician_metadata WHERE musician_id=musicians.id),
updated_at=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(id) AND (
  fanart_source IS NOT (SELECT COALESCE(audiodb_fanart,fanarttv_fanart) FROM music_musician_metadata WHERE musician_id=musicians.id)
  OR ((thumb_source IS NULL OR thumb_source IS (SELECT art_thumb FROM music_musician_metadata WHERE musician_id=musicians.id))
    AND thumb_source IS NOT (SELECT COALESCE(audiodb_thumb,fanarttv_thumb) FROM music_musician_metadata WHERE musician_id=musicians.id)));

-- name: SetMusicianArtThumb :exec
-- Records the photo ApplyMusicianArt gave the artist, when it holds it.
UPDATE music_musician_metadata SET art_thumb=COALESCE(audiodb_thumb,fanarttv_thumb)
WHERE musician_id=sqlc.arg(musician_id) AND (SELECT thumb_source FROM musicians WHERE id=sqlc.arg(musician_id)) IS COALESCE(audiodb_thumb,fanarttv_thumb);

-- name: DeleteMusicProviderOutcomes :exec
-- Forgets every outcome of one provider, so its next pass looks everything up
-- again: a new key may answer what the old one could not.
DELETE FROM music_provider_matches WHERE provider = ?;
