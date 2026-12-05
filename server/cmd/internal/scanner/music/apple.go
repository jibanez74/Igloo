package music

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/itunes"
	"igloo/cmd/internal/scanner/musicmatch"
)

// appleAlbum is an Apple pass candidate: the local album with its title and
// album artist, the Apple collection ids its files carry, the one most of
// them carry first, whether more files carry that one than any other, and
// the collection the album already matched, zero until it has.
type appleAlbum struct {
	id          int64
	title       string
	artist      string
	collections []int64
	majority    bool
	matched     int64
}

// enrichFromApple settles the albums whose files carry Apple collection ids,
// a page of candidates at a time: it asks Apple for the page's collections,
// up to itunes.MaxLookupIDs per request and each at most once per scan, then
// settles each album in its own transaction. An album with a collection Apple
// did not answer for waits for the next scan; a tripped breaker ends the pass.
func (s *Scanner) enrichFromApple(ctx context.Context, scan *musicScanContext, report *scanReport) error {
	if !s.appleReady(scan) {
		return nil
	}
	total, err := s.countAppleAlbumCandidates(ctx, scan)
	if err != nil {
		return err
	}
	report.status.EnrichmentTotal += int(total)
	s.publish(report)
	// answers holds Apple's answer for every collection asked about this
	// scan: the collection, or nil when Apple no longer lists it.
	answers := make(map[int64]*itunes.Album)
	var after int64
	for !scan.appleBreaker.Stopped {
		rows, err := s.appleAlbumCandidates(ctx, scan, after)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		albums := make([]appleAlbum, 0, len(rows))
		queued := make(map[int64]bool)
		var unasked []int64
		for _, row := range rows {
			after = row.ID
			collections, err := s.queries.MusicAlbumAppleCollections(ctx, sql.NullInt64{Int64: row.ID, Valid: true})
			if err != nil {
				return err
			}
			album := appleAlbum{id: row.ID, title: row.Title, artist: row.Musician.String, matched: row.AppleID.Int64}
			album.majority = len(collections) == 1 || (len(collections) > 1 && collections[0].Files > collections[1].Files)
			for _, collection := range collections {
				id := collection.AppleAlbumID.Int64
				album.collections = append(album.collections, id)
				_, asked := answers[id]
				if !asked && !queued[id] {
					queued[id] = true
					unasked = append(unasked, id)
				}
			}
			albums = append(albums, album)
		}
		err = s.askAppleForCollections(ctx, scan, unasked, answers)
		if err != nil {
			return err
		}
		for _, album := range albums {
			contextErr := ctx.Err()
			if contextErr != nil {
				return contextErr
			}
			err = s.settleAppleAlbum(ctx, scan, album, answers)
			if err != nil {
				return err
			}
			report.status.EnrichmentProcessed++
			s.publish(report)
		}
	}
	s.noteAppleStop(scan, report)
	return nil
}

// askAppleForCollections records Apple's answer for each collection id. A
// failed request leaves its ids unanswered.
func (s *Scanner) askAppleForCollections(ctx context.Context, scan *musicScanContext, ids []int64, answers map[int64]*itunes.Album) error {
	for chunk := range slices.Chunk(ids, itunes.MaxLookupIDs) {
		if scan.appleBreaker.Stopped {
			return nil
		}
		albums, err := s.apple.LookupAlbums(ctx, chunk)
		contextErr := ctx.Err()
		if contextErr != nil {
			return contextErr
		}
		scan.appleBreaker.Observe(err)
		if err != nil {
			s.logger.Warn("apple music lookup failed", "collections", len(chunk), "error", err)
			continue
		}
		for _, id := range chunk {
			album, listed := albums[id]
			if listed {
				answers[id] = &album
			} else {
				answers[id] = nil
			}
		}
	}
	return nil
}

// settleAppleAlbum records Apple's answer for one album. Its collection is the
// one it already matched, else the one more of its files carry than any
// other when Apple lists it, else one its files carry that Apple lists as
// the album itself (appleFallback), as a re-bought album's new files do
// beside the old ones. Its pending tracks pair by the Apple track id each file carries,
// against every listed collection the album's files name. An album Apple
// lists no such collection for is left to the background worker's providers.
func (s *Scanner) settleAppleAlbum(ctx context.Context, scan *musicScanContext, album appleAlbum, answers map[int64]*itunes.Album) error {
	// An unmatched album listed with hints that are gone by now, deleted
	// with its tracks after the page was read, has nothing left to settle.
	if album.matched == 0 && len(album.collections) == 0 {
		return nil
	}
	countKey := musicEntityAlbum + ":" + strconv.FormatInt(album.id, 10)
	for _, id := range album.collections {
		_, answered := answers[id]
		if !answered {
			if album.matched == 0 {
				scan.countEnrichment(countKey, musicStatusFailed)
			}
			return nil
		}
	}
	var collection *itunes.Album
	if album.matched == 0 {
		for i, id := range album.collections {
			answer := answers[id]
			if answer != nil && ((i == 0 && album.majority) || appleFallback(album, answer)) {
				collection = answer
				break
			}
		}
		if collection == nil {
			return s.recordAppleNotListed(ctx, scan, album.id, album.collections, countKey)
		}
	}

	owner := album.id
	gone := false
	err := s.persistEnrichment(ctx, scan, func(qtx *database.Queries, txScan *musicScanContext) error {
		var err error
		gone, err = appleAlbumGone(ctx, qtx, album.id)
		if err != nil || gone {
			return err
		}
		if collection != nil {
			var claimErr error
			owner, claimErr = s.claimAppleAlbum(ctx, qtx, txScan, album.id, *collection)
			if claimErr != nil {
				return claimErr
			}
		}
		collections, err := qtx.MusicAlbumAppleCollections(ctx, sql.NullInt64{Int64: owner, Valid: true})
		if err != nil {
			return err
		}
		catalog := make(map[int64]itunes.Track)
		for _, id := range collections {
			answer, answered := answers[id.AppleAlbumID.Int64]
			if !answered {
				// Keep the merge, but leave tracks pending until every owner
				// collection is answered by a later candidate or scan.
				return nil
			}
			if answer != nil {
				maps.Copy(catalog, answer.Tracks)
			}
		}
		return pairAppleTracks(ctx, qtx, txScan, owner, catalog)
	})
	if err != nil || gone {
		return err
	}
	if collection != nil {
		scan.countEnrichment(musicEntityAlbum+":"+strconv.FormatInt(owner, 10), musicStatusMatched)
	}
	return nil
}

// appleFallback reports whether a listed collection that no more than as
// many files carry as any other may stand for the album: one with the
// album's title core, edition notes aside, the same single, live and
// soundtrack notes, and the album's artist. A stray purchase retagged into
// the album, a single or a song from a compilation, even one titled as the
// album, must not take the album's type, count and cover, or merge it into
// the local album holding that collection. A title with no letter or digit
// (Key reads "+" and "&" alike) or with nothing Key keeps, a blank artist,
// and Various Artists, whose compilations share titles, match nothing.
func appleFallback(album appleAlbum, collection *itunes.Album) bool {
	local, remote := musicmatch.ParseTitle(album.title), musicmatch.ParseTitle(collection.Name)
	title, artist := musicmatch.Key(local.Core), musicmatch.Key(album.artist)
	return hasLetterOrDigit(local.Core) && title != "" && !musicmatch.IsVariousArtists(album.artist) &&
		musicmatch.Key(remote.Core) == title && musicmatch.Key(collection.ArtistName) == artist &&
		remote.Single == local.Single && remote.Live == local.Live && remote.Soundtrack == local.Soundtrack
}

// hasLetterOrDigit reports whether text holds a letter or a digit.
func hasLetterOrDigit(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}

// claimAppleAlbum matches the album to an Apple collection and returns the
// album that holds it: a collection another local album already holds merges
// this album into that one, or that one into this when albumKeepingCollection
// says so.
func (s *Scanner) claimAppleAlbum(ctx context.Context, qtx *database.Queries, txScan *musicScanContext, albumID int64, collection itunes.Album) (int64, error) {
	appleID := sql.NullInt64{Int64: collection.ID, Valid: true}
	owner, err := qtx.GetAlbumByAppleID(ctx, appleID)
	missing := errors.Is(err, sql.ErrNoRows)
	if missing {
		owner = albumID
		err = qtx.SetMusicAlbumAppleID(ctx, database.SetMusicAlbumAppleIDParams{AppleID: appleID, ID: albumID})
	}
	if err != nil {
		return 0, err
	}
	if owner != albumID {
		redundant := albumID
		owner, redundant, err = albumKeepingCollection(ctx, qtx, owner, albumID, appleID)
		if err != nil {
			return 0, err
		}
		err = s.mergeMusicAlbum(ctx, qtx, txScan, redundant, owner)
		if err != nil {
			return 0, err
		}
	}
	err = saveAppleAlbum(ctx, qtx, owner, collection.Type(), collection.TrackCount)
	if err != nil {
		return 0, err
	}
	cover := collection.CoverURL()
	if cover != "" {
		_, err = qtx.UpdateAlbumCover(ctx, database.UpdateAlbumCoverParams{ID: owner, CoverSource: helpers.NullString(cover)})
		if err != nil {
			return 0, err
		}
	}
	return owner, saveAppleOutcome(ctx, qtx, txScan, musicEntityAlbum, owner, &resolvedMatch{status: musicStatusMatched})
}

// albumKeepingCollection returns the owner and the redundant album of a
// merge into the album that holds the collection. A merge deletes the
// redundant album with its title, artist and match lock, so the album the
// collection's files make takes it from a holder whose last track left (its
// files came back under another title or artist), unless only the holder's
// match is fixed; an album an admin fixed takes it from a holder whose match
// is not fixed, or that has no tracks. Otherwise the holder stays the owner.
func albumKeepingCollection(ctx context.Context, qtx *database.Queries, holder, albumID int64, appleID sql.NullInt64) (int64, int64, error) {
	lock, err := qtx.GetMusicAlbumMatchLock(ctx, albumID)
	if err != nil {
		return 0, 0, err
	}
	holderLock, err := qtx.GetMusicAlbumMatchLock(ctx, holder)
	if err != nil {
		return 0, 0, err
	}
	holderTracks, err := qtx.CountMusicAlbumTracks(ctx, sql.NullInt64{Int64: holder, Valid: true})
	if err != nil {
		return 0, 0, err
	}
	takes := !holderLock.Valid && (lock.Valid || holderTracks == 0)
	if holderLock.Valid && lock.Valid {
		takes = holderTracks == 0
	}
	if !takes {
		return holder, albumID, nil
	}
	// apple_id is unique: the holder lets go of it first.
	err = qtx.SetMusicAlbumAppleID(ctx, database.SetMusicAlbumAppleIDParams{ID: holder})
	if err != nil {
		return 0, 0, err
	}
	err = qtx.SetMusicAlbumAppleID(ctx, database.SetMusicAlbumAppleIDParams{AppleID: appleID, ID: albumID})
	if err != nil {
		return 0, 0, err
	}
	return albumID, holder, nil
}

// pairAppleTracks settles the album's tracks that have no outcome: a file
// whose Apple track id a listed collection holds is that catalog track, and
// any other file is unmatched.
func pairAppleTracks(ctx context.Context, qtx *database.Queries, txScan *musicScanContext, albumID int64, catalog map[int64]itunes.Track) error {
	rows, err := qtx.MusicAlbumTracksToPairApple(ctx, sql.NullInt64{Int64: albumID, Valid: true})
	if err != nil {
		return err
	}
	for _, row := range rows {
		match := resolvedMatch{status: musicStatusUnmatched}
		if row.AppleTrackID.Valid {
			match.reason = sql.NullString{String: musicAppleReasonNotListed, Valid: true}
		}
		track, listed := catalog[row.AppleTrackID.Int64]
		if listed {
			err = qtx.LinkMusicTrackApple(ctx, database.LinkMusicTrackAppleParams{AppleID: row.AppleTrackID, Explicit: track.Explicit, ID: row.ID})
			if err != nil {
				return err
			}
			txScan.invalidatedTracks[row.ID] = true
			txScan.tracksLinked++
			match = resolvedMatch{status: musicStatusMatched}
		}
		err = saveAppleOutcome(ctx, qtx, txScan, musicEntityTrack, row.ID, &match)
		if err != nil {
			return err
		}
	}
	return nil
}

// recordAppleNotListed records that Apple lists none of the album's
// collections; the background worker's providers look it up instead. The
// outcome's candidate names the collections asked about, so the album is
// asked about again only once its files carry another.
func (s *Scanner) recordAppleNotListed(ctx context.Context, scan *musicScanContext, albumID int64, collections []int64, countKey string) error {
	asked := make([]string, len(collections))
	for i, id := range collections {
		asked[i] = strconv.FormatInt(id, 10)
	}
	match := &resolvedMatch{
		status:    musicStatusUnmatched,
		reason:    sql.NullString{String: musicAppleReasonNotListed, Valid: true},
		candidate: helpers.NullString(strings.Join(asked, ",")),
	}
	gone := false
	err := s.persistEnrichment(ctx, scan, func(qtx *database.Queries, _ *musicScanContext) error {
		var err error
		gone, err = appleAlbumGone(ctx, qtx, albumID)
		if err != nil || gone {
			return err
		}
		return saveAppleOutcome(ctx, qtx, scan, musicEntityAlbum, albumID, match)
	})
	if err != nil || gone {
		return err
	}
	scan.countEnrichment(countKey, match.status)
	return nil
}

// appleAlbumGone reports whether the album was deleted after the pass read
// it, as an administrator can while the pass waits on Apple. Read inside the
// settle's transaction, the answer holds for that transaction's writes.
func appleAlbumGone(ctx context.Context, qtx *database.Queries, albumID int64) (bool, error) {
	_, err := qtx.GetMusicAlbumMatchLock(ctx, albumID)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	return false, err
}

// appleReady reports whether lookups may still go to Apple this scan.
func (s *Scanner) appleReady(scan *musicScanContext) bool {
	return scan.appleEnabled && !scan.appleBreaker.Stopped
}

// noteAppleStop reports the Apple breaker tripping once per scan.
func (s *Scanner) noteAppleStop(scan *musicScanContext, report *scanReport) {
	s.noteProviderStop(report, scan.appleBreaker, &scan.appleStopReported, musicProviderApple, reasonAppleStopped)
}
