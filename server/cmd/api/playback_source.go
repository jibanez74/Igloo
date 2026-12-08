package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"igloo/cmd/internal/database"
)

// Movies and TV episodes share one playback pipeline (direct play, HLS,
// subtitles, progress); the kind only decides which rows feed it.
type mediaKind string

const (
	mediaKindMovie   mediaKind = "movie"
	mediaKindEpisode mediaKind = "episode"
)

// The client-facing playback identity that URLs, HLS session keys, the
// direct-stream cache and watch progress use. Never a file id: two episodes in
// one combined file are two refs.
type mediaRef struct {
	Kind mediaKind
	ID   int64
}

func movieRef(id int64) mediaRef {
	return mediaRef{Kind: mediaKindMovie, ID: id}
}

func episodeRef(id int64) mediaRef {
	return mediaRef{Kind: mediaKindEpisode, ID: id}
}

func (ref mediaRef) String() string {
	return string(ref.Kind) + ":" + strconv.FormatInt(ref.ID, 10)
}

func (kind mediaKind) notFoundMessage() string {
	return string(kind) + " not found"
}

func (ref mediaRef) notFoundMessage() string {
	return ref.Kind.notFoundMessage()
}

func invalidMediaIDMessage(kind mediaKind) string {
	return "invalid " + string(kind) + " id"
}

// FileID is the physical-file identity per-file persistence keys on (remux
// verdicts, subtitle cache): the movie id for a movie, show_files.id for an
// episode, so episodes sharing a combined file share those rows.
type playbackSource struct {
	Ref       mediaRef
	FileID    int64
	FilePath  string
	FileName  string
	Container string
	MimeType  string
	Size      int64
	UpdatedAt string
	Duration  sql.NullFloat64
}

// Zero when it cannot be established. ffprobe often omits per-stream bit_rate
// for Matroska, exactly the sources that fail the remux gate, so the container
// average is the fallback. It reads high (audio and overhead included), which
// biases toward the richer profile, never past what the file carries.
func sourceVideoBitRate(source playbackSource, primaryVideo *database.VideoStream) int64 {
	if primaryVideo != nil && primaryVideo.BitRate > 0 {
		return primaryVideo.BitRate
	}

	if source.Size <= 0 || !source.Duration.Valid || source.Duration.Float64 <= 0 {
		return 0
	}

	return int64(float64(source.Size) * 8 / source.Duration.Float64)
}

func playbackSourceFromMovie(movie database.Movie) playbackSource {
	return playbackSource{
		Ref:       movieRef(movie.ID),
		FileID:    movie.ID,
		FilePath:  movie.FilePath,
		FileName:  movie.FileName,
		Container: movie.Container,
		MimeType:  movie.MimeType,
		Size:      movie.Size,
		UpdatedAt: movie.UpdatedAt,
		Duration:  movie.Duration,
	}
}

func playbackSourceFromShowFile(episodeID int64, file database.GetShowFileForEpisodeRow) playbackSource {
	return playbackSource{
		Ref:       episodeRef(episodeID),
		FileID:    file.ID,
		FilePath:  file.FilePath,
		FileName:  file.FileName,
		Container: file.Container,
		MimeType:  file.MimeType,
		Size:      file.Size,
		UpdatedAt: file.UpdatedAt,
		Duration:  file.Duration,
	}
}

// sql.ErrNoRows is returned unwrapped for both kinds so callers keep one
// not-found check.
func (app *Application) loadPlaybackSource(ctx context.Context, ref mediaRef) (playbackSource, error) {
	switch ref.Kind {
	case mediaKindMovie:
		movie, err := app.Queries.GetMovieByID(ctx, ref.ID)
		if err != nil {
			return playbackSource{}, err
		}
		return playbackSourceFromMovie(movie), nil
	case mediaKindEpisode:
		file, err := app.Queries.GetShowFileForEpisode(ctx, ref.ID)
		if err != nil {
			return playbackSource{}, err
		}
		return playbackSourceFromShowFile(ref.ID, file), nil
	default:
		return playbackSource{}, fmt.Errorf("unknown media kind %q", ref.Kind)
	}
}

// The show stream tables mirror the movie ones keyed on a file, and playback
// reads only the probe columns, so these converters let show rows flow through
// movie-typed code. ID and MovieID stay zero because the playback path never
// reads them. Chapters need no converter: they are only served.

func showVideoStreamAsPlayback(row database.GetShowVideoStreamsByFileIDRow) database.VideoStream {
	return database.VideoStream{
		StreamIndex:               row.StreamIndex,
		Codec:                     row.Codec,
		CodecProfile:              row.CodecProfile,
		CodecLevel:                row.CodecLevel,
		BitRate:                   row.BitRate,
		Width:                     row.Width,
		Height:                    row.Height,
		CodedWidth:                row.CodedWidth,
		CodedHeight:               row.CodedHeight,
		AspectRatio:               row.AspectRatio,
		FrameRate:                 row.FrameRate,
		AvgFrameRate:              row.AvgFrameRate,
		BitDepth:                  row.BitDepth,
		PixelFormat:               row.PixelFormat,
		ColorRange:                row.ColorRange,
		ColorSpace:                row.ColorSpace,
		ColorPrimaries:            row.ColorPrimaries,
		ColorTransfer:             row.ColorTransfer,
		FieldOrder:                row.FieldOrder,
		Rotation:                  row.Rotation,
		DvProfile:                 row.DvProfile,
		DvBlSignalCompatibilityID: row.DvBlSignalCompatibilityID,
		Language:                  row.Language,
		Title:                     row.Title,
	}
}

func showAudioStreamAsPlayback(row database.GetShowAudioStreamsByFileIDRow) database.AudioStream {
	return database.AudioStream{
		StreamIndex:   row.StreamIndex,
		Codec:         row.Codec,
		CodecProfile:  row.CodecProfile,
		BitRate:       row.BitRate,
		SampleRate:    row.SampleRate,
		Channels:      row.Channels,
		ChannelLayout: row.ChannelLayout,
		Language:      row.Language,
		Title:         row.Title,
		IsDefault:     row.IsDefault,
	}
}

func showSubtitleAsPlayback(row database.GetShowSubtitlesByFileIDRow) database.Subtitle {
	return database.Subtitle{
		StreamIndex: row.StreamIndex,
		Codec:       row.Codec,
		Language:    row.Language,
		Title:       row.Title,
		IsForced:    row.IsForced,
		IsDefault:   row.IsDefault,
	}
}

func loadPlaybackVideoStreams(ctx context.Context, q *database.Queries, source playbackSource) ([]database.VideoStream, error) {
	if source.Ref.Kind == mediaKindMovie {
		return q.GetVideoStreamsByMovieID(ctx, source.FileID)
	}

	rows, err := q.GetShowVideoStreamsByFileID(ctx, source.FileID)
	if err != nil {
		return nil, err
	}
	streams := make([]database.VideoStream, len(rows))
	for i, row := range rows {
		streams[i] = showVideoStreamAsPlayback(row)
	}
	return streams, nil
}

// The audio_track ordinal the client selects is the position in this slice.
func loadPlaybackAudioStreams(ctx context.Context, q *database.Queries, source playbackSource) ([]database.AudioStream, error) {
	if source.Ref.Kind == mediaKindMovie {
		return q.GetAudioStreamsByMovieID(ctx, source.FileID)
	}

	rows, err := q.GetShowAudioStreamsByFileID(ctx, source.FileID)
	if err != nil {
		return nil, err
	}
	streams := make([]database.AudioStream, len(rows))
	for i, row := range rows {
		streams[i] = showAudioStreamAsPlayback(row)
	}
	return streams, nil
}

// The web.vtt route's trackIndex is the position in this slice, not the ffprobe
// stream index.
func loadPlaybackSubtitles(ctx context.Context, q *database.Queries, source playbackSource) ([]database.Subtitle, error) {
	if source.Ref.Kind == mediaKindMovie {
		return q.GetSubtitlesByMovieID(ctx, source.FileID)
	}

	rows, err := q.GetShowSubtitlesByFileID(ctx, source.FileID)
	if err != nil {
		return nil, err
	}
	subtitles := make([]database.Subtitle, len(rows))
	for i, row := range rows {
		subtitles[i] = showSubtitleAsPlayback(row)
	}
	return subtitles, nil
}

func parseMediaID(raw string, kind mediaKind) (mediaRef, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return mediaRef{}, errors.New(invalidMediaIDMessage(kind))
	}
	return mediaRef{Kind: kind, ID: id}, nil
}
