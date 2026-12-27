package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"igloo/cmd/internal/must"
)

func TestWriteHLSSessionError(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		wantStatus     int
		wantRetryAfter string
		wantBody       string
	}{
		{
			name:       "a missing movie is not found",
			err:        &hlsMediaNotFoundError{Media: movieRef(7)},
			wantStatus: http.StatusNotFound,
			wantBody:   "movie not found",
		},
		{
			name:       "a missing session is not found",
			err:        errHLSSessionNotFound,
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "a session that produced nothing is not found",
			err:        errHLSSessionEmpty,
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "a failed session is a server error",
			err:        fmt.Errorf("%w: ffmpeg died", errHLSSessionFailed),
			wantStatus: http.StatusInternalServerError,
			wantBody:   "failed to prepare HLS media",
		},
		{
			name:           "a full transcode pool is retryable",
			err:            &hlsTranscodeCapacityError{MaxActive: 2},
			wantStatus:     http.StatusServiceUnavailable,
			wantRetryAfter: "5",
		},
		{
			name:           "a user at their session cap is retryable",
			err:            &hlsPersonalSessionCapacityError{MaxActive: 3},
			wantStatus:     http.StatusServiceUnavailable,
			wantRetryAfter: "5",
		},
		{
			name:           "a full transcode disk is retryable",
			err:            &hlsStorageCapacityError{FreeBytes: 1024, RequiredBytes: 2 << 30},
			wantStatus:     http.StatusServiceUnavailable,
			wantRetryAfter: "5",
		},
		{
			// The session is healthy, so the client should come back sooner than
			// it would for a capacity refusal.
			name:           "a playlist that is not published yet retries sooner",
			err:            errHLSPlaylistNotReady,
			wantStatus:     http.StatusServiceUnavailable,
			wantRetryAfter: "1",
		},
		{
			name:       "an invalid audio selection is a bad request",
			err:        &hlsInvalidAudioSelectionError{Media: movieRef(7), PublicMessage: "audio_track is out of range"},
			wantStatus: http.StatusBadRequest,
			wantBody:   "audio_track is out of range",
		},
		{
			name:       "unusable stored metadata is unprocessable",
			err:        &hlsMediaMetadataError{Media: movieRef(7), Reason: "SQL detail"},
			wantStatus: http.StatusUnprocessableEntity,
			wantBody:   "stored media metadata is unusable",
		},
		{
			name:       "missing audio channel metadata is unprocessable",
			err:        &hlsAudioMetadataError{Media: movieRef(7), AudioTrack: 0},
			wantStatus: http.StatusUnprocessableEntity,
			wantBody:   "stored audio metadata is unusable for the requested profile",
		},
		{
			// Retrying cannot install an encoder, so this must not share the
			// retryable 503 contract.
			name:       "a missing audio encoder is a non-retryable server error",
			err:        &hlsAudioEncoderUnavailableError{Encoder: "eac3"},
			wantStatus: http.StatusInternalServerError,
			wantBody:   "requested audio codec is unavailable on this server",
		},
		{
			name:       "unexpected failures are sanitized server errors",
			err:        errors.New("open /private/movies/example.mkv: permission denied"),
			wantStatus: http.StatusInternalServerError,
			wantBody:   internalServerErrorMessage,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			writeHLSSessionError(recorder, tt.err)

			must.Eq(t, "status", recorder.Code, tt.wantStatus)
			if got := recorder.Header().Get("Retry-After"); got != tt.wantRetryAfter {
				t.Fatalf("Retry-After = %q, want %q", got, tt.wantRetryAfter)
			}
			wantBody := tt.wantBody
			if wantBody == "" {
				wantBody = tt.err.Error()
			}
			if !strings.Contains(recorder.Body.String(), wantBody) {
				t.Fatalf("body = %s, want it to carry %q", recorder.Body.String(), wantBody)
			}
			if strings.Contains(recorder.Body.String(), "/private/") {
				t.Fatalf("body leaked an internal path: %s", recorder.Body.String())
			}
		})
	}
}
