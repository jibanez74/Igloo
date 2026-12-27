//go:build externalbin

package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/mediabin"
	"igloo/cmd/internal/must"
)

// The whole server, started as main starts it and stopped by a signal in the
// middle of a transcode, leaves no process and no temporary file behind.
func TestShutdown_LeavesNothingBehindARealTranscode(t *testing.T) {
	binary, err := mediabin.ResolveExternal("ffmpeg", "IGLOO_FFMPEG_PATH")
	must.NoErr(t, err)
	dir := t.TempDir()
	clip, film := filepath.Join(dir, "clip.mp4"), filepath.Join(dir, "film.mp4")
	for _, args := range [][]string{
		{"-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=24:duration=5", "-f", "lavfi", "-i", "sine=duration=5",
			"-c:v", "libx264", "-preset", "ultrafast", "-c:a", "aac", "-ac", "2", clip},
		{"-stream_loop", "60", "-i", clip, "-c", "copy", film}, // long enough to be under way at the signal
	} {
		output, err := exec.Command(binary, append([]string{"-v", "error"}, args...)...).CombinedOutput()
		must.NoErr(t, err, "make the film", string(output))
	}
	clearRuntimeConfigEnv(t)
	transcodeDir, dbPath := filepath.Join(dir, "transcode"), filepath.Join(dir, "igloo.db")
	for key, value := range map[string]string{
		"DB_PATH": dbPath, "STATIC_DIR": filepath.Join(dir, "static"), "LOGS_DIR": filepath.Join(dir, "logs"),
		"TRANSCODE_DIR": transcodeDir, "DEFAULT_ADMIN_PASSWORD": "password", envHardwareAccelerationDevice: "cpu",
	} {
		t.Setenv(key, value)
	}
	app, err := InitApp()
	must.NoErr(t, err, "InitApp")
	movieID := insertTestHLSMovieFixtureAt(t, app, "h264", 720, film, "mp4")
	cookie := newAuthSessionCookie(t, app, createTestUser(t, app, "Viewer", "viewer@example.com", false).ID)
	server := serveTestApp(t, app, app.Router)

	url := fmt.Sprintf("http://%s/api/movies/%d/hls/%s/playlist.m3u8?audio_track=0&playback_session=%s&start=0", server.addr, movieID, helpers.HLS_PROFILE_720P_3MBPS, testPlaybackSessionID)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	must.NoErr(t, err)
	request.AddCookie(cookie)
	response, err := http.DefaultClient.Do(request)
	must.NoErr(t, err, "start the transcode")
	body, err := io.ReadAll(response.Body)
	must.NoErr(t, err, "read the manifest")
	must.NoErr(t, response.Body.Close())
	if response.StatusCode != http.StatusOK {
		t.Fatalf("manifest answered %d: %s", response.StatusCode, body)
	}
	outputs, err := filepath.Glob(filepath.Join(transcodeDir, hlsSessionDirPrefix+"*"))
	must.NoErr(t, err)
	must.Eq(t, "session directories while playing", len(outputs), 1)
	var session *HLSSession
	for _, item := range app.HLS.sessions.Items() {
		session = item.Object.(*HLSSession)
	}
	exited, _ := session.exitStatus()
	must.Eq(t, "FFmpeg exited before the signal", exited, false)

	elapsed := server.stop(t)

	if elapsed > 3*time.Second {
		t.Fatalf("shutdown took %s during a transcode", elapsed)
	}
	err = syscall.Kill(session.Cmd.Process.Pid, 0)
	must.Eq(t, "FFmpeg is gone", err, error(syscall.ESRCH))
	entries, err := os.ReadDir(transcodeDir)
	must.NoErr(t, err)
	for _, entry := range entries {
		contents, err := os.ReadDir(filepath.Join(transcodeDir, entry.Name()))
		must.NoErr(t, err)
		if len(contents) != 0 {
			t.Fatalf("%s was left in the transcode directory", entry.Name())
		}
	}
	// SQLite deletes its log when the last connection closes properly.
	_, err = os.Stat(dbPath + "-wal")
	must.Eq(t, "write-ahead log removed", os.IsNotExist(err), true)
}
