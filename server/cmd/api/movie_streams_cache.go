package main

import (
	"context"
	"strconv"
	"time"

	"igloo/cmd/internal/database"
)

const (
	// Pin checks run on every direct-play byte range and HLS manifest refresh,
	// which must not queue behind the scanner on the single connection. Rescans
	// and deletes evict; the TTL is a backstop.
	movieStreamsCacheTTL   = time.Minute
	movieStreamsCacheSweep = 2 * time.Minute
)

// Both track lists in one entry: an HLS room verifies both pins on one request,
// so a miss costs one fill.
type movieStreams struct {
	Audio     []database.AudioStream
	Subtitles []database.Subtitle
}

func movieStreamsKey(movieID int64) string {
	return "movie-streams:" + strconv.FormatInt(movieID, 10)
}

// A rescan rewrites these rows and invalidates this cache in the same commit
// hook as streamFileCache, so the next pin check sees the new ordinals.
func (app *Application) movieStreamsFor(ctx context.Context, movieID int64) (movieStreams, error) {
	return app.MovieStreamsCache.resolve(movieStreamsKey(movieID), func() (movieStreams, error) {
		audio, err := app.Queries.GetAudioStreamsByMovieID(ctx, movieID)
		if err != nil {
			return movieStreams{}, err
		}

		subtitles, err := app.Queries.GetSubtitlesByMovieID(ctx, movieID)
		if err != nil {
			return movieStreams{}, err
		}

		return movieStreams{Audio: audio, Subtitles: subtitles}, nil
	})
}
