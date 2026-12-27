package main

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

// The playlist rate must never exceed the real frame rate: HLSSegmentCount
// survives an underestimate but an overestimate re-advertises the phantom
// final segment.
func TestHLSPlaylistFrameRate(t *testing.T) {
	tests := []struct {
		name         string
		frameRate    float64
		avgFrameRate sql.NullString
		want         float64
	}{
		{name: "matching rates keep the nominal rate", frameRate: 24, avgFrameRate: sql.NullString{String: "24/1", Valid: true}, want: 24},
		{name: "inflated nominal rate yields the average", frameRate: 1000, avgFrameRate: sql.NullString{String: "24000/1001", Valid: true}, want: 24000.0 / 1001.0},
		{name: "inflated average rate yields the nominal", frameRate: 25, avgFrameRate: sql.NullString{String: "50/1", Valid: true}, want: 25},
		{name: "unset average keeps the nominal rate", frameRate: 23.976, avgFrameRate: sql.NullString{}, want: 23.976},
		{name: "unparseable average keeps the nominal rate", frameRate: 23.976, avgFrameRate: sql.NullString{String: "garbage", Valid: true}, want: 23.976},
		{name: "zero average keeps the nominal rate", frameRate: 23.976, avgFrameRate: sql.NullString{String: "0/0", Valid: true}, want: 23.976},
		{name: "unknown nominal rate uses the average", frameRate: 0, avgFrameRate: sql.NullString{String: "30/1", Valid: true}, want: 30},
		{name: "both unknown is unknown", frameRate: 0, avgFrameRate: sql.NullString{}, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := hlsPlaylistFrameRate(&database.VideoStream{FrameRate: tt.frameRate, AvgFrameRate: tt.avgFrameRate})
			if math.Abs(got-tt.want) > 1e-9 {
				t.Fatalf("hlsPlaylistFrameRate(rate=%v, avg=%q) = %v, want %v", tt.frameRate, tt.avgFrameRate.String, got, tt.want)
			}
		})
	}
}

// Two servers can share a transcode directory: a development one beside the
// real one, or one started twice by mistake.
func TestStartHLSSession_KeepsItsDirectoryFromEveryCleanupWhileItRuns(t *testing.T) {
	app := setupTestApp(t)
	app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture), hlsRunPlan(safeRemuxFixture)}}
	movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)
	start := func(startSec int) *HLSSession {
		session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, startSec, false)
		must.NoErr(t, err, "start a session")
		return session
	}
	live, dead := start(0), start(20)
	defer cleanupHLSSession(live)
	defer cleanupHLSSession(dead)

	// A process the server started while the locks were held, still running
	// after it died, as FFmpeg is on macOS.
	orphan := exec.Command("sleep", "60")
	err := orphan.Start()
	must.NoErr(t, err, "start the orphan")
	defer func() {
		_ = orphan.Process.Kill()
		_ = orphan.Wait()
	}()
	err = dead.dirLock.Close()
	must.NoErr(t, err, "the kernel closes a dead server's files")

	cleanupStaleHLSTempDirs(app.Logger, app.hlsTranscodeRoot())

	_, err = os.Stat(live.TempDir)
	must.NoErr(t, err, "the cleanup removed a live session's directory")
	requireNoFile(t, dead.TempDir)

	cleanupHLSSession(live)
	requireNoFile(t, live.TempDir)
	_, err = live.dirLock.Stat()
	if !errors.Is(err, os.ErrClosed) {
		t.Fatalf("lock after the session ended: %v, want it closed", err)
	}
}

// A join cleans "link/.." into another folder, so FFmpeg and the segment
// requests looked for the session beside the folder it was made in.
func TestStartHLSSession_PlaysFromATranscodeDirBehindALinkedParent(t *testing.T) {
	for _, tt := range []struct {
		name, workDir, transcodeDir string
	}{
		{"absolute", "", "link/../transcode"},
		{"relative to a linked working directory", "link", "../transcode"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			err := os.MkdirAll(filepath.Join(root, "disk", "igloo"), 0o755)
			must.NoErr(t, err)
			err = os.Symlink(filepath.Join(root, "disk", "igloo"), filepath.Join(root, "link"))
			must.NoErr(t, err)

			app := setupTestApp(t)
			settings := *app.CurrentSettings()
			settings.TranscodeDir = tt.transcodeDir
			if tt.workDir == "" {
				settings.TranscodeDir = root + "/" + tt.transcodeDir
			}
			// Also sets PWD, the spelling os.Getwd then reports.
			t.Chdir(filepath.Join(root, tt.workDir))
			app.SetSettings(&settings)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
			must.NoErr(t, err, "start a session")
			defer cleanupHLSSession(session)

			outDir := fake.Calls()[0].OutDir
			if outDir != session.TempDir || !filepath.IsAbs(outDir) {
				t.Fatalf("FFmpeg writes to %q and the server reads %q, want one absolute path", outDir, session.TempDir)
			}
			got, err := os.Stat(filepath.Dir(filepath.Join(outDir, helpers.HLS_INIT_FILENAME)))
			must.NoErr(t, err, "the folder of the joined file path")
			want, err := os.Stat(filepath.Join(root, "disk", "transcode", filepath.Base(outDir)))
			must.NoErr(t, err, "the session's folder in the configured one")
			if !os.SameFile(got, want) {
				t.Fatal("the session's files are read from another folder")
			}
		})
	}
}

func refuseHLSSessionDirLocks(t *testing.T, refusal error) {
	t.Helper()
	flockHLSSessionDir = func(int, int) error { return refusal }
	t.Cleanup(func() { flockHLSSessionDir = syscall.Flock })
}

// Another server's startup got to the new directory first and will remove it, or
// the kernel could not take the lock, and a later start would remove it.
func TestStartHLSSession_DoesNotPlayFromADirectoryItCouldNotLock(t *testing.T) {
	for _, refusal := range []error{syscall.EWOULDBLOCK, syscall.ENOMEM} {
		t.Run(refusal.Error(), func(t *testing.T) {
			refuseHLSSessionDirLocks(t, refusal)
			app := setupTestApp(t)
			fake := &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
			app.FFmpeg = fake
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
			if !errors.Is(err, refusal) {
				cleanupHLSSession(session)
				t.Fatalf("start a session: error = %v, want %v", err, refusal)
			}
			must.Eq(t, "RunHLS calls", len(fake.Calls()), 0)
			left, err := os.ReadDir(app.hlsTranscodeRoot())
			must.NoErr(t, err)
			must.Eq(t, "directories left behind", len(left), 0)
		})
	}
}

// Such a filesystem behaves as it did before there were locks. SMB on macOS
// answers EISDIR.
func TestStartHLSSession_PlaysOnAFilesystemWithoutLocksWhichStartupStillCleans(t *testing.T) {
	for _, refusal := range []error{syscall.ENOTSUP, syscall.EISDIR, syscall.EINVAL, syscall.EACCES} {
		t.Run(refusal.Error(), func(t *testing.T) {
			refuseHLSSessionDirLocks(t, refusal)
			app := setupTestApp(t)
			app.FFmpeg = &fakeFFmpeg{plans: []fakeFFmpegRunPlan{hlsRunPlan(safeRemuxFixture)}}
			movieID := insertTestHLSMovieFixture(t, app, "h264", 1080)

			session, err := createTestHLSSession(app, context.Background(), movieID, helpers.HLS_PROFILE_720P_3MBPS, testIntPtr(0), testPlaybackSessionID, 0, false)
			must.NoErr(t, err, "start a session")
			defer cleanupHLSSession(session)
			_, err = os.Stat(session.TempDir)
			must.NoErr(t, err, "session directory")

			cleanupStaleHLSTempDirs(app.Logger, app.hlsTranscodeRoot())

			requireNoFile(t, session.TempDir)
		})
	}
}

// Free space is advisory: an unreadable filesystem must not take playback down.
func TestCheckHLSTranscodeSpace_UnreadableFilesystemDoesNotBlockPlayback(t *testing.T) {
	app := setupTestApp(t)

	err := app.checkHLSTranscodeSpace(filepath.Join(t.TempDir(), "gone"))
	must.NoErr(t, err, "checkHLSTranscodeSpace returned error")
}
