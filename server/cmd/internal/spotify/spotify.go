package spotify

import (
	"context"
	"net/http"
	"time"
)

const spotifyHTTPTimeout = 15 * time.Second

type Client struct {
	httpClient *http.Client
	tokens     *tokenSource
}

func New(clientID, clientSecret string) *Client {
	return newClient(&http.Client{}, clientID, clientSecret)
}

// No Timeout: spotifyRequestContext bounds each request and keeps a
// caller's own deadline.
func newClient(httpClient *http.Client, clientID, clientSecret string) *Client {
	return &Client{
		httpClient: httpClient,
		tokens:     &tokenSource{clientID: clientID, clientSecret: clientSecret},
	}
}

func spotifyRequestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, spotifyHTTPTimeout)
}
