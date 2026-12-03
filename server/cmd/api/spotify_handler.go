package main

import (
	"context"
	"errors"
	"igloo/cmd/internal/helpers"
	"igloo/cmd/internal/scanner/music"
	"igloo/cmd/internal/spotify"
	"net/http"
	"strings"
	"sync"
)

// spotifySearcher is the part of the Spotify client the Request Track picker
// uses; the Request Album search uses the worker's album searches.
type spotifySearcher interface {
	SearchTracks(ctx context.Context, title string) ([]spotify.FullTrack, error)
	SearchArtists(ctx context.Context, name string) ([]spotify.FullArtist, error)
}

// spotifyClient is the Spotify client as the app uses it: the request
// pickers' searches and the music worker's lookups.
type spotifyClient interface {
	spotifySearcher
	music.SpotifyService
}

// spotifyClients keeps the client of the latest credentials, so the app token
// it holds serves every request and pass until the credentials change.
type spotifyClients struct {
	mu     sync.Mutex
	key    [2]string
	client *spotify.Client
}

func (c *spotifyClients) get(clientID, clientSecret string) spotifyClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := [2]string{clientID, clientSecret}
	if c.client == nil || c.key != key {
		c.key, c.client = key, spotify.New(clientID, clientSecret)
	}
	return c.client
}

// currentSpotify is the client for the credentials the settings hold now,
// nil without both of them.
func (app *Application) currentSpotify() spotifyClient {
	settings := app.CurrentSettings()
	clientID, clientSecret := settings.SpotifyClientID.String, settings.SpotifyClientSecret.String
	if app.SpotifyFor == nil || clientID == "" || clientSecret == "" {
		return nil
	}
	return app.SpotifyFor(clientID, clientSecret)
}

type spotifySearchRequest struct {
	Title string `json:"title"`
}

func (app *Application) GetSpotifyStatus(w http.ResponseWriter, r *http.Request) {
	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"available": app.currentSpotify() != nil}})
}

// readSpotifySearchTitle reads the title a Spotify track search names and returns
// the client to search with, answering 503 when Spotify is not configured and
// 400 for a bad body or a blank title.
func (app *Application) readSpotifySearchTitle(w http.ResponseWriter, r *http.Request) (spotifySearcher, string, bool) {
	client := app.currentSpotify()
	if client == nil {
		helpers.ErrorJSON(w, errors.New("Spotify search is unavailable"), http.StatusServiceUnavailable)
		return nil, "", false
	}

	var payload spotifySearchRequest
	err := helpers.ReadJSON(w, r, &payload)
	if err != nil {
		helpers.ErrorJSON(w, errors.New(invalidRequestBodyMessage), http.StatusBadRequest)
		return nil, "", false
	}

	title := strings.TrimSpace(payload.Title)
	if title == "" {
		helpers.ErrorJSON(w, errors.New("title is required"), http.StatusBadRequest)
		return nil, "", false
	}
	return client, title, true
}

type spotifyTrackSearchResult struct {
	SpotifyID   string   `json:"spotify_id"`
	Title       string   `json:"title"`
	ArtistNames []string `json:"artist_names"`
	AlbumName   string   `json:"album_name"`
	ReleaseDate string   `json:"release_date"`
	DurationMs  int      `json:"duration_ms"`
	CoverURL    string   `json:"cover_url"`
	SpotifyURL  string   `json:"spotify_url"`
}

// SearchSpotifyTracks backs the "Request Track" picker. Unlike album results,
// track results carry no "already in library" flag.
func (app *Application) SearchSpotifyTracks(w http.ResponseWriter, r *http.Request) {
	client, title, ok := app.readSpotifySearchTitle(w, r)
	if !ok {
		return
	}

	tracks, err := client.SearchTracks(r.Context(), title)
	if err != nil {
		app.Logger.Error("spotify track search failed", "error", err, "title", title)
		helpers.ErrorJSON(w, errors.New("Spotify track search failed"), http.StatusBadGateway)
		return
	}

	results := mapSpotifyTrackSearchResults(tracks)

	helpers.WriteJSON(w, http.StatusOK, helpers.JSONResponse{Data: map[string]any{"results": results}})
}

func mapSpotifyTrackSearchResults(tracks []spotify.FullTrack) []spotifyTrackSearchResult {
	mapped := make([]spotifyTrackSearchResult, 0, len(tracks))

	for _, track := range tracks {
		spotifyID := track.ID.String()
		if spotifyID == "" {
			continue
		}

		mapped = append(mapped, spotifyTrackSearchResult{
			SpotifyID:   spotifyID,
			Title:       track.Name,
			ArtistNames: spotifyAlbumArtistNames(track.Artists),
			AlbumName:   track.Album.Name,
			ReleaseDate: track.Album.ReleaseDate,
			DurationMs:  int(track.Duration),
			CoverURL:    firstSpotifyAlbumImageURL(track.Album.Images),
			SpotifyURL:  track.ExternalURLs["spotify"],
		})
	}

	return mapped
}

func spotifyAlbumArtistNames(artists []spotify.SimpleArtist) []string {
	names := make([]string, 0, len(artists))

	for _, artist := range artists {
		name := strings.TrimSpace(artist.Name)
		if name == "" {
			continue
		}
		names = append(names, name)
	}

	return names
}

func firstSpotifyAlbumImageURL(images []spotify.Image) string {
	if len(images) == 0 {
		return ""
	}

	return images[0].URL
}
