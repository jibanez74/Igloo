package spotify

import (
	"context"
	"net/http"
	"time"
)

const spotifyHTTPTimeout = 15 * time.Second

// Client talks to the Spotify Web API with an app token. The music scanner
// and the request-picker endpoints each declare the subset of its methods
// they call.
type Client struct {
	httpClient *http.Client
	tokens     *tokenSource
}

// New builds a client for the app credentials. It asks for no token until
// the first request, so building one is free: a caller builds one whenever
// the credentials change, and rejected credentials fail that first request.
func New(clientID, clientSecret string) *Client {
	return newClient(&http.Client{}, clientID, clientSecret)
}

// newClient leaves httpClient without a Timeout: every request runs under
// spotifyRequestContext, which keeps a caller's own deadline.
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
