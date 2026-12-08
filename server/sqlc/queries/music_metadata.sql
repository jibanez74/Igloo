-- name: FindMusicArtistIdentity :one
SELECT e.id FROM musicians e JOIN music_artist_identity i ON i.musician_id=e.id WHERE i.identity_key = ?;

-- name: SaveMusicArtistIdentity :exec
INSERT INTO music_artist_identity(identity_key, musician_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: FindMusicAlbumIdentity :one
SELECT e.id FROM albums e JOIN music_album_identity i ON i.album_id=e.id WHERE i.title_key = ? AND i.artist_key = ?;

-- name: SaveMusicAlbumIdentity :exec
INSERT INTO music_album_identity(title_key, artist_key, album_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING;

-- name: FindMusicGenreIdentity :one
SELECT e.id FROM genres e JOIN music_genre_identity i ON i.genre_id=e.id WHERE i.identity_key = ?;

-- name: SaveMusicGenreIdentity :exec
INSERT INTO music_genre_identity(identity_key, genre_id) VALUES (?, ?) ON CONFLICT DO NOTHING;

-- name: SaveMusicTrackMetadata :exec
INSERT INTO music_track_metadata(track_id,album_sort,apple_track_id,apple_album_id,
mb_recording_id,mb_release_id,mb_release_group_id,mb_album_artist_ids,isrc,label,compilation,track_total,picture_stream,path_dependent)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(track_id) DO UPDATE SET album_sort=excluded.album_sort,
apple_track_id=excluded.apple_track_id,apple_album_id=excluded.apple_album_id,
mb_recording_id=excluded.mb_recording_id,mb_release_id=excluded.mb_release_id,mb_release_group_id=excluded.mb_release_group_id,
mb_album_artist_ids=excluded.mb_album_artist_ids,isrc=excluded.isrc,label=excluded.label,
compilation=excluded.compilation,track_total=excluded.track_total,picture_stream=excluded.picture_stream,
path_dependent=excluded.path_dependent;

-- name: DeleteMusicCreditMetadata :exec
DELETE FROM music_credit_metadata WHERE track_id=?;

-- name: SaveMusicCreditMetadata :exec
INSERT OR IGNORE INTO music_credit_metadata(track_id,musician_id,sort_name) VALUES(?,?,?);

-- name: DeleteMusicCreditIDs :exec
DELETE FROM music_credit_ids WHERE track_id=?;

-- name: SaveMusicCreditID :exec
INSERT OR IGNORE INTO music_credit_ids(track_id,musician_id,musicbrainz_id) VALUES(?,?,?);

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
UPDATE albums SET release_date=COALESCE((SELECT CASE albums.match_locked WHEN 'musicbrainz' THEN musicbrainz_date WHEN 'spotify' THEN spotify_date END FROM music_album_metadata WHERE album_id=albums.id),(SELECT t.release_date FROM tracks t WHERE t.album_id=albums.id AND t.release_date IS NOT NULL
GROUP BY t.release_date ORDER BY COUNT(*) DESC,t.release_date LIMIT 1),(SELECT COALESCE(musicbrainz_date,spotify_date) FROM music_album_metadata WHERE album_id=albums.id)), updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND release_date IS NOT COALESCE((SELECT CASE albums.match_locked WHEN 'musicbrainz' THEN musicbrainz_date WHEN 'spotify' THEN spotify_date END FROM music_album_metadata WHERE album_id=albums.id),(SELECT t.release_date FROM tracks t WHERE t.album_id=albums.id AND t.release_date IS NOT NULL
GROUP BY t.release_date ORDER BY COUNT(*) DESC,t.release_date LIMIT 1),(SELECT COALESCE(musicbrainz_date,spotify_date) FROM music_album_metadata WHERE album_id=albums.id));

-- name: ReconcileMusicArtistMusicBrainzID :exec
UPDATE musicians SET musicbrainz_id=COALESCE((SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id=musicians.id AND musicians.match_locked='musicbrainz'),(SELECT musicbrainz_id FROM music_credit_ids WHERE musician_id=musicians.id
GROUP BY musicbrainz_id ORDER BY COUNT(*) DESC,musicbrainz_id LIMIT 1),(SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id=musicians.id)), updated_at = CURRENT_TIMESTAMP
WHERE id=? AND musicbrainz_id IS NOT COALESCE((SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id=musicians.id AND musicians.match_locked='musicbrainz'),(SELECT musicbrainz_id FROM music_credit_ids WHERE musician_id=musicians.id
GROUP BY musicbrainz_id ORDER BY COUNT(*) DESC,musicbrainz_id LIMIT 1),(SELECT musicbrainz_id FROM music_musician_metadata WHERE musician_id=musicians.id));

-- name: ReconcileMusicAlbumReleaseID :exec
UPDATE albums SET musicbrainz_release_id=COALESCE((SELECT musicbrainz_release_id FROM music_album_metadata WHERE album_id=albums.id AND albums.match_locked='musicbrainz'),(SELECT m.mb_release_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.mb_release_id IS NOT NULL GROUP BY m.mb_release_id ORDER BY COUNT(*) DESC,m.mb_release_id LIMIT 1),(SELECT musicbrainz_release_id FROM music_album_metadata WHERE album_id=albums.id)), updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND musicbrainz_release_id IS NOT COALESCE((SELECT musicbrainz_release_id FROM music_album_metadata WHERE album_id=albums.id AND albums.match_locked='musicbrainz'),(SELECT m.mb_release_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.mb_release_id IS NOT NULL GROUP BY m.mb_release_id ORDER BY COUNT(*) DESC,m.mb_release_id LIMIT 1),(SELECT musicbrainz_release_id FROM music_album_metadata WHERE album_id=albums.id));

-- name: ReconcileMusicAlbumReleaseGroupID :exec
UPDATE albums SET musicbrainz_release_group_id=COALESCE((SELECT musicbrainz_release_group_id FROM music_album_metadata WHERE album_id=albums.id AND albums.match_locked='musicbrainz'),(SELECT m.mb_release_group_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.mb_release_group_id IS NOT NULL GROUP BY m.mb_release_group_id ORDER BY COUNT(*) DESC,m.mb_release_group_id LIMIT 1),(SELECT musicbrainz_release_group_id FROM music_album_metadata WHERE album_id=albums.id)), updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND musicbrainz_release_group_id IS NOT COALESCE((SELECT musicbrainz_release_group_id FROM music_album_metadata WHERE album_id=albums.id AND albums.match_locked='musicbrainz'),(SELECT m.mb_release_group_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=albums.id AND m.mb_release_group_id IS NOT NULL GROUP BY m.mb_release_group_id ORDER BY COUNT(*) DESC,m.mb_release_group_id LIMIT 1),(SELECT musicbrainz_release_group_id FROM music_album_metadata WHERE album_id=albums.id));

-- name: SaveMusicAlbumApple :exec
INSERT INTO music_album_metadata(album_id,apple_album_type,apple_total_tracks) VALUES(sqlc.arg(album_id),sqlc.narg(apple_album_type),sqlc.narg(apple_total_tracks))
ON CONFLICT(album_id) DO UPDATE SET apple_album_type=COALESCE(excluded.apple_album_type, music_album_metadata.apple_album_type),
apple_total_tracks=COALESCE(excluded.apple_total_tracks, music_album_metadata.apple_total_tracks);

-- name: ReconcileMusicAlbumType :exec
-- A fixed match's type first; else most tracks carrying the compilation flag
-- make a compilation, else Apple's type, then MusicBrainz's, then Spotify's.
UPDATE albums SET album_type=COALESCE((SELECT CASE albums.match_locked WHEN 'musicbrainz' THEN musicbrainz_album_type WHEN 'spotify' THEN spotify_album_type END FROM music_album_metadata WHERE album_id=albums.id),
CASE WHEN (SELECT 2*COALESCE(SUM(m.compilation),0)>COUNT(*) FROM tracks t LEFT JOIN music_track_metadata m ON m.track_id=t.id
WHERE t.album_id=albums.id) THEN 'compilation' ELSE (SELECT COALESCE(apple_album_type,musicbrainz_album_type,spotify_album_type) FROM music_album_metadata WHERE album_id=albums.id) END), updated_at = CURRENT_TIMESTAMP
WHERE albums.id=? AND album_type IS NOT COALESCE((SELECT CASE albums.match_locked WHEN 'musicbrainz' THEN musicbrainz_album_type WHEN 'spotify' THEN spotify_album_type END FROM music_album_metadata WHERE album_id=albums.id),
CASE WHEN (SELECT 2*COALESCE(SUM(m.compilation),0)>COUNT(*) FROM tracks t LEFT JOIN music_track_metadata m ON m.track_id=t.id
WHERE t.album_id=albums.id) THEN 'compilation' ELSE (SELECT COALESCE(apple_album_type,musicbrainz_album_type,spotify_album_type) FROM music_album_metadata WHERE album_id=albums.id) END);

-- name: ReconcileMusicAlbumYear :exec
UPDATE albums SET year=CAST(substr(release_date,1,4) AS INTEGER), updated_at = CURRENT_TIMESTAMP WHERE id=? AND year IS NOT CAST(substr(release_date,1,4) AS INTEGER);

-- name: MusicTrackAffected :many
-- Read before a rewrite or delete, so the old album and artists get reconciled.
-- One row per artist (album_id repeats); a single row with NULL musician_id
-- means no artists; no rows means no track.
SELECT t.album_id, tm.musician_id FROM tracks t LEFT JOIN track_musicians tm ON tm.track_id=t.id
WHERE t.file_path=? ORDER BY tm.musician_id;

-- name: MoveMusicAlbumAliases :exec
UPDATE music_album_identity SET album_id=sqlc.arg(owner) WHERE album_id=sqlc.arg(redundant);

-- name: MoveMusicAlbumTracks :exec
UPDATE tracks SET album_id=sqlc.arg(owner) WHERE album_id=sqlc.arg(redundant);

-- name: DeleteMergedMusicAlbum :exec
DELETE FROM albums WHERE id=?;

-- name: MoveMusicAlbumFallback :exec
-- The owner's own type wins. MusicBrainz values move together from one match,
-- unless the owner's match is fixed on Spotify, which holds none. Spotify
-- values stay: they describe the redundant album's match, which goes with it.
INSERT INTO music_album_metadata(album_id,apple_album_type,apple_total_tracks,musicbrainz_release_id,musicbrainz_release_group_id,
musicbrainz_date,musicbrainz_album_type,musicbrainz_total_tracks)
SELECT sqlc.arg(owner),r.apple_album_type,r.apple_total_tracks,
CASE WHEN o.match_locked IS 'spotify' THEN NULL ELSE r.musicbrainz_release_id END,
CASE WHEN o.match_locked IS 'spotify' THEN NULL ELSE r.musicbrainz_release_group_id END,
CASE WHEN o.match_locked IS 'spotify' THEN NULL ELSE r.musicbrainz_date END,
CASE WHEN o.match_locked IS 'spotify' THEN NULL ELSE r.musicbrainz_album_type END,
CASE WHEN o.match_locked IS 'spotify' THEN NULL ELSE r.musicbrainz_total_tracks END
FROM music_album_metadata r JOIN albums o ON o.id=sqlc.arg(owner) WHERE r.album_id=sqlc.arg(redundant)
ON CONFLICT(album_id) DO UPDATE SET apple_album_type=COALESCE(music_album_metadata.apple_album_type, excluded.apple_album_type),
apple_total_tracks=COALESCE(music_album_metadata.apple_total_tracks, excluded.apple_total_tracks),
musicbrainz_release_id=COALESCE(music_album_metadata.musicbrainz_release_id, excluded.musicbrainz_release_id),
musicbrainz_release_group_id=CASE WHEN music_album_metadata.musicbrainz_release_id IS NULL
  THEN excluded.musicbrainz_release_group_id ELSE music_album_metadata.musicbrainz_release_group_id END,
musicbrainz_date=CASE WHEN music_album_metadata.musicbrainz_release_id IS NULL
  THEN excluded.musicbrainz_date ELSE music_album_metadata.musicbrainz_date END,
musicbrainz_album_type=CASE WHEN music_album_metadata.musicbrainz_release_id IS NULL
  THEN excluded.musicbrainz_album_type ELSE music_album_metadata.musicbrainz_album_type END,
musicbrainz_total_tracks=CASE WHEN music_album_metadata.musicbrainz_release_id IS NULL
  THEN excluded.musicbrainz_total_tracks ELSE music_album_metadata.musicbrainz_total_tracks END;

-- name: MusicAlbumTrackIDs :many
SELECT id FROM tracks WHERE album_id=?;

-- name: MusicAlbumTracksToLink :many
SELECT t.id, t.title, t.disc, t.track_index, t.duration, t.spotify_id, m.status, m.reason, m.retry_after FROM tracks t
LEFT JOIN music_provider_matches m ON m.entity_type='track' AND m.entity_id=t.id AND m.provider='spotify'
WHERE t.album_id=?
ORDER BY t.disc, t.track_index, t.id;

-- name: ClearMusicAlbumSpotify :exec
-- Paired with ClearMusicAlbumSpotifyFallback, then the rules that rebuild date,
-- type, track count and cover (applyAlbumValues).
UPDATE albums SET spotify_id=NULL, updated_at=CURRENT_TIMESTAMP WHERE id=?;

-- name: ClearMusicAlbumSpotifyFallback :exec
UPDATE music_album_metadata SET spotify_date=NULL, spotify_album_type=NULL, spotify_total_tracks=NULL, spotify_cover=NULL
WHERE album_id=?;

-- name: ClearMusicAlbumTrackLinks :exec
-- A track Apple paired keeps the explicit flag Apple gave it.
UPDATE tracks SET spotify_id=NULL, explicit=CASE WHEN apple_id IS NULL THEN false ELSE explicit END, updated_at=CURRENT_TIMESTAMP
WHERE album_id=? AND (spotify_id IS NOT NULL OR (explicit AND apple_id IS NULL));

-- name: ClearMusicTrackSpotify :exec
UPDATE tracks SET spotify_id=NULL, explicit=CASE WHEN apple_id IS NULL THEN false ELSE explicit END, updated_at=CURRENT_TIMESTAMP
WHERE id=? AND spotify_id IS NOT NULL;

-- name: ClearMusicArtistSpotify :exec
UPDATE musicians SET spotify_id=NULL, updated_at=CURRENT_TIMESTAMP WHERE id=? AND spotify_id IS NOT NULL;

-- name: CountMusicAlbumTracks :one
SELECT COUNT(*) FROM tracks WHERE album_id=?;

-- name: MusicianIsCredited :one
SELECT EXISTS(SELECT 1 FROM track_musicians WHERE musician_id=?);

-- name: DeleteMusicAlbumTrackMatches :exec
DELETE FROM music_provider_matches WHERE entity_type='track' AND provider='spotify' AND entity_id IN (SELECT id FROM tracks WHERE album_id=?);

-- name: ReopenMusicAlbumSpotifyPairing :exec
-- Re-reads an album whose Spotify match fewer than half its tracks still pair:
-- unmatched tracks lose their outcomes so the album stage judges the match
-- anew. A failed outcome keeps its retry time; Apple-overridden or admin-fixed
-- matches are left alone.
DELETE FROM music_provider_matches
WHERE entity_type='track' AND provider='spotify' AND status='unmatched' AND entity_id IN (
  SELECT t.id FROM tracks t JOIN albums a ON a.id=t.album_id
  WHERE a.id=@album_id AND t.spotify_id IS NULL
    AND a.spotify_id IS NOT NULL AND a.apple_id IS NULL AND a.match_locked IS NULL
    AND (SELECT 2*COUNT(*) FROM tracks p WHERE p.album_id=a.id AND p.spotify_id IS NOT NULL)
      < (SELECT COUNT(*) FROM tracks c WHERE c.album_id=a.id)
);

-- name: MusicAppleAlbumCandidates :many
SELECT e.id, e.apple_id, e.title, e.musician FROM albums e
WHERE e.id>sqlc.arg(after_id)
AND ((NOT EXISTS(SELECT 1 FROM music_provider_matches m WHERE m.entity_type='album' AND m.entity_id=e.id
    AND m.provider='apple')
    AND EXISTS(SELECT 1 FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
    WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))
OR EXISTS(SELECT 1 FROM music_provider_matches m JOIN tracks t ON t.album_id=m.entity_id
    JOIN music_track_metadata h ON h.track_id=t.id
    WHERE m.entity_type='album' AND m.entity_id=e.id AND m.provider='apple' AND m.status='unmatched'
    AND m.reason='not_listed' AND h.apple_album_id IS NOT NULL
    AND instr(','||coalesce(m.candidate,'')||',', ','||h.apple_album_id||',')=0)
OR (e.apple_id IS NOT NULL AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches tm
    ON tm.entity_type='track' AND tm.entity_id=t.id AND tm.provider='apple' WHERE t.album_id=e.id AND tm.entity_id IS NULL)))
ORDER BY e.id LIMIT 100;

-- name: MusicAppleAlbumCandidatesIn :many
SELECT e.id, e.apple_id, e.title, e.musician FROM albums e
WHERE e.id IN (sqlc.slice(ids))
AND ((NOT EXISTS(SELECT 1 FROM music_provider_matches m WHERE m.entity_type='album' AND m.entity_id=e.id
    AND m.provider='apple')
    AND EXISTS(SELECT 1 FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
    WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))
OR EXISTS(SELECT 1 FROM music_provider_matches m JOIN tracks t ON t.album_id=m.entity_id
    JOIN music_track_metadata h ON h.track_id=t.id
    WHERE m.entity_type='album' AND m.entity_id=e.id AND m.provider='apple' AND m.status='unmatched'
    AND m.reason='not_listed' AND h.apple_album_id IS NOT NULL
    AND instr(','||coalesce(m.candidate,'')||',', ','||h.apple_album_id||',')=0)
OR (e.apple_id IS NOT NULL AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches tm
    ON tm.entity_type='track' AND tm.entity_id=t.id AND tm.provider='apple' WHERE t.album_id=e.id AND tm.entity_id IS NULL)))
ORDER BY e.id;

-- name: CountMusicAppleAlbumCandidates :one
SELECT COUNT(*) FROM albums e
WHERE (NOT EXISTS(SELECT 1 FROM music_provider_matches m WHERE m.entity_type='album' AND m.entity_id=e.id
    AND m.provider='apple')
    AND EXISTS(SELECT 1 FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
    WHERE t.album_id=e.id AND h.apple_album_id IS NOT NULL))
OR EXISTS(SELECT 1 FROM music_provider_matches m JOIN tracks t ON t.album_id=m.entity_id
    JOIN music_track_metadata h ON h.track_id=t.id
    WHERE m.entity_type='album' AND m.entity_id=e.id AND m.provider='apple' AND m.status='unmatched'
    AND m.reason='not_listed' AND h.apple_album_id IS NOT NULL
    AND instr(','||coalesce(m.candidate,'')||',', ','||h.apple_album_id||',')=0)
OR (e.apple_id IS NOT NULL AND EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches tm
    ON tm.entity_type='track' AND tm.entity_id=t.id AND tm.provider='apple' WHERE t.album_id=e.id AND tm.entity_id IS NULL));

-- name: MusicAlbumAppleCollections :many
SELECT h.apple_album_id, COUNT(*) AS files FROM tracks t JOIN music_track_metadata h ON h.track_id=t.id
WHERE t.album_id=? AND h.apple_album_id IS NOT NULL
GROUP BY h.apple_album_id ORDER BY COUNT(*) DESC, h.apple_album_id;

-- name: MusicAlbumTracksToPairApple :many
SELECT t.id, h.apple_track_id FROM tracks t
LEFT JOIN music_track_metadata h ON h.track_id=t.id
LEFT JOIN music_provider_matches m ON m.entity_type='track' AND m.entity_id=t.id AND m.provider='apple'
WHERE t.album_id=? AND m.entity_id IS NULL ORDER BY t.id;

-- name: GetAlbumByAppleID :one
SELECT id FROM albums WHERE apple_id=? LIMIT 1;

-- name: SetMusicAlbumAppleID :exec
UPDATE albums SET apple_id=?, updated_at=CURRENT_TIMESTAMP WHERE id=?;

-- name: ListMusicAlbumIDs :many
SELECT id FROM albums WHERE id > sqlc.arg(after_id) ORDER BY id LIMIT sqlc.arg(page_size);

-- name: ListMusicAlbumArtTracks :many
SELECT t.id, t.file_path, t.size, f.mtime_ns, f.sha256, m.picture_stream
FROM tracks t
LEFT JOIN music_track_metadata m ON m.track_id = t.id
LEFT JOIN track_file_fingerprints f ON f.track_id = t.id
WHERE t.album_id = ?
ORDER BY t.disc, t.track_index, t.id;

-- name: ListMusicTrackAlbumsUnder :many
SELECT file_path, album_id FROM tracks
WHERE file_path >= sqlc.arg(lower) AND file_path < sqlc.arg(upper);

-- name: GetMusicAlbumLocalCover :one
SELECT a.cover_local, m.local_cover_fingerprint
FROM albums a
LEFT JOIN music_album_metadata m ON m.album_id = a.id
WHERE a.id = ?;

-- name: SetMusicAlbumLocalCover :execrows
UPDATE albums SET cover_local = sqlc.narg(cover_local), updated_at = CURRENT_TIMESTAMP
WHERE id = sqlc.arg(id) AND cover_local IS NOT sqlc.narg(cover_local);

-- name: SaveMusicAlbumLocalCoverFingerprint :exec
INSERT INTO music_album_metadata(album_id, local_cover_fingerprint)
SELECT sqlc.arg(album_id), sqlc.narg(fingerprint) WHERE EXISTS (SELECT 1 FROM albums WHERE id = sqlc.arg(album_id))
ON CONFLICT(album_id) DO UPDATE SET local_cover_fingerprint = excluded.local_cover_fingerprint;

-- name: ListMusicAlbumsWithLocalCover :many
SELECT id FROM albums WHERE cover_local IS NOT NULL;

-- name: GetMusicAlbumMusicBrainzLookup :one
SELECT a.id, a.title, a.musician, a.year, a.match_locked,
CAST(COALESCE((SELECT SUM(MAX(files, MIN(total, 9999))) FROM (SELECT COUNT(*) AS files, MAX(m.track_total) AS total FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id GROUP BY CASE WHEN t.disc=0 THEN 1 ELSE t.disc END)),0) AS INTEGER) AS known_tracks,
CAST(EXISTS(SELECT 1 FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id GROUP BY CASE WHEN t.disc=0 THEN 1 ELSE t.disc END HAVING COUNT(*)>MAX(m.track_total)) AS BOOLEAN) AS counted_by_files,
CAST(COALESCE((SELECT m.mb_release_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id AND m.mb_release_id IS NOT NULL GROUP BY m.mb_release_id ORDER BY COUNT(*) DESC,m.mb_release_id LIMIT 1),'') AS TEXT) AS tag_release_id,
CAST(COALESCE((SELECT m.mb_release_group_id FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id AND m.mb_release_group_id IS NOT NULL GROUP BY m.mb_release_group_id ORDER BY COUNT(*) DESC,m.mb_release_group_id LIMIT 1),'') AS TEXT) AS tag_release_group_id,
CAST(COALESCE((SELECT m.mb_album_artist_ids FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id AND m.mb_album_artist_ids IS NOT NULL GROUP BY m.mb_album_artist_ids ORDER BY COUNT(*) DESC,m.mb_album_artist_ids LIMIT 1),'') AS TEXT) AS tag_album_artist_ids,
o.status, o.candidate, o.retry_after,
md.musicbrainz_release_id AS matched_release_id, md.musicbrainz_release_group_id AS matched_release_group_id,
COALESCE(md.apple_total_tracks, md.spotify_total_tracks) AS provider_total_tracks, md.apple_total_tracks
FROM albums a
LEFT JOIN music_provider_matches o ON o.entity_type='album' AND o.entity_id=a.id AND o.provider='musicbrainz'
LEFT JOIN music_album_metadata md ON md.album_id=a.id
WHERE a.id=?;

-- name: SaveMusicAlbumMusicBrainz :exec
INSERT INTO music_album_metadata(album_id,musicbrainz_release_id,musicbrainz_release_group_id,musicbrainz_date,musicbrainz_album_type,musicbrainz_total_tracks)
SELECT sqlc.arg(album_id),sqlc.narg(release_id),sqlc.narg(release_group_id),sqlc.narg(release_date),sqlc.narg(album_type),sqlc.narg(total_tracks)
WHERE EXISTS (SELECT 1 FROM albums WHERE id=sqlc.arg(album_id))
ON CONFLICT(album_id) DO UPDATE SET musicbrainz_release_id=excluded.musicbrainz_release_id,
musicbrainz_release_group_id=excluded.musicbrainz_release_group_id, musicbrainz_date=excluded.musicbrainz_date,
musicbrainz_album_type=excluded.musicbrainz_album_type, musicbrainz_total_tracks=excluded.musicbrainz_total_tracks;

-- name: ReconcileMusicAlbumProviderTotal :exec
-- Fixed match, then Apple, MusicBrainz, Spotify; there is no local source.
UPDATE albums SET total_tracks=(SELECT COALESCE(CASE albums.match_locked WHEN 'musicbrainz' THEN musicbrainz_total_tracks WHEN 'spotify' THEN spotify_total_tracks END,apple_total_tracks,musicbrainz_total_tracks,spotify_total_tracks) FROM music_album_metadata WHERE album_id=albums.id),
updated_at=CURRENT_TIMESTAMP
WHERE id=?
AND total_tracks IS NOT (SELECT COALESCE(CASE albums.match_locked WHEN 'musicbrainz' THEN musicbrainz_total_tracks WHEN 'spotify' THEN spotify_total_tracks END,apple_total_tracks,musicbrainz_total_tracks,spotify_total_tracks) FROM music_album_metadata WHERE album_id=albums.id);

-- name: GetMusicAlbumCoverArtLookup :one
SELECT a.id, a.cover_source, a.cover_local, a.musicbrainz_release_group_id, a.match_locked,
md.caa_cover, md.fanarttv_cover, md.spotify_cover, md.art_cover, md.art_group,
caa.status AS caa_status, caa.candidate AS caa_candidate, caa.retry_after AS caa_retry_after,
ftv.status AS fanarttv_status, ftv.candidate AS fanarttv_candidate, ftv.retry_after AS fanarttv_retry_after
FROM albums a
LEFT JOIN music_album_metadata md ON md.album_id=a.id
LEFT JOIN music_provider_matches caa ON caa.entity_type='album' AND caa.entity_id=a.id AND caa.provider='coverartarchive'
LEFT JOIN music_provider_matches ftv ON ftv.entity_type='album' AND ftv.entity_id=a.id AND ftv.provider='fanarttv'
WHERE a.id=?;

-- name: SaveMusicAlbumCoverArt :exec
INSERT INTO music_album_metadata(album_id,caa_cover,fanarttv_cover,art_group)
SELECT sqlc.arg(album_id),sqlc.narg(caa_cover),sqlc.narg(fanarttv_cover),sqlc.narg(art_group)
WHERE EXISTS (SELECT 1 FROM albums WHERE id=sqlc.arg(album_id))
ON CONFLICT(album_id) DO UPDATE SET caa_cover=excluded.caa_cover, fanarttv_cover=excluded.fanarttv_cover, art_group=excluded.art_group;

-- name: ApplyMusicAlbumArtCover :exec
-- Cover order: Cover Art Archive, fanart.tv, Spotify (Spotify first for a
-- Spotify-fixed match); skipped when Apple set another since the stages last
-- gave one.
UPDATE albums SET cover_source=(SELECT CASE albums.match_locked WHEN 'spotify' THEN COALESCE(spotify_cover,caa_cover,fanarttv_cover) ELSE COALESCE(caa_cover,fanarttv_cover,spotify_cover) END FROM music_album_metadata WHERE album_id=albums.id),
updated_at=CURRENT_TIMESTAMP
WHERE id=? AND (cover_source IS NULL OR cover_source IS (SELECT art_cover FROM music_album_metadata WHERE album_id=albums.id))
AND cover_source IS NOT (SELECT CASE albums.match_locked WHEN 'spotify' THEN COALESCE(spotify_cover,caa_cover,fanarttv_cover) ELSE COALESCE(caa_cover,fanarttv_cover,spotify_cover) END FROM music_album_metadata WHERE album_id=albums.id);

-- name: SetMusicAlbumArtCover :exec
UPDATE music_album_metadata SET art_cover=(SELECT CASE a.match_locked WHEN 'spotify' THEN COALESCE(spotify_cover,caa_cover,fanarttv_cover) ELSE COALESCE(caa_cover,fanarttv_cover,spotify_cover) END
FROM albums a WHERE a.id=music_album_metadata.album_id)
WHERE album_id=sqlc.arg(album_id) AND (SELECT cover_source FROM albums WHERE id=sqlc.arg(album_id)) IS (SELECT CASE a.match_locked WHEN 'spotify' THEN COALESCE(spotify_cover,caa_cover,fanarttv_cover) ELSE COALESCE(caa_cover,fanarttv_cover,spotify_cover) END
FROM albums a WHERE a.id=music_album_metadata.album_id);

-- name: ListMusicianIDs :many
SELECT id FROM musicians ORDER BY id;

-- name: ListMusicAlbumsMusicianIDs :many
SELECT DISTINCT musician_id FROM musician_albums
WHERE album_id IN (SELECT value FROM json_each(CAST(sqlc.arg(album_ids) AS TEXT)))
ORDER BY musician_id;

-- name: ListMusiciansAlbumIDs :many
SELECT DISTINCT album_id FROM musician_albums
WHERE musician_id IN (SELECT value FROM json_each(CAST(sqlc.arg(musician_ids) AS TEXT)))
ORDER BY album_id;

-- name: ListMusicianAlbumIDs :many
SELECT album_id FROM musician_albums WHERE musician_id=? ORDER BY album_id;

-- name: ListMusicAlbumMusicians :many
SELECT m.id, m.name, m.match_locked FROM musician_albums ma JOIN musicians m ON m.id=ma.musician_id
WHERE ma.album_id=? ORDER BY m.id;

-- name: GetMusicianLookup :one
SELECT m.id, m.name, CAST(EXISTS(SELECT 1 FROM track_musicians tm WHERE tm.musician_id=m.id) AS BOOLEAN) AS credited,
m.musicbrainz_id, m.spotify_id, m.thumb_source, m.fanart_source, m.summary, m.match_locked,
mm.audiodb_thumb, mm.audiodb_fanart, mm.fanarttv_thumb, mm.fanarttv_fanart, mm.art_id,
mb.status AS mb_status, mb.candidate AS mb_candidate, mb.retry_after AS mb_retry_after,
adb.status AS audiodb_status, adb.candidate AS audiodb_candidate, adb.retry_after AS audiodb_retry_after,
ftv.status AS fanarttv_status, ftv.candidate AS fanarttv_candidate, ftv.retry_after AS fanarttv_retry_after,
sp.status AS spotify_status, sp.reason AS spotify_reason, sp.candidate AS spotify_candidate, sp.retry_after AS spotify_retry_after
FROM musicians m
LEFT JOIN music_musician_metadata mm ON mm.musician_id=m.id
LEFT JOIN music_provider_matches mb ON mb.entity_type='musician' AND mb.entity_id=m.id AND mb.provider='musicbrainz'
LEFT JOIN music_provider_matches adb ON adb.entity_type='musician' AND adb.entity_id=m.id AND adb.provider='theaudiodb'
LEFT JOIN music_provider_matches ftv ON ftv.entity_type='musician' AND ftv.entity_id=m.id AND ftv.provider='fanarttv'
LEFT JOIN music_provider_matches sp ON sp.entity_type='musician' AND sp.entity_id=m.id AND sp.provider='spotify'
WHERE m.id=?;

-- name: SaveMusicianMusicBrainzID :exec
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

-- name: SetMusicianArtID :exec
UPDATE music_musician_metadata SET art_id=sqlc.narg(art_id) WHERE musician_id=sqlc.arg(musician_id);

-- name: SetMusicianSummary :exec
UPDATE musicians SET summary=sqlc.narg(summary), updated_at=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(id) AND summary IS NOT sqlc.narg(summary);

-- name: ApplyMusicianArt :exec
-- Photo and background order: TheAudioDB, fanart.tv, then Spotify for a photo
-- (Spotify first for a Spotify-fixed match).
UPDATE musicians SET
thumb_source=(SELECT CASE musicians.match_locked WHEN 'spotify' THEN COALESCE(spotify_thumb,audiodb_thumb,fanarttv_thumb) ELSE COALESCE(audiodb_thumb,fanarttv_thumb,spotify_thumb) END FROM music_musician_metadata WHERE musician_id=musicians.id),
fanart_source=(SELECT COALESCE(audiodb_fanart,fanarttv_fanart) FROM music_musician_metadata WHERE musician_id=musicians.id),
updated_at=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(id) AND (
  fanart_source IS NOT (SELECT COALESCE(audiodb_fanart,fanarttv_fanart) FROM music_musician_metadata WHERE musician_id=musicians.id)
  OR thumb_source IS NOT (SELECT CASE musicians.match_locked WHEN 'spotify' THEN COALESCE(spotify_thumb,audiodb_thumb,fanarttv_thumb) ELSE COALESCE(audiodb_thumb,fanarttv_thumb,spotify_thumb) END FROM music_musician_metadata WHERE musician_id=musicians.id));

-- name: DeleteMusicAlbumArtOutcomes :exec
-- Asked again should the album get its release group back.
DELETE FROM music_provider_matches WHERE entity_type='album' AND entity_id=? AND provider IN ('coverartarchive','fanarttv');

-- name: DeleteMusicianArtOutcomes :exec
-- Asked again should the artist get its id back.
DELETE FROM music_provider_matches WHERE entity_type='musician' AND entity_id=? AND provider IN ('theaudiodb','fanarttv');

-- name: DeleteMusicProviderOutcomes :exec
-- A new key may answer what the old one could not.
DELETE FROM music_provider_matches WHERE provider = ?;

-- name: GetMusicAlbumSpotifyLookup :one
-- Disc totals: each disc's files or its largest tag total, whichever is more,
-- summed; no disc number is disc 1; a total past 9999 is a broken tag and reads
-- as 9999.
SELECT a.id, a.title, a.musician, a.year, a.apple_id, a.spotify_id, a.match_locked,
CAST((SELECT COUNT(*) FROM tracks t WHERE t.album_id=a.id) AS INTEGER) AS track_count,
CAST(COALESCE((SELECT SUM(MAX(files, MIN(total, 9999))) FROM (SELECT COUNT(*) AS files, MAX(m.track_total) AS total FROM music_track_metadata m JOIN tracks t ON t.id=m.track_id
WHERE t.album_id=a.id GROUP BY CASE WHEN t.disc=0 THEN 1 ELSE t.disc END)),0) AS INTEGER) AS known_tracks,
md.musicbrainz_release_id AS matched_release_id,
mb.status AS mb_status,
sp.status AS spotify_status, sp.reason AS spotify_reason, sp.candidate AS spotify_candidate, sp.retry_after AS spotify_retry_after,
CAST(EXISTS(SELECT 1 FROM tracks t LEFT JOIN music_provider_matches tm ON tm.entity_type='track' AND tm.entity_id=t.id AND tm.provider='spotify'
WHERE t.album_id=a.id AND (tm.status IS NULL OR (tm.status='failed' AND (tm.retry_after IS NULL OR tm.retry_after<=unixepoch())))) AS BOOLEAN) AS tracks_pending
FROM albums a
LEFT JOIN music_album_metadata md ON md.album_id=a.id
LEFT JOIN music_provider_matches mb ON mb.entity_type='album' AND mb.entity_id=a.id AND mb.provider='musicbrainz'
LEFT JOIN music_provider_matches sp ON sp.entity_type='album' AND sp.entity_id=a.id AND sp.provider='spotify'
WHERE a.id=?;

-- name: SetMusicAlbumSpotifyID :exec
UPDATE albums SET spotify_id=sqlc.arg(spotify_id), updated_at=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(id) AND spotify_id IS NOT sqlc.arg(spotify_id);

-- name: SaveMusicAlbumSpotify :exec
INSERT INTO music_album_metadata(album_id,spotify_date,spotify_album_type,spotify_total_tracks,spotify_cover)
SELECT sqlc.arg(album_id),sqlc.narg(release_date),sqlc.narg(album_type),sqlc.narg(total_tracks),sqlc.narg(cover)
WHERE EXISTS (SELECT 1 FROM albums WHERE id=sqlc.arg(album_id))
ON CONFLICT(album_id) DO UPDATE SET spotify_date=excluded.spotify_date, spotify_album_type=excluded.spotify_album_type,
spotify_total_tracks=excluded.spotify_total_tracks, spotify_cover=excluded.spotify_cover;

-- name: SetMusicArtistSpotifyID :exec
UPDATE musicians SET spotify_id=sqlc.arg(spotify_id), updated_at=CURRENT_TIMESTAMP
WHERE id=sqlc.arg(id) AND spotify_id IS NOT sqlc.arg(spotify_id);

-- name: SaveMusicianSpotify :exec
INSERT INTO music_musician_metadata(musician_id,spotify_thumb)
SELECT sqlc.arg(musician_id),sqlc.narg(thumb)
WHERE EXISTS (SELECT 1 FROM musicians WHERE id=sqlc.arg(musician_id))
ON CONFLICT(musician_id) DO UPDATE SET spotify_thumb=excluded.spotify_thumb;

-- name: GetMusicAlbumMatchLock :one
SELECT match_locked FROM albums WHERE id=?;

-- name: ReleaseMusicAlbumSpotifyLock :exec
-- A Spotify lock with no id would keep the album from being matched.
UPDATE albums SET match_locked=NULL, updated_at=CURRENT_TIMESTAMP WHERE id=? AND match_locked='spotify';

-- name: ReleaseMusicianSpotifyLock :exec
UPDATE musicians SET match_locked=NULL, updated_at=CURRENT_TIMESTAMP WHERE id=? AND match_locked='spotify';

-- name: SetMusicAlbumMatchLock :execrows
UPDATE albums SET match_locked=sqlc.narg(match_locked), updated_at=CURRENT_TIMESTAMP WHERE id=sqlc.arg(id);

-- name: SetMusicianMatchLock :execrows
UPDATE musicians SET match_locked=sqlc.narg(match_locked), updated_at=CURRENT_TIMESTAMP WHERE id=sqlc.arg(id);

-- name: DeleteMusicAlbumLookupOutcomes :exec
-- Apple's outcomes, which a scan settles, stay.
DELETE FROM music_provider_matches WHERE provider<>'apple' AND ((entity_type='album' AND entity_id=sqlc.arg(album_id))
OR (entity_type='track' AND entity_id IN (SELECT id FROM tracks WHERE album_id=sqlc.arg(album_id))));

-- name: DeleteMusicianLookupOutcomes :exec
DELETE FROM music_provider_matches WHERE entity_type='musician' AND entity_id=?;

-- name: ClearMusicAlbumCoverArt :exec
UPDATE music_album_metadata SET caa_cover=NULL, fanarttv_cover=NULL, art_group=NULL WHERE album_id=?;

-- name: ClearMusicianLookups :exec
UPDATE music_musician_metadata SET musicbrainz_id=NULL, audiodb_thumb=NULL, audiodb_fanart=NULL, fanarttv_thumb=NULL, fanarttv_fanart=NULL, art_id=NULL
WHERE musician_id=?;
