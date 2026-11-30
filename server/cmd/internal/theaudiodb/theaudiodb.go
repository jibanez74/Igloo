// Package theaudiodb reads artist photos, backgrounds and biographies from
// TheAudioDB (https://www.theaudiodb.com/free_music_api) by MusicBrainz id.
// Its public key needs no account; a personal key lifts the request limit.
package theaudiodb

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/providerhttp"
)

const (
	// DefaultURL is the service's API.
	DefaultURL = "https://www.theaudiodb.com/api/v1/json/"
	// PublicKey is the key the service gives every client without an account.
	PublicKey = "123"
	// The service allows 30 requests a minute on the public key and 100 on a
	// personal one.
	publicSpacing   = 2 * time.Second
	personalSpacing = 600 * time.Millisecond
)

// ErrNotFound is the service's answer for an artist it does not know.
var ErrNotFound = providerhttp.ErrNotFound

// Artist is what the service has for one artist; a field it lacks is "".
type Artist struct {
	Thumb     string
	Fanart    string
	Biography string
}

// Client paces the requests of each key it is given. It is long-lived, so a
// key's pace outlasts one pass; it is safe for concurrent use.
type Client struct {
	http *providerhttp.Client
	base string

	mu     sync.Mutex
	pacers map[string]*providerhttp.Pacer
}

func New() *Client {
	return &Client{http: providerhttp.New(), base: DefaultURL, pacers: make(map[string]*providerhttp.Pacer)}
}

// Service reads the service with key; a blank key is PublicKey.
func (c *Client) Service(key string) *Service {
	key = strings.TrimSpace(key)
	if key == "" {
		key = PublicKey
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pacers[key]
	if p == nil {
		p = &providerhttp.Pacer{Spacing: personalSpacing}
		if key == PublicKey {
			p.Spacing = publicSpacing
		}
		c.pacers[key] = p
	}
	return &Service{client: c, key: key, pacer: p}
}

// Service is the client bound to one key.
type Service struct {
	client *Client
	key    string
	pacer  *providerhttp.Pacer
}

// Artist looks the artist up by its MusicBrainz id.
func (s *Service) Artist(ctx context.Context, mbid string) (Artist, error) {
	var body struct {
		Artists []struct {
			Thumb       string `json:"strArtistThumb"`
			Fanart      string `json:"strArtistFanart"`
			Biography   string `json:"strBiography"`
			BiographyEN string `json:"strBiographyEN"`
		} `json:"artists"`
	}
	endpoint := s.client.base + url.PathEscape(s.key) + "/artist-mb.php?" + url.Values{"i": {mbid}}.Encode()
	err := s.client.http.GetJSON(ctx, s.pacer, "theaudiodb artist", endpoint, &body)
	if err != nil {
		return Artist{}, err
	}
	// The service answers an id it does not know with no artists.
	if len(body.Artists) == 0 {
		return Artist{}, ErrNotFound
	}
	found := body.Artists[0]
	biography := strings.TrimSpace(found.BiographyEN)
	if biography == "" {
		biography = strings.TrimSpace(found.Biography)
	}
	return Artist{
		Thumb:     strings.TrimSpace(found.Thumb),
		Fanart:    strings.TrimSpace(found.Fanart),
		Biography: biography,
	}, nil
}
