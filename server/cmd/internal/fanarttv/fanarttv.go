// Package fanarttv reads artist photos and backgrounds, and album covers,
// from fanart.tv (https://fanart.tv/api-docs/music-api/) by MusicBrainz id.
// It needs an API key, which the fanarttv_key setting holds.
package fanarttv

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/providerhttp"
)

const (
	DefaultURL = "https://webservice.fanart.tv/v3/music/"
	spacing    = 250 * time.Millisecond
)

type image struct {
	URL   string `json:"url"`
	Likes string `json:"likes"`
}

func best(images []image) string {
	chosen, chosenLikes := "", -1
	for _, img := range images {
		likes, _ := strconv.Atoi(img.Likes)
		if strings.TrimSpace(img.URL) != "" && likes > chosenLikes {
			chosen, chosenLikes = strings.TrimSpace(img.URL), likes
		}
	}
	return chosen
}

type Artist struct {
	Thumb      string
	Background string
}

type Client struct {
	http  *providerhttp.Client
	pacer *providerhttp.Pacer
	base  string
}

func New() *Client {
	return &Client{http: providerhttp.New(), pacer: &providerhttp.Pacer{Spacing: spacing}, base: DefaultURL}
}

func (c *Client) Service(key string) *Service {
	return &Service{client: c, key: strings.TrimSpace(key)}
}

type Service struct {
	client *Client
	key    string
}

func (s *Service) get(ctx context.Context, name, path string, out any) error {
	endpoint := s.client.base + path + "?" + url.Values{"api_key": {s.key}}.Encode()
	return s.client.http.GetJSON(ctx, s.client.pacer, name, endpoint, out)
}

func (s *Service) Artist(ctx context.Context, mbid string) (Artist, error) {
	var body struct {
		Thumbs      []image `json:"artistthumb"`
		Backgrounds []image `json:"artistbackground"`
	}
	err := s.get(ctx, "fanart.tv artist", url.PathEscape(mbid), &body)
	if err != nil {
		return Artist{}, err
	}
	return Artist{Thumb: best(body.Thumbs), Background: best(body.Backgrounds)}, nil
}

func (s *Service) AlbumCover(ctx context.Context, groupID string) (string, error) {
	var body struct {
		Albums map[string]struct {
			Covers []image `json:"albumcover"`
		} `json:"albums"`
	}
	err := s.get(ctx, "fanart.tv album", "albums/"+url.PathEscape(groupID), &body)
	if err != nil {
		return "", err
	}
	return best(body.Albums[groupID].Covers), nil
}
