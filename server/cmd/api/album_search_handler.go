package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"igloo/cmd/internal/coverart"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner"
	"igloo/cmd/internal/spotify"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	albumSearchProviderMusicBrainz = "musicbrainz"
	albumSearchProviderSpotify     = "spotify"
	// albumSearchLimit is the most albums one search returns.
	albumSearchLimit = 10
	// albumSearchBudget bounds each provider's part of a search, so a
	// refusing MusicBrainz still leaves Spotify time to answer.
	albumSearchBudget = 10 * time.Second
)

// albumSearchRequest is the Request Album picker's search: a title, and the
// artist when the person knows it.
type albumSearchRequest struct {
	Title  string `json:"title"`
	Artist string `json:"artist"`
}

// readAlbumSearch reads an albumSearchRequest, trimmed, and answers 400 for
// a bad body or a blank title.
func readAlbumSearch(w http.ResponseWriter, r *http.Request) (title, artist string, ok bool) {
	var payload albumSearchRequest
	err := helpers.ReadJSON(w, r, &payload)
	if err != nil {
		helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
		return "", "", false
	}
	title, artist = strings.TrimSpace(payload.Title), strings.TrimSpace(payload.Artist)
	if title == "" {
		helpers.ErrorJSON(w, errors.New("title is required"), http.StatusBadRequest)
		return "", "", false
	}
	return title, artist, true
}

// albumSearchResult is one album the picker offers: a MusicBrainz release
// group, or a Spotify album when MusicBrainz found nothing.
type albumSearchResult struct {
	Provider    string   `json:"provider"`
	ProviderID  string   `json:"provider_id"`
	ProviderURL string   `json:"provider_url"`
	Title       string   `json:"title"`
	ArtistNames []string `json:"artist_names"`
	ReleaseDate string   `json:"release_date"`
	AlbumType   string   `json:"album_type"`
	// TotalTracks is Spotify's count; a release group's editions differ.
	TotalTracks      *int   `json:"total_tracks,omitempty"`
	CoverURL         string `json:"cover_url"`
	AlreadyInLibrary bool   `json:"already_in_library"`
	LibraryAlbumID   *int64 `json:"library_album_id,omitempty"`

	// credit is the whole artist credit, join phrases included, as a file's
	// album artist tag would hold it.
	credit string
}

// albumSearchMusicBrainz is the MusicBrainz service the search uses, or nil
// while the settings turn MusicBrainz off.
func (app *Application) albumSearchMusicBrainz() *musicbrainz.Service {
	settings := app.CurrentSettings()
	if !settings.EnableMusicbrainz || app.MusicBrainz == nil {
		return nil
	}
	return app.MusicBrainz.Service(settings.MusicbrainzUrl)
}

// GetAlbumSearchStatus says whether Request Album can search: MusicBrainz is
// on, or Spotify has credentials.
func (app *Application) GetAlbumSearchStatus(w http.ResponseWriter, r *http.Request) {
	available := app.albumSearchMusicBrainz() != nil || app.currentSpotify() != nil
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"available": available}})
}

// SearchAlbumsToRequest backs the Request Album picker. MusicBrainz answers
// first; Spotify, when it has credentials, answers only when MusicBrainz
// found nothing or failed. Each result says whether the library already holds
// the album.
func (app *Application) SearchAlbumsToRequest(w http.ResponseWriter, r *http.Request) {
	mb, sp := app.albumSearchMusicBrainz(), app.currentSpotify()
	if mb == nil && sp == nil {
		helpers.ErrorJSON(w, errors.New("album search is unavailable"), http.StatusServiceUnavailable)
		return
	}

	title, artist, ok := readAlbumSearch(w, r)
	if !ok {
		return
	}

	var results []albumSearchResult
	var err error
	answered := false
	if mb != nil {
		results, err = searchMusicBrainzAlbums(r.Context(), mb, title, artist)
		if err != nil {
			app.Logger.Warn("musicbrainz album search failed", "error", err, "title", title)
		}
		answered = err == nil
	}
	if len(results) == 0 && sp != nil && r.Context().Err() == nil {
		results, err = searchSpotifyAlbums(r.Context(), sp, title, artist)
		if err != nil {
			app.Logger.Warn("spotify album search failed", "error", err, "title", title)
		}
		answered = answered || err == nil
	}
	// No provider answered: saying "no matches" would be wrong.
	if !answered {
		helpers.ErrorJSON(w, errors.New("album search failed"), http.StatusBadGateway)
		return
	}

	err = app.markLibraryAlbums(r.Context(), results)
	if err != nil {
		app.serverError(w, err, "failed to look up album search results in the library", "failed to look up album search results")
		return
	}
	if results == nil {
		results = []albumSearchResult{}
	}
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"results": results}})
}

// searchMusicBrainzAlbums finds the release groups titled title, by artist
// when it is given; with no artist, a search that finds none reads the title
// as free text, for one typed as "artist album". Its requests go before the
// music worker's. The service orders equal matches by nothing a person would, so
// a group with more editions, a better-known album, comes first among them.
func searchMusicBrainzAlbums(ctx context.Context, mb *musicbrainz.Service, title, artist string) ([]albumSearchResult, error) {
	ctx, cancel := context.WithTimeout(providerhttp.WithPriority(ctx), albumSearchBudget)
	defer cancel()
	groups, err := mb.SearchReleaseGroups(ctx, title, artist)
	if err == nil && len(groups) == 0 && artist == "" {
		groups, err = mb.SearchReleaseGroupsText(ctx, title)
	}
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(groups, func(a, b musicbrainz.ReleaseGroup) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(b.ReleaseCount, a.ReleaseCount))
	})

	results := make([]albumSearchResult, 0, min(len(groups), albumSearchLimit))
	for _, group := range groups {
		if len(results) == albumSearchLimit {
			break
		}
		if group.ID == "" {
			continue
		}
		names := []string{}
		for _, credit := range group.Credits {
			if name := strings.TrimSpace(credit.Name); name != "" {
				names = append(names, name)
			}
		}
		results = append(results, albumSearchResult{
			Provider:    albumSearchProviderMusicBrainz,
			ProviderID:  group.ID,
			ProviderURL: musicbrainz.ReleaseGroupURL(group.ID),
			Title:       group.Title,
			ArtistNames: names,
			ReleaseDate: group.FirstReleaseDate,
			AlbumType:   releaseGroupType(group),
			CoverURL:    coverart.GroupThumbURL(group.ID),
			credit:      strings.TrimSpace(group.CreditName()),
		})
	}
	return results, nil
}

// releaseGroupType is the group's type as the picker shows it: the primary
// type, with any secondary types after it, such as "album (live)".
func releaseGroupType(group musicbrainz.ReleaseGroup) string {
	kind := strings.ToLower(cmp.Or(group.PrimaryType, "other"))
	if len(group.SecondaryTypes) == 0 {
		return kind
	}
	return kind + " (" + strings.ToLower(strings.Join(group.SecondaryTypes, ", ")) + ")"
}

// searchSpotifyAlbums asks Spotify: a field search when the artist is given,
// else its free-text search of the title.
func searchSpotifyAlbums(ctx context.Context, sp spotifyClient, title, artist string) ([]albumSearchResult, error) {
	ctx, cancel := context.WithTimeout(ctx, albumSearchBudget)
	defer cancel()
	var albums []spotify.SimpleAlbum
	var err error
	if artist != "" {
		albums, err = sp.SearchAlbumsByArtist(ctx, title, artist)
	} else {
		albums, err = sp.SearchAlbums(ctx, title)
	}
	if err != nil {
		return nil, err
	}

	results := make([]albumSearchResult, 0, min(len(albums), albumSearchLimit))
	for _, album := range albums {
		if len(results) == albumSearchLimit {
			break
		}
		id := album.ID.String()
		if id == "" {
			continue
		}
		total := int(album.TotalTracks)
		results = append(results, albumSearchResult{
			Provider:    albumSearchProviderSpotify,
			ProviderID:  id,
			ProviderURL: cmp.Or(album.ExternalURLs["spotify"], spotify.AlbumURL(id)),
			Title:       album.Name,
			ArtistNames: spotifyAlbumArtistNames(album.Artists),
			ReleaseDate: album.ReleaseDate,
			AlbumType:   album.AlbumType,
			TotalTracks: &total,
			CoverURL:    spotify.FirstImageURL(album.Images),
		})
	}
	return results, nil
}

// markLibraryAlbums flags the results the library already holds, in two
// queries for the whole page rather than a lookup per result. A library
// album carrying the provider's id is found by it; one without is found by
// the alias keys its files' tags saved it under. An album holding another id
// of the provider is a different album or edition, so it is never found by
// name.
func (app *Application) markLibraryAlbums(ctx context.Context, results []albumSearchResult) error {
	if len(results) == 0 {
		return nil
	}
	provider := results[0].Provider
	byID, err := app.libraryAlbumIDsByProviderID(ctx, provider, results)
	if err != nil {
		return err
	}

	candidates := make(map[int][][2]string, len(results))
	var keys [][2]string
	seen := make(map[[2]string]bool)
	for i, result := range results {
		if _, found := byID[result.ProviderID]; found {
			continue
		}
		candidates[i] = albumIdentityCandidates(result.Title, result.credit, result.ArtistNames)
		for _, key := range candidates[i] {
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	byName, err := app.libraryAlbumIDsByName(ctx, provider, keys)
	if err != nil {
		return err
	}

	for i := range results {
		albumID, found := byID[results[i].ProviderID]
		for _, key := range candidates[i] {
			if found {
				break
			}
			albumID, found = byName[key]
		}
		if found {
			results[i].AlreadyInLibrary = true
			results[i].LibraryAlbumID = &albumID
		}
	}
	return nil
}

// libraryAlbumIDsByProviderID finds the library albums that hold the
// results' ids of provider, by id.
func (app *Application) libraryAlbumIDsByProviderID(ctx context.Context, provider string, results []albumSearchResult) (map[string]int64, error) {
	ids := make([]sql.NullString, 0, len(results))
	for _, result := range results {
		ids = append(ids, helpers.NullString(result.ProviderID))
	}
	byID := make(map[string]int64, len(results))
	if provider == albumSearchProviderMusicBrainz {
		rows, err := app.Queries.GetAlbumsByReleaseGroupIDs(ctx, ids)
		if err != nil {
			return nil, fmt.Errorf("failed to look up existing albums by release group: %w", err)
		}
		for _, row := range rows {
			byID[row.MusicbrainzReleaseGroupID.String] = row.ID
		}
		return byID, nil
	}
	rows, err := app.Queries.GetAlbumsBySpotifyIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to look up existing albums by spotify id: %w", err)
	}
	for _, row := range rows {
		byID[row.SpotifyID.String] = row.ID
	}
	return byID, nil
}

// libraryAlbumIDsByName finds the library albums saved under keys that hold
// no id of provider.
func (app *Application) libraryAlbumIDsByName(ctx context.Context, provider string, keys [][2]string) (map[[2]string]int64, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	encoded, err := json.Marshal(keys)
	if err != nil {
		return nil, err
	}
	libraryIDs := make(map[[2]string]int64)
	if provider == albumSearchProviderMusicBrainz {
		rows, err := app.Queries.GetAlbumsWithoutReleaseGroupByIdentityKeys(ctx, string(encoded))
		if err != nil {
			return nil, fmt.Errorf("failed to look up existing albums by name: %w", err)
		}
		for _, row := range rows {
			libraryIDs[[2]string{row.TitleKey, row.ArtistKey}] = row.AlbumID
		}
		return libraryIDs, nil
	}
	rows, err := app.Queries.GetAlbumsWithoutSpotifyIDByIdentityKeys(ctx, string(encoded))
	if err != nil {
		return nil, fmt.Errorf("failed to look up existing albums by name: %w", err)
	}
	for _, row := range rows {
		libraryIDs[[2]string{row.TitleKey, row.ArtistKey}] = row.AlbumID
	}
	return libraryIDs, nil
}

// albumIdentityCandidates are the alias keys a library copy of the album
// could be saved under, most specific first. A file's album artist tag holds
// the whole credit as the provider writes it, spelled the ways tags join
// names, or one of its artists.
func albumIdentityCandidates(title, credit string, names []string) [][2]string {
	var artists []string
	if credit != "" {
		artists = append(artists, credit)
	}
	if len(names) > 1 {
		artists = append(artists, strings.Join(names, ", "), strings.Join(names, " & "))
	}
	if len(names) > 2 {
		last := len(names) - 1
		artists = append(artists, strings.Join(names[:last], ", ")+" & "+names[last])
	}
	artists = append(artists, names...)

	titleKey := scanner.NormalizedScanCacheKey(title)
	keys := make([][2]string, 0, len(artists))
	seen := make(map[string]bool, len(artists))
	for _, artist := range artists {
		artistKey := scanner.NormalizedScanCacheKey(artist)
		if seen[artistKey] {
			continue
		}
		seen[artistKey] = true
		keys = append(keys, [2]string{titleKey, artistKey})
	}
	return keys
}
