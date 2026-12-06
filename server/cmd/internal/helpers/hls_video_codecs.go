package helpers

import "strings"

const HLSVideoCodecHEVC = "hevc"

type HLSVideoCodecs struct {
	HEVC bool
}

// An empty list or unknown codec is invalid, so a typo never silently degrades
// to a transcode.
func ParseHLSVideoCodecs(value string) (HLSVideoCodecs, bool) {
	var codecs HLSVideoCodecs
	for token := range strings.SplitSeq(value, ",") {
		if strings.TrimSpace(token) != HLSVideoCodecHEVC {
			return HLSVideoCodecs{}, false
		}
		codecs.HEVC = true
	}
	return codecs, true
}

func (c HLSVideoCodecs) QueryValue() string {
	if c.HEVC {
		return HLSVideoCodecHEVC
	}
	return ""
}

func (c HLSVideoCodecs) SessionKey() string {
	if c.HEVC {
		return "video:hevc"
	}
	return "video:h264"
}

func IsHEVC(codec string) bool {
	switch normalizeCodec(codec) {
	case "hevc", "h265", "h.265":
		return true
	default:
		return false
	}
}

// FFmpeg tags copied HEVC hev1, which Safari refuses; hvc1 plays everywhere fMP4
// HEVC does.
func HLSCopyVideoTag(codec string) string {
	if IsHEVC(codec) {
		return "hvc1"
	}
	return ""
}
