package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner/musicmatch"
	spotifyapi "igloo/cmd/internal/spotify"
)

// Fix match lets an admin choose an album's or an artist's match on
// MusicBrainz or Spotify. The choice is fetched at once, through the
// providers' priority lane, and locks the entity: its values come before the
// tags' and the other lookup providers' (queries/music_metadata.sql), the
// worker never searches for it again, and a refresh fetches it again by its
// id. The match replaces the entity's other lookup match, MusicBrainz's or
// Spotify's; Apple's, which a scan settles from the files' own catalog ids,
// stays. Reset to automatic drops the lock and every lookup match, and
// refresh forgets the lookups' outcomes; both then hand the entity to the
// worker ahead of everything else. None of them changes what an album or an
// artist is: titles, names and grouping stay the tags'.

var (
	// ErrMatchEntityNotFound is an album or artist that does not exist.
	ErrMatchEntityNotFound = errors.New("not found")
	// ErrMatchProviderOff is a provider the settings leave out: MusicBrainz
	// switched off, or Spotify without credentials.
	ErrMatchProviderOff = errors.New("the provider is not enabled")
	// ErrMatchUnknown is an id the provider does not list.
	ErrMatchUnknown = errors.New("the provider does not list this id")
	// ErrMatchClaimed is a Spotify id another album or artist holds.
	ErrMatchClaimed = errors.New("another entity holds this match")
	// ErrMatchProviderFailed wraps a provider's failure to answer.
	ErrMatchProviderFailed = errors.New("the provider failed")
)

// providerFailed wraps a provider's error, ErrMatchUnknown aside.
func providerFailed(err error) error {
	return fmt.Errorf("%w: %w", ErrMatchProviderFailed, err)
}

// manualMatch is the outcome of a match an admin fixed.
func manualMatch(candidate string) *resolvedMatch {
	return &resolvedMatch{status: musicStatusMatched, reason: helpers.NullString(musicReasonManual), candidate: helpers.NullString(candidate)}
}

// FixAlbumMatch matches the album with a MusicBrainz release group, whose
// release closest to the album's tracks it takes, or with a Spotify album.
func (s *Scanner) FixAlbumMatch(ctx context.Context, albumID int64, provider, id string) error {
	settings := s.lookupSettings()
	switch provider {
	case musicProviderMusicBrainz:
		if !settings.Enabled || s.musicBrainz == nil {
			return ErrMatchProviderOff
		}
		return s.fixAlbumMusicBrainz(ctx, s.musicBrainz(settings.MusicBrainzURL), albumID, id)
	case musicProviderSpotify:
		service := s.spotifyService(settings)
		if service == nil {
			return ErrMatchProviderOff
		}
		return s.fixAlbumSpotify(ctx, service, albumID, id)
	}
	return ErrMatchProviderOff
}

func (s *Scanner) fixAlbumMusicBrainz(ctx context.Context, service MusicBrainzService, albumID int64, groupID string) error {
	row, err := s.queries.GetMusicAlbumMusicBrainzLookup(ctx, albumID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrMatchEntityNotFound
	}
	if err != nil {
		return err
	}
	releases, err := service.GroupReleases(providerhttp.WithPriority(ctx), groupID)
	if errors.Is(err, musicbrainz.ErrNotFound) || (err == nil && len(releases) == 0) {
		return ErrMatchUnknown
	}
	if err != nil {
		return providerFailed(err)
	}
	local := musicmatch.Album{Title: row.Title, Artist: row.Musician.String, ArtistIDs: musicBrainzIDs(row.TagAlbumArtistIds), Tracks: int(row.TrackCount), Year: int(row.Year.Int64)}
	release := releases[0]
	closest, _, ok := musicmatch.Closest(local, candidates(releases))
	if ok {
		release = releaseByID(releases, closest.ID)
	}

	var tracks []int64
	err = s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicAlbumMusicBrainzLookup(ctx, albumID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMatchEntityNotFound
		}
		if err != nil {
			return err
		}
		tracks, err = dropAlbumLookupMatches(ctx, q, albumID, current.MatchedReleaseGroupID.String != release.GroupID, false)
		if err != nil {
			return err
		}
		_, err = q.SetMusicAlbumMatchLock(ctx, database.SetMusicAlbumMatchLockParams{MatchLocked: helpers.NullString(musicProviderMusicBrainz), ID: albumID})
		if err != nil {
			return err
		}
		params := database.SaveMusicAlbumMusicBrainzParams{
			AlbumID: albumID, ReleaseID: helpers.NullString(release.ID), ReleaseGroupID: helpers.NullString(release.GroupID),
			AlbumType: albumTypeValue(musicBrainzAlbumType(release)),
		}
		if release.TrackCount > 0 {
			params.TotalTracks = helpers.NullInt64(int64(release.TrackCount))
		}
		date, err := helpers.ParseDate(release.Date)
		if err == nil && date.Year() > 0 {
			params.ReleaseDate = helpers.NullString(date.Format(time.DateOnly))
		}
		err = q.SaveMusicAlbumMusicBrainz(ctx, params)
		if err != nil {
			return err
		}
		err = saveCreditArtistIDs(ctx, q, albumID, release.Credits)
		if err != nil {
			return err
		}
		err = applyAlbumValues(ctx, q, albumID)
		if err != nil {
			return err
		}
		return saveProviderOutcome(ctx, q, s.now().UnixMilli(), musicProviderMusicBrainz, musicEntityAlbum, albumID, manualMatch(release.ID))
	}, nil)
	if err != nil {
		return err
	}
	s.albumFixed(albumID, tracks)
	return nil
}

func (s *Scanner) fixAlbumSpotify(ctx context.Context, service SpotifyService, albumID int64, id string) error {
	_, err := s.queries.GetMusicAlbumSpotifyLookup(ctx, albumID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrMatchEntityNotFound
	}
	if err != nil {
		return err
	}
	album, err := service.GetAlbum(ctx, spotifyapi.ID(id))
	if spotifyNotFound(err) {
		return ErrMatchUnknown
	}
	if err != nil {
		return providerFailed(err)
	}

	var tracks []int64
	runID := s.now().UnixMilli()
	err = s.tx.Run(ctx, func(q *database.Queries) error {
		_, err := q.GetMusicAlbumSpotifyLookup(ctx, albumID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMatchEntityNotFound
		}
		if err != nil {
			return err
		}
		spotifyID := sql.NullString{String: album.ID.String(), Valid: true}
		holder, held, err := albumHoldingSpotifyID(ctx, q, spotifyID)
		if err != nil {
			return err
		}
		if held && holder != albumID {
			return ErrMatchClaimed
		}
		// An album its last track left lets go of the id, as the Spotify
		// stage has it let go.
		if holder != 0 && holder != albumID {
			err = releaseSpotifyAlbum(ctx, q, holder)
			if err != nil {
				return err
			}
			err = saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityAlbum, holder, claimedOutcome(spotifyID.String))
			if err != nil {
				return err
			}
		}
		tracks, err = dropAlbumLookupMatches(ctx, q, albumID, true, true)
		if err != nil {
			return err
		}
		_, err = q.SetMusicAlbumMatchLock(ctx, database.SetMusicAlbumMatchLockParams{MatchLocked: helpers.NullString(musicProviderSpotify), ID: albumID})
		if err != nil {
			return err
		}
		err = saveSpotifyAlbumMatch(ctx, q, runID, albumID, album, manualMatch(album.Name))
		if err != nil {
			return err
		}
		rows, err := q.MusicAlbumTracksToLink(ctx, sql.NullInt64{Int64: albumID, Valid: true})
		if err != nil {
			return err
		}
		_, err = linkSpotifyTracks(ctx, q, runID, pairAlbumTracks(rows, album.Tracks, false, s.now()))
		return err
	}, nil)
	if err != nil {
		return err
	}
	s.albumFixed(albumID, tracks)
	return nil
}

// dropAlbumLookupMatches forgets the outcomes of the album's lookups and its
// Spotify match, with its track pairings, and, with newGroup, the covers found
// for its release group; withMusicBrainz drops its MusicBrainz match too. It
// returns the album's tracks, whose pairings may have changed.
func dropAlbumLookupMatches(ctx context.Context, q *database.Queries, albumID int64, newGroup, withMusicBrainz bool) ([]int64, error) {
	album := sql.NullInt64{Int64: albumID, Valid: true}
	tracks, err := q.MusicAlbumTrackIDs(ctx, album)
	if err != nil {
		return nil, err
	}
	err = q.ClearMusicAlbumTrackLinks(ctx, album)
	if err != nil {
		return nil, err
	}
	err = q.DeleteMusicAlbumLookupOutcomes(ctx, albumID)
	if err != nil {
		return nil, err
	}
	for _, clear := range []func(context.Context, int64) error{q.ClearMusicAlbumSpotify, q.ClearMusicAlbumSpotifyFallback} {
		err = clear(ctx, albumID)
		if err != nil {
			return nil, err
		}
	}
	if withMusicBrainz {
		err = q.SaveMusicAlbumMusicBrainz(ctx, database.SaveMusicAlbumMusicBrainzParams{AlbumID: albumID})
		if err != nil {
			return nil, err
		}
	}
	if newGroup {
		err = q.ClearMusicAlbumCoverArt(ctx, albumID)
		if err != nil {
			return nil, err
		}
	}
	return tracks, nil
}

// applyAlbumValues runs every rule that reads the album's lookup values and
// its lock.
func applyAlbumValues(ctx context.Context, q *database.Queries, albumID int64) error {
	return applySpotifyAlbumValues(ctx, q, albumID)
}

// ResetAlbumMatch unlocks the album and drops its lookup matches, for the
// worker to look it up again from its tags.
func (s *Scanner) ResetAlbumMatch(ctx context.Context, albumID int64) error {
	var tracks []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		rows, err := q.SetMusicAlbumMatchLock(ctx, database.SetMusicAlbumMatchLockParams{ID: albumID})
		if err != nil {
			return err
		}
		if rows == 0 {
			return ErrMatchEntityNotFound
		}
		tracks, err = dropAlbumLookupMatches(ctx, q, albumID, true, true)
		if err != nil {
			return err
		}
		return applyAlbumValues(ctx, q, albumID)
	}, nil)
	if err != nil {
		return err
	}
	s.albumFixed(albumID, tracks)
	return nil
}

// RefreshAlbum forgets the outcomes of the album's lookups, for the worker to
// look it up again ahead of everything else: by its tags, or, for a fixed
// match, by the match's id. Its own art is read again too.
func (s *Scanner) RefreshAlbum(ctx context.Context, albumID int64) error {
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		_, err := q.GetMusicAlbumMusicBrainzLookup(ctx, albumID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMatchEntityNotFound
		}
		if err != nil {
			return err
		}
		return q.DeleteMusicAlbumLookupOutcomes(ctx, albumID)
	}, nil)
	if err != nil {
		return err
	}
	s.lookUpFirst([]int64{albumID})
	return nil
}

// albumFixed tells the rest of the app what a fix or reset changed, and
// hands the album to the worker.
func (s *Scanner) albumFixed(albumID int64, tracks []int64) {
	for _, id := range tracks {
		s.invalidateCommittedTrack(id)
	}
	s.noteLookupChange()
	s.lookupsChanged()
	s.lookUpFirst([]int64{albumID})
}

// FixMusicianMatch matches the artist with a MusicBrainz or a Spotify artist.
func (s *Scanner) FixMusicianMatch(ctx context.Context, musicianID int64, provider, id string) error {
	settings := s.lookupSettings()
	_, err := s.queries.GetMusicianLookup(ctx, musicianID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrMatchEntityNotFound
	}
	if err != nil {
		return err
	}
	switch provider {
	case musicProviderMusicBrainz:
		if !settings.Enabled || s.musicBrainz == nil {
			return ErrMatchProviderOff
		}
		artist, err := s.musicBrainz(settings.MusicBrainzURL).Artist(providerhttp.WithPriority(ctx), id)
		if errors.Is(err, musicbrainz.ErrNotFound) {
			return ErrMatchUnknown
		}
		if err != nil {
			return providerFailed(err)
		}
		return s.saveMusicianFix(ctx, musicianID, provider, artist.ID, func(q *database.Queries) error {
			err := q.SaveMusicianMusicBrainzID(ctx, database.SaveMusicianMusicBrainzIDParams{MusicianID: musicianID, MusicbrainzID: helpers.NullString(artist.ID)})
			if err != nil {
				return err
			}
			return saveProviderOutcome(ctx, q, s.now().UnixMilli(), musicProviderMusicBrainz, musicEntityMusician, musicianID, manualMatch(artist.ID))
		})
	case musicProviderSpotify:
		service := s.spotifyService(settings)
		if service == nil {
			return ErrMatchProviderOff
		}
		artist, err := service.GetArtist(ctx, spotifyapi.ID(id))
		if spotifyNotFound(err) {
			return ErrMatchUnknown
		}
		if err != nil {
			return providerFailed(err)
		}
		return s.saveMusicianFix(ctx, musicianID, provider, "", func(q *database.Queries) error {
			runID := s.now().UnixMilli()
			spotifyID := sql.NullString{String: artist.ID.String(), Valid: true}
			holder, held, err := musicianHoldingSpotifyID(ctx, q, spotifyID)
			if err != nil {
				return err
			}
			if held && holder != musicianID {
				return ErrMatchClaimed
			}
			if holder != 0 && holder != musicianID {
				err = releaseSpotifyArtist(ctx, q, holder)
				if err != nil {
					return err
				}
				err = saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, holder, claimedOutcome(spotifyID.String))
				if err != nil {
					return err
				}
			}
			err = q.SetMusicArtistSpotifyID(ctx, database.SetMusicArtistSpotifyIDParams{SpotifyID: spotifyID, ID: musicianID})
			if err != nil {
				return err
			}
			err = q.SaveMusicianSpotify(ctx, database.SaveMusicianSpotifyParams{MusicianID: musicianID, Thumb: helpers.NullString(firstImageURL(artist.Images))})
			if err != nil {
				return err
			}
			return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, musicianID, manualMatch(artist.Name))
		})
	}
	return ErrMatchProviderOff
}

// saveMusicianFix locks the artist on provider after dropping its lookup
// matches, and then save stores the match. The photos, background and
// biography the artist has for the MusicBrainz id keepArtFor stay until the
// worker fetches them again.
func (s *Scanner) saveMusicianFix(ctx context.Context, musicianID int64, provider, keepArtFor string, save func(*database.Queries) error) error {
	var albums []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicianLookup(ctx, musicianID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMatchEntityNotFound
		}
		if err != nil {
			return err
		}
		err = dropMusicianLookupMatches(ctx, q, current, keepArtFor)
		if err != nil {
			return err
		}
		_, err = q.SetMusicianMatchLock(ctx, database.SetMusicianMatchLockParams{MatchLocked: helpers.NullString(provider), ID: musicianID})
		if err != nil {
			return err
		}
		err = save(q)
		if err != nil {
			return err
		}
		albums, err = applyMusicianFix(ctx, q, musicianID)
		return err
	}, nil)
	if err != nil {
		return err
	}
	s.musicianFixed(albums)
	return nil
}

// dropMusicianLookupMatches forgets the outcomes of the artist's lookups, its
// Spotify match, and the MusicBrainz id the worker found, with the photos,
// backgrounds and biography that came by it, unless the artist's id is
// keepArtFor.
func dropMusicianLookupMatches(ctx context.Context, q *database.Queries, current database.GetMusicianLookupRow, keepArtFor string) error {
	err := q.DeleteMusicianLookupOutcomes(ctx, current.ID)
	if err != nil {
		return err
	}
	if current.SpotifyID.Valid {
		err = releaseSpotifyArtist(ctx, q, current.ID)
		if err != nil {
			return err
		}
	}
	if keepArtFor != "" && current.MusicbrainzID.String == keepArtFor {
		return nil
	}
	err = q.ClearMusicianLookups(ctx, current.ID)
	if err != nil {
		return err
	}
	return q.SetMusicianSummary(ctx, database.SetMusicianSummaryParams{ID: current.ID})
}

// applyMusicianValues runs every rule that reads the artist's lookup values
// and its lock.
func applyMusicianValues(ctx context.Context, q *database.Queries, musicianID int64) error {
	err := q.ReconcileMusicArtistMusicBrainzID(ctx, musicianID)
	if err != nil {
		return err
	}
	return q.ApplyMusicianArt(ctx, musicianID)
}

// applyMusicianFix applies the artist's values after a fix or reset, and
// lists the albums the worker reads the artist from. It reads them in the
// fix's own transaction, so a failed read rolls the fix back rather than
// leaving it committed with nothing handed to the worker.
func applyMusicianFix(ctx context.Context, q *database.Queries, musicianID int64) ([]int64, error) {
	err := applyMusicianValues(ctx, q, musicianID)
	if err != nil {
		return nil, err
	}
	return q.ListMusicianAlbumIDs(ctx, musicianID)
}

// ResetMusicianMatch unlocks the artist and drops its lookup matches, for the
// worker to look it up again from its tags.
func (s *Scanner) ResetMusicianMatch(ctx context.Context, musicianID int64) error {
	var albums []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicianLookup(ctx, musicianID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMatchEntityNotFound
		}
		if err != nil {
			return err
		}
		_, err = q.SetMusicianMatchLock(ctx, database.SetMusicianMatchLockParams{ID: musicianID})
		if err != nil {
			return err
		}
		err = dropMusicianLookupMatches(ctx, q, current, "")
		if err != nil {
			return err
		}
		albums, err = applyMusicianFix(ctx, q, musicianID)
		return err
	}, nil)
	if err != nil {
		return err
	}
	s.musicianFixed(albums)
	return nil
}

// RefreshMusician forgets the outcomes of the artist's lookups, for the
// worker to look it up again ahead of everything else: its photo, background
// and biography by its MusicBrainz id, its Spotify match by its id, and, for
// an artist with no id and no fixed match, a search by its name.
func (s *Scanner) RefreshMusician(ctx context.Context, musicianID int64) error {
	var albums []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		musician, err := q.GetMusicianLookup(ctx, musicianID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrMatchEntityNotFound
		}
		if err != nil {
			return err
		}
		err = q.DeleteMusicianLookupOutcomes(ctx, musicianID)
		if err != nil {
			return err
		}
		// No stage looks a fixed MusicBrainz artist up again: its outcome
		// stays the fix's.
		if musician.MatchLocked.String == musicProviderMusicBrainz && musician.MusicbrainzID.Valid {
			err = saveProviderOutcome(ctx, q, s.now().UnixMilli(), musicProviderMusicBrainz, musicEntityMusician, musicianID, manualMatch(musician.MusicbrainzID.String))
			if err != nil {
				return err
			}
		}
		// The worker reads artists from their albums. Listing them in the
		// transaction that drops the outcomes means a failed read drops
		// nothing.
		albums, err = q.ListMusicianAlbumIDs(ctx, musicianID)
		return err
	}, nil)
	if err != nil {
		return err
	}
	s.lookUpFirst(albums)
	return nil
}

// musicianFixed tells the rest of the app what a fix or reset changed, and
// hands the artist's albums, which the worker reads its artists from, to the
// worker.
func (s *Scanner) musicianFixed(albums []int64) {
	s.noteLookupChange()
	s.lookupsChanged()
	s.lookUpFirst(albums)
}
