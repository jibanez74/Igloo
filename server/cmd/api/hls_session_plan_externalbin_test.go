//go:build externalbin

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/mediabin"
	"igloo/cmd/internal/must"
)

// A seek to 4 lands on PTS/DTS 4/3.75. The next keyframe is displayed at
// 8 but decoded at 4.25, before the first audio packet at 5.994.
func TestHLSDolbyVFRResumeAfterSafeVerdict(t *testing.T) {
	binary, err := mediabin.ResolveExternal("ffmpeg", "IGLOO_FFMPEG_PATH")
	must.NoErr(t, err)
	source := filepath.Join(t.TempDir(), "vfr.mp4")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=8:duration=42",
		"-itsoffset", "6", "-f", "lavfi", "-i", "sine=duration=39:sample_rate=48000", "-c:a", "ac3",
		"-c:v", "libx264", "-preset", "ultrafast", "-bf", "2", "-g", "32", "-sc_threshold", "0", "-force_key_frames", "4,4.5",
		"-bsf:v", `setts=pts=PTS+gte(PTS\,36)*28:dts=DTS+gte(DTS\,36)*28`, source).CombinedOutput()
	if err != nil {
		t.Fatalf("VFR fixture: %v: %s", err, out)
	}
	app := setupTestApp(t)
	defer app.HLS.shutdown()
	app.FFmpeg, err = ffmpeg.New()
	must.NoErr(t, err)
	movieID := insertTestHLSMovieFixtureAt(t, app, "h264", 90, source, "mp4")
	setTestHLSAudioStream(t, app, movieID, "ac3", nil, 1, "mono")
	handler := authenticatedRouter(t, app, 42)
	for _, start := range []int{24, 4} {
		path := fmt.Sprintf("/api/movies/%d/hls/remux/playlist.m3u8?audio_track=0&audio_codec=eac3&audio_channels=2&playback_session=%s&start=%d", movieID, testPlaybackSessionID, start)
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
		resp := serveOpenAPIExchange(t, handler, "hlsManifest", req, http.StatusOK)
		must.Eq(t, "effective profile", resp.Header().Get("X-Igloo-Effective-Profile"), helpers.HLS_PROFILE_REMUX)
		if start == 4 {
			must.Eq(t, "actual landing", resp.Header().Get(hlsActualStartHeader), "4.000")
		}
		verdict, err := app.Queries.GetRemuxSafetyVerdict(ctx, database.GetRemuxSafetyVerdictParams{MovieID: movieID, StreamIndex: 0})
		must.NoErr(t, err)
		must.Eq(t, "video verdict", verdict.Safe, true)
	}
}
