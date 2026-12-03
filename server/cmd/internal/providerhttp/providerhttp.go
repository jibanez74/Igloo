// Package providerhttp sends the GET requests the keyless music services
// (MusicBrainz, the Cover Art Archive, TheAudioDB, fanart.tv) are read with.
// Requests to one host go one at a time, spaced as the host asks, and a
// refused one is retried twice, as Jellyfin does, before the caller moves on.
package providerhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"igloo/cmd/internal/helpers"
)

const (
	// UserAgent names Igloo and a contact, as MusicBrainz asks every client to.
	UserAgent = "Igloo/0.1.0 ( https://github.com/jibanez74/Igloo )"
	// MaxRetries is how many times a refused request (429, 502, 503 or 504)
	// is sent again before it gives up with ErrUnavailable.
	MaxRetries = 2
	// A retry waits as long as the refusal's Retry-After asks, held between
	// retryWaitMin and retryWaitMax.
	retryWaitMin = time.Second
	retryWaitMax = 15 * time.Second
	// maxResponseBytes caps a body: a page of 100 MusicBrainz releases is a
	// few hundred kilobytes, and musicbrainz_url may name any mirror. A body
	// cut off here fails to decode.
	maxResponseBytes = 8 << 20
	// drainBytes is how much of a body already read or refused is discarded
	// before it is closed, so an HTTP/1.1 connection can be used again.
	drainBytes = 64 << 10
)

var (
	// ErrNotFound is a service's answer for something it does not know.
	ErrNotFound = errors.New("not found")
	// ErrUnavailable is a request the service still refused after MaxRetries
	// retries: it is overloaded or limits this client. It says nothing about
	// what was asked, which a later request may get.
	ErrUnavailable = errors.New("the service keeps refusing requests")
)

// Client sends the requests. It is safe for concurrent use.
type Client struct {
	httpClient *http.Client
	// The waits are fields so tests can shorten them.
	RetryWaitMin, RetryWaitMax time.Duration
}

// New returns a client with the default waits.
func New() *Client {
	return &Client{
		httpClient:   &http.Client{Timeout: helpers.PROVIDER_HTTP_TIMEOUT, CheckRedirect: dropReferer},
		RetryWaitMin: retryWaitMin,
		RetryWaitMax: retryWaitMax,
	}
}

// dropReferer follows a redirect without the Referer the client adds: it
// names the URL redirected from, which carries a service's key in its path
// (TheAudioDB) or query (fanart.tv), and the next host may be another one.
func dropReferer(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	req.Header.Del("Referer")
	return nil
}

// maxRedirects is net/http's own limit.
const maxRedirects = 10

// GetJSON sends one request through pacer, again up to MaxRetries times
// while the service refuses it, and decodes the answer into out. name labels
// its errors. A 404 is ErrNotFound.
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
			// The URL may carry an API key, which logs must not show.
			var urlErr *url.Error
			if errors.As(err, &urlErr) {
				err = urlErr.Err
			}
			return fmt.Errorf("%s: %w", name, err)
		}
		if refused(resp.StatusCode) {
			retryAfter := RetryAfterOf(resp.Header.Get("Retry-After"))
			closeBody(resp)
			if retries == MaxRetries {
				return fmt.Errorf("%s: %w", name, ErrUnavailable)
			}
			pacer.RetryAfter(min(max(retryAfter, c.RetryWaitMin), c.RetryWaitMax))
			continue
		}
		err = decode(resp, name, out)
		closeBody(resp)
		return err
	}
}

// closeBody discards what is left of a short body, then closes it.
func closeBody(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, drainBytes))
	resp.Body.Close()
}

// refused reports an answer that says to try again later: a rate limit, or a
// gateway the overloaded service did not answer in time.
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
	default:
		return fmt.Errorf("%s: status %d", name, resp.StatusCode)
	}
	err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(out)
	if err != nil {
		return fmt.Errorf("%s: decode response: %w", name, err)
	}
	return nil
}

// RetryAfterOf reads a Retry-After header, seconds or an HTTP date; a past
// date or nothing is 0.
func RetryAfterOf(value string) time.Duration {
	value = strings.TrimSpace(value)
	seconds, err := strconv.Atoi(value)
	if err == nil {
		return time.Duration(max(seconds, 0)) * time.Second
	}
	date, err := http.ParseTime(value)
	if err != nil {
		return 0
	}
	return max(time.Until(date), 0)
}

// Pacer spaces one host's requests by Spacing, and holds the retry of a
// refused one until the wait the refusal asked for has passed. A client
// keeps one per host for as long as it lives, so a host's pace outlasts one
// pass. A request whose context went through WithPriority, someone waiting
// on a search, takes the next free slot ahead of background ones.
type Pacer struct {
	Spacing time.Duration

	mu        sync.Mutex
	lastSent  time.Time
	notBefore time.Time
	// priority counts the priority requests waiting for a slot; background
	// requests send nothing while it is above 0.
	priority int
	// wake is closed, and replaced, when the last waiting priority request
	// leaves, so background requests waiting on it look again.
	wake chan struct{}
}

type priorityKey struct{}

// WithPriority marks the requests sent with ctx as ones a person waits on:
// each pacer sends them before any background request still waiting.
func WithPriority(ctx context.Context) context.Context {
	return context.WithValue(ctx, priorityKey{}, true)
}

func isPriority(ctx context.Context) bool {
	priority, _ := ctx.Value(priorityKey{}).(bool)
	return priority
}

// Wait holds a request until the spacing since the previous one and any
// retry wait have passed, and while it is a background request, until no
// priority request is waiting.
func (p *Pacer) Wait(ctx context.Context) error {
	priority := isPriority(ctx)
	if priority {
		p.mu.Lock()
		p.priority++
		p.mu.Unlock()
		defer func() {
			p.mu.Lock()
			p.priority--
			if p.priority == 0 && p.wake != nil {
				close(p.wake)
				p.wake = nil
			}
			p.mu.Unlock()
		}()
	}
	for {
		p.mu.Lock()
		var wake <-chan struct{}
		var timer *time.Timer
		var fired <-chan time.Time
		if !priority && p.priority > 0 {
			if p.wake == nil {
				p.wake = make(chan struct{})
			}
			wake = p.wake
		} else {
			next := p.lastSent.Add(p.Spacing)
			if p.notBefore.After(next) {
				next = p.notBefore
			}
			delay := time.Until(next)
			if delay <= 0 {
				p.lastSent = time.Now()
				p.mu.Unlock()
				return nil
			}
			timer = time.NewTimer(delay)
			fired = timer.C
		}
		p.mu.Unlock()
		// Another request may take the slot first; the loop then looks again.
		select {
		case <-ctx.Done():
		case <-wake:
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

// RetryAfter holds the next request for wait, counted from the refusal
// rather than from when the refused request left.
// A shorter wait never cuts a longer one another refusal asked for: two
// requests can be in flight at once, as a priority one beside a background
// one.
func (p *Pacer) RetryAfter(wait time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	until := time.Now().Add(wait)
	if until.After(p.notBefore) {
		p.notBefore = until
	}
}
