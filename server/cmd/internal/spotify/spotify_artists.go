package spotify

import (
	"context"
	"strings"
)

func (c *Client) SearchArtistByName(ctx context.Context, artistName string) (*FullArtist, error) {
	artistName = strings.TrimSpace(artistName)
	if artistName == "" {
		return nil, newMatchError(MatchDebugInfo{
			Lookup:    lookupArtist,
			Input:     artistName,
			Strategy:  strategyArtistSearch,
			Reason:    MatchReasonEmptyQuery,
			Threshold: spotifyArtistThreshold,
		}, nil)
	}

	ctx, cancel := spotifyRequestContext(ctx)
	defer cancel()

	results, err := c.search(ctx, artistName, "artist", spotifyArtistSearchLimit)
	if err != nil {
		return nil, newMatchError(MatchDebugInfo{
			Lookup:      lookupArtist,
			Input:       artistName,
			SearchQuery: artistName,
			Strategy:    strategyArtistSearch,
			Reason:      MatchReasonSearchFailed,
			Threshold:   spotifyArtistThreshold,
		}, err)
	}

	// No artists page reads as no results, which selectBestArtistMatch reports.
	var artists []FullArtist
	if results.Artists != nil {
		artists = results.Artists.Items
	}
	returned, info := selectBestArtistMatch(artistName, artists, strategyArtistSearch)
	if returned == nil {
		return nil, newMatchError(info, nil)
	}

	return returned, nil
}
