package main

import (
	"context"

	"igloo/cmd/internal/database"
)

// The movie and episode progress rows have the same fields; the movie row type
// stands for both.
type watchProgressRow = database.GetMovieWatchProgressRow

// SaveSessionID and SaveSequence let the store reject a stale write.
type watchProgressWrite struct {
	UserID        int64
	MediaID       int64
	ProgressSec   float64
	DurationSec   float64
	SaveSessionID string
	SaveSequence  int64
}

// Movies and episodes keep separate tables behind the same handler logic.
type watchProgressStore interface {
	exists(ctx context.Context, id int64) (bool, error)
	get(ctx context.Context, userID int64, id int64) (watchProgressRow, error)
	upsert(ctx context.Context, write watchProgressWrite) error
	remove(ctx context.Context, userID int64, id int64) error
	markWatched(ctx context.Context, userID int64, id int64) error
	markWatchedFromProgress(ctx context.Context, write watchProgressWrite) error
	markUnwatched(ctx context.Context, userID int64, id int64) error
}

type movieWatchProgressStore struct {
	q *database.Queries
}

func (s movieWatchProgressStore) exists(ctx context.Context, id int64) (bool, error) {
	return s.q.MovieExists(ctx, id)
}

func (s movieWatchProgressStore) get(ctx context.Context, userID int64, id int64) (watchProgressRow, error) {
	return s.q.GetMovieWatchProgress(ctx, database.GetMovieWatchProgressParams{UserID: userID, MovieID: id})
}

func (s movieWatchProgressStore) upsert(ctx context.Context, write watchProgressWrite) error {
	return s.q.UpsertMovieWatchProgress(ctx, database.UpsertMovieWatchProgressParams{
		UserID:        write.UserID,
		MovieID:       write.MediaID,
		ProgressSec:   write.ProgressSec,
		DurationSec:   write.DurationSec,
		SaveSessionID: write.SaveSessionID,
		SaveSequence:  write.SaveSequence,
	})
}

func (s movieWatchProgressStore) remove(ctx context.Context, userID int64, id int64) error {
	return s.q.DeleteMovieWatchProgress(ctx, database.DeleteMovieWatchProgressParams{UserID: userID, MovieID: id})
}

func (s movieWatchProgressStore) markWatched(ctx context.Context, userID int64, id int64) error {
	return s.q.MarkMovieWatched(ctx, database.MarkMovieWatchedParams{UserID: userID, MovieID: id})
}

func (s movieWatchProgressStore) markWatchedFromProgress(ctx context.Context, write watchProgressWrite) error {
	return s.q.MarkMovieWatchedFromProgress(ctx, database.MarkMovieWatchedFromProgressParams{
		UserID:        write.UserID,
		MovieID:       write.MediaID,
		SaveSessionID: write.SaveSessionID,
		SaveSequence:  write.SaveSequence,
	})
}

func (s movieWatchProgressStore) markUnwatched(ctx context.Context, userID int64, id int64) error {
	return s.q.MarkMovieUnwatched(ctx, database.MarkMovieUnwatchedParams{UserID: userID, MovieID: id})
}

type showEpisodeWatchProgressStore struct {
	q *database.Queries
}

func (s showEpisodeWatchProgressStore) exists(ctx context.Context, id int64) (bool, error) {
	return s.q.ShowEpisodeExists(ctx, id)
}

func (s showEpisodeWatchProgressStore) get(ctx context.Context, userID int64, id int64) (watchProgressRow, error) {
	row, err := s.q.GetShowEpisodeWatchProgress(ctx, database.GetShowEpisodeWatchProgressParams{UserID: userID, EpisodeID: id})
	return watchProgressRow(row), err
}

func (s showEpisodeWatchProgressStore) upsert(ctx context.Context, write watchProgressWrite) error {
	return s.q.UpsertShowEpisodeWatchProgress(ctx, database.UpsertShowEpisodeWatchProgressParams{
		UserID:        write.UserID,
		EpisodeID:     write.MediaID,
		ProgressSec:   write.ProgressSec,
		DurationSec:   write.DurationSec,
		SaveSessionID: write.SaveSessionID,
		SaveSequence:  write.SaveSequence,
	})
}

func (s showEpisodeWatchProgressStore) remove(ctx context.Context, userID int64, id int64) error {
	return s.q.DeleteShowEpisodeWatchProgress(ctx, database.DeleteShowEpisodeWatchProgressParams{UserID: userID, EpisodeID: id})
}

func (s showEpisodeWatchProgressStore) markWatched(ctx context.Context, userID int64, id int64) error {
	return s.q.MarkShowEpisodeWatched(ctx, database.MarkShowEpisodeWatchedParams{UserID: userID, EpisodeID: id})
}

func (s showEpisodeWatchProgressStore) markWatchedFromProgress(ctx context.Context, write watchProgressWrite) error {
	return s.q.MarkShowEpisodeWatchedFromProgress(ctx, database.MarkShowEpisodeWatchedFromProgressParams{
		UserID:        write.UserID,
		EpisodeID:     write.MediaID,
		SaveSessionID: write.SaveSessionID,
		SaveSequence:  write.SaveSequence,
	})
}

func (s showEpisodeWatchProgressStore) markUnwatched(ctx context.Context, userID int64, id int64) error {
	return s.q.MarkShowEpisodeUnwatched(ctx, database.MarkShowEpisodeUnwatchedParams{UserID: userID, EpisodeID: id})
}

func (app *Application) watchProgressStoreFor(kind mediaKind) watchProgressStore {
	if kind == mediaKindEpisode {
		return showEpisodeWatchProgressStore{q: app.Queries}
	}
	return movieWatchProgressStore{q: app.Queries}
}
