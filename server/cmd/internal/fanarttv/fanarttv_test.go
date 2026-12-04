package fanarttv

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"igloo/cmd/internal/providerhttp"
)

func testService(t *testing.T, handler http.HandlerFunc) *Service {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := New()
	client.base = server.URL + "/v3/music/"
	client.pacer.Spacing = 0
	return client.Service(" key ")
}

func serveFile(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(body)
}

func TestArtistPicksTheMostLikedImages(t *testing.T) {
	service := testService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/music/bc710bcf-8815-42cf-bad2-3f1d12246aeb" || r.URL.Query().Get("api_key") != "key" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		serveFile(t, w, "artist.json")
	})

	artist, err := service.Artist(context.Background(), "bc710bcf-8815-42cf-bad2-3f1d12246aeb")
	if err != nil {
		t.Fatal(err)
	}
	base := "https://assets.fanart.tv/fanart/music/bc710bcf-8815-42cf-bad2-3f1d12246aeb/"
	if artist.Background != base+"artistbackground/nickelback-2.jpg" || artist.Thumb != base+"artistthumb/nickelback-3.jpg" {
		t.Fatalf("artist = %+v", artist)
	}
}

func TestAlbumCoverReadsTheGroupsCovers(t *testing.T) {
	service := testService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/music/albums/5b3a0a68-0000-4000-8000-000000000001" && r.URL.Path != "/v3/music/albums/another-group" {
			t.Errorf("path = %q", r.URL.Path)
		}
		serveFile(t, w, "album.json")
	})

	cover, err := service.AlbumCover(context.Background(), "5b3a0a68-0000-4000-8000-000000000001")
	if err != nil {
		t.Fatal(err)
	}
	// Tied likes keep the first; the more liked disc art is not a cover.
	if cover != "https://assets.fanart.tv/fanart/music/bc710bcf-8815-42cf-bad2-3f1d12246aeb/albumcover/silver-side-up-4.jpg" {
		t.Fatalf("cover = %q", cover)
	}

	cover, err = service.AlbumCover(context.Background(), "another-group")
	if err != nil || cover != "" {
		t.Fatalf("another group's cover = %q, %v", cover, err)
	}
}

func TestNotFound(t *testing.T) {
	service := testService(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status":"error","error message":"Not found"}`))
	})

	_, err := service.Artist(context.Background(), "x")
	if !errors.Is(err, providerhttp.ErrNotFound) {
		t.Fatalf("err = %v, want providerhttp.ErrNotFound", err)
	}
}
