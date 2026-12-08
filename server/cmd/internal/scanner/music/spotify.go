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

// The Spotify stages run last, and only with credentials: Spotify is an
// optional backup for what the keyless providers leave out. The album stage
// searches for albums Apple did not match and MusicBrainz found no release
// for, scored as MusicBrainz's results are, and pairs each match's tracks with
// Spotify's track list. The artist stage searches for artists neither
// TheAudioDB nor fanart.tv has a photo for. Values are fallbacks the keyless
// providers' win over. Neither stage merges: a Spotify id another album or
// artist holds is recorded as unmatched, reason claimed.

const (
	StageSpotify        LookupStage = "spotify"
	StageSpotifyArtists LookupStage = "spotify-artists"

	// A claimed outcome keeps the id another entity held as its candidate, and is
	// looked up again once no one holds it.
	spotifyReasonNoMatch             = "no_match"
	spotifyReasonClaimed             = "claimed"
	musicSpotifyReasonTracksDisagree = "tracks_disagree"
	// albumCheckMinTracks is the fewest local tracks an album needs before its
	// tracks may contradict its match; one or two files say too little.
	albumCheckMinTracks = 3
)

type SpotifyService interface {
	SearchAlbumsByArtist(ctx context.Context, title, artist string) ([]spotifyapi.SimpleAlbum, error)
	SearchAlbums(ctx context.Context, query string) ([]spotifyapi.SimpleAlbum, error)
	GetAlbum(ctx context.Context, id spotifyapi.ID) (*spotifyapi.FullAlbum, error)
	SearchArtistByName(ctx context.Context, name string) (*spotifyapi.FullArtist, error)
	GetArtist(ctx context.Context, id spotifyapi.ID) (*spotifyapi.FullArtist, error)
}

func (s *Scanner) spotifyService(settings LookupSettings) SpotifyService {
	if s.Spotify == nil || settings.SpotifyClientID == "" || settings.SpotifyClientSecret == "" {
		return nil
	}
	return s.Spotify(settings.SpotifyClientID, settings.SpotifyClientSecret)
}

func spotifyDue(status sql.NullString, retryAfter sql.NullInt64, now time.Time) bool {
	switch {
	case !status.Valid:
		return true
	case status.String == musicStatusFailed:
		return !retryAfter.Valid || !now.Before(time.Unix(retryAfter.Int64, 0))
	}
	return false
}

// An album Apple matched is Apple's, a Spotify match it had included: Spotify
// neither pairs its tracks nor drops the match. An album its last track left is
// no one's. An album fixed by an admin is never searched for; one fixed on
// Spotify still pairs its tracks. A claimed id's holder may have released it
// (spotifyAlbumClaim checks).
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

func claimedOutcome(spotifyID string) *resolvedMatch {
	return &resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(spotifyReasonClaimed), candidate: helpers.NullString(spotifyID)}
}

func spotifyClaimed(status, reason sql.NullString) bool {
	return status.String == musicStatusUnmatched && reason.String == spotifyReasonClaimed
}

// Claimed when another album with tracks holds the id; release when another
// album its last track left holds it and lets go of it first
// (relinquishSpotifyAlbum).
func spotifyAlbumClaim(ctx context.Context, q *database.Queries, albumID int64, id string) (release int64, claimed bool, err error) {
	album, err := q.GetAlbumBySpotifyID(ctx, sql.NullString{String: id, Valid: true})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && album.ID == albumID) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	tracks, err := q.CountMusicAlbumTracks(ctx, sql.NullInt64{Int64: album.ID, Valid: true})
	if err != nil || tracks > 0 {
		return 0, tracks > 0, err
	}
	return album.ID, false, nil
}

func spotifyArtistClaim(ctx context.Context, q *database.Queries, musicianID int64, id string) (release int64, claimed bool, err error) {
	musician, err := q.GetMusicianBySpotifyID(ctx, sql.NullString{String: id, Valid: true})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && musician.ID == musicianID) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	credited, err := q.MusicianIsCredited(ctx, musician.ID)
	if err != nil || credited {
		return 0, credited, err
	}
	return musician.ID, false, nil
}

// An album MusicBrainz has yet to answer for (refused, or whose tags came to
// name another id since its answer) waits for that answer before Spotify is
// asked.
func (s *Scanner) musicBrainzFoundNone(ctx context.Context, albumID int64, now time.Time) (bool, error) {
	row, err := s.Queries.GetMusicAlbumMusicBrainzLookup(ctx, albumID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return row.Status.String == musicStatusUnmatched && !needsMusicBrainz(row, now), nil
}

type spotifyAlbumFound struct {
	album     *spotifyapi.FullAlbum
	score     int
	candidate string
	gone      bool
}

func (s *Scanner) spotifyAlbumStage(ctx context.Context, ids []int64) error {
	settings := s.LookupSettings()
	service := s.spotifyService(settings)
	if service == nil {
		return nil
	}
	now := s.Now()
	// While MusicBrainz lookups run, an album waits for MusicBrainz's answer.
	musicBrainzOn := settings.Enabled && s.MusicBrainz != nil
	albums, err := readDue(ctx, ids, s.Queries.GetMusicAlbumSpotifyLookup, func(row database.GetMusicAlbumSpotifyLookupRow) (bool, error) {
		if !needsSpotifyAlbum(row, now) {
			return false, nil
		}
		if spotifyClaimed(row.SpotifyStatus, row.SpotifyReason) {
			_, claimed, err := spotifyAlbumClaim(ctx, s.Queries, row.ID, row.SpotifyCandidate.String)
			if err != nil || claimed {
				return false, err
			}
		}
		if musicBrainzOn && !row.SpotifyID.Valid {
			return s.musicBrainzFoundNone(ctx, row.ID, now)
		}
		return true, nil
	})
	if err != nil {
		return err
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
			return s.saveSpotifyAlbum(ctx, runID, s.Now(), row, found, lookupErr)
		},
	})
}

func lookUpSpotifyAlbum(ctx context.Context, service SpotifyService, row database.GetMusicAlbumSpotifyLookupRow) (spotifyAlbumFound, error) {
	if row.SpotifyID.Valid {
		album, err := service.GetAlbum(ctx, spotifyapi.ID(row.SpotifyID.String))
		if spotifyNotFound(err) {
			return spotifyAlbumFound{gone: true}, nil
		}
		return spotifyAlbumFound{album: album}, err
	}
	local := musicmatch.Album{Title: row.Title, Artist: row.Musician.String, Tracks: int(row.KnownTracks), Year: int(row.Year.Int64)}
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

func releaseYearOf(album spotifyapi.SimpleAlbum) int {
	date := album.ReleaseDateTime()
	if date.IsZero() {
		return 0
	}
	return date.Year()
}

// A candidate's artist is its credits joined the way the local album artist
// joins them, as tags write several names.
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

// The tracks are paired before the transaction, which holds the one database
// connection, and again inside it only when they changed meanwhile. Writes
// nothing, counted as skipped, for an album deleted since it was read or whose
// match was fixed or reset meanwhile. An admin's fixed match is never dropped.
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
		rows, err = s.Queries.MusicAlbumTracksToLink(ctx, sql.NullInt64{Int64: row.ID, Valid: true})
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
		var release int64
		if !matched {
			var claimed bool
			release, claimed, err = spotifyAlbumClaim(ctx, q, row.ID, found.album.ID.String())
			if err != nil {
				return err
			}
			if claimed {
				status = musicStatusUnmatched
				return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, claimedOutcome(found.album.ID.String()))
			}
		}
		current, err := q.MusicAlbumTracksToLink(ctx, sql.NullInt64{Int64: row.ID, Valid: true})
		if err != nil {
			return err
		}
		// Paired again only when a track, its pairing or its outcome changed.
		if !slices.Equal(rows, current) {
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
			if release != 0 {
				err = relinquishSpotifyAlbum(ctx, q, runID, release, found.album.ID.String())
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
		// A refresh forgot the match's outcome: the fetched list records it, and a
		// list Spotify no longer has keeps the match as unmatched. A list Spotify has
		// again replaces that miss.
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
			s.InvalidateCommittedTrack(id)
		}
	})
	return status, changed, err
}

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

func saveSpotifyAlbumValues(ctx context.Context, q *database.Queries, albumID int64, album *spotifyapi.FullAlbum) error {
	params := database.SaveMusicAlbumSpotifyParams{AlbumID: albumID, AlbumType: albumTypeValue(album.AlbumType), Cover: helpers.NullString(spotifyapi.FirstImageURL(album.Images))}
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
	return applyAlbumValues(ctx, q, albumID)
}

func releaseSpotifyAlbum(ctx context.Context, q *database.Queries, albumID int64) error {
	err := clearSpotifyAlbum(ctx, q, albumID)
	if err != nil {
		return err
	}
	return applyAlbumValues(ctx, q, albumID)
}

func clearSpotifyAlbum(ctx context.Context, q *database.Queries, albumID int64) error {
	err := q.ClearMusicAlbumSpotify(ctx, albumID)
	if err != nil {
		return err
	}
	return q.ClearMusicAlbumSpotifyFallback(ctx, albumID)
}

// Lets go of the id another album takes: the id, the values it gave and a
// match fixed on it. Waits for it as a claimed album does.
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

func applyAlbumValues(ctx context.Context, q *database.Queries, albumID int64) error {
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

// So the album is fetched again on the failure backoff, not every pass.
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

type albumTrackPairing struct {
	pending      []database.MusicAlbumTracksToLinkRow
	pairings     []spotifyapi.TrackPairing
	contradicted bool
	gone         bool
}

// Pairs each Spotify track to one file: tracks without an outcome or with a
// failed one, and paired ones whose Spotify track the list no longer has. Any
// other paired track holds its track. A failed track's wait holds back only
// the fetch: with a list in hand it pairs like any other, while a 404 (gone)
// leaves it waiting and keeps the pairings. With a list in hand, tracks an
// earlier list left unpaired pair again too.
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

// Fewer than half of at least albumCheckMinTracks local tracks pair, and the
// album is not a bigger local edition holding every Spotify track. A release
// shorter than albumCheckMinTracks is a single, not an edition.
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

// An artist a track credits, without a Spotify match or a photo from
// TheAudioDB or fanart.tv, whose lookup is due or whose claimed id its holder
// may have released. While the keyless lookups run (keylessOn) it also waits
// for their answer, failed included: TheAudioDB's for its MusicBrainz id, then
// fanart.tv's when keyed (fanartOn), else MusicBrainz's search finding none. An
// artist holding a Spotify id is fetched again by it once its outcome is gone
// or a failed fetch's retry time passed. One fixed on MusicBrainz is never
// searched for; Various Artists is never searched for, but one fixed on
// Spotify is fetched by its id.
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
			// Any outcome answers, a failed one too: a key a provider rejects
			// keeps failing, and Spotify's photo is only a fallback the photo
			// the provider finds later replaces. A failed TheAudioDB lookup
			// answers on its own, since fanart.tv is not asked after one.
			answered = row.AudiodbStatus.Valid && row.AudiodbCandidate.String == id
			audioDBFailed := answered && row.AudiodbStatus.String == musicStatusFailed
			if fanartOn && !audioDBFailed {
				answered = answered && row.FanarttvStatus.Valid && row.FanarttvCandidate.String == id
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

type spotifyArtistFound struct {
	artist *spotifyapi.FullArtist
	miss   *resolvedMatch
}

func (s *Scanner) spotifyArtistStage(ctx context.Context, ids []int64) error {
	settings := s.LookupSettings()
	service := s.spotifyService(settings)
	if service == nil {
		return nil
	}
	now := s.Now()
	keylessOn := settings.Enabled && s.MusicBrainz != nil && s.AudioDB != nil
	fanartOn := settings.FanartKey != "" && s.Fanart != nil
	rows, err := readDue(ctx, ids, s.Queries.GetMusicianLookup, func(row database.GetMusicianLookupRow) (bool, error) {
		if !needsSpotifyArtist(row, keylessOn, fanartOn, now) {
			return false, nil
		}
		if !spotifyClaimed(row.SpotifyStatus, row.SpotifyReason) {
			return true, nil
		}
		_, claimed, err := spotifyArtistClaim(ctx, s.Queries, row.ID, row.SpotifyCandidate.String)
		return !claimed, err
	})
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

// Writes nothing for an artist deleted since it was read, or whose match was
// fixed or reset meanwhile. An artist Spotify no longer lists keeps its photo.
func (s *Scanner) saveSpotifyArtist(ctx context.Context, runID int64, row database.GetMusicianLookupRow, found spotifyArtistFound, lookupErr error) (string, bool, error) {
	match := &resolvedMatch{status: musicStatusFailed}
	switch {
	case lookupErr != nil:
	case found.miss != nil:
		match = found.miss
	case found.artist != nil:
		match = &resolvedMatch{status: musicStatusMatched, candidate: helpers.NullString(found.artist.Name)}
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
		if match.status != musicStatusMatched {
			return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, row.ID, match)
		}
		if !row.SpotifyID.Valid {
			id := found.artist.ID.String()
			release, claimed, err := spotifyArtistClaim(ctx, q, row.ID, id)
			if err != nil {
				return err
			}
			if claimed {
				match = claimedOutcome(id)
				return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, row.ID, match)
			}
			// An artist no track credits lets go of the id, and of its
			// photo, and waits for it as a claimed artist does.
			if release != 0 {
				changed = true
				err = relinquishSpotifyArtist(ctx, q, runID, release, id)
				if err != nil {
					return err
				}
			}
			err = q.SetMusicArtistSpotifyID(ctx, database.SetMusicArtistSpotifyIDParams{SpotifyID: sql.NullString{String: id, Valid: true}, ID: row.ID})
			if err != nil {
				return err
			}
		}
		err = q.SaveMusicianSpotify(ctx, database.SaveMusicianSpotifyParams{MusicianID: row.ID, Thumb: helpers.NullString(spotifyapi.FirstImageURL(found.artist.Images))})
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
		changed = changed || saved.SpotifyID != current.SpotifyID || saved.ThumbSource != current.ThumbSource
		return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, row.ID, match)
	}, nil)
	if skipped {
		return lookupSkipped, false, err
	}
	return match.status, changed, err
}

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

func resolvedSpotifyMatchFromError(err error) resolvedMatch {
	matchErr, ok := errors.AsType[*spotifyapi.MatchError](err)
	if !ok || matchErr.Err != nil {
		return resolvedMatch{status: musicStatusFailed}
	}
	return resolvedSpotifyMatchFromInfo(matchErr.Info)
}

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

// A 404 settles the lookup rather than leaving it to retry.
func spotifyNotFound(err error) bool {
	status, ok := errors.AsType[*spotifyapi.StatusError](err)
	return ok && status.StatusCode == http.StatusNotFound
}
