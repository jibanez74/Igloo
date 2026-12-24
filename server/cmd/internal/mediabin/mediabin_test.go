package mediabin

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"igloo/cmd/internal/fakebin"
	"igloo/cmd/internal/must"

	"github.com/klauspost/compress/zstd"
)

func zstdCompress(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := zstd.NewWriter(&buf)
	must.NoErr(t, err, "failed to create zstd writer")
	_, err = w.Write(payload)
	must.NoErr(t, err, "failed to compress payload")
	err = w.Close()
	must.NoErr(t, err, "failed to close zstd writer")
	return buf.Bytes()
}

func TestResolveExternal(t *testing.T) {
	const envVar = "IGLOO_TEST_MEDIABIN_PATH"

	t.Run("prefers the trimmed override", func(t *testing.T) {
		t.Setenv(envVar, "  /opt/media/fakebin  ")
		t.Setenv("PATH", t.TempDir())

		path, err := ResolveExternal("fakebin", envVar)
		if err != nil || path != "/opt/media/fakebin" {
			t.Fatalf("ResolveExternal = %q, %v; want the trimmed override", path, err)
		}
	})

	t.Run("anchors a relative override to the working directory", func(t *testing.T) {
		t.Chdir(t.TempDir())
		workDir, err := os.Getwd()
		must.NoErr(t, err, "failed to read the working directory")
		t.Setenv(envVar, "bin/../tools/fakebin")

		path, err := ResolveExternal("fakebin", envVar)
		want := workDir + "/bin/../tools/fakebin"
		if err != nil || path != want {
			t.Fatalf("ResolveExternal = %q, %v; want %q", path, err, want)
		}
	})

	t.Run("leaves a bare override name to PATH", func(t *testing.T) {
		t.Setenv(envVar, "fakebin")

		path, err := ResolveExternal("fakebin", envVar)
		if err != nil || path != "fakebin" {
			t.Fatalf("ResolveExternal = %q, %v; want the bare name", path, err)
		}
	})

	t.Run("falls back to PATH when the override is blank", func(t *testing.T) {
		binary := fakebin.Write(t, "fakebin", "")
		t.Setenv(envVar, "   ")
		t.Setenv("PATH", filepath.Dir(binary))

		path, err := ResolveExternal("fakebin", envVar)
		if err != nil || path != binary {
			t.Fatalf("ResolveExternal = %q, %v; want %q from PATH", path, err, binary)
		}
	})

	t.Run("names the override when the binary is missing", func(t *testing.T) {
		t.Setenv(envVar, "")
		t.Setenv("PATH", t.TempDir())

		_, err := ResolveExternal("fakebin", envVar)
		if err == nil || !strings.Contains(err.Error(), "fakebin binary not found") || !strings.Contains(err.Error(), envVar) {
			t.Fatalf("error = %v, want a not-found error naming %s", err, envVar)
		}
	})
}

func TestExtractEmbeddedZstdUsesCacheAcrossCalls(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	payload := []byte("fake-binary-payload")
	compressed := zstdCompress(t, payload)

	firstPath, firstDir, err := extractEmbeddedZstd("fakebin", compressed)
	must.NoErr(t, err, "first extract failed")
	if firstDir != "" {
		t.Fatalf("cached extraction should return an empty cleanup dir, got %q", firstDir)
	}

	content, err := os.ReadFile(firstPath)
	must.NoErr(t, err, "extracted binary missing")
	if string(content) != string(payload) {
		t.Fatal("extracted binary does not match the decompressed payload")
	}

	info, err := os.Stat(firstPath)
	must.NoErr(t, err, "failed to stat extracted binary")
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("expected mode 0755, got %v", info.Mode().Perm())
	}

	firstInfo := info

	secondPath, secondDir, err := extractEmbeddedZstd("fakebin", compressed)
	must.NoErr(t, err, "second extract failed")
	if secondPath != firstPath {
		t.Fatalf("expected cache reuse of %q, got %q", firstPath, secondPath)
	}
	if secondDir != "" {
		t.Fatalf("cached extraction should return an empty cleanup dir, got %q", secondDir)
	}

	info, err = os.Stat(secondPath)
	must.NoErr(t, err, "cached binary missing after reuse")
	// A rewrite goes through a temp file and a rename, so it shows up as a
	// different inode even when the content and timestamps agree.
	if !os.SameFile(firstInfo, info) {
		t.Fatal("cached binary was rewritten on reuse")
	}

	// Shutdown hands the empty cleanup dir back; the cached binary must
	// survive it for the next boot.
	err = cleanupExtracted("fakebin", secondDir)
	must.NoErr(t, err, "cleanup of a cached extraction failed")
	_, err = os.Stat(secondPath)
	must.NoErr(t, err, "cached binary did not survive cleanup")
}

func TestExtractEmbeddedZstdRewritesCorruptedCacheEntry(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	payload := []byte("fake-binary-payload")
	compressed := zstdCompress(t, payload)

	binPath, _, err := extractEmbeddedZstd("fakebin", compressed)
	must.NoErr(t, err, "extract failed")

	err = os.WriteFile(binPath, []byte("tampered"), 0o755)
	must.NoErr(t, err, "failed to corrupt cache entry")

	binPath, _, err = extractEmbeddedZstd("fakebin", compressed)
	must.NoErr(t, err, "re-extract failed")

	restored, err := os.ReadFile(binPath)
	must.NoErr(t, err, "failed to read restored binary")
	if string(restored) != string(payload) {
		t.Fatal("corrupted cache entry was not rewritten from the payload")
	}
}

// An empty marker holds no digest, and hashing a missing binary used to yield
// an empty string too — so the cache check compared "" to "" and handed back a
// path with no binary at it.
func TestExtractEmbeddedZstdRewritesEntryWithEmptyMarker(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	payload := []byte("fake-binary-payload")
	compressed := zstdCompress(t, payload)

	binPath, _, err := extractEmbeddedZstd("fakebin", compressed)
	must.NoErr(t, err, "extract failed")

	err = os.WriteFile(binPath+".sha256", []byte("  \n"), 0o644)
	must.NoErr(t, err, "failed to truncate cache marker")
	err = os.Remove(binPath)
	must.NoErr(t, err, "failed to remove cached binary")

	binPath, _, err = extractEmbeddedZstd("fakebin", compressed)
	must.NoErr(t, err, "re-extract failed")

	restored, err := os.ReadFile(binPath)
	must.NoErr(t, err, "failed to read restored binary")
	if string(restored) != string(payload) {
		t.Fatal("empty marker was accepted as a cache hit instead of re-extracting")
	}
}

func TestExtractEmbeddedZstdPrunesOldVersions(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	oldPath, _, err := extractEmbeddedZstd("fakebin", zstdCompress(t, []byte("version-one")))
	must.NoErr(t, err, "extract of old version failed")

	newPath, _, err := extractEmbeddedZstd("fakebin", zstdCompress(t, []byte("version-two")))
	must.NoErr(t, err, "extract of new version failed")

	_, err = os.Stat(filepath.Dir(oldPath))
	if !os.IsNotExist(err) {
		t.Fatalf("expected old version dir to be pruned, stat err: %v", err)
	}
	_, err = os.Stat(newPath)
	must.NoErr(t, err, "new version missing after prune")
}

// A second build deleted the FFmpeg of the server beside it, and nothing played
// there until its next restart.
func TestExtractEmbeddedZstdKeepsTheEntryOfARunningServer(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	oldPayload, newPayload := zstdCompress(t, []byte("version-one")), zstdCompress(t, []byte("version-two"))

	oldServers := []*os.File{lockCacheEntry("fakebin", oldPayload), lockCacheEntry("fakebin", oldPayload)}
	oldPath, _, err := extractEmbeddedZstd("fakebin", oldPayload)
	must.NoErr(t, err, "extract of old version failed")

	for _, oldServer := range oldServers {
		_, _, err = extractEmbeddedZstd("fakebin", newPayload)
		must.NoErr(t, err, "start of the new version")
		_, err = os.Stat(oldPath)
		must.NoErr(t, err, "the running server's binary was pruned")
		must.NoErr(t, oldServer.Close(), "the old server ends")
	}

	// An upgrade that overlapped with the old server leaves nothing for good.
	newPath, _, err := extractEmbeddedZstd("fakebin", newPayload)
	must.NoErr(t, err, "next start of the new version")
	_, err = os.Stat(filepath.Dir(oldPath))
	if !os.IsNotExist(err) {
		t.Fatalf("expected the old version to go once no server used it, stat err: %v", err)
	}
	_, err = os.Stat(newPath)
	must.NoErr(t, err, "new version missing after prune")
}

// As two services do after a reboot, each finding the files of both.
func TestTwoBuildsStartingAtOnceKeepTheirEntries(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	payloads := [][]byte{zstdCompress(t, []byte("version-one")), zstdCompress(t, []byte("version-two"))}

	for range 300 {
		paths, locks, errs := make([]string, 2), make([]*os.File, 2), make([]error, 2)
		var wg sync.WaitGroup
		for i, payload := range payloads {
			wg.Go(func() {
				locks[i] = lockCacheEntry("fakebin", payload)
				paths[i], _, errs[i] = extractEmbeddedZstd("fakebin", payload)
			})
		}
		wg.Wait()

		for i, path := range paths {
			must.NoErr(t, errs[i], "start")
			_, err := os.Stat(path)
			must.NoErr(t, err, "a server that started has its binary")
		}
		for _, lock := range locks {
			must.NoErr(t, lock.Close(), "server ends")
		}
	}
}

// The lock a server waited for while its entry was removed is on nothing.
func TestLockCacheEntryHoldsTheEntryMadeAfterARemoval(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	payload := zstdCompress(t, []byte("version-one"))
	dir, err := cacheEntryDir("fakebin", payload)
	must.NoErr(t, err)
	must.NoErr(t, os.MkdirAll(dir, 0o700))
	removing, err := os.Open(dir)
	must.NoErr(t, err)
	must.NoErr(t, syscall.Flock(int(removing.Fd()), syscall.LOCK_EX))

	locked := make(chan *os.File, 1)
	go func() { locked <- lockCacheEntry("fakebin", payload) }()
	time.Sleep(100 * time.Millisecond)
	must.NoErr(t, os.RemoveAll(dir))
	must.NoErr(t, removing.Close())
	lock := <-locked
	defer lock.Close()

	path, _, err := extractEmbeddedZstd("fakebin", payload)
	must.NoErr(t, err)
	entry, err := os.Open(dir)
	must.NoErr(t, err)
	defer entry.Close()
	removeUnusedCacheEntry(entry, dir)
	_, err = os.Stat(path)
	must.NoErr(t, err, "the running server's binary was removed")
}

func TestRemoveUnusedCacheEntry(t *testing.T) {
	const linuxOPath = 0x200000
	for _, tt := range []struct {
		name   string
		flag   int
		change func(t *testing.T, dir string)
		stays  bool
	}{
		{"unused", os.O_RDONLY, func(*testing.T, string) {}, false},
		// flock refuses an O_PATH descriptor with EBADF, as NFS does a read-only one.
		{"cannot be locked", linuxOPath, func(t *testing.T, _ string) {
			if runtime.GOOS != "linux" {
				t.Skip("O_PATH is Linux only")
			}
		}, true},
		{"removed and made anew since it was opened", os.O_RDONLY, func(t *testing.T, dir string) {
			must.NoErr(t, os.Remove(dir))
			must.NoErr(t, os.Mkdir(dir, 0o700))
		}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "fakebin-1")
			must.NoErr(t, os.Mkdir(dir, 0o700))
			entry, err := os.OpenFile(dir, tt.flag, 0)
			must.NoErr(t, err)
			defer entry.Close()

			tt.change(t, dir)
			removeUnusedCacheEntry(entry, dir)
			_, err = os.Stat(dir)
			must.Eq(t, "stays", err == nil, tt.stays)
		})
	}
}

// ffmpeg and ffprobe share one cache root, so pruning one binary's old
// releases must leave the other binary's entries alone.
func TestExtractEmbeddedZstdPruneKeepsOtherBinaries(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	otherPath, _, err := extractEmbeddedZstd("otherbin", zstdCompress(t, []byte("other-version-one")))
	must.NoErr(t, err, "extract of the other binary failed")

	oldPath, _, err := extractEmbeddedZstd("fakebin", zstdCompress(t, []byte("version-one")))
	must.NoErr(t, err, "extract of old version failed")

	_, _, err = extractEmbeddedZstd("fakebin", zstdCompress(t, []byte("version-two")))
	must.NoErr(t, err, "extract of new version failed")

	_, err = os.Stat(filepath.Dir(oldPath))
	if !os.IsNotExist(err) {
		t.Fatalf("expected the old fakebin dir to be pruned, stat err: %v", err)
	}
	_, err = os.Stat(otherPath)
	must.NoErr(t, err, "the other binary's cache entry was pruned")
}

// Without a user cache directory the extraction must land in a randomized
// temp dir, never in a predictable path under the shared os.TempDir(): the
// cache path is derived only from the payload hash, so a shared-temp cache
// could be pre-seeded by a local attacker with a matching .sha256 marker and
// would then pass the digest check and be executed.
func TestExtractEmbeddedZstdFallsBackToTempDirWithoutCacheDir(t *testing.T) {
	tempRoot := t.TempDir()
	t.Setenv("TMPDIR", tempRoot)
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "")

	_, err := os.UserCacheDir()
	if err == nil {
		t.Skip("this platform still resolves a user cache directory without HOME")
	}

	payload := []byte("fake-binary-payload")

	binPath, cleanupDir, err := extractEmbeddedZstd("fakebin", zstdCompress(t, payload))
	must.NoErr(t, err, "extract failed")
	if cleanupDir == "" {
		t.Fatal("temp-dir extraction must return a cleanup dir")
	}
	if filepath.Dir(binPath) != cleanupDir {
		t.Fatalf("expected %q inside the cleanup dir %q", binPath, cleanupDir)
	}

	content, err := os.ReadFile(binPath)
	must.NoErr(t, err, "extracted binary missing")
	if string(content) != string(payload) {
		t.Fatal("extracted binary does not match the decompressed payload")
	}

	_, err = os.Stat(filepath.Join(tempRoot, "igloo", "bin"))
	if !os.IsNotExist(err) {
		t.Fatalf("expected no shared-temp cache directory, stat err: %v", err)
	}

	err = cleanupExtracted("fakebin", cleanupDir)
	must.NoErr(t, err, "cleanup failed")
	_, err = os.Stat(cleanupDir)
	if !os.IsNotExist(err) {
		t.Fatalf("expected the temp extraction dir to be removed, stat err: %v", err)
	}
}

// A cache root that exists but cannot hold a directory (here a regular file)
// is the other way the cache path fails; it must fall back the same way.
func TestExtractEmbeddedZstdFallsBackToTempDirWhenCacheRootIsUnusable(t *testing.T) {
	tempRoot := t.TempDir()
	t.Setenv("TMPDIR", tempRoot)

	cacheRoot := filepath.Join(t.TempDir(), "notadir")
	err := os.WriteFile(cacheRoot, []byte("file"), 0o644)
	must.NoErr(t, err, "failed to create the blocking file")
	t.Setenv("XDG_CACHE_HOME", cacheRoot)

	payload := []byte("fake-binary-payload")

	binPath, cleanupDir, err := extractEmbeddedZstd("fakebin", zstdCompress(t, payload))
	must.NoErr(t, err, "extract failed")
	if cleanupDir == "" {
		t.Fatal("temp-dir extraction must return a cleanup dir")
	}
	if filepath.Dir(binPath) != cleanupDir || filepath.Dir(cleanupDir) != tempRoot {
		t.Fatalf("expected %q inside a cleanup dir under %q, got cleanup dir %q", binPath, tempRoot, cleanupDir)
	}

	content, err := os.ReadFile(binPath)
	must.NoErr(t, err, "extracted binary missing")
	if string(content) != string(payload) {
		t.Fatal("extracted binary does not match the decompressed payload")
	}

	err = cleanupExtracted("fakebin", cleanupDir)
	must.NoErr(t, err, "cleanup failed")
	_, err = os.Stat(cleanupDir)
	if !os.IsNotExist(err) {
		t.Fatalf("expected the temp extraction dir to be removed, stat err: %v", err)
	}
}

func TestExtractEmbeddedZstdRejectsEmptyPayload(t *testing.T) {
	_, _, err := extractEmbeddedZstd("fakebin", nil)
	if err == nil {
		t.Fatal("expected error for empty payload")
	}
}

// A payload that cannot be decompressed fails on the cache path and then on
// the temp-dir fallback; neither attempt may leave files behind.
func TestExtractEmbeddedZstdRejectsGarbagePayload(t *testing.T) {
	cacheRoot := t.TempDir()
	tempRoot := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cacheRoot)
	t.Setenv("TMPDIR", tempRoot)

	_, _, err := extractEmbeddedZstd("fakebin", []byte("not-zstd-data"))
	if err == nil {
		t.Fatal("expected error for non-zstd payload")
	}

	assertNoFilesUnder(t, cacheRoot)
	assertNoFilesUnder(t, tempRoot)
}

func TestWriteFileAtomicLeavesNothingBehindOnFailure(t *testing.T) {
	t.Run("missing parent directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "missing")

		err := writeFileAtomic(filepath.Join(dir, "marker"), []byte("digest"))
		if err == nil {
			t.Fatal("expected an error writing under a missing directory")
		}
		_, err = os.Stat(dir)
		if !os.IsNotExist(err) {
			t.Fatalf("expected no directory to be created, stat err: %v", err)
		}
	})

	t.Run("target path is a directory", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "marker")
		err := os.Mkdir(target, 0o755)
		must.NoErr(t, err, "failed to create the blocking directory")

		err = writeFileAtomic(target, []byte("digest"))
		if err == nil {
			t.Fatal("expected an error renaming onto a directory")
		}

		entries, err := os.ReadDir(dir)
		must.NoErr(t, err, "read dir")
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), "marker-") {
				t.Fatalf("temp file %q was left behind after the failed rename", entry.Name())
			}
		}
	})
}

// assertNoFilesUnder fails when any regular file exists below root; empty
// directories are fine because the cache layout is created before the payload
// is decompressed.
func assertNoFilesUnder(t *testing.T, root string) {
	t.Helper()

	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			t.Errorf("file %q was left behind under %q", path, root)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}
