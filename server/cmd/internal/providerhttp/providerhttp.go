// Package providerhttp sends the GET requests the music lookup services
// (MusicBrainz, the Cover Art Archive, TheAudioDB, fanart.tv) are read with.
// Requests to one host go one at a time, spaced as the host asks, and a
// refused one is retried twice, as Jellyfin does, before the caller moves on.
// The iTunes client spaces its requests with the same Pacer.
package providerhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"igloo/cmd/internal/helpers"
)

const (
	// MusicBrainz asks every client for an app name and a contact.
	UserAgent    = "Igloo/0.1.0 ( https://github.com/jibanez74/Igloo )"
	MaxRetries   = 2
	retryWaitMin = time.Second
	retryWaitMax = 15 * time.Second
	// A page of 100 MusicBrainz releases is a few hundred KB, and musicbrainz_url
	// may name any mirror.
	maxResponseBytes = 8 << 20
	// Drained before closing so an HTTP/1.1 connection can be reused.
	drainBytes = 64 << 10
)

var (
	ErrNotFound = errors.New("not found")
	// The request itself is wrong, as with a malformed id.
	ErrBadRequest = errors.New("bad request")
	// Still refused after MaxRetries: says nothing about what was asked, which a
	// later request may get.
	ErrUnavailable = errors.New("the service keeps refusing requests")
)

type Client struct {
	httpClient                 *http.Client
	RetryWaitMin, RetryWaitMax time.Duration
}

func New() *Client {
	return &Client{
		httpClient:   &http.Client{Timeout: helpers.PROVIDER_HTTP_TIMEOUT, CheckRedirect: dropReferer},
		RetryWaitMin: retryWaitMin,
		RetryWaitMax: retryWaitMax,
	}
}

// The Referer names the URL redirected from, which carries a service's key
// (TheAudioDB path, fanart.tv query), and the next host may be another one.
func dropReferer(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	req.Header.Del("Referer")
	return nil
}

const maxRedirects = 10

func (c *Client) GetJSON(ctx context.Context, pacer *Pacer, name, endpoint string, out any) error {
	for retries := 0; ; retries++ {
		err := pacer.Wait(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", UserAgent)
		req.Header.Set("Accept", "application/json")
		resp, err := c.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("%s: %w", name, HideURL(err))
		}
		if refused(resp.StatusCode) {
			// A missing or unreadable header reads as 0, the shortest wait.
			retryAfter, _ := helpers.RetryAfter(resp.Header, time.Now())
			// Hold from the refusal's headers, before a slow body is drained, so no
			// request takes a slot meanwhile.
			pacer.RetryAfter(min(max(retryAfter, c.RetryWaitMin), c.RetryWaitMax))
			closeBody(resp)
			if retries == MaxRetries {
				return fmt.Errorf("%s: %w", name, ErrUnavailable)
			}
			continue
		}
		err = decode(resp, name, out)
		closeBody(resp)
		return err
	}
}

// HideURL drops the request URL net/http puts in a transport error: it may
// carry an API key, which logs must not show.
func HideURL(err error) error {
	urlErr, isURLError := errors.AsType[*url.Error](err)
	if isURLError {
		return urlErr.Err
	}
	return err
}

func closeBody(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, drainBytes))
	resp.Body.Close()
}

func refused(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

func decode(resp *http.Response, name string, out any) error {
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return fmt.Errorf("%s: %w", name, ErrNotFound)
	case http.StatusBadRequest:
		return fmt.Errorf("%s: %w", name, ErrBadRequest)
	default:
		return fmt.Errorf("%s: status %d", name, resp.StatusCode)
	}
	err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(out)
	if err != nil {
		return fmt.Errorf("%s: decode response: %w", name, err)
	}
	return nil
}

// After a refusal the next request, the retry or another, waits out the
// requested delay. A priority request (WithPriority, someone waiting on a
// search) goes ahead of background ones but never takes two slots in a row while
// a background request waits.
type Pacer struct {
	Spacing time.Duration

	mu           sync.Mutex
	lastSent     time.Time
	notBefore    time.Time
	priority     int
	background   int
	lastPriority bool
	changed      chan struct{}
}

type priorityKey struct{}

func WithPriority(ctx context.Context) context.Context {
	return context.WithValue(ctx, priorityKey{}, true)
}

func isPriority(ctx context.Context) bool {
	priority, _ := ctx.Value(priorityKey{}).(bool)
	return priority
}

func (p *Pacer) Wait(ctx context.Context) error {
	priority := isPriority(ctx)
	p.mu.Lock()
	if priority {
		p.priority++
	} else {
		p.background++
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		if priority {
			p.priority--
		} else {
			p.background--
		}
		if p.changed != nil {
			close(p.changed)
			p.changed = nil
		}
		p.mu.Unlock()
	}()
	for {
		p.mu.Lock()
		var changed <-chan struct{}
		var timer *time.Timer
		var fired <-chan time.Time
		if !p.turnLocked(priority) {
			if p.changed == nil {
				p.changed = make(chan struct{})
			}
			changed = p.changed
		} else {
			next := p.lastSent.Add(p.Spacing)
			if p.notBefore.After(next) {
				next = p.notBefore
			}
			delay := time.Until(next)
			if delay <= 0 {
				err := ctx.Err()
				if err != nil {
					p.mu.Unlock()
					return err
				}
				p.lastSent = time.Now()
				p.lastPriority = priority
				p.mu.Unlock()
				return nil
			}
			timer = time.NewTimer(delay)
			fired = timer.C
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		case <-fired:
		}
		if timer != nil {
			timer.Stop()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (p *Pacer) turnLocked(priority bool) bool {
	if priority {
		return !p.lastPriority || p.background == 0
	}
	return p.priority == 0 || p.lastPriority
}

// Counted from the refusal, not from when the refused request left. A shorter
// wait never cuts a longer one: a priority and a background request can both be
// in flight.
func (p *Pacer) RetryAfter(wait time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	until := time.Now().Add(wait)
	if until.After(p.notBefore) {
		p.notBefore = until
	}
}
