package helpers

import "slices"

const bitsPerMegabit = 1_000_000

type HLSProfileConfig struct {
	ID     string // profile id (e.g. 1080p_4mbps)
	Height int    // target height
	// VideoBitrate goes to FFmpeg verbatim; VideoMbps is the same number for
	// comparisons. A test keeps them in step.
	VideoBitrate string // e.g. "8M", "4M"
	VideoMbps    int    // e.g. 8, 4
	Bufsize      string // e.g. "16M", "8M"
}

const (
	HLS_PROFILE_REMUX        = "remux"
	HLS_PROFILE_2160P_16MBPS = "2160p_16mbps"
	HLS_PROFILE_1080P_8MBPS  = "1080p_8mbps"
	HLS_PROFILE_1080P_6MBPS  = "1080p_6mbps"
	HLS_PROFILE_1080P_4MBPS  = "1080p_4mbps"
	HLS_PROFILE_720P_3MBPS   = "720p_3mbps"
)

// HLS_PROFILE_REMUX has no HLSProfileConfigs entry: it has no resolution or
// bitrate constraints.
var HLSAllowedProfiles = []string{
	HLS_PROFILE_REMUX,
	HLS_PROFILE_2160P_16MBPS,
	HLS_PROFILE_1080P_8MBPS,
	HLS_PROFILE_1080P_6MBPS,
	HLS_PROFILE_1080P_4MBPS,
	HLS_PROFILE_720P_3MBPS,
}

var HLSProfileConfigs = map[string]HLSProfileConfig{
	HLS_PROFILE_2160P_16MBPS: {ID: HLS_PROFILE_2160P_16MBPS, Height: 2160, VideoBitrate: "16M", VideoMbps: 16, Bufsize: "32M"},
	HLS_PROFILE_1080P_8MBPS:  {ID: HLS_PROFILE_1080P_8MBPS, Height: 1080, VideoBitrate: "8M", VideoMbps: 8, Bufsize: "16M"},
	HLS_PROFILE_1080P_6MBPS:  {ID: HLS_PROFILE_1080P_6MBPS, Height: 1080, VideoBitrate: "6M", VideoMbps: 6, Bufsize: "12M"},
	HLS_PROFILE_1080P_4MBPS:  {ID: HLS_PROFILE_1080P_4MBPS, Height: 1080, VideoBitrate: "4M", VideoMbps: 4, Bufsize: "8M"},
	HLS_PROFILE_720P_3MBPS:   {ID: HLS_PROFILE_720P_3MBPS, Height: 720, VideoBitrate: "3M", VideoMbps: 3, Bufsize: "6M"},
}

func IsAllowedHLSProfile(profile string) bool {
	return slices.Contains(HLSAllowedProfiles, profile)
}

// libx264 at 2160p with software tone-mapping ran at 0.64x realtime on an 8-core
// Ryzen 7 5800X and stalls for good; 1080p stays ahead of playback.
const HLS_CPU_MAX_TRANSCODE_HEIGHT = 1080

func HLSMaxTranscodeHeight(effectiveDevice string) int {
	if effectiveDevice == HARDWARE_ACCELERATION_DEVICE_CPU {
		return HLS_CPU_MAX_TRANSCODE_HEIGHT
	}

	tallest := 0
	for _, cfg := range HLSProfileConfigs {
		tallest = max(tallest, cfg.Height)
	}

	return tallest
}

// A profile that already fits is returned unchanged; when nothing fits, the
// cheapest configured profile is returned. Remux and unknown ids pass through.
func ConstrainHLSProfile(profileID string, maxHeight int, maxVideoMbps float64) string {
	cfg, ok := HLSProfileConfigs[profileID]
	if !ok {
		return profileID
	}

	heightCap := cfg.Height
	if maxHeight > 0 && maxHeight < heightCap {
		heightCap = maxHeight
	}
	mbpsCap := float64(cfg.VideoMbps)
	if maxVideoMbps > 0 && maxVideoMbps < mbpsCap {
		mbpsCap = maxVideoMbps
	}

	var cheapest string
	for _, candidateID := range HLSAllowedProfiles {
		candidate, ok := HLSProfileConfigs[candidateID]
		if !ok {
			continue
		}

		fits := candidate.Height <= heightCap && float64(candidate.VideoMbps) <= mbpsCap
		if fits {
			return candidateID
		}
		cheapest = candidateID
	}

	return cheapest
}

// Bitrate never changes the height; a bitrate of 0 (ffprobe often reports
// unknown) keeps the richest profile at that height.
func BestFitHLSFallbackProfile(sourceHeight, sourceBitRate int64) string {
	tier := hlsFallbackTier(sourceHeight)
	if len(tier) == 0 {
		return HLS_PROFILE_720P_3MBPS
	}

	if sourceBitRate <= 0 {
		return tier[0].ID
	}

	for _, cfg := range tier {
		if int64(cfg.VideoMbps)*bitsPerMegabit <= sourceBitRate {
			return cfg.ID
		}
	}

	// Every profile at this height exceeds the source's bitrate, so take the
	// cheapest: extra bits re-encode detail the source never had.
	return tier[len(tier)-1].ID
}

func hlsFallbackTier(sourceHeight int64) []HLSProfileConfig {
	var tier []HLSProfileConfig

	for _, profileID := range HLSAllowedProfiles {
		// Remux has no config, and a profile with no configured height would
		// match every source.
		cfg, ok := HLSProfileConfigs[profileID]
		if !ok || cfg.Height <= 0 {
			continue
		}

		if len(tier) == 0 {
			if sourceHeight >= int64(cfg.Height) {
				tier = append(tier, cfg)
			}

			continue
		}

		if cfg.Height != tier[0].Height {
			break
		}

		tier = append(tier, cfg)
	}

	return tier
}

func IsBrowserCompatibleH264(codec string) bool {
	switch normalizeCodec(codec) {
	case "h264", "h.264", "avc", "avc1":
		return true
	default:
		return false
	}
}

// Mirrors BROWSER_COMPATIBLE_AUDIO_CODECS and isAudioDirectPlayable in
// web/src/lib/playback.ts; keep the two in sync. An empty codec passes there
// too.
func IsBrowserDirectPlayAudio(codec string) bool {
	switch normalizeCodec(codec) {
	case "", "aac", "mp3", "opus", "vorbis", "flac":
		return true
	default:
		return false
	}
}
