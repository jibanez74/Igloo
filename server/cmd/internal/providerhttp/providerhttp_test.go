package providerhttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
	if err != nil {
		t.Fatal(err)
	}
}

func TestPacerSpacesRequests(t *testing.T) {
	p := &Pacer{Spacing: 30 * time.Millisecond}
	start := time.Now()
	for range 3 {
		err := p.Wait(context.Background())
		if err != nil {
			t.Fatal(err)
		}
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

func TestRetryAfterOf(t *testing.T) {
	if got := RetryAfterOf("7"); got != 7*time.Second {
		t.Fatalf("seconds = %v", got)
	}
	date := time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)
	if got := RetryAfterOf(date); got < 80*time.Second || got > 90*time.Second {
		t.Fatalf("date = %v, want about 90s", got)
	}
	for _, value := range []string{"", "soon", "-3", time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat)} {
		if got := RetryAfterOf(value); got != 0 {
			t.Fatalf("%q = %v, want 0", value, got)
		}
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
		if err != nil {
			t.Fatal(err)
		}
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
		if err != nil {
			t.Fatal(err)
		}
		// It leaving wakes the background request, which would otherwise
		// wait forever and fail the bubble.
		err = <-background
		if err != nil {
			t.Fatal(err)
		}
	})
}
