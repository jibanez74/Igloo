package show

import (
	"context"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/scanner"
)

func showStreamTables(ctx context.Context, qtx *database.Queries, fileID int64) scanner.StreamTables {
	return scanner.StreamTables{
		Kind:            "show",
		DeleteVideo:     func() error { return qtx.DeleteShowFileVideoStreams(ctx, fileID) },
		DeleteAudio:     func() error { return qtx.DeleteShowFileAudioStreams(ctx, fileID) },
		DeleteSubtitles: func() error { return qtx.DeleteShowFileSubtitles(ctx, fileID) },
		DeleteChapters:  func() error { return qtx.DeleteShowFileChapters(ctx, fileID) },
		InsertVideo: func(v scanner.VideoStreamFields) error {
			return qtx.InsertShowVideoStream(ctx, database.InsertShowVideoStreamParams{
				FileID: fileID, StreamIndex: v.StreamIndex, Codec: v.Codec, CodecProfile: v.CodecProfile, CodecLevel: v.CodecLevel,
				BitRate: v.BitRate, Width: v.Width, Height: v.Height, CodedWidth: v.CodedWidth, CodedHeight: v.CodedHeight,
				AspectRatio: v.AspectRatio, FrameRate: v.FrameRate, AvgFrameRate: v.AvgFrameRate, BitDepth: v.BitDepth,
				PixelFormat: v.PixelFormat, ColorRange: v.ColorRange, ColorSpace: v.ColorSpace, ColorPrimaries: v.ColorPrimaries,
				ColorTransfer: v.ColorTransfer, FieldOrder: v.FieldOrder, Rotation: v.Rotation,
				DvProfile: v.DVProfile, DvBlSignalCompatibilityID: v.DVBLSignalCompatibilityID, Language: v.Language, Title: v.Title,
			})
		},
		InsertAudio: func(a scanner.AudioStreamFields) error {
			return qtx.InsertShowAudioStream(ctx, database.InsertShowAudioStreamParams{
				FileID: fileID, StreamIndex: a.StreamIndex, Codec: a.Codec, CodecProfile: a.CodecProfile, BitRate: a.BitRate,
				SampleRate: a.SampleRate, Channels: a.Channels, ChannelLayout: a.ChannelLayout, Language: a.Language, Title: a.Title, IsDefault: a.IsDefault,
			})
		},
		InsertSubtitle: func(sub scanner.SubtitleFields) error {
			return qtx.InsertShowSubtitle(ctx, database.InsertShowSubtitleParams{
				FileID: fileID, StreamIndex: sub.StreamIndex, Codec: sub.Codec, Language: sub.Language, Title: sub.Title, IsForced: sub.IsForced, IsDefault: sub.IsDefault,
			})
		},
		InsertChapter: func(title string, startTime int64) error {
			return qtx.InsertShowChapter(ctx, database.InsertShowChapterParams{FileID: fileID, Title: title, StartTime: startTime})
		},
	}
}
