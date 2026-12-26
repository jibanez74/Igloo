package main

import (
	"encoding/json"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestProxyYouTubeThumbnail_HTTPSuccessStreamsImage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dQw4w9WgXcQ/hqdefault.jpg" {
			// The handler runs on the server's goroutine, where t.Fatalf
			// cannot stop the test.
			t.Errorf("upstream path = %q, want /dQw4w9WgXcQ/hqdefault.jpg", r.URL.Path)
			http.NotFound(w, r)
			return
		}

		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte{1, 2, 3, 4})
	}))
	defer upstream.Close()

	app := setupTestApp(t)
	app.YouTubeThumbBaseURL = upstream.URL
	app.YouTubeThumbHTTPClient = upstream.Client()

	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	router := authenticatedRouter(t, app, viewer.ID)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/youtube/thumbnails/dQw4w9WgXcQ", nil)
	router.ServeHTTP(w, req)

	must.Status(t, w, http.StatusOK)
	if got := w.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("content type = %q, want image/jpeg", got)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=86400" {
		t.Fatalf("cache control = %q, want upstream cache header", got)
	}
	if got := w.Body.Bytes(); string(got) != string([]byte{1, 2, 3, 4}) {
		t.Fatalf("body = %#v, want image bytes", got)
	}
}

func TestProxyYouTubeThumbnail_HTTPRejectsInvalidKey(t *testing.T) {
	app := setupTestApp(t)

	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	router := authenticatedRouter(t, app, viewer.ID)

	// The key rules themselves are TestIsSafeYouTubeVideoKey's; this proves
	// the route answers a rejected key with the JSON error envelope.
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/youtube/thumbnails/bad$key", nil))

	must.Status(t, w, http.StatusBadRequest)
	var resp helpers.JSONResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode invalid response: %v", err)
	}
	if !resp.Error {
		t.Fatalf("response = %+v, want error", resp)
	}
}

func TestProxyYouTubeThumbnail_HTTPKeepsAMissingImageAsNotFound(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	app := setupTestApp(t)
	app.YouTubeThumbBaseURL = upstream.URL
	app.YouTubeThumbHTTPClient = upstream.Client()

	w := httptest.NewRecorder()
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	authenticatedRouter(t, app, viewer.ID).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/youtube/thumbnails/dQw4w9WgXcQ", nil))

	must.Status(t, w, http.StatusNotFound)
	if got := w.Header().Get("Cache-Control"); got != "private, max-age=86400" {
		t.Fatalf("cache control = %q, want a day", got)
	}
}

func TestProxyYouTubeThumbnail_HTTPReturnsErrorForUpstreamFailures(t *testing.T) {
	t.Run("non-200", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "missing", http.StatusInternalServerError)
		}))
		defer upstream.Close()

		app := setupTestApp(t)
		app.YouTubeThumbBaseURL = upstream.URL
		app.YouTubeThumbHTTPClient = upstream.Client()

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/youtube/thumbnails/dQw4w9WgXcQ", nil)
		viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
		router := authenticatedRouter(t, app, viewer.ID)
		router.ServeHTTP(w, req)

		must.Status(t, w, http.StatusBadGateway)
	})

	t.Run("fetch error", func(t *testing.T) {
		app := setupTestApp(t)
		app.YouTubeThumbBaseURL = "https://i.ytimg.com/vi"
		app.YouTubeThumbHTTPClient = &http.Client{Transport: failingRoundTripper{}}

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/youtube/thumbnails/dQw4w9WgXcQ", nil)
		viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
		router := authenticatedRouter(t, app, viewer.ID)
		router.ServeHTTP(w, req)

		must.Status(t, w, http.StatusBadGateway)

		var resp helpers.JSONResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode fetch error response: %v", err)
		}
		if !resp.Error {
			t.Fatalf("response = %+v, want error", resp)
		}
	})
}

func TestIsSafeYouTubeVideoKey(t *testing.T) {
	valid := []string{"dQw4w9WgXcQ", "a", "abc_DEF-123"}
	for _, key := range valid {
		if !isSafeYouTubeVideoKey(key) {
			t.Fatalf("isSafeYouTubeVideoKey(%q) = false, want true", key)
		}
	}

	invalid := []string{
		"",
		"bad key",
		"bad/key",
		"bad.key",
		"bad$key",
		"..",
		strings.Repeat("a", youtubeVideoKeyMaxLength+1),
	}
	for _, key := range invalid {
		if isSafeYouTubeVideoKey(key) {
			t.Fatalf("isSafeYouTubeVideoKey(%q) = true, want false", key)
		}
	}
}

// The thumbnail has one format, so its cached copy must not depend on Accept.
func TestProxyYouTubeThumbnail_DoesNotNegotiateTheFormat(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if accept := r.Header.Get("Accept"); accept != "" {
			t.Errorf("upstream Accept = %q, want none", accept)
		}
	}))
	defer upstream.Close()

	app := setupTestApp(t)
	app.YouTubeThumbBaseURL = upstream.URL
	app.YouTubeThumbHTTPClient = upstream.Client()
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/youtube/thumbnails/video", nil)
	req.Header.Set("Accept", "image/webp,*/*")
	authenticatedRouter(t, app, viewer.ID).ServeHTTP(w, req)

	must.Status(t, w, http.StatusOK)
	if vary := w.Header().Values("Vary"); slices.Contains(vary, "Accept") {
		t.Errorf("Vary = %q, want no Accept", vary)
	}
}
