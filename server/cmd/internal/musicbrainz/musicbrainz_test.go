package musicbrainz

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testClient answers from handler with waits short enough for tests.
func testClient(t *testing.T, handler http.HandlerFunc) (*Service, *Client) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := New()
	client.refusalWaitStart = time.Millisecond
	client.refusalWaitMax = 4 * time.Millisecond
	client.retryAfterMax = 20 * time.Millisecond
	return client.Service(server.URL + "/"), client
}

func serveFile(t *testing.T, w http.ResponseWriter, name string) {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

func TestReleaseReadsTheLookup(t *testing.T) {
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/2/release/4bbe0f83-844a-4c02-9d7e-91d006f2c24f" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.URL.Query().Get("inc") != releaseIncludes || r.URL.Query().Get("fmt") != "json" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "Igloo/") || !strings.Contains(r.Header.Get("User-Agent"), "github.com/jibanez74/Igloo") {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		serveFile(t, w, "release.json")
	})

	release, err := service.Release(context.Background(), "4bbe0f83-844a-4c02-9d7e-91d006f2c24f")
	if err != nil {
		t.Fatal(err)
	}
	if release.Title != "21" || release.Status != "Official" || release.Date != "2011-02-22" {
		t.Fatalf("release = %+v", release)
	}
	if release.GroupID != "e4174758-d333-4a8e-a31f-dd0edd51518e" || release.PrimaryType != "Album" {
		t.Fatalf("group = %q %q", release.GroupID, release.PrimaryType)
	}
	if release.TrackCount != 11 {
		t.Fatalf("tracks = %d, want 11 from the media", release.TrackCount)
	}
	if release.CreditName() != "Adele" || release.Credits[0].ArtistID != "cc2c9c3c-b7bc-4b8b-84d8-4fbd8779e493" {
		t.Fatalf("credits = %+v", release.Credits)
	}
}

func TestGroupReleasesBrowsesTheGroup(t *testing.T) {
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if r.URL.Path != "/ws/2/release" || query.Get("release-group") != "e4174758-d333-4a8e-a31f-dd0edd51518e" || query.Get("limit") != "100" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		serveFile(t, w, "group.json")
	})

	releases, err := service.GroupReleases(context.Background(), "e4174758-d333-4a8e-a31f-dd0edd51518e")
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 6 {
		t.Fatalf("releases = %d", len(releases))
	}
	counts := []int{}
	for _, release := range releases {
		counts = append(counts, release.TrackCount)
	}
	if counts[0] != 12 || counts[1] != 11 || counts[4] != 14 {
		t.Fatalf("track counts = %v", counts)
	}
}

func TestSearchReleasesEscapesTheQuery(t *testing.T) {
	var query string
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("query")
		if r.URL.Query().Get("limit") != "25" {
			t.Errorf("limit = %q", r.URL.Query().Get("limit"))
		}
		serveFile(t, w, "search.json")
	})

	releases, err := service.SearchReleases(context.Background(), `AC/DC: "Live"`, "AC/DC")
	if err != nil {
		t.Fatal(err)
	}
	want := `release:"AC\/DC\: \"Live\"" AND artist:"AC\/DC"`
	if query != want {
		t.Fatalf("query = %s, want %s", query, want)
	}
	if len(releases) != 6 || releases[0].Score != 100 || releases[0].TrackCount != 15 {
		t.Fatalf("releases = %d, first %+v", len(releases), releases[0])
	}

	_, err = service.SearchReleases(context.Background(), "Now 1", "")
	if err != nil {
		t.Fatal(err)
	}
	if query != `release:"Now 1"` {
		t.Fatalf("title-only query = %s", query)
	}
}

func TestNotFoundAndErrors(t *testing.T) {
	status := http.StatusNotFound
	service, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	})

	_, err := service.Release(context.Background(), "x")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("404 err = %v", err)
	}
	status = http.StatusInternalServerError
	_, err = service.Release(context.Background(), "x")
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("500 err = %v", err)
	}
}

func TestRefusedRequestsAreRetriedThenGiveUp(t *testing.T) {
	var calls atomic.Int32
	refuse := atomic.Int32{}
	refuse.Store(3)
	service, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		if refuse.Add(-1) >= 0 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		serveFile(t, w, "release.json")
	})

	_, err := service.Release(context.Background(), "x")
	if err != nil {
		t.Fatalf("err after 3 refusals = %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("calls = %d, want 4", calls.Load())
	}

	calls.Store(0)
	refuse.Store(1000)
	_, err = service.Release(context.Background(), "x")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	if calls.Load() != MaxRefusals {
		t.Fatalf("calls = %d, want %d", calls.Load(), MaxRefusals)
	}
}

func TestPacerBackoff(t *testing.T) {
	client := New()
	p := &pacer{spacing: time.Second}

	p.refused(0, client)
	if p.penalty != refusalWaitStart {
		t.Fatalf("first refusal = %v", p.penalty)
	}
	for range 10 {
		p.refused(0, client)
	}
	if p.penalty != refusalWaitMax {
		t.Fatalf("after many refusals = %v, want the cap", p.penalty)
	}
	p.refused(2*time.Minute, client)
	if p.penalty != 2*time.Minute {
		t.Fatalf("Retry-After = %v, want 2m honored", p.penalty)
	}
	p.refused(time.Hour, client)
	if p.penalty != retryAfterMax {
		t.Fatalf("long Retry-After = %v, want %v", p.penalty, retryAfterMax)
	}

	p.penalty = 8 * time.Second
	p.answered()
	if p.penalty != 4*time.Second {
		t.Fatalf("answered = %v, want halved", p.penalty)
	}
	p.answered()
	p.answered()
	p.answered()
	if p.penalty != 0 {
		t.Fatalf("answered below the spacing = %v, want 0", p.penalty)
	}
}

func TestServicePacesTheOfficialHostOnly(t *testing.T) {
	client := New()
	official := client.Service("https://musicbrainz.org")
	again := client.Service("https://musicbrainz.org/")
	mirror := client.Service("http://192.168.1.5:5000")

	if official.pacer != again.pacer {
		t.Fatal("services of one host must share its pacing")
	}
	if official.pacer.spacing != time.Second || mirror.pacer.spacing != 0 {
		t.Fatalf("spacing official %v mirror %v", official.pacer.spacing, mirror.pacer.spacing)
	}
	if official.base != "https://musicbrainz.org/ws/2/" {
		t.Fatalf("base = %q", official.base)
	}
}

func TestPacerSpacesRequests(t *testing.T) {
	p := &pacer{spacing: 30 * time.Millisecond}
	start := time.Now()
	for range 3 {
		err := p.wait(context.Background())
		if err != nil {
			t.Fatal(err)
		}
	}
	if elapsed := time.Since(start); elapsed < 60*time.Millisecond {
		t.Fatalf("3 requests took %v, want at least 2 spacings", elapsed)
	}

	p.penalty = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := p.wait(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://musicbrainz.org/":       "https://musicbrainz.org",
		"  http://10.0.0.2:5000  ":       "http://10.0.0.2:5000",
		"https://mirror.example/mb/":     "https://mirror.example/mb",
		"ftp://musicbrainz.org":          "",
		"musicbrainz.org":                "",
		"https://musicbrainz.org/?a=1":   "",
		"https://user:pw@mirror.example": "",
		"":                               "",
	} {
		got, err := NormalizeBaseURL(raw)
		if want == "" {
			if err == nil {
				t.Errorf("NormalizeBaseURL(%q) = %q, want an error", raw, got)
			}
			continue
		}
		if err != nil || got != want {
			t.Errorf("NormalizeBaseURL(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}

func TestReleaseURL(t *testing.T) {
	if got := ReleaseURL("abc"); got != "https://musicbrainz.org/release/abc" {
		t.Fatal(got)
	}
}

func TestRetryAfterOf(t *testing.T) {
	if got := retryAfterOf("7"); got != 7*time.Second {
		t.Fatalf("seconds = %v", got)
	}
	date := time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)
	if got := retryAfterOf(date); got < 80*time.Second || got > 90*time.Second {
		t.Fatalf("date = %v, want about 90s", got)
	}
	for _, value := range []string{"", "soon", "-3", time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)} {
		if got := retryAfterOf(value); got != 0 {
			t.Fatalf("%q = %v, want 0", value, got)
		}
	}
}

// A refusal's wait counts from when it arrived, however long the request took.
func TestRefusalWaitCountsFromTheRefusal(t *testing.T) {
	p := &pacer{lastSent: time.Now().Add(-time.Hour)}
	p.refused(0, New())
	if time.Since(p.lastSent) > time.Second {
		t.Fatalf("lastSent = %v ago", time.Since(p.lastSent))
	}
}
