package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"igloo/cmd/internal/aiff"
	"igloo/cmd/internal/helpers"

	"github.com/go-chi/chi/v5"
)

const (
	// Players issue a range request per seek and refill, and the database has one
	// shared connection, so resolving the file each time puts playback behind the
	// scanner. Deletion and rescans evict explicitly; the TTL is the backstop.
	streamFileCacheTTL   = time.Minute
	streamFileCacheSweep = 2 * time.Minute
)

type streamFile struct {
	Path        string
	Name        string
	ContentType string
}

func movieStreamFileKey(movieID int64) string {
	return movieRef(movieID).String()
}

func episodeStreamFileKey(episodeID int64) string {
	return episodeRef(episodeID).String()
}

func trackStreamFileKey(trackID int64) string {
	return "track:" + strconv.FormatInt(trackID, 10)
}

func (app *Application) movieStreamFile(ctx context.Context, movieID int64) (streamFile, error) {
	return app.StreamFileCache.resolve(movieStreamFileKey(movieID), func() (streamFile, error) {
		movie, err := app.Queries.GetMovieForDirectStream(ctx, movieID)
		if err != nil {
			return streamFile{}, err
		}
		return streamFile{
			Path:        movie.FilePath,
			Name:        movie.FileName,
			ContentType: videoContentType(movie.Container, movie.MimeType),
		}, nil
	})
}

// Resolves the file playback uses (lowest file id). Cached per episode, not per
// file: a rescan evicts every episode a file backs.
func (app *Application) episodeStreamFile(ctx context.Context, episodeID int64) (streamFile, error) {
	return app.StreamFileCache.resolve(episodeStreamFileKey(episodeID), func() (streamFile, error) {
		file, err := app.Queries.GetShowFileForEpisode(ctx, episodeID)
		if err != nil {
			return streamFile{}, err
		}
		return streamFile{
			Path:        file.FilePath,
			Name:        file.FileName,
			ContentType: videoContentType(file.Container, file.MimeType),
		}, nil
	})
}

func (app *Application) serveStreamFile(w http.ResponseWriter, r *http.Request, kind mediaKind) {
	media, err := parseMediaID(chi.URLParam(r, "id"), kind)
	if err != nil {
		helpers.ErrorJSON(w, err, http.StatusBadRequest)
		return
	}

	streamFileFor := app.movieStreamFile
	if media.Kind == mediaKindEpisode {
		streamFileFor = app.episodeStreamFile
	}
	file, err := streamFileFor(r.Context(), media.ID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			helpers.ErrorJSON(w, errors.New(media.notFoundMessage()), http.StatusNotFound)
			return
		}

		app.serverError(w, err, "failed to resolve media for streaming", "failed to fetch media from server",
			"media", media.String())
		return
	}

	err = serveMediaFile(w, r, file.Path, file.Name, file.ContentType)
	if err != nil {
		app.logStreamFailure(err, "failed to stream media file", "path", file.Path, "media", media.String())
	}
}

// A missing file (404) or audio with no WAV form (415) says something about the
// library, not that the server failed.
func (app *Application) logStreamFailure(err error, message string, attrs ...any) {
	args := append([]any{"error", err}, attrs...)
	answered := errors.Is(err, fs.ErrNotExist) || errors.Is(err, aiff.ErrUnsupported)
	if answered {
		app.Logger.Warn(message, args...)
		return
	}
	app.Logger.Error(message, args...)
}

func (app *Application) trackStreamFile(ctx context.Context, trackID int64) (streamFile, error) {
	return app.StreamFileCache.resolve(trackStreamFileKey(trackID), func() (streamFile, error) {
		track, err := app.Queries.GetTrackForDirectStream(ctx, trackID)
		if err != nil {
			return streamFile{}, err
		}
		return streamFile{
			Path:        track.FilePath,
			Name:        track.FileName,
			ContentType: track.MimeType,
		}, nil
	})
}

// A strong validator from size and nanosecond mtime enables If-None-Match and
// byte-exact If-Range, which one-second Last-Modified cannot.
func strongFileETag(stat os.FileInfo) string {
	return fmt.Sprintf("\"%x-%x\"", stat.Size(), stat.ModTime().UnixNano())
}

// Returns the failure so the caller logs it with its own context; nil means the
// body was served, or that the client left.
func serveMediaFile(w http.ResponseWriter, r *http.Request, path string, name string, contentType string) error {
	file, stat, err := openMediaFile(w, path)
	if err != nil {
		return err
	}
	defer file.Close()

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("ETag", strongFileETag(stat))

	return serveFileContent(w, r, name, stat.ModTime(), file, file)
}

// Keeps the error that ended the body, which http.ServeContent drops.
type bodyErrorWriter struct {
	http.ResponseWriter
	err error
}

func (w *bodyErrorWriter) ReadFrom(r io.Reader) (int64, error) {
	n, err := io.Copy(w.ResponseWriter, r)
	w.err = err
	return n, err
}

// Returns the error that kept file, which content reads, from being served to
// the end. A client that went away is none.
func serveFileContent(w http.ResponseWriter, r *http.Request, name string, modTime time.Time, content io.ReadSeeker, file *os.File) error {
	body := &bodyErrorWriter{ResponseWriter: w}
	http.ServeContent(body, r, name, modTime, content)
	if body.err == nil {
		return nil
	}

	var readErr *fs.PathError
	isReadErr := errors.As(body.err, &readErr)
	if isReadErr {
		return body.err
	}

	// sendfile reports the file's failure and the connection's alike, and stops
	// where it failed: only a broken file fails there again.
	var syscallErr *os.SyscallError
	isAmbiguous := errors.As(body.err, &syscallErr) && syscallErr.Syscall == "sendfile"
	if !isAmbiguous {
		return nil
	}
	_, err := file.Read(make([]byte, 1))
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// Like serveMediaFile, for the player of an AIFF track in a browser that plays
// only WAV.
func serveAIFFAsWAV(w http.ResponseWriter, r *http.Request, path string, name string) error {
	file, stat, err := openMediaFile(w, path)
	if err != nil {
		return err
	}
	defer file.Close()

	wav, err := aiff.WAV(file, stat.Size())
	if err != nil {
		if errors.Is(err, aiff.ErrUnsupported) {
			helpers.ErrorJSON(w, errors.New("this track cannot be served as WAV"), http.StatusUnsupportedMediaType)
			return err
		}

		helpers.ErrorJSON(w, errors.New("failed to read media file"))
		return err
	}

	w.Header().Set("Content-Type", "audio/wav")
	// Raise the number when aiff.WAV makes other bytes of the same file. The
	// file's date would stay the same then, so it is not sent.
	w.Header().Set("ETag", strings.TrimSuffix(strongFileETag(stat), "\"")+"-wav1\"")

	return serveFileContent(w, r, name, time.Time{}, wav, file)
}

// Answers the request itself when it fails.
func openMediaFile(w http.ResponseWriter, path string) (*os.File, os.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			helpers.ErrorJSON(w, errors.New("media file not found"), http.StatusNotFound)
			return nil, nil, err
		}

		helpers.ErrorJSON(w, errors.New("failed to open media file"))
		return nil, nil, err
	}

	stat, err := file.Stat()
	if err != nil {
		_ = file.Close()
		helpers.ErrorJSON(w, errors.New("failed to read media file"))
		return nil, nil, err
	}
	return file, stat, nil
}
