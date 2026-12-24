// Package scannertest holds the test doubles the movie, music, and TV scanner
// suites share: a level-capturing logger, a row counter, database setup, and
// ffprobe stubs.
package scannertest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"igloo/cmd/internal/ffprobe"
)

type LogEntry struct {
	Msg  string
	Args []any
}

type Logger struct {
	mu           sync.Mutex
	DebugEntries []LogEntry
	InfoEntries  []LogEntry
	WarnEntries  []LogEntry
	ErrorEntries []LogEntry
}

func (l *Logger) log(entries *[]LogEntry, msg string, args []any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	*entries = append(*entries, LogEntry{Msg: msg, Args: append([]any(nil), args...)})
}

func (l *Logger) Debug(msg string, args ...any) { l.log(&l.DebugEntries, msg, args) }
func (l *Logger) Info(msg string, args ...any)  { l.log(&l.InfoEntries, msg, args) }
func (l *Logger) Warn(msg string, args ...any)  { l.log(&l.WarnEntries, msg, args) }
func (l *Logger) Error(msg string, args ...any) { l.log(&l.ErrorEntries, msg, args) }

func (l *Logger) WarnMentions(msg, needle string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return mentions(l.WarnEntries, msg, needle) > 0
}

func (l *Logger) WarnCount(msg, needle string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return mentions(l.WarnEntries, msg, needle)
}

func (l *Logger) DebugMentions(msg, needle string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return mentions(l.DebugEntries, msg, needle) > 0
}

func (l *Logger) ErrorCount(msg string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	count := 0
	for _, entry := range l.ErrorEntries {
		if entry.Msg == msg {
			count++
		}
	}
	return count
}

func mentions(entries []LogEntry, msg, needle string) int {
	count := 0
	for _, entry := range entries {
		if entry.Msg != msg {
			continue
		}
		for _, arg := range entry.Args {
			if strings.Contains(argText(arg), needle) {
				count++
				break
			}
		}
	}
	return count
}

func argText(arg any) string {
	switch value := arg.(type) {
	case string:
		return value
	case error:
		return value.Error()
	case fmt.Stringer:
		return value.String()
	}
	return ""
}

// SettledNow is two minutes ahead, past scanner.FileQuietPeriod.
func SettledNow() time.Time {
	return time.Now().Add(2 * time.Minute)
}

func WriteFile(t testing.TB, path, contents string) string {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		t.Fatalf("create directory for %s: %v", path, err)
	}
	err = os.WriteFile(path, []byte(contents), 0o644)
	if err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

func WaitForGroup(t testing.TB, wait *sync.WaitGroup, timeout time.Duration, what string) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		wait.Wait()
		close(done)
	}()
	WaitForSignal(t, done, timeout, what)
}

func WaitForSignal(t testing.TB, signal <-chan struct{}, timeout time.Duration, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(timeout):
		t.Fatalf("%s did not happen within %s", what, timeout)
	}
}

func InotifyInstances(t testing.TB) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skip("no /proc/self/fd")
	}
	count := 0
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
		if err == nil && strings.Contains(target, "inotify") {
			count++
		}
	}
	return count
}

func CountRows(t testing.TB, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var count int
	err := db.QueryRow(query, args...).Scan(&count)
	if err != nil {
		t.Fatalf("count rows: %v", err)
	}
	return count
}

type Probe struct {
	Callback func(context.Context, string) (*ffprobe.FfprobeResult, error)
}

func (p *Probe) GetMetadata(ctx context.Context, path string) (*ffprobe.FfprobeResult, error) {
	return p.Callback(ctx, path)
}

func (p *Probe) GetAudioMetadata(ctx context.Context, path string) (*ffprobe.FfprobeResult, error) {
	return p.Callback(ctx, path)
}

// CountingProbe: Hook answers when set, else a copy of Default. Scanners probe
// on worker goroutines, so the counter is locked.
type CountingProbe struct {
	mu      sync.Mutex
	calls   int
	Hook    func(context.Context, string) (*ffprobe.FfprobeResult, error)
	Default *ffprobe.FfprobeResult
}

func (p *CountingProbe) GetMetadata(ctx context.Context, path string) (*ffprobe.FfprobeResult, error) {
	p.mu.Lock()
	p.calls++
	hook := p.Hook
	p.mu.Unlock()
	if hook != nil {
		return hook(ctx, path)
	}
	if p.Default == nil {
		return nil, errors.New("no probe result configured")
	}
	result := *p.Default
	return &result, nil
}

func (p *CountingProbe) GetAudioMetadata(ctx context.Context, path string) (*ffprobe.FfprobeResult, error) {
	return p.GetMetadata(ctx, path)
}

func (p *CountingProbe) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// GateProbe holds requests until Release. Entered reports are dropped once
// its buffer is full so repeated requests never block.
type GateProbe struct {
	Result  *ffprobe.FfprobeResult
	Entered chan string
	Release func()
	release chan struct{}
}

func NewGateProbe(result *ffprobe.FfprobeResult) *GateProbe {
	p := &GateProbe{Result: result, Entered: make(chan string, 16), release: make(chan struct{})}
	p.Release = sync.OnceFunc(func() { close(p.release) })
	return p
}

func (p *GateProbe) GetMetadata(ctx context.Context, path string) (*ffprobe.FfprobeResult, error) {
	select {
	case p.Entered <- path:
	default:
	}
	select {
	case <-p.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if p.Result == nil {
		return nil, errors.New("no probe result configured")
	}
	result := *p.Result
	return &result, nil
}

func (p *GateProbe) GetAudioMetadata(ctx context.Context, path string) (*ffprobe.FfprobeResult, error) {
	return p.GetMetadata(ctx, path)
}

func (p *GateProbe) WaitEntered(t testing.TB, timeout time.Duration, what string) string {
	t.Helper()
	select {
	case path := <-p.Entered:
		return path
	case <-time.After(timeout):
		t.Fatalf("%s did not happen within %s", what, timeout)
		return ""
	}
}
