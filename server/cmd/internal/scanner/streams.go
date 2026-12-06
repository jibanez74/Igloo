package scanner

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffprobe"
	"igloo/cmd/internal/helpers"
)

type StreamTables struct {
	Kind            string
	DeleteVideo     func(*database.Queries, context.Context, int64) error
	DeleteAudio     func(*database.Queries, context.Context, int64) error
	DeleteSubtitles func(*database.Queries, context.Context, int64) error
	DeleteChapters  func(*database.Queries, context.Context, int64) error
	InsertVideo     func(*database.Queries, context.Context, int64, VideoStreamFields) error
	InsertAudio     func(*database.Queries, context.Context, int64, AudioStreamFields) error
	InsertSubtitle  func(*database.Queries, context.Context, int64, SubtitleFields) error
	InsertChapter   func(q *database.Queries, ctx context.Context, id int64, title string, startTime int64) error
}

func ReplaceStreams(ctx context.Context, q *database.Queries, id int64, streams []ffprobe.Stream, tables *StreamTables) (int, error) {
	err := tables.DeleteVideo(q, ctx, id)
	if err != nil {
		return 0, fmt.Errorf("delete %s video streams failed: %w", tables.Kind, err)
	}
	err = tables.DeleteAudio(q, ctx, id)
	if err != nil {
		return 0, fmt.Errorf("delete %s audio streams failed: %w", tables.Kind, err)
	}
	err = tables.DeleteSubtitles(q, ctx, id)
	if err != nil {
		return 0, fmt.Errorf("delete %s subtitles failed: %w", tables.Kind, err)
	}
	return ClassifyStreams(streams,
		func(v VideoStreamFields) error { return tables.InsertVideo(q, ctx, id, v) },
		func(a AudioStreamFields) error { return tables.InsertAudio(q, ctx, id, a) },
		func(s SubtitleFields) error { return tables.InsertSubtitle(q, ctx, id, s) })
}

type VideoStreamFields struct {
	StreamIndex    int64
	Codec          string
	CodecProfile   sql.NullString
	CodecLevel     sql.NullInt64
	BitRate        int64
	Width          int64
	Height         int64
	CodedWidth     sql.NullInt64
	CodedHeight    sql.NullInt64
	AspectRatio    sql.NullString
	FrameRate      float64
	AvgFrameRate   sql.NullString
	BitDepth       sql.NullInt64
	PixelFormat    sql.NullString
	ColorRange     sql.NullString
	ColorSpace     sql.NullString
	ColorPrimaries sql.NullString
	ColorTransfer  sql.NullString
	FieldOrder     sql.NullString
	Rotation       sql.NullInt64
	// NULL without a Dolby Vision record; a compatibility id of 0 is real.
	DVProfile                 sql.NullInt64
	DVBLSignalCompatibilityID sql.NullInt64
	Language                  sql.NullString
	Title                     sql.NullString
}

type AudioStreamFields struct {
	StreamIndex   int64
	Codec         string
	CodecProfile  sql.NullString
	BitRate       int64
	SampleRate    sql.NullInt64
	Channels      int64
	ChannelLayout sql.NullString
	Language      sql.NullString
	Title         sql.NullString
	IsDefault     bool
}

type SubtitleFields struct {
	StreamIndex int64
	Codec       string
	Language    sql.NullString
	Title       sql.NullString
	IsForced    bool
	IsDefault   bool
}

// Attached pictures and cover-art codecs are skipped: artwork, not video.
// Callback errors come back wrapped as "insert <kind> failed: %w"; do not wrap
// them again.
func ClassifyStreams(
	streams []ffprobe.Stream,
	onVideo func(VideoStreamFields) error,
	onAudio func(AudioStreamFields) error,
	onSubtitle func(SubtitleFields) error,
) (int, error) {
	videoCount := 0
	for _, stream := range streams {
		var err error
		var kind string
		switch stream.CodecType {
		case "video":
			artwork := stream.Disposition.AttachedPic == 1 || helpers.IsCoverArtVideoCodec(stream.CodecName)
			if artwork {
				continue
			}
			kind = "video stream"
			err = onVideo(videoStreamFields(stream))
			if err == nil {
				videoCount++
			}
		case "audio":
			kind = "audio stream"
			err = onAudio(audioStreamFields(stream))
		case "subtitle":
			kind = "subtitle"
			err = onSubtitle(subtitleFields(stream))
		}
		if err != nil {
			return 0, fmt.Errorf("insert %s failed: %w", kind, err)
		}
	}
	return videoCount, nil
}

func videoStreamFields(stream ffprobe.Stream) VideoStreamFields {
	// An explicit 0-degree matrix persists as 0, absence as NULL, so
	// helpers.NullInt64 (0 -> NULL) does not fit.
	var rotation sql.NullInt64
	rotationDeg, hasRotation := stream.Rotation()
	if hasRotation {
		rotation = sql.NullInt64{Int64: rotationDeg, Valid: true}
	}
	var dvProfile, dvCompatibility sql.NullInt64
	profile, compatibility, hasDolbyVision := stream.DolbyVision()
	if hasDolbyVision {
		dvProfile = sql.NullInt64{Int64: profile, Valid: true}
		dvCompatibility = sql.NullInt64{Int64: compatibility, Valid: true}
	}
	return VideoStreamFields{
		StreamIndex:               int64(stream.Index),
		Codec:                     stream.CodecName,
		CodecProfile:              helpers.NullString(stream.Profile),
		CodecLevel:                helpers.NullInt64(int64(stream.Level)),
		BitRate:                   helpers.ParseBitRate(stream.BitRate),
		Width:                     int64(stream.Width),
		Height:                    int64(stream.Height),
		CodedWidth:                helpers.NullInt64(int64(stream.CodedWidth)),
		CodedHeight:               helpers.NullInt64(int64(stream.CodedHeight)),
		AspectRatio:               helpers.NullString(stream.AspectRatio),
		FrameRate:                 helpers.ParseFrameRate(stream.FrameRate),
		AvgFrameRate:              helpers.NullString(stream.AvgFrameRate),
		BitDepth:                  parseNullInt64(stream.BitDepth),
		PixelFormat:               helpers.NullString(stream.PixelFormat),
		ColorRange:                helpers.NullString(stream.ColorRange),
		ColorSpace:                helpers.NullString(stream.ColorSpace),
		ColorPrimaries:            helpers.NullString(stream.ColorPrimaries),
		ColorTransfer:             helpers.NullString(stream.ColorTransfer),
		FieldOrder:                helpers.NullString(stream.FieldOrder),
		Rotation:                  rotation,
		DVProfile:                 dvProfile,
		DVBLSignalCompatibilityID: dvCompatibility,
		Language:                  helpers.NullString(stream.Tags.Language),
		Title:                     helpers.NullString(stream.Tags.Title),
	}
}

func audioStreamFields(stream ffprobe.Stream) AudioStreamFields {
	return AudioStreamFields{
		StreamIndex:   int64(stream.Index),
		Codec:         stream.CodecName,
		CodecProfile:  helpers.NullString(stream.Profile),
		BitRate:       helpers.ParseBitRate(stream.BitRate),
		SampleRate:    parseNullInt64(stream.SampleRate),
		Channels:      int64(stream.Channels),
		ChannelLayout: helpers.NullString(stream.ChannelLayout),
		Language:      helpers.NullString(stream.Tags.Language),
		Title:         helpers.NullString(stream.Tags.Title),
		IsDefault:     stream.Disposition.Default == 1,
	}
}

func subtitleFields(stream ffprobe.Stream) SubtitleFields {
	return SubtitleFields{
		StreamIndex: int64(stream.Index),
		Codec:       stream.CodecName,
		Language:    helpers.NullString(stream.Tags.Language),
		Title:       helpers.NullString(stream.Tags.Title),
		IsForced:    stream.Disposition.Forced == 1 || titleMarksForced(stream.Tags.Title),
		IsDefault:   stream.Disposition.Default == 1,
	}
}

// titleMarksForced: many releases mark forced tracks only in the title and
// leave the disposition unset, and clients rely on is_forced. "forced" must be
// a whole word; a negating word right before it ("Non-Forced") cancels it.
func titleMarksForced(title string) bool {
	words := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for i, word := range words {
		if word != "forced" {
			continue
		}
		if i > 0 {
			switch words[i-1] {
			case "non", "not", "no":
				continue
			}
		}
		return true
	}
	return false
}

// parseNullInt64 is for values ffprobe reports as strings, where "0" differs
// from absent. Fields decoded as ints go through helpers.NullInt64 instead.
func parseNullInt64(value string) sql.NullInt64 {
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: parsed, Valid: true}
}
