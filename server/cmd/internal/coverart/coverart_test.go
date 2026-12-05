package coverart

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"igloo/cmd/internal/providerhttp"
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := New()
	client.base = server.URL
	return client
}

func TestGroupFrontPicksTheFrontThumbnailOverHTTPS(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/release-group/9796da06-2d59-3176-8598-2105f31ee54a" {
			t.Errorf("path = %q", r.URL.Path)
		}
		body, err := os.ReadFile("testdata/release-group.json")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(body)
	})

	cover, err := client.GroupFront(context.Background(), "9796da06-2d59-3176-8598-2105f31ee54a")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://coverartarchive.org/release/62a80ba6-d417-3df4-9535-f8a26a3ee5eb/32049953673-500.jpg"
	if cover != want {
		t.Fatalf("cover = %q, want %q", cover, want)
	}
}

func TestGroupFrontWithoutAFrontCover(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"no group art": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) },
		"back only": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"images":[{"front":false,"image":"http://coverartarchive.org/release/x/1.jpg"}]}`))
		},
	} {
		_, err := testClient(t, handler).GroupFront(context.Background(), "x")
		if !errors.Is(err, providerhttp.ErrNotFound) {
			t.Fatalf("%s: err = %v, want providerhttp.ErrNotFound", name, err)
		}
	}
}

func TestSecure(t *testing.T) {
	for raw, want := range map[string]string{
		"http://coverartarchive.org/a.jpg":  "https://coverartarchive.org/a.jpg",
		"https://coverartarchive.org/a.jpg": "https://coverartarchive.org/a.jpg",
	} {
		if got := secure(raw); got != want {
			t.Errorf("secure(%q) = %q", raw, got)
		}
	}
}

func TestGroupThumbURL(t *testing.T) {
	if got := GroupThumbURL("a/b"); got != "https://coverartarchive.org/release-group/a%2Fb/front-250" {
		t.Fatal(got)
	}
}
