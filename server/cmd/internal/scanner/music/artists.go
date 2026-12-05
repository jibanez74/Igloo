package music

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner/musicmatch"
	"igloo/cmd/internal/theaudiodb"
)

// The artist stages of the background worker find each artist's MusicBrainz
// id, then its photo, background and biography. An artist's id is the one
// most of its tagged credits carry, else the one a matched release credits
// under its name (saved by the MusicBrainz album stage), else the one artist
// of its name a search finds, or the one it rates far above its namesakes,
// else the one artist a search finds known by the name. TheAudioDB then
// gives the photo, background and English biography, and fanart.tv, with a
// key, the photo or background TheAudioDB lacks; the Spotify stage gives the
// photo neither has (spotify.go).

const (
	// StageArtists and StageArtistArt mirror the lookups stage enum in
	// docs/openapi.json.
	StageArtists   LookupStage = "artists"
	StageArtistArt LookupStage = "artist-art"

	musicProviderAudioDB = "theaudiodb"
	// The reasons of an artist search's outcome: why no artist was taken.
	artistReasonNoMatch   = "no_match"
	artistReasonAmbiguous = "ambiguous"
	// artistReasonUnknown is the reason of an id TheAudioDB does not know.
	artistReasonUnknown = "not_listed"
)

// AudioDBService is the part of the TheAudioDB client the worker uses.
type AudioDBService interface {
	Artist(ctx context.Context, mbid string) (theaudiodb.Artist, error)
}

// lookupMusicians lists the artists a pass reads: every artist in a full
// pass, else those credited on its albums.
func (s *Scanner) lookupMusicians(ctx context.Context, full bool, albumIDs []int64) ([]int64, error) {
	if full {
		return s.queries.ListMusicianIDs(ctx)
	}
	if len(albumIDs) == 0 {
		return nil, nil
	}
	ids, err := json.Marshal(albumIDs)
	if err != nil {
		return nil, err
	}
	return s.queries.ListMusicAlbumsMusicianIDs(ctx, string(ids))
}

// musicianAlbums lists the albums whose retry pass looks the artists up
// again, in one query however many there are.
func (s *Scanner) musicianAlbums(ctx context.Context, rows []database.GetMusicianLookupRow) ([]int64, error) {
	encoded, err := json.Marshal(rowIDs(rows, musicianRowID))
	if err != nil {
		return nil, err
	}
	return s.queries.ListMusiciansAlbumIDs(ctx, string(encoded))
}

func musicianRowID(row database.GetMusicianLookupRow) int64 { return row.ID }

// saveCreditArtistIDs gives the artists of the album whose names a matched
// release credits that credit's MusicBrainz id, unless their tags name one or
// an admin fixed their match. A credit names an artist as the release writes
// it, else as the artist is called now: a release from before the rename
// still credits Lady A as Lady Antebellum. The names the release writes go
// first, so an artist it credits outright never takes a renamed one's id.
func saveCreditArtistIDs(ctx context.Context, q *database.Queries, albumID int64, credits []musicbrainz.Credit) error {
	musicians, err := q.ListMusicAlbumMusicians(ctx, albumID)
	if err != nil {
		return err
	}
	saved := make(map[int64]bool)
	for _, byOwnName := range []bool{false, true} {
		for _, credit := range credits {
			if credit.ArtistID == "" || musicmatch.IsVariousArtists(credit.Name) {
				continue
			}
			key := musicmatch.Key(credit.Name)
			if byOwnName {
				key = musicmatch.Key(credit.ArtistName)
				if key == "" {
					continue
				}
			}
			for _, musician := range musicians {
				if saved[musician.ID] || musician.MatchLocked.Valid || musicmatch.Key(musician.Name) != key {
					continue
				}
				saved[musician.ID] = true
				err = q.SaveMusicianMusicBrainzID(ctx, database.SaveMusicianMusicBrainzIDParams{MusicianID: musician.ID, MusicbrainzID: sql.NullString{String: credit.ArtistID, Valid: true}})
				if err != nil {
					return err
				}
				err = q.ReconcileMusicArtistMusicBrainzID(ctx, musician.ID)
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// artistsStage searches MusicBrainz for the artists in ids that have no id,
// and whose match no admin fixed.
func (s *Scanner) artistsStage(ctx context.Context, ids []int64) error {
	settings := s.lookupSettings()
	if !settings.Enabled || s.musicBrainz == nil {
		return nil
	}
	now := s.now()
	rows, err := readDue(ctx, ids, s.queries.GetMusicianLookup, func(row database.GetMusicianLookupRow) (bool, error) {
		return !row.MusicbrainzID.Valid && !row.MatchLocked.Valid && !musicmatch.IsVariousArtists(row.Name) &&
			outcomeDue(row.MbStatus, row.MbCandidate, row.MbRetryAfter, row.Name, now), nil
	})
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	service := s.musicBrainz(settings.MusicBrainzURL)
	runID := now.UnixMilli()
	return runLookupStage(ctx, s, lookupStage[database.GetMusicianLookupRow, []musicbrainz.Artist]{
		name: StageArtists, label: "MusicBrainz artist", settings: settings, items: rows,
		id: musicianRowID, albums: s.musicianAlbums,
		look: func(ctx context.Context, row database.GetMusicianLookupRow) ([]musicbrainz.Artist, error) {
			return searchArtist(ctx, service, row.Name)
		},
		save: func(ctx context.Context, row database.GetMusicianLookupRow, found []musicbrainz.Artist, lookupErr error) (string, bool, error) {
			return s.saveArtistSearch(ctx, runID, row, found, lookupErr)
		},
	})
}

// searchArtist searches for the artists called name, then, when none is,
// for those known by it as another name: the first search reads the names
// only, so the one it happens to find known by the name may not be the only.
func searchArtist(ctx context.Context, service MusicBrainzService, name string) ([]musicbrainz.Artist, error) {
	found, err := service.SearchArtists(ctx, name)
	if err != nil {
		return nil, err
	}
	key := musicmatch.Key(name)
	called := slices.ContainsFunc(found, func(artist musicbrainz.Artist) bool { return musicmatch.Key(artist.Name) == key })
	if called {
		return found, nil
	}
	return service.SearchArtistsByAlias(ctx, name)
}

// An artist search takes the top of several artists of the artist's name only
// when the search rates it sure and every other one far below it. Probed on
// 2026-12-04: Eminem the US rapper 100, the Turkish singer 67; Michael Jackson
// 100, the next of his name 64; Sublime the ska band 100, three others 74.
const (
	artistSureScore        = 100
	artistNamesakeMaxScore = 75
)

// pickArtist is the one artist of found whose name, or one of whose other
// names, is the artist's. Of several such artists it takes the one the search
// rates sure when every other one rates at most artistNamesakeMaxScore;
// otherwise they leave the artist without an id, as a wrong one would give it
// another artist's photo and biography. Beside a sure artist called the name
// itself, one only known by it is no namesake: a search for "Tom Petty" also
// finds Tom Petty and the Heartbreakers, which his name is another name of.
func pickArtist(name string, found []musicbrainz.Artist) (musicbrainz.Artist, string) {
	key := musicmatch.Key(name)
	var named, known []musicbrainz.Artist
	for _, artist := range found {
		if musicmatch.Key(artist.Name) == key {
			named = append(named, artist)
			continue
		}
		isAlias := slices.ContainsFunc(artist.Aliases, func(alias string) bool { return musicmatch.Key(alias) == key })
		if isAlias {
			known = append(known, artist)
		}
	}
	// The artists called the name come first, so one of them wins a tie.
	all := append(slices.Clone(named), known...)
	switch len(all) {
	case 0:
		return musicbrainz.Artist{}, artistReasonNoMatch
	case 1:
		return all[0], ""
	}
	top := slices.MaxFunc(all, func(a, b musicbrainz.Artist) int { return cmp.Compare(a.Score, b.Score) })
	if top.Score < artistSureScore {
		return musicbrainz.Artist{}, artistReasonAmbiguous
	}
	namesakes := all
	if musicmatch.Key(top.Name) == key {
		namesakes = named
	}
	for _, artist := range namesakes {
		if artist.ID != top.ID && artist.Score > artistNamesakeMaxScore {
			return musicbrainz.Artist{}, artistReasonAmbiguous
		}
	}
	return top, ""
}

// saveArtistSearch stores the artist a search found and the outcome. It
// writes nothing for an artist deleted since it was read, or whose match an
// admin fixed meanwhile.
func (s *Scanner) saveArtistSearch(ctx context.Context, runID int64, row database.GetMusicianLookupRow, found []musicbrainz.Artist, lookupErr error) (string, bool, error) {
	match := &resolvedMatch{status: musicStatusFailed, candidate: sql.NullString{String: row.Name, Valid: true}}
	var artist musicbrainz.Artist
	if lookupErr == nil {
		var reason string
		artist, reason = pickArtist(row.Name, found)
		match.status = musicStatusMatched
		if reason != "" {
			match.status, match.reason = musicStatusUnmatched, sql.NullString{String: reason, Valid: true}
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
		// An id set meanwhile, as by the credits of an album an admin fixed,
		// is surer than a search by name.
		if current.MatchLocked.Valid || current.MusicbrainzID.Valid {
			skipped = true
			return nil
		}
		if artist.ID != "" {
			err = q.SaveMusicianMusicBrainzID(ctx, database.SaveMusicianMusicBrainzIDParams{MusicianID: row.ID, MusicbrainzID: sql.NullString{String: artist.ID, Valid: true}})
			if err != nil {
				return err
			}
			err = q.ReconcileMusicArtistMusicBrainzID(ctx, row.ID)
			if err != nil {
				return err
			}
			saved, err := q.GetMusicianLookup(ctx, row.ID)
			if err != nil {
				return err
			}
			changed = saved.MusicbrainzID != current.MusicbrainzID
		}
		return saveProviderOutcome(ctx, q, runID, musicProviderMusicBrainz, musicEntityMusician, row.ID, match)
	}, nil)
	if skipped {
		return lookupSkipped, false, err
	}
	return match.status, changed, err
}

// artistArt is what one artist's lookup asked and found; a provider it did
// not ask is nil.
type artistArt struct {
	audioDB *theaudiodb.Artist
	// audioDBFailed and fanartFailed mark the provider whose lookup failed.
	audioDBFailed, fanartFailed bool
	fanartLooked                bool
	// fanartRefused marks a fanart.tv refusal, which waits for the retry pass.
	fanartRefused             bool
	fanartThumb, fanartFanart string
}

// keptAfterFailure reports a lookup that failed and found no art of its
// own: art the artist holds is art an earlier lookup found, so the lookup is
// not a match.
func (a artistArt) keptAfterFailure() bool {
	audioDB := a.audioDB != nil && (a.audioDB.Thumb != "" || a.audioDB.Fanart != "")
	fanart := a.fanartLooked && !a.fanartFailed && a.fanartThumb+a.fanartFanart != ""
	failed := a.audioDBFailed || a.fanartFailed || a.fanartRefused
	return failed && !audioDB && !fanart
}

// artistArtStage looks up the photos, backgrounds and biographies of the
// artists in ids that have a MusicBrainz id.
func (s *Scanner) artistArtStage(ctx context.Context, ids []int64) error {
	settings := s.lookupSettings()
	if !settings.Enabled || s.audioDB == nil {
		return nil
	}
	audioDB := s.audioDB(settings.AudioDBKey)
	var fanart FanartService
	if settings.FanartKey != "" && s.fanart != nil {
		fanart = s.fanart(settings.FanartKey)
	}
	now := s.now()
	rows, err := readDue(ctx, ids, s.queries.GetMusicianLookup, func(row database.GetMusicianLookupRow) (bool, error) {
		id := row.MusicbrainzID.String
		// An artist that lost its id, still holding what was found for it,
		// is one too: none of it is its, and the stage drops it without asking.
		if id == "" {
			return holdsArtistArt(row), nil
		}
		if outcomeDue(row.AudiodbStatus, row.AudiodbCandidate, row.AudiodbRetryAfter, id, now) {
			return true, nil
		}
		lacksArt := !row.AudiodbThumb.Valid || !row.AudiodbFanart.Valid
		return fanart != nil && lacksArt && outcomeDue(row.FanarttvStatus, row.FanarttvCandidate, row.FanarttvRetryAfter, id, now), nil
	})
	if err != nil {
		return err
	}
	runID := now.UnixMilli()
	return runLookupStage(ctx, s, lookupStage[database.GetMusicianLookupRow, artistArt]{
		name: StageArtistArt, label: "artist art", settings: settings, items: rows, art: true,
		id: musicianRowID, albums: s.musicianAlbums,
		look: func(ctx context.Context, row database.GetMusicianLookupRow) (artistArt, error) {
			return lookUpArtistArt(ctx, audioDB, fanart, row, now)
		},
		save: func(ctx context.Context, row database.GetMusicianLookupRow, found artistArt, _ error) (string, bool, error) {
			return s.saveArtistArt(ctx, runID, row, found)
		},
	})
}

// holdsArtistArt reports an artist holding what TheAudioDB or fanart.tv gave.
func holdsArtistArt(row database.GetMusicianLookupRow) bool {
	return row.ArtID.Valid || firstValid(row.AudiodbThumb, row.AudiodbFanart, row.FanarttvThumb, row.FanarttvFanart).Valid
}

// lookUpArtistArt asks TheAudioDB when its outcome is due, then fanart.tv
// when TheAudioDB lacks the photo or the background. An artist with no id
// asks nothing.
func lookUpArtistArt(ctx context.Context, audioDB AudioDBService, fanart FanartService, row database.GetMusicianLookupRow, now time.Time) (artistArt, error) {
	id := row.MusicbrainzID.String
	var found artistArt
	if id == "" {
		return found, nil
	}
	thumb, background := row.AudiodbThumb.String, row.AudiodbFanart.String
	if outcomeDue(row.AudiodbStatus, row.AudiodbCandidate, row.AudiodbRetryAfter, id, now) {
		artist, err := audioDB.Artist(ctx, id)
		if err != nil && !errors.Is(err, providerhttp.ErrNotFound) {
			found.audioDBFailed = true
			return found, err
		}
		if err == nil {
			found.audioDB = &artist
		} else {
			found.audioDB = &theaudiodb.Artist{}
		}
		thumb, background = artist.Thumb, artist.Fanart
	}
	lacksArt := thumb == "" || background == ""
	if fanart == nil || !lacksArt || !outcomeDue(row.FanarttvStatus, row.FanarttvCandidate, row.FanarttvRetryAfter, id, now) {
		return found, nil
	}
	// fanart.tv only fills gaps, so its failure is its own outcome: it never
	// costs what TheAudioDB found or stops the stage. A refusal records
	// nothing, and the next pass asks again.
	artist, err := fanart.Artist(ctx, id)
	switch {
	case errors.Is(err, providerhttp.ErrUnavailable):
		found.fanartRefused = true
		return found, nil
	case err != nil && !errors.Is(err, providerhttp.ErrNotFound):
		found.fanartLooked, found.fanartFailed = true, true
		return found, nil
	}
	found.fanartLooked = true
	found.fanartThumb, found.fanartFanart = artist.Thumb, artist.Background
	return found, nil
}

// saveArtistArt stores what the lookups found and their outcomes, and gives
// the artist its photo, background and biography. It writes nothing for an
// artist deleted since it was read, or whose MusicBrainz id changed meanwhile,
// as a fixed match changes it.
func (s *Scanner) saveArtistArt(ctx context.Context, runID int64, row database.GetMusicianLookupRow, found artistArt) (string, bool, error) {
	id := row.MusicbrainzID.String
	status, changed := musicStatusUnmatched, false
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicianLookup(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			status = lookupSkipped
			return nil
		}
		if err != nil {
			return err
		}
		if current.MusicbrainzID != row.MusicbrainzID {
			status = lookupSkipped
			return nil
		}
		// What TheAudioDB and fanart.tv gave for another id than the
		// artist's, or for one it lost, is not its, unless they just answered
		// for its id. art_id, not the outcomes a refresh or a key change may
		// have forgotten, says which id that was, so a lookup that fails
		// keeps what is still the artist's.
		fanartAnswered := found.fanartLooked && !found.fanartFailed
		if id == "" || current.ArtID.String != id {
			if found.audioDB == nil {
				err = q.SaveMusicianAudioDB(ctx, database.SaveMusicianAudioDBParams{MusicianID: row.ID})
				if err != nil {
					return err
				}
				err = q.SetMusicianSummary(ctx, database.SetMusicianSummaryParams{ID: row.ID})
				if err != nil {
					return err
				}
			}
			if !fanartAnswered {
				err = q.SaveMusicianFanartTV(ctx, database.SaveMusicianFanartTVParams{MusicianID: row.ID})
				if err != nil {
					return err
				}
			}
		}
		// Outcomes kept for a lost or replaced id would settle it, should it
		// come back, with its art gone; this pass saves the outcomes it got.
		if id == "" || (current.ArtID.Valid && current.ArtID.String != id) {
			err = q.DeleteMusicianArtOutcomes(ctx, row.ID)
			if err != nil {
				return err
			}
		}
		if found.audioDBFailed {
			err = saveProviderOutcome(ctx, q, runID, musicProviderAudioDB, musicEntityMusician, row.ID, &resolvedMatch{status: musicStatusFailed, candidate: sql.NullString{String: id, Valid: true}})
			if err != nil {
				return err
			}
		}
		if found.audioDB != nil {
			artist := found.audioDB
			err = q.SaveMusicianAudioDB(ctx, database.SaveMusicianAudioDBParams{MusicianID: row.ID, Thumb: helpers.NullString(artist.Thumb), Fanart: helpers.NullString(artist.Fanart)})
			if err != nil {
				return err
			}
			err = q.SetMusicianSummary(ctx, database.SetMusicianSummaryParams{ID: row.ID, Summary: helpers.NullString(artist.Biography)})
			if err != nil {
				return err
			}
			match := &resolvedMatch{status: musicStatusMatched, candidate: sql.NullString{String: id, Valid: true}}
			if *artist == (theaudiodb.Artist{}) {
				match.status, match.reason = musicStatusUnmatched, sql.NullString{String: artistReasonUnknown, Valid: true}
			}
			err = saveProviderOutcome(ctx, q, runID, musicProviderAudioDB, musicEntityMusician, row.ID, match)
			if err != nil {
				return err
			}
		}
		if found.fanartLooked {
			looked := lookedUp{url: found.fanartThumb + found.fanartFanart, failed: found.fanartFailed}
			if !found.fanartFailed {
				err = q.SaveMusicianFanartTV(ctx, database.SaveMusicianFanartTVParams{MusicianID: row.ID, Thumb: helpers.NullString(found.fanartThumb), Fanart: helpers.NullString(found.fanartFanart)})
				if err != nil {
					return err
				}
			}
			err = saveProviderOutcome(ctx, q, runID, musicProviderFanart, musicEntityMusician, row.ID, looked.outcome(id, artReasonNone))
			if err != nil {
				return err
			}
		}
		err = q.SetMusicianArtID(ctx, database.SetMusicianArtIDParams{MusicianID: row.ID, ArtID: helpers.NullString(id)})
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
		changed = saved.ThumbSource != current.ThumbSource || saved.FanartSource != current.FanartSource || saved.Summary != current.Summary
		switch {
		case !found.keptAfterFailure() && firstValid(saved.AudiodbThumb, saved.AudiodbFanart, saved.FanarttvThumb, saved.FanarttvFanart).Valid:
			status = musicStatusMatched
		case found.audioDBFailed || found.fanartFailed || found.fanartRefused:
			status = musicStatusFailed
		}
		return nil
	}, nil)
	if err == nil && found.fanartRefused && status != lookupSkipped {
		albums, listErr := s.queries.ListMusicianAlbumIDs(ctx, row.ID)
		if listErr == nil {
			s.retryLookupsLater(albums)
		}
	}
	return status, changed, err
}
