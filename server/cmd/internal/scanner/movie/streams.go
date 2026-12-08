package movie

import (
	"context"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/scanner"
)

var movieStreamTables = scanner.StreamTables{
	Kind:            "movie",
	DeleteVideo:     (*database.Queries).DeleteMovieVideoStreams,
	DeleteAudio:     (*database.Queries).DeleteMovieAudioStreams,
	DeleteSubtitles: (*database.Queries).DeleteMovieSubtitles,
	DeleteChapters:  (*database.Queries).DeleteMovieChapters,
	InsertVideo: func(q *database.Queries, ctx context.Context, movieID int64, v scanner.VideoStreamFields) error {
		return q.InsertVideoStream(ctx, database.InsertVideoStreamParams{
			MovieID: movieID, StreamIndex: v.StreamIndex, Codec: v.Codec, CodecProfile: v.CodecProfile, CodecLevel: v.CodecLevel,
			BitRate: v.BitRate, Width: v.Width, Height: v.Height, CodedWidth: v.CodedWidth, CodedHeight: v.CodedHeight,
			AspectRatio: v.AspectRatio, FrameRate: v.FrameRate, AvgFrameRate: v.AvgFrameRate, BitDepth: v.BitDepth,
			PixelFormat: v.PixelFormat, ColorRange: v.ColorRange, ColorSpace: v.ColorSpace, ColorPrimaries: v.ColorPrimaries,
			ColorTransfer: v.ColorTransfer, FieldOrder: v.FieldOrder, Rotation: v.Rotation,
			DvProfile: v.DVProfile, DvBlSignalCompatibilityID: v.DVBLSignalCompatibilityID, Language: v.Language, Title: v.Title,
		})
	},
	InsertAudio: func(q *database.Queries, ctx context.Context, movieID int64, a scanner.AudioStreamFields) error {
		return q.InsertAudioStream(ctx, database.InsertAudioStreamParams{
			MovieID: movieID, StreamIndex: a.StreamIndex, Codec: a.Codec, CodecProfile: a.CodecProfile, BitRate: a.BitRate,
			SampleRate: a.SampleRate, Channels: a.Channels, ChannelLayout: a.ChannelLayout, Language: a.Language, Title: a.Title, IsDefault: a.IsDefault,
		})
	},
	InsertSubtitle: func(q *database.Queries, ctx context.Context, movieID int64, sub scanner.SubtitleFields) error {
		return q.InsertSubtitle(ctx, database.InsertSubtitleParams{
			MovieID: movieID, StreamIndex: sub.StreamIndex, Codec: sub.Codec, Language: sub.Language, Title: sub.Title, IsForced: sub.IsForced, IsDefault: sub.IsDefault,
		})
	},
	InsertChapter: func(q *database.Queries, ctx context.Context, movieID int64, title string, startTime int64) error {
		return q.InsertChapter(ctx, database.InsertChapterParams{MovieID: movieID, Title: title, StartTime: startTime})
	},
}
