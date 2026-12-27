package main

import (
	"math"

	"igloo/cmd/internal/database"
)

func normalizeChapterStartTimeSeconds(startTime int64, durationSec float64) int64 {
	if startTime <= 0 {
		return 0
	}

	if durationSec <= 0 {
		return startTime
	}

	// The guard also catches +Inf, whose int64 conversion is negative.
	limit := int64(math.Ceil(durationSec))
	if limit <= 0 {
		return startTime
	}
	return min(startTime, limit)
}

func normalizeChaptersStartTimes(
	chapters []database.Chapter,
	durationSec float64,
) []database.Chapter {
	if len(chapters) == 0 {
		return chapters
	}

	normalized := make([]database.Chapter, len(chapters))
	copy(normalized, chapters)

	for i := range normalized {
		normalized[i].StartTime = normalizeChapterStartTimeSeconds(
			normalized[i].StartTime,
			durationSec,
		)
	}
	return normalized
}

func (app *Application) logNormalizedChapterStartTimes(
	movie database.Movie,
	original []database.Chapter,
	normalized []database.Chapter,
) {
	count := min(len(original), len(normalized))
	for i := 0; i < count; i++ {
		if original[i].StartTime == normalized[i].StartTime {
			continue
		}

		app.Logger.Debug(
			"normalized chapter start time",
			"movie_id", movie.ID,
			"movie_title", movie.Title,
			"chapter_id", normalized[i].ID,
			"chapter_index", i,
			"original_start_time", original[i].StartTime,
			"normalized_start_time", normalized[i].StartTime,
		)
	}
}
