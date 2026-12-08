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
	"igloo/cmd/internal/providerhttp"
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
	SearchReleasesByArtistWords(ctx context.Context, title, artist string) ([]musicbrainz.Release, error)
	SearchArtists(ctx context.Context, name string) ([]musicbrainz.Artist, error)
	SearchArtistsByAlias(ctx context.Context, name string) ([]musicbrainz.Artist, error)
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

// musicBrainzStage looks up the albums in ids that need it. An album the
// service keeps refusing is skipped, as Jellyfin skips it, and the pass moves
// on: throttling says nothing about the album, so it records no outcome. The
// albums a pass skipped or did not reach get a pass of their own after
// lookupRetryDelay, unless a scan's pass looks them up first.
func (s *Scanner) musicBrainzStage(ctx context.Context, ids []int64) error {
	settings := s.LookupSettings()
	if !settings.Enabled || s.MusicBrainz == nil {
		return nil
	}
	now := s.Now()
	albums, err := readDue(ctx, ids, s.Queries.GetMusicAlbumMusicBrainzLookup, func(row database.GetMusicAlbumMusicBrainzLookupRow) (bool, error) {
		return needsMusicBrainz(row, now), nil
	})
	if err != nil {
		return err
	}
	service := s.MusicBrainz(settings.MusicBrainzURL)
	runID := now.UnixMilli()
	albumID := func(row database.GetMusicAlbumMusicBrainzLookupRow) int64 { return row.ID }
	return runLookupStage(ctx, s, lookupStage[database.GetMusicAlbumMusicBrainzLookupRow, musicBrainzMatch]{
		name: StageMusicBrainz, label: "MusicBrainz album", settings: settings, items: albums, id: albumID,
		albums: func(_ context.Context, rows []database.GetMusicAlbumMusicBrainzLookupRow) ([]int64, error) {
			return rowIDs(rows, albumID), nil
		},
		look: func(ctx context.Context, row database.GetMusicAlbumMusicBrainzLookupRow) (musicBrainzMatch, error) {
			return s.lookUpMusicBrainz(ctx, service, row)
		},
		save: func(ctx context.Context, row database.GetMusicAlbumMusicBrainzLookupRow, match musicBrainzMatch, lookupErr error) (string, bool, error) {
			return s.saveMusicBrainz(ctx, runID, row, match, lookupErr)
		},
	})
}

// lookUpMusicBrainz finds the album's release. An id its tags name that
// MusicBrainz does not know falls through to the next way.
func (s *Scanner) lookUpMusicBrainz(ctx context.Context, service MusicBrainzService, row database.GetMusicAlbumMusicBrainzLookupRow) (musicBrainzMatch, error) {
	album := musicBrainzLocalAlbum(row)

	// A fixed match is fetched again by its release, and only by it.
	if row.MatchLocked.String == musicProviderMusicBrainz {
		release, err := service.Release(ctx, musicBrainzBasis(row))
		if errors.Is(err, providerhttp.ErrNotFound) {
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
		if !errors.Is(err, providerhttp.ErrNotFound) {
			return musicBrainzMatch{}, err
		}
	}
	if row.TagReleaseGroupID != "" {
		releases, err := service.GroupReleases(ctx, row.TagReleaseGroupID)
		if err != nil && !errors.Is(err, providerhttp.ErrNotFound) {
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
// another release now. With neither it is the tracks the album is known to
// have, each disc's files or the total its tags give, so two files of a
// thirteen-track album are not taken for the album's two-track single; a
// disc counted by its files leaves the count a lower bound.
func musicBrainzLocalAlbum(row database.GetMusicAlbumMusicBrainzLookupRow) musicmatch.Album {
	album := musicmatch.Album{
		Title:         row.Title,
		Artist:        row.Musician.String,
		ArtistIDs:     musicBrainzIDs(row.TagAlbumArtistIds),
		Tracks:        int(row.KnownTracks),
		TracksAtLeast: row.CountedByFiles,
		Year:          int(row.Year.Int64),
	}
	if row.ProviderTotalTracks.Valid && row.ProviderTotalTracks.Int64 > 0 {
		album.Tracks, album.TracksAtLeast = int(row.ProviderTotalTracks.Int64), false
	}
	return album
}

// releaseSearch is one search for an album's release.
type releaseSearch struct {
	// album is the album as the search's results are scored against it: its
	// title may leave the artist's name out.
	album         musicmatch.Album
	title, artist string
	// words searches by any word of artist rather than by the whole name.
	words bool
}

// releaseSearches lists the searches for album, the most exact first: by the
// title's core and the album artist; by the core and any word of the artist,
// for an artist the service knows by another form of the name ("Enanitos
// Verdes" for "Los Enanitos Verdes"), which searchMusicBrainz runs only when
// the name found no release; by the core alone; by the core without
// the artist's name a store wrote into it (musicmatch.WithoutArtist); and by
// the whole title, for a note the service writes as a subtitle, which the
// many namesakes of a short core can crowd out of the core's results. A
// compilation is never searched by artist.
func releaseSearches(album musicmatch.Album) []releaseSearch {
	core := musicmatch.ParseTitle(album.Title).Core
	various := musicmatch.IsVariousArtists(album.Artist)
	searches := make([]releaseSearch, 0, 5)
	if !various {
		searches = append(searches, releaseSearch{album: album, title: core, artist: album.Artist})
		severalWords := len(strings.Fields(album.Artist)) > 1
		if severalWords {
			searches = append(searches, releaseSearch{album: album, title: core, artist: album.Artist, words: true})
		}
	}
	searches = append(searches, releaseSearch{album: album, title: core})
	if !various {
		bare, carriesArtist := musicmatch.WithoutArtist(album.Title, album.Artist)
		if carriesArtist {
			own := album
			own.Title = bare
			searches = append(searches, releaseSearch{album: own, title: musicmatch.ParseTitle(bare).Core, artist: album.Artist})
		}
	}
	whole := strings.TrimSpace(album.Title)
	if musicmatch.Key(whole) != musicmatch.Key(core) {
		searches = append(searches, releaseSearch{album: album, title: whole})
	}
	return searches
}

// searchMusicBrainz runs the album's searches (releaseSearches) until one
// finds a release that agrees; results of another kind than the album never
// count (likelyReleases). A best match whose track count differs from the
// album's is compared with the rest of its release group, which a search
// seldom returns whole. When no result counts, the group of the best one left
// out of any search is read instead: the album's own edition may be one the
// searches did not return. Either way the group's editions count as the
// results do.
func (s *Scanner) searchMusicBrainz(ctx context.Context, service MusicBrainzService, album musicmatch.Album) (musicBrainzMatch, error) {
	var release musicbrainz.Release
	score, matched := 0, false
	groupID, leftOutScore := "", 0
	// scored is the album as the search that named the group scored it.
	scored := album
	nameFound := false
	for _, search := range releaseSearches(album) {
		// Releases under the artist's name show the service knows the artist
		// by it, so its words would find the same ones.
		if search.words && nameFound {
			continue
		}
		find := service.SearchReleases
		if search.words {
			find = service.SearchReleasesByArtistWords
		}
		releases, err := find(ctx, search.title, search.artist)
		if err != nil {
			return musicBrainzMatch{}, err
		}
		nameFound = nameFound || (search.artist != "" && len(releases) > 0)
		likely := likelyReleases(search.album, releases)
		best, bestScore, ok := musicmatch.Best(search.album, candidates(likely))
		if ok {
			release, score, matched = releaseByID(likely, best.ID), bestScore, true
			groupID, scored = "", search.album
			if album.Tracks > 0 && best.Tracks != album.Tracks {
				groupID = best.Group
			}
			break
		}
		// None that counts agrees, so the best of all is one left out; the
		// best of the searches' names the group to read.
		leftOut, points, agrees := musicmatch.Best(search.album, candidates(releases))
		better := agrees && (groupID == "" || points > leftOutScore)
		if better {
			groupID, leftOutScore, scored = leftOut.Group, points, search.album
		}
	}
	if groupID != "" {
		group, err := service.GroupReleases(ctx, groupID)
		if err != nil && !errors.Is(err, providerhttp.ErrNotFound) {
			return musicBrainzMatch{}, err
		}
		editions := likelyReleases(scored, group)
		closest, closestScore, ok := musicmatch.Closest(scored, candidates(editions))
		closer := ok && (!matched || closestScore > score)
		if closer {
			release, score, matched = releaseByID(editions, closest.ID), closestScore, true
		}
	}
	if !matched {
		return musicBrainzMatch{outcome: resolvedMatch{status: musicStatusUnmatched, reason: helpers.NullString(musicBrainzReasonNoMatch)}}, nil
	}
	return matchedRelease(release, musicBrainzReasonSearch, helpers.NullInt64(int64(score))), nil
}

// searchTrackTolerance is how far a release's track count may be from
// the album's before its kind rules it out: the scorer rewards a count no
// further off.
const searchTrackTolerance = 2

// likelyReleases leaves out the releases that share the album's title and
// artist but are another kind of release, as an album's title single, a
// promotional sampler or a studio album named like a live one are. A release
// is one when its track count is further than searchTrackTolerance from the
// album's and it is a single or an EP while the album's title names neither,
// a promotional or bootleg release, or no live release while the title says
// live. A count that near keeps the release: MusicBrainz leaves types out, and
// a promotional single is the single. So does a longer release when the
// album's count is only its files: the library may hold part of it.
func likelyReleases(album musicmatch.Album, releases []musicbrainz.Release) []musicbrainz.Release {
	title := musicmatch.ParseTitle(album.Title)
	likely := make([]musicbrainz.Release, 0, len(releases))
	for _, release := range releases {
		gap := release.TrackCount - album.Tracks
		mayBeWhole := album.TracksAtLeast && gap > 0
		if gap < 0 {
			gap = -gap
		}
		counted := release.TrackCount > 0 && album.Tracks > 0
		far := counted && gap > searchTrackTolerance && !mayBeWhole
		otherKind := far && isOtherKind(title, release)
		if !otherKind {
			likely = append(likely, release)
		}
	}
	return likely
}

// isOtherKind reports a release whose type, status or missing live note
// disagrees with what the album's title says it is.
func isOtherKind(title musicmatch.Title, release musicbrainz.Release) bool {
	short := strings.EqualFold(release.PrimaryType, "Single") || strings.EqualFold(release.PrimaryType, "EP")
	if short && !title.Single {
		return true
	}
	unofficial := release.Status == "Promotion" || release.Status == "Bootleg"
	if unofficial {
		return true
	}
	if !title.Live {
		return false
	}
	liveType := slices.ContainsFunc(release.SecondaryTypes, func(secondary string) bool {
		return strings.EqualFold(secondary, "Live")
	})
	return !liveType && !musicmatch.ParseTitle(release.Title).Live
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
			ID:         release.ID,
			Title:      release.Title,
			Artist:     release.CreditName(),
			ArtistName: release.ArtistName(),
			Tracks:     release.TrackCount,
			Year:       releaseYear(release.Date),
			Official:   release.Status == "Official",
			Type:       strings.ToLower(release.PrimaryType),
			Relevance:  release.Score,
			Group:      release.GroupID,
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

// saveMusicBrainz stores what the lookup found, or that it failed with
// lookupErr, and the outcome, then reconciles the album, whose tags keep
// winning over the fallbacks; it reports the outcome's status and whether the
// album changed. A failed lookup keeps the release an earlier one stored, and
// so does a fixed match MusicBrainz no longer lists. It writes nothing, and
// reports lookupSkipped, for an album deleted since it was read, or whose
// match was fixed or reset meanwhile.
func (s *Scanner) saveMusicBrainz(ctx context.Context, runID int64, row database.GetMusicAlbumMusicBrainzLookupRow, match musicBrainzMatch, lookupErr error) (string, bool, error) {
	if lookupErr != nil {
		match = musicBrainzMatch{outcome: resolvedMatch{status: musicStatusFailed}}
	}
	match.outcome.candidate = helpers.NullString(musicBrainzBasis(row))
	saved := false
	keepsFixed := row.MatchLocked.Valid && match.release == nil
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
	if err != nil || !saved {
		return lookupSkipped, false, err
	}
	// A miss clears the release an earlier match stored, unless it is fixed.
	cleared := match.outcome.status == musicStatusUnmatched && row.MatchedReleaseID.Valid && !keepsFixed
	changed := match.release != nil || cleared
	return match.outcome.status, changed, nil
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
