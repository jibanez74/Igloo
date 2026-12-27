package spotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	spotifyTokenURL = "https://accounts.spotify.com/api/token"
	// Replace a token about to lapse so none expires in flight.
	spotifyTokenExpiryMargin = time.Minute
)

type TokenError struct {
	StatusCode int
	Reason     string
}

func (e *TokenError) Error() string {
	return fmt.Sprintf("spotify token request failed: status %d: %s", e.StatusCode, e.Reason)
}

// turn is held across a fetch, so concurrent callers share one refresh. It is a
// channel rather than a mutex so a caller whose context ends stops waiting.
type tokenSource struct {
	clientID     string
	clientSecret string

	turn        chan struct{}
	accessToken string
	expiry      time.Time
}

func newTokenSource(clientID, clientSecret string) *tokenSource {
	return &tokenSource{clientID: clientID, clientSecret: clientSecret, turn: make(chan struct{}, 1)}
}

func (t *tokenSource) token(ctx context.Context, httpClient *http.Client) (string, error) {
	select {
	case t.turn <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-t.turn }()

	fresh := t.accessToken != "" && time.Now().Add(spotifyTokenExpiryMargin).Before(t.expiry)
	if fresh {
		return t.accessToken, nil
	}

	accessToken, expiresIn, err := t.fetch(ctx, httpClient)
	if err != nil {
		return "", err
	}

	t.accessToken = accessToken
	t.expiry = time.Now().Add(time.Duration(expiresIn) * time.Second)
	return t.accessToken, nil
}

func (t *tokenSource) fetch(ctx context.Context, httpClient *http.Client) (string, int, error) {
	form := url.Values{"grant_type": {"client_credentials"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, spotifyTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// RFC 6749 form-encodes the client credentials before Basic encoding.
	req.SetBasicAuth(url.QueryEscape(t.clientID), url.QueryEscape(t.clientSecret))

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("spotify token request failed: %w", err)
	}
	defer resp.Body.Close()

	var body struct {
		AccessToken      string `json:"access_token"`
		ExpiresIn        int    `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	decodeErr := json.NewDecoder(resp.Body).Decode(&body)

	isSuccess := resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices
	if !isSuccess {
		reason := http.StatusText(resp.StatusCode)
		if body.Error != "" {
			reason = body.Error
		}
		if body.ErrorDescription != "" {
			reason += ": " + body.ErrorDescription
		}
		return "", 0, &TokenError{StatusCode: resp.StatusCode, Reason: reason}
	}
	if decodeErr != nil {
		return "", 0, fmt.Errorf("spotify token response: %w", decodeErr)
	}
	if body.AccessToken == "" {
		return "", 0, errors.New("spotify token response is missing access_token")
	}
	return body.AccessToken, body.ExpiresIn, nil
}
