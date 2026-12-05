package musicbrainz

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"igloo/cmd/internal/providerhttp"
)

// testClient answers from handler with waits short enough for tests.
func testClient(t *testing.T, handler http.HandlerFunc) (*Service, *Client) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := New()
	client.http.RetryWaitMin = time.Millisecond
	client.http.RetryWaitMax = 20 * time.Millisecond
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

func TestReleaseKeepsTheArtistsOwnNameBesideTheCredit(t *testing.T) {
	service, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"releases":[{"id":"r","title":"Need You Now","artist-credit":[
			{"name":"Lady Antebellum","joinphrase":" feat. ","artist":{"id":"a","name":"Lady A"}},
			{"name":"Guest","joinphrase":"","artist":{"id":"b","name":"Guest"}}]}]}`))
	})

	releases, err := service.SearchReleases(context.Background(), "Need You Now", "Lady A")
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 1 {
		t.Fatalf("releases = %+v", releases)
	}
	credited, own := releases[0].CreditName(), releases[0].ArtistName()
	if credited != "Lady Antebellum feat. Guest" || own != "Lady A feat. Guest" {
		t.Fatalf("credit = %q, artists' own names = %q", credited, own)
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
	want := `release:"AC\/DC\: \"Live\"" AND (artist:"AC\/DC" OR artistname:"AC\/DC")`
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

// The service indexes a mark standing alone as a word, so a phrase leaves
// it out and allows a word in its place.
func TestSearchReleasesLeavesLoneMarksOutOfThePhrase(t *testing.T) {
	var query string
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("query")
		serveFile(t, w, "search.json")
	})
	cases := []struct{ title, want string }{
		{"Oro - Lo Nuevo y Lo Mejor", `release:"Oro Lo Nuevo y Lo Mejor"~1`},
		{"Lilo & Stitch", `release:"Lilo Stitch"~1`},
		{"A – B / C", `release:"A B C"~2`},
		{"X-Ray: Live!", `release:"X\-Ray\: Live\!"`},
		{"÷", `release:"÷"`},
		{"+ -", `release:"\+ \-"`},
	}
	for _, tc := range cases {
		_, err := service.SearchReleases(context.Background(), tc.title, "")
		if err != nil {
			t.Fatal(err)
		}
		if query != tc.want {
			t.Errorf("query for %q = %s, want %s", tc.title, query, tc.want)
		}
	}
}

func TestSearchReleasesByArtistWords(t *testing.T) {
	var query string
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("query")
		if r.URL.Query().Get("limit") != "25" {
			t.Errorf("limit = %q", r.URL.Query().Get("limit"))
		}
		serveFile(t, w, "search.json")
	})

	releases, err := service.SearchReleasesByArtistWords(context.Background(), "En Vivo", "Los Enanitos (Verdes) AND Co.")
	if err != nil {
		t.Fatal(err)
	}
	want := `release:"En Vivo" AND artist:("Los" OR "Enanitos" OR "\(Verdes\)" OR "AND" OR "Co.")`
	if query != want {
		t.Fatalf("query = %s, want %s", query, want)
	}
	if len(releases) != 6 {
		t.Fatalf("releases = %d", len(releases))
	}
}

func TestNotFoundAndErrors(t *testing.T) {
	status := http.StatusNotFound
	service, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	})

	_, err := service.Release(context.Background(), "x")
	if !errors.Is(err, providerhttp.ErrNotFound) {
		t.Fatalf("404 err = %v", err)
	}
	status = http.StatusInternalServerError
	_, err = service.Release(context.Background(), "x")
	if err == nil || errors.Is(err, providerhttp.ErrNotFound) || errors.Is(err, providerhttp.ErrUnavailable) {
		t.Fatalf("500 err = %v", err)
	}
}

func TestRefusedRequestsAreRetriedTwiceThenGiveUp(t *testing.T) {
	var calls atomic.Int32
	refuse := atomic.Int32{}
	refuse.Store(providerhttp.MaxRetries)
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
		t.Fatalf("err after %d refusals = %v", providerhttp.MaxRetries, err)
	}
	if calls.Load() != providerhttp.MaxRetries+1 {
		t.Fatalf("calls = %d, want %d", calls.Load(), providerhttp.MaxRetries+1)
	}

	for _, status := range statuses {
		calls.Store(0)
		refuse.Store(1000)
		statuses = []int{status}
		_, err = service.Release(context.Background(), "x")
		if !errors.Is(err, providerhttp.ErrUnavailable) {
			t.Fatalf("%d: err = %v, want providerhttp.ErrUnavailable", status, err)
		}
		if calls.Load() != providerhttp.MaxRetries+1 {
			t.Fatalf("%d: calls = %d, want %d", status, calls.Load(), providerhttp.MaxRetries+1)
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
	client.http.RetryWaitMin = 40 * time.Millisecond
	client.http.RetryWaitMax = 120 * time.Millisecond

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
	if official.pacer.Spacing != time.Second || mirror.pacer.Spacing != 0 {
		t.Fatalf("spacing official %v mirror %v", official.pacer.Spacing, mirror.pacer.Spacing)
	}
	if official.base != "https://musicbrainz.org/ws/2/" {
		t.Fatalf("base = %q", official.base)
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
		"https://mirror.example?":        "",
		"https://mirror.example/?":       "",
		"https://mirror.example#":        "",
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

func TestSearchArtistsReadsNamesAndAliases(t *testing.T) {
	var query string
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("query")
		if r.URL.Path != "/ws/2/artist" || r.URL.Query().Get("limit") != "5" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		serveFile(t, w, "artists.json")
	})

	artists, err := service.SearchArtists(context.Background(), "Blink-182")
	if err != nil {
		t.Fatal(err)
	}
	if query != `artist:"Blink\-182"` {
		t.Fatalf("query = %s", query)
	}
	if len(artists) != 2 || artists[0].ID != "0743b15a-3c32-48c8-ad58-cb325350befa" {
		t.Fatalf("artists = %+v", artists)
	}
	if artists[0].Name != "blink‐182" || len(artists[0].Aliases) != 2 || artists[0].Aliases[0] != "Blink-182" {
		t.Fatalf("names = %q %q", artists[0].Name, artists[0].Aliases)
	}
	if artists[0].Score != 100 || artists[1].Score != 61 {
		t.Fatalf("scores = %d %d", artists[0].Score, artists[1].Score)
	}
}

func TestSearchArtistsByAliasAsksTheOtherNames(t *testing.T) {
	var query string
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query().Get("query")
		if r.URL.Path != "/ws/2/artist" || r.URL.Query().Get("limit") != "5" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		serveFile(t, w, "artists.json")
	})

	artists, err := service.SearchArtistsByAlias(context.Background(), `The "Goo" Dolls`)
	if err != nil {
		t.Fatal(err)
	}
	if query != `alias:"The \"Goo\" Dolls"` {
		t.Fatalf("query = %s", query)
	}
	if len(artists) != 2 || artists[0].Aliases[0] != "Blink-182" {
		t.Fatalf("artists = %+v", artists)
	}
}

func TestArtistReadsTheLookupWithItsOtherNames(t *testing.T) {
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/ws/2/artist/a%2Fb" || r.URL.Query().Get("inc") != "aliases" {
			t.Errorf("request = %s?%s", r.URL.EscapedPath(), r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"id":"a/b","name":"Goo Goo Dolls","sort-name":"Goo Goo Dolls","type":"Group","country":"US",
			"disambiguation":"rock band","aliases":[{"name":"The Goo Goo Dolls"},{"name":"Goo-Goo Dolls"}]}`))
	})

	artist, err := service.Artist(context.Background(), "a/b")
	if err != nil {
		t.Fatal(err)
	}
	want := Artist{ID: "a/b", Name: "Goo Goo Dolls", Disambiguation: "rock band", Type: "Group", Country: "US", Aliases: []string{"The Goo Goo Dolls", "Goo-Goo Dolls"}}
	if !reflect.DeepEqual(artist, want) {
		t.Fatalf("artist = %+v, want %+v", artist, want)
	}
}

func TestArtistNotFound(t *testing.T) {
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })

	_, err := service.Artist(context.Background(), "gone")
	if !errors.Is(err, providerhttp.ErrNotFound) {
		t.Fatalf("err = %v, want providerhttp.ErrNotFound", err)
	}
}

func TestArtistAndReleaseGroupURLs(t *testing.T) {
	if got := ArtistURL("abc"); got != "https://musicbrainz.org/artist/abc" {
		t.Fatal(got)
	}
	if got := ReleaseGroupURL("abc"); got != "https://musicbrainz.org/release-group/abc" {
		t.Fatal(got)
	}
}

func TestSearchReleaseGroupsReadsTheGroups(t *testing.T) {
	var query string
	service, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/2/release-group" || r.URL.Query().Get("limit") != "100" {
			t.Errorf("request = %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		query = r.URL.Query().Get("query")
		serveFile(t, w, "groups.json")
	})

	groups, err := service.SearchReleaseGroups(context.Background(), `Parachutes: "Live"`, "AC/DC")
	if err != nil {
		t.Fatal(err)
	}
	if want := `releasegroup:"Parachutes\: \"Live\"" AND artist:"AC\/DC"`; query != want {
		t.Fatalf("query = %s, want %s", query, want)
	}
	if len(groups) != 5 {
		t.Fatalf("groups = %d", len(groups))
	}
	coldplay := groups[3]
	if coldplay.ID != "1dc4c347-a1db-32aa-b14f-bc9cc507b843" || coldplay.Title != "Parachutes" || coldplay.CreditName() != "Coldplay" ||
		coldplay.PrimaryType != "Album" || coldplay.FirstReleaseDate != "2000-07-10" || coldplay.ReleaseCount != 39 || coldplay.Score != 100 {
		t.Fatalf("group = %+v", coldplay)
	}
	if featured := groups[1]; featured.CreditName() != "SaberZ feat. Allan James" || len(featured.Credits) != 2 || featured.Credits[1].ArtistID == "" {
		t.Fatalf("featured credit = %+v", featured.Credits)
	}
	if compilation := groups[4]; len(compilation.SecondaryTypes) != 1 || compilation.SecondaryTypes[0] != "Compilation" {
		t.Fatalf("secondary types = %v", compilation.SecondaryTypes)
	}

	_, err = service.SearchReleaseGroups(context.Background(), "Parachutes", "")
	if err != nil || query != `releasegroup:"Parachutes"` {
		t.Fatalf("title-only query = %s, err %v", query, err)
	}
	_, err = service.SearchReleaseGroupsText(context.Background(), "AC/DC Back in Black")
	if err != nil || query != `AC\/DC Back in Black` {
		t.Fatalf("text query = %s, err %v", query, err)
	}
}
