// Package mediabin resolves the ffmpeg/ffprobe binaries for both build
// configurations. Exactly one half is live in any build (ResolveExternal under
// externalbin, extractEmbeddedZstd and helpers without it), so reachability
// analysis reports the other half unreachable; check both tag sets before
// calling anything dead.
package mediabin

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"igloo/cmd/internal/helpers"

	"github.com/klauspost/compress/zstd"
)

const extractedBinaryMode = 0o755

func ResolveExternal(binaryName, envVar string) (string, error) {
	if path := strings.TrimSpace(os.Getenv(envVar)); path != "" {
		// HLS runs FFmpeg in its output directory, where a path relative to the
		// server's working directory would not resolve. A bare name still goes
		// through PATH.
		isBareName := !strings.ContainsRune(path, filepath.Separator)
		if isBareName {
			return path, nil
		}
		absolute, err := helpers.AbsoluteAsWritten(path)
		if err != nil {
			return "", fmt.Errorf("resolve %s: %w", envVar, err)
		}
		return absolute, nil
	}

	path, err := exec.LookPath(binaryName)
	if err != nil {
		return "", fmt.Errorf("%s binary not found on PATH; set %s or build without the externalbin tag to use embedded release payloads: %w", binaryName, envVar, err)
	}
	return path, nil
}

// Cached binaries return an empty cleanup directory so shutdown leaves them in
// place; falls back to a fresh temp-dir extraction when no cache directory is
// available.
func extractEmbeddedZstd(binaryName string, compressed []byte) (string, string, error) {
	if len(compressed) == 0 {
		return "", "", fmt.Errorf("%s binary is missing: embedded payload is empty (binary was not included at compile time)", binaryName)
	}

	binPath, err := extractToCache(binaryName, compressed)
	if err == nil {
		return binPath, "", nil
	}

	tempDir, err := os.MkdirTemp("", "igloo-"+binaryName+"-*")
	if err != nil {
		return "", "", fmt.Errorf("failed to create temp directory: %w", err)
	}

	binPath = filepath.Join(tempDir, binaryName)
	err = decompressToFile(binPath, compressed, io.Discard)
	if err != nil {
		os.RemoveAll(tempDir)
		return "", "", fmt.Errorf("failed to write %s binary: %w", binaryName, err)
	}
	return binPath, tempDir, nil
}

// The cache path is keyed by the compressed payload's hash and a sidecar .sha256
// records the decompressed binary's hash; reuse requires a match, so a corrupted
// or tampered entry is rewritten rather than executed. A missing user cache
// directory is an error, never a fall back to os.TempDir(): on a shared temp dir
// a local attacker could pre-create the binary and its marker and have it run.
// The caller falls back to a randomized temp dir instead.
func extractToCache(binaryName string, compressed []byte) (string, error) {
	dir, err := cacheEntryDir(binaryName, compressed)
	if err != nil {
		return "", err
	}
	binPath := filepath.Join(dir, binaryName)
	markerPath := binPath + ".sha256"

	marker, err := os.ReadFile(markerPath)
	if err == nil {
		want := strings.TrimSpace(string(marker))

		// A truncated marker holds no digest; treat it as a miss, never compare
		// two empty strings.
		if want != "" {
			got, err := fileSHA256(binPath)
			if err == nil && got == want {
				pruneStaleCacheEntries(filepath.Dir(dir), binaryName, filepath.Base(dir))
				return binPath, nil
			}
		}
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("failed to create cache directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, binaryName+"-*")
	if err != nil {
		return "", fmt.Errorf("failed to create cache temp file: %w", err)
	}
	tmpPath := tmp.Name()
	tmp.Close()

	digest := sha256.New()
	err = decompressToFile(tmpPath, compressed, digest)
	if err != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("failed to write cached %s binary: %w", binaryName, err)
	}

	if err := os.Rename(tmpPath, binPath); err != nil {
		os.Remove(tmpPath)
		return "", fmt.Errorf("failed to move cached %s binary in place: %w", binaryName, err)
	}

	err = writeFileAtomic(markerPath, []byte(hex.EncodeToString(digest.Sum(nil))))
	if err != nil {
		return "", fmt.Errorf("failed to write cache marker for %s: %w", binaryName, err)
	}

	pruneStaleCacheEntries(filepath.Dir(dir), binaryName, filepath.Base(dir))
	return binPath, nil
}

func decompressToFile(path string, compressed []byte, digest io.Writer) error {
	reader, err := zstd.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return fmt.Errorf("failed to open zstd payload: %w", err)
	}
	defer reader.Close()

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, extractedBinaryMode)
	if err != nil {
		return err
	}

	_, copyErr := reader.WriteTo(io.MultiWriter(f, digest))
	// O_CREATE's mode is ignored when the file pre-exists (os.CreateTemp), so
	// set it explicitly.
	chmodErr := f.Chmod(extractedBinaryMode)
	closeErr := f.Close()
	for _, err := range []error{copyErr, chmodErr, closeErr} {
		if err != nil {
			return err
		}
	}
	return nil
}

func writeFileAtomic(path string, content []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()

	_, writeErr := tmp.Write(content)
	closeErr := tmp.Close()
	for _, err := range []error{writeErr, closeErr} {
		if err != nil {
			os.Remove(tmpPath)
			return err
		}
	}

	err = os.Rename(tmpPath, path)
	if err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

// An empty digest would equal an empty .sha256 marker and validate an unreadable
// binary, so the read error is reported.
func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	_, err = io.Copy(h, f)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// A running server holds this shared lock on the entry it runs FFmpeg from, so
// that a second build starting beside it leaves the entry in place. The kernel
// drops it when the server ends, however that happens.
func lockCacheEntry(binaryName string, compressed []byte) *os.File {
	dir, err := cacheEntryDir(binaryName, compressed)
	if err != nil {
		return nil
	}
	for range 10 {
		err = os.MkdirAll(dir, 0o700)
		if err != nil {
			return nil
		}
		lock, err := os.Open(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil
		}
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH)

		isCurrent := isCacheEntryAt(lock, dir)
		if isCurrent {
			return lock
		}
		_ = lock.Close()
	}
	return nil
}

func cacheEntryDir(binaryName string, compressed []byte) (string, error) {
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("no user cache directory available: %w", err)
	}
	key := sha256.Sum256(compressed)
	return filepath.Join(cacheRoot, "igloo", "bin", binaryName+"-"+hex.EncodeToString(key[:])[:16]), nil
}

// Removes older releases' extractions so upgrades do not accumulate 100MB+
// payloads. Runs at every start: the old server may have run through the
// upgrade's first one.
func pruneStaleCacheEntries(binRoot, binaryName, keep string) {
	entries, err := os.ReadDir(binRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || name == keep || !strings.HasPrefix(name, binaryName+"-") {
			continue
		}
		staleDir := filepath.Join(binRoot, name)
		stale, err := os.Open(staleDir)
		if err != nil {
			continue
		}
		removeUnusedCacheEntry(stale, staleDir)
		_ = stale.Close()
	}
}

// entry stays open, and with it the lock, until dir is gone: a server cannot
// start from it meanwhile. Without the lock, dir may be a running server's.
func removeUnusedCacheEntry(entry *os.File, dir string) {
	err := syscall.Flock(int(entry.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	unused := err == nil && isCacheEntryAt(entry, dir)
	if unused {
		os.RemoveAll(dir)
	}
}

// Another build may remove an entry, and a server make it anew, between opening
// and locking it.
func isCacheEntryAt(entry *os.File, dir string) bool {
	opened, openedErr := entry.Stat()
	current, currentErr := os.Stat(dir)
	return openedErr == nil && currentErr == nil && os.SameFile(opened, current)
}

// dir is "" for a cached or external binary, and os.RemoveAll("") is a no-op;
// never Clean it, as Clean("") is ".".
func cleanupExtracted(binaryName, dir string) error {
	err := os.RemoveAll(dir)
	if err != nil {
		return fmt.Errorf("failed to cleanup %s: %w", binaryName, err)
	}
	return nil
}
