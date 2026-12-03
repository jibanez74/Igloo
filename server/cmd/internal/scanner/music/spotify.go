package music

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner/musicmatch"
	spotifyapi "igloo/cmd/internal/spotify"
)

// The Spotify stages of the background worker run last, and only with
// Spotify credentials: Spotify is an optional backup for what the keyless
// providers leave out. The album stage searches Spotify for the albums Apple
// did not match and MusicBrainz, while its lookups run, found no release for, scored as MusicBrainz's results are, and
// pairs the tracks of each album it matched with Spotify's track list. The
// artist stage searches Spotify for the artists neither TheAudioDB nor
// fanart.tv has a photo for, once they have answered. A match gives the album its Spotify id and, as
// fallbacks the keyless providers' values win over, its date, type, track
// count and cover, and the artist its Spotify id and photo. Neither stage
// merges anything: a Spotify id another album or artist holds is recorded as
// unmatched, reason claimed, and the entity is left as its tags made it.

const (
	// StageSpotify and StageSpotifyArtists mirror the lookups stage enum in
	// docs/openapi.json.
	StageSpotify        LookupStage = "spotify"
	StageSpotifyArtists LookupStage = "spotify-artists"

	// The reasons of a Spotify outcome: why it did not match. A claimed
	// outcome keeps the Spotify id another album or artist held as its
	// candidate, and is looked up again once no one holds it.
	spotifyReasonNoMatch = "no_match"
	spotifyReasonClaimed = "claimed"
	// musicSpotifyReasonTracksDisagree records an album match the stage
	// dropped because the album's tracks contradicted it.
	musicSpotifyReasonTracksDisagree = "tracks_disagree"
	// albumCheckMinTracks is the fewest local tracks an album needs before its
	// tracks may contradict its match; one or two files say too little.
	albumCheckMinTracks = 3
)

// SpotifyService is the part of the Spotify client the worker uses: album
// searches, by field and by plain text, an album with its track list by id,
// and an artist search and lookup by id.
type SpotifyService interface {
	SearchAlbumsByArtist(ctx context.Context, title, artist string) ([]spotifyapi.SimpleAlbum, error)
	SearchAlbums(ctx context.Context, query string) ([]spotifyapi.SimpleAlbum, error)
	GetAlbum(ctx context.Context, id spotifyapi.ID) (*spotifyapi.FullAlbum, error)
	SearchArtistByName(ctx context.Context, name string) (*spotifyapi.FullArtist, error)
	GetArtist(ctx context.Context, id spotifyapi.ID) (*spotifyapi.FullArtist, error)
}

// spotifyService is the client for the credentials settings holds, nil
// without both of them.
func (s *Scanner) spotifyService(settings LookupSettings) SpotifyService {
	if s.spotify == nil || settings.SpotifyClientID == "" || settings.SpotifyClientSecret == "" {
		return nil
	}
	return s.spotify(settings.SpotifyClientID, settings.SpotifyClientSecret)
}

// spotifyDue reports an entity whose Spotify lookup is due: one with no
// outcome, or a failed one whose wait has passed. A settled outcome stays.
func spotifyDue(status sql.NullString, retryAfter sql.NullInt64, now time.Time) bool {
	switch {
	case !status.Valid:
		return true
	case status.String == musicStatusFailed:
		return !retryAfter.Valid || !now.Before(time.Unix(retryAfter.Int64, 0))
	}
	return false
}

// needsSpotifyAlbum reports an album the album stage may read: a matched
// one with tracks to pair, else one with tracks that neither Apple nor
// MusicBrainz matched whose lookup is due, or whose claimed id its holder may
// have released (albumHoldingSpotifyID checks). An album Apple matched is
// Apple's, a Spotify match it had before included: Spotify neither pairs its
// tracks nor drops the match. An album its last track left is no one's. An
// album whose match an admin fixed is never searched for: one fixed on Spotify
// still pairs its tracks, Apple's or not.
func needsSpotifyAlbum(row database.GetMusicAlbumSpotifyLookupRow, now time.Time) bool {
	switch {
	case row.TrackCount == 0, row.MatchLocked.String == musicProviderMusicBrainz:
		return false
	case row.MatchLocked.String == musicProviderSpotify:
		return row.SpotifyID.Valid && row.TracksPending
	case row.AppleID.Valid:
		return false
	case row.SpotifyID.Valid:
		return row.TracksPending
	case row.MbStatus.String == musicStatusMatched || row.MatchedReleaseID.Valid:
		return false
	}
	return spotifyDue(row.SpotifyStatus, row.SpotifyRetryAfter, now) || spotifyClaimed(row.SpotifyStatus, row.SpotifyReason)
}

// claimedOutcome is the outcome of an entity another one holds the Spotify id
// of: unmatched, reason claimed, with the id as its candidate.
func claimedOutcome(spotifyID string) *resolvedMatch {
	return &resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(spotifyReasonClaimed), candidate: helpers.NullString(spotifyID)}
}

// spotifyClaimed reports a claimed outcome.
func spotifyClaimed(status, reason sql.NullString) bool {
	return status.String == musicStatusUnmatched && reason.String == spotifyReasonClaimed
}

// albumHoldingSpotifyID returns the album with the Spotify id, 0 for none,
// and whether it holds the id: an album its last track left does not.
func albumHoldingSpotifyID(ctx context.Context, q *database.Queries, id sql.NullString) (int64, bool, error) {
	album, err := q.GetAlbumBySpotifyID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	tracks, err := q.CountMusicAlbumTracks(ctx, sql.NullInt64{Int64: album.ID, Valid: true})
	return album.ID, tracks > 0, err
}

// musicianHoldingSpotifyID is albumHoldingSpotifyID for artists: an artist no
// track credits does not hold its id.
func musicianHoldingSpotifyID(ctx context.Context, q *database.Queries, id sql.NullString) (int64, bool, error) {
	musician, err := q.GetMusicianBySpotifyID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	credited, err := q.MusicianIsCredited(ctx, musician.ID)
	return musician.ID, credited, err
}

// musicBrainzFoundNone reports an album MusicBrainz found no release for, by
// the tag ids it has now: one MusicBrainz has yet to answer for, as one it
// kept refusing, or whose tags came to name another id since its answer,
// waits for that answer before Spotify is asked.
func (s *Scanner) musicBrainzFoundNone(ctx context.Context, albumID int64, now time.Time) (bool, error) {
	row, err := s.queries.GetMusicAlbumMusicBrainzLookup(ctx, albumID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return row.Status.String == musicStatusUnmatched && !needsMusicBrainz(row, now), nil
}

// spotifyAlbumFound is what one album's lookup found: the album with its
// track list, nil for none, why none, and the best candidate's name and score.
type spotifyAlbumFound struct {
	album     *spotifyapi.FullAlbum
	score     int
	candidate string
	// gone marks a matched album Spotify no longer lists: its pending tracks
	// pair with an empty track list.
	gone bool
}

// spotifyAlbumStage looks up the albums in ids that need it.
func (s *Scanner) spotifyAlbumStage(ctx context.Context, ids []int64) error {
	settings := s.lookupSettings()
	service := s.spotifyService(settings)
	if service == nil {
		return nil
	}
	now := s.now()
	// While MusicBrainz lookups run, an album waits for MusicBrainz's answer.
	musicBrainzOn := settings.Enabled && s.musicBrainz != nil
	var albums []database.GetMusicAlbumSpotifyLookupRow
	for _, id := range ids {
		row, err := s.queries.GetMusicAlbumSpotifyLookup(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if !needsSpotifyAlbum(row, now) {
			continue
		}
		if spotifyClaimed(row.SpotifyStatus, row.SpotifyReason) {
			_, held, err := albumHoldingSpotifyID(ctx, s.queries, row.SpotifyCandidate)
			if err != nil {
				return err
			}
			if held {
				continue
			}
		}
		if musicBrainzOn && !row.SpotifyID.Valid {
			foundNone, err := s.musicBrainzFoundNone(ctx, id, now)
			if err != nil {
				return err
			}
			if !foundNone {
				continue
			}
		}
		albums = append(albums, row)
	}
	runID := now.UnixMilli()
	return runLookupStage(ctx, s, lookupStage[database.GetMusicAlbumSpotifyLookupRow, spotifyAlbumFound]{
		name: StageSpotify, label: "Spotify album", settings: settings, items: albums, art: true,
		classify: spotifyapi.ProviderFailure,
		id:       func(row database.GetMusicAlbumSpotifyLookupRow) int64 { return row.ID },
		albums: func(_ context.Context, rows []database.GetMusicAlbumSpotifyLookupRow) ([]int64, error) {
			return rowIDs(rows, func(row database.GetMusicAlbumSpotifyLookupRow) int64 { return row.ID }), nil
		},
		look: func(ctx context.Context, row database.GetMusicAlbumSpotifyLookupRow) (spotifyAlbumFound, error) {
			return lookUpSpotifyAlbum(ctx, service, row)
		},
		save: func(ctx context.Context, row database.GetMusicAlbumSpotifyLookupRow, found spotifyAlbumFound, lookupErr error) (string, bool, error) {
			// Read when the save runs: the track query judged each wait at
			// its own time, later than the stage's start.
			return s.saveSpotifyAlbum(ctx, runID, s.now(), row, found, lookupErr)
		},
	})
}

// lookUpSpotifyAlbum fetches a matched album's track list by its id, and
// searches for any other album: by its title's core and album artist, then,
// when that finds nothing that agrees, by the title alone, as the MusicBrainz
// stage searches, and last by plain text.
func lookUpSpotifyAlbum(ctx context.Context, service SpotifyService, row database.GetMusicAlbumSpotifyLookupRow) (spotifyAlbumFound, error) {
	if row.SpotifyID.Valid {
		album, err := service.GetAlbum(ctx, spotifyapi.ID(row.SpotifyID.String))
		if spotifyNotFound(err) {
			return spotifyAlbumFound{gone: true}, nil
		}
		return spotifyAlbumFound{album: album}, err
	}
	// The tags' count, never fewer than the files: a disc missing its totals
	// still counts its tracks.
	local := musicmatch.Album{Title: row.Title, Artist: row.Musician.String, Tracks: int(max(row.TrackCount, row.TagTotalTracks)), Year: int(row.Year.Int64)}
	core := musicmatch.ParseTitle(local.Title).Core
	// A title that is all notes, as "[+ Digital Booklet]" is, names nothing
	// to search for.
	if musicmatch.Key(core) == "" {
		return spotifyAlbumFound{}, nil
	}
	// The field searches, by artist and then by title alone, and last a
	// plain-text one, which finds titles the album field misses (spelled
	// with other apostrophes or punctuation).
	various := musicmatch.IsVariousArtists(local.Artist)
	searches := []func() ([]spotifyapi.SimpleAlbum, error){
		func() ([]spotifyapi.SimpleAlbum, error) { return service.SearchAlbumsByArtist(ctx, core, local.Artist) },
		func() ([]spotifyapi.SimpleAlbum, error) { return service.SearchAlbumsByArtist(ctx, core, "") },
		func() ([]spotifyapi.SimpleAlbum, error) {
			return service.SearchAlbums(ctx, strings.TrimSpace(core+" "+local.Artist))
		},
	}
	if various {
		searches = searches[1:]
		searches[1] = func() ([]spotifyapi.SimpleAlbum, error) { return service.SearchAlbums(ctx, core) }
	}
	var found []spotifyapi.SimpleAlbum
	var best musicmatch.Candidate
	var score int
	ok := false
	for _, search := range searches {
		albums, err := search()
		if err != nil {
			return spotifyAlbumFound{}, err
		}
		found = albums
		best, score, ok = musicmatch.Best(local, spotifyCandidates(albums, local.Artist))
		if ok {
			break
		}
	}
	if !ok {
		return spotifyAlbumFound{}, nil
	}
	album, err := service.GetAlbum(ctx, spotifyapi.ID(best.ID))
	// A result Spotify's search still lists but its catalog no longer has is
	// no match.
	if spotifyNotFound(err) {
		return spotifyAlbumFound{}, nil
	}
	if err != nil {
		return spotifyAlbumFound{}, err
	}
	for _, result := range found {
		if result.ID.String() == best.ID {
			return spotifyAlbumFound{album: album, score: score, candidate: result.Name}, nil
		}
	}
	return spotifyAlbumFound{album: album, score: score, candidate: album.Name}, nil
}

// joinedCredits joins names as "A & B", "A, B" or "A, B & C", whichever
// reads as local; "A & B" when none does.
func joinedCredits(names []string, local string) string {
	joins := []string{strings.Join(names, " & "), strings.Join(names, ", ")}
	if len(names) > 2 {
		last := len(names) - 1
		joins = append(joins, strings.Join(names[:last], ", ")+" & "+names[last])
	}
	key := musicmatch.Key(local)
	for _, join := range joins {
		if musicmatch.Key(join) == key {
			return join
		}
	}
	return joins[0]
}

// releaseYearOf is the album's release year, 0 when Spotify gives none.
func releaseYearOf(album spotifyapi.SimpleAlbum) int {
	date := album.ReleaseDateTime()
	if date.IsZero() {
		return 0
	}
	return date.Year()
}

// spotifyCandidates maps search results onto the scorer's candidates, in
// Spotify's order of relevance. A candidate's artist is its credits joined
// the way the local album artist joins them, as tags write several names.
func spotifyCandidates(albums []spotifyapi.SimpleAlbum, localArtist string) []musicmatch.Candidate {
	out := make([]musicmatch.Candidate, 0, len(albums))
	for i, album := range albums {
		names := make([]string, 0, len(album.Artists))
		for _, artist := range album.Artists {
			names = append(names, artist.Name)
		}
		candidate := musicmatch.Candidate{
			ID:        album.ID.String(),
			Title:     album.Name,
			Artist:    joinedCredits(names, localArtist),
			Tracks:    int(album.TotalTracks),
			Year:      releaseYearOf(album),
			Official:  true,
			Type:      album.AlbumType,
			Relevance: len(albums) - i,
		}
		if album.AlbumType == "compilation" {
			candidate.Type, candidate.SecondaryTypes = "album", []string{"compilation"}
		}
		// Spotify has no secondary types: its title says live or soundtrack.
		title := musicmatch.ParseTitle(album.Name)
		if title.Live {
			candidate.SecondaryTypes = append(candidate.SecondaryTypes, "live")
		}
		if title.Soundtrack {
			candidate.SecondaryTypes = append(candidate.SecondaryTypes, "soundtrack")
		}
		out = append(out, candidate)
	}
	return out
}

// saveSpotifyAlbum settles what one album's lookup found: a new match unless
// another album holds it or the album's tracks contradict it, the pairing of
// the album's pending tracks, or the miss. The tracks are paired before the
// transaction, which holds the one database connection, and paired again
// inside it only when they changed meanwhile. It writes nothing, and counts
// as skipped, for an album deleted since it was read, or whose match was
// fixed or reset meanwhile. A match an admin fixed is never dropped.
func (s *Scanner) saveSpotifyAlbum(ctx context.Context, runID int64, now time.Time, row database.GetMusicAlbumSpotifyLookupRow, found spotifyAlbumFound, lookupErr error) (string, bool, error) {
	var tracks []spotifyapi.SimpleTrack
	if found.album != nil {
		tracks = found.album.Tracks
	}
	pairs := lookupErr == nil && (row.SpotifyID.Valid || found.album != nil)
	var rows []database.MusicAlbumTracksToLinkRow
	var pairing albumTrackPairing
	if pairs {
		var err error
		rows, err = s.queries.MusicAlbumTracksToLink(ctx, sql.NullInt64{Int64: row.ID, Valid: true})
		if err != nil {
			return "", false, err
		}
		pairing = pairAlbumTracks(rows, tracks, found.gone, now)
	}
	status, changed := lookupSkipped, false
	var invalidated []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		album, err := q.GetMusicAlbumSpotifyLookup(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Besides this stage only Fix match sets the id. A fix can run beside
		// the stage or a scan, so the album as the stage read it must still
		// be the album as it is.
		if album.SpotifyID != row.SpotifyID || album.MatchLocked != row.MatchLocked {
			return nil
		}
		status = musicStatusFailed
		matched := row.SpotifyID.Valid
		if lookupErr != nil {
			// A matched album's pending tracks wait for a later pass, held
			// back as any failed lookup is from its second failure on.
			if matched {
				return failPendingTracks(ctx, q, runID, row.ID, now)
			}
			return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, &resolvedMatch{status: musicStatusFailed})
		}
		if !matched && found.album == nil {
			status = musicStatusUnmatched
			return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, &resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(spotifyReasonNoMatch)})
		}
		match := &resolvedMatch{status: musicStatusMatched, candidate: helpers.NullString(found.candidate), score: sql.NullInt64{Int64: int64(found.score), Valid: !matched}}
		var holder int64
		if !matched {
			var held bool
			holder, held, err = albumHoldingSpotifyID(ctx, q, sql.NullString{String: found.album.ID.String(), Valid: true})
			if err != nil {
				return err
			}
			if held && holder != row.ID {
				status = musicStatusUnmatched
				return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, claimedOutcome(found.album.ID.String()))
			}
		}
		current, err := q.MusicAlbumTracksToLink(ctx, sql.NullInt64{Int64: row.ID, Valid: true})
		if err != nil {
			return err
		}
		if !sameTracksToLink(rows, current) {
			rows, pairing = current, pairAlbumTracks(current, tracks, found.gone, now)
		}
		// A list Spotify no longer has says nothing against the match: the
		// pending tracks settle as unmatched and the tracks it paired stay.
		if pairing.contradicted && !found.gone && !row.MatchLocked.Valid {
			status, changed = musicStatusUnmatched, matched
			if !matched {
				match.status, match.reason = musicStatusUnmatched, helpers.NullString(musicSpotifyReasonTracksDisagree)
				return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, match)
			}
			for _, track := range rows {
				invalidated = append(invalidated, track.ID)
			}
			return dropSpotifyAlbumMatch(ctx, q, runID, row.ID)
		}
		status = musicStatusMatched
		if !matched {
			changed = true
			// An album its last track left lets go of the id it still holds,
			// and waits for it as a claimed album does, should its tracks
			// come back.
			if holder != 0 && holder != row.ID {
				err = relinquishSpotifyAlbum(ctx, q, runID, holder, found.album.ID.String())
				if err != nil {
					return err
				}
			}
			err = saveSpotifyAlbumMatch(ctx, q, runID, row.ID, found.album, match)
			if err != nil {
				return err
			}
		} else if found.album != nil {
			// A refreshed list brings the match's values as Spotify has them
			// now; the outcome stays the one the match recorded.
			changed = true
			err = saveSpotifyAlbumValues(ctx, q, row.ID, found.album)
			if err != nil {
				return err
			}
		}
		// A refresh forgot the match's outcome: the list fetched again
		// records it, the fix's for a fixed match, and a list Spotify no
		// longer has keeps the match as unmatched, and counts it so. A list
		// Spotify has again replaces that miss; any other outcome stays the
		// one the match recorded.
		missed := row.SpotifyStatus.String == musicStatusUnmatched && row.SpotifyReason.String == spotifyReasonNoMatch
		if matched && (!row.SpotifyStatus.Valid || (missed && found.album != nil)) {
			outcome := &resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(spotifyReasonNoMatch)}
			if found.album != nil {
				outcome = &resolvedMatch{status: musicStatusMatched, candidate: helpers.NullString(found.album.Name)}
				if row.MatchLocked.String == musicProviderSpotify {
					outcome = manualMatch(found.album.Name)
				}
			}
			status = outcome.status
			err = saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, outcome)
			if err != nil {
				return err
			}
		}
		linked, err := linkSpotifyTracks(ctx, q, runID, pairing)
		invalidated = append(invalidated, linked...)
		changed = changed || len(linked) > 0
		return err
	}, func() {
		for _, id := range invalidated {
			s.invalidateCommittedTrack(id)
		}
	})
	return status, changed, err
}

// sameTracksToLink reports whether two reads of an album's tracks to pair
// agree on every track, its pairing and its outcome.
func sameTracksToLink(a, b []database.MusicAlbumTracksToLinkRow) bool {
	return slices.Equal(a, b)
}

// saveSpotifyAlbumMatch gives the album its Spotify match: the id, and the
// date, type, track count and cover the keyless providers' values win over.
func saveSpotifyAlbumMatch(ctx context.Context, q *database.Queries, runID, albumID int64, album *spotifyapi.FullAlbum, match *resolvedMatch) error {
	err := q.SetMusicAlbumSpotifyID(ctx, database.SetMusicAlbumSpotifyIDParams{SpotifyID: sql.NullString{String: album.ID.String(), Valid: true}, ID: albumID})
	if err != nil {
		return err
	}
	err = saveSpotifyAlbumValues(ctx, q, albumID, album)
	if err != nil {
		return err
	}
	return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, albumID, match)
}

// saveSpotifyAlbumValues stores the date, type, track count and cover a
// Spotify album gives as the album's fallbacks, and runs the rules that
// read them.
func saveSpotifyAlbumValues(ctx context.Context, q *database.Queries, albumID int64, album *spotifyapi.FullAlbum) error {
	params := database.SaveMusicAlbumSpotifyParams{AlbumID: albumID, AlbumType: albumTypeValue(album.AlbumType), Cover: helpers.NullString(firstImageURL(album.Images))}
	date := album.ReleaseDateTime()
	if !date.IsZero() {
		params.ReleaseDate = helpers.NullString(date.Format(time.DateOnly))
	}
	if album.TotalTracks > 0 {
		params.TotalTracks = helpers.NullInt64(int64(album.TotalTracks))
	}
	err := q.SaveMusicAlbumSpotify(ctx, params)
	if err != nil {
		return err
	}
	return applySpotifyAlbumValues(ctx, q, albumID)
}

// releaseSpotifyAlbum takes an album's Spotify match away, with the values it
// gave, for another album to take.
func releaseSpotifyAlbum(ctx context.Context, q *database.Queries, albumID int64) error {
	for _, clear := range []func(context.Context, int64) error{q.ClearMusicAlbumSpotify, q.ClearMusicAlbumSpotifyFallback} {
		err := clear(ctx, albumID)
		if err != nil {
			return err
		}
	}
	return applySpotifyAlbumValues(ctx, q, albumID)
}

// relinquishSpotifyAlbum has an album its last track left let go of the
// Spotify id another album takes: of the id, the values it gave and a match
// fixed on it. It then waits for the id as a claimed album does, should its
// tracks come back.
func relinquishSpotifyAlbum(ctx context.Context, q *database.Queries, runID, albumID int64, spotifyID string) error {
	err := q.ReleaseMusicAlbumSpotifyLock(ctx, albumID)
	if err != nil {
		return err
	}
	err = releaseSpotifyAlbum(ctx, q, albumID)
	if err != nil {
		return err
	}
	return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, albumID, claimedOutcome(spotifyID))
}

// relinquishSpotifyArtist is relinquishSpotifyAlbum for an artist no track
// credits.
func relinquishSpotifyArtist(ctx context.Context, q *database.Queries, runID, musicianID int64, spotifyID string) error {
	err := q.ReleaseMusicianSpotifyLock(ctx, musicianID)
	if err != nil {
		return err
	}
	err = releaseSpotifyArtist(ctx, q, musicianID)
	if err != nil {
		return err
	}
	return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, musicianID, claimedOutcome(spotifyID))
}

// applySpotifyAlbumValues runs every rule that reads the album's Spotify
// values again, after they were saved or cleared.
func applySpotifyAlbumValues(ctx context.Context, q *database.Queries, albumID int64) error {
	err := reconcileAlbum(ctx, q, albumID)
	if err != nil {
		return err
	}
	err = q.ReconcileMusicAlbumProviderTotal(ctx, albumID)
	if err != nil {
		return err
	}
	err = q.ApplyMusicAlbumArtCover(ctx, albumID)
	if err != nil {
		return err
	}
	return q.SetMusicAlbumArtCover(ctx, albumID)
}

// failPendingTracks records a failed outcome for each track of the album
// waiting to be paired, so their album is fetched again on the failure
// backoff rather than on every pass.
func failPendingTracks(ctx context.Context, q *database.Queries, runID, albumID int64, now time.Time) error {
	rows, err := q.MusicAlbumTracksToLink(ctx, sql.NullInt64{Int64: albumID, Valid: true})
	if err != nil {
		return err
	}
	for _, row := range rows {
		if !spotifyDue(row.Status, row.RetryAfter, now) {
			continue
		}
		err = saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityTrack, row.ID, &resolvedMatch{status: musicStatusFailed})
		if err != nil {
			return err
		}
	}
	return nil
}

// albumTrackPairing is how an album's tracks pair with its Spotify track
// list: each pending track with its pairing, in order.
type albumTrackPairing struct {
	pending      []database.MusicAlbumTracksToLinkRow
	pairings     []spotifyapi.TrackPairing
	contradicted bool
	// gone is a list Spotify no longer has, which unpairs no track.
	gone bool
}

// pairAlbumTracks pairs the album's pending tracks with tracks in one pass,
// so each Spotify track goes to one file: those without a Spotify outcome or
// with a failed one, and a paired one whose Spotify track the list no longer
// has. Any other paired track holds its Spotify track. The wait of a failed
// track holds back only the fetch: with a list in hand it pairs like any
// other, while a 404 (gone) leaves it waiting, and the pairings Spotify gave
// stay. With a list in hand, a track an earlier list left unpaired pairs
// again too, so every track but one still waiting after a 404 judges the
// match by the list as it is now.
func pairAlbumTracks(rows []database.MusicAlbumTracksToLinkRow, tracks []spotifyapi.SimpleTrack, gone bool, now time.Time) albumTrackPairing {
	result := albumTrackPairing{gone: gone}
	var queries []spotifyapi.TrackQuery
	var held []spotifyapi.HeldTrack
	listed := make(map[spotifyapi.ID]bool, len(tracks))
	for _, track := range tracks {
		listed[track.ID] = true
	}
	local := 0
	for _, row := range rows {
		query := spotifyapi.TrackQuery{Title: row.Title, Disc: int(row.Disc), Number: int(row.TrackIndex), DurationMs: row.Duration}
		unlisted := !gone && row.SpotifyID.Valid && !listed[spotifyapi.ID(row.SpotifyID.String)]
		// A track an earlier list left unpaired tries this one: the list may
		// have changed, and the match is judged on what it pairs now.
		unjudged := !gone && row.Status.String == musicStatusUnmatched
		switch {
		case gone && row.Status.String == musicStatusFailed && !spotifyDue(row.Status, row.RetryAfter, now):
			continue
		case !row.Status.Valid || row.Status.String == musicStatusFailed || unlisted || unjudged:
			result.pending = append(result.pending, row)
			queries = append(queries, query)
		case row.SpotifyID.Valid:
			held = append(held, spotifyapi.HeldTrack{TrackQuery: query, ID: spotifyapi.ID(row.SpotifyID.String)})
		}
		local++
	}
	result.pairings = spotifyapi.MatchAlbumTracks(queries, held, tracks)
	result.contradicted = albumContradicted(local, held, result.pairings, tracks)
	return result
}

// linkSpotifyTracks saves each pending track's pairing and outcome, and
// returns the tracks whose pairing it changed.
func linkSpotifyTracks(ctx context.Context, q *database.Queries, runID int64, pairing albumTrackPairing) ([]int64, error) {
	var linked []int64
	for i, row := range pairing.pending {
		paired := pairing.pairings[i]
		match := resolvedMatch{status: musicStatusMatched}
		if paired.Track == nil {
			match = resolvedSpotifyMatchFromInfo(paired.Info)
			// A paired track a refresh made pending keeps its pairing when
			// Spotify no longer lists the album.
			if pairing.gone && row.SpotifyID.Valid {
				match = resolvedMatch{status: musicStatusMatched}
			} else if row.SpotifyID.Valid {
				// A pairing the list no longer has goes.
				err := q.ClearMusicTrackSpotify(ctx, row.ID)
				if err != nil {
					return linked, err
				}
				linked = append(linked, row.ID)
			}
		} else {
			err := q.LinkMusicTrackSpotify(ctx, database.LinkMusicTrackSpotifyParams{SpotifyID: sql.NullString{String: paired.Track.ID.String(), Valid: true}, Explicit: paired.Track.Explicit, ID: row.ID})
			if err != nil {
				return linked, err
			}
			linked = append(linked, row.ID)
		}
		err := saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityTrack, row.ID, &match)
		if err != nil {
			return linked, err
		}
	}
	return linked, nil
}

// albumContradicted reports an album match its tracks disagree with: fewer
// than half of at least albumCheckMinTracks local tracks pair, and the album
// is not a bigger local edition holding every Spotify track. A Spotify release
// shorter than albumCheckMinTracks is a single, not an edition of the album.
func albumContradicted(local int, held []spotifyapi.HeldTrack, pairings []spotifyapi.TrackPairing, tracks []spotifyapi.SimpleTrack) bool {
	// A held track counts only while the list still has it: one Spotify
	// dropped or renumbered pairs with nothing now.
	listed := make(map[spotifyapi.ID]bool, len(tracks))
	for _, track := range tracks {
		listed[track.ID] = true
	}
	paired := 0
	taken := make(map[spotifyapi.ID]bool, len(held)+len(pairings))
	for _, holder := range held {
		if listed[holder.ID] {
			paired++
			taken[holder.ID] = true
		}
	}
	for _, pairing := range pairings {
		if pairing.Track != nil {
			paired++
			taken[pairing.Track.ID] = true
		}
	}
	if local < albumCheckMinTracks || paired*2 >= local {
		return false
	}
	if len(tracks) < albumCheckMinTracks {
		return true
	}
	for _, track := range tracks {
		if !taken[track.ID] {
			return true
		}
	}
	return false
}

// dropSpotifyAlbumMatch undoes an album match its tracks contradicted: what
// the match stored on the album and its tracks goes, and the album is
// recorded as unmatched for good.
func dropSpotifyAlbumMatch(ctx context.Context, q *database.Queries, runID, albumID int64) error {
	tracksAlbum := sql.NullInt64{Int64: albumID, Valid: true}
	for _, clear := range []func(context.Context, sql.NullInt64) error{q.ClearMusicAlbumTrackLinks, q.DeleteMusicAlbumTrackMatches} {
		err := clear(ctx, tracksAlbum)
		if err != nil {
			return err
		}
	}
	err := releaseSpotifyAlbum(ctx, q, albumID)
	if err != nil {
		return err
	}
	return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, albumID, &resolvedMatch{
		status: musicStatusUnmatched,
		reason: helpers.NullString(musicSpotifyReasonTracksDisagree),
	})
}

// needsSpotifyArtist reports an artist the artist stage may read: one a
// track credits, without a Spotify match or a photo from TheAudioDB or
// fanart.tv, whose lookup is due or whose claimed id its holder may have
// released (musicianHoldingSpotifyID checks). While the keyless lookups run
// (keylessOn), an artist also waits for their answer: TheAudioDB's for the
// MusicBrainz id it has, then fanart.tv's when its key is set (fanartOn),
// else MusicBrainz's search finding no artist of its name. An artist that
// holds a Spotify id is fetched again by it once its outcome is gone, as a
// refresh leaves it, or once a failed fetch's retry time has passed; one
// whose match an admin fixed on MusicBrainz is never searched for. Various
// Artists is never searched for either, but one an admin fixed on Spotify
// holds its id and is fetched again by it like any other.
func needsSpotifyArtist(row database.GetMusicianLookupRow, keylessOn, fanartOn bool, now time.Time) bool {
	if !row.Credited || row.MatchLocked.String == musicProviderMusicBrainz {
		return false
	}
	if row.SpotifyID.Valid {
		return spotifyDue(row.SpotifyStatus, row.SpotifyRetryAfter, now)
	}
	if musicmatch.IsVariousArtists(row.Name) {
		return false
	}
	if firstValid(row.AudiodbThumb, row.FanarttvThumb).Valid {
		return false
	}
	if keylessOn {
		var answered bool
		if row.MusicbrainzID.Valid {
			id := row.MusicbrainzID.String
			answered = spotifySettled(row.AudiodbStatus) && row.AudiodbCandidate.String == id
			if fanartOn {
				answered = answered && spotifySettled(row.FanarttvStatus) && row.FanarttvCandidate.String == id
			}
		} else {
			answered = row.MbStatus.String == musicStatusUnmatched && row.MbCandidate.String == row.Name
		}
		if !answered {
			return false
		}
	}
	return spotifyDue(row.SpotifyStatus, row.SpotifyRetryAfter, now) || spotifyClaimed(row.SpotifyStatus, row.SpotifyReason)
}

// spotifySettled reports a settled outcome, matched or unmatched.
func spotifySettled(status sql.NullString) bool {
	return status.String == musicStatusMatched || status.String == musicStatusUnmatched
}

// spotifyArtistFound is what one artist's search found: the artist, or why
// none.
type spotifyArtistFound struct {
	artist *spotifyapi.FullArtist
	miss   *resolvedMatch
}

// spotifyArtistStage looks up the artists in ids that need it.
func (s *Scanner) spotifyArtistStage(ctx context.Context, ids []int64) error {
	settings := s.lookupSettings()
	service := s.spotifyService(settings)
	if service == nil {
		return nil
	}
	now := s.now()
	keylessOn := settings.Enabled && s.musicBrainz != nil && s.audioDB != nil
	fanartOn := settings.FanartKey != "" && s.fanart != nil
	var claimErr error
	rows, err := s.readMusicians(ctx, ids, func(row database.GetMusicianLookupRow) bool {
		if !needsSpotifyArtist(row, keylessOn, fanartOn, now) {
			return false
		}
		if !spotifyClaimed(row.SpotifyStatus, row.SpotifyReason) || claimErr != nil {
			return claimErr == nil
		}
		_, held, err := musicianHoldingSpotifyID(ctx, s.queries, row.SpotifyCandidate)
		claimErr = err
		return !held
	})
	if err == nil {
		err = claimErr
	}
	if err != nil {
		return err
	}
	runID := now.UnixMilli()
	return runLookupStage(ctx, s, lookupStage[database.GetMusicianLookupRow, spotifyArtistFound]{
		name: StageSpotifyArtists, label: "Spotify artist", settings: settings, items: rows, art: true,
		classify: spotifyapi.ProviderFailure,
		id:       musicianRowID, albums: s.musicianAlbums,
		look: func(ctx context.Context, row database.GetMusicianLookupRow) (spotifyArtistFound, error) {
			if row.SpotifyID.Valid {
				artist, err := service.GetArtist(ctx, spotifyapi.ID(row.SpotifyID.String))
				if spotifyNotFound(err) {
					return spotifyArtistFound{miss: &resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(spotifyReasonNoMatch)}}, nil
				}
				return spotifyArtistFound{artist: artist}, err
			}
			artist, err := service.SearchArtistByName(ctx, row.Name)
			if err == nil {
				return spotifyArtistFound{artist: artist}, nil
			}
			miss := resolvedSpotifyMatchFromError(err)
			if miss.status == musicStatusUnmatched {
				return spotifyArtistFound{miss: &miss}, nil
			}
			return spotifyArtistFound{}, err
		},
		save: func(ctx context.Context, row database.GetMusicianLookupRow, found spotifyArtistFound, lookupErr error) (string, bool, error) {
			return s.saveSpotifyArtist(ctx, runID, row, found, lookupErr)
		},
	})
}

// saveSpotifyArtist stores the artist a search found, or the one an artist's
// Spotify id named, and the outcome. It writes nothing for an artist deleted
// since it was read, or whose match was fixed or reset meanwhile. An artist
// Spotify no longer lists keeps the photo it gave.
func (s *Scanner) saveSpotifyArtist(ctx context.Context, runID int64, row database.GetMusicianLookupRow, found spotifyArtistFound, lookupErr error) (string, bool, error) {
	match := &resolvedMatch{status: musicStatusFailed}
	switch {
	case lookupErr != nil:
	case found.miss != nil:
		match = found.miss
	case found.artist != nil:
		match = &resolvedMatch{status: musicStatusMatched, candidate: helpers.NullString(found.artist.Name)}
		// A fixed match fetched again stays the admin's.
		if row.MatchLocked.String == musicProviderSpotify {
			match.reason = helpers.NullString(musicReasonManual)
		}
	}
	changed, skipped := false, false
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicianLookup(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			skipped = true
			return nil
		}
		if err != nil {
			return err
		}
		// An artist that lost its last credit during the search, as a
		// deleted album takes them, is not looked up.
		if !current.Credited || current.SpotifyID != row.SpotifyID || current.MatchLocked != row.MatchLocked {
			skipped = true
			return nil
		}
		if match.status == musicStatusMatched && row.SpotifyID.Valid {
			err = q.SaveMusicianSpotify(ctx, database.SaveMusicianSpotifyParams{MusicianID: row.ID, Thumb: helpers.NullString(firstImageURL(found.artist.Images))})
			if err != nil {
				return err
			}
			err = q.ApplyMusicianArt(ctx, row.ID)
			if err != nil {
				return err
			}
			saved, err := q.GetMusicianLookup(ctx, row.ID)
			if err != nil {
				return err
			}
			changed = saved.ThumbSource != current.ThumbSource
		} else if match.status == musicStatusMatched {
			id := sql.NullString{String: found.artist.ID.String(), Valid: true}
			holder, held, err := musicianHoldingSpotifyID(ctx, q, id)
			if err != nil {
				return err
			}
			// An artist no track credits lets go of the id, and of its
			// photo, and waits for it as a claimed artist does.
			if holder != 0 && holder != row.ID && !held {
				changed = true
				err = relinquishSpotifyArtist(ctx, q, runID, holder, id.String)
				if err != nil {
					return err
				}
			}
			if held && holder != row.ID {
				match.status, match.reason = musicStatusUnmatched, helpers.NullString(spotifyReasonClaimed)
				match.candidate = id
				return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, row.ID, match)
			}
			err = q.SetMusicArtistSpotifyID(ctx, database.SetMusicArtistSpotifyIDParams{SpotifyID: id, ID: row.ID})
			if err != nil {
				return err
			}
			err = q.SaveMusicianSpotify(ctx, database.SaveMusicianSpotifyParams{MusicianID: row.ID, Thumb: helpers.NullString(firstImageURL(found.artist.Images))})
			if err != nil {
				return err
			}
			err = q.ApplyMusicianArt(ctx, row.ID)
			if err != nil {
				return err
			}
			saved, err := q.GetMusicianLookup(ctx, row.ID)
			if err != nil {
				return err
			}
			changed = saved.SpotifyID != current.SpotifyID || saved.ThumbSource != current.ThumbSource
		}
		return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, row.ID, match)
	}, nil)
	if skipped {
		return lookupSkipped, false, err
	}
	return match.status, changed, err
}

// releaseSpotifyArtist takes an artist's Spotify match away, with the photo
// it gave, for another artist to take.
func releaseSpotifyArtist(ctx context.Context, q *database.Queries, musicianID int64) error {
	err := q.ClearMusicArtistSpotify(ctx, musicianID)
	if err != nil {
		return err
	}
	err = q.SaveMusicianSpotify(ctx, database.SaveMusicianSpotifyParams{MusicianID: musicianID})
	if err != nil {
		return err
	}
	return q.ApplyMusicianArt(ctx, musicianID)
}

// resolvedSpotifyMatchFromError reads a failed search: a definitive miss is
// unmatched for good, any other failure is failed and retried.
func resolvedSpotifyMatchFromError(err error) resolvedMatch {
	matchErr, ok := errors.AsType[*spotifyapi.MatchError](err)
	if !ok || matchErr.Err != nil {
		return resolvedMatch{status: musicStatusFailed}
	}
	return resolvedSpotifyMatchFromInfo(matchErr.Info)
}

// resolvedSpotifyMatchFromInfo reads a miss: a definitive reason is unmatched
// for good, any other is failed and retried.
func resolvedSpotifyMatchFromInfo(info spotifyapi.MatchDebugInfo) resolvedMatch {
	match := resolvedMatch{
		status:    musicStatusFailed,
		reason:    helpers.NullString(info.Reason),
		candidate: helpers.NullString(info.CandidateName),
	}
	scored := info.Reason == spotifyapi.MatchReasonScoreBelowThreshold || info.Reason == spotifyapi.MatchReasonTrackClaimed
	if scored {
		match.score = sql.NullInt64{Int64: int64(info.Score), Valid: true}
	}
	if musicSpotifyReasonIsUnmatched(info.Reason) {
		match.status = musicStatusUnmatched
	}
	return match
}

func musicSpotifyReasonIsUnmatched(reason string) bool {
	return reason == spotifyapi.MatchReasonNoResults ||
		reason == spotifyapi.MatchReasonScoreBelowThreshold ||
		reason == spotifyapi.MatchReasonEmptyQuery ||
		reason == spotifyapi.MatchReasonTrackClaimed
}

// spotifyNotFound reports a 404: the requested catalog entry is gone, which
// settles the lookup rather than leaving it to retry.
func spotifyNotFound(err error) bool {
	status, ok := errors.AsType[*spotifyapi.StatusError](err)
	return ok && status.StatusCode == http.StatusNotFound
}

func firstImageURL(images []spotifyapi.Image) string {
	if len(images) == 0 {
		return ""
	}
	return images[0].URL
}
