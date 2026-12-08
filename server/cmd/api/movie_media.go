package main

import (
	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

// Direct playback is offered for MP4 alone, so a watch room compares
// videoContentType against it.
const mp4ContentType = "video/mp4"

// One MIME type for the direct stream endpoints, technical details and the
// watch-room direct-play check: the client's decision and the server's
// validation agree only while they read the same string. The container map
// wins; the stored mime_type covers containers it lacks.
func videoContentType(container string, storedMimeType string) string {
	contentType := helpers.VideoMimeTypes[container]
	if contentType == "" {
		return storedMimeType
	}
	return contentType
}

// Skips embedded cover art. Mirrors getPrimaryVideoStream in
// web/src/lib/playback.ts so an attached picture sorting first cannot make
// client and server judge different streams.
func primaryVideoStream(streams []database.VideoStream) *database.VideoStream {
	if len(streams) == 0 {
		return nil
	}

	for i := range streams {
		if !helpers.IsPlaybackCoverArtVideoCodec(streams[i].Codec) {
			return &streams[i]
		}
	}

	return &streams[0]
}
