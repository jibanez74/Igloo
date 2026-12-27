package spotify

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// mockTransport intercepts HTTP calls and routes them to an in-process handler,
// allowing tests to run without a real Spotify API connection.
type mockTransport struct {
	handler http.Handler
}

func (m *mockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rr := httptest.NewRecorder()
	m.handler.ServeHTTP(rr, req)
	return rr.Result(), nil
}

// newMockClient starts with a valid token, so handler sees only API requests.
func newMockClient(handler http.Handler) *Client {
	return &Client{
		httpClient: &http.Client{Transport: &mockTransport{handler: handler}},
		tokens:     &tokenSource{turn: make(chan struct{}, 1), accessToken: "test-token", expiry: time.Now().Add(time.Hour)},
	}
}

func writeJSON(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	b, _ := json.Marshal(v)
	w.Write(b)
}

func writeSpotifyAPIError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, _ := json.Marshal(map[string]interface{}{
		"error": map[string]interface{}{
			"status":  status,
			"message": message,
		},
	})
	w.Write(b)
}

func writeSpotifyTokenResponse(w http.ResponseWriter, accessToken string) {
	w.Header().Set("Content-Type", "application/json")
	b, _ := json.Marshal(map[string]interface{}{
		"access_token": accessToken,
		"token_type":   "Bearer",
		"expires_in":   3600,
	})
	w.Write(b)
}

// assertMatchReason fails unless err is a MatchError carrying reason; the
// music scanner branches on these values, so tests pin them explicitly.
func assertMatchReason(t *testing.T, err error, reason string) *MatchError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a %s match error, got nil", reason)
	}
	matchErr, ok := errors.AsType[*MatchError](err)
	if !ok {
		t.Fatalf("expected MatchError, got %T: %v", err, err)
	}
	if matchErr.Info.Reason != reason {
		t.Fatalf("reason = %q, want %q (%v)", matchErr.Info.Reason, reason, err)
	}
	return matchErr
}

// artistItemJSON keeps the popularity, follower and genre fields Spotify
// sends to some apps, so the decoder is seen to ignore them.
func artistItemJSON(id, name string) map[string]interface{} {
	return map[string]interface{}{
		"id":            id,
		"name":          name,
		"type":          "artist",
		"popularity":    82,
		"followers":     map[string]interface{}{"total": 5000000, "href": nil},
		"genres":        []string{"pop"},
		"images":        []map[string]interface{}{{"url": "https://example.com/artist.jpg", "height": 640, "width": 640}},
		"external_urls": map[string]interface{}{},
		"href":          "",
		"uri":           "",
	}
}

func artistSearchItemsJSON(items ...map[string]interface{}) interface{} {
	return map[string]interface{}{
		"artists": map[string]interface{}{
			"items": items,
			"total": len(items),
			"limit": len(items),
		},
	}
}

func artistSearchJSON(id, name string) interface{} {
	return artistSearchItemsJSON(artistItemJSON(id, name))
}

func albumItemJSON(id, name string) map[string]interface{} {
	return map[string]interface{}{
		"id":                     id,
		"name":                   name,
		"type":                   "album",
		"album_type":             "album",
		"release_date":           "2023-01-01",
		"release_date_precision": "day",
		"total_tracks":           12,
		"images":                 []interface{}{},
		"artists":                []interface{}{},
		"external_urls":          map[string]interface{}{},
		"href":                   "",
		"uri":                    "",
		"available_markets":      []interface{}{},
	}
}

func albumSearchItemsJSON(items ...map[string]interface{}) interface{} {
	return map[string]interface{}{
		"albums": map[string]interface{}{
			"items": items,
			"total": len(items),
			"limit": len(items),
		},
	}
}

func albumSearchJSON(id, name string) interface{} {
	return albumSearchItemsJSON(albumItemJSON(id, name))
}

func emptyAlbumSearchJSON() interface{} {
	return albumSearchItemsJSON()
}

func trackItemJSON(id, name string, disc, number, durationMs int, explicit bool) map[string]interface{} {
	return map[string]interface{}{
		"id":            id,
		"name":          name,
		"type":          "track",
		"disc_number":   disc,
		"track_number":  number,
		"duration_ms":   durationMs,
		"explicit":      explicit,
		"artists":       []interface{}{},
		"external_urls": map[string]interface{}{},
		"href":          "",
		"uri":           "",
	}
}

// albumTracksPageJSON is one page of an album's track list; total may exceed
// the items given, which tells the client to request the next page.
func albumTracksPageJSON(total int, items ...map[string]interface{}) map[string]interface{} {
	if items == nil {
		items = []map[string]interface{}{}
	}
	return map[string]interface{}{
		"items":    items,
		"total":    total,
		"limit":    spotifyAlbumTracksPageLimit,
		"offset":   0,
		"next":     nil,
		"previous": nil,
	}
}

// fullAlbumJSON is an album details payload with an empty track list; tests
// that need tracks replace its "tracks" page.
func fullAlbumJSON(id, name string) map[string]interface{} {
	return map[string]interface{}{
		"id":                     id,
		"name":                   name,
		"type":                   "album",
		"album_type":             "album",
		"release_date":           "2023-01-01",
		"release_date_precision": "day",
		"total_tracks":           12,
		"popularity":             75,
		"genres":                 []string{"pop"},
		"images":                 []map[string]interface{}{{"url": "https://example.com/cover.jpg", "height": 640, "width": 640}},
		"artists":                []interface{}{},
		"tracks":                 albumTracksPageJSON(0),
		"copyrights":             []interface{}{},
		"external_ids":           map[string]interface{}{},
		"external_urls":          map[string]interface{}{},
		"href":                   "",
		"uri":                    "",
		"available_markets":      []interface{}{},
	}
}

func respondSpotifyAPIError(status int, message string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { writeSpotifyAPIError(w, status, message) }
}
