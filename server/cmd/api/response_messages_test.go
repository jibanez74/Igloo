package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"igloo/cmd/internal/must"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestServerErrorLogLevel(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantLevel string
	}{
		{name: "cancelled request", err: fmt.Errorf("read version: %w", context.Canceled), wantLevel: "DEBUG"},
		{name: "deadline exceeded", err: fmt.Errorf("read version: %w", context.DeadlineExceeded), wantLevel: "ERROR"},
		{name: "ordinary failure", err: errors.New("disk I/O error"), wantLevel: "ERROR"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			app := &Application{Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))}
			rec := httptest.NewRecorder()

			app.serverError(rec, tt.err, "failed to read session version", internalServerErrorMessage, "user_id", int64(7))

			line := strings.TrimSpace(logs.String())
			if strings.Count(line, "\n") != 0 {
				t.Fatalf("want one log line, got %q", line)
			}
			if !strings.Contains(line, "level="+tt.wantLevel) {
				t.Fatalf("want level %s, got %q", tt.wantLevel, line)
			}
			for _, want := range []string{`msg="failed to read session version"`, "user_id=7", "error="} {
				if !strings.Contains(line, want) {
					t.Fatalf("log line %q lacks %q", line, want)
				}
			}

			must.Status(t, rec, http.StatusInternalServerError)
			var body struct {
				Error   bool   `json:"error"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if !body.Error || body.Message != internalServerErrorMessage {
				t.Fatalf("body = %+v, want the client message only", body)
			}
		})
	}
}

func TestTooManyAttemptsRoundsRetryAfterUp(t *testing.T) {
	for _, tc := range []struct {
		wait time.Duration
		want string
	}{
		{4 * time.Minute, "240"},
		{4*time.Minute + time.Millisecond, "241"},
		{time.Millisecond, "1"},
		{0, "1"},
	} {
		w := httptest.NewRecorder()
		tooManyAttempts(w, tc.wait)

		if w.Code != http.StatusTooManyRequests {
			t.Fatalf("tooManyAttempts(%v) status = %d, want 429", tc.wait, w.Code)
		}
		if got := w.Header().Get("Retry-After"); got != tc.want {
			t.Fatalf("tooManyAttempts(%v) Retry-After = %q, want %q", tc.wait, got, tc.want)
		}
	}
}
