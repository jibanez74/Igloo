package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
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
	subtitleExtractTimeout    = 30 * time.Minute
	openCachedWebVTT          = func(path string) (io.ReadCloser, error) { return os.Open(path) }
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
	// The track cache's sequence, read before Source and Subtitle were.
	ResolvedAt uint64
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

	// Capture before reading source/track rows: a rescan can commit meanwhile.
	resolvedAt := app.subtitleTrackCacheSnapshot()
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
		Media:      media,
		Source:     source,
		Subtitle:   subtitles[trackIndex],
		StartSec:   startSec,
		ResolvedAt: resolvedAt,
	}, true
}

func (app *Application) serveSubtitleWebVTT(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	// Capture before reading source/track rows: a rescan can commit meanwhile.
	generation := app.SubtitleVTTCache.snapshot()

	track, ok := app.resolveSubtitleTrackRequest(w, r, kind)
	if !ok {
		return
	}
	sub := track.Subtitle

	if helpers.IsBitmapSubtitleCodec(sub.Codec) {
		helpers.ErrorJSON(w, errors.New("image-based subtitles cannot be converted to WebVTT"), http.StatusUnsupportedMediaType)
		return
	}
	undecodable := helpers.IsUndecodableSubtitleCodec(sub.Codec)
	if undecodable {
		helpers.ErrorJSON(w, fmt.Errorf("%s subtitles cannot be converted to WebVTT", sub.Codec), http.StatusUnsupportedMediaType)
		return
	}

	cacheKey := helpers.SubtitleCacheKey(string(kind), track.Source.FileID, sub.StreamIndex)

	vtt, isVTT := app.SubtitleVTTCache.getAt(generation, cacheKey)
	if isVTT {
		writeSubtitleWebVTT(w, vtt, track.StartSec)
		return
	}

	// The same plan as the subtitle stream's, so a copy made for one serves the
	// other. A track converted to SubRip is not copied for this request, since
	// the conversion changes cues the direct read keeps: where that read is of
	// the whole file, the request keeps its WebVTT instead.
	plan := helpers.SubtitleMatroskaPlanFor(sub.Codec, track.Source.Container)
	keepsWebVTT := helpers.SubtitleWebVTTKeepsOutput(sub.Codec, track.Source.Container)
	ref := subtitleTrackRef{
		Kind:            kind,
		FileID:          track.Source.FileID,
		StreamIndex:     sub.StreamIndex,
		SourcePath:      track.Source.FilePath,
		ConvertToSubRip: plan == helpers.SubtitleMatroskaSubRip && !keepsWebVTT,
		AsWebVTT:        keepsWebVTT,
		ResolvedAt:      track.ResolvedAt,
	}
	copyTrack := plan == helpers.SubtitleMatroskaCopy || keepsWebVTT
	out, err := app.extractSubtitleWebVTT(r.Context(), cacheKey, ref, copyTrack, generation)
	// Logged once by the extraction that failed.
	servedAgain := err != nil && out != nil
	if servedAgain {
		err = nil
	}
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

// Runs once for every request waiting on it (every watch-room member asks at
// once). Detached from the request: players drop their subtitle request on every
// rebase, and canceling the shared run would fail all joined requests and waste
// a whole-file read for Matroska. Each caller waits in a goroutine counted in
// app.Wait before returning, so shutdown never passes Wait with a run to start.
func (app *Application) extractSubtitleWebVTT(ctx context.Context, cacheKey string, ref subtitleTrackRef, copyTrack bool, generation uint64) ([]byte, error) {
	// Shutdown may already be waiting on app.Wait if its HTTP grace period ran
	// out, so a run must not be counted once shutdown has begun.
	if !app.HLS.addWorkUnlessShuttingDown() {
		return nil, errHLSShuttingDown
	}
	// Buffered: a caller whose ctx ended stops reading, and the send must not
	// strand this goroutine before its app.Wait.Done.
	results := make(chan singleflight.Result, 1)
	go func() {
		defer app.Wait.Done()

		flightKey := fmt.Sprintf("%s:g%d", cacheKey, generation)
		if copyTrack {
			// A request made after the transcode directory moved would otherwise
			// wait here on a copy made for the old one, and leave none in the new.
			// Nor does one the track cache admits wait on the direct read of one
			// it refused, which leaves no copy and has the shorter budget.
			transcodeRoot := app.hlsTranscodeRoot()
			trackGeneration, admitted := app.admitSubtitleTrackRef(ref, transcodeRoot)
			source, _ := os.Stat(ref.SourcePath)
			copyKey := subtitleTrackCopyKey(ref, transcodeRoot, trackGeneration, source)
			flightKey += fmt.Sprintf(":%s:admitted=%t", copyKey, admitted)
		}
		val, err, shared := app.SubtitleExtractGroup.Do(flightKey, func() (interface{}, error) {
			// WebVTT that may be missing cues is answered with, but it expires
			// the TTL after it was made, however often it is asked for: what cut
			// its read short may pass.
			vtt, err := app.SubtitleVTTCache.resolveAt(generation, cacheKey, func() ([]byte, bool, error) {
				vtt, cutShort, err := app.convertSubtitleToWebVTT(ref, copyTrack)
				return vtt, !cutShort, err
			})
			servedAgain := err != nil && vtt != nil
			if servedAgain {
				app.Logger.Warn("subtitle extraction failed: serving the WebVTT that may be missing cues again until the next refresh",
					"track", ref.String(), "error", err)
			}
			return vtt, err
		})
		results <- singleflight.Result{Val: val, Err: err, Shared: shared}
	}()

	var result singleflight.Result
	select {
	case result = <-results:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	// A failed refresh of WebVTT that may be missing cues comes with that
	// WebVTT (generationCache.fillAt).
	out, _ := result.Val.([]byte)
	return out, result.Err
}

// Converts the track's copy (a few KB), making it first when copyTrack allows:
// reading the media file (all of it for Matroska) then also serves every later
// request and stream. A copy kept as WebVTT is the answer itself. Reads the
// media file directly when there is no copy to convert. The copy has its own
// budget; subtitleExtractTimeout starts after it. The bool marks WebVTT that
// may be missing cues: from a read FFmpeg logged an error in, or a copy set
// aside from one.
func (app *Application) convertSubtitleToWebVTT(ref subtitleTrackRef, copyTrack bool) ([]byte, bool, error) {
	cachePath := app.cachedSubtitleTrack(ref)
	makeCopy := cachePath == "" && copyTrack
	if makeCopy {
		converted, err := app.copySubtitleTrack(ref)
		// WebVTT converted to be kept is the answer even if it could not be kept,
		// and reading the media file again would only repeat its failure.
		answered := converted.cues != nil || err != nil
		if answered {
			return converted.cues, converted.cutShort, err
		}
		// A read FFmpeg logged an error in keeps no copy. Whenever this one
		// kept none, the longest copy set aside from such a read is converted
		// in its place, instead of the media file being read a second time.
		cachePath = app.convertibleSubtitleTrack(ref)
	}
	// A copy stopped by shutdown is no reason to start reading the file again.
	shuttingDown := app.HLS.shuttingDown()
	if shuttingDown {
		return nil, false, errHLSShuttingDown
	}

	ctx, cancel := context.WithTimeout(app.HLS.shutdownContext(), subtitleExtractTimeout)
	defer cancel()
	for cachePath != "" {
		var out []byte
		var err error
		if ref.AsWebVTT {
			out, err = readCachedWebVTT(ctx, cachePath)
		} else {
			out, err = app.convertCachedSubtitleToWebVTT(ctx, ref, cachePath)
		}
		wasSetAside := strings.HasSuffix(cachePath, subtitleTrackCutShortExt)
		if err == nil {
			return out, wasSetAside, nil
		}
		if ctx.Err() != nil {
			return nil, false, err
		}
		// A copy set aside is removed when one is kept in its place, which a
		// read that ended meanwhile may have done: that one is converted then.
		keptSince := ""
		if wasSetAside {
			keptSince = app.cachedSubtitleTrack(ref)
		}
		if keptSince == "" {
			app.Logger.Warn("cached subtitle track could not be converted; reading the media file",
				"track", ref.String(), "error", err)
		}
		cachePath = keptSince
	}
	out, diagnostics, err := app.FFmpeg.ExtractSubtitleAsWebVTT(ctx, ref.SourcePath, ref.StreamIndex)
	return out, diagnostics != "", err
}

type subtitleFileReader struct {
	ctx  context.Context
	file io.Reader
}

func (r subtitleFileReader) Read(p []byte) (int, error) {
	err := r.ctx.Err()
	if err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

// A stalled filesystem call can outlive shutdown. Only this goroutine owns
// the file, and its buffered send needs no caller left waiting for it.
func readCachedWebVTT(ctx context.Context, path string) ([]byte, error) {
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	open := openCachedWebVTT
	go func() {
		file, err := open(path)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer file.Close()
		// Sized from the file, so a large one is not held twice while read.
		var data bytes.Buffer
		sized, isFile := file.(interface{ Stat() (fs.FileInfo, error) })
		if isFile {
			info, statErr := sized.Stat()
			if statErr == nil {
				data.Grow(int(info.Size()) + bytes.MinRead)
			}
		}
		_, err = data.ReadFrom(subtitleFileReader{ctx: ctx, file: file})
		done <- result{data: data.Bytes(), err: err}
	}()
	select {
	case res := <-done:
		// Both cases may be ready. A canceled read must never fill the cache.
		err := ctx.Err()
		if err != nil {
			return nil, err
		}
		return res.data, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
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
	_ = helpers.WriteBody(w, http.StatusOK, helpers.ShiftWebVTT(helpers.EscapeWebVTTText(vtt), startSec))
}
