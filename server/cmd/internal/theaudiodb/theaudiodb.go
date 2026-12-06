// Package theaudiodb reads artist photos, backgrounds and biographies from
// TheAudioDB (https://www.theaudiodb.com/free_music_api) by MusicBrainz id.
// Its public key needs no account; a personal key lifts the request limit.
package theaudiodb

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/providerhttp"
)

const (
	DefaultURL = "https://www.theaudiodb.com/api/v1/json/"
	PublicKey  = "123"
	// The service allows 30 requests a minute on the public key and 100 on a
	// personal one.
	publicSpacing   = 2 * time.Second
	personalSpacing = 600 * time.Millisecond
)

var errRejected = errors.New("theaudiodb artist: status 404 (is the API key valid?)")

type Artist struct {
	Thumb     string
	Fanart    string
	Biography string
}

type Client struct {
	http *providerhttp.Client
	base string

	mu     sync.Mutex
	pacers map[string]*providerhttp.Pacer
}

func New() *Client {
	return &Client{http: providerhttp.New(), base: DefaultURL, pacers: make(map[string]*providerhttp.Pacer)}
}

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

type Service struct {
	client *Client
	key    string
	pacer  *providerhttp.Pacer
}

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
	// The service answers a key it does not accept with a 404, so a 404 is a
	// failure: taken for an unknown artist, a mistyped key would clear every
	// artist's photo and biography.
	if errors.Is(err, providerhttp.ErrNotFound) {
		return Artist{}, errRejected
	}
	if err != nil {
		return Artist{}, err
	}
	if len(body.Artists) == 0 {
		return Artist{}, providerhttp.ErrNotFound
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
