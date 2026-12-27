package providerhttp

import (
	"context"
	"errors"
	"fmt"
	"igloo/cmd/internal/must"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestGetJSONDecodesAndLabelsErrors(t *testing.T) {
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != UserAgent || r.Header.Get("Accept") != "application/json" {
			t.Errorf("headers = %v", r.Header)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"name":"x"}`))
	}))
	t.Cleanup(server.Close)
	client := New()

	var body struct{ Name string }
	err := client.GetJSON(context.Background(), &Pacer{}, "thing", server.URL, &body)
	if err != nil || body.Name != "x" {
		t.Fatalf("body = %+v, err = %v", body, err)
	}
	status = http.StatusNotFound
	err = client.GetJSON(context.Background(), &Pacer{}, "thing", server.URL, &body)
	if !errors.Is(err, ErrNotFound) || !strings.HasPrefix(err.Error(), "thing: ") {
		t.Fatalf("404 err = %v", err)
	}
	status = http.StatusBadRequest
	err = client.GetJSON(context.Background(), &Pacer{}, "thing", server.URL, &body)
	if !errors.Is(err, ErrBadRequest) {
		t.Fatalf("400 err = %v", err)
	}
	status = http.StatusInternalServerError
	err = client.GetJSON(context.Background(), &Pacer{}, "thing", server.URL, &body)
	if err == nil || errors.Is(err, ErrNotFound) || errors.Is(err, ErrUnavailable) {
		t.Fatalf("500 err = %v", err)
	}
}

// A body past maxResponseBytes is cut off, and fails to decode rather than
// filling memory.
func TestGetJSONCapsTheBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"`))
		_, _ = w.Write([]byte(strings.Repeat("x", maxResponseBytes)))
		_, _ = w.Write([]byte(`"}`))
	}))
	t.Cleanup(server.Close)

	var body struct{ Name string }
	err := New().GetJSON(context.Background(), &Pacer{}, "thing", server.URL, &body)
	if err == nil || !strings.Contains(err.Error(), "decode response") {
		t.Fatalf("err = %v, want a decode failure", err)
	}
}

// A refusal holds the pacer as soon as its headers arrive: a request taking
// the next slot while a slow refusal body drains would go out inside the
// wait the refusal asked for.
func TestRefusalHoldsThePacerBeforeItsBodyDrains(t *testing.T) {
	headersSent := make(chan struct{})
	release := make(chan struct{})
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 1 {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.(http.Flusher).Flush()
		close(headersSent)
		<-release
		_, _ = w.Write([]byte(`busy`))
	}))
	t.Cleanup(server.Close)
	client := New()
	client.RetryWaitMin, client.RetryWaitMax = time.Second, time.Second
	pacer := &Pacer{}

	done := make(chan error, 1)
	go func() {
		var body struct{}
		done <- client.GetJSON(context.Background(), pacer, "thing", server.URL, &body)
	}()
	<-headersSent
	held := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		pacer.mu.Lock()
		held = pacer.notBefore.After(time.Now())
		pacer.mu.Unlock()
		if held {
			break
		}
	}
	close(release)
	err := <-done
	if !held {
		t.Fatal("the pacer was not held while the refusal body drained")
	}
	if err != nil {
		t.Fatalf("retry err = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A retry waits what the refusal's Retry-After asks, held between the
// minimum and the maximum.
func TestRetryWaitsTheClampedRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{
		{"", 2 * time.Second},
		{"0", 2 * time.Second},
		{"5", 5 * time.Second},
		{"3600", 9 * time.Second},
	} {
		synctest.Test(t, func(t *testing.T) {
			var sent []time.Time
			client := New()
			client.RetryWaitMin, client.RetryWaitMax = 2*time.Second, 9*time.Second
			client.httpClient.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				sent = append(sent, time.Now())
				resp := httptest.NewRecorder()
				if len(sent) == 1 {
					resp.Header().Set("Retry-After", tc.header)
					resp.WriteHeader(http.StatusServiceUnavailable)
				}
				_, _ = resp.WriteString(`{}`)
				return resp.Result(), nil
			})

			err := client.GetJSON(context.Background(), &Pacer{}, "thing", "http://provider.test", &struct{}{})
			must.NoErr(t, err)
			must.Eq(t, fmt.Sprintf("wait after Retry-After %q", tc.header), sent[1].Sub(sent[0]), tc.want)
		})
	}
}

// The refusal a request gives up on still holds the pacer, so the next
// request, as the next album's, waits what the service asked for.
func TestTheLastRefusalHoldsThePacer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(server.Close)
	client := New()
	client.RetryWaitMin, client.RetryWaitMax = 100*time.Millisecond, 100*time.Millisecond
	pacer := &Pacer{}

	var body struct{}
	err := client.GetJSON(context.Background(), pacer, "thing", server.URL, &body)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
	// The last request went out once every earlier hold had passed, so a
	// hold ending after it can only be the last refusal's; the check does not
	// race the clock.
	pacer.mu.Lock()
	held := pacer.notBefore.After(pacer.lastSent)
	pacer.mu.Unlock()
	if !held {
		t.Fatal("the last refusal did not hold the pacer")
	}
}

// A failed request's error never shows the URL, which may carry an API key.
func TestTransportErrorsHideTheURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	endpoint := server.URL + "/v3/music/x?api_key=secret"
	server.Close()

	err := New().GetJSON(context.Background(), &Pacer{}, "thing", endpoint, &struct{}{})
	if err == nil || strings.Contains(err.Error(), "secret") || !strings.HasPrefix(err.Error(), "thing: ") {
		t.Fatalf("err = %v", err)
	}
}

// A redirect never tells the next host the URL it came from, which may
// carry an API key.
func TestRedirectsSendNoReferer(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if referer := r.Header.Get("Referer"); referer != "" {
			t.Errorf("Referer = %q", referer)
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(target.Close)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/moved", http.StatusFound)
	}))
	t.Cleanup(origin.Close)

	err := New().GetJSON(context.Background(), &Pacer{}, "thing", origin.URL+"/api/v1/json/secret-key/artist", &struct{}{})
	must.NoErr(t, err)
}

func TestPacerSpacesRequests(t *testing.T) {
	p := &Pacer{Spacing: 30 * time.Millisecond}
	start := time.Now()
	for range 3 {
		err := p.Wait(context.Background())
		must.NoErr(t, err)
	}
	if elapsed := time.Since(start); elapsed < 60*time.Millisecond {
		t.Fatalf("3 requests took %v, want at least 2 spacings", elapsed)
	}

	p.RetryAfter(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := p.Wait(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = %v", err)
	}
}

// A retry's wait counts from the refusal, however long the request took.
func TestRetryWaitCountsFromTheRefusal(t *testing.T) {
	p := &Pacer{lastSent: time.Now().Add(-time.Hour)}
	p.RetryAfter(time.Minute)
	if until := time.Until(p.notBefore); until < 59*time.Second {
		t.Fatalf("retry allowed in %v, want a minute from now", until)
	}
}

// A short wait never cuts a longer one an earlier refusal asked for.
func TestRetryWaitKeepsTheLongerHold(t *testing.T) {
	p := &Pacer{}
	p.RetryAfter(15 * time.Second)
	p.RetryAfter(time.Second)
	if until := time.Until(p.notBefore); until < 14*time.Second {
		t.Fatalf("retry allowed in %v, want the 15 s hold kept", until)
	}
}

// A priority request that comes after a background one already waiting for
// the next slot is sent first, and the background one follows a spacing
// later. The bubble's clock moves only once every goroutine waits, so each
// request is known to be waiting before the slot opens.
func TestPriorityRequestsTakeTheNextSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Pacer{Spacing: time.Second}
		err := p.Wait(context.Background())
		must.NoErr(t, err)
		sent := make(chan string, 2)
		go func() {
			if p.Wait(context.Background()) == nil {
				sent <- "background"
			}
		}()
		synctest.Wait()
		go func() {
			if p.Wait(WithPriority(context.Background())) == nil {
				sent <- "priority"
			}
		}()
		synctest.Wait()
		first, second := <-sent, <-sent
		if first != "priority" || second != "background" {
			t.Fatalf("order = %s, %s; want priority first", first, second)
		}
	})
}

// A background request finds the slot free yet waits while a priority
// request is waiting, gives up when its context ends, and is sent once the
// priority request leaves.
func TestBackgroundRequestsWaitForPriorityOnes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Pacer{}
		p.priority = 1
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := p.Wait(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("background wait = %v, want its deadline", err)
		}
		p.priority = 0

		// A real priority request, held by a retry wait, and a background
		// one waiting behind it.
		p.RetryAfter(time.Minute)
		priorityDone := make(chan error, 1)
		go func() { priorityDone <- p.Wait(WithPriority(context.Background())) }()
		synctest.Wait()
		background := make(chan error, 1)
		go func() { background <- p.Wait(context.Background()) }()
		synctest.Wait()
		err = <-priorityDone
		must.NoErr(t, err)
		// It leaving wakes the background request, which would otherwise
		// wait forever and fail the bubble.
		err = <-background
		must.NoErr(t, err)
	})
}

// Priority requests go first, but never take two slots in a row while a
// background request waits, so searches sent back to back cannot hold the
// background lookups back for good. With no background request waiting,
// priority requests follow each other.
func TestPriorityRequestsAlternateWithWaitingBackgroundOnes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Pacer{Spacing: time.Second}
		err := p.Wait(context.Background())
		must.NoErr(t, err)
		sent := make(chan string, 6)
		wait := func(kind string) {
			ctx := context.Background()
			if kind == "priority" {
				ctx = WithPriority(ctx)
			}
			if p.Wait(ctx) == nil {
				sent <- kind
			}
		}
		for _, kind := range []string{"background", "background", "priority", "priority"} {
			go wait(kind)
			synctest.Wait()
		}
		var order []string
		for range 4 {
			order = append(order, <-sent)
		}
		want := []string{"priority", "background", "priority", "background"}
		if !slices.Equal(order, want) {
			t.Fatalf("order = %v, want %v", order, want)
		}

		start := time.Now()
		go wait("priority")
		go wait("priority")
		first, second := <-sent, <-sent
		if first != "priority" || second != "priority" || time.Since(start) != 2*time.Second {
			t.Fatalf("lone priority requests = %s, %s after %v; want both a spacing apart", first, second, time.Since(start))
		}
	})
}

// A priority request held for a waiting background request is sent once
// that request gives up; it would otherwise wait forever and fail the bubble.
func TestPriorityRequestsGoOnWhenTheBackgroundOneLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Pacer{Spacing: time.Second}
		err := p.Wait(WithPriority(context.Background()))
		must.NoErr(t, err)
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		background := make(chan error, 1)
		go func() { background <- p.Wait(ctx) }()
		synctest.Wait()
		priority := make(chan error, 1)
		go func() { priority <- p.Wait(WithPriority(context.Background())) }()
		synctest.Wait()
		err = <-background
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("background wait = %v, want its deadline", err)
		}
		err = <-priority
		must.NoErr(t, err)
	})
}

// A request whose context ended before its slot came takes no slot: the
// spacing and the turn stay as the last request sent left them.
func TestCanceledRequestsTakeNoSlot(t *testing.T) {
	p := &Pacer{Spacing: time.Hour}
	ctx, cancel := context.WithCancel(WithPriority(context.Background()))
	cancel()
	err := p.Wait(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait = %v", err)
	}
	if !p.lastSent.IsZero() || p.lastPriority {
		t.Fatalf("canceled request took the slot: lastSent=%v lastPriority=%v", p.lastSent, p.lastPriority)
	}
	err = p.Wait(context.Background())
	must.NoErr(t, err)
}
