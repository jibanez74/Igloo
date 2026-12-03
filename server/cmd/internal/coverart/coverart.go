// Package coverart reads album covers from the keyless Cover Art Archive
// (https://musicbrainz.org/doc/Cover_Art_Archive/API), which keeps the art of
// MusicBrainz releases.
package coverart

import (
	"context"
	"net/url"
	"strings"

	"igloo/cmd/internal/providerhttp"
)

// DefaultURL is the archive's service.
const DefaultURL = "https://coverartarchive.org"

// ErrNotFound is the archive's answer for a release group with no front
// cover.
var ErrNotFound = providerhttp.ErrNotFound

// Client reads the archive at its base URL. It is safe for concurrent use.
type Client struct {
	http  *providerhttp.Client
	pacer *providerhttp.Pacer
	base  string
}

// New returns a client of the archive at DefaultURL. The archive sets no
// request limit, and the worker's requests go one at a time.
func New() *Client {
	return &Client{http: providerhttp.New(), pacer: &providerhttp.Pacer{}, base: DefaultURL}
}

// GroupFront returns the 500 pixel image of the release group's front cover:
// the cover of the release the archive picks for the group.
func (c *Client) GroupFront(ctx context.Context, groupID string) (string, error) {
	var body struct {
		Images []struct {
			Front      bool              `json:"front"`
			Image      string            `json:"image"`
			Thumbnails map[string]string `json:"thumbnails"`
		} `json:"images"`
	}
	err := c.http.GetJSON(ctx, c.pacer, "cover art archive release-group", c.base+"/release-group/"+url.PathEscape(groupID), &body)
	if err != nil {
		return "", err
	}
	for _, image := range body.Images {
		if !image.Front {
			continue
		}
		for _, candidate := range []string{image.Thumbnails["500"], image.Thumbnails["large"], image.Image} {
			if candidate != "" {
				return secure(candidate), nil
			}
		}
	}
	return "", ErrNotFound
}

// secure asks for the archive's https address: its answers still name
// http ones, which a page served over https would not load.
func secure(raw string) string {
	rest, ok := strings.CutPrefix(raw, "http://")
	if !ok {
		return raw
	}
	return "https://" + rest
}

// GroupThumbURL is the address of the 250 pixel image of the release group's
// front cover, for a browser to load. It costs no request; a group with no
// front cover answers it with 404.
func GroupThumbURL(groupID string) string {
	return DefaultURL + "/release-group/" + url.PathEscape(groupID) + "/front-250"
}
