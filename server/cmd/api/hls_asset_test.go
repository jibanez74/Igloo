package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
)

func TestIsAllowedHLSFilename(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"init.mp4", true},
		{"segment_0.m4s", true},
		{"segment_999.m4s", true},
		{"segment_.m4s", false},
		{"segment_abc.m4s", false},
		{"other.mp4", false},
		{"../escape.m4s", false},
		{"bad_name.m4s", false},
		// temp_file writes segments under .tmp names before the rename; a
		// request must never be able to read one mid-write.
		{"segment_0.m4s.tmp", false},
		{"init.mp4.tmp", false},
		// Larger than int64 max: index must stay representable as int64.
		{"segment_18446744073709551615.m4s", false},
	}
	for _, tt := range tests {
		got := isAllowedHLSFilename(tt.name)
		if got != tt.ok {
			t.Errorf("isAllowedHLSFilename(%q) = %v, want %v", tt.name, got, tt.ok)
		}
	}
}

// seedReadyInitSegment writes the files that make init.mp4 count as complete
// for a bare test session: the init file itself and the segment_0 FFmpeg only
// opens after closing it.
func seedReadyInitSegment(t *testing.T, dir string) {
	t.Helper()
	err := writeReadyInitSegment(dir)
	must.NoErr(t, err)
}

// writeReadyInitSegment is seedReadyInitSegment for goroutines, which must not
// fail the test themselves.
func writeReadyInitSegment(dir string) error {
	for _, name := range []string{
		helpers.HLS_INIT_FILENAME,
		helpers.HLS_SEGMENT_FILENAME_PREFIX + "0" + helpers.HLS_SEGMENT_FILENAME_SUFFIX,
	} {
		err := os.WriteFile(filepath.Join(dir, name), []byte("bytes"), 0o644)
		if err != nil {
			return fmt.Errorf("seed %s: %w", name, err)
		}
	}
	return nil
}

func TestServeReadyHLSSegment(t *testing.T) {
	tempDir := t.TempDir()
	filename := helpers.HLS_SEGMENT_FILENAME_PREFIX + "0" + helpers.HLS_SEGMENT_FILENAME_SUFFIX
	payload := []byte("segment payload")
	err := os.WriteFile(filepath.Join(tempDir, filename), payload, 0o600)
	must.NoErr(t, err, "write segment")
	// A segment is judged by its own final name, so no successor file is
	// needed for it to serve.
	session := &HLSSession{TempDir: tempDir}

	t.Run("failed audio compensation blocks even completed segments", func(t *testing.T) {
		failed := &HLSSession{TempDir: tempDir, Exited: true, ExitErr: ffmpeg.ErrHLSAudioCompensation}
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, httptest.NewRequest(http.MethodGet, "/segment", nil), failed, filename)
		must.Status(t, w, http.StatusInternalServerError)
		if strings.Contains(w.Body.String(), failed.ExitErr.Error()) {
			t.Fatal("internal audio error exposed")
		}
	})

	t.Run("serves completed segment with shared headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, filename)

		must.Status(t, w, http.StatusOK)
		if got := w.Header().Get("Content-Type"); got != mp4ContentType {
			t.Fatalf("Content-Type = %q, want %q", got, mp4ContentType)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		if w.Body.String() != "segment payload" {
			t.Fatalf("body = %q, want segment payload", w.Body.String())
		}
	})

	t.Run("serves a requested byte range", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		req.Header.Set("Range", "bytes=0-6")
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, filename)

		must.Status(t, w, http.StatusPartialContent)
		if got := w.Header().Get("Accept-Ranges"); got != "bytes" {
			t.Fatalf("Accept-Ranges = %q, want bytes", got)
		}
		wantContentRange := fmt.Sprintf("bytes 0-6/%d", len(payload))
		if got := w.Header().Get("Content-Range"); got != wantContentRange {
			t.Fatalf("Content-Range = %q, want %q", got, wantContentRange)
		}
		if w.Body.String() != "segment" {
			t.Fatalf("body = %q, want segment", w.Body.String())
		}
	})

	t.Run("rejects an unsatisfiable byte range", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(payload)))
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, filename)

		must.Status(t, w, http.StatusRequestedRangeNotSatisfiable)
		wantContentRange := fmt.Sprintf("bytes */%d", len(payload))
		if got := w.Header().Get("Content-Range"); got != wantContentRange {
			t.Fatalf("Content-Range = %q, want %q", got, wantContentRange)
		}
	})

	t.Run("an open descriptor survives concurrent session cleanup", func(t *testing.T) {
		tempDir := t.TempDir()
		filename := helpers.HLS_SEGMENT_FILENAME_PREFIX + "0" + helpers.HLS_SEGMENT_FILENAME_SUFFIX
		path := filepath.Join(tempDir, filename)
		payload := []byte("pinned segment")
		if err := os.WriteFile(path, payload, 0o600); err != nil {
			t.Fatalf("write segment: %v", err)
		}

		file, err := os.Open(path)
		must.NoErr(t, err, "open segment")
		info, err := file.Stat()
		if err != nil {
			_ = file.Close()
			t.Fatalf("stat segment: %v", err)
		}

		cleanupHLSSession(&HLSSession{TempDir: tempDir})
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			_ = file.Close()
			t.Fatalf("segment still exists after cleanup: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()
		serveOpenedHLSAsset(w, req, filename, file, info)
		if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), payload) {
			t.Fatalf("pinned response = %d %q, want 200 %q", w.Code, w.Body.Bytes(), payload)
		}
	})

	t.Run("reports exited transcode before waiting", func(t *testing.T) {
		session := &HLSSession{TempDir: t.TempDir(), Exited: true, ExitErr: fmt.Errorf("ffmpeg failed")}
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, helpers.HLS_SEGMENT_FILENAME_PREFIX+"0"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)

		must.Status(t, w, http.StatusInternalServerError)
		if !strings.Contains(w.Body.String(), "transcoding stopped") {
			t.Fatalf("body = %q, want transcode failure", w.Body.String())
		}
		if got := w.Header().Get(hlsSegmentStatusHeader); got != "" {
			t.Fatalf("%s = %q on a failed exit, want unset", hlsSegmentStatusHeader, got)
		}
	})

	// A clean exit wrote every segment it ever will. The synthesized transcode
	// playlist can still list one or two past that when the source's audio
	// outlasts its video, and the client must be able to tell that 404 from
	// the session-lost one, which it rebases on.
	t.Run("marks a segment past a clean exit as past the end", func(t *testing.T) {
		session := &HLSSession{TempDir: t.TempDir(), Exited: true}
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()
		serveReadyHLSSegment(w, req, session, helpers.HLS_SEGMENT_FILENAME_PREFIX+"10"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)

		must.Status(t, w, http.StatusNotFound)
		if got := w.Header().Get(hlsSegmentStatusHeader); got != hlsSegmentStatusPastEnd {
			t.Fatalf("%s = %q, want %q", hlsSegmentStatusHeader, got, hlsSegmentStatusPastEnd)
		}
	})

	// A stop kills FFmpeg (so ExitErr is set) and removes the temp directory.
	// Clients rebase on a plain 404 but treat a 500 on init.mp4 as terminal,
	// and a past-end 404 as the end of the film.
	t.Run("answers a stopped session's missing segment as a lost session", func(t *testing.T) {
		for _, exitErr := range []error{fmt.Errorf("signal: killed"), nil} {
			session := &HLSSession{TempDir: t.TempDir(), Exited: true, ExitErr: exitErr, ExpectedStop: true}
			req := httptest.NewRequest(http.MethodGet, "/segment", nil)
			w := httptest.NewRecorder()
			serveReadyHLSSegment(w, req, session, helpers.HLS_SEGMENT_FILENAME_PREFIX+"3"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)

			if w.Code != http.StatusNotFound {
				t.Fatalf("exit error %v: status = %d, want 404: %s", exitErr, w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), hlsSessionNotFoundMessage) {
				t.Fatalf("exit error %v: body = %q, want the session-not-found message", exitErr, w.Body.String())
			}
			if got := w.Header().Get(hlsSegmentStatusHeader); got != "" {
				t.Fatalf("exit error %v: %s = %q on a stopped session, want unset", exitErr, hlsSegmentStatusHeader, got)
			}
		}
	})

	t.Run("a segment request waiting when the session is stopped gets a 404", func(t *testing.T) {
		session := &HLSSession{TempDir: t.TempDir()}
		req := httptest.NewRequest(http.MethodGet, "/segment", nil)
		w := httptest.NewRecorder()

		done := make(chan struct{})
		go func() {
			defer close(done)
			serveReadyHLSSegment(w, req, session, helpers.HLS_SEGMENT_FILENAME_PREFIX+"40"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)
		}()

		// What a stop does: mark it, kill FFmpeg (onExit records the kill),
		// remove the temp directory.
		time.Sleep(3 * hlsSegmentPoll)
		cleanupHLSSession(session)
		session.ExitMu.Lock()
		session.Exited = true
		session.ExitErr = fmt.Errorf("signal: killed")
		session.ExitMu.Unlock()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("segment request kept waiting on a stopped session")
		}

		must.Status(t, w, http.StatusNotFound)
	})

	// The init segment is gated on segment_0 existing, so a session that died
	// between writing the two used to satisfy neither the ready check nor the
	// exit check: the request polled for the full hlsSegmentWait and answered
	// 503, even though init.mp4 was on disk and could never change again.
	t.Run("serves a final init segment when FFmpeg died before segment_0", func(t *testing.T) {
		tempDir := t.TempDir()
		payload := []byte("init-bytes")
		writeErr := os.WriteFile(filepath.Join(tempDir, helpers.HLS_INIT_FILENAME), payload, 0o644)
		must.NoErr(t, writeErr, "failed to write init segment")

		session := &HLSSession{TempDir: tempDir, Exited: true, ExitErr: fmt.Errorf("ffmpeg failed")}
		req := httptest.NewRequest(http.MethodGet, "/init", nil)
		w := httptest.NewRecorder()

		done := make(chan struct{})
		go func() {
			defer close(done)
			serveReadyHLSSegment(w, req, session, helpers.HLS_INIT_FILENAME)
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("init request waited on a segment a dead session will never write")
		}

		must.Status(t, w, http.StatusOK)
		if w.Body.String() != string(payload) {
			t.Fatalf("body = %q, want %q", w.Body.String(), payload)
		}
	})

	// A seek abandons the in-flight segment request. Without honouring
	// cancellation the goroutine keeps polling for hlsSegmentWait, so scrubbing
	// accumulates them.
	t.Run("returns as soon as the client goes away", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		req := httptest.NewRequest(http.MethodGet, "/segment", nil).WithContext(ctx)
		w := httptest.NewRecorder()

		done := make(chan struct{})
		go func() {
			defer close(done)
			serveReadyHLSSegment(w, req, &HLSSession{TempDir: t.TempDir()}, helpers.HLS_SEGMENT_FILENAME_PREFIX+"0"+helpers.HLS_SEGMENT_FILENAME_SUFFIX)
		}()

		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("segment request kept polling after the client went away")
		}

		if w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Fatalf("abandoned request wrote status %d and %d bytes, want nothing", w.Code, w.Body.Len())
		}
	})
}

func TestSegmentReadyTempFile(t *testing.T) {
	t.Run("a segment is ready by its own final name", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}

		if segmentReady(session, hlsSegmentFilename(0)) {
			t.Error("missing segment must not be ready")
		}

		err := os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		if !segmentReady(session, hlsSegmentFilename(0)) {
			t.Error("a renamed segment is complete and must be ready without a successor")
		}
	})

	t.Run("an empty segment file is not ready", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)), nil, 0o644)
		must.NoErr(t, err)

		if segmentReady(&HLSSession{TempDir: dir}, hlsSegmentFilename(0)) {
			t.Error("zero-byte segment must not be ready")
		}
	})

	t.Run("init is not ready on existence alone", func(t *testing.T) {
		dir := t.TempDir()
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		// The hls muxer opens init.mp4 under its final name directly, so
		// existence does not prove it was closed.
		if segmentReady(&HLSSession{TempDir: dir}, helpers.HLS_INIT_FILENAME) {
			t.Error("init must not be ready without evidence FFmpeg moved past it")
		}
	})

	t.Run("init is ready once segment_0's temp file appears", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		// The muxer opens segment_0's .tmp only after closing init.mp4, so
		// even an empty .tmp is proof init is final.
		err = os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)+hlsTempFileSuffix), nil, 0o644)
		must.NoErr(t, err)

		if !segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("init must be ready once segment_0.m4s.tmp exists")
		}
	})

	t.Run("init is ready once segment_0's final name appears", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte{0x01}, 0o644)
		must.NoErr(t, err)
		err = os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		if !segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("init must be ready once segment_0.m4s exists")
		}
	})

	t.Run("an empty init file is never ready", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}
		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), nil, 0o644)
		must.NoErr(t, err)
		err = os.WriteFile(filepath.Join(dir, hlsSegmentFilename(0)), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		if segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("zero-byte init must not be ready even with segment_0 present")
		}
	})

	t.Run("a dead session's init is final", func(t *testing.T) {
		dir := t.TempDir()
		session := &HLSSession{TempDir: dir}
		session.Exited = true

		if segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("a missing init must not be ready even after exit")
		}

		err := os.WriteFile(filepath.Join(dir, helpers.HLS_INIT_FILENAME), []byte{0x01}, 0o644)
		must.NoErr(t, err)

		if !segmentReady(session, helpers.HLS_INIT_FILENAME) {
			t.Error("a dead session that wrote init but never opened segment_0 leaves init final")
		}
	})
}

func TestLogFirstHLSSegmentServed(t *testing.T) {
	var buf bytes.Buffer
	session := &HLSSession{
		TempDir:          "/transcode/igloo-hls-abc",
		Media:            movieRef(7),
		FileID:           7,
		Logger:           slog.New(slog.NewTextHandler(&buf, nil)),
		StartedAt:        time.Now(),
		EffectiveProfile: helpers.HLS_PROFILE_720P_3MBPS,
	}

	logFirstHLSSegmentServed(session, "init.mp4", time.Now())
	logFirstHLSSegmentServed(session, "segment_0.m4s", time.Now())

	if got := strings.Count(buf.String(), "hls first segment served"); got != 1 {
		t.Fatalf("first-serve log emitted %d times, want exactly once:\n%s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "filename=init.mp4") {
		t.Fatalf("log should name the first served file:\n%s", buf.String())
	}

	// Bare sessions, as tests build them, must neither log nor panic.
	logFirstHLSSegmentServed(&HLSSession{TempDir: "x"}, "init.mp4", time.Now())
	logFirstHLSSegmentServed(&HLSSession{TempDir: "x", Logger: session.Logger}, "init.mp4", time.Now())
	if strings.Count(buf.String(), "hls first segment served") != 1 {
		t.Fatalf("bare sessions must not log:\n%s", buf.String())
	}
}
