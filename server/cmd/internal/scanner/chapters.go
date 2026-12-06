package scanner

import (
	"fmt"

	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
)

// ReplaceChapters swaps a file's stored chapters for the probed ones.
func ReplaceChapters(chapters []ffprobe.Chapter, tables StreamTables) error {
	err := tables.DeleteChapters()
	if err != nil {
		return fmt.Errorf("delete %s chapters failed: %w", tables.Kind, err)
	}
	for _, chapter := range chapters {
		err := tables.InsertChapter(chapter.Tags.Title, ChapterStartTimeSeconds(chapter))
		if err != nil {
			return fmt.Errorf("insert chapter failed: %w", err)
		}
	}
	return nil
}

// ChapterStartTimeSeconds reads ffprobe's start_time. The raw start field is in
// the chapter's own time base and is not a usable fallback, so an unparsable
// start time places the chapter at zero.
func ChapterStartTimeSeconds(chapter ffprobe.Chapter) int64 {
	seconds, ok := helpers.ParseDurationSeconds(chapter.StartTime)
	if !ok {
		return 0
	}
	return int64(seconds)
}
