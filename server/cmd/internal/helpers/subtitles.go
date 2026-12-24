package helpers

import "fmt"

const subtitleCacheKeyPrefix = "sub:"

var bitmapSubtitleCodecs = map[string]bool{
	"hdmv_pgs_subtitle": true,
	"dvd_subtitle":      true,
	"dvb_subtitle":      true,
	"xsub":              true,
}

func IsBitmapSubtitleCodec(codec string) bool {
	return bitmapSubtitleCodecs[normalizeCodec(codec)]
}

func IsSubRipSubtitleCodec(codec string) bool {
	return normalizeCodec(codec) == "subrip"
}

type SubtitleMatroskaPlan int

const (
	SubtitleMatroskaUnsupported SubtitleMatroskaPlan = iota
	SubtitleMatroskaCopy
	SubtitleMatroskaSubRip
)

var matroskaCopySubtitleCodecs = map[string]bool{
	"subrip":            true,
	"ass":               true,
	"ssa":               true,
	"hdmv_pgs_subtitle": true,
	"dvd_subtitle":      true,
	"dvb_subtitle":      true,
}

// Igloo's FFmpeg has no decoder for these, so a run could only fail.
var undecodableSubtitleCodecs = map[string]bool{
	"dvb_teletext":       true,
	"arib_caption":       true,
	"hdmv_text_subtitle": true,
}

func IsUndecodableSubtitleCodec(codec string) bool {
	return undecodableSubtitleCodecs[normalizeCodec(codec)]
}

// A VobSub track is copied only out of Matroska, which keeps the palette in its
// codec data; a player cannot draw it without one.
func SubtitleMatroskaPlanFor(codec string, container string) SubtitleMatroskaPlan {
	name := normalizeCodec(codec)
	isVobSubOutsideMatroska := name == "dvd_subtitle" && normalizeCodec(container) != "mkv"
	if isVobSubOutsideMatroska {
		return SubtitleMatroskaUnsupported
	}
	if matroskaCopySubtitleCodecs[name] {
		return SubtitleMatroskaCopy
	}
	hasNoText := bitmapSubtitleCodecs[name] || undecodableSubtitleCodecs[name]
	if hasNoText || name == "" {
		return SubtitleMatroskaUnsupported
	}
	return SubtitleMatroskaSubRip
}

// Whether a WebVTT request keeps the track's converted WebVTT on disk. True for
// every text track in Matroska whose copy would be converted to SubRip, which
// in practice are webvtt and text: reading it means reading the whole file, and
// the SubRip in between changes cues the media file's own conversion keeps, so
// no Matroska copy can stand in. Elsewhere such a track (mov_text in MP4) is
// read through the container's index, which is quick, on every cache miss.
func SubtitleWebVTTKeepsOutput(codec string, container string) bool {
	storedContainer := normalizeCodec(container)
	inMatroska := storedContainer == "mkv" || storedContainer == "webm"
	return inMatroska && SubtitleMatroskaPlanFor(codec, container) == SubtitleMatroskaSubRip
}

// fileID is the physical file (a show file id is shared by every episode in it),
// since the VTT depends only on the file's bytes.
func SubtitleCacheKey(kind string, fileID int64, streamIndex int64) string {
	return fmt.Sprintf("%s%d", SubtitleCachePrefix(kind, fileID), streamIndex)
}

func SubtitleCachePrefix(kind string, fileID int64) string {
	return fmt.Sprintf("%s%s:%d:", subtitleCacheKeyPrefix, kind, fileID)
}
