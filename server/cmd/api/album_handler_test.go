package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"
)

func TestAlbumHandlers_RejectBadIDsUnknownRowsAndNonAdmins(t *testing.T) {
	app := setupSessionTestApp(t)
	member := createTestUser(t, app, "Member", "member@example.com", false)
	admin := createTestUser(t, app, "Admin", "admin@example.com", true)
	albumID := createTestAlbum(t, app, "Kept Album", "Kept Artist")

	tests := []struct {
		name        string
		userID      int64
		method      string
		target      string
		wantStatus  int
		wantMessage string
	}{
		{"details with a non-numeric id", member.ID, http.MethodGet, "/api/music/albums/details/abc", http.StatusBadRequest, "invalid album id"},
		{"details with a zero id", member.ID, http.MethodGet, "/api/music/albums/details/0", http.StatusBadRequest, "invalid album id"},
		{"details for an unknown album", member.ID, http.MethodGet, "/api/music/albums/details/999999", http.StatusNotFound, "album not found"},
		{"delete by a member", member.ID, http.MethodDelete, "/api/music/albums/1", http.StatusForbidden, ""},
		{"delete with a non-numeric id", admin.ID, http.MethodDelete, "/api/music/albums/abc", http.StatusBadRequest, "invalid album id"},
		{"delete with a negative id", admin.ID, http.MethodDelete, "/api/music/albums/-1", http.StatusBadRequest, "invalid album id"},
		{"delete an unknown album", admin.ID, http.MethodDelete, "/api/music/albums/999999", http.StatusNotFound, "album not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			authenticatedRouter(t, app, tt.userID).ServeHTTP(w, httptest.NewRequest(tt.method, tt.target, nil))
			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.wantStatus, w.Body.String())
			}
			if tt.wantMessage == "" {
				return
			}
			var resp helpers.JSONResponse
			err := json.Unmarshal(w.Body.Bytes(), &resp)
			if err != nil || !resp.Error || resp.Message != tt.wantMessage {
				t.Fatalf("response = %s (%v), want %q", w.Body.String(), err, tt.wantMessage)
			}
		})
	}

	// None of the rejections touched the existing album.
	_, err := app.Queries.GetAlbumByID(t.Context(), albumID)
	if err != nil {
		t.Fatalf("kept album lookup: %v", err)
	}
}

// setProviderAlbumType stores a provider's album type the way a match does:
// as the album's fallback, which the type rule then copies onto the album.
func setProviderAlbumType(t *testing.T, app *Application, albumID int64, albumType string) {
	t.Helper()
	ctx := context.Background()
	err := app.Queries.SaveMusicAlbumProviderType(ctx, database.SaveMusicAlbumProviderTypeParams{AlbumID: albumID, ProviderAlbumType: sql.NullString{String: albumType, Valid: true}})
	if err != nil {
		t.Fatalf("save provider album type: %v", err)
	}
	err = app.Queries.ReconcileMusicAlbumType(ctx, albumID)
	if err != nil {
		t.Fatalf("reconcile album type: %v", err)
	}
}

// spotify_url is derived from the stored id, and album_type is the album's
// stored type (its provider's here, unless its tracks' compilation flag
// decides); both are null for an unmatched album without the flag.
func TestGetAlbumDetails_DerivesCatalogURLsAndReportsAlbumType(t *testing.T) {
	app := setupSessionTestApp(t)
	member := createTestUser(t, app, "Member", "member@example.com", false)
	handler := authenticatedRouter(t, app, member.ID)
	ctx := context.Background()

	matched, err := app.Queries.UpsertAlbum(ctx, database.UpsertAlbumParams{
		Title:     "Matched Album",
		SortTitle: "Matched Album",
		Musician:  sql.NullString{String: "Matched Artist", Valid: true},
		SpotifyID: sql.NullString{String: "6dVIqQ8qmQ5GBnJ9shOYGE", Valid: true},
	})
	if err != nil {
		t.Fatalf("create matched album: %v", err)
	}
	setProviderAlbumType(t, app, matched.ID, "single")
	appleID := createTestAlbum(t, app, "Cry Pretty", "Carrie Underwood")
	err = app.Queries.SetMusicAlbumAppleID(ctx, database.SetMusicAlbumAppleIDParams{ID: appleID, AppleID: sql.NullInt64{Int64: 1432044881, Valid: true}})
	if err != nil {
		t.Fatalf("set apple id: %v", err)
	}
	setProviderAlbumType(t, app, appleID, "album")
	unmatchedID := createTestAlbum(t, app, "Local Album", "Local Artist")
	// The release id comes from the tags or the MusicBrainz lookup; either
	// way the link is to the official site.
	releaseID := createTestAlbum(t, app, "21", "Adele")
	_, err = app.DB.ExecContext(ctx, `UPDATE albums SET musicbrainz_release_id = '4bbe0f83-844a-4c02-9d7e-91d006f2c24f' WHERE id = ?`, releaseID)
	if err != nil {
		t.Fatalf("set release id: %v", err)
	}

	tests := []struct {
		name               string
		albumID            int64
		wantSpotifyURL     any
		wantAppleURL       any
		wantMusicBrainzURL any
		wantAlbumType      map[string]any
	}{
		{"Spotify album", matched.ID, "https://open.spotify.com/album/6dVIqQ8qmQ5GBnJ9shOYGE", nil, nil, map[string]any{"String": "single", "Valid": true}},
		{"Apple Music album", appleID, nil, "https://music.apple.com/us/album/1432044881", nil, map[string]any{"String": "album", "Valid": true}},
		{"MusicBrainz release", releaseID, nil, nil, "https://musicbrainz.org/release/4bbe0f83-844a-4c02-9d7e-91d006f2c24f", map[string]any{"String": "", "Valid": false}},
		{"unmatched album", unmatchedID, nil, nil, nil, map[string]any{"String": "", "Valid": false}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/music/albums/details/%d", tt.albumID), nil)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", w.Code, w.Body.String())
			}
			assertOpenAPIExchange(t, "getAlbumDetails", req, w)
			var resp struct {
				Data struct {
					Album map[string]any `json:"album"`
				} `json:"data"`
			}
			err := json.Unmarshal(w.Body.Bytes(), &resp)
			if err != nil {
				t.Fatalf("decode response: %v", err)
			}
			for field, want := range map[string]any{"spotify_url": tt.wantSpotifyURL, "apple_url": tt.wantAppleURL, "musicbrainz_url": tt.wantMusicBrainzURL} {
				got, present := resp.Data.Album[field]
				if !present || got != want {
					t.Fatalf("%s = %v (present %v), want %v", field, got, present, want)
				}
			}
			if !reflect.DeepEqual(resp.Data.Album["album_type"], tt.wantAlbumType) {
				t.Fatalf("album_type = %v, want %v", resp.Data.Album["album_type"], tt.wantAlbumType)
			}
		})
	}
}
