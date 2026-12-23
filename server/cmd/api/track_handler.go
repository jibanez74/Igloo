package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

const (
	trackNotFoundMessage  = "track not found"
	invalidTrackIDMessage = "invalid track id"
)

func (app *Application) ToggleLikeTrack(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	trackID, ok := parseIDParam(w, r, "id", invalidTrackIDMessage)
	if !ok {
		return
	}

	ctx := r.Context()

	// The track_id foreign key rejects an unknown track, so only a failure pays the
	// TrackExists probe that tells 404 from 500.
	isLiked, err := app.toggleLike(ctx,
		func(q *database.Queries) (int64, error) {
			return q.UnlikeTrack(ctx, database.UnlikeTrackParams{UserID: userID, TrackID: trackID})
		},
		func(q *database.Queries) error {
			return q.LikeTrack(ctx, database.LikeTrackParams{UserID: userID, TrackID: trackID})
		},
	)
	if err != nil {
		trackOK, existsErr := app.Queries.TrackExists(ctx, trackID)
		if existsErr == nil && !trackOK {
			helpers.ErrorJSON(w, errors.New(trackNotFoundMessage), http.StatusNotFound)
			return
		}
		app.serverError(w, err, "failed to toggle track like", "failed to update like", "trackID", trackID, "userID", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{"track_id": trackID, "is_liked": isLiked},
	})
}

func (app *Application) GetLikedTrackIDsForUser(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	trackIDs, err := app.Queries.GetLikedTrackIDsByUserID(r.Context(), userID)
	if err != nil {
		app.serverError(w, err, "failed to get liked track IDs", "failed to fetch liked tracks", "userID", userID)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"liked_track_ids": trackIDs}})
}

func (app *Application) GetLikedTracks(w http.ResponseWriter, r *http.Request) {
	userID := app.userIDFromRequest(r)

	page, perPage := parsePageAndPerPage(r, 50, 100)
	offset := (page - 1) * perPage
	ctx := r.Context()

	total, err := app.Queries.CountUserLikedTracks(ctx, userID)
	if err != nil {
		app.serverError(w, err, "failed to count liked tracks", "failed to fetch liked tracks count", "userID", userID)
		return
	}

	tracks, err := app.Queries.GetLikedTracksForUser(ctx, database.GetLikedTracksForUserParams{
		UserID: userID,
		Limit:  perPage,
		Offset: offset,
	})
	if err != nil {
		app.serverError(w, err, "failed to get liked tracks", "failed to fetch liked tracks", "userID", userID)
		return
	}

	pages := totalPages(total, perPage)
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"tracks":      tracks,
			"total":       total,
			"page":        page,
			"per_page":    perPage,
			"total_pages": pages,
			"has_more":    page < pages,
		},
	})
}

func (app *Application) GetTrackByID(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", invalidTrackIDMessage)
	if !ok {
		return
	}

	track, err := app.Queries.GetTrack(r.Context(), id)
	if err != nil {
		app.lookupFailed(w, err, trackNotFoundMessage, "failed to get track", "failed to fetch track from server", "id", id)
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"track": track}})
}

func (app *Application) StreamTrack(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", invalidTrackIDMessage)
	if !ok {
		return
	}

	format := r.URL.Query().Get("format")
	if format != "" && format != "wav" {
		helpers.ErrorJSON(w, errors.New("invalid format"), http.StatusBadRequest)
		return
	}

	track, err := app.trackStreamFile(r.Context(), id)
	if err != nil {
		app.lookupFailed(w, err, trackNotFoundMessage, "failed to get track for streaming", "failed to fetch track from server", "id", id)
		return
	}

	if format == "wav" {
		err = serveAIFFAsWAV(w, r, track.Path, track.Name)
	} else {
		err = serveMediaFile(w, r, track.Path, track.Name, track.ContentType)
	}
	if err != nil {
		app.Logger.Error("failed to stream track file", "error", err, "path", track.Path, "id", id)
	}
}

func (app *Application) GetTracksAlphabetical(w http.ResponseWriter, r *http.Request) {
	limit, offset := parseLimitOffsetParams(r, 50, 100)

	total, err := app.Queries.GetTracksCount(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get tracks count", "failed to fetch tracks count")
		return
	}

	tracks, err := app.Queries.GetTracksAlphabetical(r.Context(), database.GetTracksAlphabeticalParams{
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		app.serverError(w, err, "failed to get tracks", "failed to fetch tracks")
		return
	}

	// Subtracting avoids offset+limit overflow at the maximum offset.
	hasMore := total-offset > limit

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"tracks":   tracks,
			"total":    total,
			"offset":   offset,
			"limit":    limit,
			"has_more": hasMore,
		},
	})
}

// A shuffle client sends back what it holds so a refill does not repeat tracks;
// capped at the shuffle limit cap.
const maxShuffleExcludeIDs = 200

// Ids are skipped, not rejected, so cap the fields examined too: a request of
// pure junk never reaches the id cap.
const maxShuffleExcludeFields = maxShuffleExcludeIDs * 4

// Unparseable or out-of-range ids are skipped: failing the request over an
// optimization would stop playback.
func parseShuffleExcludeIDs(values []string) string {
	capacity := min(len(values), maxShuffleExcludeIDs)
	ids := make([]int64, 0, capacity)
	seen := make(map[int64]struct{}, capacity)
	scanned := 0

collect:
	for _, value := range values {
		for field := range strings.SplitSeq(value, ",") {
			if scanned == maxShuffleExcludeFields || len(ids) == maxShuffleExcludeIDs {
				break collect
			}
			scanned++

			field = strings.TrimSpace(field)
			if field == "" {
				continue
			}

			id, err := strconv.ParseInt(field, 10, 64)
			if err != nil || id <= 0 {
				continue
			}
			if _, duplicate := seen[id]; duplicate {
				continue
			}

			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}

	encoded, err := json.Marshal(ids)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func (app *Application) GetShuffleTracks(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	limit := min(positiveQueryInt(r, "limit", 50), 200)

	tracks, err := app.Queries.GetRandomTracks(r.Context(), database.GetRandomTracksParams{
		ExcludeIds: parseShuffleExcludeIDs(query["exclude"]),
		RowLimit:   limit,
	})
	if err != nil {
		app.serverError(w, err, "failed to get random tracks", "failed to fetch random tracks")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"tracks": tracks}})
}

func (app *Application) GetMusicStats(w http.ResponseWriter, r *http.Request) {
	counts, err := app.Queries.GetMusicLibraryCounts(r.Context())
	if err != nil {
		app.serverError(w, err, "failed to get music library counts", "failed to fetch music stats")
		return
	}

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{
		Data: map[string]any{
			"total_albums":    counts.AlbumsCount,
			"total_tracks":    counts.TracksCount,
			"total_musicians": counts.MusiciansCount,
		},
	})
}
