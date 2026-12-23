package main

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
)

type hlsAssetQueryParams struct {
	AudioTrack *int
	// Propagates the explicit audio pair onto every rewritten URL so asset
	// requests compute the manifest's session key.
	AudioProfile *helpers.HLSAudioProfileRequest
	// Likewise for video_codecs.
	VideoCodecs     helpers.HLSVideoCodecs
	StartSec        *int
	PlaybackSession string
	Reload          string
}

func buildHLSAssetQuerySuffix(query hlsAssetQueryParams) string {
	params := url.Values{}
	if query.AudioTrack != nil {
		params.Set("audio_track", strconv.Itoa(*query.AudioTrack))
	}
	if query.AudioProfile != nil {
		params.Set("audio_codec", string(query.AudioProfile.Codec))
		params.Set("audio_channels", strconv.Itoa(query.AudioProfile.MaxChannels))
	}
	videoCodecs := query.VideoCodecs.QueryValue()
	if videoCodecs != "" {
		params.Set("video_codecs", videoCodecs)
	}
	if query.StartSec != nil {
		params.Set("start", strconv.Itoa(*query.StartSec))
	}
	if strings.TrimSpace(query.PlaybackSession) != "" {
		params.Set("playback_session", strings.TrimSpace(query.PlaybackSession))
	}
	if strings.TrimSpace(query.Reload) != "" {
		params.Set("reload", strings.TrimSpace(query.Reload))
	}
	if len(params) == 0 {
		return ""
	}
	return "?" + params.Encode()
}

func finalizeEventPlaylist(raw string) string {
	out := strings.Replace(raw, "#EXT-X-PLAYLIST-TYPE:EVENT", "#EXT-X-PLAYLIST-TYPE:VOD", 1)
	if !strings.Contains(out, "#EXT-X-ENDLIST") {
		out = strings.TrimRight(out, "\n") + "\n#EXT-X-ENDLIST\n"
	}
	return out
}

const hlsStartAtBeginningTag = "#EXT-X-START:TIME-OFFSET=0"

// Without #EXT-X-ENDLIST a player treats the playlist as live and joins near
// the live edge, tens of seconds in because stream copy runs far ahead of real
// time. Native HLS (iPhone Safari) has no other way to be told; hls.js and the
// TV client pass an explicit position that overrides the tag.
func startLivePlaylistAtBeginning(playlist string) string {
	if strings.Contains(playlist, "#EXT-X-START:") {
		return playlist
	}
	return strings.Replace(playlist, "#EXTM3U", "#EXTM3U\n"+hlsStartAtBeginningTag, 1)
}

func rewriteLivePlaylist(playlist, baseURL, querySuffix string) string {
	return rewritePlaylistURLs(startLivePlaylistAtBeginning(playlist), baseURL, querySuffix)
}

func rewritePlaylistURLs(playlist, baseURL, querySuffix string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(playlist, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#EXT-X-MAP:") {
			initName := helpers.HLS_INIT_FILENAME
			trimmed = strings.Replace(trimmed,
				fmt.Sprintf(`URI="%s"`, initName),
				fmt.Sprintf(`URI="%s%s%s"`, baseURL, initName, querySuffix), 1)
			b.WriteString(trimmed)
		} else if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			b.WriteString(baseURL + trimmed + querySuffix)
		} else {
			b.WriteString(line)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// Transcode sessions only: -force_key_frames boundaries make the arithmetic
// exact. The tail past the last boundary folds into the final segment.
func generateVODPlaylist(totalDurationSec float64, frameRate float64, baseURL, querySuffix string, independentSegments bool) string {
	segDur := float64(helpers.HLS_SEGMENT_TIME_SEC)
	segCount := ffmpeg.HLSSegmentCount(totalDurationSec, frameRate)

	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:7\n")
	// Accurate only when the encoder honors forced keyframes as IDRs. hls.js
	// ignores the tag; Safari uses it to decode from any segment.
	if independentSegments {
		b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	}
	b.WriteString(fmt.Sprintf("#EXT-X-TARGETDURATION:%d\n", helpers.HLS_SEGMENT_TIME_SEC*2))
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
	b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	b.WriteString(fmt.Sprintf("#EXT-X-MAP:URI=\"%s%s%s\"\n", baseURL, helpers.HLS_INIT_FILENAME, querySuffix))

	for i := 0; i < segCount; i++ {
		dur := segDur
		last := i == segCount-1
		if last {
			dur = totalDurationSec - float64(i)*segDur
		}
		if dur <= 0 {
			dur = 0.001
		}
		b.WriteString(fmt.Sprintf("#EXTINF:%.6f,\n", dur))
		b.WriteString(baseURL + hlsSegmentFilename(i) + querySuffix + "\n")
	}

	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}
