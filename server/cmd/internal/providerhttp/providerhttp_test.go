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
