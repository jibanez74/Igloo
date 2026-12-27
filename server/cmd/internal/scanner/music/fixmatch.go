package music

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner/musicmatch"
	spotifyapi "igloo/cmd/internal/spotify"
)

// Fix match lets an admin choose an album's or an artist's MusicBrainz or
// Spotify match. It is fetched at once through the providers' priority lane
// and locks the entity: its values come before the tags' and other providers'
// (queries/music_metadata.sql) and the worker never searches for it again. It
// replaces the other lookup match; Apple's, settled from the files' own catalog
// ids, stays. Titles, names and grouping stay the tags'.

var (
	ErrMatchEntityNotFound = errors.New("not found")
	ErrMatchProviderOff    = errors.New("the provider is not enabled")
	ErrMatchUnknown        = errors.New("the provider does not list this id")
	ErrMatchClaimed        = errors.New("another entity holds this match")
	ErrMatchProviderFailed = errors.New("the provider failed")
)

// The priority lane holds the worker's requests back while it waits out the
// service's refusals, so a fix's request is bounded.
const fixLookupBudget = 10 * time.Second

func fixLookupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(providerhttp.WithPriority(ctx), fixLookupBudget)
}

// matchEntityError reports a missing album or musician row as
// ErrMatchEntityNotFound.
func matchEntityError(err error) error {
	missing := errors.Is(err, sql.ErrNoRows)
	if missing {
		return ErrMatchEntityNotFound
	}
	return err
}

// Both providers answer an id they do not list with 404 and a malformed one
// with 400; asking again helps neither.
func matchUnknown(err error) bool {
	if errors.Is(err, providerhttp.ErrNotFound) || errors.Is(err, providerhttp.ErrBadRequest) {
		return true
	}
	status, ok := errors.AsType[*spotifyapi.StatusError](err)
	return ok && (status.StatusCode == http.StatusNotFound || status.StatusCode == http.StatusBadRequest)
}

func providerFailed(err error) error {
	return fmt.Errorf("%w: %w", ErrMatchProviderFailed, err)
}

func manualMatch(candidate string) *resolvedMatch {
	return &resolvedMatch{status: musicStatusMatched, reason: helpers.NullString(musicReasonManual), candidate: helpers.NullString(candidate)}
}

func (s *Scanner) FixAlbumMatch(ctx context.Context, albumID int64, provider, id string) error {
	settings := s.LookupSettings()
	switch provider {
	case musicProviderMusicBrainz:
		if !settings.Enabled || s.MusicBrainz == nil {
			return ErrMatchProviderOff
		}
		return s.fixAlbumMusicBrainz(ctx, s.MusicBrainz(settings.MusicBrainzURL), albumID, id)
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
	row, err := s.Queries.GetMusicAlbumMusicBrainzLookup(ctx, albumID)
	if err != nil {
		return matchEntityError(err)
	}
	lookupCtx, cancel := fixLookupContext(ctx)
	releases, err := service.GroupReleases(lookupCtx, groupID)
	cancel()
	if matchUnknown(err) || (err == nil && len(releases) == 0) {
		return ErrMatchUnknown
	}
	if err != nil {
		return providerFailed(err)
	}
	// The fix drops the album's Spotify match, so Spotify's count, which may
	// be the wrong edition the admin is correcting, does not pick the release.
	row.ProviderTotalTracks = row.AppleTotalTracks
	release := releases[0]
	closest, _, ok := musicmatch.Closest(musicBrainzLocalAlbum(row), candidates(releases))
	if ok {
		release = releaseByID(releases, closest.ID)
	}

	var tracks []int64
	err = s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicAlbumMusicBrainzLookup(ctx, albumID)
		if err != nil {
			return matchEntityError(err)
		}
		tracks, err = dropAlbumLookupMatches(ctx, q, albumID, current.MatchedReleaseGroupID.String != release.GroupID, false)
		if err != nil {
			return err
		}
		_, err = q.SetMusicAlbumMatchLock(ctx, database.SetMusicAlbumMatchLockParams{MatchLocked: helpers.NullString(musicProviderMusicBrainz), ID: albumID})
		if err != nil {
			return err
		}
		err = q.SaveMusicAlbumMusicBrainz(ctx, musicBrainzAlbumParams(albumID, release))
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
		return saveProviderOutcome(ctx, q, s.Now().UnixMilli(), musicProviderMusicBrainz, musicEntityAlbum, albumID, manualMatch(release.ID))
	}, nil)
	if err != nil {
		return err
	}
	s.albumFixed(albumID, tracks)
	return nil
}

func (s *Scanner) fixAlbumSpotify(ctx context.Context, service SpotifyService, albumID int64, id string) error {
	_, err := s.Queries.GetMusicAlbumSpotifyLookup(ctx, albumID)
	if err != nil {
		return matchEntityError(err)
	}
	lookupCtx, cancel := fixLookupContext(ctx)
	album, err := service.GetAlbum(lookupCtx, spotifyapi.ID(id))
	cancel()
	if matchUnknown(err) {
		return ErrMatchUnknown
	}
	if err != nil {
		return providerFailed(err)
	}

	var tracks []int64
	runID := s.Now().UnixMilli()
	err = s.tx.Run(ctx, func(q *database.Queries) error {
		_, err := q.GetMusicAlbumSpotifyLookup(ctx, albumID)
		if err != nil {
			return matchEntityError(err)
		}
		release, claimed, err := spotifyAlbumClaim(ctx, q, albumID, album.ID.String())
		if err != nil {
			return err
		}
		if claimed {
			return ErrMatchClaimed
		}
		// An album its last track left lets go of the id, as the Spotify
		// stage has it let go.
		if release != 0 {
			err = relinquishSpotifyAlbum(ctx, q, runID, release, album.ID.String())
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
		_, err = linkSpotifyTracks(ctx, q, runID, pairAlbumTracks(rows, album.Tracks, false, s.Now()))
		return err
	}, nil)
	if err != nil {
		return err
	}
	s.albumFixed(albumID, tracks)
	return nil
}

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
	err = clearSpotifyAlbum(ctx, q, albumID)
	if err != nil {
		return nil, err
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

func (s *Scanner) RefreshAlbum(ctx context.Context, albumID int64) error {
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		_, err := q.GetMusicAlbumMusicBrainzLookup(ctx, albumID)
		if err != nil {
			return matchEntityError(err)
		}
		return q.DeleteMusicAlbumLookupOutcomes(ctx, albumID)
	}, nil)
	if err != nil {
		return err
	}
	s.lookUpFirst([]int64{albumID})
	return nil
}

func (s *Scanner) albumFixed(albumID int64, tracks []int64) {
	for _, id := range tracks {
		s.InvalidateCommittedTrack(id)
	}
	s.noteLookupChange()
	s.LookupsChanged()
	s.lookUpFirst([]int64{albumID})
}

func (s *Scanner) FixMusicianMatch(ctx context.Context, musicianID int64, provider, id string) error {
	settings := s.LookupSettings()
	_, err := s.Queries.GetMusicianLookup(ctx, musicianID)
	if err != nil {
		return matchEntityError(err)
	}
	switch provider {
	case musicProviderMusicBrainz:
		if !settings.Enabled || s.MusicBrainz == nil {
			return ErrMatchProviderOff
		}
		lookupCtx, cancel := fixLookupContext(ctx)
		artist, err := s.MusicBrainz(settings.MusicBrainzURL).Artist(lookupCtx, id)
		cancel()
		if matchUnknown(err) {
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
			return saveProviderOutcome(ctx, q, s.Now().UnixMilli(), musicProviderMusicBrainz, musicEntityMusician, musicianID, manualMatch(artist.ID))
		})
	case musicProviderSpotify:
		service := s.spotifyService(settings)
		if service == nil {
			return ErrMatchProviderOff
		}
		lookupCtx, cancel := fixLookupContext(ctx)
		artist, err := service.GetArtist(lookupCtx, spotifyapi.ID(id))
		cancel()
		if matchUnknown(err) {
			return ErrMatchUnknown
		}
		if err != nil {
			return providerFailed(err)
		}
		return s.saveMusicianFix(ctx, musicianID, provider, "", func(q *database.Queries) error {
			runID := s.Now().UnixMilli()
			spotifyID := sql.NullString{String: artist.ID.String(), Valid: true}
			release, claimed, err := spotifyArtistClaim(ctx, q, musicianID, spotifyID.String)
			if err != nil {
				return err
			}
			if claimed {
				return ErrMatchClaimed
			}
			if release != 0 {
				err = relinquishSpotifyArtist(ctx, q, runID, release, spotifyID.String)
				if err != nil {
					return err
				}
			}
			err = q.SetMusicArtistSpotifyID(ctx, database.SetMusicArtistSpotifyIDParams{SpotifyID: spotifyID, ID: musicianID})
			if err != nil {
				return err
			}
			err = q.SaveMusicianSpotify(ctx, database.SaveMusicianSpotifyParams{MusicianID: musicianID, Thumb: helpers.NullString(spotifyapi.FirstImageURL(artist.Images))})
			if err != nil {
				return err
			}
			return saveProviderOutcome(ctx, q, runID, musicProviderSpotify, musicEntityMusician, musicianID, manualMatch(artist.Name))
		})
	}
	return ErrMatchProviderOff
}

// Photos, background and biography the artist has for the keepArtFor MusicBrainz
// id stay until the worker fetches them again.
func (s *Scanner) saveMusicianFix(ctx context.Context, musicianID int64, provider, keepArtFor string, save func(*database.Queries) error) error {
	var albums []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicianLookup(ctx, musicianID)
		if err != nil {
			return matchEntityError(err)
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

// Reads in the fix's own transaction, so a failed read rolls the fix back
// rather than leaving it committed with nothing handed to the worker.
func applyMusicianFix(ctx context.Context, q *database.Queries, musicianID int64) ([]int64, error) {
	err := q.ReconcileMusicArtistMusicBrainzID(ctx, musicianID)
	if err != nil {
		return nil, err
	}
	err = q.ApplyMusicianArt(ctx, musicianID)
	if err != nil {
		return nil, err
	}
	return q.ListMusicianAlbumIDs(ctx, musicianID)
}

func (s *Scanner) ResetMusicianMatch(ctx context.Context, musicianID int64) error {
	var albums []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicianLookup(ctx, musicianID)
		if err != nil {
			return matchEntityError(err)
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

func (s *Scanner) RefreshMusician(ctx context.Context, musicianID int64) error {
	var albums []int64
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		musician, err := q.GetMusicianLookup(ctx, musicianID)
		if err != nil {
			return matchEntityError(err)
		}
		err = q.DeleteMusicianLookupOutcomes(ctx, musicianID)
		if err != nil {
			return err
		}
		// No stage looks a fixed MusicBrainz artist up again: its outcome
		// stays the fix's.
		if musician.MatchLocked.String == musicProviderMusicBrainz && musician.MusicbrainzID.Valid {
			err = saveProviderOutcome(ctx, q, s.Now().UnixMilli(), musicProviderMusicBrainz, musicEntityMusician, musicianID, manualMatch(musician.MusicbrainzID.String))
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
	s.lookUpArtist(albums)
	return nil
}

func (s *Scanner) musicianFixed(albums []int64) {
	s.noteLookupChange()
	s.LookupsChanged()
	s.lookUpArtist(albums)
}

// An artist credited on no album asks for a full pass instead, the one pass
// that reads such artists; it waits for a running pass rather than cancel it.
func (s *Scanner) lookUpArtist(albums []int64) {
	if len(albums) == 0 {
		s.lookups.request(lookupRequest{full: true})
		return
	}
	s.lookUpFirst(albums)
}
