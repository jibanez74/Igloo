package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
)

func serveReadyHLSSegment(w http.ResponseWriter, r *http.Request, session *HLSSession, filename string) {
	session.throttle.noteSegmentRequest(filename)

	filePath := filepath.Join(session.TempDir, filename)
	requestStart := time.Now()

	ticker := time.NewTicker(hlsSegmentPoll)
	defer ticker.Stop()

	deadline := time.Now().Add(hlsSegmentWait)
	for time.Now().Before(deadline) {
		_, failure := session.exitStatus()
		if errors.Is(failure, ffmpeg.ErrHLSAudioCompensation) {
			helpers.ErrorJSON(w, errors.New("transcoding stopped"), http.StatusInternalServerError)
			return
		}
		if segmentReady(session, filename) {
			file, openErr := os.Open(filePath)
			if openErr != nil {
				// A stop can remove the temp dir between the ready check and
				// the open.
				if session.stopped() {
					helpers.ErrorJSON(w, errors.New(hlsSessionNotFoundMessage), http.StatusNotFound)
					return
				}
				logHLSAssetServeError(session, filename, filePath, "open", openErr)
				helpers.ErrorJSON(w, errors.New(internalServerErrorMessage), http.StatusInternalServerError)
				return
			}

			info, statErr := file.Stat()
			if statErr != nil {
				_ = file.Close()
				logHLSAssetServeError(session, filename, filePath, "stat", statErr)
				helpers.ErrorJSON(w, errors.New(internalServerErrorMessage), http.StatusInternalServerError)
				return
			}

			logFirstHLSSegmentServed(session, filename, requestStart)
			serveOpenedHLSAsset(w, r, filename, file, info)
			return
		}

		exited, exitErr := session.exitStatus()
		if exited && !fileReady(filePath) {
			// Read after the missing file: the stop is marked before the temp
			// directory goes, so a file the stop removed is never reported as
			// an FFmpeg failure or end of media, neither of which clients
			// rebase on.
			stopped := session.stopped()
			if stopped {
				helpers.ErrorJSON(w, errors.New(hlsSessionNotFoundMessage), http.StatusNotFound)
			} else if exitErr != nil {
				helpers.ErrorJSON(w, errors.New("transcoding stopped"), http.StatusInternalServerError)
			} else {
				// A clean exit wrote every segment it ever will, so a missing
				// file is past the end. The synthesized playlist can list one
				// or two more than FFmpeg produces when audio outlasts video;
				// the client needs "end of stream", not the session-lost 404.
				w.Header().Set(hlsSegmentStatusHeader, hlsSegmentStatusPastEnd)
				helpers.ErrorJSON(w, errors.New("segment does not exist"), http.StatusNotFound)
			}
			return
		}

		select {
		case <-r.Context().Done():
			// The player abandoned the request (usually a seek); return so
			// scrubbing leaves no goroutines polling.
			return
		case <-ticker.C:
		}
	}

	w.Header().Set("Retry-After", strconv.Itoa(hlsPlaylistRetryAfterSec))
	helpers.ErrorJSON(w, errors.New("segment not ready"), http.StatusServiceUnavailable)
}

// Cleanup may unlink the temp directory concurrently; an open descriptor stays
// readable and preserves range and sendfile behavior.
func serveOpenedHLSAsset(w http.ResponseWriter, r *http.Request, filename string, file *os.File, info os.FileInfo) {
	defer file.Close()

	w.Header().Set("Content-Type", mp4ContentType)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filename, info.ModTime(), file)
}

func logHLSAssetServeError(session *HLSSession, filename string, path string, operation string, err error) {
	if session == nil || session.Logger == nil {
		return
	}
	session.Logger.Error("failed to serve ready hls asset",
		"media", session.Media.String(),
		"filename", filename,
		"path", path,
		"operation", operation,
		"error", err,
	)
}

// ttfs_ms is from session start, request_wait_ms only this request's poll, so a
// slow encoder and a late client are distinguishable. Bare test sessions are
// skipped.
func logFirstHLSSegmentServed(session *HLSSession, filename string, requestStart time.Time) {
	if session.Logger == nil || session.StartedAt.IsZero() {
		return
	}

	session.FirstServeOnce.Do(func() {
		session.Logger.Info("hls first segment served",
			"session_dir", filepath.Base(session.TempDir),
			"media", session.Media.String(),
			"filename", filename,
			"ttfs_ms", time.Since(session.StartedAt).Milliseconds(),
			"request_wait_ms", time.Since(requestStart).Milliseconds(),
			"copy_video", session.CopyVideo,
			"effective_profile", session.EffectiveProfile,
		)
	})
}

// With -hls_flags temp_file, segments are written to .tmp and renamed on close,
// so an existing non-empty final name is complete. init.mp4 is the one file the
// muxer opens under its final name (verified by strace), so it is gated on
// either segment_0 name existing: the muxer opens segment_0's .tmp only after
// closing init.
func segmentReady(session *HLSSession, filename string) bool {
	dir := session.TempDir

	if filename == helpers.HLS_INIT_FILENAME {
		if !fileReady(filepath.Join(dir, filename)) {
			return false
		}
		segmentZero := filepath.Join(dir, hlsSegmentFilename(0))
		if fileExists(segmentZero) || fileExists(segmentZero+hlsTempFileSuffix) {
			return true
		}
		// A session that died right after init.mp4 never opens segment_0, but
		// nothing can be appended to a dead session's output.
		exited, _ := session.exitStatus()
		return exited
	}
	return fileReady(filepath.Join(dir, filename))
}

func fileReady(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Size() > 0
}

// Presence at any size: the segment_0 evidence must count a .tmp the muxer
// opened but has not written, which fileReady's size check misses.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func isAllowedHLSFilename(name string) bool {
	if name == helpers.HLS_INIT_FILENAME {
		return true
	}

	_, isSegment := hlsSegmentIndex(name)
	return isSegment
}
