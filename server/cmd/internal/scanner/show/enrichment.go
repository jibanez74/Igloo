package show

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/tmdbmatch"
	"igloo/cmd/internal/tmdb"
)

var errStaleMetadata = errors.New("catalog ownership or TMDB identity changed during enrichment")

// errEpisodeSettled is an episode whose retry was cleared since the scan
// listed it: an admin matched it by hand, and it is no longer the scan's.
var errEpisodeSettled = errors.New("the episode was matched by hand during enrichment")

// Entity counts (shows, seasons, episodes) are unrelated to local file counts.
// A failure leaves the retry marker and previous metadata in place.
// An attempt that shutdown cut short did not fail: it is not counted.
func (s *Scanner) attemptEnrichment(ctx context.Context, report *scanReport, name string, err error) error {
	if err != nil && ctx.Err() != nil {
		return err
	}
	report.status.EnrichmentProcessed++
	if err != nil {
		report.status.EnrichmentFailed++
		report.Issue(name, scanner.PhaseEnrichment, reasonEnrichment)
	} else {
		report.status.Enriched++
	}
	s.publish(report)
	return err
}

type pendingShow struct {
	show          database.Show
	lookup        bool
	seasons       []database.ShowSeason
	seasonPending map[int64]bool
	// episodePending maps each pending episode to the TMDB identity it had
	// when the scan listed it.
	episodePending map[int64]sql.NullInt64
	// seasonUnlisted holds the seasons TMDB did not list on an earlier scan
	// and whose backoff has not elapsed: they are not asked for again.
	seasonUnlisted map[int64]bool
	entities       int
}

// seasonEpisodes is one local season's pending episodes, held until every
// season of the show has answered.
type seasonEpisodes struct {
	season   database.ShowSeason
	episodes []database.ShowEpisode
}

// Resolving the work before any request lets the total be published up front.
func (s *Scanner) collectPendingShows(ctx context.Context, scan *showScanContext, now time.Time) ([]pendingShow, int, error) {
	result := make([]pendingShow, 0)
	total := 0
	var after int64
	for {
		rows, err := s.Queries.GetPendingShows(ctx, after)
		if err != nil {
			return nil, 0, err
		}
		if len(rows) == 0 {
			return result, total, ctx.Err()
		}
		for _, row := range rows {
			show := row.Show
			after = show.ID
			// Checked before any per-show read: an unmatched show stays pending
			// for good and every scan passes over it.
			lookup := row.PendingRetry || !show.TmdbID.Valid
			backedOff := lookup && !scanner.MissBackoffElapsed(row.RetryAttempts.Int64, row.LastAttemptAt, now)
			if backedOff {
				continue
			}
			seasons, err := s.Queries.GetShowSeasons(ctx, show.ID)
			if err != nil {
				return nil, 0, err
			}
			touched := make([]database.ShowSeason, 0, len(seasons))
			for _, season := range seasons {
				if scan.seasons[season.ID] {
					touched = append(touched, season)
				}
			}
			if len(touched) == 0 {
				continue
			}
			item := pendingShow{show: show, lookup: lookup, seasons: touched, seasonPending: make(map[int64]bool), episodePending: make(map[int64]sql.NullInt64), seasonUnlisted: make(map[int64]bool)}
			seasonRows, err := s.Queries.GetShowPendingSeasons(ctx, show.ID)
			if err != nil {
				return nil, 0, err
			}
			for _, row := range seasonRows {
				if !scan.seasons[row.SeasonID] {
					continue
				}
				elapsed := scanner.MissBackoffElapsed(row.Attempts, row.LastAttemptAt, now)
				if elapsed {
					item.seasonPending[row.SeasonID] = true
				} else {
					item.seasonUnlisted[row.SeasonID] = true
				}
			}
			episodeRows, err := s.Queries.GetShowPendingEpisodes(ctx, show.ID)
			if err != nil {
				return nil, 0, err
			}
			for _, row := range episodeRows {
				due := scan.episodes[row.EpisodeID] && scanner.MissBackoffElapsed(row.Attempts, row.LastAttemptAt, now)
				if due {
					item.episodePending[row.EpisodeID] = row.TmdbID
				}
			}
			item.entities = len(item.seasonPending) + len(item.episodePending)
			if lookup {
				item.entities++
			}
			if item.entities == 0 {
				continue
			}
			result = append(result, item)
			total += item.entities
		}
	}
}

func (s *Scanner) enrich(ctx context.Context, report *scanReport) error {
	if s.Tmdb == nil {
		return ctx.Err()
	}
	pending, total, err := s.collectPendingShows(ctx, report.scan, s.Now())
	if err != nil {
		return err
	}
	report.status.EnrichmentTotal = total
	s.publish(report)
	breaker := &scanner.ProviderBreaker{Classify: tmdb.ProviderFailure}
	for _, item := range pending {
		if breaker.Stopped {
			break
		}
		err = s.enrichShow(ctx, report, breaker, item)
		contextErr := ctx.Err()
		if contextErr != nil {
			return contextErr
		}
		if err != nil {
			s.Logger.Warn("show enrichment pending", "show_id", item.show.ID, "error", err)
		}
	}
	if breaker.Stopped {
		report.Issue("", scanner.PhaseEnrichment, reasonStopped)
		s.publish(report)
	}
	return ctx.Err()
}

// A show that cannot be resolved this run drops its descendants from the
// total instead of counting them as failures. Episodes are matched after
// every season has answered, because a title can name an episode TMDB lists
// under another season. fetched holds each season's answer, nil for a season
// TMDB does not list.
func (s *Scanner) enrichShow(ctx context.Context, report *scanReport, breaker *scanner.ProviderBreaker, item pendingShow) error {
	show := item.show
	var details *tmdb.TVShow
	if item.lookup {
		remote, err := s.lookupShow(ctx, breaker, show)
		unmatched := err == nil && remote == nil
		if unmatched {
			report.status.EnrichmentTotal -= item.entities - 1
			err = s.commitMetadata(ctx, show, nil, nil, func(q *database.Queries) error {
				return q.RecordShowTmdbMiss(ctx, database.RecordShowTmdbMissParams{ShowID: show.ID, LastAttemptAt: helpers.NullInt64(s.Now().Unix())})
			})
			if err != nil {
				return s.attemptEnrichment(ctx, report, show.DirectoryPath, err)
			}
			report.status.EnrichmentProcessed++
			report.status.EnrichmentUnmatched++
			report.Issue(show.DirectoryPath, scanner.PhaseEnrichment, reasonUnmatched)
			s.publish(report)
			return nil
		}
		if err == nil {
			err = s.commitMetadata(ctx, show, nil, nil, func(q *database.Queries) error { return applyShow(ctx, q, show.ID, remote) })
		}
		err = s.attemptEnrichment(ctx, report, show.DirectoryPath, err)
		if err != nil {
			report.status.EnrichmentTotal -= item.entities - 1
			return err
		}
		show.TmdbID = helpers.NullInt64(int64(remote.ID))
		details = remote
	}
	fetched := make(map[int]*tmdb.TVSeason)
	var pending []seasonEpisodes
	complete := true
	for _, season := range item.seasons {
		if breaker.Stopped {
			break
		}
		episodes, err := s.enrichSeason(ctx, report, breaker, show, &season, item, fetched)
		contextErr := ctx.Err()
		if contextErr != nil {
			return contextErr
		}
		if err != nil {
			// Invalid data stays invalid: the season is left out of matching
			// instead of holding the show's other episodes back on every scan.
			// Only a season that gave no answer leaves the show incomplete.
			invalid := errors.Is(err, tmdb.ErrInvalidSeason)
			if invalid {
				fetched[int(season.SeasonNumber)] = nil
			}
			_, answered := fetched[int(season.SeasonNumber)]
			if !answered {
				complete = false
			}
			s.Logger.Warn("show season enrichment pending", "show_id", show.ID, "season", season.SeasonNumber, "error", err)
			continue
		}
		if len(episodes) > 0 {
			pending = append(pending, seasonEpisodes{season: season, episodes: episodes})
		}
	}
	return s.enrichEpisodes(ctx, report, breaker, show, details, fetched, pending, complete)
}

// fetchSeason returns (nil, nil) when TMDB does not list the season.
func (s *Scanner) fetchSeason(ctx context.Context, breaker *scanner.ProviderBreaker, show database.Show, number int) (*tmdb.TVSeason, error) {
	lookupCtx, cancel := context.WithTimeout(ctx, scanner.TmdbLookupTimeout)
	remote, err := s.Tmdb.GetSeasonDetails(lookupCtx, int(show.TmdbID.Int64), number)
	cancel()
	contextErr := ctx.Err()
	if contextErr != nil {
		return nil, contextErr
	}
	breaker.Observe(err)
	unlisted := tmdb.IsNotFound(err)
	if unlisted {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	validIdentity := remote != nil && remote.ID > 0 && remote.SeasonNumber == number
	if !validIdentity {
		return nil, tmdb.ErrInvalidSeason
	}
	seen := make(map[int]bool)
	for _, ep := range remote.Episodes {
		if ep.ID <= 0 || ep.EpisodeNumber <= 0 || ep.SeasonNumber != remote.SeasonNumber || seen[ep.EpisodeNumber] {
			return nil, tmdb.ErrInvalidSeason
		}
		seen[ep.EpisodeNumber] = true
	}
	return remote, nil
}

// enrichSeason applies the season's own metadata and returns its pending
// episodes for enrichEpisodes. A season TMDB does not list under the local
// number is a miss, not a failure: its episodes can still be matched by title.
func (s *Scanner) enrichSeason(ctx context.Context, report *scanReport, breaker *scanner.ProviderBreaker, show database.Show, season *database.ShowSeason, item pendingShow, fetched map[int]*tmdb.TVSeason) ([]database.ShowEpisode, error) {
	pending := item.seasonPending[season.ID]
	episodes, err := s.Queries.GetShowEpisodes(ctx, season.ID)
	if err != nil {
		return nil, err
	}
	pendingEpisodes := make([]database.ShowEpisode, 0)
	for _, ep := range episodes {
		listedAs, listed := item.episodePending[ep.ID]
		if !listed {
			continue
		}
		// An admin matched it by hand since the scan listed it: that settles it.
		if ep.TmdbID != listedAs {
			report.status.EnrichmentProcessed++
			continue
		}
		pendingEpisodes = append(pendingEpisodes, ep)
	}
	if !pending && len(pendingEpisodes) == 0 {
		return nil, nil
	}
	if item.seasonUnlisted[season.ID] {
		return pendingEpisodes, nil
	}
	remote, err := s.fetchSeason(ctx, breaker, show, int(season.SeasonNumber))
	contextErr := ctx.Err()
	if contextErr != nil {
		return nil, contextErr
	}
	if err == nil && remote != nil {
		changedIdentity := season.TmdbID.Valid && season.TmdbID.Int64 != int64(remote.ID)
		if changedIdentity {
			err = fmt.Errorf("%w: the stored season identity changed", tmdb.ErrInvalidSeason)
		}
	}
	if err != nil {
		affected := make(map[int64]bool, len(pendingEpisodes))
		for _, ep := range pendingEpisodes {
			affected[ep.ID] = true
		}
		s.failDependents(ctx, report, show.ID, seasonName(show, *season), pending, affected)
		return nil, err
	}
	unlisted := remote == nil
	if unlisted && pending {
		err = s.commitMetadata(ctx, show, season, nil, func(q *database.Queries) error {
			return q.RecordShowSeasonTmdbMiss(ctx, database.RecordShowSeasonTmdbMissParams{SeasonID: season.ID, LastAttemptAt: helpers.NullInt64(s.Now().Unix())})
		})
		if err != nil {
			report.status.EnrichmentTotal -= len(pendingEpisodes)
			return nil, s.attemptEnrichment(ctx, report, seasonName(show, *season), err)
		}
		report.status.EnrichmentProcessed++
		report.status.EnrichmentUnmatched++
		report.Issue(seasonName(show, *season), scanner.PhaseEnrichment, reasonSeasonUnlisted)
		s.publish(report)
	}
	if unlisted {
		fetched[int(season.SeasonNumber)] = nil
		return pendingEpisodes, nil
	}
	fetched[remote.SeasonNumber] = remote
	if pending {
		err = s.commitMetadata(ctx, show, season, nil, func(q *database.Queries) error { return applySeason(ctx, q, season.ID, remote) })
		err = s.attemptEnrichment(ctx, report, seasonName(show, *season), err)
		if err != nil {
			report.status.EnrichmentTotal -= len(pendingEpisodes)
			return nil, err
		}
		season.TmdbID = helpers.NullInt64(int64(remote.ID))
	}
	return pendingEpisodes, nil
}

// enrichEpisodes matches a show's pending episodes against the seasons already
// fetched. An episode whose file title does not name the TMDB episode under
// its own number needs every season TMDB lists; a library that agrees with
// TMDB makes no further request. complete is false when a season of the show
// failed: like a failed load of the other seasons, that leaves those episodes
// for a later scan.
func (s *Scanner) enrichEpisodes(ctx context.Context, report *scanReport, breaker *scanner.ProviderBreaker, show database.Show, details *tmdb.TVShow, fetched map[int]*tmdb.TVSeason, pending []seasonEpisodes, complete bool) error {
	if len(pending) == 0 {
		return nil
	}
	titles, err := s.episodeFileTitles(ctx, show.ID)
	var claimed []database.GetShowEpisodeTmdbClaimsRow
	if err == nil {
		claimed, err = s.Queries.GetShowEpisodeTmdbClaims(ctx, show.ID)
	}
	if err != nil {
		affected := make(map[int64]bool)
		for _, group := range pending {
			for _, ep := range group.episodes {
				affected[ep.ID] = true
			}
		}
		s.failDependents(ctx, report, show.ID, show.DirectoryPath, false, affected)
		return err
	}
	claims := make(map[int]int64, len(claimed))
	matched := make(map[int64]bool, len(claimed))
	for _, row := range claimed {
		matched[row.ID] = true
		_, held := claims[int(row.TmdbID.Int64)]
		if !held {
			claims[int(row.TmdbID.Int64)] = row.ID
		}
	}
	catalog := newEpisodeCatalog(slices.Collect(maps.Values(fetched)))
	var locals []localEpisode
	// waiting holds the episodes whose title does not name the TMDB episode
	// under their own number: only the whole show can place them.
	waiting := make(map[int64]bool)
	for _, group := range pending {
		for _, ep := range group.episodes {
			local := localEpisode{id: ep.ID, season: int(group.season.SeasonNumber), number: int(ep.EpisodeNumber), title: titles[ep.ID]}
			locals = append(locals, local)
			key, _ := titleKey(local.title)
			settled := key == "" || catalog.agrees(local)
			if !settled {
				waiting[ep.ID] = true
			}
		}
	}
	complete = complete && !breaker.Stopped
	var loadErr error
	if complete && len(waiting) > 0 {
		complete, loadErr = s.fetchRemainingSeasons(ctx, breaker, show, details, fetched)
		contextErr := ctx.Err()
		if contextErr != nil {
			return contextErr
		}
		if loadErr != nil {
			s.Logger.Warn("show episodes pending: TMDB seasons unavailable", "show_id", show.ID, "error", loadErr)
		}
		catalog = newEpisodeCatalog(slices.Collect(maps.Values(fetched)))
	}
	if complete {
		clear(waiting)
	}
	// A stopped run leaves what it did not reach uncounted.
	failed := len(waiting) > 0 && (loadErr != nil || !breaker.Stopped)
	if failed {
		s.failDependents(ctx, report, show.ID, show.DirectoryPath, false, waiting)
	}
	locals = slices.DeleteFunc(locals, func(local localEpisode) bool { return waiting[local.id] })
	// The show's other unmatched episodes are not placed in this pass: they
	// wait for the whole show, belong to a season that failed, are backing
	// off, or lie outside a watcher run. Their titles still hold their episodes.
	placing := make(map[int64]bool, len(locals))
	for _, local := range locals {
		placing[local.id] = true
	}
	reserved := make(map[string]bool)
	for id, title := range titles {
		if placing[id] || matched[id] {
			continue
		}
		key, _ := titleKey(title)
		if key != "" {
			reserved[key] = true
		}
	}
	matches := matchEpisodes(locals, catalog, claims, reserved)
	for _, group := range pending {
		for _, ep := range group.episodes {
			if waiting[ep.ID] {
				continue
			}
			match, matched := matches[ep.ID]
			if matched {
				ep.Name = localEpisodeName(ep.EpisodeNumber, titles[ep.ID])
				err = s.enrichEpisode(ctx, show, group.season, ep, match)
			} else {
				err = s.missEpisode(ctx, report, show, group.season, ep)
			}
			contextErr := ctx.Err()
			if contextErr != nil {
				return contextErr
			}
			if errors.Is(err, errEpisodeSettled) {
				report.status.EnrichmentProcessed++
				s.publish(report)
				continue
			}
			if matched || err != nil {
				err = s.attemptEnrichment(ctx, report, episodeName(show, group.season, ep), err)
			}
			if err != nil {
				s.Logger.Warn("show episode enrichment pending", "episode_id", ep.ID, "error", err)
			}
		}
	}
	return nil
}

// episodeFileTitles maps a show's episodes to the titles their file names
// carry. An episode with several copies takes the first copy that has one; a
// placeholder is not one.
func (s *Scanner) episodeFileTitles(ctx context.Context, showID int64) (map[int64]string, error) {
	rows, err := s.Queries.GetShowEpisodeFileNames(ctx, showID)
	if err != nil {
		return nil, err
	}
	titles := make(map[int64]string)
	for _, row := range rows {
		_, titled := titles[row.EpisodeID]
		if titled {
			continue
		}
		title := episodeFileTitle(row.FileName, row.FileEpisodes, row.EpisodeOrder)
		if title != "" {
			titles[row.EpisodeID] = title
		}
	}
	return titles, nil
}

// fetchRemainingSeasons adds every season TMDB lists for the show to fetched,
// leaving out the seasons this scan already has an answer for. loaded is false
// when the run stopped or a request failed. A season whose data is invalid
// would fail every scan, so it is left out like an unlisted one.
func (s *Scanner) fetchRemainingSeasons(ctx context.Context, breaker *scanner.ProviderBreaker, show database.Show, details *tmdb.TVShow, fetched map[int]*tmdb.TVSeason) (loaded bool, err error) {
	if breaker.Stopped {
		return false, nil
	}
	if details == nil {
		details, err = s.lookupShow(ctx, breaker, show)
		if err != nil {
			return false, err
		}
	}
	if details == nil || details.Seasons == nil {
		return false, errors.New("missing TMDB season listing")
	}
	for _, listed := range details.Seasons {
		_, have := fetched[listed.SeasonNumber]
		if have {
			continue
		}
		if breaker.Stopped {
			return false, nil
		}
		remote, err := s.fetchSeason(ctx, breaker, show, listed.SeasonNumber)
		invalid := errors.Is(err, tmdb.ErrInvalidSeason)
		if invalid {
			s.Logger.Warn("TMDB season left out of episode matching", "show_id", show.ID, "season", listed.SeasonNumber, "error", err)
			err = nil
		}
		if err != nil {
			return false, err
		}
		fetched[listed.SeasonNumber] = remote
	}
	return true, nil
}

// A manual match can clear a retry while TMDB is answering, even without
// changing the episode's identity. Keep the recheck and report together under
// the same mutex as Fix Match. The season's own failure is independent.
func (s *Scanner) failDependents(ctx context.Context, report *scanReport, showID int64, name string, seasonPending bool, affected map[int64]bool) {
	s.ScannerDBMu.Lock()
	defer s.ScannerDBMu.Unlock()

	var retries []database.GetShowPendingEpisodesRow
	var err error
	if len(affected) > 0 {
		retries, err = s.Queries.GetShowPendingEpisodes(ctx, showID)
	}
	if ctx.Err() != nil {
		return
	}
	processed, failed := len(affected), 0
	if err != nil {
		s.Logger.Warn("could not recheck pending episodes", "show_id", showID, "error", err)
		failed = processed
	}
	for _, retry := range retries {
		if affected[retry.EpisodeID] {
			failed++
		}
	}
	if seasonPending {
		processed++
		failed++
	}
	report.status.EnrichmentProcessed += processed
	report.status.EnrichmentFailed += failed
	if failed > 0 {
		report.Issue(name, scanner.PhaseEnrichment, reasonEnrichment)
	}
	s.publish(report)
}

// missEpisode records that nothing identified the episode this scan: TMDB
// lists none under its number, or the numbering differs and the file name
// does not settle which one it is.
func (s *Scanner) missEpisode(ctx context.Context, report *scanReport, show database.Show, season database.ShowSeason, ep database.ShowEpisode) error {
	err := s.commitMetadata(ctx, show, &season, &ep, func(q *database.Queries) error {
		return q.RecordShowEpisodeTmdbMiss(ctx, database.RecordShowEpisodeTmdbMissParams{EpisodeID: ep.ID, LastAttemptAt: helpers.NullInt64(s.Now().Unix())})
	})
	if err != nil {
		return err
	}
	report.status.EnrichmentProcessed++
	report.status.EnrichmentUnmatched++
	report.Issue(episodeName(show, season, ep), scanner.PhaseEnrichment, reasonEpisodeUnmatched)
	s.publish(report)
	return nil
}

func (s *Scanner) enrichEpisode(ctx context.Context, show database.Show, season database.ShowSeason, ep database.ShowEpisode, match episodeMatch) error {
	return s.commitMetadata(ctx, show, &season, &ep, func(q *database.Queries) error {
		// Inside the commit, after its recheck that the episode is still
		// pending: one an admin settled is not a failure.
		changedIdentity := ep.TmdbID.Valid && ep.TmdbID.Int64 != int64(match.remote.ID)
		if changedIdentity {
			return errors.New("TMDB episode identity changed")
		}
		if match.numbered {
			// A number never takes an episode another local episode holds, and
			// an admin may have matched one to it since the scan read the claims.
			holders, err := q.CountShowEpisodeTmdbHolders(ctx, database.CountShowEpisodeTmdbHoldersParams{ShowID: show.ID, TmdbID: helpers.NullInt64(int64(match.remote.ID)), ExceptEpisodeID: ep.ID})
			if err != nil {
				return err
			}
			if holders > 0 {
				return errStaleMetadata
			}
		}
		return applyEpisode(ctx, q, ep, match)
	})
}

// Network requests finish before taking the writer mutex, so recheck every
// owning identity before replacing fields or clearing retries.
func (s *Scanner) commitMetadata(ctx context.Context, show database.Show, season *database.ShowSeason, episode *database.ShowEpisode, apply func(*database.Queries) error) error {
	return s.tx.Run(ctx, func(q *database.Queries) error {
		current, err := q.GetShow(ctx, show.ID)
		if err != nil {
			return err
		}
		if current.DirectoryPath != show.DirectoryPath || current.TmdbID != show.TmdbID {
			return errStaleMetadata
		}
		if season != nil {
			current, err := q.GetShowSeason(ctx, season.ID)
			if err != nil {
				return err
			}
			if current.ShowID != show.ID || current.SeasonNumber != season.SeasonNumber || current.TmdbID != season.TmdbID {
				return errStaleMetadata
			}
		}
		if episode != nil {
			current, err := q.GetShowEpisode(ctx, episode.ID)
			if err != nil {
				return err
			}
			retries, err := q.CountShowEpisodeRetry(ctx, episode.ID)
			if err != nil {
				return err
			}
			if retries == 0 {
				return errEpisodeSettled
			}
			if current.SeasonID != season.ID || current.EpisodeNumber != episode.EpisodeNumber || current.TmdbID != episode.TmdbID {
				return errStaleMetadata
			}
		}
		return apply(q)
	}, nil)
}

// lookupShow returns (nil, nil) for a definitive no-match.
func (s *Scanner) lookupShow(ctx context.Context, breaker *scanner.ProviderBreaker, show database.Show) (*tmdb.TVShow, error) {
	lookupCtx, cancel := context.WithTimeout(ctx, scanner.TmdbLookupTimeout)
	defer cancel()
	id := int(show.TmdbID.Int64)
	if !show.TmdbID.Valid {
		title, year, full := parseShowTitle(filepath.Base(show.DirectoryPath))
		interpretations := []tmdbmatch.Interpretation{{Title: tmdbmatch.NormalizeTitleForSearch(title), Year: year}}
		if full != "" {
			interpretations = append(interpretations, tmdbmatch.Interpretation{Title: tmdbmatch.NormalizeTitleForSearch(full)})
		}
		var candidates tmdbmatch.Candidates
		var searchErr error
		for _, query := range interpretations {
			results, err := s.Tmdb.SearchShowsByTitleAndYear(lookupCtx, query.Title, query.Year)
			contextErr := ctx.Err()
			if contextErr != nil {
				return nil, contextErr
			}
			noMatch := errors.Is(err, tmdb.ErrNoShowsFound)
			if noMatch {
				breaker.Observe(nil)
				continue
			}
			breaker.Observe(err)
			if err != nil {
				authentication, _ := tmdb.ProviderFailure(err)
				if authentication {
					return nil, err
				}
				s.Logger.Warn("TMDB show search failed", "show", show.DirectoryPath, "error", err)
				searchErr = err
				continue
			}
			mapped := make([]tmdb.TmdbMovie, 0, len(results))
			for _, r := range results {
				mapped = append(mapped, tmdb.TmdbMovie{TmdbID: r.ID, Title: r.Name, OriginalTitle: r.OriginalName, ReleaseDate: r.FirstAirDate, Popularity: r.Popularity, VoteAverage: r.VoteAverage})
			}
			for _, target := range interpretations {
				candidates.Add(tmdbmatch.Rank(mapped, target.Title, target.Year))
			}
		}
		best := candidates.Best()
		if best == nil {
			return nil, searchErr
		}
		id = best.Movie.TmdbID
	}
	result, err := s.Tmdb.GetShowDetails(lookupCtx, id)
	contextErr := ctx.Err()
	if contextErr != nil {
		return nil, contextErr
	}
	breaker.Observe(err)
	if err != nil {
		return nil, err
	}
	validIdentity := result != nil && result.ID == id && strings.TrimSpace(result.Name) != ""
	if !validIdentity {
		return nil, fmt.Errorf("invalid TMDB show identity %d", id)
	}
	return result, nil
}

// Issues use catalog coordinates, not a path: one entity can span files.
func seasonName(show database.Show, season database.ShowSeason) string {
	return fmt.Sprintf("%s S%02d", show.LocalName, season.SeasonNumber)
}

func episodeName(show database.Show, season database.ShowSeason, episode database.ShowEpisode) string {
	return fmt.Sprintf("%s S%02dE%02d", show.LocalName, season.SeasonNumber, episode.EpisodeNumber)
}
