package spotify

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// spotifyAlbumTracksPageLimit is the most tracks one album-tracks request
// returns.
const spotifyAlbumTracksPageLimit = 50

func (c *Client) SearchAlbums(ctx context.Context, title string) ([]SimpleAlbum, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("album title is required")
	}

	ctx, cancel := spotifyRequestContext(ctx)
	defer cancel()

	results, err := c.search(ctx, title, "album", spotifyAlbumRequestSearchLimit)
	if err != nil {
		return nil, fmt.Errorf("spotify album search failed: %w", err)
	}
	if results.Albums == nil {
		return []SimpleAlbum{}, nil
	}

	return results.Albums.Items, nil
}

// SearchAlbumsByArtist runs a field search for albums titled title by
// artist, or by anyone when artist is blank, best results first.
func (c *Client) SearchAlbumsByArtist(ctx context.Context, title, artist string) ([]SimpleAlbum, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("album title is required")
	}

	ctx, cancel := spotifyRequestContext(ctx)
	defer cancel()

	query := fmt.Sprintf("album:\"%s\"", sanitizeSpotifySearchQueryValue(title))
	artist = strings.TrimSpace(artist)
	if artist != "" {
		query += fmt.Sprintf(" artist:\"%s\"", sanitizeSpotifySearchQueryValue(artist))
	}
	results, err := c.search(ctx, query, "album", spotifyAlbumSearchLimit)
	if err != nil {
		return nil, fmt.Errorf("spotify album search failed: %w", err)
	}
	if results.Albums == nil {
		return []SimpleAlbum{}, nil
	}
	return results.Albums.Items, nil
}

// GetAlbum loads an album by id with every page of its track list.
func (c *Client) GetAlbum(ctx context.Context, id ID) (*FullAlbum, error) {
	ctx, cancel := spotifyRequestContext(ctx)
	defer cancel()

	albumURL := spotifyAPIBaseURL + "/albums/" + url.PathEscape(id.String())
	var details albumDetails
	err := c.getJSON(ctx, albumURL, &details)
	if err != nil {
		return nil, fmt.Errorf("spotify album lookup failed: %w", err)
	}

	tracks := details.Tracks.Items
	total := int(details.Tracks.Total)
	for len(tracks) < total {
		params := url.Values{
			"limit":  {strconv.Itoa(spotifyAlbumTracksPageLimit)},
			"offset": {strconv.Itoa(len(tracks))},
		}
		var page trackPage
		err = c.getJSON(ctx, albumURL+"/tracks?"+params.Encode(), &page)
		if err != nil {
			return nil, fmt.Errorf("spotify album tracks failed: %w", err)
		}
		// An empty page means the total overstated the list; stop rather than
		// ask for the same offset forever.
		if len(page.Items) == 0 {
			break
		}
		tracks = append(tracks, page.Items...)
	}

	return &FullAlbum{SimpleAlbum: details.SimpleAlbum, Tracks: tracks}, nil
}
