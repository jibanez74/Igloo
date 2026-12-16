package helpers

import "strings"

type HLSAudioCodec string

const (
	HLSAudioCodecAAC  HLSAudioCodec = "aac"
	HLSAudioCodecAC3  HLSAudioCodec = "ac3"
	HLSAudioCodecEAC3 HLSAudioCodec = "eac3"
)

const (
	HLS_AUDIO_MAX_CHANNELS_STEREO   = 2
	HLS_AUDIO_MAX_CHANNELS_SURROUND = 6

	HLS_EXPLICIT_AUDIO_SAMPLE_RATE = 48000

	HLS_LEGACY_AUDIO_ENCODER  = string(HLSAudioCodecAAC)
	HLS_LEGACY_AUDIO_CHANNELS = 2
	HLS_LEGACY_AUDIO_BITRATE  = "320k"
)

type HLSAudioProfileRequest struct {
	Codec       HLSAudioCodec
	MaxChannels int
}

// Only resolved values reach FFmpeg argument construction; raw query strings
// never do.
type HLSResolvedAudioProfile struct {
	Codec         HLSAudioCodec
	Encoder       string
	Channels      int
	ChannelLayout string
	Bitrate       string
	SampleRate    int
}

// Encoder strings must come from this table after validation, never from a query
// value.
var hlsAudioEncoderByCodec = map[HLSAudioCodec]string{
	HLSAudioCodecAC3:  "ac3",
	HLSAudioCodecEAC3: "eac3",
}

func HLSAudioEncoder(codec HLSAudioCodec) string {
	return hlsAudioEncoderByCodec[codec]
}

// AAC is legacy-only and rejected like any unknown value.
func ParseHLSAudioCodec(value string) (HLSAudioCodec, bool) {
	codec := HLSAudioCodec(strings.TrimSpace(value))
	_, ok := hlsAudioEncoderByCodec[codec]
	if !ok {
		return "", false
	}
	return codec, true
}

func IsAllowedHLSAudioMaxChannels(channels int) bool {
	return channels == HLS_AUDIO_MAX_CHANNELS_STEREO || channels == HLS_AUDIO_MAX_CHANNELS_SURROUND
}

func HLSAudioBitrate(codec HLSAudioCodec, channels int) string {
	eac3 := codec == HLSAudioCodecEAC3
	switch {
	case channels <= 1:
		return "192k"
	case channels == 2:
		return "384k"
	case channels <= 4:
		if eac3 {
			return "512k"
		}
		return "448k"
	default:
		if eac3 {
			return "768k"
		}
		return "640k"
	}
}

var hlsDefaultChannelLayoutNames = []string{"mono", "stereo", "3.0", "4.0", "5.0"}

func HLSDefaultChannelLayoutName(channels int) string {
	named := channels >= 1 && channels <= len(hlsDefaultChannelLayoutNames)
	if !named {
		return "5.1"
	}
	return hlsDefaultChannelLayoutNames[channels-1]
}

// The AC-3 and E-AC-3 encoders reject any other layout, and -ac picks one
// without regard to the source (-ac 3 turns 2.1 into 3.0(back) and drops the
// LFE), so the output layout is named explicitly from this table.
var hlsDolbyChannelLayouts = map[string]int{
	"mono":       1,
	"stereo":     2,
	"2.1":        3,
	"3.0":        3,
	"3.0(back)":  3,
	"3.1":        4,
	"4.0":        4,
	"quad":       4,
	"quad(side)": 4,
	"4.1":        5,
	"5.0":        5,
	"5.0(side)":  5,
	"5.1":        6,
	"5.1(side)":  6,
}

func IsHLSOutputChannelLayout(layout string, channels int) bool {
	count, ok := hlsDolbyChannelLayouts[layout]
	return ok && count == channels
}

// MaxChannels is a ceiling, never a target; encoders may still relabel layouts
// (5.1 becomes 5.1(side)). Unsupported source layouts (6.0, hexagonal) are
// remixed to the standard layout. The caller must have verified sourceChannels >
// 0.
func ResolveHLSAudioProfile(
	request HLSAudioProfileRequest,
	sourceChannels int,
	sourceChannelLayout string,
) HLSResolvedAudioProfile {
	channels := min(sourceChannels, request.MaxChannels)

	layout := strings.TrimSpace(sourceChannelLayout)
	downmixed := channels != sourceChannels
	if downmixed || !IsHLSOutputChannelLayout(layout, channels) {
		layout = HLSDefaultChannelLayoutName(channels)
	}

	return HLSResolvedAudioProfile{
		Codec:         request.Codec,
		Encoder:       HLSAudioEncoder(request.Codec),
		Channels:      channels,
		ChannelLayout: layout,
		Bitrate:       HLSAudioBitrate(request.Codec, channels),
		SampleRate:    HLS_EXPLICIT_AUDIO_SAMPLE_RATE,
	}
}
