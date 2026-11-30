package spotify

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestSearchAlbumsByArtist(t *testing.T) {
	t.Run("rejects a blank album title without calling the API", func(t *testing.T) {
		callCount := 0
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
		}))
		_, err := sc.SearchAlbumsByArtist(context.Background(), "  ", "Some Artist")
		if err == nil {
			t.Fatal("expected an error for a blank title")
		}
		if callCount != 0 {
			t.Fatalf("callCount = %d, want no API calls", callCount)
		}
	})

	for _, tc := range []struct {
		name, title, artist, query string
	}{
		{"filters on the album and the artist", "Thriller", "Michael Jackson", `album:"Thriller" artist:"Michael Jackson"`},
		{"sanitizes double quotes in both filters", `Live "At Home"`, `The "Band"`, `album:"Live 'At Home'" artist:"The 'Band'"`},
		{"omits the artist filter for a blank artist", "Greatest Hits", " ", `album:"Greatest Hits"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var queries []string
			sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				queries = append(queries, r.URL.Query().Get("q"))
				writeJSON(w, albumSearchJSON("a1", tc.title))
			}))
			albums, err := sc.SearchAlbumsByArtist(context.Background(), tc.title, tc.artist)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(queries) != 1 || queries[0] != tc.query {
				t.Fatalf("queries = %q, want [%q]", queries, tc.query)
			}
			if len(albums) != 1 || albums[0].ID != "a1" {
				t.Fatalf("albums = %+v, want the one result", albums)
			}
		})
	}

	t.Run("returns an empty list when the response has no albums object", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]any{})
		}))
		albums, err := sc.SearchAlbumsByArtist(context.Background(), "Thriller", "Michael Jackson")
		if err != nil || albums == nil || len(albums) != 0 {
			t.Fatalf("albums = %#v, err = %v, want an empty list", albums, err)
		}
	})

	t.Run("returns the request's status error", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeSpotifyAPIError(w, http.StatusInternalServerError, "boom")
		}))
		_, err := sc.SearchAlbumsByArtist(context.Background(), "Thriller", "Michael Jackson")
		status, ok := errors.AsType[*StatusError](err)
		if !ok || status.StatusCode != http.StatusInternalServerError {
			t.Fatalf("err = %v, want a 500 status error", err)
		}
	})
}

func TestGetAlbum(t *testing.T) {
	t.Run("returns the album with its tracks", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			details := fullAlbumJSON("album123", "Blue Record")
			details["album_type"] = "single"
			details["tracks"] = albumTracksPageJSON(1, trackItemJSON("t1", "Blue", 1, 1, 200000, false))
			writeJSON(w, details)
		}))

		album, err := sc.GetAlbum(context.Background(), "album123")
		if err != nil {
			t.Fatalf("GetAlbum failed: %v", err)
		}
		if album.ID != "album123" || album.AlbumType != "single" || len(album.Tracks) != 1 || album.Tracks[0].Name != "Blue" {
			t.Fatalf("album = %+v, want the single with its one track", album)
		}
	})

	t.Run("stops paging when a page comes back empty", func(t *testing.T) {
		pages := 0
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/tracks") {
				pages++
				writeJSON(w, albumTracksPageJSON(5))
				return
			}
			details := fullAlbumJSON("short123", "Short")
			details["tracks"] = albumTracksPageJSON(5, trackItemJSON("t1", "One", 1, 1, 1000, false))
			writeJSON(w, details)
		}))

		album, err := sc.GetAlbum(context.Background(), "short123")
		if err != nil {
			t.Fatalf("GetAlbum failed: %v", err)
		}
		if len(album.Tracks) != 1 || pages != 1 {
			t.Fatalf("tracks = %d, pages = %d, want one track after a single empty page", len(album.Tracks), pages)
		}
	})

	t.Run("surfaces a missing album as a 404 status error", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeSpotifyAPIError(w, http.StatusNotFound, "non existing id")
		}))

		_, err := sc.GetAlbum(context.Background(), "gone123")
		statusErr, ok := errors.AsType[*StatusError](err)
		if !ok || statusErr.StatusCode != http.StatusNotFound {
			t.Fatalf("err = %v, want a 404 StatusError", err)
		}
	})
}

func TestSearchAlbums(t *testing.T) {
	t.Run("returns error for empty album title", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		_, err := sc.SearchAlbums(context.Background(), "")
		if err == nil {
			t.Fatal("expected error for empty title, got nil")
		}
	})

	t.Run("returns candidate albums from Spotify search", func(t *testing.T) {
		var capturedQuery string
		var capturedLimit string
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasSuffix(r.URL.Path, "/search") {
				t.Errorf("unexpected request path: %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			capturedQuery = r.URL.Query().Get("q")
			capturedLimit = r.URL.Query().Get("limit")
			writeJSON(w, albumSearchJSON("album123", "Blue Record"))
		}))

		albums, err := sc.SearchAlbums(context.Background(), "  Blue Record  ")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if capturedQuery != "Blue Record" {
			t.Fatalf("query = %q, want trimmed album title", capturedQuery)
		}
		if capturedLimit != "10" {
			t.Fatalf("limit = %q, want 10", capturedLimit)
		}
		if len(albums) != 1 || albums[0].ID.String() != "album123" || albums[0].Name != "Blue Record" {
			t.Fatalf("albums = %+v, want Blue Record candidate", albums)
		}
	})

	t.Run("returns empty slice when Spotify has no album results", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, emptyAlbumSearchJSON())
		}))

		albums, err := sc.SearchAlbums(context.Background(), "Unknown Album")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(albums) != 0 {
			t.Fatalf("albums length = %d, want 0", len(albums))
		}
	})

	t.Run("returns empty slice when response has no albums object", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{})
		}))

		albums, err := sc.SearchAlbums(context.Background(), "Unknown Album")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if albums == nil || len(albums) != 0 {
			t.Fatalf("albums = %#v, want an empty non-nil slice", albums)
		}
	})

	t.Run("returns error when spotify search request fails", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeSpotifyAPIError(w, http.StatusInternalServerError, "search failed")
		}))

		_, err := sc.SearchAlbums(context.Background(), "Blue Record")
		if err == nil {
			t.Fatal("expected error when spotify search request fails, got nil")
		}
		if !strings.Contains(err.Error(), "spotify album search failed") {
			t.Fatalf("error = %q, want wrapped album search failure", err.Error())
		}
	})
}
