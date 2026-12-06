package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/musicbrainz"
	"igloo/cmd/internal/providerhttp"
	"igloo/cmd/internal/scanner/music"
	"igloo/cmd/internal/spotify"
)

// Fix match: an admin searches MusicBrainz (and Spotify with credentials) for
// an album's or artist's match, applies one, resets to the automatic match, or
// refreshes. The music scanner does the writing (scanner/music/fixmatch.go) so
// the background worker stays the catalog's one writer.

const (
	providerIDMaxLength = 64
)

// Each of album and artist search has its own shape, so a field of the other is
// refused as unknown.
type musicianMatchSearchRequest struct {
	Name string `json:"name"`
}

type musicMatchRequest struct {
	Provider   string `json:"provider"`
	ProviderID string `json:"provider_id"`
}

type musicianMatchResult struct {
	Provider    string `json:"provider"`
	ProviderID  string `json:"provider_id"`
	ProviderURL string `json:"provider_url"`
	Name        string `json:"name"`
	// Tells apart artists of one name: MusicBrainz disambiguation, type and
	// country.
	Details           string `json:"details"`
	ImageURL          string `json:"image_url"`
	LibraryMusicianID *int64 `json:"library_musician_id,omitempty"`
}

func readMusicMatch(w http.ResponseWriter, r *http.Request) (musicMatchRequest, bool) {
	var payload musicMatchRequest
	ok := readRequestJSON(w, r, &payload)
	if !ok {
		return payload, false
	}
	payload.ProviderID = strings.TrimSpace(payload.ProviderID)
	knownProvider := payload.Provider == albumSearchProviderMusicBrainz || payload.Provider == albumSearchProviderSpotify
	if !knownProvider {
		helpers.ErrorJSON(w, errors.New("provider must be musicbrainz or spotify"), http.StatusBadRequest)
		return payload, false
	}
	if payload.ProviderID == "" || len(payload.ProviderID) > providerIDMaxLength {
		helpers.ErrorJSON(w, errors.New("provider_id is required"), http.StatusBadRequest)
		return payload, false
	}
	return payload, true
}

func (app *Application) writeMusicMatchError(w http.ResponseWriter, err error, noun string, provider string) {
	providerName := "MusicBrainz"
	if provider == albumSearchProviderSpotify {
		providerName = "Spotify"
	}
	switch {
	case errors.Is(err, music.ErrMatchEntityNotFound):
		helpers.ErrorJSON(w, fmt.Errorf("%s not found", noun), http.StatusNotFound)
	case errors.Is(err, music.ErrMatchProviderOff):
		helpers.ErrorJSON(w, fmt.Errorf("%s lookups are not enabled", providerName), http.StatusServiceUnavailable)
	case errors.Is(err, music.ErrMatchUnknown):
		helpers.ErrorJSON(w, fmt.Errorf("%s does not list this %s", providerName, noun), http.StatusUnprocessableEntity)
	case errors.Is(err, music.ErrMatchClaimed):
		helpers.ErrorJSON(w, fmt.Errorf("another %s already has this %s match", noun, providerName), http.StatusConflict)
	case errors.Is(err, music.ErrMatchProviderFailed):
		app.Logger.Warn("fix match lookup failed", "provider", provider, "error", err)
		helpers.ErrorJSON(w, fmt.Errorf("%s did not answer; try again later", providerName), http.StatusBadGateway)
	default:
		app.serverError(w, err, "failed to change the "+noun+"'s match", "failed to change the "+noun+"'s match")
	}
}

// A result is marked when it is the album's own match, or, for Spotify, when
// another album holds it.
func (app *Application) SearchAlbumMatches(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid album id")
	if !ok {
		return
	}
	mb, sp := app.albumSearchMusicBrainz(), app.currentSpotify()
	if mb == nil && sp == nil {
		helpers.ErrorJSON(w, errors.New("match search is unavailable"), http.StatusServiceUnavailable)
		return
	}
	title, artist, ok := readAlbumSearch(w, r)
	if !ok {
		return
	}
	album, err := app.Queries.GetAlbumByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		helpers.ErrorJSON(w, errors.New("album not found"), http.StatusNotFound)
		return
	}
	if err != nil {
		app.serverError(w, err, "failed to get album", "failed to search for matches", "id", id)
		return
	}

	results := []albumSearchResult{}
	answered := false
	if mb != nil {
		found, err := searchMusicBrainzAlbums(r.Context(), mb, title, artist)
		if err != nil {
			app.Logger.Warn("musicbrainz match search failed", "error", err, "title", title)
		}
		answered = err == nil
		for i := range found {
			if found[i].ProviderID == album.MusicbrainzReleaseGroupID.String {
				found[i].AlreadyInLibrary, found[i].LibraryAlbumID = true, &album.ID
			}
		}
		results = append(results, found...)
	}
	if sp != nil && r.Context().Err() == nil {
		found, err := searchSpotifyAlbums(r.Context(), sp, title, artist)
		if err != nil {
			app.Logger.Warn("spotify match search failed", "error", err, "title", title)
		}
		answered = answered || err == nil
		err = app.markSpotifyAlbums(r.Context(), found)
		if err != nil {
			app.serverError(w, err, "failed to look up match search results in the library", "failed to search for matches")
			return
		}
		results = append(results, found...)
	}
	if !answered {
		helpers.ErrorJSON(w, errors.New("match search failed"), http.StatusBadGateway)
		return
	}
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"results": results}})
}

// Unlike Request Album's marks, never by name.
func (app *Application) markSpotifyAlbums(ctx context.Context, results []albumSearchResult) error {
	if len(results) == 0 {
		return nil
	}
	byID, err := app.libraryAlbumIDsByProviderID(ctx, albumSearchProviderSpotify, results)
	if err != nil {
		return err
	}
	for i := range results {
		albumID, found := byID[results[i].ProviderID]
		if found {
			results[i].AlreadyInLibrary, results[i].LibraryAlbumID = true, &albumID
		}
	}
	return nil
}

func (app *Application) FixAlbumMatch(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid album id")
	if !ok {
		return
	}
	payload, ok := readMusicMatch(w, r)
	if !ok {
		return
	}
	err := app.MusicMatches.FixAlbumMatch(r.Context(), id, payload.Provider, payload.ProviderID)
	if err != nil {
		app.writeMusicMatchError(w, err, "album", payload.Provider)
		return
	}
	app.Logger.Info("album match fixed", "id", id, "provider", payload.Provider, "provider_id", payload.ProviderID)
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Album match fixed"})
}

func (app *Application) ResetAlbumMatch(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid album id")
	if !ok {
		return
	}
	err := app.MusicMatches.ResetAlbumMatch(r.Context(), id)
	if err != nil {
		app.writeMusicMatchError(w, err, "album", "")
		return
	}
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Album match reset"})
}

func (app *Application) RefreshAlbum(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid album id")
	if !ok {
		return
	}
	err := app.MusicMatches.RefreshAlbum(r.Context(), id)
	if err != nil {
		app.writeMusicMatchError(w, err, "album", "")
		return
	}
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Album refresh queued"})
}

// A result is marked when it is the artist's own match, or, for Spotify, when
// another artist holds it.
func (app *Application) SearchMusicianMatches(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid musician id")
	if !ok {
		return
	}
	mb, sp := app.albumSearchMusicBrainz(), app.currentSpotify()
	if mb == nil && sp == nil {
		helpers.ErrorJSON(w, errors.New("match search is unavailable"), http.StatusServiceUnavailable)
		return
	}
	var payload musicianMatchSearchRequest
	ok = readRequestJSON(w, r, &payload)
	if !ok {
		return
	}
	name := strings.TrimSpace(payload.Name)
	if name == "" {
		helpers.ErrorJSON(w, errors.New("name is required"), http.StatusBadRequest)
		return
	}
	musician, err := app.Queries.GetMusicianByID(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		helpers.ErrorJSON(w, errors.New("musician not found"), http.StatusNotFound)
		return
	}
	if err != nil {
		app.serverError(w, err, "failed to get musician", "failed to search for matches", "id", id)
		return
	}

	results := []musicianMatchResult{}
	answered := false
	if mb != nil {
		found, err := searchMusicBrainzArtists(r.Context(), mb, name)
		if err != nil {
			app.Logger.Warn("musicbrainz artist match search failed", "error", err, "name", name)
		}
		answered = err == nil
		for i := range found {
			if found[i].ProviderID == musician.MusicbrainzID.String {
				found[i].LibraryMusicianID = &musician.ID
			}
		}
		results = append(results, found...)
	}
	if sp != nil && r.Context().Err() == nil {
		found, err := searchSpotifyArtists(r.Context(), sp, name)
		if err != nil {
			app.Logger.Warn("spotify artist match search failed", "error", err, "name", name)
		}
		answered = answered || err == nil
		err = app.markSpotifyMusicians(r.Context(), found)
		if err != nil {
			app.serverError(w, err, "failed to look up match search results in the library", "failed to search for matches")
			return
		}
		results = append(results, found...)
	}
	if !answered {
		helpers.ErrorJSON(w, errors.New("match search failed"), http.StatusBadGateway)
		return
	}
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"results": results}})
}

func searchMusicBrainzArtists(ctx context.Context, mb *musicbrainz.Service, name string) ([]musicianMatchResult, error) {
	ctx, cancel := context.WithTimeout(providerhttp.WithPriority(ctx), albumSearchBudget)
	defer cancel()
	artists, err := mb.SearchArtists(ctx, name)
	if err != nil {
		return nil, err
	}
	results := make([]musicianMatchResult, 0, len(artists))
	for _, artist := range artists {
		if artist.ID == "" {
			continue
		}
		var details []string
		for _, detail := range []string{artist.Disambiguation, artist.Type, artist.Country} {
			if detail != "" {
				details = append(details, detail)
			}
		}
		results = append(results, musicianMatchResult{
			Provider:    albumSearchProviderMusicBrainz,
			ProviderID:  artist.ID,
			ProviderURL: musicbrainz.ArtistURL(artist.ID),
			Name:        artist.Name,
			Details:     strings.Join(details, " · "),
		})
	}
	return results, nil
}

func searchSpotifyArtists(ctx context.Context, sp spotifyClient, name string) ([]musicianMatchResult, error) {
	ctx, cancel := context.WithTimeout(ctx, albumSearchBudget)
	defer cancel()
	artists, err := sp.SearchArtists(ctx, name)
	if err != nil {
		return nil, err
	}
	results := make([]musicianMatchResult, 0, len(artists))
	for _, artist := range artists {
		id := artist.ID.String()
		if id == "" {
			continue
		}
		results = append(results, musicianMatchResult{
			Provider:    albumSearchProviderSpotify,
			ProviderID:  id,
			ProviderURL: spotify.ArtistURL(id),
			Name:        artist.Name,
			ImageURL:    spotify.FirstImageURL(artist.Images),
		})
	}
	return results, nil
}

func (app *Application) markSpotifyMusicians(ctx context.Context, results []musicianMatchResult) error {
	if len(results) == 0 {
		return nil
	}
	ids := make([]sql.NullString, 0, len(results))
	for _, result := range results {
		ids = append(ids, helpers.NullString(result.ProviderID))
	}
	rows, err := app.Queries.GetMusiciansBySpotifyIDs(ctx, ids)
	if err != nil {
		return err
	}
	for _, row := range rows {
		for i := range results {
			if results[i].ProviderID == row.SpotifyID.String {
				results[i].LibraryMusicianID = &row.ID
			}
		}
	}
	return nil
}

func (app *Application) FixMusicianMatch(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid musician id")
	if !ok {
		return
	}
	payload, ok := readMusicMatch(w, r)
	if !ok {
		return
	}
	err := app.MusicMatches.FixMusicianMatch(r.Context(), id, payload.Provider, payload.ProviderID)
	if err != nil {
		app.writeMusicMatchError(w, err, "musician", payload.Provider)
		return
	}
	app.Logger.Info("musician match fixed", "id", id, "provider", payload.Provider, "provider_id", payload.ProviderID)
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Musician match fixed"})
}

func (app *Application) ResetMusicianMatch(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid musician id")
	if !ok {
		return
	}
	err := app.MusicMatches.ResetMusicianMatch(r.Context(), id)
	if err != nil {
		app.writeMusicMatchError(w, err, "musician", "")
		return
	}
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Musician match reset"})
}

func (app *Application) RefreshMusician(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r, "id", "invalid musician id")
	if !ok {
		return
	}
	err := app.MusicMatches.RefreshMusician(r.Context(), id)
	if err != nil {
		app.writeMusicMatchError(w, err, "musician", "")
		return
	}
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Message: "Musician refresh queued"})
}
