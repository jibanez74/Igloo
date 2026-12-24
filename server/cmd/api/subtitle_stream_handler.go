package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/helpers"
)

const (
	subtitleStreamContentType = "video/x-matroska"
	// Bounds subtitle streams open at once; each holds an FFmpeg process.
	subtitleStreamMaxOpen    = 8
	subtitleStreamRetryAfter = "2"
)

var (
	// Silence allowed before a Void element keeps the connection alive. Also how
	// long a client that cancelled can hold the stream: Media3 only notices on the
	// next bytes, so keep it short.
	subtitleStreamKeepalive = 3 * time.Second
	// A TV seek opens the new stream before the old one releases its slot.
	subtitleStreamSlotWait = 3 * time.Second
)

func (app *Application) SubtitleStream(w http.ResponseWriter, r *http.Request) {
	app.serveSubtitleStream(w, r, mediaKindMovie)
}

func (app *Application) EpisodeSubtitleStream(w http.ResponseWriter, r *http.Request) {
	app.serveSubtitleStream(w, r, mediaKindEpisode)
}

// Every error is JSON before the first byte; a failure after it cuts the
// connection so the player sees a broken stream, not a finished one.
func (app *Application) serveSubtitleStream(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	track, ok := app.resolveSubtitleTrackRequest(w, r, kind)
	if !ok {
		return
	}
	sub := track.Subtitle

	plan := helpers.SubtitleMatroskaPlanFor(sub.Codec, track.Source.Container)
	if plan == helpers.SubtitleMatroskaUnsupported {
		helpers.ErrorJSON(w, fmt.Errorf("%s subtitles cannot be streamed", sub.Codec), http.StatusUnsupportedMediaType)
		return
	}
	ref := subtitleTrackRef{
		Kind:            kind,
		FileID:          track.Source.FileID,
		StreamIndex:     sub.StreamIndex,
		SourcePath:      track.Source.FilePath,
		ConvertToSubRip: plan == helpers.SubtitleMatroskaSubRip,
		ResolvedAt:      track.ResolvedAt,
	}

	if app.HLS.shuttingDown() {
		writeSubtitleStreamUnavailable(w, errHLSShuttingDown)
		return
	}
	acquired := app.acquireSubtitleStreamSlot(r.Context())
	if !acquired {
		clientGone := r.Context().Err() != nil
		if clientGone {
			return
		}
		writeSubtitleStreamUnavailable(w, errors.New("too many subtitle streams are open"))
		return
	}
	defer func() { <-app.SubtitleStreamSlots }()

	// Shutdown ends the stream like a client leaving, with no error to act on.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stopOnShutdown := context.AfterFunc(app.HLS.shutdownContext(), cancel)
	defer stopOnShutdown()

	opened, err := app.openSubtitleStream(ctx, ref, track.StartSec)
	if err != nil {
		clientGone := r.Context().Err() != nil
		if clientGone {
			return
		}
		if app.HLS.shuttingDown() {
			writeSubtitleStreamUnavailable(w, errHLSShuttingDown)
			return
		}
		app.serverError(w, err, "subtitle stream failed to start", "failed to stream subtitle track",
			"media", track.Media.String(), "stream_index", sub.StreamIndex, "codec", sub.Codec)
		return
	}
	defer opened.cancel()
	fromCache := opened.cachePath != ""
	if !fromCache {
		app.scheduleSubtitleTrackCache(ctx, ref)
	}

	w.Header().Set("Content-Type", subtitleStreamContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	relayErr := writeSubtitleStreamHeader(w, controller.Flush, opened.header)
	if relayErr == nil {
		var editCluster func([]byte)
		isSubRip := helpers.IsSubRipMatroskaHeader(opened.header)
		if isSubRip {
			editCluster = helpers.ReplaceSubRipHardSpaces
		}
		relayErr = helpers.RelayMatroskaElements(opened.src, w, controller.Flush, subtitleStreamKeepalive, editCluster)
	}
	// FFmpeg closes its output just before exiting; stopping it then would turn a
	// good run into a failed one.
	if relayErr != nil {
		opened.cancel()
	}
	waitErr := opened.stream.Wait()
	// A player leaving in the last moment kills FFmpeg; that is no stream failure.
	endedByCaller := r.Context().Err() != nil || app.HLS.shuttingDown()
	if endedByCaller {
		return
	}

	failure := relayErr
	if failure == nil {
		failure = waitErr
	}
	if failure != nil {
		app.Logger.Error("subtitle stream failed",
			"media", track.Media.String(),
			"stream_index", sub.StreamIndex,
			"codec", sub.Codec,
			"from_cache", fromCache,
			"error", failure,
			"ffmpeg_error", waitErr,
		)
		// A copy that breaks off would break every later stream, and serving marks it
		// used so the sweep would keep it. A player that stopped reading proves
		// nothing.
		readFailed := !errors.Is(relayErr, helpers.ErrMatroskaRelayWrite)
		if fromCache && readFailed {
			removeErr := os.Remove(opened.cachePath)
			if removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				app.Logger.Warn("could not remove a broken cached subtitle track", "path", opened.cachePath, "error", removeErr)
			}
		}
		panic(http.ErrAbortHandler)
	}
}

func writeSubtitleStreamHeader(w io.Writer, flush func() error, header []byte) error {
	_, err := w.Write(header)
	if err == nil {
		err = flush()
	}
	if err != nil {
		return fmt.Errorf("%w: %w", helpers.ErrMatroskaRelayWrite, err)
	}
	return nil
}

func writeSubtitleStreamUnavailable(w http.ResponseWriter, err error) {
	w.Header().Set("Retry-After", subtitleStreamRetryAfter)
	helpers.ErrorJSON(w, err, http.StatusServiceUnavailable)
}

func (app *Application) acquireSubtitleStreamSlot(ctx context.Context) bool {
	select {
	case app.SubtitleStreamSlots <- struct{}{}:
		return true
	default:
	}

	timer := time.NewTimer(subtitleStreamSlotWait)
	defer timer.Stop()
	select {
	case app.SubtitleStreamSlots <- struct{}{}:
		return true
	case <-timer.C:
		return false
	case <-ctx.Done():
		return false
	}
}

type openedSubtitleStream struct {
	stream    ffmpeg.SubtitleStream
	src       *bufio.Reader
	header    []byte
	cachePath string
	cancel    context.CancelFunc
}

func (app *Application) openSubtitleStream(ctx context.Context, ref subtitleTrackRef, startSec float64) (openedSubtitleStream, error) {
	cachePath := app.cachedSubtitleTrack(ref)
	if cachePath != "" {
		opened, err := app.startSubtitleStream(ctx, ffmpeg.SubtitleStreamParams{
			InputPath: cachePath,
			FromCache: true,
			StartSec:  startSec,
		})
		if err == nil {
			opened.cachePath = cachePath
			return opened, nil
		}
		if ctx.Err() != nil {
			return openedSubtitleStream{}, err
		}
		app.Logger.Warn("cached subtitle track could not be streamed; reading the media file",
			"track", ref.String(), "error", err)
		_ = os.Remove(cachePath)
	}
	return app.startSubtitleStream(ctx, ffmpeg.SubtitleStreamParams{
		InputPath:       ref.SourcePath,
		StreamIndex:     ref.StreamIndex,
		ConvertToSubRip: ref.ConvertToSubRip,
		StartSec:        startSec,
	})
}

// Tracks is written before any packet, so reading it primes the stream.
func (app *Application) startSubtitleStream(ctx context.Context, params ffmpeg.SubtitleStreamParams) (openedSubtitleStream, error) {
	processCtx, cancel := context.WithCancel(ctx)
	stream, err := app.FFmpeg.StreamSubtitleMatroska(processCtx, params)
	if err != nil {
		cancel()
		return openedSubtitleStream{}, err
	}

	src := bufio.NewReader(stream)
	header, err := helpers.ReadMatroskaHeader(src)
	if err != nil {
		cancel()
		waitErr := stream.Wait()
		return openedSubtitleStream{}, fmt.Errorf("read subtitle stream header: %w (ffmpeg: %v)", err, waitErr)
	}
	return openedSubtitleStream{stream: stream, src: src, header: header, cancel: cancel}, nil
}
