package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
)

// Transcode sessions pin keyframes to the segment cadence, so a playlist
// synthesized from the duration is exact. Copy-video sessions split only on
// source keyframes, so their playlist is read back from FFmpeg and the request
// waits for the first segment.
//
// Neither is answered before FFmpeg produced something: a synthesized playlist
// for an encoder that died at startup would lead the client to an unrecoverable
// 500 on init.mp4.
func buildHLSPlaylistBody(
	ctx context.Context,
	session *HLSSession,
	durationSec float64,
	baseURL string,
	querySuffix string,
) (string, error) {
	if session == nil {
		return "", errHLSSessionNotFound
	}

	// On the cold-start and post-seek path, so poll as tightly as the segment handler.
	ticker := time.NewTicker(hlsSegmentPoll)
	defer ticker.Stop()

	deadline := time.Now().Add(hlsLivePlaylistWait)
	for {
		// onExit publishes FinalPlaylist before marking the session exited, so
		// reading the exit first closes the race with a session finishing here.
		exited, exitErr := session.exitStatus()
		finalPlaylist := session.currentFinalPlaylist()
		if finalPlaylist != "" {
			if !hasPlayableSegment(finalPlaylist) {
				return "", errHLSSessionEmpty
			}
			return rewritePlaylistURLs(finalPlaylist, baseURL, querySuffix), nil
		}

		// Checked before the live file, which outlives its process: an exit
		// here means nothing is publishable, and the live EVENT playlist would
		// be reloaded forever.
		if exited {
			// A stop Igloo asked for is a lost session, not a failed one:
			// clients rebase on a 404, but only retry a manifest 500.
			if session.stopped() {
				return "", errHLSSessionNotFound
			}
			if exitErr != nil {
				return "", fmt.Errorf("%w: %v", errHLSSessionFailed, exitErr)
			}
			return "", errHLSSessionEmpty
		}

		if session.CopyVideo {
			livePlaylist, readErr := readLiveHLSPlaylist(session.TempDir)
			if readErr == nil {
				return rewriteLivePlaylist(livePlaylist, baseURL, querySuffix), nil
			}
		} else {
			initReady := segmentReady(session, helpers.HLS_INIT_FILENAME)
			if initReady {
				return generateVODPlaylist(durationSec, session.SourceFrameRate, baseURL, querySuffix, session.IndependentSegments), nil
			}
		}

		if !time.Now().Before(deadline) {
			return "", errHLSPlaylistNotReady
		}

		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

// FFmpeg renames the playlist into place, so a read is never torn. A seek past
// the end exits cleanly with one empty `#EXTINF:0.000000` segment under
// `#EXT-X-TARGETDURATION:0`; that is rejected as nothing produced.
func readLiveHLSPlaylist(tempDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(tempDir, helpers.HLS_PLAYLIST_FILENAME))
	if err != nil {
		return "", err
	}

	playlist := string(raw)
	if !hasPlayableSegment(playlist) {
		return "", errHLSPlaylistNotReady
	}
	return playlist, nil
}

func hasPlayableSegment(playlist string) bool {
	for line := range strings.SplitSeq(playlist, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "#EXTINF:") {
			continue
		}

		value := strings.TrimPrefix(trimmed, "#EXTINF:")
		value = strings.TrimSuffix(strings.TrimSpace(value), ",")

		duration, parseErr := strconv.ParseFloat(strings.TrimSpace(value), 64)
		if parseErr == nil && duration > 0 {
			return true
		}
	}
	return false
}

// awaitPlayPosition waits until a copy-video session's output reaches where its
// client starts to play, and returns the playlist of that moment. A player
// cannot seek past the end of a live playlist: it started there, seconds early.
// Only a session that is starting is waited for: a player that plays already
// needs what there is. A watch room's position moves on during the wait.
func awaitPlayPosition(
	ctx context.Context,
	session *HLSSession,
	playlist string,
	playOffsetSec func() float64,
	baseURL string,
	querySuffix string,
) (string, error) {
	deadline := session.StartedAt.Add(hlsLivePlaylistWait)
	ticker := time.NewTicker(hlsSegmentPoll)
	defer ticker.Stop()

	for {
		// First, since a live playlist would be reloaded after its FFmpeg is gone.
		if session.stopped() {
			return "", errHLSSessionNotFound
		}
		exited, _ := session.exitStatus()
		if exited {
			return buildHLSPlaylistBody(ctx, session, sessionPlaylistDurationSec(session), baseURL, querySuffix)
		}
		waitedOut := !time.Now().Before(deadline)
		if waitedOut || reachesPlayPosition(session, playlist, playOffsetSec()) {
			return playlist, nil
		}

		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
		livePlaylist, err := readLiveHLSPlaylist(session.TempDir)
		if err == nil {
			playlist = rewriteLivePlaylist(livePlaylist, baseURL, querySuffix)
		}
	}
}

// Past the position, the player needs media until it reloads the playlist, up
// to a target duration later.
func reachesPlayPosition(session *HLSSession, playlist string, playOffsetSec float64) bool {
	if session.measuringActualStart() {
		return false
	}

	landedSec := session.landedStartSec()
	output := parseHLSPublishedOutput(playlist)
	return output.totalSec >= session.StartSec-landedSec+playOffsetSec+output.longestSec
}

func sessionPlaylistDurationSec(session *HLSSession) float64 {
	if session == nil {
		return 0
	}

	if session.StartSec <= 0 {
		return session.DurationSec
	}
	remaining := session.DurationSec - session.StartSec
	if remaining > 0 {
		return remaining
	}
	return 0
}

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
	RoomWindow      int64
	RoomWholeFilm   int64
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
	if query.RoomWindow > 0 {
		params.Set(hlsRoomWindowQueryParam, strconv.FormatInt(query.RoomWindow, 10))
	}
	if query.RoomWholeFilm > 0 {
		params.Set(hlsRoomWholeFilmQueryParam, strconv.FormatInt(query.RoomWholeFilm, 10))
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
