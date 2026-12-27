package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"igloo/cmd/internal/must"
)

func TestListeningStatisticsPaginationConformsToOpenAPI(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Listener", "listener@example.com", false)
	handler := authenticatedRouter(t, app, user.ID)
	endpoints := []struct {
		path, operation   string
		defaultLimit, cap int64
		hasOffset         bool
	}{
		{"top-tracks", "getUserTopTracks", 20, 100, true},
		{"top-musicians", "getUserTopMusicians", 10, 50, true},
		{"top-genres", "getUserTopGenres", 10, 20, false},
		{"top-albums", "getUserTopAlbums", 10, 50, true},
		{"recently-played", "getUserRecentlyPlayed", 20, 50, true},
	}
	for _, endpoint := range endpoints {
		for _, query := range []string{"", "limit=", "limit=abc", "limit=1.5", "limit=0", "limit=-1", "limit=9223372036854775808", "limit=1", "limit=999", "offset=7", "offset=-1", "offset=abc", "offset=9223372036854775808"} {
			t.Run(endpoint.path+"/"+query, func(t *testing.T) {
				request := httptest.NewRequest(http.MethodGet, "/api/music/user-stats/"+endpoint.path+"?"+query, nil)
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request)
				must.Status(t, response, http.StatusOK)
				var body struct {
					Data struct {
						Limit  int64  `json:"limit"`
						Offset *int64 `json:"offset"`
					} `json:"data"`
				}
				err := json.Unmarshal(response.Body.Bytes(), &body)
				must.NoErr(t, err)
				wantLimit := endpoint.defaultLimit
				if query == "limit=1" {
					wantLimit = 1
				}
				if query == "limit=999" {
					wantLimit = endpoint.cap
				}
				must.Eq(t, "limit", body.Data.Limit, wantLimit)
				if endpoint.hasOffset {
					wantOffset := int64(0)
					if query == "offset=7" {
						wantOffset = 7
					}
					if body.Data.Offset == nil || *body.Data.Offset != wantOffset {
						t.Fatalf("offset = %v, want %d", body.Data.Offset, wantOffset)
					}
				} else if body.Data.Offset != nil {
					t.Fatal("genres unexpectedly returned offset")
				}
				// Lenient parsing accepts values outside the documented integer input type.
				assertOpenAPIResponse(t, endpoint.operation, request, response)
			})
		}
	}
}

func TestRecordPlayEventDurationBoundaries(t *testing.T) {
	app := setupSessionTestApp(t)
	user := createTestUser(t, app, "Listener", "duration@example.com", false)
	musicianID := createTestMusician(t, app, "Artist")
	albumID := createTestAlbum(t, app, "Album", "Artist")
	trackID := createTestTrack(t, app, "Track", "/music/duration.flac", albumID, musicianID)
	handler := authenticatedRouter(t, app, user.ID)
	for _, tc := range []struct {
		name              string
		trackID, duration int64
		status            int
	}{
		{"negative duration", trackID, -1, http.StatusBadRequest},
		{"negative track", -1, 0, http.StatusBadRequest},
		{"longer than a day", trackID, 24*60*60 + 1, http.StatusBadRequest},
		{"zero duration", trackID, 0, http.StatusOK},
		{"a whole day", trackID, 24 * 60 * 60, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"track_id":%d,"duration_played":%d}`, tc.trackID, tc.duration)
			request := newOpenAPIJSONRequest(http.MethodPost, "/api/music/user-stats/play", body)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("status=%d, want %d: %s", response.Code, tc.status, response.Body.String())
			}
			if tc.status == http.StatusOK {
				assertOpenAPIExchange(t, "recordPlayEvent", request, response)
			} else {
				assertOpenAPIResponse(t, "recordPlayEvent", request, response)
				var count int
				err := app.DB.QueryRow("SELECT count(*) FROM user_play_history").Scan(&count)
				must.NoErr(t, err)
				if count != 0 {
					t.Fatal("rejected play event was stored")
				}
			}
		})
	}
}
