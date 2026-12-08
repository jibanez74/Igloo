package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/database"
	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
	"golang.org/x/sync/singleflight"
)

// Variables so tests can exercise timeout cancellation.
var (
	subtitleStartProbeTimeout = 10 * time.Second
	subtitleExtractTimeout    = 60 * time.Second
)

const (
	subtitleWebVTTContentType = "text/vtt"
	subtitleCacheTTL          = time.Hour
	subtitleCacheCleanup      = 10 * time.Minute
)

const (
	getSubtitlesLogMessage = "failed to get subtitles"
	fetchSubtitlesMessage  = "failed to fetch subtitles"
)

// The cache is keyed on the physical file, so a combined TV file is cleared for
// all its episodes.
func (app *Application) invalidateSubtitleVTTCache(kind mediaKind, fileID int64) {
	app.SubtitleVTTCacheMu.Lock()
	defer app.SubtitleVTTCacheMu.Unlock()
	app.SubtitleVTTCacheGeneration++

	prefix := helpers.SubtitleCachePrefix(string(kind), fileID)
	for key := range app.SubtitleVTTCache.Items() {
		if strings.HasPrefix(key, prefix) {
			app.SubtitleVTTCache.Delete(key)
		}
	}
}

func (app *Application) SubtitleWebVTT(w http.ResponseWriter, r *http.Request) {
	app.serveSubtitleWebVTT(w, r, mediaKindMovie)
}

func (app *Application) EpisodeSubtitleWebVTT(w http.ResponseWriter, r *http.Request) {
	app.serveSubtitleWebVTT(w, r, mediaKindEpisode)
}

type subtitleTrackRequest struct {
	Media    mediaRef
	Source   playbackSource
	Subtitle database.Subtitle
	StartSec float64
}

// trackIndex is the subtitle row order, not the raw ffprobe stream index.
func (app *Application) resolveSubtitleTrackRequest(w http.ResponseWriter, r *http.Request, kind mediaKind) (subtitleTrackRequest, bool) {
	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return subtitleTrackRequest{}, false
	}

	trackIndex, err := strconv.Atoi(chi.URLParam(r, "trackIndex"))
	if err != nil || trackIndex < 0 {
		helpers.ErrorJSON(w, errors.New("invalid subtitle track index"), http.StatusBadRequest)
		return subtitleTrackRequest{}, false
	}

	// An HLS session started with -ss has a timeline beginning at zero while tracks
	// carry absolute source timestamps; start is the offset to rebase by.
	startSec, err := parseSubtitleStartSec(r)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return subtitleTrackRequest{}, false
	}

	source, err := app.loadPlaybackSource(r.Context(), media)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(media.notFoundMessage()), http.StatusNotFound)
			return subtitleTrackRequest{}, false
		}
		app.serverError(w, err, "failed to resolve media file", "failed to fetch media", "media", media.String())
		return subtitleTrackRequest{}, false
	}

	subtitles, err := loadPlaybackSubtitles(r.Context(), app.Queries, source)
	if err != nil {
		app.serverError(w, err, getSubtitlesLogMessage, fetchSubtitlesMessage, "media", media.String())
		return subtitleTrackRequest{}, false
	}

	if trackIndex >= len(subtitles) {
		helpers.ErrorJSON(w, fmt.Errorf("subtitle track %d out of range (0–%d)", trackIndex, len(subtitles)-1), http.StatusBadRequest)
		return subtitleTrackRequest{}, false
	}

	return subtitleTrackRequest{
		Media:    media,
		Source:   source,
		Subtitle: subtitles[trackIndex],
		StartSec: startSec,
	}, true
}

func (app *Application) serveSubtitleWebVTT(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	// Capture before reading source/track rows: a rescan can commit meanwhile.
	app.SubtitleVTTCacheMu.Lock()
	generation := app.SubtitleVTTCacheGeneration
	app.SubtitleVTTCacheMu.Unlock()

	track, ok := app.resolveSubtitleTrackRequest(w, r, kind)
	if !ok {
		return
	}
	sub := track.Subtitle

	if helpers.IsBitmapSubtitleCodec(sub.Codec) {
		helpers.ErrorJSON(w, errors.New("image-based subtitles cannot be converted to WebVTT"), http.StatusUnsupportedMediaType)
		return
	}

	cacheKey := helpers.SubtitleCacheKey(string(kind), track.Source.FileID, sub.StreamIndex)

	vtt, isVTT := app.cachedSubtitleWebVTT(cacheKey, generation)
	if isVTT {
		writeSubtitleWebVTT(w, vtt, track.StartSec)
		return
	}

	ref := subtitleTrackRef{
		Kind:        kind,
		FileID:      track.Source.FileID,
		StreamIndex: sub.StreamIndex,
		SourcePath:  track.Source.FilePath,
	}
	out, err := app.extractSubtitleWebVTT(r.Context(), cacheKey, ref, generation)
	if err != nil {
		clientGone := r.Context().Err() != nil
		if clientGone {
			return
		}
		app.serverError(w, err, "subtitle extraction failed", "failed to extract subtitle track",
			"media", track.Media.String(), "stream_index", sub.StreamIndex, "codec", sub.Codec)
		return
	}

	writeSubtitleWebVTT(w, out, track.StartSec)
}

// An older request must neither renew nor overwrite a newer generation's entry.
func (app *Application) cachedSubtitleWebVTT(cacheKey string, generation uint64) ([]byte, bool) {
	app.SubtitleVTTCacheMu.Lock()
	defer app.SubtitleVTTCacheMu.Unlock()
	if generation != app.SubtitleVTTCacheGeneration {
		return nil, false
	}
	cached, _ := app.SubtitleVTTCache.Get(cacheKey)
	vtt, ok := cached.([]byte)
	if ok {
		_ = app.SubtitleVTTCache.Replace(cacheKey, vtt, subtitleCacheTTL)
	}
	return vtt, ok
}

// Runs once for every request waiting on it (every watch-room member asks at
// once). Detached from the request: players drop their subtitle request on every
// rebase, and canceling the shared run would fail all joined requests and waste
// a whole-file read for Matroska. Each caller waits in a goroutine counted in
// app.Wait before returning, so shutdown never passes Wait with a run to start.
func (app *Application) extractSubtitleWebVTT(ctx context.Context, cacheKey string, ref subtitleTrackRef, generation uint64) ([]byte, error) {
	// Buffered: a caller whose ctx ended stops reading, and the send must not
	// strand this goroutine before its app.Wait.Done.
	results := make(chan singleflight.Result, 1)
	app.Wait.Add(1)
	go func() {
		defer app.Wait.Done()

		flightKey := fmt.Sprintf("%s:g%d", cacheKey, generation)
		val, err, shared := app.SubtitleExtractGroup.Do(flightKey, func() (interface{}, error) {
			cached, found := app.cachedSubtitleWebVTT(cacheKey, generation)
			if found {
				return cached, nil
			}

			extractCtx, cancel := context.WithTimeout(app.HLS.shutdownContext(), subtitleExtractTimeout)
			defer cancel()

			out, err := app.convertSubtitleToWebVTT(extractCtx, ref)
			if err != nil {
				return nil, err
			}

			app.SubtitleVTTCacheMu.Lock()
			if generation == app.SubtitleVTTCacheGeneration {
				app.SubtitleVTTCache.Set(cacheKey, out, subtitleCacheTTL)
			}
			app.SubtitleVTTCacheMu.Unlock()
			return out, nil
		})
		results <- singleflight.Result{Val: val, Err: err, Shared: shared}
	}()

	var result singleflight.Result
	select {
	case result = <-results:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if result.Err != nil {
		return nil, result.Err
	}

	out, _ := result.Val.([]byte)
	return out, nil
}

// Uses the track's cached copy (a few KB) when there is one, else the media file
// (all of it for Matroska). Never starts or waits for a copy.
func (app *Application) convertSubtitleToWebVTT(ctx context.Context, ref subtitleTrackRef) ([]byte, error) {
	cachePath := app.cachedSubtitleTrack(ref)
	if cachePath != "" {
		out, err := app.convertCachedSubtitleToWebVTT(ctx, ref, cachePath)
		if err == nil {
			return out, nil
		}
		if ctx.Err() != nil {
			return nil, err
		}
		app.Logger.Warn("cached subtitle track could not be converted; reading the media file",
			"track", ref.String(), "error", err)
	}
	return app.FFmpeg.ExtractSubtitleAsWebVTT(ctx, ref.SourcePath, ref.StreamIndex)
}

// Uses the container's start time; reading it costs ffprobe a header look only.
func (app *Application) convertCachedSubtitleToWebVTT(ctx context.Context, ref subtitleTrackRef, cachePath string) ([]byte, error) {
	// Own probe budget, so a stuck slow share falls back to the media file.
	probeCtx, cancel := context.WithTimeout(ctx, subtitleStartProbeTimeout)
	defer cancel()
	probe, err := app.Ffprobe.GetMetadata(probeCtx, ref.SourcePath)
	if err != nil {
		return nil, fmt.Errorf("read the media file's start time: %w", err)
	}
	startSec := 0.0
	rawStart := strings.TrimSpace(probe.Format.StartTime)
	if rawStart != "" && rawStart != "N/A" {
		startSec, err = strconv.ParseFloat(rawStart, 64)
		if err != nil || math.IsNaN(startSec) || math.IsInf(startSec, 0) {
			return nil, fmt.Errorf("invalid media file start time %q", rawStart)
		}
	}
	return app.FFmpeg.ExtractCachedSubtitleAsWebVTT(ctx, cachePath, startSec)
}

func parseSubtitleStartSec(r *http.Request) (float64, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("start"))
	if raw == "" {
		return 0, nil
	}

	startSec, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, errors.New("invalid start")
	}

	// ParseFloat accepts NaN and Inf, which would corrupt the cue shifting.
	if math.IsNaN(startSec) || math.IsInf(startSec, 0) {
		return 0, errors.New("invalid start")
	}

	if startSec < 0 {
		return 0, errors.New("start must not be negative")
	}

	return startSec, nil
}

// The cache stays keyed on file and stream alone, so rebasing here costs no extra
// extraction or cache entries.
func writeSubtitleWebVTT(w http.ResponseWriter, vtt []byte, startSec float64) {
	w.Header().Set("Content-Type", subtitleWebVTTContentType)
	w.Header().Set("Cache-Control", "no-cache")
	_ = helpers.WriteBody(w, http.StatusOK, helpers.ShiftWebVTT(vtt, startSec))
}
