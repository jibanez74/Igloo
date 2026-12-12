package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/scanner/show"
	"igloo/cmd/internal/tmdb"
)

const showUnmatchedMessage = "the show is not matched to TMDB"

type episodeMatchLocal struct {
	ID                int64         `json:"id"`
	SeasonNumber      int64         `json:"season_number"`
	EpisodeNumber     int64         `json:"episode_number"`
	Name              string        `json:"name"`
	TmdbID            sql.NullInt64 `json:"tmdb_id"`
	TmdbSeasonNumber  sql.NullInt64 `json:"tmdb_season_number"`
	TmdbEpisodeNumber sql.NullInt64 `json:"tmdb_episode_number"`
}

type episodeMatchCandidate struct {
	TmdbID        int    `json:"tmdb_id"`
	EpisodeNumber int    `json:"episode_number"`
	Name          string `json:"name"`
	AirDate       string `json:"air_date"`
}

type episodeMatchSeason struct {
	SeasonNumber int                     `json:"season_number"`
	Name         string                  `json:"name"`
	Episodes     []episodeMatchCandidate `json:"episodes"`
}

type showEpisodeTmdbCandidatesData struct {
	Episode episodeMatchLocal    `json:"episode"`
	Seasons []episodeMatchSeason `json:"seasons"`
}

// episodeMatchContext answers the request itself when the episode is unknown
// or its show has no TMDB identity to list episodes from.
func (app *Application) episodeMatchContext(ctx context.Context, w http.ResponseWriter, q *database.Queries, media mediaRef) (database.GetShowEpisodeMatchContextRow, bool) {
	row, err := q.GetShowEpisodeMatchContext(ctx, media.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(media.notFoundMessage()), http.StatusNotFound)
			return row, false
		}
		app.serverError(w, err, "failed to get episode", "failed to fetch episode from server", "media", media.String())
		return row, false
	}
	if !row.ShowTmdbID.Valid {
		helpers.ErrorJSON(w, errors.New(showUnmatchedMessage), http.StatusConflict)
		return row, false
	}
	return row, true
}

func (app *Application) GetShowEpisodeTmdbCandidates(w http.ResponseWriter, r *http.Request) {
	media, err := parseMediaID(chi.URLParam(r, "id"), mediaKindEpisode)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}
	if !app.ensureTmdbAvailable(w) {
		return
	}

	ctx := r.Context()
	row, ok := app.episodeMatchContext(ctx, w, app.Queries, media)
	if !ok {
		return
	}

	showTmdbID := int(row.ShowTmdbID.Int64)
	details, err := app.Tmdb.GetShowDetails(ctx, showTmdbID)
	if err != nil {
		app.serverError(w, err, "tmdb show details failed", "failed to fetch the show from TMDB", "tmdb_id", showTmdbID)
		return
	}

	listed := slices.Clone(details.Seasons)
	slices.SortFunc(listed, func(a, b tmdb.TVSeasonSummary) int { return a.SeasonNumber - b.SeasonNumber })
	seasons := make([]episodeMatchSeason, 0, len(listed))
	for _, summary := range listed {
		remote, err := app.Tmdb.GetSeasonDetails(ctx, showTmdbID, summary.SeasonNumber)
		// As in a scan, a season TMDB does not serve or whose data is invalid
		// is left out: asking again returns the same answer.
		if errors.Is(err, tmdb.ErrInvalidSeason) {
			app.Logger.Warn("tmdb season left out of the episode candidates", "tmdb_id", showTmdbID, "season", summary.SeasonNumber, "error", err)
			continue
		}
		if tmdb.IsNotFound(err) {
			continue
		}
		if err != nil {
			app.serverError(w, err, "tmdb season details failed", "failed to fetch the show's episodes from TMDB",
				"tmdb_id", showTmdbID, "season", summary.SeasonNumber)
			return
		}
		season := episodeMatchSeason{SeasonNumber: summary.SeasonNumber, Name: remote.Name}
		for _, ep := range remote.Episodes {
			season.Episodes = append(season.Episodes, episodeMatchCandidate{TmdbID: ep.ID, EpisodeNumber: ep.EpisodeNumber, Name: ep.Name, AirDate: ep.AirDate})
		}
		if len(season.Episodes) > 0 {
			seasons = append(seasons, season)
		}
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: showEpisodeTmdbCandidatesData{
			Episode: episodeMatchLocal{
				ID:                row.ID,
				SeasonNumber:      row.SeasonNumber,
				EpisodeNumber:     row.EpisodeNumber,
				Name:              row.Name,
				TmdbID:            row.TmdbID,
				TmdbSeasonNumber:  row.TmdbSeasonNumber,
				TmdbEpisodeNumber: row.TmdbEpisodeNumber,
			},
			Seasons: seasons,
		},
	})
}

func (app *Application) MatchShowEpisode(w http.ResponseWriter, r *http.Request) {
	media, err := parseMediaID(chi.URLParam(r, "id"), mediaKindEpisode)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	// The numbers say where TMDB lists the episode and the id says which one
	// it is. A pointer: an omitted season must not read as the specials.
	var payload struct {
		TmdbID            int  `json:"tmdb_id"`
		TmdbSeasonNumber  *int `json:"tmdb_season_number"`
		TmdbEpisodeNumber int  `json:"tmdb_episode_number"`
	}
	err = helpers.ReadJSON(w, r, &payload)
	if err != nil || payload.TmdbSeasonNumber == nil || *payload.TmdbSeasonNumber < 0 || payload.TmdbEpisodeNumber <= 0 || payload.TmdbID <= 0 {
		helpers.ErrorJSON(w, errors.New("valid tmdb_id, tmdb_season_number and tmdb_episode_number are required"), http.StatusBadRequest)
		return
	}
	seasonNumber, episodeNumber := *payload.TmdbSeasonNumber, payload.TmdbEpisodeNumber

	if !app.ensureTmdbAvailable(w) {
		return
	}

	ctx := r.Context()
	row, ok := app.episodeMatchContext(ctx, w, app.Queries, media)
	if !ok {
		return
	}

	showTmdbID := int(row.ShowTmdbID.Int64)
	remote, err := app.Tmdb.GetSeasonDetails(ctx, showTmdbID, seasonNumber)
	unlisted := tmdb.IsNotFound(err) || errors.Is(err, tmdb.ErrInvalidSeason)
	if err != nil && !unlisted {
		app.serverError(w, err, "tmdb season details failed", "failed to fetch the episode from TMDB",
			"tmdb_id", showTmdbID, "season", seasonNumber)
		return
	}
	var picked *tmdb.TVEpisode
	if remote != nil {
		for i, ep := range remote.Episodes {
			// TMDB may have renumbered the season since the list was read.
			if ep.EpisodeNumber == episodeNumber && ep.ID == payload.TmdbID {
				picked = &remote.Episodes[i]
				break
			}
		}
	}
	if picked == nil {
		helpers.ErrorJSON(w, errors.New("TMDB has no such episode for this show"), http.StatusBadRequest)
		return
	}

	// The show may have been deleted or re-identified while TMDB answered.
	errGone, errRematched := errors.New("episode gone"), errors.New("show identity changed")
	tx := scanner.TxRunner{DB: app.DB, Mu: &app.ScannerDBMu, Queries: app.Queries}
	err = tx.Run(ctx, func(qtx *database.Queries) error {
		current, err := qtx.GetShowEpisodeMatchContext(ctx, media.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return errGone
		}
		if err != nil {
			return err
		}
		if current.ShowTmdbID != row.ShowTmdbID {
			return errRematched
		}
		local, err := qtx.GetShowEpisode(ctx, media.ID)
		if err != nil {
			return err
		}
		return show.ApplyEpisodeMatch(ctx, qtx, current.ShowID, local, *picked)
	}, nil)
	switch {
	case errors.Is(err, errGone):
		helpers.ErrorJSON(w, errors.New(media.notFoundMessage()), http.StatusNotFound)
		return
	case errors.Is(err, errRematched):
		helpers.ErrorJSON(w, errors.New("the show's TMDB match changed; try again"), http.StatusConflict)
		return
	case err != nil:
		app.serverError(w, err, "failed to apply episode match", "failed to update episode metadata", "media", media.String())
		return
	}
	app.syncArtwork()

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "episode matched successfully"})
}
