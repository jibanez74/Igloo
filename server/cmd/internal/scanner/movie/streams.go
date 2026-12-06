package movie

import (
	"context"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/scanner"
)

func movieStreamTables(ctx context.Context, qtx *database.Queries, movieID int64) scanner.StreamTables {
	return scanner.StreamTables{
		Kind:            "movie",
		DeleteVideo:     func() error { return qtx.DeleteMovieVideoStreams(ctx, movieID) },
		DeleteAudio:     func() error { return qtx.DeleteMovieAudioStreams(ctx, movieID) },
		DeleteSubtitles: func() error { return qtx.DeleteMovieSubtitles(ctx, movieID) },
		DeleteChapters:  func() error { return qtx.DeleteMovieChapters(ctx, movieID) },
		InsertVideo: func(v scanner.VideoStreamFields) error {
			return qtx.InsertVideoStream(ctx, database.InsertVideoStreamParams{
				MovieID: movieID, StreamIndex: v.StreamIndex, Codec: v.Codec, CodecProfile: v.CodecProfile, CodecLevel: v.CodecLevel,
				BitRate: v.BitRate, Width: v.Width, Height: v.Height, CodedWidth: v.CodedWidth, CodedHeight: v.CodedHeight,
				AspectRatio: v.AspectRatio, FrameRate: v.FrameRate, AvgFrameRate: v.AvgFrameRate, BitDepth: v.BitDepth,
				PixelFormat: v.PixelFormat, ColorRange: v.ColorRange, ColorSpace: v.ColorSpace, ColorPrimaries: v.ColorPrimaries,
				ColorTransfer: v.ColorTransfer, FieldOrder: v.FieldOrder, Rotation: v.Rotation,
				DvProfile: v.DVProfile, DvBlSignalCompatibilityID: v.DVBLSignalCompatibilityID, Language: v.Language, Title: v.Title,
			})
		},
		InsertAudio: func(a scanner.AudioStreamFields) error {
			return qtx.InsertAudioStream(ctx, database.InsertAudioStreamParams{
				MovieID: movieID, StreamIndex: a.StreamIndex, Codec: a.Codec, CodecProfile: a.CodecProfile, BitRate: a.BitRate,
				SampleRate: a.SampleRate, Channels: a.Channels, ChannelLayout: a.ChannelLayout, Language: a.Language, Title: a.Title, IsDefault: a.IsDefault,
			})
		},
		InsertSubtitle: func(sub scanner.SubtitleFields) error {
			return qtx.InsertSubtitle(ctx, database.InsertSubtitleParams{
				MovieID: movieID, StreamIndex: sub.StreamIndex, Codec: sub.Codec, Language: sub.Language, Title: sub.Title, IsForced: sub.IsForced, IsDefault: sub.IsDefault,
			})
		},
		InsertChapter: func(title string, startTime int64) error {
			return qtx.InsertChapter(ctx, database.InsertChapterParams{MovieID: movieID, Title: title, StartTime: startTime})
		},
	}
}
