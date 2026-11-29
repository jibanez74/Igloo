// Package musicbrainz reads releases from the keyless MusicBrainz web service
// (https://musicbrainz.org/doc/MusicBrainz_API): a release by id, the
// releases of a release group, and a release search. The service answers a
// client that sends requests faster than it allows with 503, so requests to
// one host are paced and refused ones retried after a growing wait.
package musicbrainz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/helpers"
)

const (
	// DefaultURL is the official service; a mirror takes its place through
	// the musicbrainz_url setting.
	DefaultURL = "https://musicbrainz.org"
	// The service asks every client to name itself and give a contact.
	userAgent = "Igloo/0.1.0 ( https://github.com/jibanez74/Igloo )"
	// MaxRefusals is how many refusals in a row (503 or 429) one request
	// takes before it gives up with ErrUnavailable.
	MaxRefusals = 8
	// officialSpacing is the official service's limit of one request a
	// second; a mirror sets its own, so requests to one are not spaced.
	officialSpacing = time.Second
	// A refusal waits refusalWaitStart, then twice as long each time up to
	// refusalWaitMax, or as long as its Retry-After asks up to
	// retryAfterMax; each answered request halves the wait.
	refusalWaitStart = 3 * time.Second
	refusalWaitMax   = 60 * time.Second
	retryAfterMax    = 5 * time.Minute
	// searchLimit is how many releases a search returns; the edition the
	// library holds is often not the first.
	searchLimit = 25
	// groupReleaseLimit is the most releases of a group one browse reads,
	// the service's cap for a page.
	groupReleaseLimit = 100
	releaseIncludes   = "artist-credits+release-groups+media"
)

var (
	// ErrNotFound is the service's answer for an id it does not know.
	ErrNotFound = errors.New("musicbrainz: not found")
	// ErrUnavailable is a request the service refused MaxRefusals times in a
	// row: it is overloaded or limits this client, and more requests now
	// only lengthen its wait.
	ErrUnavailable = errors.New("musicbrainz: the service keeps refusing requests")
)

// Client paces requests to each host it is given. It is long-lived, so the
// wait a host's refusals built up outlasts one pass; it is safe for
// concurrent use.
type Client struct {
	httpClient *http.Client
	userAgent  string
	// The durations are fields so tests can shorten them.
	officialSpacing, refusalWaitStart, refusalWaitMax, retryAfterMax time.Duration

	mu     sync.Mutex
	pacers map[string]*pacer
}

// New returns a client with the service's limits.
func New() *Client {
	return &Client{
		httpClient:       &http.Client{Timeout: helpers.PROVIDER_HTTP_TIMEOUT},
		userAgent:        userAgent,
		officialSpacing:  officialSpacing,
		refusalWaitStart: refusalWaitStart,
		refusalWaitMax:   refusalWaitMax,
		retryAfterMax:    retryAfterMax,
		pacers:           make(map[string]*pacer),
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
		p = &pacer{}
		if host == "musicbrainz.org" || strings.HasSuffix(host, ".musicbrainz.org") {
			p.spacing = c.officialSpacing
		}
		c.pacers[host] = p
	}
	return &Service{client: c, base: strings.TrimSuffix(baseURL, "/") + "/ws/2/", pacer: p}
}

// NormalizeBaseURL checks a service URL, an http or https address with no
// query, and returns it without the trailing slash.
func NormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("musicbrainz url: %w", err)
	}
	validScheme := parsed.Scheme == "http" || parsed.Scheme == "https"
	if !validScheme || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return "", errors.New("musicbrainz url: want an http or https address with no query")
	}
	return trimmed, nil
}

// ReleaseURL is the release's page on the official site, whatever service the
// library reads from.
func ReleaseURL(id string) string {
	return DefaultURL + "/release/" + id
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

// Credit is one artist of a release's credit, in order.
type Credit struct {
	Name       string
	ArtistID   string
	JoinPhrase string
}

// CreditName is the credit as the release shows it.
func (r Release) CreditName() string {
	var name strings.Builder
	for _, credit := range r.Credits {
		name.WriteString(credit.Name)
		name.WriteString(credit.JoinPhrase)
	}
	return name.String()
}

// Service is the client bound to one service URL.
type Service struct {
	client *Client
	base   string
	pacer  *pacer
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

// SearchReleases finds the releases titled title by artist; an empty artist
// searches by title alone.
func (s *Service) SearchReleases(ctx context.Context, title, artist string) ([]Release, error) {
	query := `release:"` + Escape(title) + `"`
	if artist != "" {
		query += ` AND artist:"` + Escape(artist) + `"`
	}
	var body releaseListJSON
	err := s.get(ctx, "release", url.Values{"query": {query}, "limit": {strconv.Itoa(searchLimit)}}, &body)
	if err != nil {
		return nil, err
	}
	return body.list(), nil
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

// get sends one request, as often as the service refuses it up to
// MaxRefusals, and decodes the answer into out.
func (s *Service) get(ctx context.Context, path string, query url.Values, out any) error {
	query.Set("fmt", "json")
	endpoint := s.base + path + "?" + query.Encode()
	for refusals := 0; ; {
		err := s.pacer.wait(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", s.client.userAgent)
		req.Header.Set("Accept", "application/json")
		resp, err := s.client.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("musicbrainz %s: %w", path, err)
		}
		refused := resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests
		if refused {
			retryAfter := retryAfterOf(resp.Header.Get("Retry-After"))
			resp.Body.Close()
			refusals++
			s.pacer.refused(retryAfter, s.client)
			if refusals >= MaxRefusals {
				return ErrUnavailable
			}
			continue
		}
		s.pacer.answered()
		err = decode(resp, path, out)
		resp.Body.Close()
		return err
	}
}

func decode(resp *http.Response, path string, out any) error {
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return ErrNotFound
	default:
		return fmt.Errorf("musicbrainz %s: status %d", path, resp.StatusCode)
	}
	err := json.NewDecoder(resp.Body).Decode(out)
	if err != nil {
		return fmt.Errorf("musicbrainz %s: decode response: %w", path, err)
	}
	return nil
}

// retryAfterOf reads a Retry-After header, seconds or an HTTP date; a past
// date or nothing is 0.
func retryAfterOf(value string) time.Duration {
	value = strings.TrimSpace(value)
	seconds, err := strconv.Atoi(value)
	if err == nil {
		return time.Duration(max(seconds, 0)) * time.Second
	}
	date, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	return max(time.Until(date), 0)
}

// pacer spaces one host's requests: by its spacing, and after a refusal by a
// wait that grows with each one.
type pacer struct {
	spacing time.Duration

	mu       sync.Mutex
	lastSent time.Time
	penalty  time.Duration
}

// wait holds a request until the spacing and the wait since the previous one
// have passed. Requests to the host go one at a time.
func (p *pacer) wait(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delay := time.Until(p.lastSent.Add(max(p.spacing, p.penalty)))
	if delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	p.lastSent = time.Now()
	return nil
}

func (p *pacer) refused(retryAfter time.Duration, c *Client) {
	p.mu.Lock()
	defer p.mu.Unlock()
	next := c.refusalWaitStart
	if p.penalty >= c.refusalWaitStart {
		next = min(2*p.penalty, c.refusalWaitMax)
	}
	p.penalty = max(next, min(retryAfter, c.retryAfterMax))
	// The wait counts from the refusal, not from when the request left.
	p.lastSent = time.Now()
}

// answered shrinks the wait refusals built up, so the pace recovers
// gradually rather than returning straight to the rate that was refused.
func (p *pacer) answered() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.penalty /= 2
	if p.penalty < p.spacing {
		p.penalty = 0
	}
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
	ID           string `json:"id"`
	Title        string `json:"title"`
	Status       string `json:"status"`
	Date         string `json:"date"`
	Score        int    `json:"score"`
	TrackCount   int    `json:"track-count"`
	ArtistCredit []struct {
		Name       string `json:"name"`
		JoinPhrase string `json:"joinphrase"`
		Artist     struct {
			ID string `json:"id"`
		} `json:"artist"`
	} `json:"artist-credit"`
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
	for _, credit := range r.ArtistCredit {
		release.Credits = append(release.Credits, Credit{Name: credit.Name, ArtistID: credit.Artist.ID, JoinPhrase: credit.JoinPhrase})
	}
	return release
}
