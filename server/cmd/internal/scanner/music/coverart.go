package music

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/fanarttv"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/providerhttp"
)

// The cover-art stage gives albums with no cover of their own, and none from
// Apple, the front cover of their MusicBrainz release group: the Cover Art
// Archive's, else fanart.tv's with a key. Either wins over the album's Spotify
// match cover; a cover Apple sets later wins over all of them.

const StageCoverArt LookupStage = "cover-art"

const (
	musicProviderCoverArt = "coverartarchive"
	musicProviderFanart   = "fanarttv"
	artReasonNone         = "no_art"
)

type CoverArtService interface {
	GroupFront(ctx context.Context, groupID string) (string, error)
}

type FanartService interface {
	Artist(ctx context.Context, mbid string) (fanarttv.Artist, error)
	AlbumCover(ctx context.Context, groupID string) (string, error)
}

type coverArtFound struct {
	caa, fanart   *lookedUp
	fanartRefused bool
}

// A cover the album holds came from an earlier lookup, so a failed lookup that
// found none of its own is not a match.
func (f coverArtFound) keptAfterFailure() bool {
	failed := f.fanartRefused
	for _, looked := range []*lookedUp{f.caa, f.fanart} {
		if looked == nil {
			continue
		}
		if !looked.failed && looked.url != "" {
			return false
		}
		failed = failed || looked.failed
	}
	return failed
}

// An album that lost its release group still holding covers found for it is
// due too: they are not its, and the stage drops them without asking.
func needsCoverArt(row database.GetMusicAlbumCoverArtLookupRow, withFanart bool, now time.Time) bool {
	group := row.MusicbrainzReleaseGroupID.String
	if row.CoverLocal.Valid {
		return false
	}
	if group == "" {
		return row.CaaCover.Valid || row.FanarttvCover.Valid
	}
	if row.CoverSource.Valid && row.CoverSource != row.ArtCover {
		return false
	}
	if outcomeDue(row.CaaStatus, row.CaaCandidate, row.CaaRetryAfter, group, now) {
		return true
	}
	if withFanart && !row.CaaCover.Valid && outcomeDue(row.FanarttvStatus, row.FanarttvCandidate, row.FanarttvRetryAfter, group, now) {
		return true
	}
	return row.CoverSource != stageCover(row)
}

// Spotify's first for a match fixed on Spotify, else the archive's, fanart.tv's,
// then Spotify's.
func stageCover(row database.GetMusicAlbumCoverArtLookupRow) sql.NullString {
	if row.MatchLocked.String == musicProviderSpotify {
		return firstValid(row.SpotifyCover, row.CaaCover, row.FanarttvCover)
	}
	return firstValid(row.CaaCover, row.FanarttvCover, row.SpotifyCover)
}

func (s *Scanner) coverArtStage(ctx context.Context, ids []int64) error {
	settings := s.LookupSettings()
	if !settings.Enabled || s.CoverArt == nil {
		return nil
	}
	var fanart FanartService
	if settings.FanartKey != "" && s.Fanart != nil {
		fanart = s.Fanart(settings.FanartKey)
	}
	now := s.Now()
	albums, err := readDue(ctx, ids, s.Queries.GetMusicAlbumCoverArtLookup, func(row database.GetMusicAlbumCoverArtLookupRow) (bool, error) {
		return needsCoverArt(row, fanart != nil, now), nil
	})
	if err != nil {
		return err
	}
	runID := s.Now().UnixMilli()
	return runLookupStage(ctx, s, lookupStage[database.GetMusicAlbumCoverArtLookupRow, coverArtFound]{
		name: StageCoverArt, label: "cover art", settings: settings, items: albums, art: true,
		id: func(row database.GetMusicAlbumCoverArtLookupRow) int64 { return row.ID },
		albums: func(_ context.Context, rows []database.GetMusicAlbumCoverArtLookupRow) ([]int64, error) {
			return rowIDs(rows, func(row database.GetMusicAlbumCoverArtLookupRow) int64 { return row.ID }), nil
		},
		look: func(ctx context.Context, row database.GetMusicAlbumCoverArtLookupRow) (coverArtFound, error) {
			return s.lookUpCoverArt(ctx, fanart, row, now)
		},
		save: func(ctx context.Context, row database.GetMusicAlbumCoverArtLookupRow, found coverArtFound, _ error) (string, bool, error) {
			return s.saveCoverArt(ctx, runID, row, found)
		},
	})
}

func (s *Scanner) lookUpCoverArt(ctx context.Context, fanart FanartService, row database.GetMusicAlbumCoverArtLookupRow, now time.Time) (coverArtFound, error) {
	group := row.MusicbrainzReleaseGroupID.String
	var found coverArtFound
	if group == "" {
		return found, nil
	}
	caaCover := row.CaaCover.String
	if outcomeDue(row.CaaStatus, row.CaaCandidate, row.CaaRetryAfter, group, now) {
		url, err := s.CoverArt.GroupFront(ctx, group)
		found.caa = &lookedUp{url: url}
		if err != nil && !errors.Is(err, providerhttp.ErrNotFound) {
			found.caa.failed = true
			return found, err
		}
		caaCover = url
	}
	if fanart == nil || caaCover != "" || !outcomeDue(row.FanarttvStatus, row.FanarttvCandidate, row.FanarttvRetryAfter, group, now) {
		return found, nil
	}
	// fanart.tv only fills gaps, so its failure is its own outcome: it never costs
	// what the archive answered or stops the stage. A refusal records nothing and
	// the next pass asks again.
	url, err := fanart.AlbumCover(ctx, group)
	switch {
	case errors.Is(err, providerhttp.ErrUnavailable):
		found.fanartRefused = true
		return found, nil
	case err != nil && !errors.Is(err, providerhttp.ErrNotFound):
		found.fanart = &lookedUp{failed: true}
		return found, nil
	}
	found.fanart = &lookedUp{url: url}
	return found, nil
}

// Writes nothing for an album deleted since it was read, or whose release group
// changed meanwhile.
func (s *Scanner) saveCoverArt(ctx context.Context, runID int64, row database.GetMusicAlbumCoverArtLookupRow, found coverArtFound) (string, bool, error) {
	group := row.MusicbrainzReleaseGroupID.String
	status, changed := musicStatusUnmatched, false
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicAlbumCoverArtLookup(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			status = lookupSkipped
			return nil
		}
		if err != nil {
			return err
		}
		// A match fixed meanwhile gave the album another release group: what
		// was found for this one is not its.
		if current.MusicbrainzReleaseGroupID != row.MusicbrainzReleaseGroupID {
			status = lookupSkipped
			return nil
		}
		// A cover found for another release group, or for an album with none, is not
		// its. art_group, not the outcomes a refresh may have forgotten, says which
		// group the covers are for.
		caa, fanart := current.CaaCover, current.FanarttvCover
		if group == "" || current.ArtGroup.String != group {
			// The outcomes that found the dropped covers go with them, so a group the
			// album gets back is asked again.
			if caa.Valid || fanart.Valid {
				err = q.DeleteMusicAlbumArtOutcomes(ctx, row.ID)
				if err != nil {
					return err
				}
			}
			caa, fanart = sql.NullString{}, sql.NullString{}
		}
		if found.caa != nil && !found.caa.failed {
			caa = helpers.NullString(found.caa.url)
		}
		if found.fanart != nil && !found.fanart.failed {
			fanart = helpers.NullString(found.fanart.url)
		}
		err = q.SaveMusicAlbumCoverArt(ctx, database.SaveMusicAlbumCoverArtParams{AlbumID: row.ID, CaaCover: caa, FanarttvCover: fanart, ArtGroup: helpers.NullString(group)})
		if err != nil {
			return err
		}
		err = q.ApplyMusicAlbumArtCover(ctx, row.ID)
		if err != nil {
			return err
		}
		err = q.SetMusicAlbumArtCover(ctx, row.ID)
		if err != nil {
			return err
		}
		for provider, looked := range map[string]*lookedUp{musicProviderCoverArt: found.caa, musicProviderFanart: found.fanart} {
			if looked == nil {
				continue
			}
			err = saveProviderOutcome(ctx, q, runID, provider, musicEntityAlbum, row.ID, looked.outcome(group, artReasonNone))
			if err != nil {
				return err
			}
		}
		saved, err := q.GetMusicAlbumCoverArtLookup(ctx, row.ID)
		if err != nil {
			return err
		}
		changed = saved.CoverSource != current.CoverSource
		switch {
		case !found.keptAfterFailure() && firstValid(saved.CaaCover, saved.FanarttvCover).Valid && saved.CoverSource == saved.ArtCover:
			status = musicStatusMatched
		case (found.caa != nil && found.caa.failed) || (found.fanart != nil && found.fanart.failed) || found.fanartRefused:
			status = musicStatusFailed
		}
		return nil
	}, nil)
	if err == nil && found.fanartRefused && status != lookupSkipped {
		s.retryLookupsLater([]int64{row.ID})
	}
	return status, changed, err
}

func firstValid(values ...sql.NullString) sql.NullString {
	for _, value := range values {
		if value.Valid {
			return value
		}
	}
	return sql.NullString{}
}
