package main

import (
	"cmp"
	"database/sql"
	"net/http"
	"slices"
	"strings"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

// Also the limit of each half's query, so the three caps cannot drift apart.
const continueWatchingLimit = 12

// Episode fields are pointers so a movie omits them, as the contract's oneOf expects.
type continueWatchingItem struct {
	Kind          string         `json:"kind"`
	ID            int64          `json:"id"`
	Title         string         `json:"title"`
	PosterPath    sql.NullString `json:"poster_path"`
	BackdropPath  sql.NullString `json:"backdrop_path"`
	Overview      sql.NullString `json:"overview"`
	Year          sql.NullInt64  `json:"year"`
	ProgressSec   float64        `json:"progress_sec"`
	DurationSec   float64        `json:"duration_sec"`
	ShowID        *int64         `json:"show_id,omitempty"`
	SeasonNumber  *int64         `json:"season_number,omitempty"`
	EpisodeNumber *int64         `json:"episode_number,omitempty"`
	EpisodeName   *string        `json:"episode_name,omitempty"`

	updatedAt string
}

func (app *Application) GetContinueWatching(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	movies, err := app.Queries.GetContinueWatchingMovies(r.Context(), database.GetContinueWatchingMoviesParams{
		UserID: userID,
		Limit:  continueWatchingLimit,
	})
	if err != nil {
		app.serverError(w, err, "failed to get continue watching movies", "failed to fetch continue watching", "user_id", userID)
		return
	}

	episodes, err := app.Queries.GetContinueWatchingEpisodes(r.Context(), database.GetContinueWatchingEpisodesParams{
		UserID: userID,
		Limit:  continueWatchingLimit,
	})
	if err != nil {
		app.serverError(w, err, "failed to get continue watching episodes", "failed to fetch continue watching",
			"user_id", userID)
		return
	}

	items := make([]continueWatchingItem, 0, len(movies)+len(episodes))

	for _, movie := range movies {
		items = append(items, continueWatchingItem{
			Kind:         string(mediaKindMovie),
			ID:           movie.ID,
			Title:        movie.Title,
			PosterPath:   movie.PosterPath,
			BackdropPath: movie.BackdropPath,
			Overview:     movie.Overview,
			Year:         movie.Year,
			ProgressSec:  movie.ProgressSec,
			DurationSec:  movie.DurationSec,
			updatedAt:    movie.UpdatedAt,
		})
	}

	for _, episode := range episodes {
		items = append(items, continueWatchingItem{
			Kind:          string(mediaKindEpisode),
			ID:            episode.ID,
			Title:         episode.ShowName,
			PosterPath:    episode.ShowPosterPath,
			BackdropPath:  episode.ShowBackdropPath,
			Overview:      episodeOrShowOverview(episode.EpisodeOverview, episode.ShowOverview),
			Year:          episode.ShowPremiereYear,
			ProgressSec:   episode.ProgressSec,
			DurationSec:   episode.DurationSec,
			ShowID:        &episode.ShowID,
			SeasonNumber:  &episode.SeasonNumber,
			EpisodeNumber: &episode.EpisodeNumber,
			EpisodeName:   &episode.Name,
			updatedAt:     episode.UpdatedAt,
		})
	}

	// updated_at is "YYYY-MM-DD HH:MM:SS" text, so the strings compare as
	// instants; at second resolution, ties break on kind then id so the row
	// does not reshuffle between refetches.
	slices.SortStableFunc(items, func(a, b continueWatchingItem) int {
		if order := cmp.Compare(b.updatedAt, a.updatedAt); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Kind, b.Kind); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})

	items = items[:min(len(items), continueWatchingLimit)]

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"items": items}})
}

// The show's overview when the episode has none (TMDB often lacks one).
func episodeOrShowOverview(episode, show sql.NullString) sql.NullString {
	if episode.Valid && strings.TrimSpace(episode.String) != "" {
		return episode
	}
	return show
}
