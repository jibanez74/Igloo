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

// Binary is the process-wide ffmpeg or ffprobe. Get resolves it on first use
// and builds the value from its path and `-version` banner; Cleanup removes a
// temp extraction and lets the next Get start over.
type Binary[T any] struct {
	Name string
	// EnvVar overrides the path in externalbin builds, which use PATH otherwise.
	EnvVar string
	// Embedded is the zstd payload release builds extract; externalbin builds
	// leave it empty.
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

// start confirms the binary runs before building the value: path resolution
// alone does not catch a corrupt, wrong-arch or non-executable binary, and the
// server must not boot without one. A failed binary's extraction is removed.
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

// Cleanup removes a temp extraction (a cached binary stays) and resets the
// binary, so the next Get resolves it again.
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

func runVersion(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), versionCheckTimeout)
	defer cancel()

	output, err := exec.CommandContext(ctx, path, "-version").CombinedOutput()
	ctxErr := ctx.Err()
	if ctxErr != nil {
		return "", ctxErr
	}
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(output)))
	}
	return string(output), nil
}
