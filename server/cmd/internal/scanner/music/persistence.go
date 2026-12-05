package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
)

func (s *Scanner) persistResolvedTrack(ctx context.Context, scan *musicScanContext, resolved *resolvedTrack) (int64, error) {
	if resolved.inspection == nil {
		return 0, fmt.Errorf("missing file inspection")
	}
	txScan := scan.clone()
	var trackID int64
	err := s.tx.Run(ctx, func(qtx *database.Queries) error {
		var err error
		trackID, err = s.persistResolvedTrackTx(ctx, qtx, txScan, resolved)
		if err != nil {
			return err
		}
		err = storeTrackFingerprint(ctx, qtx, resolved.params.FilePath, resolved.inspection.Fingerprint)
		if err != nil {
			return err
		}
		return resolved.inspection.Validate(ctx)
	}, func() {
		// A rescan can move the file or change its type, so the cached lookup is
		// dropped after the new row is committed.
		s.invalidateCommittedTrack(trackID)
		for id := range txScan.invalidatedTracks {
			s.invalidateCommittedTrack(id)
		}
	})
	if err != nil {
		return 0, err
	}

	// trackIndex is shared (never written inside the transaction) and is only
	// updated here, after a successful commit, so a track whose transaction
	// failed is never recorded as scanned/unchanged.
	scan.trackIndex[filepath.Clean(resolved.params.FilePath)] = resolved.inspection.Fingerprint

	scan.mergeFrom(txScan)

	return trackID, nil
}

func (s *Scanner) persistResolvedTrackTx(ctx context.Context, qtx *database.Queries, scan *musicScanContext, resolved *resolvedTrack) (int64, error) {
	oldAlbum, oldArtists, _, err := trackContributions(ctx, qtx, resolved.params.FilePath)
	if err != nil {
		return 0, err
	}
	params := resolved.params
	musicianIDs, err := persistMusicians(ctx, qtx, resolved.musicians)
	if err != nil {
		return 0, err
	}
	if len(musicianIDs) > 0 {
		params.MusicianID = sql.NullInt64{Int64: musicianIDs[0], Valid: true}
	}

	var albumID sql.NullInt64
	if resolved.album != nil {
		id, err := persistAlbum(ctx, qtx, *resolved.album)
		if err != nil {
			return 0, fmt.Errorf("album failed: %w", err)
		}
		albumID = sql.NullInt64{Int64: id, Valid: true}
		params.AlbumID = albumID
	}

	trackID, err := qtx.UpsertTrack(ctx, params)
	if err != nil {
		return 0, fmt.Errorf("upsert track failed: %w", err)
	}

	// The Apple pass or the Spotify stage pairs a new or changed file with the
	// rest of its album, so every provider's stale outcome goes.
	err = qtx.DeleteMusicProviderMatches(ctx, database.DeleteMusicProviderMatchesParams{EntityType: musicEntityTrack, EntityID: trackID})
	if err != nil {
		return 0, fmt.Errorf("track provider matches failed: %w", err)
	}

	err = s.syncTrackMusicians(ctx, qtx, trackID, musicianIDs)
	if err != nil {
		return 0, fmt.Errorf("track-musician relationships failed: %w", err)
	}

	if len(resolved.genreTags) == 0 {
		err = qtx.DeleteTrackGenres(ctx, trackID)
		if err != nil {
			return 0, fmt.Errorf("delete track genres failed: %w", err)
		}
	} else {
		genreIDs := make([]int64, 0, len(resolved.genreTags))
		for _, tag := range resolved.genreTags {
			genreID, err := s.getOrCreateMusicGenreID(ctx, qtx, scan, tag)
			if err != nil {
				return 0, fmt.Errorf("genre failed: %w", err)
			}
			genreIDs = append(genreIDs, genreID)
		}

		err = qtx.DeleteTrackGenresExcept(ctx, database.DeleteTrackGenresExceptParams{TrackID: trackID, GenreIds: genreIDs})
		if err != nil {
			return 0, fmt.Errorf("delete stale genres failed: %w", err)
		}

		for _, genreID := range genreIDs {
			err = qtx.CreateTrackGenre(ctx, database.CreateTrackGenreParams{TrackID: trackID, GenreID: genreID})
			if err != nil {
				return 0, fmt.Errorf("track-genre relationship failed: %w", err)
			}
		}
	}

	tags := resolved.tags
	err = qtx.SaveMusicTrackMetadata(ctx, database.SaveMusicTrackMetadataParams{
		TrackID: trackID, AlbumSort: resolved.albumSort,
		AppleTrackID: helpers.NullInt64(resolved.catalog.Track), AppleAlbumID: helpers.NullInt64(resolved.catalog.Album),
		MbRecordingID: helpers.NullString(tags.recordingID), MbReleaseID: helpers.NullString(tags.releaseID),
		MbReleaseGroupID: helpers.NullString(tags.releaseGroupID), MbAlbumArtistIds: helpers.NullString(joinTagList(tags.albumArtistIDs)),
		Isrc: helpers.NullString(tags.isrc), Label: helpers.NullString(tags.label),
		Compilation: tags.compilation, TrackTotal: tags.trackTotal, PictureStream: resolved.picture,
		PathDependent: resolved.pathDependent,
	})
	if err != nil {
		return 0, err
	}
	err = saveCreditMetadata(ctx, qtx, trackID, resolved.musicians, musicianIDs, pairableArtistIDs(tags, params.Container, resolved.artistTag, resolved.musicians))
	if err != nil {
		return 0, err
	}

	for _, id := range uniqueIDs(oldArtists, musicianIDs) {
		err = reconcileArtist(ctx, qtx, id)
		if err != nil {
			return 0, err
		}
	}
	if oldAlbum.Valid && oldAlbum != albumID {
		scan.leave(oldAlbum.Int64)
		err = qtx.ReopenMusicAlbumSpotifyPairing(ctx, oldAlbum.Int64)
		if err != nil {
			return 0, err
		}
	}
	for _, id := range uniqueIDs(validIDs(oldAlbum, albumID)) {
		err = reconcileAlbum(ctx, qtx, id)
		if err != nil {
			return 0, err
		}
	}
	return trackID, nil
}

// trackContributions reads the album and artists the track at path currently
// contributes to, so a rewrite or delete can reconcile both sides. found is
// false when no track has that path.
func trackContributions(ctx context.Context, qtx *database.Queries, path string) (sql.NullInt64, []int64, bool, error) {
	rows, err := qtx.MusicTrackAffected(ctx, path)
	if err != nil || len(rows) == 0 {
		return sql.NullInt64{}, nil, false, err
	}
	artists := make([]int64, 0, len(rows))
	for _, row := range rows {
		if row.MusicianID.Valid {
			artists = append(artists, row.MusicianID.Int64)
		}
	}
	return rows[0].AlbumID, artists, true, nil
}

// uniqueIDs concatenates id groups in first-sighting order, dropping repeats.
// A rescan of an unchanged track sees the same artist and the same album in
// both the old and the new set, and every Reconcile* statement re-evaluates a
// correlated vote aggregate, so reconciling twice is not free. It also avoids
// appending into a caller's backing array.
func uniqueIDs(groups ...[]int64) []int64 {
	seen := make(map[int64]bool)
	unique := make([]int64, 0)
	for _, group := range groups {
		for _, id := range group {
			if seen[id] {
				continue
			}
			seen[id] = true
			unique = append(unique, id)
		}
	}
	return unique
}

func validIDs(ids ...sql.NullInt64) []int64 {
	present := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id.Valid {
			present = append(present, id.Int64)
		}
	}
	return present
}

// persistMusician returns the artist a credit names: the one an earlier
// credit of that name created, else a new one.
func persistMusician(ctx context.Context, qtx *database.Queries, input resolvedMusician) (int64, error) {
	key := scanner.NormalizedScanCacheKey(input.name)
	id, err := qtx.FindMusicArtistIdentity(ctx, key)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	row, err := qtx.UpsertMusician(ctx, database.UpsertMusicianParams{Name: input.name, SortName: input.sortName})
	if err != nil {
		return 0, err
	}
	return row.ID, qtx.SaveMusicArtistIdentity(ctx, database.SaveMusicArtistIdentityParams{IdentityKey: key, MusicianID: row.ID})
}

// persistAlbum returns the album a track's tags name: the one an earlier
// track of that title and album artist created, else a new one.
func persistAlbum(ctx context.Context, qtx *database.Queries, input resolvedAlbum) (int64, error) {
	keys := database.FindMusicAlbumIdentityParams{TitleKey: scanner.NormalizedScanCacheKey(input.title), ArtistKey: scanner.NormalizedScanCacheKey(input.albumArtist)}
	id, err := qtx.FindMusicAlbumIdentity(ctx, keys)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	row, err := qtx.UpsertAlbum(ctx, database.UpsertAlbumParams{Title: input.title, SortTitle: input.sortTitle, Musician: helpers.NullString(input.albumArtist)})
	if err != nil {
		return 0, err
	}
	return row.ID, qtx.SaveMusicAlbumIdentity(ctx, database.SaveMusicAlbumIdentityParams{TitleKey: keys.TitleKey, ArtistKey: keys.ArtistKey, AlbumID: row.ID})
}

func (s *Scanner) syncTrackMusicians(ctx context.Context, qtx *database.Queries, trackID int64, musicianIDs []int64) error {
	if len(musicianIDs) == 0 {
		return qtx.DeleteTrackMusicians(ctx, trackID)
	}

	err := qtx.DeleteTrackMusiciansExcept(ctx, database.DeleteTrackMusiciansExceptParams{
		TrackID:     trackID,
		MusicianIds: musicianIDs,
	})
	if err != nil {
		return err
	}

	for _, musicianID := range musicianIDs {
		err = qtx.CreateTrackMusician(ctx, database.CreateTrackMusicianParams{
			TrackID:    trackID,
			MusicianID: musicianID,
		})
		if err != nil {
			return err
		}
	}

	return nil
}

// saveCreditMetadata rewrites a track's per-credit votes: each credit's
// explicit sort value, and its MusicBrainz artist id when artistIDs, from
// pairableArtistIDs, has one per credit. ids are the credits' musicians, in
// credit order.
func saveCreditMetadata(ctx context.Context, qtx *database.Queries, trackID int64, credits []resolvedMusician, ids []int64, artistIDs []string) error {
	err := qtx.DeleteMusicCreditMetadata(ctx, trackID)
	if err != nil {
		return err
	}
	for i, id := range ids {
		err = qtx.SaveMusicCreditMetadata(ctx, database.SaveMusicCreditMetadataParams{TrackID: trackID, MusicianID: id, SortName: credits[i].sortName})
		if err != nil {
			return err
		}
	}

	err = qtx.DeleteMusicCreditIDs(ctx, trackID)
	if err != nil {
		return err
	}
	paired := len(artistIDs) == len(ids)
	if !paired {
		return nil
	}
	for i, id := range ids {
		err = qtx.SaveMusicCreditID(ctx, database.SaveMusicCreditIDParams{TrackID: trackID, MusicianID: id, MusicbrainzID: artistIDs[i]})
		if err != nil {
			return err
		}
	}
	return nil
}

// reconcileArtist and reconcileAlbum re-run every vote over the entity's
// current tracks after its tracks or credits change.
func reconcileArtist(ctx context.Context, qtx *database.Queries, id int64) error {
	for _, update := range []func(context.Context, int64) error{qtx.ReconcileMusicArtistSort, qtx.ReconcileMusicArtistMusicBrainzID} {
		err := update(ctx, id)
		if err != nil {
			return err
		}
	}
	return nil
}

// albumLostTrack reconciles an album a deleted track left, and has the
// Spotify stage judge its match again when the tracks that paired with it
// went.
func albumLostTrack(ctx context.Context, qtx *database.Queries, id int64) error {
	err := qtx.ReopenMusicAlbumSpotifyPairing(ctx, id)
	if err != nil {
		return err
	}
	return reconcileAlbum(ctx, qtx, id)
}

func reconcileAlbum(ctx context.Context, qtx *database.Queries, id int64) error {
	updates := []func(context.Context, int64) error{
		qtx.ReconcileMusicAlbumSort, qtx.ReconcileMusicAlbumDate, qtx.ReconcileMusicAlbumYear,
		qtx.ReconcileMusicAlbumReleaseID, qtx.ReconcileMusicAlbumReleaseGroupID, qtx.ReconcileMusicAlbumType,
	}
	for _, update := range updates {
		err := update(ctx, id)
		if err != nil {
			return err
		}
	}
	return nil
}

func persistMusicians(ctx context.Context, qtx *database.Queries, inputs []resolvedMusician) ([]int64, error) {
	ids := make([]int64, 0, len(inputs))
	for _, input := range inputs {
		id, err := persistMusician(ctx, qtx, input)
		if err != nil {
			return nil, fmt.Errorf("musician failed: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}
