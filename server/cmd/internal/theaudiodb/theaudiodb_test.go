package theaudiodb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"igloo/cmd/internal/providerhttp"
)

func testService(t *testing.T, key string, handler http.HandlerFunc) *Service {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := New()
	client.base = server.URL + "/api/v1/json/"
	service := client.Service(key)
	service.pacer.Spacing = 0
	return service
}

func TestArtistReadsThePhotoFanartAndBiography(t *testing.T) {
	service := testService(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/json/123/artist-mb.php" || r.URL.Query().Get("i") != "bc710bcf-8815-42cf-bad2-3f1d12246aeb" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		body, err := os.ReadFile("testdata/artist-mb.json")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(body)
	})

	artist, err := service.Artist(context.Background(), "bc710bcf-8815-42cf-bad2-3f1d12246aeb")
	if err != nil {
		t.Fatal(err)
	}
	if artist.Thumb != "https://r2.theaudiodb.com/images/media/artist/thumb/vuqrsy1353683231.jpg" {
		t.Fatalf("thumb = %q", artist.Thumb)
	}
	if artist.Fanart != "https://r2.theaudiodb.com/images/media/artist/fanart/vurupr1353683207.jpg" {
		t.Fatalf("fanart = %q", artist.Fanart)
	}
	if !strings.HasPrefix(artist.Biography, "Nickelback is a Canadian rock band") {
		t.Fatalf("biography = %q", artist.Biography)
	}
}

func TestArtistTheServiceDoesNotKnow(t *testing.T) {
	service := testService(t, "personal", func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/v1/json/personal/") {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"artists":null}`))
	})

	_, err := service.Artist(context.Background(), "00000000-0000-0000-0000-000000000000")
	if !errors.Is(err, providerhttp.ErrNotFound) {
		t.Fatalf("err = %v, want providerhttp.ErrNotFound", err)
	}
}

// The service answers a key it does not accept with a 404, which must not
// read as an artist it does not know: that would clear what earlier lookups
// gave every artist.
func TestArtistAKeyTheServiceRejectsIsAFailure(t *testing.T) {
	service := testService(t, "mistyped", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"Message":"Not found"}`))
	})

	_, err := service.Artist(context.Background(), "bc710bcf-8815-42cf-bad2-3f1d12246aeb")
	if err == nil || errors.Is(err, providerhttp.ErrNotFound) {
		t.Fatalf("err = %v, want a failure that is not providerhttp.ErrNotFound", err)
	}
}

func TestServicePacesEachKey(t *testing.T) {
	client := New()
	public, blank, personal := client.Service(" "), client.Service(PublicKey), client.Service("abc")
	if public.pacer != blank.pacer || public.key != PublicKey {
		t.Fatal("a blank key must be the public key")
	}
	if public.pacer.Spacing != 2*time.Second || personal.pacer.Spacing != 600*time.Millisecond {
		t.Fatalf("spacing public %v personal %v", public.pacer.Spacing, personal.pacer.Spacing)
	}
}
