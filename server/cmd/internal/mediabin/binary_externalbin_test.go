//go:build externalbin

package mediabin

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"igloo/cmd/internal/fakebin"
)

const testEnvVar = "IGLOO_TEST_MEDIABIN_PATH"

type started struct{ path, version string }

func newTestBinary(t *testing.T) *Binary[*started] {
	t.Helper()
	b := &Binary[*started]{
		Name:   "fakebin",
		EnvVar: testEnvVar,
		Build: func(path, versionOutput string) *started {
			return &started{path: path, version: versionOutput}
		},
	}
	t.Cleanup(func() {
		err := b.Cleanup()
		if err != nil {
			t.Errorf("final Cleanup: %v", err)
		}
	})
	return b
}

func versionOnlyBinary(t *testing.T, callLog string) string {
	t.Helper()
	return fakebin.WriteSpec(t, "fakebin", fakebin.Spec{Stdout: "fakebin version test", CallLog: callLog})
}

func TestBinaryGetVerifiesOnceAndReuses(t *testing.T) {
	b := newTestBinary(t)
	callLog := filepath.Join(t.TempDir(), "calls.log")
	script := versionOnlyBinary(t, callLog)
	t.Setenv(testEnvVar, "  "+script+"  ")

	first, err := b.Get()
	if err != nil {
		t.Fatalf("first Get: %v", err)
	}
	second, err := b.Get()
	if err != nil {
		t.Fatalf("second Get: %v", err)
	}
	if first != second {
		t.Fatal("Get did not reuse the binary")
	}
	if first.path != script || first.version != "fakebin version test\n" {
		t.Fatalf("built %+v, want the trimmed override and its banner", *first)
	}
	versionCalls := fakebin.CountLine(t, callLog, "-version")
	if versionCalls != 1 {
		t.Fatalf("version calls = %d, want 1", versionCalls)
	}
}

func TestBinaryConcurrentGetsShareOneValue(t *testing.T) {
	b := newTestBinary(t)
	t.Setenv(testEnvVar, versionOnlyBinary(t, ""))

	const callers = 16
	results := make([]*started, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			results[i], errs[i] = b.Get()
		})
	}
	wg.Wait()

	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("Get call %d: %v", i, errs[i])
		}
		if results[i] != results[0] {
			t.Fatalf("Get call %d returned a different value", i)
		}
	}
}

func TestBinaryCleanupRemovesOwnedDirectoryAndAllowsFreshGet(t *testing.T) {
	b := newTestBinary(t)
	t.Setenv(testEnvVar, versionOnlyBinary(t, ""))
	first, err := b.Get()
	if err != nil {
		t.Fatalf("first Get: %v", err)
	}

	ownedDir := filepath.Join(t.TempDir(), "extracted")
	err = os.Mkdir(ownedDir, 0755)
	if err != nil {
		t.Fatalf("mkdir extracted dir: %v", err)
	}
	b.extractedDir = ownedDir
	err = b.Cleanup()
	if err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	_, err = os.Stat(ownedDir)
	if !os.IsNotExist(err) {
		t.Fatalf("owned extraction directory still exists: %v", err)
	}
	if b.ready || b.value != nil || b.extractedDir != "" {
		t.Fatalf("Cleanup left state behind: ready=%v value=%v dir=%q", b.ready, b.value, b.extractedDir)
	}

	// With nothing started, Cleanup is a no-op.
	err = b.Cleanup()
	if err != nil {
		t.Fatalf("idle Cleanup: %v", err)
	}

	secondScript := versionOnlyBinary(t, "")
	t.Setenv(testEnvVar, secondScript)
	second, err := b.Get()
	if err != nil {
		t.Fatalf("second Get: %v", err)
	}
	if second == first || second.path != secondScript {
		t.Fatalf("Get after Cleanup = %+v, want a fresh value for %q", *second, secondScript)
	}
}

func TestBinaryGetRejectsInvalidExecutableAndCanRetry(t *testing.T) {
	b := newTestBinary(t)
	badPath := filepath.Join(t.TempDir(), "fakebin")
	err := os.WriteFile(badPath, []byte("not executable\n"), 0644)
	if err != nil {
		t.Fatalf("write invalid executable: %v", err)
	}
	t.Setenv(testEnvVar, badPath)

	_, err = b.Get()
	if err == nil {
		t.Fatal("expected invalid executable error")
	}
	if b.ready || b.extractedDir != "" {
		t.Fatalf("failed Get claimed state: ready=%v dir=%q", b.ready, b.extractedDir)
	}

	goodPath := versionOnlyBinary(t, "")
	t.Setenv(testEnvVar, goodPath)
	retried, err := b.Get()
	if err != nil {
		t.Fatalf("retry Get: %v", err)
	}
	if retried.path != goodPath {
		t.Fatalf("retry binary = %q, want %q", retried.path, goodPath)
	}
}

func TestBinaryStartCleansFailedExtraction(t *testing.T) {
	b := newTestBinary(t)
	extracted := filepath.Join(t.TempDir(), "igloo-fakebin-test")
	err := os.Mkdir(extracted, 0755)
	if err != nil {
		t.Fatalf("mkdir extraction: %v", err)
	}
	badBinary := filepath.Join(extracted, "fakebin")
	err = os.WriteFile(badBinary, []byte("#!/bin/sh\nexit 9\n"), 0755)
	if err != nil {
		t.Fatalf("write bad binary: %v", err)
	}

	_, err = b.start(badBinary, extracted)
	if err == nil {
		t.Fatal("expected verification failure")
	}
	_, statErr := os.Stat(extracted)
	if !os.IsNotExist(statErr) {
		t.Fatalf("failed extraction was not removed: %v", statErr)
	}
}
