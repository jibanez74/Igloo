package mediabin

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const versionCheckTimeout = 5 * time.Second

type Binary[T any] struct {
	Name     string
	EnvVar   string
	Embedded []byte
	Build    func(path, versionOutput string) T

	mu           sync.Mutex
	value        T
	ready        bool
	extractedDir string
}

func (b *Binary[T]) Get() (T, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.ready {
		return b.value, nil
	}

	path, extractedDir, err := b.resolve()
	if err != nil {
		var zero T
		return zero, err
	}
	value, err := b.start(path, extractedDir)
	if err != nil {
		var zero T
		return zero, err
	}

	b.value = value
	b.ready = true
	b.extractedDir = extractedDir
	return value, nil
}

// Path resolution alone does not catch a corrupt, wrong-arch or non-executable
// binary, and the server must not boot without one.
func (b *Binary[T]) start(path, extractedDir string) (T, error) {
	var zero T
	versionOutput, err := runVersion(path)
	if err != nil {
		cleanupErr := cleanupExtracted(b.Name, extractedDir)
		if cleanupErr != nil {
			return zero, fmt.Errorf("%s binary at %s is not executable: %w (cleanup failed: %v)", b.Name, path, err, cleanupErr)
		}
		return zero, fmt.Errorf("%s binary at %s is not executable: %w", b.Name, path, err)
	}
	return b.Build(path, versionOutput), nil
}

func (b *Binary[T]) Cleanup() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	err := cleanupExtracted(b.Name, b.extractedDir)
	if err != nil {
		return err
	}

	var zero T
	b.value = zero
	b.ready = false
	b.extractedDir = ""
	return nil
}

// Command prepares a run of FFmpeg or ffprobe that, on Linux, does not outlive
// the server.
func Command(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.SysProcAttr = childProcessAttributes()
	return cmd
}

func runVersion(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), versionCheckTimeout)
	defer cancel()

	output, err := Command(ctx, path, "-version").CombinedOutput()
	ctxErr := ctx.Err()
	if ctxErr != nil {
		return "", ctxErr
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}
