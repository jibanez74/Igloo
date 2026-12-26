package main

import (
	"io"
	"net/http"
)

// scs.LoadAndSave wraps the writer in a type implementing only Write,
// WriteHeader and Unwrap, so io.Copy finds no io.ReaderFrom and falls back to a
// 32 KiB userspace loop for every byte of every movie, track and HLS segment
// instead of sendfile(2). Unwrap to the outermost io.ReaderFrom (chi's wrapper,
// not the raw response) so the request logger's byte counter stays accurate.
func restoreSendfile(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, alreadyCapable := w.(io.ReaderFrom)
		if alreadyCapable {
			next.ServeHTTP(w, r)
			return
		}

		readerFrom, found := unwrapReaderFrom(w)
		if !found {
			next.ServeHTTP(w, r)
			return
		}

		next.ServeHTTP(&sendfileResponseWriter{ResponseWriter: w, readerFrom: readerFrom, acceptsGzip: acceptsEncoding(r, "gzip")}, r)
	})
}

func unwrapReaderFrom(w http.ResponseWriter) (io.ReaderFrom, bool) {
	for {
		unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil, false
		}

		w = unwrapper.Unwrap()

		readerFrom, ok := w.(io.ReaderFrom)
		if ok {
			return readerFrom, true
		}
	}
}

// Also carries whether the client accepts gzip to helpers.WriteBody, which has
// no request to ask.
type sendfileResponseWriter struct {
	http.ResponseWriter
	readerFrom  io.ReaderFrom
	wroteHeader bool
	acceptsGzip bool
}

func (w *sendfileResponseWriter) AcceptsGzip() bool {
	return w.acceptsGzip
}

func (w *sendfileResponseWriter) Write(b []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *sendfileResponseWriter) WriteHeader(code int) {
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(code)
}

// Headers and the session must be committed through the wrapped chain first.
func (w *sendfileResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.readerFrom.ReadFrom(r)
}

func (w *sendfileResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
