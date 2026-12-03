package providerhttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

// A priority request that comes after a background one already waiting for
// the next slot is sent first, and the background one follows a spacing
// later.
func TestPriorityRequestsTakeTheNextSlot(t *testing.T) {
	// The spacing leaves the priority request ample time to join the wait
	// on a loaded machine.
	p := &Pacer{Spacing: 500 * time.Millisecond}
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
	time.Sleep(50 * time.Millisecond)
	go func() {
		if p.Wait(WithPriority(context.Background())) == nil {
			sent <- "priority"
		}
	}()
	first, second := <-sent, <-sent
	if first != "priority" || second != "background" {
		t.Fatalf("order = %s, %s; want priority first", first, second)
	}
}

// A background request waiting behind a priority one gives up when its
// context ends, and one waiting after it is sent once the priority request
// leaves.
func TestBackgroundRequestsWaitForPriorityOnes(t *testing.T) {
	p := &Pacer{}
	p.RetryAfter(60 * time.Millisecond)
	priorityDone := make(chan error, 1)
	go func() { priorityDone <- p.Wait(WithPriority(context.Background())) }()
	time.Sleep(10 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := p.Wait(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("background wait = %v, want its deadline", err)
	}
	background := make(chan error, 1)
	go func() { background <- p.Wait(context.Background()) }()
	err = <-priorityDone
	if err != nil {
		t.Fatal(err)
	}
	select {
	case err = <-background:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("the background request never left after the priority one")
	}
}
