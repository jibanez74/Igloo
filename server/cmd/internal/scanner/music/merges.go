package music

import (
	"context"
	"database/sql"

	"igloo/cmd/internal/database"
)

// The sql.NullInt64 literals below wrap row ids for queries whose columns are
// nullable foreign keys. They are query arguments, not persisted values:
// helpers.NullInt64 would turn an id of 0 into a NULL scan that matches
// nothing, so the explicit Valid: true is what keeps the lookup exact.

// mergeMusicAlbum merges redundant into owner, the album that already holds
// the Apple collection redundant matched.
func (s *Scanner) mergeMusicAlbum(ctx context.Context, qtx *database.Queries, scan *musicScanContext, redundant, owner int64) error {
	ids, err := qtx.MusicAlbumTrackIDs(ctx, sql.NullInt64{Int64: redundant, Valid: true})
	if err != nil {
		return err
	}
	for _, id := range ids {
		scan.invalidatedTracks[id] = true
	}
	// The redundant album's Spotify match goes with it, so the pairings its
	// tracks made with that release go too: they would name another
	// release's tracks on the owner.
	redundantTracks := sql.NullInt64{Int64: redundant, Valid: true}
	err = qtx.ClearMusicAlbumTrackLinks(ctx, redundantTracks)
	if err != nil {
		return err
	}
	err = qtx.DeleteMusicAlbumTrackMatches(ctx, redundantTracks)
	if err != nil {
		return err
	}
	err = qtx.MoveMusicAlbumAliases(ctx, database.MoveMusicAlbumAliasesParams{Owner: owner, Redundant: redundant})
	if err != nil {
		return err
	}
	err = qtx.MoveMusicAlbumTracks(ctx, database.MoveMusicAlbumTracksParams{Owner: sql.NullInt64{Int64: owner, Valid: true}, Redundant: sql.NullInt64{Int64: redundant, Valid: true}})
	if err != nil {
		return err
	}
	err = qtx.MoveMusicAlbumFallback(ctx, database.MoveMusicAlbumFallbackParams{Owner: owner, Redundant: redundant})
	if err != nil {
		return err
	}
	err = qtx.DeleteMergedMusicAlbum(ctx, redundant)
	if err != nil {
		return err
	}
	scan.merged = true
	// The owner took the tracks: a run of changes reads its art too, even
	// when only a departure brought the merged album into its scope.
	scan.leave(owner)
	return reconcileAlbum(ctx, qtx, owner)
}
