package main

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"igloo/cmd/internal/helpers"
)

// How long a browser keeps the answer that an image does not exist.
const missingImageCacheControl = "private, max-age=86400"

// label names the image in logs and error answers. An upstream failure answers
// 502. A 404 upstream is no failure: a deleted video or image stays gone, so it
// answers 404, cached for a day, and logs no error.
func (app *Application) proxyImage(w http.ResponseWriter, r *http.Request, client *http.Client, label string, forwardAccept bool, baseURL string, elem ...string) {
	fail := func(logMessage string, attrs ...any) {
		app.Logger.Error(logMessage, attrs...)
		helpers.ErrorJSON(w, errors.New("failed to fetch "+label), http.StatusBadGateway)
	}

	imageURL, err := url.JoinPath(baseURL, elem...)
	if err != nil {
		fail("failed to build "+label+" proxy URL", "error", err, "base_url", baseURL)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, imageURL, nil)
	if err != nil {
		fail("failed to build "+label+" proxy request", "error", err, "url", imageURL)
		return
	}

	if forwardAccept {
		w.Header().Add("Vary", "Accept")
		if accept := strings.Join(r.Header.Values("Accept"), ", "); accept != "" {
			req.Header.Set("Accept", accept)
		}
	}

	if client == nil {
		client = &http.Client{Timeout: helpers.PROVIDER_HTTP_TIMEOUT}
	}

	resp, err := client.Do(req)
	if err != nil {
		fail("failed to fetch "+label, "error", err, "url", imageURL)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		app.Logger.Debug(label+" not found upstream", "url", imageURL)
		w.Header().Set("Cache-Control", missingImageCacheControl)
		helpers.ErrorJSON(w, errors.New(label+" not found"), http.StatusNotFound)
		return
	}

	if resp.StatusCode != http.StatusOK {
		fail(label+" upstream returned an error", "status", resp.StatusCode, "url", imageURL)
		return
	}

	for _, header := range []string{"Content-Type", "Cache-Control", "ETag", "Last-Modified"} {
		value := resp.Header.Get(header)
		if value != "" {
			w.Header().Set(header, value)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	if resp.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(resp.ContentLength, 10))
	}
	w.WriteHeader(http.StatusOK)

	_, err = io.Copy(w, resp.Body)
	if err != nil {
		app.Logger.Error("failed to stream "+label+" response", "error", err, "url", imageURL)
	}
}
