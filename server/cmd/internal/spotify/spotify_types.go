package spotify

import (
	"encoding/json"
	"time"
)

// Popularity, followers, genres and labels are not decoded: Spotify stopped
// sending them to Development Mode apps in February 2026.

const spotifyOpenURL = "https://open.spotify.com"

type ID string

func (id ID) String() string {
	return string(id)
}

type Numeric int

func (n *Numeric) UnmarshalJSON(data []byte) error {
	var value float64
	err := json.Unmarshal(data, &value)
	if err != nil {
		return err
	}

	*n = Numeric(int(value))
	return nil
}

type Image struct {
	URL string `json:"url"`
}

type SimpleArtist struct {
	ID   ID     `json:"id"`
	Name string `json:"name"`
}

type FullArtist struct {
	SimpleArtist
	Images []Image `json:"images"`
}

type SimpleAlbum struct {
	ID                   ID                `json:"id"`
	Name                 string            `json:"name"`
	Artists              []SimpleArtist    `json:"artists"`
	AlbumType            string            `json:"album_type"`
	Images               []Image           `json:"images"`
	ExternalURLs         map[string]string `json:"external_urls"`
	ReleaseDate          string            `json:"release_date"`
	ReleaseDatePrecision string            `json:"release_date_precision"`
	TotalTracks          Numeric           `json:"total_tracks"`
}

func (a SimpleAlbum) ReleaseDateTime() time.Time {
	layout := "2006"
	switch a.ReleaseDatePrecision {
	case "day":
		layout = time.DateOnly
	case "month":
		layout = "2006-01"
	}

	date, err := time.Parse(layout, a.ReleaseDate)
	if err != nil {
		return time.Time{}
	}

	placeholderYear := date.Year() == 0
	if placeholderYear {
		return time.Time{}
	}

	return date
}

type FullAlbum struct {
	SimpleAlbum
	Tracks []SimpleTrack
}

type SimpleTrack struct {
	ID          ID      `json:"id"`
	Name        string  `json:"name"`
	DiscNumber  Numeric `json:"disc_number"`
	TrackNumber Numeric `json:"track_number"`
	Duration    Numeric `json:"duration_ms"`
	Explicit    bool    `json:"explicit"`
}

type trackPage struct {
	Items []SimpleTrack `json:"items"`
	Total Numeric       `json:"total"`
}

type albumDetails struct {
	SimpleAlbum
	Tracks trackPage `json:"tracks"`
}

type FullTrack struct {
	ID           ID                `json:"id"`
	Name         string            `json:"name"`
	Artists      []SimpleArtist    `json:"artists"`
	Album        SimpleAlbum       `json:"album"`
	Duration     Numeric           `json:"duration_ms"`
	ExternalURLs map[string]string `json:"external_urls"`
}

// A page Spotify did not return stays nil, distinct from a page with no items.
type searchResult struct {
	Artists *struct {
		Items []FullArtist `json:"items"`
	} `json:"artists"`
	Albums *struct {
		Items []SimpleAlbum `json:"items"`
	} `json:"albums"`
	Tracks *struct {
		Items []FullTrack `json:"items"`
	} `json:"tracks"`
}

func FirstImageURL(images []Image) string {
	if len(images) == 0 {
		return ""
	}
	return images[0].URL
}

func AlbumURL(id string) string {
	return spotifyOpenURL + "/album/" + id
}

func ArtistURL(id string) string {
	return spotifyOpenURL + "/artist/" + id
}
