package spotify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSpotifyRequestsUseDeadlineWhenCallerHasNone(t *testing.T) {
	sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, ok := r.Context().Deadline()
		if !ok {
			t.Error("expected spotify request context to have a deadline")
		}
		writeJSON(w, artistSearchJSON("jm123", "John Mayer"))
	}))

	_, err := sc.SearchArtistByName(context.Background(), "John Mayer")
	if err != nil {
		t.Fatalf("SearchArtistByName failed: %v", err)
	}
}

func TestSpotifyRequestsPreserveCallerDeadline(t *testing.T) {
	callerDeadline := time.Now().Add(time.Minute)
	var requestDeadline time.Time
	sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestDeadline, _ = r.Context().Deadline()
		writeJSON(w, artistSearchJSON("jm123", "John Mayer"))
	}))

	ctx, cancel := context.WithDeadline(context.Background(), callerDeadline)
	defer cancel()

	_, err := sc.SearchArtistByName(ctx, "John Mayer")
	if err != nil {
		t.Fatalf("SearchArtistByName failed: %v", err)
	}
	if !requestDeadline.Equal(callerDeadline) {
		t.Fatalf("request deadline = %s, want caller deadline %s", requestDeadline, callerDeadline)
	}
}

func TestNew(t *testing.T) {
	t.Run("asks for a token at the first request and reuses it", func(t *testing.T) {
		tokenExchangeCount := 0
		searchCount := 0
		httpClient := &http.Client{
			Transport: &mockTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.String() == "https://accounts.spotify.com/api/token":
					tokenExchangeCount++
					writeSpotifyTokenResponse(w, "validated-token")
				case strings.HasSuffix(r.URL.Path, "/search"):
					searchCount++
					got := r.Header.Get("Authorization")
					if got != "Bearer validated-token" {
						t.Errorf("Authorization = %q, want the fetched bearer token", got)
					}
					writeJSON(w, albumSearchJSON("reuse123", "Blue Record"))
				default:
					t.Errorf("unexpected request URL: %s", r.URL.String())
					http.NotFound(w, r)
				}
			})},
		}

		client := newClient(httpClient, "client-id", "client-secret")
		if tokenExchangeCount != 0 {
			t.Fatalf("tokenExchangeCount after New = %d, want none", tokenExchangeCount)
		}
		for range 2 {
			albums, err := client.SearchAlbums(context.Background(), "Blue Record")
			if err != nil {
				t.Fatalf("SearchAlbums failed: %v", err)
			}
			if len(albums) != 1 {
				t.Fatalf("albums length = %d, want 1", len(albums))
			}
		}
		if searchCount != 2 || tokenExchangeCount != 1 {
			t.Fatalf("searches = %d, token exchanges = %d, want 2 searches on one token", searchCount, tokenExchangeCount)
		}
	})

	t.Run("requests the token with the client-credentials grant", func(t *testing.T) {
		httpClient := &http.Client{
			Transport: &mockTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/search") {
					writeJSON(w, albumSearchJSON("a1", "Blue Record"))
					return
				}
				if r.Method != http.MethodPost {
					t.Errorf("method = %s, want POST", r.Method)
				}
				contentType := r.Header.Get("Content-Type")
				if contentType != "application/x-www-form-urlencoded" {
					t.Errorf("Content-Type = %q, want a form body", contentType)
				}
				id, secret, ok := r.BasicAuth()
				if !ok || id != "client-id" || secret != "client-secret" {
					t.Errorf("basic auth = %q, %q, %v, want the client credentials", id, secret, ok)
				}
				err := r.ParseForm()
				if err != nil {
					t.Errorf("ParseForm: %v", err)
				}
				grantType := r.PostForm.Get("grant_type")
				if grantType != "client_credentials" {
					t.Errorf("grant_type = %q, want client_credentials", grantType)
				}
				writeSpotifyTokenResponse(w, "granted-token")
			})},
		}

		client := newClient(httpClient, "client-id", "client-secret")
		_, err := client.SearchAlbums(context.Background(), "Blue Record")
		if err != nil {
			t.Fatalf("SearchAlbums failed: %v", err)
		}
		if client.tokens.accessToken != "granted-token" {
			t.Fatalf("accessToken = %q, want granted-token", client.tokens.accessToken)
		}
	})

	t.Run("fails the first request when the token exchange fails", func(t *testing.T) {
		httpClient := &http.Client{
			Transport: &mockTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				b, _ := json.Marshal(map[string]interface{}{
					"error":             "invalid_client",
					"error_description": "bad credentials",
				})
				w.Write(b)
			})},
		}

		client := newClient(httpClient, "client-id", "client-secret")
		_, err := client.SearchAlbums(context.Background(), "Blue Record")
		if err == nil {
			t.Fatal("expected a request error, got nil")
		}
		if !strings.Contains(err.Error(), "status 401: invalid_client: bad credentials") {
			t.Fatalf("error = %q, want the token endpoint's status and reason", err)
		}
		tokenErr, ok := errors.AsType[*TokenError](err)
		if !ok || tokenErr.StatusCode != http.StatusUnauthorized {
			t.Fatalf("err = %v, want a 401 TokenError", err)
		}
		fatal, _ := ProviderFailure(err)
		if !fatal {
			t.Fatalf("ProviderFailure(%v) is not fatal; rejected credentials must stop the lookups", err)
		}
		if strings.Contains(err.Error(), "client-secret") {
			t.Fatalf("error = %q leaks the client secret", err)
		}
	})

	t.Run("fails the first request when the token response has no access token", func(t *testing.T) {
		httpClient := &http.Client{
			Transport: &mockTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				writeJSON(w, map[string]interface{}{"token_type": "Bearer", "expires_in": 3600})
			})},
		}

		_, err := newClient(httpClient, "client-id", "client-secret").SearchAlbums(context.Background(), "Blue Record")
		if err == nil || !strings.Contains(err.Error(), "missing access_token") {
			t.Fatalf("err = %v, want a missing access_token error", err)
		}
	})
}

func TestSpotifyRequestShape(t *testing.T) {
	var requests []string
	sc := newMockClient(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.String()+" "+r.Header.Get("Authorization"))
		if strings.HasSuffix(r.URL.Path, "/search") {
			writeJSON(w, albumSearchJSON("abc123", "Abbey Road"))
			return
		}
		writeJSON(w, fullAlbumJSON("abc123", "Abbey Road"))
	}))

	_, err := sc.SearchAlbumsByArtist(context.Background(), "Abbey Road", "")
	if err != nil {
		t.Fatalf("SearchAlbumsByArtist failed: %v", err)
	}
	_, err = sc.GetAlbum(context.Background(), "abc123")
	if err != nil {
		t.Fatalf("GetAlbum failed: %v", err)
	}

	want := []string{
		`GET https://api.spotify.com/v1/search?limit=10&q=album%3A%22Abbey+Road%22&type=album Bearer test-token`,
		`GET https://api.spotify.com/v1/albums/abc123 Bearer test-token`,
	}
	if strings.Join(requests, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests =\n%s\nwant\n%s", strings.Join(requests, "\n"), strings.Join(want, "\n"))
	}
}
