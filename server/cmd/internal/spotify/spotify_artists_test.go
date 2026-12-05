package spotify

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestSearchArtistByName(t *testing.T) {
	t.Run("rejects a blank artist name without calling the API", func(t *testing.T) {
		callCount := 0
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			callCount++
		}))
		_, err := sc.SearchArtistByName(context.Background(), "   ")
		assertMatchReason(t, err, MatchReasonEmptyQuery)
		if callCount != 0 {
			t.Fatalf("callCount = %d, want no API calls", callCount)
		}
	})

	t.Run("returns no_results when response has no artists object", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, map[string]interface{}{})
		}))
		_, err := sc.SearchArtistByName(context.Background(), "John Mayer")
		assertMatchReason(t, err, MatchReasonNoResults)
	})

	t.Run("returns no_results when the artist list is empty", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, artistSearchItemsJSON())
		}))
		_, err := sc.SearchArtistByName(context.Background(), "Unknown Artist XYZ999")
		assertMatchReason(t, err, MatchReasonNoResults)
	})

	t.Run("returns artist when name matches", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, artistSearchJSON("abc123", "Charlie Puth"))
		}))
		artist, err := sc.SearchArtistByName(context.Background(), "Charlie Puth")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if string(artist.ID) != "abc123" {
			t.Errorf("expected ID 'abc123', got '%s'", artist.ID)
		}
		if artist.Name != "Charlie Puth" {
			t.Errorf("expected name 'Charlie Puth', got '%s'", artist.Name)
		}
	})

	t.Run("accepts real band name containing ampersand", func(t *testing.T) {
		// "Hall & Oates" is a real artist on Spotify. The returned name normalizes to the
		// same text as the query, so it scores as an exact match above the artist threshold.
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, artistSearchJSON("hallOatesID", "Hall & Oates"))
		}))
		artist, err := sc.SearchArtistByName(context.Background(), "Hall & Oates")
		if err != nil {
			t.Fatalf("unexpected error for real band name with ampersand: %v", err)
		}
		if artist.Name != "Hall & Oates" {
			t.Errorf("expected 'Hall & Oates', got '%s'", artist.Name)
		}
	})

	t.Run("reports score_below_threshold with the best candidate", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, artistSearchJSON("redVinesID", "Red Vines"))
		}))
		_, err := sc.SearchArtistByName(context.Background(), "Red Hot Chili Peppers")
		matchErr := assertMatchReason(t, err, MatchReasonScoreBelowThreshold)
		if matchErr.Info.CandidateName != "Red Vines" || matchErr.Info.Score >= spotifyArtistThreshold {
			t.Fatalf("info = %+v, want the rejected candidate below %d", matchErr.Info, spotifyArtistThreshold)
		}
	})

	t.Run("returns search_failed when the spotify request fails", func(t *testing.T) {
		sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeSpotifyAPIError(w, http.StatusInternalServerError, "search failed")
		}))
		_, err := sc.SearchArtistByName(context.Background(), "John Mayer")
		assertMatchReason(t, err, MatchReasonSearchFailed)
	})
}

func TestSearchArtistsListsTheArtistsInSpotifysOrder(t *testing.T) {
	var query string
	sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("q") + " " + r.URL.Query().Get("type")
		writeJSON(w, artistSearchItemsJSON(artistItemJSON("first", "Pink"), artistItemJSON("second", "P!nk")))
	}))

	artists, err := sc.SearchArtists(context.Background(), "Pink")
	if err != nil {
		t.Fatal(err)
	}
	if query != "Pink artist" {
		t.Fatalf("query = %q", query)
	}
	if len(artists) != 2 || artists[0].ID != "first" || artists[1].Name != "P!nk" {
		t.Fatalf("artists = %+v", artists)
	}
	if got := FirstImageURL(artists[0].Images); got != "https://example.com/artist.jpg" {
		t.Fatalf("image = %q", got)
	}
	if got := FirstImageURL(nil); got != "" {
		t.Fatalf("image of none = %q", got)
	}

	sc = newMockClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]interface{}{})
	}))
	artists, err = sc.SearchArtists(context.Background(), "Nobody")
	if err != nil || artists == nil || len(artists) != 0 {
		t.Fatalf("artists = %v, err %v, want an empty list", artists, err)
	}

	sc = newMockClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSpotifyAPIError(w, http.StatusBadRequest, "bad search")
	}))
	_, err = sc.SearchArtists(context.Background(), "Pink")
	if err == nil {
		t.Fatal("a refused search returned no error")
	}
}

func TestGetArtistLoadsTheArtistByID(t *testing.T) {
	var path string
	sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.EscapedPath()
		writeJSON(w, artistItemJSON("a/b", "Charlie Puth"))
	}))

	artist, err := sc.GetArtist(context.Background(), "a/b")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, "/artists/a%2Fb") {
		t.Fatalf("path = %s", path)
	}
	if artist.ID != "a/b" || artist.Name != "Charlie Puth" {
		t.Fatalf("artist = %+v", artist)
	}

	sc = newMockClient(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeSpotifyAPIError(w, http.StatusNotFound, "no such artist")
	}))
	_, err = sc.GetArtist(context.Background(), "gone")
	if err == nil || !strings.Contains(err.Error(), "spotify artist lookup failed") {
		t.Fatalf("err = %v, want the lookup's error", err)
	}
}
