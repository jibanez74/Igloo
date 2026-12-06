package helpers

import "maps"

var coverArtVideoCodecs = map[string]bool{
	"png": true,
	"gif": true,
	"bmp": true,
}

// Mirrors COVER_ART_CODECS in web/src/lib/playback.ts so client and server never
// judge different streams to be the feature. MJPEG is playback-only:
// docs/ffmpeg.md keeps it an accepted video codec on import.
var playbackCoverArtVideoCodecs = func() map[string]bool {
	codecs := maps.Clone(coverArtVideoCodecs)
	codecs["mjpeg"] = true
	return codecs
}()

func IsCoverArtVideoCodec(codec string) bool {
	return coverArtVideoCodecs[normalizeCodec(codec)]
}

func IsPlaybackCoverArtVideoCodec(codec string) bool {
	return playbackCoverArtVideoCodecs[normalizeCodec(codec)]
}
