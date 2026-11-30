package music

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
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
// fanart.tv has a photo for. A match gives the album its Spotify id and, as
// fallbacks the keyless providers' values win over, its date, type, track
// count and cover, and the artist its Spotify id and photo. Neither stage
// merges anything: a Spotify id another album or artist holds is recorded as
// unmatched, reason claimed, and the entity is left as its tags made it.

const (
	// StageSpotify and StageSpotifyArtists mirror the lookups stage enum in
	// docs/openapi.json.
	StageSpotify        LookupStage = "spotify"
	StageSpotifyArtists LookupStage = "spotify-artists"

	// The reasons of a Spotify outcome: why it did not match.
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
// searches, an album with its track list by id, and an artist search.
type SpotifyService interface {
	SearchAlbumsByArtist(ctx context.Context, title, artist string) ([]spotifyapi.SimpleAlbum, error)
	GetAlbum(ctx context.Context, id spotifyapi.ID) (*spotifyapi.FullAlbum, error)
	SearchArtistByName(ctx context.Context, name string) (*spotifyapi.FullArtist, error)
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

// needsSpotifyAlbum reports an album the album stage reads: a matched one
// with tracks to pair, else one neither Apple nor MusicBrainz matched whose
// lookup is due and, while MusicBrainz lookups run (musicBrainzOn), that
// MusicBrainz found no release for: one it has yet to answer for, as one it
// kept refusing, waits for its answer.
func needsSpotifyAlbum(row database.GetMusicAlbumSpotifyLookupRow, musicBrainzOn bool, now time.Time) bool {
	if row.SpotifyID.Valid {
		return row.TracksPending
	}
	matchedElsewhere := row.AppleID.Valid || row.MbStatus.String == musicStatusMatched
	if matchedElsewhere || (musicBrainzOn && row.MbStatus.String != musicStatusUnmatched) {
		return false
	}
	return spotifyDue(row.SpotifyStatus, row.SpotifyRetryAfter, now)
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
		if needsSpotifyAlbum(row, musicBrainzOn, now) {
			albums = append(albums, row)
		}
	}
	runID := now.UnixMilli()
	return runLookupStage(ctx, s, lookupStage[database.GetMusicAlbumSpotifyLookupRow, spotifyAlbumFound]{
		name: StageSpotify, label: "Spotify album", settings: settings, items: albums, art: true,
		classify: spotifyapi.ProviderFailure,
		id:       func(row database.GetMusicAlbumSpotifyLookupRow) int64 { return row.ID },
		albums: func(_ context.Context, row database.GetMusicAlbumSpotifyLookupRow) ([]int64, error) {
			return []int64{row.ID}, nil
		},
		look: func(ctx context.Context, row database.GetMusicAlbumSpotifyLookupRow) (spotifyAlbumFound, error) {
			return lookUpSpotifyAlbum(ctx, service, row)
		},
		save: func(ctx context.Context, row database.GetMusicAlbumSpotifyLookupRow, found spotifyAlbumFound, lookupErr error) (string, bool, error) {
			return s.saveSpotifyAlbum(ctx, runID, row, found, lookupErr)
		},
	})
}

// lookUpSpotifyAlbum fetches a matched album's track list by its id, and
// searches for any other album: by its title's core and album artist, then,
// when that finds nothing that agrees, by the title alone, as the MusicBrainz
// stage searches.
func lookUpSpotifyAlbum(ctx context.Context, service SpotifyService, row database.GetMusicAlbumSpotifyLookupRow) (spotifyAlbumFound, error) {
	if row.SpotifyID.Valid {
		album, err := service.GetAlbum(ctx, spotifyapi.ID(row.SpotifyID.String))
		if spotifyNotFound(err) {
			return spotifyAlbumFound{gone: true}, nil
		}
		return spotifyAlbumFound{album: album}, err
	}
	local := musicmatch.Album{Title: row.Title, Artist: row.Musician.String, Tracks: int(row.TrackCount), Year: int(row.Year.Int64)}
	if row.TagTotalTracks > 0 {
		local.Tracks = int(row.TagTotalTracks)
	}
	core := musicmatch.ParseTitle(local.Title).Core
	artists := []string{local.Artist, ""}
	if musicmatch.IsVariousArtists(local.Artist) {
		artists = []string{""}
	}
	var found []spotifyapi.SimpleAlbum
	var best musicmatch.Candidate
	var score int
	ok := false
	for _, artist := range artists {
		albums, err := service.SearchAlbumsByArtist(ctx, core, artist)
		if err != nil {
			return spotifyAlbumFound{}, err
		}
		found = albums
		best, score, ok = musicmatch.Best(local, spotifyCandidates(albums))
		if ok {
			break
		}
	}
	if !ok {
		return spotifyAlbumFound{}, nil
	}
	album, err := service.GetAlbum(ctx, spotifyapi.ID(best.ID))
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

// spotifyCandidates maps search results onto the scorer's candidates, in
// Spotify's order of relevance.
func spotifyCandidates(albums []spotifyapi.SimpleAlbum) []musicmatch.Candidate {
	out := make([]musicmatch.Candidate, 0, len(albums))
	for i, album := range albums {
		names := make([]string, 0, len(album.Artists))
		for _, artist := range album.Artists {
			names = append(names, artist.Name)
		}
		candidate := musicmatch.Candidate{
			ID:        album.ID.String(),
			Title:     album.Name,
			Artist:    strings.Join(names, " & "),
			Tracks:    int(album.TotalTracks),
			Year:      album.ReleaseDateTime().Year(),
			Official:  true,
			Type:      album.AlbumType,
			Relevance: len(albums) - i,
		}
		if album.AlbumType == "compilation" {
			candidate.Type, candidate.SecondaryTypes = "album", []string{"compilation"}
		}
		out = append(out, candidate)
	}
	return out
}

// saveSpotifyAlbum settles what one album's lookup found: a new match unless
// another album holds it or the album's tracks contradict it, the pairing of
// the album's pending tracks, or the miss. It writes nothing for an album
// deleted since it was read.
func (s *Scanner) saveSpotifyAlbum(ctx context.Context, runID int64, row database.GetMusicAlbumSpotifyLookupRow, found spotifyAlbumFound, lookupErr error) (string, bool, error) {
	status, changed := musicStatusFailed, false
	var invalidated []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		_, err := q.GetMusicAlbumSpotifyLookup(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// Only this stage sets the id, and a scan never runs beside it.
		matched := row.SpotifyID.Valid
		if lookupErr != nil {
			// A matched album's pending tracks wait for the next pass.
			if matched {
				return nil
			}
			return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, &resolvedMatch{status: musicStatusFailed})
		}
		if !matched && found.album == nil {
			status = musicStatusUnmatched
			return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, &resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(spotifyReasonNoMatch)})
		}
		var tracks []spotifyapi.SimpleTrack
		if found.album != nil {
			tracks = found.album.Tracks
		}
		match := &resolvedMatch{status: musicStatusMatched, candidate: helpers.NullString(found.candidate), score: sql.NullInt64{Int64: int64(found.score), Valid: !matched}}
		if !matched {
			owner, err := q.GetAlbumBySpotifyID(ctx, sql.NullString{String: found.album.ID.String(), Valid: true})
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && owner.ID != row.ID {
				status = musicStatusUnmatched
				match.status, match.reason = musicStatusUnmatched, helpers.NullString(spotifyReasonClaimed)
				return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, row.ID, match)
			}
		}
		rows, err := q.MusicAlbumTracksToLink(ctx, sql.NullInt64{Int64: row.ID, Valid: true})
		if err != nil {
			return err
		}
		pairing := pairAlbumTracks(rows, tracks)
		if pairing.contradicted {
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
			err = saveSpotifyAlbumMatch(ctx, q, runID, row.ID, found.album, match)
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

// saveSpotifyAlbumMatch gives the album its Spotify match: the id, and the
// date, type, track count and cover the keyless providers' values win over.
func saveSpotifyAlbumMatch(ctx context.Context, q *database.Queries, runID, albumID int64, album *spotifyapi.FullAlbum, match *resolvedMatch) error {
	err := q.SetMusicAlbumSpotifyID(ctx, database.SetMusicAlbumSpotifyIDParams{SpotifyID: sql.NullString{String: album.ID.String(), Valid: true}, ID: albumID})
	if err != nil {
		return err
	}
	params := database.SaveMusicAlbumSpotifyParams{AlbumID: albumID, AlbumType: albumTypeValue(album.AlbumType), Cover: helpers.NullString(firstImageURL(album.Images))}
	date := album.ReleaseDateTime()
	if !date.IsZero() {
		params.ReleaseDate = helpers.NullString(date.Format(time.DateOnly))
	}
	if album.TotalTracks > 0 {
		params.TotalTracks = helpers.NullInt64(int64(album.TotalTracks))
	}
	err = q.SaveMusicAlbumSpotify(ctx, params)
	if err != nil {
		return err
	}
	err = applySpotifyAlbumValues(ctx, q, albumID)
	if err != nil {
		return err
	}
	return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, albumID, match)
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

// albumTrackPairing is how an album's tracks pair with its Spotify track
// list: each pending track with its pairing, in order.
type albumTrackPairing struct {
	pending      []database.MusicAlbumTracksToLinkRow
	pairings     []spotifyapi.TrackPairing
	contradicted bool
}

// pairAlbumTracks pairs the album's pending tracks, those without a Spotify
// outcome or with a failed one, with tracks in one pass, so each Spotify
// track goes to one file; a track already paired holds its Spotify track.
func pairAlbumTracks(rows []database.MusicAlbumTracksToLinkRow, tracks []spotifyapi.SimpleTrack) albumTrackPairing {
	var result albumTrackPairing
	var queries []spotifyapi.TrackQuery
	var held []spotifyapi.HeldTrack
	for _, row := range rows {
		query := spotifyapi.TrackQuery{Title: row.Title, Disc: int(row.Disc), Number: int(row.TrackIndex), DurationMs: row.Duration}
		switch {
		case !row.Status.Valid || row.Status.String == musicStatusFailed:
			result.pending = append(result.pending, row)
			queries = append(queries, query)
		case row.SpotifyID.Valid:
			held = append(held, spotifyapi.HeldTrack{TrackQuery: query, ID: spotifyapi.ID(row.SpotifyID.String)})
		}
	}
	result.pairings = spotifyapi.MatchAlbumTracks(queries, held, tracks)
	result.contradicted = albumContradicted(len(rows), held, result.pairings, tracks)
	return result
}

// linkSpotifyTracks saves each pending track's pairing and outcome, and
// returns the tracks it paired.
func linkSpotifyTracks(ctx context.Context, q *database.Queries, runID int64, pairing albumTrackPairing) ([]int64, error) {
	var linked []int64
	for i, row := range pairing.pending {
		paired := pairing.pairings[i]
		match := resolvedMatch{status: musicStatusMatched}
		if paired.Track == nil {
			match = resolvedSpotifyMatchFromInfo(paired.Info)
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
	paired := len(held)
	taken := make(map[spotifyapi.ID]bool, len(held)+len(pairings))
	for _, holder := range held {
		taken[holder.ID] = true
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
	for _, clear := range []func(context.Context, int64) error{q.ClearMusicAlbumSpotify, q.ClearMusicAlbumSpotifyFallback} {
		err := clear(ctx, albumID)
		if err != nil {
			return err
		}
	}
	for _, clear := range []func(context.Context, sql.NullInt64) error{q.ClearMusicAlbumTrackLinks, q.DeleteMusicAlbumTrackMatches} {
		err := clear(ctx, tracksAlbum)
		if err != nil {
			return err
		}
	}
	err := applySpotifyAlbumValues(ctx, q, albumID)
	if err != nil {
		return err
	}
	return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, albumID, &resolvedMatch{
		status: musicStatusUnmatched,
		reason: helpers.NullString(musicSpotifyReasonTracksDisagree),
	})
}

// needsSpotifyArtist reports an artist the artist stage reads: one without a
// Spotify match, a photo from TheAudioDB or fanart.tv, or a settled lookup.
func needsSpotifyArtist(row database.GetMusicianLookupRow, now time.Time) bool {
	if row.SpotifyID.Valid || musicmatch.IsVariousArtists(row.Name) {
		return false
	}
	if firstValid(row.AudiodbThumb, row.FanarttvThumb).Valid {
		return false
	}
	return spotifyDue(row.SpotifyStatus, row.SpotifyRetryAfter, now)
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
	rows, err := s.readMusicians(ctx, ids, func(row database.GetMusicianLookupRow) bool {
		return needsSpotifyArtist(row, now)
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

// saveSpotifyArtist stores the artist a search found and the outcome. It
// writes nothing for an artist deleted since it was read.
func (s *Scanner) saveSpotifyArtist(ctx context.Context, runID int64, row database.GetMusicianLookupRow, found spotifyArtistFound, lookupErr error) (string, bool, error) {
	match := &resolvedMatch{status: musicStatusFailed}
	switch {
	case lookupErr != nil:
	case found.miss != nil:
		match = found.miss
	case found.artist != nil:
		match = &resolvedMatch{status: musicStatusMatched, candidate: helpers.NullString(found.artist.Name)}
	}
	changed := false
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicianLookup(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if match.status == musicStatusMatched {
			id := sql.NullString{String: found.artist.ID.String(), Valid: true}
			owner, err := q.GetMusicianBySpotifyID(ctx, id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && owner.ID != row.ID {
				match.status, match.reason = musicStatusUnmatched, helpers.NullString(spotifyReasonClaimed)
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
	return match.status, changed, err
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
