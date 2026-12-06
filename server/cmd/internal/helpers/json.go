package helpers

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	gzipMinBytes    = 1400
	maxPooledBuffer = 1 << 20
)

var responseBuffers = sync.Pool{New: func() any { return new(bytes.Buffer) }}

// BestSpeed shrinks the API's JSON to about a quarter in half the CPU of the
// default level.
var gzipWriters = sync.Pool{New: func() any {
	writer, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
	return writer
}}

// WriteBody takes no request, so the wrapping middleware records the client's
// gzip answer here.
type gzipAccepter interface {
	AcceptsGzip() bool
}

func getResponseBuffer() *bytes.Buffer {
	buf := responseBuffers.Get().(*bytes.Buffer)
	buf.Reset()
	return buf
}

func putResponseBuffer(buf *bytes.Buffer) {
	if buf.Cap() <= maxPooledBuffer {
		responseBuffers.Put(buf)
	}
}

// Applied per request rather than as http.Server.ReadTimeout, which would also
// hit the hijacked watch-room WebSocket.
const readJSONTimeout = 15 * time.Second

// Writers without deadline support (httptest.ResponseRecorder) are left alone;
// the deadline is only a guard rail.
func setReadDeadline(w http.ResponseWriter, deadline time.Time) {
	_ = http.NewResponseController(w).SetReadDeadline(deadline)
}

type JSONResponse struct {
	Error   bool   `json:"error"`
	Message string `json:"message,omitempty"`
	Data    any    `json:"data,omitempty"`
}

func WriteJSON(w http.ResponseWriter, status int, data any, headers ...http.Header) error {
	buf := getResponseBuffer()
	defer putResponseBuffer(buf)

	err := json.NewEncoder(buf).Encode(data)
	if err != nil {
		return err
	}
	buf.Truncate(buf.Len() - 1)

	if len(headers) > 0 {
		for key, value := range headers[0] {
			w.Header()[key] = value
		}
	}

	w.Header().Set("Content-Type", "application/json")

	return WriteBody(w, status, buf.Bytes())
}

// The caller sets Content-Type first. Files and media never come through here:
// compressing them would take them off the sendfile path.
func WriteBody(w http.ResponseWriter, status int, body []byte) error {
	header := w.Header()

	accepter, negotiates := w.(gzipAccepter)
	isCompressible := negotiates && len(body) >= gzipMinBytes
	if isCompressible {
		header.Add("Vary", "Accept-Encoding")
	}

	compress := isCompressible && accepter.AcceptsGzip()
	if compress {
		compressed := getResponseBuffer()
		defer putResponseBuffer(compressed)

		writer := gzipWriters.Get().(*gzip.Writer)
		defer gzipWriters.Put(writer)
		writer.Reset(compressed)

		_, err := writer.Write(body)
		if err == nil {
			err = writer.Close()
		}
		if err != nil {
			return err
		}

		body = compressed.Bytes()
		header.Set("Content-Encoding", "gzip")
	}

	header.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)

	_, err := w.Write(body)

	return err
}

const maxRequestBytes int64 = 1024 * 1024

func ReadJSON(w http.ResponseWriter, r *http.Request, data any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	defer setReadDeadline(w, time.Time{})
	setReadDeadline(w, time.Now().Add(readJSONTimeout))

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	err := dec.Decode(data)
	if err != nil {
		return err
	}

	err = dec.Decode(&struct{}{})
	if !errors.Is(err, io.EOF) {
		return errors.New("body must only contain a single JSON value")
	}

	return nil
}

func ErrorJSON(w http.ResponseWriter, err error, status ...int) error {
	statusCode := http.StatusInternalServerError
	if len(status) > 0 {
		statusCode = status[0]
	}

	return WriteJSON(w, statusCode, JSONResponse{
		Error:   true,
		Message: err.Error(),
	})
}
