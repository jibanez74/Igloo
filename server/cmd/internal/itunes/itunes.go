// Package itunes resolves Apple catalog ids through the keyless iTunes Lookup
// API, and reads those ids from the iTunes metadata of purchased MP4 files.
package itunes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/providerhttp"
)

const (
	lookupURL    = "https://itunes.apple.com/lookup"
	storefront   = "us"
	MaxLookupIDs = 50
	// The API's default is 50 and 200 is its cap.
	albumTrackLimit = 200
	// The API documents roughly 20 calls a minute.
	requestSpacing = 3 * time.Second
	artworkSize    = "640x640bb"
)

type Client struct {
	baseURL    string
	httpClient *http.Client
	pacer      providerhttp.Pacer
}

func New() *Client {
	return &Client{
		baseURL:    lookupURL,
		httpClient: &http.Client{Timeout: helpers.PROVIDER_HTTP_TIMEOUT},
		pacer:      providerhttp.Pacer{Spacing: requestSpacing},
	}
}

type Album struct {
	ID            int64
	Name          string
	ArtistName    string
	TrackCount    int
	ArtworkURL100 string
	Tracks        map[int64]Track
}

type Track struct {
	Explicit bool
}

// The catalog reports every collection as an album; singles and EPs are told
// apart by the title suffix.
func (a Album) Type() string {
	single := strings.HasSuffix(a.Name, " - Single") || strings.HasSuffix(a.Name, " - EP")
	switch {
	case single:
		return "single"
	case a.ArtistName == "Various Artists":
		return "compilation"
	}
	return "album"
}

// 640x640, the size of the covers taken from Spotify. Artwork URLs encode
// their size, so the 100px URL is resized in place.
func (a Album) CoverURL() string {
	return strings.Replace(a.ArtworkURL100, "100x100bb", artworkSize, 1)
}

func AlbumURL(id int64) string {
	return "https://music.apple.com/" + storefront + "/album/" + strconv.FormatInt(id, 10)
}

// No credentials, so nothing is fatal; throttling and outages are transient.
func ProviderFailure(err error) (fatal, transient bool) {
	return false, err != nil
}

type lookupResponse struct {
	Results []lookupResult `json:"results"`
}

type lookupResult struct {
	WrapperType       string `json:"wrapperType"`
	CollectionID      int64  `json:"collectionId"`
	CollectionName    string `json:"collectionName"`
	ArtistName        string `json:"artistName"`
	TrackCount        int    `json:"trackCount"`
	ArtworkURL100     string `json:"artworkUrl100"`
	TrackID           int64  `json:"trackId"`
	TrackExplicitness string `json:"trackExplicitness"`
}

// An id the catalog no longer lists is absent: the API answers it with no
// result rather than an error.
func (c *Client) LookupAlbums(ctx context.Context, ids []int64) (map[int64]Album, error) {
	if len(ids) == 0 {
		return map[int64]Album{}, nil
	}
	if len(ids) > MaxLookupIDs {
		return nil, fmt.Errorf("itunes lookup: %d ids exceed the limit of %d", len(ids), MaxLookupIDs)
	}
	idList := make([]string, len(ids))
	for i, id := range ids {
		idList[i] = strconv.FormatInt(id, 10)
	}
	query := url.Values{
		"id":      {strings.Join(idList, ",")},
		"entity":  {"song"},
		"limit":   {strconv.Itoa(albumTrackLimit)},
		"country": {storefront},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	err = c.pacer.Wait(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("itunes lookup: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("itunes lookup: status %d", resp.StatusCode)
	}
	var body lookupResponse
	err = json.NewDecoder(resp.Body).Decode(&body)
	if err != nil {
		return nil, fmt.Errorf("itunes lookup: decode response: %w", err)
	}

	albums := make(map[int64]Album, len(ids))
	for _, result := range body.Results {
		if result.WrapperType != "collection" {
			continue
		}
		albums[result.CollectionID] = Album{
			ID:            result.CollectionID,
			Name:          result.CollectionName,
			ArtistName:    result.ArtistName,
			TrackCount:    result.TrackCount,
			ArtworkURL100: result.ArtworkURL100,
			Tracks:        make(map[int64]Track),
		}
	}
	for _, result := range body.Results {
		album, listed := albums[result.CollectionID]
		if result.WrapperType != "track" || !listed {
			continue
		}
		album.Tracks[result.TrackID] = Track{Explicit: result.TrackExplicitness == "explicit"}
	}
	return albums, nil
}
