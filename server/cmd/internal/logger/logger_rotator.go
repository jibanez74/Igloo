package logger

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

const loggerFlushInterval = time.Second

var openLogFile = os.OpenFile

// Writes are buffered (ticker, severe records, Close), not per line: a syscall
// per request line dominated idle disk writes. A hard crash can lose up to a
// second of INFO lines.
type rotatingWriter struct {
	mu            sync.Mutex
	path          string
	file          *os.File
	buf           *bufio.Writer
	size          int64
	maxBytes      int64
	flushInterval time.Duration
	closed        bool
	stop          chan struct{}
	done          chan struct{}
}

func newRotatingWriter(path string, maxBytes int64, flushInterval time.Duration) (*rotatingWriter, error) {
	if maxBytes <= 0 {
		return nil, fmt.Errorf("max bytes must be positive")
	}
	if flushInterval <= 0 {
		return nil, fmt.Errorf("flush interval must be positive")
	}

	f, err := openLogFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}

	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}

	w := &rotatingWriter{
		path:          path,
		file:          f,
		buf:           bufio.NewWriter(f),
		size:          info.Size(),
		maxBytes:      maxBytes,
		flushInterval: flushInterval,
		stop:          make(chan struct{}),
		done:          make(chan struct{}),
	}

	go w.flushLoop()
	return w, nil
}

func (w *rotatingWriter) flushLoop() {
	defer close(w.done)

	ticker := time.NewTicker(w.flushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			w.mu.Lock()
			if !w.closed {
				_ = w.flushBuffer()
			}
			w.mu.Unlock()
		}
	}
}

func (w *rotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return 0, fmt.Errorf("log writer is closed")
	}

	if w.file == nil {
		err := w.reopen()
		if err != nil {
			return 0, fmt.Errorf("failed to reopen log file: %w", err)
		}
	}

	if w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			return 0, fmt.Errorf("failed to rotate log file: %w", err)
		}
	}

	n, err := w.buf.Write(p)
	w.size += int64(n)
	if err != nil {
		w.dropBuffer()
	}
	return n, err
}

// A failed step must not leave the writer over a closed file or a sticky bufio
// error, which would end logging for good, so the live file is reopened and the
// size counter restarts.
func (w *rotatingWriter) rotate() error {
	err := w.buf.Flush()
	if err != nil {
		_ = w.file.Close()
		return w.reopenAfterFailedRotate(err)
	}

	err = w.file.Close()
	if err != nil {
		return w.reopenAfterFailedRotate(err)
	}

	err = os.Rename(w.path, w.path+".1")
	if err != nil {
		return w.reopenAfterFailedRotate(err)
	}

	f, err := openLogFile(w.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return w.reopenAfterFailedRotate(err)
	}

	w.file = f
	w.buf = bufio.NewWriter(f)
	w.size = 0
	return nil
}

func (w *rotatingWriter) reopenAfterFailedRotate(rotateErr error) error {
	return errors.Join(rotateErr, w.reopen())
}

// A failure leaves file nil, and the next write tries again. Caller holds mu.
func (w *rotatingWriter) reopen() error {
	w.file = nil
	f, err := openLogFile(w.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}

	w.file = f
	w.buf = bufio.NewWriter(f)
	w.size = 0
	return nil
}

func (w *rotatingWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return fmt.Errorf("log writer is closed")
	}
	return w.flushBuffer()
}

// Caller holds mu.
func (w *rotatingWriter) flushBuffer() error {
	if w.file == nil {
		return nil
	}
	err := w.buf.Flush()
	if err != nil {
		w.dropBuffer()
	}
	return err
}

// A bufio.Writer returns its first error for good, so one full disk would end
// logging until the next start. What it held is dropped, and leaves the size
// counter, which would otherwise rotate a file that never grew over the only
// backup. Caller holds mu.
func (w *rotatingWriter) dropBuffer() {
	w.size -= int64(w.buf.Buffered())
	w.buf.Reset(w.file)
}

func (w *rotatingWriter) Close() error {
	w.mu.Lock()

	if w.closed {
		w.mu.Unlock()
		return fmt.Errorf("log writer is already closed")
	}
	w.closed = true

	var flushErr, closeErr error
	if w.file != nil {
		flushErr = w.buf.Flush()
		closeErr = w.file.Close()
	}
	w.mu.Unlock()

	close(w.stop)
	<-w.done

	if flushErr != nil {
		return flushErr
	}
	return closeErr
}
