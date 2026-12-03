package music

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/musicmatch"
)

// The MusicBrainz stage of the background worker finds each album's release
// on MusicBrainz: the one its tags name, else the release of the release
// group its tags name whose track count agrees best, else the best-scoring
// result of a search by title and album artist. A match stores the release,
// its release group, date, type and track count as fallbacks for what the
// album's tracks leave out; it never changes what the album is.

// StageMusicBrainz mirrors the lookups stage enum in docs/openapi.json.
const StageMusicBrainz LookupStage = "musicbrainz"

// lookupRetryDelay is how long the albums a stage could not look up
// wait for a pass of their own, unless a scan's pass reaches them first; it
// matches the twelve hours between Jellyfin's library scans.
const lookupRetryDelay = 12 * time.Hour

const (
	musicProviderMusicBrainz = "musicbrainz"
	// The reasons of a MusicBrainz outcome: how it matched, or why not.
	musicBrainzReasonRelease = "release"
	musicBrainzReasonGroup   = "release_group"
	musicBrainzReasonSearch  = "search"
	musicBrainzReasonNoMatch = "no_match"
	// musicReasonManual is the reason of any provider's match an admin fixed.
	musicReasonManual = "manual"
)

// MusicBrainzService is the part of the MusicBrainz client the worker uses.
type MusicBrainzService interface {
	Release(ctx context.Context, id string) (musicbrainz.Release, error)
	GroupReleases(ctx context.Context, groupID string) ([]musicbrainz.Release, error)
	SearchReleases(ctx context.Context, title, artist string) ([]musicbrainz.Release, error)
	SearchArtists(ctx context.Context, name string) ([]musicbrainz.Artist, error)
	Artist(ctx context.Context, id string) (musicbrainz.Artist, error)
}

// LookupSettings is what the worker's lookup stages read from the settings
// at each pass: whether the keyless stages run, which MusicBrainz service
// they read, the keys of TheAudioDB, blank for its public key, and of
// fanart.tv, blank to leave it out, and the Spotify app credentials, blank to
// leave Spotify out.
type LookupSettings struct {
	Enabled             bool
	MusicBrainzURL      string
	AudioDBKey          string
	FanartKey           string
	SpotifyClientID     string
	SpotifyClientSecret string
}

// musicBrainzMatch is what a lookup found for one album: its outcome, and
// the release when it matched.
type musicBrainzMatch struct {
	outcome resolvedMatch
	release *musicbrainz.Release
}

// musicBrainzBasis is the ids an album's lookup starts from: the release of
// its fixed MusicBrainz match, else the release most of its tracks carry and
// their release group, which a release MusicBrainz does not know falls back
// to, else none. The outcome keeps it as its candidate, so tags that come to
// name another id look the album up again. A lone group id is marked as one,
// so an id moved from the release tag to the group tag, as a mistagged group
// corrected, is another basis too.
func musicBrainzBasis(row database.GetMusicAlbumMusicBrainzLookupRow) string {
	if row.MatchLocked.String == musicProviderMusicBrainz {
		return row.MatchedReleaseID.String
	}
	if row.TagReleaseID != "" && row.TagReleaseGroupID != "" {
		return row.TagReleaseID + " " + row.TagReleaseGroupID
	}
	if row.TagReleaseID != "" {
		return row.TagReleaseID
	}
	if row.TagReleaseGroupID != "" {
		return "group " + row.TagReleaseGroupID
	}
	return ""
}

// needsMusicBrainz reports an album to look up: one with no outcome, a failed
// one whose wait has passed, or one whose tags now name another id than the
// lookup started from. An album whose match was fixed on Spotify is never
// looked up, and one fixed on MusicBrainz only by its release's id.
func needsMusicBrainz(row database.GetMusicAlbumMusicBrainzLookupRow, now time.Time) bool {
	switch row.MatchLocked.String {
	case musicProviderSpotify:
		return false
	case musicProviderMusicBrainz:
		if !row.MatchedReleaseID.Valid {
			return false
		}
	}
	return outcomeDue(row.Status, row.Candidate, row.RetryAfter, musicBrainzBasis(row), now)
}

// musicBrainzStage looks up the albums in ids that need it. It reports how
// many of ids it got through; a stage that cannot run, or that an outage
// stops, gets through them all. An album the service keeps refusing is
// skipped, as Jellyfin skips it, and the pass moves on: throttling says
// nothing about the album, so it records no outcome. The albums a pass
// skipped or did not reach get a pass of their own after
// lookupRetryDelay, unless a scan's pass looks them up first.
func (s *Scanner) musicBrainzStage(ctx context.Context, ids []int64) (int, error) {
	settings := s.lookupSettings()
	if !settings.Enabled || s.musicBrainz == nil {
		return len(ids), nil
	}
	type pending struct {
		index int
		row   database.GetMusicAlbumMusicBrainzLookupRow
	}
	var albums []pending
	now := s.now()
	for i, id := range ids {
		row, err := s.queries.GetMusicAlbumMusicBrainzLookup(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if needsMusicBrainz(row, now) {
			albums = append(albums, pending{index: i, row: row})
		}
	}
	// A pass with nothing to look up leaves the latest stage's line as it is.
	if len(albums) == 0 {
		return len(ids), nil
	}

	started := s.now()
	stage := StageMusicBrainz
	s.setLookups(func(status *LookupStatus) {
		*status = LookupStatus{Stage: &stage, Total: len(albums)}
	})
	service := s.musicBrainz(settings.MusicBrainzURL)
	breaker := scanner.ProviderBreaker{Classify: lookupFailure}
	runID := started.UnixMilli()
	changed := 0
	// left are the albums this stage did not look up, for the retry pass; a
	// settings change asks for a pass of its own and leaves none.
	var left []int64
	defer func() {
		if len(left) > 0 {
			s.retryLookupsLater(left)
		}
	}()
	defer func() {
		status := s.Status().Lookups
		summary := []any{
			"processed", status.Processed, "total", status.Total, "matched", status.Matched, "unmatched", status.Unmatched,
			"failed", status.Failed, "retried_later", len(left), "duration", s.now().Sub(started).Round(time.Millisecond),
		}
		if changed > 0 || status.Failed > 0 {
			s.logger.Info("music MusicBrainz pass finished", summary...)
		} else {
			s.logger.Debug("music MusicBrainz pass finished", summary...)
		}
	}()
	unreached := func(from int) {
		for _, album := range albums[from:] {
			left = append(left, album.row.ID)
		}
	}
	for i, album := range albums {
		if ctx.Err() != nil {
			unreached(i)
			return album.index, ctx.Err()
		}
		// A settings save that turns the stage off or moves it to another
		// service asks for a pass of its own.
		if s.lookupSettings() != settings {
			left = nil
			return len(ids), nil
		}
		match, err := s.lookUpMusicBrainz(ctx, service, album.row)
		if ctx.Err() != nil {
			unreached(i)
			return album.index, ctx.Err()
		}
		breaker.Observe(err)
		if breaker.Stopped {
			s.logger.Warn("MusicBrainz lookups stopped for this pass; the albums left are retried later", "error", err, "retry_in", s.lookupRetryDelay)
			unreached(i)
			return len(ids), nil
		}
		if errors.Is(err, musicbrainz.ErrUnavailable) {
			s.logger.Debug("MusicBrainz kept refusing the album's lookup; skipped", "album_id", album.row.ID)
			left = append(left, album.row.ID)
			s.setLookups(func(status *LookupStatus) {
				status.Processed++
				status.Failed++
			})
			continue
		}
		if err != nil {
			s.logger.Debug("MusicBrainz lookup failed", "album_id", album.row.ID, "error", err)
			match = musicBrainzMatch{outcome: resolvedMatch{status: musicStatusFailed}}
		}
		saved, err := s.saveMusicBrainz(ctx, runID, album.row, match)
		if err != nil {
			if ctx.Err() != nil {
				return album.index, ctx.Err()
			}
			return album.index, err
		}
		if !saved {
			s.setLookups(func(status *LookupStatus) { status.Processed++ })
			continue
		}
		// A miss clears the release an earlier match stored.
		if match.release != nil || (match.outcome.status == musicStatusUnmatched && album.row.MatchedReleaseID.Valid) {
			changed++
			s.noteLookupChange()
		}
		s.setLookups(func(status *LookupStatus) {
			status.Processed++
			switch match.outcome.status {
			case musicStatusMatched:
				status.Matched++
			case musicStatusUnmatched:
				status.Unmatched++
			default:
				status.Failed++
			}
		})
	}
	return len(ids), nil
}

// lookUpMusicBrainz finds the album's release. An id its tags name that
// MusicBrainz does not know falls through to the next way.
func (s *Scanner) lookUpMusicBrainz(ctx context.Context, service MusicBrainzService, row database.GetMusicAlbumMusicBrainzLookupRow) (musicBrainzMatch, error) {
	album := musicBrainzLocalAlbum(row)

	// A fixed match is fetched again by its release, and only by it.
	if row.MatchLocked.String == musicProviderMusicBrainz {
		release, err := service.Release(ctx, musicBrainzBasis(row))
		if errors.Is(err, musicbrainz.ErrNotFound) {
			return musicBrainzMatch{outcome: resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(musicBrainzReasonNoMatch)}}, nil
		}
		if err != nil {
			return musicBrainzMatch{}, err
		}
		return matchedRelease(release, musicReasonManual, sql.NullInt64{}), nil
	}
	if row.TagReleaseID != "" {
		release, err := service.Release(ctx, row.TagReleaseID)
		if err == nil {
			return matchedRelease(release, musicBrainzReasonRelease, sql.NullInt64{}), nil
		}
		if !errors.Is(err, musicbrainz.ErrNotFound) {
			return musicBrainzMatch{}, err
		}
	}
	if row.TagReleaseGroupID != "" {
		releases, err := service.GroupReleases(ctx, row.TagReleaseGroupID)
		if err != nil && !errors.Is(err, musicbrainz.ErrNotFound) {
			return musicBrainzMatch{}, err
		}
		best, score, ok := musicmatch.Closest(album, candidates(releases))
		if ok {
			return matchedRelease(releaseByID(releases, best.ID), musicBrainzReasonGroup, helpers.NullInt64(int64(score))), nil
		}
	}
	return s.searchMusicBrainz(ctx, service, album)
}

// musicBrainzLocalAlbum is the album as MusicBrainz's releases are scored
// against it. Its track count is another provider's, Apple's else Spotify's,
// when one is known, never the earlier MusicBrainz match's: the tags may name
// another release now.
func musicBrainzLocalAlbum(row database.GetMusicAlbumMusicBrainzLookupRow) musicmatch.Album {
	album := musicmatch.Album{
		Title:     row.Title,
		Artist:    row.Musician.String,
		ArtistIDs: musicBrainzIDs(row.TagAlbumArtistIds),
		Tracks:    int(row.TrackCount),
		Year:      int(row.Year.Int64),
	}
	if row.ProviderTotalTracks.Valid && row.ProviderTotalTracks.Int64 > 0 {
		album.Tracks = int(row.ProviderTotalTracks.Int64)
	}
	return album
}

// searchMusicBrainz searches by the title's core and the album artist, then,
// when that finds nothing that agrees, by the title alone. A best match whose
// track count differs from the album's is compared with the rest of its
// release group, which a search seldom returns whole.
func (s *Scanner) searchMusicBrainz(ctx context.Context, service MusicBrainzService, album musicmatch.Album) (musicBrainzMatch, error) {
	core := musicmatch.ParseTitle(album.Title).Core
	artists := []string{album.Artist}
	if musicmatch.IsVariousArtists(album.Artist) {
		artists = []string{""}
	} else {
		artists = append(artists, "")
	}
	var found []musicbrainz.Release
	var best musicmatch.Candidate
	var score int
	ok := false
	for _, artist := range artists {
		releases, err := service.SearchReleases(ctx, core, artist)
		if err != nil {
			return musicBrainzMatch{}, err
		}
		found = releases
		best, score, ok = musicmatch.Best(album, candidates(releases))
		if ok {
			break
		}
	}
	if !ok {
		return musicBrainzMatch{outcome: resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(musicBrainzReasonNoMatch)}}, nil
	}
	release := releaseByID(found, best.ID)
	if album.Tracks > 0 && best.Tracks != album.Tracks && best.Group != "" {
		group, err := service.GroupReleases(ctx, best.Group)
		if err != nil && !errors.Is(err, musicbrainz.ErrNotFound) {
			return musicBrainzMatch{}, err
		}
		closest, closestScore, closer := musicmatch.Closest(album, candidates(group))
		if closer && closestScore > score {
			release, score = releaseByID(group, closest.ID), closestScore
		}
	}
	return matchedRelease(release, musicBrainzReasonSearch, helpers.NullInt64(int64(score))), nil
}

func matchedRelease(release musicbrainz.Release, reason string, score sql.NullInt64) musicBrainzMatch {
	return musicBrainzMatch{
		outcome: resolvedMatch{status: musicStatusMatched, reason: helpers.NullString(reason), score: score},
		release: &release,
	}
}

func releaseByID(releases []musicbrainz.Release, id string) musicbrainz.Release {
	for _, release := range releases {
		if release.ID == id {
			return release
		}
	}
	return musicbrainz.Release{}
}

// candidates maps releases onto the scorer's candidates.
func candidates(releases []musicbrainz.Release) []musicmatch.Candidate {
	out := make([]musicmatch.Candidate, 0, len(releases))
	for _, release := range releases {
		candidate := musicmatch.Candidate{
			ID:        release.ID,
			Title:     release.Title,
			Artist:    release.CreditName(),
			Tracks:    release.TrackCount,
			Year:      releaseYear(release.Date),
			Official:  release.Status == "Official",
			Type:      strings.ToLower(release.PrimaryType),
			Relevance: release.Score,
			Group:     release.GroupID,
		}
		for _, credit := range release.Credits {
			candidate.ArtistIDs = append(candidate.ArtistIDs, credit.ArtistID)
		}
		for _, secondary := range release.SecondaryTypes {
			candidate.SecondaryTypes = append(candidate.SecondaryTypes, strings.ToLower(secondary))
		}
		out = append(out, candidate)
	}
	return out
}

func releaseYear(date string) int {
	parsed, err := helpers.ParseDate(date)
	if err != nil {
		return 0
	}
	return parsed.Year()
}

// musicBrainzAlbumType maps a release group's types onto the album types
// the library stores.
func musicBrainzAlbumType(release musicbrainz.Release) string {
	for _, secondary := range release.SecondaryTypes {
		if strings.EqualFold(secondary, "Compilation") {
			return "compilation"
		}
	}
	switch strings.ToLower(release.PrimaryType) {
	case "album":
		return "album"
	case "single", "ep":
		return "single"
	}
	return ""
}

// saveMusicBrainz stores what the lookup found and the outcome, then
// reconciles the album, whose tags keep winning over the fallbacks. A failed
// lookup keeps the release an earlier one stored, and so does a fixed match
// MusicBrainz no longer lists. It writes nothing, and reports so, for an
// album deleted since it was read, or whose match was fixed or reset
// meanwhile.
func (s *Scanner) saveMusicBrainz(ctx context.Context, runID int64, row database.GetMusicAlbumMusicBrainzLookupRow, match musicBrainzMatch) (bool, error) {
	match.outcome.candidate = helpers.NullString(musicBrainzBasis(row))
	saved := false
	err := s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetMusicAlbumMusicBrainzLookup(ctx, row.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if current.MatchLocked != row.MatchLocked || musicBrainzBasis(current) != musicBrainzBasis(row) {
			return nil
		}
		saved = true
		keepsFixed := row.MatchLocked.Valid && match.release == nil
		if match.outcome.status != musicStatusFailed && !keepsFixed {
			params := database.SaveMusicAlbumMusicBrainzParams{AlbumID: row.ID}
			release := match.release
			if release != nil {
				params = musicBrainzAlbumParams(row.ID, *release)
			}
			err = q.SaveMusicAlbumMusicBrainz(ctx, params)
			if err != nil {
				return err
			}
			if release != nil {
				err = saveCreditArtistIDs(ctx, q, row.ID, release.Credits)
				if err != nil {
					return err
				}
			}
			err = q.ReconcileMusicAlbumProviderTotal(ctx, row.ID)
			if err != nil {
				return err
			}
			err = reconcileAlbum(ctx, q, row.ID)
			if err != nil {
				return err
			}
		}
		return saveProviderOutcome(ctx, q, runID, musicProviderMusicBrainz, musicEntityAlbum, row.ID, &match.outcome)
	}, nil)
	return saved, err
}

// musicBrainzAlbumParams stores the release as the album's MusicBrainz
// match: its ids, and its type, track count and date as fallbacks.
func musicBrainzAlbumParams(albumID int64, release musicbrainz.Release) database.SaveMusicAlbumMusicBrainzParams {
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
	return params
}

// retryLookupsLater asks for a pass over the albums ids after
// lookupRetryDelay, joining any retry already waiting; every lookup stage
// queues the albums it could not get through.
func (s *Scanner) retryLookupsLater(ids []int64) {
	s.retryMu.Lock()
	defer s.retryMu.Unlock()
	if s.retryAlbums == nil {
		s.retryAlbums = make(map[int64]bool, len(ids))
	}
	for _, id := range ids {
		s.retryAlbums[id] = true
	}
	if s.retryTimer == nil {
		s.retryTimer = time.AfterFunc(s.lookupRetryDelay, s.retryLookups)
	}
}

// retryLookups requests the pass retryLookupsLater waited for. The
// worker takes it up like any request: after a scan that holds it paused,
// and never once the server is shutting down.
func (s *Scanner) retryLookups() {
	s.retryMu.Lock()
	ids := slices.Collect(maps.Keys(s.retryAlbums))
	s.retryAlbums, s.retryTimer = nil, nil
	s.retryMu.Unlock()
	s.lookups.request(albumsRequest(ids))
}
