// Package musicbrainz reads releases from the keyless MusicBrainz web service
// (https://musicbrainz.org/doc/MusicBrainz_API): a release by id, the
// releases of a release group, and a release search. The service answers a
// client that sends requests faster than it allows, or any client while it is
// overloaded, with 503, so requests to one host are paced and a refused one
// is retried twice, as Jellyfin does, before the caller moves on.
package musicbrainz

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"igloo/cmd/internal/providerhttp"
)

const (
	// DefaultURL is the official service; a mirror takes its place through
	// the musicbrainz_url setting.
	DefaultURL = "https://musicbrainz.org"
	// officialSpacing is the official service's limit of one request a
	// second; a mirror sets its own, so requests to one are not spaced.
	officialSpacing = time.Second
	// searchLimit is how many releases a search returns; the edition the
	// library holds is often not the first.
	searchLimit = 25
	// artistSearchLimit is how many artists a search returns: enough to see
	// whether another artist shares the name.
	artistSearchLimit = 5
	// groupReleaseLimit is the most releases of a group one browse reads,
	// the service's cap for a page.
	groupReleaseLimit = 100
	// groupSearchLimit is how many release groups an album search reads,
	// the service's cap: it orders a title's equal matches by nothing a
	// person would, so the well-known album is often far down the list.
	groupSearchLimit = 100
	releaseIncludes  = "artist-credits+release-groups+media"
)

// Client paces requests to each host it is given. It is long-lived, so a
// host's pace outlasts one pass; it is safe for concurrent use.
type Client struct {
	http *providerhttp.Client

	mu     sync.Mutex
	pacers map[string]*providerhttp.Pacer
}

// New returns a client with the service's limits.
func New() *Client {
	return &Client{
		http:   providerhttp.New(),
		pacers: make(map[string]*providerhttp.Pacer),
	}
}

// Service reads from the service at baseURL, a value NormalizeBaseURL
// accepted. Services of one host share its pacing.
func (c *Client) Service(baseURL string) *Service {
	parsed, err := url.Parse(baseURL)
	host := ""
	if err == nil {
		host = strings.ToLower(parsed.Hostname())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pacers[host]
	if p == nil {
		p = &providerhttp.Pacer{}
		if host == "musicbrainz.org" || strings.HasSuffix(host, ".musicbrainz.org") {
			p.Spacing = officialSpacing
		}
		c.pacers[host] = p
	}
	return &Service{client: c, base: strings.TrimSuffix(baseURL, "/") + "/ws/2/", pacer: p}
}

// NormalizeBaseURL checks a service URL, an http or https address with no
// credentials, query or fragment, not even an empty one, and returns it
// without the trailing slash: the service appends its path to it.
func NormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("musicbrainz url: %w", err)
	}
	validScheme := parsed.Scheme == "http" || parsed.Scheme == "https"
	if !validScheme || parsed.Host == "" || parsed.User != nil || strings.ContainsAny(trimmed, "?#") {
		return "", errors.New("musicbrainz url: want an http or https address with no query")
	}
	return trimmed, nil
}

// ReleaseURL is the release's page on the official site, whatever service the
// library reads from.
func ReleaseURL(id string) string {
	return DefaultURL + "/release/" + id
}

// ReleaseGroupURL is the release group's page on the official site.
func ReleaseGroupURL(id string) string {
	return DefaultURL + "/release-group/" + id
}

// ArtistURL is the artist's page on the official site.
func ArtistURL(id string) string {
	return DefaultURL + "/artist/" + id
}

// Release is one release, with the release group and artists it belongs to.
type Release struct {
	ID             string
	Title          string
	Status         string
	Date           string
	GroupID        string
	PrimaryType    string
	SecondaryTypes []string
	Credits        []Credit
	TrackCount     int
	// Score is the search's own relevance, 0 to 100; 0 outside a search.
	Score int
}

// Credit is one artist of a release's credit, in order: Name as the release
// writes it, ArtistName as the artist is called, which differs for an artist
// credited by an earlier or another name.
type Credit struct {
	Name       string
	ArtistName string
	ArtistID   string
	JoinPhrase string
}

// CreditName is the credit as the release shows it.
func (r Release) CreditName() string {
	return creditName(r.Credits)
}

// ArtistName is the credit with each artist's own name in place of the
// credited one.
func (r Release) ArtistName() string {
	var name strings.Builder
	for _, credit := range r.Credits {
		name.WriteString(credit.ArtistName)
		name.WriteString(credit.JoinPhrase)
	}
	return name.String()
}

func creditName(credits []Credit) string {
	var name strings.Builder
	for _, credit := range credits {
		name.WriteString(credit.Name)
		name.WriteString(credit.JoinPhrase)
	}
	return name.String()
}

// creditJSON is one artist of an answer's artist-credit.
type creditJSON struct {
	Name       string `json:"name"`
	JoinPhrase string `json:"joinphrase"`
	Artist     struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artist"`
}

func credits(list []creditJSON) []Credit {
	var out []Credit
	for _, credit := range list {
		out = append(out, Credit{Name: credit.Name, ArtistName: credit.Artist.Name, ArtistID: credit.Artist.ID, JoinPhrase: credit.JoinPhrase})
	}
	return out
}

// Service is the client bound to one service URL.
type Service struct {
	client *Client
	base   string
	pacer  *providerhttp.Pacer
}

// Release looks a release up by id.
func (s *Service) Release(ctx context.Context, id string) (Release, error) {
	var body releaseJSON
	err := s.get(ctx, "release/"+url.PathEscape(id), url.Values{"inc": {releaseIncludes}}, &body)
	if err != nil {
		return Release{}, err
	}
	return body.release(), nil
}

// GroupReleases lists the releases of a release group, up to the first
// hundred.
func (s *Service) GroupReleases(ctx context.Context, groupID string) ([]Release, error) {
	var body releaseListJSON
	query := url.Values{
		"release-group": {groupID},
		"inc":           {releaseIncludes},
		"limit":         {strconv.Itoa(groupReleaseLimit)},
	}
	err := s.get(ctx, "release", query, &body)
	if err != nil {
		return nil, err
	}
	return body.list(), nil
}

// SearchReleases finds the releases titled title by artist, whether the
// release credits the artist by that name or the artist is called it: a
// renamed artist's earlier releases keep the earlier credit. An empty artist
// searches by title alone.
func (s *Service) SearchReleases(ctx context.Context, title, artist string) ([]Release, error) {
	query := "release:" + phrase(title)
	if artist != "" {
		name := Escape(artist)
		query += ` AND (artist:"` + name + `" OR artistname:"` + name + `")`
	}
	return s.searchReleases(ctx, query)
}

// SearchReleasesByArtistWords finds the releases titled title whose credit
// holds any word of artist, the credits that hold more of them first. A
// release search knows an artist by one name only, so the phrase "Los
// Enanitos Verdes" finds nothing by Enanitos Verdes; its words do. artist
// must hold a letter or a digit.
func (s *Service) SearchReleasesByArtistWords(ctx context.Context, title, artist string) ([]Release, error) {
	words, _ := searchWords(artist)
	// Quoted, so a word such as AND or NOT is no operator.
	return s.searchReleases(ctx, "release:"+phrase(title)+` AND artist:("`+strings.Join(words, `" OR "`)+`")`)
}

func (s *Service) searchReleases(ctx context.Context, query string) ([]Release, error) {
	var body releaseListJSON
	err := s.get(ctx, "release", url.Values{"query": {query}, "limit": {strconv.Itoa(searchLimit)}}, &body)
	if err != nil {
		return nil, err
	}
	return body.list(), nil
}

// phrase quotes text for a search of its words in order. The service indexes
// a mark that stands alone as a word of its own, so the "Oro - Lo Nuevo" a
// store writes is never the phrase of the service's "Oro: Lo nuevo". Such
// marks are left out, and the phrase lets as many words stand between its
// own as it left out, which still finds a title that writes them ("Lilo &
// Stitch"). Text of marks alone is quoted as it is.
func phrase(text string) string {
	words, marks := searchWords(text)
	if len(words) == 0 || marks == 0 {
		return `"` + Escape(text) + `"`
	}
	return `"` + strings.Join(words, " ") + `"~` + strconv.Itoa(marks)
}

// searchWords returns text's words, each one escaped, and how many marks
// standing alone it left out: a word holds a letter or a digit.
func searchWords(text string) ([]string, int) {
	fields := strings.Fields(text)
	words := make([]string, 0, len(fields))
	for _, field := range fields {
		isWord := strings.ContainsFunc(field, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
		if isWord {
			words = append(words, Escape(field))
		}
	}
	return words, len(fields) - len(words)
}

// Artist is one artist a search or a lookup found.
type Artist struct {
	ID   string
	Name string
	// Disambiguation tells apart artists of one name, as "US rapper" does.
	Disambiguation string
	// Type is Person, Group, Orchestra and the like; Country its ISO code.
	Type, Country string
	// Aliases are the other names the artist is known by.
	Aliases []string
	// Score is the search's own relevance, 0 to 100; 0 outside a search.
	Score int
}

type artistJSON struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Disambiguation string `json:"disambiguation"`
	Type           string `json:"type"`
	Country        string `json:"country"`
	Score          int    `json:"score"`
	Aliases        []struct {
		Name string `json:"name"`
	} `json:"aliases"`
}

func (a artistJSON) artist() Artist {
	artist := Artist{ID: a.ID, Name: a.Name, Disambiguation: a.Disambiguation, Type: a.Type, Country: a.Country, Score: a.Score}
	for _, alias := range a.Aliases {
		artist.Aliases = append(artist.Aliases, alias.Name)
	}
	return artist
}

// SearchArtists finds the artists whose name is, or holds, name.
func (s *Service) SearchArtists(ctx context.Context, name string) ([]Artist, error) {
	return s.searchArtists(ctx, `artist:"`+Escape(name)+`"`)
}

// SearchArtistsByAlias finds the artists known by name, one of their other
// names: the service calls "Los Enanitos Verdes" Enanitos Verdes, and a
// search of names does not read the others.
func (s *Service) SearchArtistsByAlias(ctx context.Context, name string) ([]Artist, error) {
	return s.searchArtists(ctx, `alias:"`+Escape(name)+`"`)
}

func (s *Service) searchArtists(ctx context.Context, search string) ([]Artist, error) {
	query := url.Values{"query": {search}, "limit": {strconv.Itoa(artistSearchLimit)}}
	var body struct {
		Artists []artistJSON `json:"artists"`
	}
	err := s.get(ctx, "artist", query, &body)
	if err != nil {
		return nil, err
	}
	artists := make([]Artist, 0, len(body.Artists))
	for _, found := range body.Artists {
		artists = append(artists, found.artist())
	}
	return artists, nil
}

// Artist looks an artist up by id.
func (s *Service) Artist(ctx context.Context, id string) (Artist, error) {
	var body artistJSON
	err := s.get(ctx, "artist/"+url.PathEscape(id), url.Values{"inc": {"aliases"}}, &body)
	if err != nil {
		return Artist{}, err
	}
	return body.artist(), nil
}

// ReleaseGroup is one album, single or EP a search found, across all its
// editions.
type ReleaseGroup struct {
	ID               string
	Title            string
	PrimaryType      string
	SecondaryTypes   []string
	FirstReleaseDate string
	Credits          []Credit
	// ReleaseCount is how many releases the group has: a well-known album
	// has many editions, so it ranks equal matches.
	ReleaseCount int
	// Score is the search's own relevance, 0 to 100.
	Score int
}

// CreditName is the group's artist credit as the service writes it, every
// name with its join phrase.
func (g ReleaseGroup) CreditName() string {
	return creditName(g.Credits)
}

// SearchReleaseGroups finds the release groups titled title by artist; an
// empty artist searches by title alone.
func (s *Service) SearchReleaseGroups(ctx context.Context, title, artist string) ([]ReleaseGroup, error) {
	query := `releasegroup:"` + Escape(title) + `"`
	if artist != "" {
		query += ` AND artist:"` + Escape(artist) + `"`
	}
	return s.searchReleaseGroups(ctx, query)
}

// SearchReleaseGroupsText finds the release groups whose title or artist
// holds the words of text, for a search typed as "artist album".
func (s *Service) SearchReleaseGroupsText(ctx context.Context, text string) ([]ReleaseGroup, error) {
	return s.searchReleaseGroups(ctx, Escape(text))
}

func (s *Service) searchReleaseGroups(ctx context.Context, query string) ([]ReleaseGroup, error) {
	var body struct {
		Groups []struct {
			ID               string       `json:"id"`
			Title            string       `json:"title"`
			PrimaryType      string       `json:"primary-type"`
			SecondaryTypes   []string     `json:"secondary-types"`
			FirstReleaseDate string       `json:"first-release-date"`
			Count            int          `json:"count"`
			Score            int          `json:"score"`
			ArtistCredit     []creditJSON `json:"artist-credit"`
		} `json:"release-groups"`
	}
	err := s.get(ctx, "release-group", url.Values{"query": {query}, "limit": {strconv.Itoa(groupSearchLimit)}}, &body)
	if err != nil {
		return nil, err
	}
	groups := make([]ReleaseGroup, 0, len(body.Groups))
	for _, found := range body.Groups {
		groups = append(groups, ReleaseGroup{
			ID:               found.ID,
			Title:            found.Title,
			PrimaryType:      found.PrimaryType,
			SecondaryTypes:   found.SecondaryTypes,
			FirstReleaseDate: found.FirstReleaseDate,
			Credits:          credits(found.ArtistCredit),
			ReleaseCount:     found.Count,
			Score:            found.Score,
		})
	}
	return groups, nil
}

// luceneSpecial is every character the search syntax gives a meaning.
const luceneSpecial = `+-&|!(){}[]^"~*?:\/`

// Escape escapes the search syntax's special characters in s.
func Escape(s string) string {
	var escaped strings.Builder
	for _, r := range s {
		if strings.ContainsRune(luceneSpecial, r) {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(r)
	}
	return escaped.String()
}

// get sends one request and decodes the answer into out.
func (s *Service) get(ctx context.Context, path string, query url.Values, out any) error {
	query.Set("fmt", "json")
	return s.client.http.GetJSON(ctx, s.pacer, "musicbrainz "+path, s.base+path+"?"+query.Encode(), out)
}

type releaseListJSON struct {
	Releases []releaseJSON `json:"releases"`
}

func (l releaseListJSON) list() []Release {
	releases := make([]Release, 0, len(l.Releases))
	for _, release := range l.Releases {
		releases = append(releases, release.release())
	}
	return releases
}

type releaseJSON struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Status       string       `json:"status"`
	Date         string       `json:"date"`
	Score        int          `json:"score"`
	TrackCount   int          `json:"track-count"`
	ArtistCredit []creditJSON `json:"artist-credit"`
	ReleaseGroup struct {
		ID             string   `json:"id"`
		PrimaryType    string   `json:"primary-type"`
		SecondaryTypes []string `json:"secondary-types"`
	} `json:"release-group"`
	Media []struct {
		TrackCount int `json:"track-count"`
	} `json:"media"`
}

func (r releaseJSON) release() Release {
	release := Release{
		ID:             r.ID,
		Title:          r.Title,
		Status:         r.Status,
		Date:           r.Date,
		GroupID:        r.ReleaseGroup.ID,
		PrimaryType:    r.ReleaseGroup.PrimaryType,
		SecondaryTypes: r.ReleaseGroup.SecondaryTypes,
		TrackCount:     r.TrackCount,
		Score:          r.Score,
	}
	// A lookup reports tracks per medium only; a search reports both.
	if len(r.Media) > 0 {
		release.TrackCount = 0
		for _, medium := range r.Media {
			release.TrackCount += medium.TrackCount
		}
	}
	release.Credits = credits(r.ArtistCredit)
	return release
}
