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
	client.retryWaitMin = time.Millisecond
	client.retryWaitMax = 20 * time.Millisecond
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

func TestRefusedRequestsAreRetriedTwiceThenGiveUp(t *testing.T) {
	var calls atomic.Int32
	refuse := atomic.Int32{}
	refuse.Store(MaxRetries)
	statuses := []int{http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusGatewayTimeout}
	service, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		if refuse.Add(-1) >= 0 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(statuses[int(n-1)%len(statuses)])
			return
		}
		serveFile(t, w, "release.json")
	})

	_, err := service.Release(context.Background(), "x")
	if err != nil {
		t.Fatalf("err after %d refusals = %v", MaxRetries, err)
	}
	if calls.Load() != MaxRetries+1 {
		t.Fatalf("calls = %d, want %d", calls.Load(), MaxRetries+1)
	}

	for _, status := range statuses {
		calls.Store(0)
		refuse.Store(1000)
		statuses = []int{status}
		_, err = service.Release(context.Background(), "x")
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%d: err = %v, want ErrUnavailable", status, err)
		}
		if calls.Load() != MaxRetries+1 {
			t.Fatalf("%d: calls = %d, want %d", status, calls.Load(), MaxRetries+1)
		}
	}
}

// A retry waits what the refusal's Retry-After asks, held between the
// minimum and the maximum.
func TestRetryWaitsTheClampedRetryAfter(t *testing.T) {
	var sent []time.Time
	retryAfter := "1"
	service, client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		sent = append(sent, time.Now())
		if len(sent) == 1 {
			w.Header().Set("Retry-After", retryAfter)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		serveFile(t, w, "release.json")
	})
	client.retryWaitMin = 40 * time.Millisecond
	client.retryWaitMax = 120 * time.Millisecond

	for _, tc := range []struct {
		header       string
		least, under time.Duration
	}{
		{"0", 40 * time.Millisecond, 110 * time.Millisecond},
		{"", 40 * time.Millisecond, 110 * time.Millisecond},
		{"3600", 120 * time.Millisecond, time.Second},
	} {
		sent, retryAfter = nil, tc.header
		_, err := service.Release(context.Background(), "x")
		if err != nil {
			t.Fatal(err)
		}
		gap := sent[1].Sub(sent[0])
		if gap < tc.least || gap >= tc.under {
			t.Fatalf("Retry-After %q: retry after %v, want at least %v and under %v", tc.header, gap, tc.least, tc.under)
		}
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

	p.retryAfter(time.Hour)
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

// A retry's wait counts from the refusal, however long the request took.
func TestRetryWaitCountsFromTheRefusal(t *testing.T) {
	p := &pacer{lastSent: time.Now().Add(-time.Hour)}
	p.retryAfter(time.Minute)
	if until := time.Until(p.notBefore); until < 59*time.Second {
		t.Fatalf("retry allowed in %v, want a minute from now", until)
	}
}
