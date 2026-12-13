package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/must"
)

func TestServeReadyHLSSegment_StalledPausedPlaylist(t *testing.T) {
	tests := []struct {
		name  string
		index int
		ready bool
	}{
		{"ready at resume mark", 19, true},
		{"cancel missing segment", 60, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			filename := hlsSegmentFilename(tt.index)
			if tt.ready {
				err := os.WriteFile(filepath.Join(dir, filename), []byte("segment"), 0o644)
				must.NoErr(t, err, "write segment")
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			signals := &recordedSignals{}
			throttle := newHLSThrottle(dir, nil)
			throttle.start(func(sig os.Signal) error {
				// Abandon the seek once the request has resumed FFmpeg.
				if !tt.ready && sig == syscall.SIGCONT {
					cancel()
				}
				return signals.send(sig)
			}, nil)
			writeLiveHLSPlaylist(t, dir, uniformSegments(50, 4)...)
			throttle.check()
			assertSignals(t, "paused", signals.got(), syscall.SIGSTOP)

			session := &HLSSession{TempDir: dir, throttle: throttle}
			req := httptest.NewRequest(http.MethodGet, "/"+filename, nil).WithContext(ctx)
			w := httptest.NewRecorder()
			checkWithStalledRead(t, throttle, func() {
				done := make(chan struct{})
				go func() {
					serveReadyHLSSegment(w, req, session, filename)
					close(done)
				}()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					cancel()
					t.Error("handler blocked on playlist read")
					return
				}
				if tt.ready {
					must.Status(t, w, http.StatusOK)
					must.Eq(t, "body", w.Body.String(), "segment")
					assertSignals(t, "at resume mark", signals.got(), syscall.SIGSTOP)
				} else {
					must.Eq(t, "abandoned response", w.Body.Len(), 0)
					assertSignals(t, "seek", signals.got(), syscall.SIGSTOP, syscall.SIGCONT)
				}
			})
		})
	}
}
