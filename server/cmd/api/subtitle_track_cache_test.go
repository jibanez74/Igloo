package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"igloo/cmd/internal/ffmpeg"
	"igloo/cmd/internal/must"
	"igloo/cmd/internal/scanner"
)

// testTrackRef names the subtitle insertSubtitleStreamMovie inserted.
func testTrackRef(movieID int64, sourcePath string) subtitleTrackRef {
	return subtitleTrackRef{
		Kind:        mediaKindMovie,
		FileID:      movieID,
		StreamIndex: testSubtitleStreamIndex,
		SourcePath:  sourcePath,
	}
}

// resolvedNow is ref as a request reading the file's rows now would hold it.
func resolvedNow(app *Application, ref subtitleTrackRef) subtitleTrackRef {
	ref.ResolvedAt = app.subtitleTrackCacheSnapshot()
	return ref
}

// expectedCachePath is where the copy of ref made from its source as it is
// now belongs.
func expectedCachePath(t *testing.T, app *Application, ref subtitleTrackRef) string {
	t.Helper()
	info, err := os.Stat(ref.SourcePath)
	must.NoErr(t, err, "stat source")
	return subtitleTrackCachePath(app.hlsTranscodeRoot(), ref, info)
}

func writeCachedTrack(t *testing.T, path string, modTime time.Time) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	must.NoErr(t, err)
	err = os.WriteFile(path, []byte("cached track"), 0o644)
	must.NoErr(t, err)
	err = os.Chtimes(path, modTime, modTime)
	must.NoErr(t, err)
}

// copyingTracks answers ExtractSubtitleMatroska by writing the output file.
func copyingTracks(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
	return os.WriteFile(params.OutputPath, []byte("copied track"), 0o644)
}

// replaceSourceKeepingSizeAndTime swaps in another file of the same size and
// modification time, as a copy made with preserved times does.
func replaceSourceKeepingSizeAndTime(t *testing.T, sourcePath string) {
	t.Helper()
	before, err := os.Stat(sourcePath)
	must.NoErr(t, err, "stat source")
	replacement := sourcePath + ".replacement"
	err = os.WriteFile(replacement, []byte(strings.Repeat("x", int(before.Size()))), 0o644)
	must.NoErr(t, err, "write replacement")
	err = os.Chtimes(replacement, before.ModTime(), before.ModTime())
	must.NoErr(t, err, "set replacement time")
	err = os.Rename(replacement, sourcePath)
	must.NoErr(t, err, "replace source")
	requireSameSizeAndTime(t, sourcePath, before)
}

// rewriteSourceKeepingSizeAndTime changes the file's bytes in place and puts
// its modification time back, as a tagger that preserves times does.
func rewriteSourceKeepingSizeAndTime(t *testing.T, sourcePath string) {
	t.Helper()
	before, err := os.Stat(sourcePath)
	must.NoErr(t, err, "stat source")
	err = os.WriteFile(sourcePath, []byte(strings.Repeat("x", int(before.Size()))), 0o644)
	must.NoErr(t, err, "rewrite source")
	// The status-change time comes from a coarse clock, which may not have
	// ticked since the file was written.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err = os.Chtimes(sourcePath, before.ModTime(), before.ModTime())
		must.NoErr(t, err, "restore source time")
		after, err := os.Stat(sourcePath)
		must.NoErr(t, err, "stat rewritten source")
		if scanner.FingerprintOf(after).CtimeNS != scanner.FingerprintOf(before).CtimeNS {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the rewritten source kept its status-change time")
		}
		time.Sleep(time.Millisecond)
	}
	requireSameSizeAndTime(t, sourcePath, before)
}

func requireSameSizeAndTime(t *testing.T, sourcePath string, before os.FileInfo) {
	t.Helper()
	after, err := os.Stat(sourcePath)
	must.NoErr(t, err, "stat changed source")
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("changed source has size %d and time %v, want %d and %v",
			after.Size(), after.ModTime(), before.Size(), before.ModTime())
	}
}

func requireNoFile(t *testing.T, path string) {
	t.Helper()
	_, err := os.Stat(path)
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s exists (stat error %v), want it gone", path, err)
	}
}

func requireNoTemporaryFiles(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*"+subtitleTrackTempExt))
	must.NoErr(t, err)
	if len(matches) != 0 {
		t.Fatalf("temporary files left behind: %v", matches)
	}
}

func TestSubtitleTrackCachePath_KeysOnTheTrackAndTheSourceVersion(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	info, err := os.Stat(sourcePath)
	must.NoErr(t, err)

	path := subtitleTrackCachePath("/transcode", ref, info)

	source := scanner.FingerprintOf(info)
	name := fmt.Sprintf("%d-%d-%d-%d-%s-%s.mkv",
		testSubtitleStreamIndex, info.Size(), info.ModTime().UnixNano(), source.CtimeNS, source.Device, source.Inode)
	want := filepath.Join("/transcode", "igloo-subtitle-cache", "movie", fmt.Sprint(movieID), name)
	if path != want {
		t.Fatalf("cache path = %q, want %q", path, want)
	}

	ref.ConvertToSubRip = true
	converted := subtitleTrackCachePath("/transcode", ref, info)
	wantConverted := strings.TrimSuffix(want, ".mkv") + "-srt-r3.mkv"
	if converted != wantConverted {
		t.Fatalf("cache path of a track converted to SubRip = %q, want %q", converted, wantConverted)
	}

	ref.ConvertToSubRip = false
	ref.AsWebVTT = true
	kept := subtitleTrackCachePath("/transcode", ref, info)
	wantKept := strings.TrimSuffix(want, ".mkv") + "-r3.vtt"
	if kept != wantKept {
		t.Fatalf("cache path of a track kept as WebVTT = %q, want %q", kept, wantKept)
	}
}

// A track can have a Matroska copy for its streams and its WebVTT kept for
// WebVTT requests. Looking one up must not remove the other as stale, or a TV
// and a browser on the same track would each cost the other a read of the file.
func TestCachedSubtitleTrack_KeepsTheTracksOtherForm(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
	streamed := testTrackRef(movieID, sourcePath)
	streamed.ConvertToSubRip = true
	kept := testTrackRef(movieID, sourcePath)
	kept.AsWebVTT = true
	streamedPath := expectedCachePath(t, app, streamed)
	keptPath := expectedCachePath(t, app, kept)
	staleKept := filepath.Join(filepath.Dir(keptPath), fmt.Sprintf("%d-1-1.vtt", testSubtitleStreamIndex))
	for _, path := range []string{streamedPath, keptPath, staleKept} {
		writeCachedTrack(t, path, time.Now())
	}

	if app.cachedSubtitleTrack(streamed) != streamedPath {
		t.Fatal("the Matroska copy is not served")
	}
	_, err := os.Stat(staleKept)
	must.NoErr(t, err, "the Matroska copy's lookup removed kept WebVTT")
	if app.cachedSubtitleTrack(kept) != keptPath {
		t.Fatal("the kept WebVTT is not served")
	}
	requireNoFile(t, staleKept)
	_, err = os.Stat(streamedPath)
	must.NoErr(t, err, "the kept WebVTT's lookup removed the Matroska copy")
}

// What an earlier FFmpeg build converted keeps that build's faults, and each use
// renews its retention, so it would never be converted again.
func TestCachedSubtitleTrack_DoesNotServeAConversionOfAnEarlierBuild(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
	kept := testTrackRef(movieID, sourcePath)
	kept.AsWebVTT = true
	streamed := testTrackRef(movieID, sourcePath)
	streamed.ConvertToSubRip = true
	source := strings.TrimSuffix(expectedCachePath(t, app, testTrackRef(movieID, sourcePath)), subtitleTrackCacheExt)
	tests := []struct {
		name        string
		ref         subtitleTrackRef
		earlierPath string
	}{
		{name: "WebVTT", ref: kept, earlierPath: source + ".vtt"},
		{name: "WebVTT of revision 2", ref: kept, earlierPath: source + "-r2.vtt"},
		{name: "SubRip", ref: streamed, earlierPath: source + "-srt.mkv"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			writeCachedTrack(t, tt.earlierPath, time.Now())

			served := app.cachedSubtitleTrack(tt.ref)

			if served != "" {
				t.Fatalf("served %q, converted by an earlier build", served)
			}
			requireNoFile(t, tt.earlierPath)
		})
	}
}

// A request that read the file's rows before a rescan can copy the replaced
// file with the plan of the old one; a request holding the current plan must
// not be served that copy.
func TestCachedSubtitleTrack_DoesNotServeACopyMadeWithAnotherPlan(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "ass")
	current := testTrackRef(movieID, sourcePath)
	earlier := current
	earlier.ConvertToSubRip = true
	stalePath := expectedCachePath(t, app, earlier)
	writeCachedTrack(t, stalePath, time.Now())

	served := app.cachedSubtitleTrack(current)

	if served != "" {
		t.Fatalf("served %q, a copy made with another plan", served)
	}
	requireNoFile(t, stalePath)
}

func TestCachedSubtitleTrack_FindsTheCurrentCopyAndMarksItUsed(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	cachePath := expectedCachePath(t, app, ref)

	if app.cachedSubtitleTrack(ref) != "" {
		t.Fatal("found a copy before one was made")
	}

	longAgo := time.Now().Add(-20 * 24 * time.Hour)
	writeCachedTrack(t, cachePath, longAgo)
	staleCopy := filepath.Join(filepath.Dir(cachePath), fmt.Sprintf("%d-1-1.mkv", testSubtitleStreamIndex))
	writeCachedTrack(t, staleCopy, longAgo)
	otherStream := filepath.Join(filepath.Dir(cachePath), "9-1-1.mkv")
	writeCachedTrack(t, otherStream, longAgo)

	found := app.cachedSubtitleTrack(ref)

	if found != cachePath {
		t.Fatalf("cachedSubtitleTrack = %q, want %q", found, cachePath)
	}
	info, err := os.Stat(cachePath)
	must.NoErr(t, err)
	if time.Since(info.ModTime()) > time.Minute {
		t.Fatalf("copy last used %v, want it marked used now", info.ModTime())
	}
	requireNoFile(t, staleCopy)
	_, err = os.Stat(otherStream)
	must.NoErr(t, err, "another stream's copy was deleted")
}

// A lookup names copies from a stat taken before the cache lock, so a copy set
// aside under another name since then may be the one of a source replaced
// meanwhile, and is left. One set aside well before it is of a source the
// lookup no longer finds, and goes as a stale kept copy does.
func TestSubtitleTrackLookup_PrunesOnlyCopiesSetAsideBeforeIt(t *testing.T) {
	tests := []struct {
		name      string
		setAside  time.Time
		wantFound bool
	}{
		{name: "set aside after the lookup's stat", setAside: time.Now().Add(time.Hour), wantFound: true},
		{name: "set aside within the margin before it", setAside: time.Now().Add(-subtitleTrackSetAsideMargin / 2), wantFound: true},
		{name: "set aside before it", setAside: time.Now().Add(-2 * subtitleTrackSetAsideMargin), wantFound: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
			ref := testTrackRef(movieID, sourcePath)
			cachePath := expectedCachePath(t, app, ref)
			otherVersion := filepath.Join(filepath.Dir(cachePath),
				fmt.Sprintf("%d-1-1-1-1-1.mkv%s", testSubtitleStreamIndex, subtitleTrackCutShortExt))
			writeCachedTrack(t, otherVersion, tt.setAside)
			otherStream := filepath.Join(filepath.Dir(cachePath), "9-1-1-1-1-1.mkv"+subtitleTrackCutShortExt)
			writeCachedTrack(t, otherStream, tt.setAside)
			webVTTRef := ref
			webVTTRef.AsWebVTT = true

			webVTT := app.cachedSubtitleTrack(webVTTRef)
			_, err := os.Stat(otherVersion)
			must.NoErr(t, err, "a lookup of kept WebVTT removed a Matroska copy set aside")
			kept := app.cachedSubtitleTrack(ref)
			convertible := app.convertibleSubtitleTrack(ref)

			must.Eq(t, "kept WebVTT", webVTT, "")
			must.Eq(t, "kept copy", kept, "")
			must.Eq(t, "convertible copy", convertible, "")
			_, err = os.Stat(otherVersion)
			must.Eq(t, "copy set aside under another name still there", err == nil, tt.wantFound)
			_, err = os.Stat(otherStream)
			must.NoErr(t, err, "another stream's copy set aside was removed")
		})
	}
}

// The scanner tells such a source apart by its status-change time and inode,
// so the copy's name holds them: the old copy is missed without help from an
// invalidation, which a restart forgets.
func TestCachedSubtitleTrack_MissesTheCopyOfASourceChangedKeepingItsSizeAndTime(t *testing.T) {
	tests := []struct {
		name   string
		change func(t *testing.T, sourcePath string)
	}{
		{name: "replaced by another file", change: replaceSourceKeepingSizeAndTime},
		{name: "rewritten in place", change: rewriteSourceKeepingSizeAndTime},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
			ref := testTrackRef(movieID, sourcePath)
			oldCopy := expectedCachePath(t, app, ref)
			writeCachedTrack(t, oldCopy, time.Now())

			tt.change(t, sourcePath)
			served := app.cachedSubtitleTrack(ref)

			if served != "" {
				t.Fatalf("served %s, the copy of the file that was there before", served)
			}
			requireNoFile(t, oldCopy)
		})
	}
}

func TestCachedSubtitleTrack_IgnoresAnEmptyCopyAndAMissingSource(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	cachePath := expectedCachePath(t, app, ref)
	err := os.MkdirAll(filepath.Dir(cachePath), 0o755)
	must.NoErr(t, err)
	err = os.WriteFile(cachePath, nil, 0o644)
	must.NoErr(t, err)

	if app.cachedSubtitleTrack(ref) != "" {
		t.Fatal("an empty copy was served")
	}

	writeCachedTrack(t, cachePath, time.Now())
	err = os.Remove(sourcePath)
	must.NoErr(t, err)
	if app.cachedSubtitleTrack(ref) != "" {
		t.Fatal("a copy of a deleted source was served")
	}
}

func TestCacheSubtitleTrack_CopiesTheTrackWithTheSourcesTimestamps(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mp4", "mov_text")
	ref := testTrackRef(movieID, sourcePath)
	ref.ConvertToSubRip = true

	app.cacheSubtitleTrack(ref)

	cachePath := expectedCachePath(t, app, ref)
	content, err := os.ReadFile(cachePath)
	if err != nil || string(content) != "copied track" {
		t.Fatalf("published copy = %q, %v", content, err)
	}
	calls := fake.ExtractTrackCalls()
	if len(calls) != 1 {
		t.Fatalf("extract calls = %d, want 1", len(calls))
	}
	call := calls[0]
	inCacheDir := filepath.Dir(call.OutputPath) == filepath.Dir(cachePath)
	if call.SourcePath != sourcePath || call.StreamIndex != testSubtitleStreamIndex || !call.ConvertToSubRip || !inCacheDir {
		t.Fatalf("extract params = %+v", call)
	}
	requireNoTemporaryFiles(t, filepath.Dir(cachePath))

	app.cacheSubtitleTrack(ref)
	if len(fake.ExtractTrackCalls()) != 1 {
		t.Fatal("a track already in the cache was copied again")
	}
}

func TestCacheSubtitleTrack_SharesOneCopyBetweenRequests(t *testing.T) {
	app := setupTestApp(t)
	release := make(chan struct{})
	var runs atomic.Int32
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		runs.Add(1)
		<-release
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)

	done := make(chan struct{}, 3)
	for range 3 {
		go func() {
			app.cacheSubtitleTrack(ref)
			done <- struct{}{}
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	for range 3 {
		<-done
	}

	if runs.Load() != 1 {
		t.Fatalf("copies run = %d, want one shared copy", runs.Load())
	}
}

// overrideSubtitleTrackSmallSource moves the line under which a source may
// use the second copy slot.
func overrideSubtitleTrackSmallSource(t *testing.T, bytes int64) {
	t.Helper()
	original := subtitleTrackSmallSourceBytes
	subtitleTrackSmallSourceBytes = bytes
	t.Cleanup(func() { subtitleTrackSmallSourceBytes = original })
}

// startCopy runs a copy under app.Wait, which the harness waits on at
// cleanup, so no copy still writes into the test's directories as they are
// removed.
func startCopy(app *Application, ref subtitleTrackRef) {
	app.Wait.Go(func() { app.cacheSubtitleTrack(ref) })
}

// releaseCopiesAtCleanup returns a channel blocked copies wait on and an
// idempotent function that opens it. Call it after setupTestApp: its cleanup
// then opens the channel before the harness waits on app.Wait, so a test that
// fails while copies are blocked does not hang.
func releaseCopiesAtCleanup(t *testing.T) (<-chan struct{}, func()) {
	t.Helper()
	release := make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	t.Cleanup(open)
	return release, open
}

// Copying a track reads its whole media file; two large files at once over a
// network share would each take twice as long.
func TestCacheSubtitleTrack_CopiesOneLargeFileAtATime(t *testing.T) {
	overrideSubtitleTrackSmallSource(t, 0)
	app := setupTestApp(t)
	release, open := releaseCopiesAtCleanup(t)
	started := make(chan string, 2)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- params.SourcePath
		<-release
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	firstID, firstSource := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	secondID, secondSource := insertSubtitleStreamMovie(t, app, "mkv", "subrip")

	startCopy(app, testTrackRef(firstID, firstSource))
	first := <-started
	startCopy(app, testTrackRef(secondID, secondSource))
	select {
	case second := <-started:
		t.Fatalf("%s started while %s was still being copied", second, first)
	case <-time.After(100 * time.Millisecond):
	}

	open()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the second copy never ran")
	}
}

// One large file must not hold up every other copy: a small source runs
// beside it, and a third copy waits until one of the two slots frees.
func TestCacheSubtitleTrack_SmallSourcesSkipAheadOfALargeCopy(t *testing.T) {
	overrideSubtitleTrackSmallSource(t, 1<<20)
	app := setupTestApp(t)
	started := make(chan string, 3)
	largeID, largeSource := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	if err := os.Truncate(largeSource, 2<<20); err != nil {
		t.Fatalf("grow the large source: %v", err)
	}
	smallID, smallSource := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	thirdID, thirdSource := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	gates := map[string]<-chan struct{}{}
	open := map[string]func(){}
	for _, source := range []string{largeSource, smallSource, thirdSource} {
		gates[source], open[source] = releaseCopiesAtCleanup(t)
	}
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- params.SourcePath
		<-gates[params.SourcePath]
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	waitStart := func(want string) {
		t.Helper()
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("started %s, want %s", got, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s never started", want)
		}
	}

	startCopy(app, testTrackRef(largeID, largeSource))
	waitStart(largeSource)
	startCopy(app, testTrackRef(smallID, smallSource))
	waitStart(smallSource)

	startCopy(app, testTrackRef(thirdID, thirdSource))
	select {
	case got := <-started:
		t.Fatalf("%s started while both copy slots were busy", got)
	case <-time.After(100 * time.Millisecond):
	}

	open[largeSource]()
	waitStart(thirdSource)
}

// A scheduled copy holds an extraction slot. A stream that found the source
// replaced joins the job already running for that track: a job of its own would
// take the other slot too.
func TestCacheSubtitleTrack_OneScheduledJobForATrackAcrossAReplacement(t *testing.T) {
	app := setupTestApp(t)
	release, open := releaseCopiesAtCleanup(t)
	started := make(chan struct{}, 2)
	app.FFmpeg = &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- struct{}{}
		<-release
		return copyingTracks(ctx, params)
	}}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	startCopy(app, ref)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduled copy never started")
	}
	replaceSourceKeepingSizeAndTime(t, sourcePath)

	startCopy(app, ref)

	select {
	case <-started:
		t.Fatal("a second scheduled job took a slot for the same track")
	case <-time.After(100 * time.Millisecond):
	}
	open()
}

// A large source never takes the small slot, even when it is free.
func TestCacheSubtitleTrack_LargeSourceWaitsForTheMainSlot(t *testing.T) {
	overrideSubtitleTrackSmallSource(t, 1<<20)
	app := setupTestApp(t)
	release, open := releaseCopiesAtCleanup(t)
	started := make(chan string, 2)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- params.SourcePath
		<-release
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	firstID, firstSource := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	secondID, secondSource := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	for _, source := range []string{firstSource, secondSource} {
		if err := os.Truncate(source, 2<<20); err != nil {
			t.Fatalf("grow source: %v", err)
		}
	}

	startCopy(app, testTrackRef(firstID, firstSource))
	<-started
	startCopy(app, testTrackRef(secondID, secondSource))
	select {
	case got := <-started:
		t.Fatalf("large %s started beside another large copy", got)
	case <-time.After(100 * time.Millisecond):
	}
	open()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the second large copy never ran")
	}
}

func TestCacheSubtitleTrack_DiscardsACopyThatWouldNotBeFound(t *testing.T) {
	tests := []struct {
		name   string
		during func(t *testing.T, app *Application, ref subtitleTrackRef, params ffmpeg.SubtitleExtractParams)
	}{
		{
			name: "source rewritten while it was read",
			during: func(t *testing.T, app *Application, ref subtitleTrackRef, params ffmpeg.SubtitleExtractParams) {
				err := os.WriteFile(ref.SourcePath, []byte("a different, longer file"), 0o644)
				if err != nil {
					t.Error(err)
				}
			},
		},
		{
			name: "transcode directory moved",
			during: func(t *testing.T, app *Application, ref subtitleTrackRef, params ffmpeg.SubtitleExtractParams) {
				moved := *app.CurrentSettings()
				moved.TranscodeDir = filepath.Join(t.TempDir(), "moved")
				app.SetSettings(&moved)
			},
		},
		{
			name: "source replaced keeping its size and time while it was read",
			during: func(t *testing.T, app *Application, ref subtitleTrackRef, params ffmpeg.SubtitleExtractParams) {
				replaceSourceKeepingSizeAndTime(t, ref.SourcePath)
			},
		},
		{
			name: "source rewritten keeping its size and time while it was read",
			during: func(t *testing.T, app *Application, ref subtitleTrackRef, params ffmpeg.SubtitleExtractParams) {
				rewriteSourceKeepingSizeAndTime(t, ref.SourcePath)
			},
		},
		{
			// An invalidation refuses the copies begun before it. Its removal
			// finishes, and the copy's file is still written afterwards, as
			// it is when the two interleave.
			name: "track invalidated while it was read",
			during: func(t *testing.T, app *Application, ref subtitleTrackRef, params ffmpeg.SubtitleExtractParams) {
				app.invalidateSubtitleTrackCache(ref.Kind, ref.FileID)
				app.Wait.Wait()
				err := os.MkdirAll(filepath.Dir(params.OutputPath), 0o755)
				if err != nil {
					t.Error(err)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
			ref := testTrackRef(movieID, sourcePath)
			cachePath := expectedCachePath(t, app, ref)
			app.FFmpeg = &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
				tt.during(t, app, ref, params)
				return copyingTracks(ctx, params)
			}}

			app.cacheSubtitleTrack(ref)

			requireNoFile(t, cachePath)
			requireNoTemporaryFiles(t, filepath.Dir(cachePath))
		})
	}
}

func TestCacheSubtitleTrack_DiscardsACopyThatReachesTheSizeCap(t *testing.T) {
	previous := subtitleTrackCacheMaxBytes
	subtitleTrackCacheMaxBytes = int64(len("copied track"))
	t.Cleanup(func() { subtitleTrackCacheMaxBytes = previous })
	app := setupTestApp(t)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "hdmv_pgs_subtitle")
	ref := testTrackRef(movieID, sourcePath)

	app.cacheSubtitleTrack(ref)

	calls := fake.ExtractTrackCalls()
	if len(calls) != 1 || calls[0].MaxBytes != subtitleTrackCacheMaxBytes {
		t.Fatalf("extract calls %+v, want one capped at %d bytes", calls, subtitleTrackCacheMaxBytes)
	}
	cachePath := expectedCachePath(t, app, ref)
	requireNoFile(t, cachePath)
	requireNoTemporaryFiles(t, filepath.Dir(cachePath))
}

func TestCacheSubtitleTrack_FailedOrCanceledCopyLeavesNothing(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	cachePath := expectedCachePath(t, app, ref)
	app.FFmpeg = &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		_ = os.WriteFile(params.OutputPath, []byte("half a track"), 0o644)
		return errors.New("read error")
	}}

	app.cacheSubtitleTrack(ref)

	requireNoFile(t, cachePath)
	requireNoTemporaryFiles(t, filepath.Dir(cachePath))

	started := make(chan struct{})
	app.FFmpeg = &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	done := make(chan struct{})
	go func() {
		app.cacheSubtitleTrack(ref)
		close(done)
	}()
	<-started
	app.HLS.beginShutdown()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not cancel the copy")
	}
	requireNoFile(t, cachePath)
	requireNoTemporaryFiles(t, filepath.Dir(cachePath))
}

func TestInvalidateCommitted_RemovesTheFilesCachedTracks(t *testing.T) {
	app := setupTestApp(t)
	root := app.hlsTranscodeRoot()
	movieDir := subtitleTrackCacheDir(root, mediaKindMovie, 5)
	otherMovieDir := subtitleTrackCacheDir(root, mediaKindMovie, 6)
	showFileDir := subtitleTrackCacheDir(root, mediaKindEpisode, 5)
	for _, dir := range []string{movieDir, otherMovieDir, showFileDir} {
		writeCachedTrack(t, filepath.Join(dir, "2-1-1.mkv"), time.Now())
	}

	app.invalidateCommittedMovie(5)
	app.Wait.Wait()

	requireNoFile(t, movieDir)
	for _, dir := range []string{otherMovieDir, showFileDir} {
		_, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("%s was removed with another file's tracks: %v", dir, err)
		}
	}

	app.invalidateCommittedShowFile(5, nil)
	app.Wait.Wait()
	requireNoFile(t, showFileDir)
}

// The invalidation's removal runs in the background; until it is done nothing
// is served from the directory it removes.
func TestCachedSubtitleTrack_IsNotServedWhileItsInvalidationRuns(t *testing.T) {
	removing := make(chan struct{})
	release := make(chan struct{})
	previous := removeSubtitleTrackCacheDir
	removeSubtitleTrackCacheDir = func(dir string) error {
		close(removing)
		<-release
		return os.RemoveAll(dir)
	}
	t.Cleanup(func() { removeSubtitleTrackCacheDir = previous })
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	writeCachedTrack(t, expectedCachePath(t, app, ref), time.Now())

	app.invalidateSubtitleTrackCache(ref.Kind, ref.FileID)
	<-removing
	found := app.cachedSubtitleTrack(resolvedNow(app, ref))
	close(release)
	app.Wait.Wait()

	if found != "" {
		t.Fatalf("served %s while its invalidation was still removing it", found)
	}
	writeCachedTrack(t, expectedCachePath(t, app, ref), time.Now())
	if app.cachedSubtitleTrack(resolvedNow(app, ref)) == "" {
		t.Fatal("a copy made after the invalidation finished is not served")
	}
}

// A removal that fails leaves the old copy where a lookup finds it by name.
func TestInvalidateSubtitleTrackCache_AFailedRemovalLeavesNoCopyOfTheReplacedSourceToServe(t *testing.T) {
	previous := removeSubtitleTrackCacheDir
	removeSubtitleTrackCacheDir = func(string) error { return errors.New("read-only cache directory") }
	t.Cleanup(func() { removeSubtitleTrackCacheDir = previous })
	app := setupTestApp(t)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	oldCopy := expectedCachePath(t, app, ref)
	writeCachedTrack(t, oldCopy, time.Now())

	replaceSourceKeepingSizeAndTime(t, sourcePath)
	app.invalidateSubtitleTrackCache(ref.Kind, ref.FileID)
	app.Wait.Wait()
	_, err := os.Stat(oldCopy)
	must.NoErr(t, err, "the failed removal left no copy behind to test with")
	served := app.cachedSubtitleTrack(resolvedNow(app, ref))

	if served != "" {
		t.Fatalf("served %s, the copy the failed removal left behind", served)
	}
	app.copySubtitleTrack(resolvedNow(app, ref))
	newCopy := expectedCachePath(t, app, ref)
	if app.cachedSubtitleTrack(resolvedNow(app, ref)) != newCopy {
		t.Fatal("no copy of the replacing file is made or served after the failed removal")
	}
	requireNoFile(t, oldCopy)
}

// A file rescanned while another transcode directory was current had its
// copies removed only there. Set again before the first move's removal is
// registered, the first directory still holds the copy of the replaced file.
func TestCachedSubtitleTrack_MissesAReplacedSourcesCopyInATranscodeDirectorySetAgain(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	oldCopy := expectedCachePath(t, app, ref)
	writeCachedTrack(t, oldCopy, time.Now())
	away := *app.CurrentSettings()
	back := away
	away.TranscodeDir = filepath.Join(t.TempDir(), "moved")

	app.SetSettings(&away)
	replaceSourceKeepingSizeAndTime(t, sourcePath)
	app.invalidateSubtitleTrackCache(ref.Kind, ref.FileID)
	app.Wait.Wait()
	app.SetSettings(&back)
	_, err := os.Stat(oldCopy)
	must.NoErr(t, err, "the rescan removed the copy from a directory that was not current")
	served := app.cachedSubtitleTrack(resolvedNow(app, ref))

	if served != "" {
		t.Fatalf("served %s, the copy of the file that was there before", served)
	}
	requireNoFile(t, oldCopy)
}

// A request that read the file's rows before its rescan can hold the path,
// stream or plan of the file the scanner replaced. Under the generation it
// would find after the invalidation, its copy of the old path would be
// published and served for the new file.
func TestSubtitleTrackCache_ARefResolvedBeforeTheFilesInvalidationIsRefused(t *testing.T) {
	setup := func(t *testing.T) (*Application, *fakeFFmpeg, subtitleTrackRef) {
		app := setupTestApp(t)
		fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
		app.FFmpeg = fake
		movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
		return app, fake, testTrackRef(movieID, sourcePath)
	}
	invalidate := func(app *Application, ref subtitleTrackRef) {
		app.invalidateSubtitleTrackCache(ref.Kind, ref.FileID)
		app.Wait.Wait()
	}

	t.Run("it finds no copy", func(t *testing.T) {
		app, _, earlier := setup(t)
		invalidate(app, earlier)
		cachePath := expectedCachePath(t, app, earlier)
		writeCachedTrack(t, cachePath, time.Now())

		found := app.cachedSubtitleTrack(earlier)
		if found != "" {
			t.Fatalf("served %s to a request from before the invalidation", found)
		}
		if app.cachedSubtitleTrack(resolvedNow(app, earlier)) != cachePath {
			t.Fatal("the copy is not served to a request made after the invalidation")
		}
	})

	// The rescanned file's track may have another plan: the earlier request's
	// name for the copy is then not the current one's.
	t.Run("it removes no copy made with the plan the file has now", func(t *testing.T) {
		app, _, earlier := setup(t)
		invalidate(app, earlier)
		current := resolvedNow(app, earlier)
		current.ConvertToSubRip = true
		cachePath := expectedCachePath(t, app, current)
		writeCachedTrack(t, cachePath, time.Now())

		_ = app.cachedSubtitleTrack(earlier)

		if app.cachedSubtitleTrack(current) != cachePath {
			t.Fatal("a request from before the invalidation removed the copy made after it")
		}
	})

	for name, makeCopy := range map[string]func(*Application, subtitleTrackRef){
		"a request makes none":              func(app *Application, ref subtitleTrackRef) { _, _ = app.copySubtitleTrack(ref) },
		"a stream past its gate makes none": (*Application).cacheSubtitleTrack,
	} {
		t.Run(name, func(t *testing.T) {
			app, fake, earlier := setup(t)
			invalidate(app, earlier)

			makeCopy(app, earlier)

			if len(fake.ExtractTrackCalls()) != 0 {
				t.Fatalf("copies = %+v, want none from a path read before the invalidation", fake.ExtractTrackCalls())
			}
			requireNoFile(t, expectedCachePath(t, app, earlier))
			makeCopy(app, resolvedNow(app, earlier))
			if len(fake.ExtractTrackCalls()) != 1 {
				t.Fatal("a request made after the invalidation was refused its copy")
			}
		})
	}

	// Both slots may be held for hours by copies of large files.
	t.Run("a stream past its gate waits for no slot", func(t *testing.T) {
		app, _, earlier := setup(t)
		invalidate(app, earlier)
		app.SubtitleTrackExtractSlot <- struct{}{}
		app.SubtitleTrackSmallExtractSlot <- struct{}{}
		t.Cleanup(app.HLS.beginShutdown)
		returned := make(chan struct{})
		app.Wait.Go(func() {
			app.cacheSubtitleTrack(earlier)
			close(returned)
		})

		select {
		case <-returned:
		case <-time.After(5 * time.Second):
			t.Fatal("a refused copy waited for an extraction slot")
		}
	})

	// No directory to remove, but the request still read the replaced file's rows.
	t.Run("also when no transcode directory was set as the file was invalidated", func(t *testing.T) {
		app, fake, earlier := setup(t)
		withCache := *app.CurrentSettings()
		configured := app.Config.TranscodeDir
		without := withCache
		without.TranscodeDir = ""
		app.SetSettings(&without)
		app.Config.TranscodeDir = ""
		invalidate(app, earlier)
		app.SetSettings(&withCache)
		app.Config.TranscodeDir = configured

		app.copySubtitleTrack(earlier)

		if len(fake.ExtractTrackCalls()) != 0 {
			t.Fatalf("copies = %+v, want none from a path read before the invalidation", fake.ExtractTrackCalls())
		}
	})
}

// Moving the transcode directory away and back before the old cache is gone
// finds its copies again by name. A file rescanned meanwhile had only its
// directory in the other cache removed, so they are not served, and none is
// made for the removal to delete.
func TestSubtitleTrackCache_AdmitsNothingWhileTheCacheItReturnedToIsRemoved(t *testing.T) {
	// Set before the app, so the hook is restored after its removals are waited for.
	var oldRoot string
	removing := make(chan struct{})
	release := make(chan struct{})
	previous := removeSubtitleTrackCacheDir
	removeSubtitleTrackCacheDir = func(path string) error {
		if path == subtitleTrackCacheRoot(oldRoot) {
			close(removing)
			<-release
		}
		return os.RemoveAll(path)
	}
	t.Cleanup(func() { removeSubtitleTrackCacheDir = previous })
	app := setupTestApp(t)
	oldRoot = app.hlsTranscodeRoot()
	t.Cleanup(sync.OnceFunc(func() { close(release) }))
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	cachePath := expectedCachePath(t, app, ref)
	writeCachedTrack(t, cachePath, time.Now())
	away := *app.CurrentSettings()
	back := away
	away.TranscodeDir = filepath.Join(t.TempDir(), "moved")

	app.SetSettings(&away)
	app.removeSubtitleTrackCacheRoot(oldRoot)
	select {
	case <-removing:
	case <-time.After(5 * time.Second):
		t.Fatal("the old cache's removal never started")
	}
	app.SetSettings(&back)
	app.removeSubtitleTrackCacheRoot(away.TranscodeDir)
	found := app.cachedSubtitleTrack(resolvedNow(app, ref))
	app.copySubtitleTrack(resolvedNow(app, ref))

	if found != "" {
		t.Fatalf("served %s from a cache still being removed", found)
	}
	if len(fake.ExtractTrackCalls()) != 0 {
		t.Fatal("a copy was made in a cache still being removed")
	}
	release <- struct{}{}
	app.Wait.Wait()
	requireNoFile(t, cachePath)
	app.copySubtitleTrack(resolvedNow(app, ref))
	if app.cachedSubtitleTrack(resolvedNow(app, ref)) != cachePath {
		t.Fatal("no copy is made or served once the old cache is removed")
	}
}

// A copy begun while the removal runs would be published into the directory
// being removed: the request would read the media file for it, be refused the
// copy, and read the file again.
func TestSubtitleWebVTT_MakesNoCopyWhileTheFilesInvalidationRuns(t *testing.T) {
	removing := make(chan struct{})
	release := make(chan struct{})
	previous := removeSubtitleTrackCacheDir
	removeSubtitleTrackCacheDir = func(dir string) error {
		close(removing)
		<-release
		return os.RemoveAll(dir)
	}
	t.Cleanup(func() { removeSubtitleTrackCacheDir = previous })
	app := setupTestApp(t)
	t.Cleanup(sync.OnceFunc(func() { close(release) }))
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))

	app.invalidateCommittedMovie(movieID)
	select {
	case <-removing:
	case <-time.After(5 * time.Second):
		t.Fatal("the removal of the file's copies never started")
	}
	during := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

	must.Status(t, during, http.StatusOK)
	if len(fake.ExtractTrackCalls()) != 0 || fake.SubtitleCallCount() != 1 {
		t.Fatalf("copies %d, media file conversions %d, want one read of the media file and no copy",
			len(fake.ExtractTrackCalls()), fake.SubtitleCallCount())
	}
	release <- struct{}{}
	app.Wait.Wait()
	requireNoFile(t, filepath.Dir(cachePath))

	app.SubtitleVTTCache.invalidateAll()
	after := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()

	if after.Code != http.StatusOK || !strings.Contains(after.Body.String(), cachedTrackVTT) {
		t.Fatalf("response once the removal finished = %d %q", after.Code, after.Body.String())
	}
	if len(fake.ExtractTrackCalls()) != 1 || fake.SubtitleCallCount() != 1 {
		t.Fatalf("copies %d, media file conversions %d, want the copy made once the removal finished",
			len(fake.ExtractTrackCalls()), fake.SubtitleCallCount())
	}
}

func TestSweepSubtitleTrackCache_RemovesWhatIsNoLongerUsed(t *testing.T) {
	app := setupTestApp(t)
	root := app.hlsTranscodeRoot()
	now := time.Now()
	unused := filepath.Join(subtitleTrackCacheDir(root, mediaKindMovie, 1), "2-1-1.mkv")
	used := filepath.Join(subtitleTrackCacheDir(root, mediaKindMovie, 2), "2-1-1.mkv")
	unusedWebVTT := filepath.Join(subtitleTrackCacheDir(root, mediaKindMovie, 2), "2-1-1.vtt")
	unusedCutShort := filepath.Join(subtitleTrackCacheDir(root, mediaKindMovie, 2), "3-1-1.mkv.cut")
	abandonedTemp := filepath.Join(subtitleTrackCacheDir(root, mediaKindEpisode, 3), "2-123.tmp")
	runningTemp := filepath.Join(subtitleTrackCacheDir(root, mediaKindEpisode, 4), "2-456.tmp")
	writeCachedTrack(t, unused, now.Add(-31*24*time.Hour))
	writeCachedTrack(t, used, now.Add(-29*24*time.Hour))
	writeCachedTrack(t, unusedWebVTT, now.Add(-31*24*time.Hour))
	writeCachedTrack(t, unusedCutShort, now.Add(-31*24*time.Hour))
	writeCachedTrack(t, abandonedTemp, now.Add(-4*time.Hour))
	writeCachedTrack(t, runningTemp, now.Add(-time.Minute))
	outside := filepath.Join(root, "igloo-hls-session", "old.m4s")
	writeCachedTrack(t, outside, now.Add(-365*24*time.Hour))

	app.sweepSubtitleTrackCache(now)

	requireNoFile(t, unused)
	requireNoFile(t, filepath.Dir(unused))
	requireNoFile(t, unusedWebVTT)
	requireNoFile(t, unusedCutShort)
	requireNoFile(t, abandonedTemp)
	for _, kept := range []string{used, runningTemp, outside} {
		_, err := os.Stat(kept)
		if err != nil {
			t.Fatalf("%s was swept: %v", kept, err)
		}
	}
}

func TestSweepSubtitleTrackCache_WithoutACacheDoesNothing(t *testing.T) {
	app := setupTestApp(t)

	app.sweepSubtitleTrackCache(time.Now())

	requireNoFile(t, subtitleTrackCacheRoot(app.hlsTranscodeRoot()))
}

func TestUpdateGeneralSettings_MovingTheTranscodeDirectoryRemovesTheOldTrackCache(t *testing.T) {
	app := setupSessionTestApp(t)
	admin := createTestUser(t, app, "Settings Admin", "settings-admin@example.com", true)
	oldRoot := app.hlsTranscodeRoot()
	cached := filepath.Join(subtitleTrackCacheDir(oldRoot, mediaKindMovie, 1), "2-1-1.mkv")
	writeCachedTrack(t, cached, time.Now())
	sibling := filepath.Join(oldRoot, "igloo-hls-kept", "init.mp4")
	writeCachedTrack(t, sibling, time.Now())

	// The watcher stays off: once on, it runs in app.Wait until the test ends.
	staticDir := filepath.Join(t.TempDir(), "static")
	w := serveAs(t, app, admin.ID, http.MethodPut, "/api/settings/general", generalSettingsBodyWithWatcher(staticDir, false))
	must.Status(t, w, http.StatusOK)

	if app.hlsTranscodeRoot() == oldRoot {
		t.Fatal("the save did not move the transcode directory")
	}
	oldCache := subtitleTrackCacheRoot(oldRoot)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, err := os.Stat(oldCache)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	requireNoFile(t, oldCache)
	_, err := os.Stat(sibling)
	must.NoErr(t, err, "the old transcode directory lost more than the track cache")
}

func TestSubtitleStream_ServesTheCachedCopy(t *testing.T) {
	overrideSubtitleStreamTiming(t, time.Hour, time.Second, 0)
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{streamFunc: writingSubtitleStreams(testStreamHeader, nil)}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "hdmv_pgs_subtitle")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	writeCachedTrack(t, cachePath, time.Now().Add(-time.Hour))

	recorder := serveSubtitleStream(t, app, viewer.ID, movieSubtitleStreamPath(movieID, "0", "?start=90"))
	app.Wait.Wait()

	calls := fake.StreamCalls()
	want := ffmpeg.SubtitleStreamParams{InputPath: cachePath, FromCache: true, StartSec: 90}
	if recorder.Code != http.StatusOK || len(calls) != 1 || calls[0] != want {
		t.Fatalf("status %d, stream calls %+v, want [%+v]", recorder.Code, calls, want)
	}
	if len(fake.ExtractTrackCalls()) != 0 {
		t.Fatal("a cached track was copied again")
	}
}

func TestSubtitleStream_FallsBackToTheMediaFileWhenTheCachedCopyFails(t *testing.T) {
	overrideSubtitleStreamTiming(t, time.Hour, time.Second, time.Hour)
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	readable := writingSubtitleStreams(testStreamHeader, nil)
	unreadable := writingSubtitleStreams(nil, errors.New("Invalid data found when processing input"))
	fake := &fakeFFmpeg{streamFunc: func(ctx context.Context, params ffmpeg.SubtitleStreamParams) (ffmpeg.SubtitleStream, error) {
		if params.FromCache {
			return unreadable(ctx, params)
		}
		return readable(ctx, params)
	}}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	writeCachedTrack(t, cachePath, time.Now())

	recorder := serveSubtitleStream(t, app, viewer.ID, movieSubtitleStreamPath(movieID, "0", ""))

	calls := fake.StreamCalls()
	if recorder.Code != http.StatusOK || len(calls) != 2 || !calls[0].FromCache || calls[1].InputPath != sourcePath {
		t.Fatalf("status %d, stream calls %+v, want the cache then the media file", recorder.Code, calls)
	}
	requireNoFile(t, cachePath)
}

func TestSubtitleStream_RemovesACachedCopyThatBreaksOffMidStream(t *testing.T) {
	overrideSubtitleStreamTiming(t, time.Hour, time.Second, time.Hour)
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	broken := append(slices.Clone(testStreamHeader), testStreamCluster[:4]...)
	app.FFmpeg = &fakeFFmpeg{streamFunc: writingSubtitleStreams(broken, errors.New("Invalid data found when processing input"))}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	writeCachedTrack(t, cachePath, time.Now())
	server := subtitleStreamServer(t, app, viewer.ID)

	response, err := http.Get(server.URL + movieSubtitleStreamPath(movieID, "0", ""))
	must.NoErr(t, err)
	defer response.Body.Close()
	_, err = io.ReadAll(response.Body)
	if err == nil {
		t.Fatal("a stream that broke off ended like a complete one")
	}

	// The copy goes before the connection is cut, so the next stream reads
	// the media file instead of breaking off the same way.
	requireNoFile(t, cachePath)
}

// FFmpeg closes its output a moment before it exits; a player leaving in that
// moment kills it, and the run it cut short says nothing about the copy.
func TestSubtitleStream_KeepsACachedCopyWhenThePlayerLeavesAsFFmpegExits(t *testing.T) {
	overrideSubtitleStreamTiming(t, time.Hour, time.Second, time.Hour)
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	streams := make(chan *scriptedSubtitleStream, 1)
	app.FFmpeg = &fakeFFmpeg{streamFunc: heldSubtitleStreams(streams)}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	writeCachedTrack(t, cachePath, time.Now())
	server := subtitleStreamServer(t, app, viewer.ID)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+movieSubtitleStreamPath(movieID, "0", ""), nil)
	must.NoErr(t, err)
	responses := make(chan *http.Response, 1)
	go func() {
		response, doErr := http.DefaultClient.Do(request)
		if doErr == nil {
			responses <- response
		}
	}()
	stream := receiveStream(t, streams)
	if !stream.params.FromCache {
		t.Fatalf("stream = %+v, want the cached copy", stream.params)
	}
	// The whole stream, then its output closes while FFmpeg has yet to exit.
	stream.write(t, append(slices.Clone(testStreamHeader), testStreamCluster...))
	_ = stream.writer.Close()
	response := <-responses
	defer response.Body.Close()
	_ = readExactly(t, response.Body, len(testPrimedStream(testStreamCluster)))

	cancel()
	waitForStreamEnd(t, stream)
	deadline := time.Now().Add(5 * time.Second)
	for len(app.SubtitleStreamSlots) != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if len(app.SubtitleStreamSlots) != 0 {
		t.Fatal("the handler did not finish")
	}

	_, err = os.Stat(cachePath)
	must.NoErr(t, err, "a good copy was deleted when its player left")
}

func TestSubtitleStream_CopiesATrackIntoTheCacheOnceItsStreamStaysOpen(t *testing.T) {
	overrideSubtitleStreamTiming(t, time.Hour, time.Second, 20*time.Millisecond)
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	streams := make(chan *scriptedSubtitleStream, 2)
	copied := make(chan struct{})
	fake := &fakeFFmpeg{
		streamFunc: heldSubtitleStreams(streams),
		extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
			defer close(copied)
			return copyingTracks(ctx, params)
		},
	}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "hdmv_pgs_subtitle")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	// A rescan before the stream must not cost it the copy.
	app.invalidateCommittedMovie(movieID)
	app.Wait.Wait()

	served := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		served <- serveSubtitleStream(t, app, viewer.ID, movieSubtitleStreamPath(movieID, "0", ""))
	}()
	stream := receiveStream(t, streams)
	stream.write(t, testStreamHeader)
	select {
	case <-copied:
	case <-time.After(5 * time.Second):
		t.Fatal("a stream open past the gate was never copied")
	}
	stream.end(nil)
	<-served
	app.Wait.Wait()

	_, err := os.Stat(cachePath)
	must.NoErr(t, err, "the copy was not published")

	go func() {
		served <- serveSubtitleStream(t, app, viewer.ID, movieSubtitleStreamPath(movieID, "0", ""))
	}()
	second := receiveStream(t, streams)
	if !second.params.FromCache || second.params.InputPath != cachePath {
		t.Fatalf("second stream = %+v, want the cached copy", second.params)
	}
	second.write(t, testStreamHeader)
	second.end(nil)
	<-served
}

func TestSubtitleStream_DoesNotCopyATrackWhoseStreamEndsBeforeTheGate(t *testing.T) {
	overrideSubtitleStreamTiming(t, time.Hour, time.Second, time.Hour)
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{
		streamFunc:       writingSubtitleStreams(testStreamHeader, nil),
		extractTrackFunc: copyingTracks,
	}
	app.FFmpeg = fake
	movieID, _ := insertSubtitleStreamMovie(t, app, "mkv", "subrip")

	recorder := serveSubtitleStream(t, app, viewer.ID, movieSubtitleStreamPath(movieID, "0", ""))
	app.Wait.Wait()

	if recorder.Code != http.StatusOK || len(fake.ExtractTrackCalls()) != 0 {
		t.Fatalf("status %d, copies %d, want no copy of a stream that ended first", recorder.Code, len(fake.ExtractTrackCalls()))
	}
}

func TestSubtitleWebVTT_ConvertsTheCachedCopyWhenThereIsOne(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	writeCachedTrack(t, cachePath, time.Now())

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()

	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), "from the cached track") {
		t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
	}
	cachedCalls := fake.CachedSubtitleCalls()
	if len(cachedCalls) != 1 || cachedCalls[0] != cachePath || fake.SubtitleCallCount() != 0 {
		t.Fatalf("cached conversions %v, media file conversions %d", cachedCalls, fake.SubtitleCallCount())
	}
	if starts := fake.CachedSubtitleStarts(); starts[0] != 0 {
		t.Fatalf("cached conversion shifted by %v, want no shift for a file starting at zero", starts)
	}
}

// The copy keeps the media file's own timestamps; converting the media file
// subtracts its container start, so converting the copy must too.
func TestSubtitleWebVTT_ShiftsTheCachedCopyOntoTheMediaFilesTimeline(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "1.400000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	writeCachedTrack(t, expectedCachePath(t, app, testTrackRef(movieID, sourcePath)), time.Now())

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

	starts := fake.CachedSubtitleStarts()
	if recorder.Code != http.StatusOK || len(starts) != 1 || starts[0] != 1.4 {
		t.Fatalf("status %d, cached conversions shifted by %v, want 1.4 s", recorder.Code, starts)
	}
}

// A probe stuck on a slow share must not spend the conversion's whole
// deadline, or there is none left to read the media file instead.
func TestSubtitleWebVTT_ReadsTheMediaFileWhenTheStartTimeProbeStalls(t *testing.T) {
	previous := subtitleStartProbeTimeout
	subtitleStartProbeTimeout = 20 * time.Millisecond
	t.Cleanup(func() { subtitleStartProbeTimeout = previous })
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{}
	app.FFmpeg = fake
	app.Ffprobe = stuckProbe{}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	writeCachedTrack(t, expectedCachePath(t, app, testTrackRef(movieID, sourcePath)), time.Now())

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

	if recorder.Code != http.StatusOK || fake.SubtitleCallCount() != 1 {
		t.Fatalf("status %d, media file conversions %d, want the media file read after the probe gave up",
			recorder.Code, fake.SubtitleCallCount())
	}
}

func TestSubtitleWebVTT_ReadsTheMediaFileWhenItsStartTimeIsUnknown(t *testing.T) {
	for name, probe := range map[string]startTimeProbe{
		"probe failed":       {err: errors.New("ffprobe: Invalid data found when processing input")},
		"invalid start time": {startTime: "soon"},
	} {
		t.Run(name, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			fake := &fakeFFmpeg{}
			app.FFmpeg = fake
			app.Ffprobe = probe
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
			writeCachedTrack(t, expectedCachePath(t, app, testTrackRef(movieID, sourcePath)), time.Now())

			recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

			if recorder.Code != http.StatusOK || len(fake.CachedSubtitleCalls()) != 0 || fake.SubtitleCallCount() != 1 {
				t.Fatalf("status %d, cached conversions %v, media file conversions %d",
					recorder.Code, fake.CachedSubtitleCalls(), fake.SubtitleCallCount())
			}
		})
	}
}

func TestSubtitleWebVTT_FallsBackToTheMediaFileWhenTheCachedCopyFails(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{cachedSubtitleErr: errors.New("Invalid data found when processing input")}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	writeCachedTrack(t, expectedCachePath(t, app, testTrackRef(movieID, sourcePath)), time.Now())

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

	if recorder.Code != http.StatusOK || recorder.Body.String() != "WEBVTT\n" || fake.SubtitleCallCount() != 1 {
		t.Fatalf("response = %d %q, media file conversions %d", recorder.Code, recorder.Body.String(), fake.SubtitleCallCount())
	}
}

const cachedTrackVTT = "from the cached track"

// awaitSubtitleResponse fails the test rather than hang when a request that
// should have been answered by now never is.
func awaitSubtitleResponse(t *testing.T, served <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case recorder := <-served:
		return recorder
	case <-time.After(5 * time.Second):
		t.Fatal("the request was never answered")
		return nil
	}
}

// A web-only viewer has no subtitle stream to leave a copy behind, so the
// request makes it: one read of the media file, kept for every later request.
func TestSubtitleWebVTT_FirstRequestCopiesTheTrackAndConvertsTheCopy(t *testing.T) {
	for _, codec := range []string{"subrip", "ass"} {
		t.Run(codec, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
			app.FFmpeg = fake
			app.Ffprobe = startTimeProbe{startTime: "0.000000"}
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", codec)
			cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
			// A rescan before the request must not cost it the copy.
			app.invalidateCommittedMovie(movieID)
			app.Wait.Wait()

			recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()

			if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), cachedTrackVTT) {
				t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
			}
			copies := fake.ExtractTrackCalls()
			if len(copies) != 1 || copies[0].ConvertToSubRip || fake.SubtitleCallCount() != 0 {
				t.Fatalf("copies %+v, media file conversions %d", copies, fake.SubtitleCallCount())
			}
			content, err := os.ReadFile(cachePath)
			if err != nil || string(content) != "copied track" {
				t.Fatalf("published copy = %q, %v", content, err)
			}
			requireNoTemporaryFiles(t, filepath.Dir(cachePath))

			// The copy outlives the WebVTT entry: an expiry, a restart or another
			// file's rescan must not cost a second read of the media file.
			app.SubtitleVTTCache.invalidateAll()
			again := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()

			must.Status(t, again, http.StatusOK)
			converted := fake.CachedSubtitleCalls()
			if len(fake.ExtractTrackCalls()) != 1 || fake.SubtitleCallCount() != 0 || len(converted) != 2 || converted[1] != cachePath {
				t.Fatalf("copies %d, media file conversions %d, copy conversions %v",
					len(fake.ExtractTrackCalls()), fake.SubtitleCallCount(), converted)
			}
		})
	}
}

// No Matroska copy converts a WebVTT or plain-text track to the cues the
// media file gives, and in Matroska that read is of the whole file. The first
// request keeps what it read; later ones, with the WebVTT cache emptied by an
// expiry or a restart, answer from that and run no FFmpeg at all. A SubRip
// copy a stream left is not converted in its place, and stays for the streams.
func TestSubtitleWebVTT_KeepsTheWebVTTOfATrackItsCopyWouldChange(t *testing.T) {
	tests := []struct {
		codec     string
		container string
	}{
		{codec: "webvtt", container: "mkv"},
		{codec: "webvtt", container: "webm"},
		{codec: "text", container: "mkv"},
	}
	for _, tt := range tests {
		t.Run(tt.codec+" in "+tt.container, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
			app.FFmpeg = fake
			app.Ffprobe = startTimeProbe{startTime: "0.000000"}
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, tt.container, tt.codec)
			kept := testTrackRef(movieID, sourcePath)
			kept.AsWebVTT = true
			keptPath := expectedCachePath(t, app, kept)
			streamed := testTrackRef(movieID, sourcePath)
			streamed.ConvertToSubRip = true
			streamedPath := expectedCachePath(t, app, streamed)
			writeCachedTrack(t, streamedPath, time.Now())

			recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()

			if recorder.Code != http.StatusOK || recorder.Body.String() != "WEBVTT\n" {
				t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
			}
			content, err := os.ReadFile(keptPath)
			if err != nil || string(content) != "WEBVTT\n" {
				t.Fatalf("kept WebVTT = %q, %v", content, err)
			}
			requireNoTemporaryFiles(t, filepath.Dir(keptPath))

			app.SubtitleVTTCache.invalidateAll()
			again := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "?start=1")
			app.Wait.Wait()

			if again.Code != http.StatusOK || again.Body.String() != "WEBVTT\n" {
				t.Fatalf("second response = %d %q", again.Code, again.Body.String())
			}
			if fake.SubtitleCallCount() != 1 || len(fake.ExtractTrackCalls()) != 0 || len(fake.CachedSubtitleCalls()) != 0 {
				t.Fatalf("media file conversions %d, Matroska copies %d, copy conversions %d, want one read of the media file and nothing else",
					fake.SubtitleCallCount(), len(fake.ExtractTrackCalls()), len(fake.CachedSubtitleCalls()))
			}
			_, err = os.Stat(streamedPath)
			must.NoErr(t, err, "the stream's SubRip copy was removed")
		})
	}
}

// webVTTReadFFmpeg runs during while the media file is converted to WebVTT,
// reports diagnostics with the result, and fails the conversion with err when
// set.
type webVTTReadFFmpeg struct {
	*fakeFFmpeg
	during      func()
	diagnostics string
	err         error
}

func (f *webVTTReadFFmpeg) ExtractSubtitleAsWebVTT(ctx context.Context, path string, streamIndex int64) ([]byte, string, error) {
	out, _, err := f.fakeFFmpeg.ExtractSubtitleAsWebVTT(ctx, path, streamIndex)
	if f.during != nil {
		f.during()
	}
	if f.err != nil {
		return nil, "", f.err
	}
	return out, f.diagnostics, err
}

// The read made to keep a track's WebVTT is of the whole media file. What it
// converted answers the request even when it cannot be kept; reading the file
// a second time for the same bytes could double a wait of minutes.
func TestSubtitleWebVTT_AnswersWithTheWebVTTItCouldNotKeep(t *testing.T) {
	tests := []struct {
		name        string
		prepare     func(t *testing.T, keptPath string)
		during      func(t *testing.T, sourcePath string)
		diagnostics string
	}{
		// FFmpeg exits 0 with the cues it reached, which may not be all of them.
		{name: "read cut short", diagnostics: "File ended prematurely"},
		{
			name: "larger than the cache allows",
			prepare: func(t *testing.T, keptPath string) {
				previous := subtitleTrackCacheMaxBytes
				subtitleTrackCacheMaxBytes = int64(len("WEBVTT\n"))
				t.Cleanup(func() { subtitleTrackCacheMaxBytes = previous })
			},
		},
		{
			name: "its name in the cache cannot be written",
			prepare: func(t *testing.T, keptPath string) {
				writeCachedTrack(t, filepath.Join(keptPath, "in the way"), time.Now())
			},
		},
		{
			name: "source replaced while it was read",
			during: func(t *testing.T, sourcePath string) {
				replaceSourceKeepingSizeAndTime(t, sourcePath)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
			fake := &webVTTReadFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, diagnostics: tt.diagnostics}
			if tt.during != nil {
				fake.during = func() { tt.during(t, sourcePath) }
			}
			app.FFmpeg = fake
			kept := testTrackRef(movieID, sourcePath)
			kept.AsWebVTT = true
			keptPath := expectedCachePath(t, app, kept)
			if tt.prepare != nil {
				tt.prepare(t, keptPath)
			}

			recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()

			if recorder.Code != http.StatusOK || recorder.Body.String() != "WEBVTT\n" {
				t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
			}
			if fake.SubtitleCallCount() != 1 {
				t.Fatalf("media file conversions = %d, want the one read answer the request", fake.SubtitleCallCount())
			}
			// Checked before the lookup, which prunes a file kept under another name.
			keptFiles, globErr := filepath.Glob(filepath.Join(filepath.Dir(keptPath), "*"+subtitleTrackWebVTTExt))
			must.NoErr(t, globErr)
			for _, path := range keptFiles {
				info, statErr := os.Stat(path)
				if statErr == nil && info.Mode().IsRegular() {
					t.Fatalf("WebVTT that could not be kept was written to %s", path)
				}
			}
			if app.cachedSubtitleTrack(resolvedNow(app, kept)) != "" {
				t.Fatal("WebVTT that could not be kept is served from the cache")
			}
			requireNoTemporaryFiles(t, filepath.Dir(keptPath))
		})
	}
}

// loggedRead is one read of a media file: what it gave, and what FFmpeg logged
// in a run that ended well.
type loggedRead struct {
	output      string
	diagnostics string
}

// loggedReadsFFmpeg answers each read of a media file, for a Matroska copy or
// for WebVTT, with the next of reads. during, when set, runs while a Matroska
// copy is read, with the read's number from 0. When failure is set, a read
// past reads fails with it.
type loggedReadsFFmpeg struct {
	*fakeFFmpeg
	reads   []loggedRead
	failure error
	during  func(read int)
	calls   atomic.Int32
}

func (f *loggedReadsFFmpeg) next() (loggedRead, error) {
	read := int(f.calls.Add(1) - 1)
	if f.during != nil {
		f.during(read)
	}
	failed := f.failure != nil && read >= len(f.reads)
	if failed {
		return loggedRead{}, f.failure
	}
	return f.reads[read], nil
}

func (f *loggedReadsFFmpeg) ExtractSubtitleAsWebVTT(context.Context, string, int64) ([]byte, string, error) {
	read, err := f.next()
	if err != nil {
		return nil, "", err
	}
	return []byte(read.output), read.diagnostics, nil
}

func (f *loggedReadsFFmpeg) ExtractSubtitleMatroska(_ context.Context, params ffmpeg.SubtitleExtractParams) (string, error) {
	read, err := f.next()
	if err != nil {
		return "", err
	}
	return read.diagnostics, os.WriteFile(params.OutputPath, []byte(read.output), 0o644)
}

// cutShortCopy is what the copy set aside for ref holds, as a WebVTT request
// would find it, and how many such copies the track has on disk.
func cutShortCopy(t *testing.T, app *Application, ref subtitleTrackRef) (string, int) {
	t.Helper()
	found := app.convertibleSubtitleTrack(resolvedNow(app, ref))
	held := ""
	isSetAside := strings.HasSuffix(found, subtitleTrackCutShortExt)
	if isSetAside {
		content, err := os.ReadFile(found)
		must.NoErr(t, err, "read the copy set aside")
		held = string(content)
	}
	onDisk, err := filepath.Glob(filepath.Join(filepath.Dir(expectedCachePath(t, app, ref)), "*"+subtitleTrackCutShortExt))
	must.NoErr(t, err, "list the copies set aside")
	return held, len(onDisk)
}

// FFmpeg exits 0 on a read cut short and says so only in its log. Such a read
// may have failed part-way on a share and succeed later, so its copy is not
// kept: the longest of them is set aside for WebVTT requests to convert. A file
// that is itself damaged gives as many bytes every time, and its Matroska copy
// is then kept, or every stream would read the file again; kept WebVTT, whose
// requests memory answers meanwhile, never is.
func TestCopySubtitleTrack_KeepsACutShortReadOnlyOnceItRepeats(t *testing.T) {
	const cutShort = "File ended prematurely"
	// A read's output is its copy, so one that got further is the longer text.
	tests := []struct {
		name string
		// before runs ahead of the read numbered beforeRead, counted from 0.
		beforeRead int
		before     func(t *testing.T, app *Application, ref subtitleTrackRef)
		reads      []loggedRead
		wantKept   []bool
		// wantSetAside is the copy set aside for WebVTT requests after each
		// read: the longest one not kept, or none.
		wantSetAside []string
		// The Matroska copy set aside for the file before stays on disk from
		// beforeRead on, for invalidation or the sweep to remove.
		leavesEarlierCopy bool
	}{
		{
			name:         "a whole read",
			reads:        []loggedRead{{output: "every cue"}},
			wantKept:     []bool{true},
			wantSetAside: []string{""},
		},
		{
			name:         "cut short at the same place twice",
			reads:        []loggedRead{{"half", cutShort}, {"half", cutShort}},
			wantKept:     []bool{false, true},
			wantSetAside: []string{"half", ""},
		},
		{
			name:         "cut short once, then whole",
			reads:        []loggedRead{{"half", cutShort}, {output: "every cue"}},
			wantKept:     []bool{false, true},
			wantSetAside: []string{"half", ""},
		},
		{
			name:         "cut short later each time",
			reads:        []loggedRead{{"1/3", cutShort}, {"half", cutShort}, {"three quarters", cutShort}, {"three quarters", cutShort}},
			wantKept:     []bool{false, false, false, true},
			wantSetAside: []string{"1/3", "half", "three quarters", ""},
		},
		{
			name:         "cut short sooner once in between",
			reads:        []loggedRead{{"half", cutShort}, {"1/3", cutShort}, {"half", cutShort}},
			wantKept:     []bool{false, false, true},
			wantSetAside: []string{"half", "half", ""},
		},
		{
			// What cut the shorter reads short passes: the file can be read
			// further, so a copy of them would lose cues the first one had.
			name:         "cut short sooner than a read before",
			reads:        []loggedRead{{"three quarters", cutShort}, {"half", cutShort}, {"half", cutShort}, {"three quarters", cutShort}},
			wantKept:     []bool{false, false, false, true},
			wantSetAside: []string{"three quarters", "three quarters", "three quarters", ""},
		},
		{
			name:       "another file under the same path starts again",
			beforeRead: 1,
			before: func(t *testing.T, app *Application, ref subtitleTrackRef) {
				replaceSourceKeepingSizeAndTime(t, ref.SourcePath)
			},
			reads:             []loggedRead{{"half", cutShort}, {"half", cutShort}, {"half", cutShort}},
			wantKept:          []bool{false, false, true},
			wantSetAside:      []string{"half", "half", ""},
			leavesEarlierCopy: true,
		},
		{
			// The longest read of the file that was there before says nothing
			// of how far this one can be read.
			name:       "another file under the same path, cut short sooner",
			beforeRead: 1,
			before: func(t *testing.T, app *Application, ref subtitleTrackRef) {
				replaceSourceKeepingSizeAndTime(t, ref.SourcePath)
			},
			reads:             []loggedRead{{"three quarters", cutShort}, {"half", cutShort}, {"half", cutShort}},
			wantKept:          []bool{false, false, true},
			wantSetAside:      []string{"three quarters", "half", ""},
			leavesEarlierCopy: true,
		},
		{
			// The whole read between them is what the first is compared with no more.
			name:       "cut short again after a whole copy was lost",
			beforeRead: 2,
			before: func(t *testing.T, app *Application, ref subtitleTrackRef) {
				must.NoErr(t, os.Remove(expectedCachePath(t, app, ref)), "remove the kept copy")
			},
			reads:        []loggedRead{{"half", cutShort}, {output: "every cue"}, {"half", cutShort}, {"half", cutShort}},
			wantKept:     []bool{false, true, false, true},
			wantSetAside: []string{"half", "", "half", ""},
		},
		{
			name:       "a file the scanner invalidated starts again",
			beforeRead: 1,
			before: func(t *testing.T, app *Application, ref subtitleTrackRef) {
				app.invalidateSubtitleTrackCache(ref.Kind, ref.FileID)
				app.Wait.Wait()
			},
			reads:        []loggedRead{{"half", cutShort}, {"half", cutShort}, {"half", cutShort}},
			wantKept:     []bool{false, false, true},
			wantSetAside: []string{"half", "half", ""},
		},
		{
			name:       "a cache that was removed starts again",
			beforeRead: 1,
			before: func(t *testing.T, app *Application, ref subtitleTrackRef) {
				app.removeSubtitleTrackCacheRoot(app.hlsTranscodeRoot())
				app.Wait.Wait()
			},
			reads:        []loggedRead{{"half", cutShort}, {"half", cutShort}, {"half", cutShort}},
			wantKept:     []bool{false, false, true},
			wantSetAside: []string{"half", "half", ""},
		},
	}
	forms := []struct {
		name     string
		codec    string
		asWebVTT bool
	}{
		{name: "Matroska copy", codec: "subrip"},
		{name: "kept WebVTT", codec: "webvtt", asWebVTT: true},
	}
	for _, form := range forms {
		for _, tt := range tests {
			t.Run(form.name+"/"+tt.name, func(t *testing.T) {
				app := setupTestApp(t)
				movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", form.codec)
				app.FFmpeg = &loggedReadsFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, reads: tt.reads}
				app.Ffprobe = startTimeProbe{startTime: "0.000000"}
				ref := testTrackRef(movieID, sourcePath)
				ref.AsWebVTT = form.asWebVTT

				for read, wantKept := range tt.wantKept {
					runsBefore := tt.before != nil && read == tt.beforeRead
					if runsBefore {
						tt.before(t, app, ref)
					}
					logged := tt.reads[read].diagnostics != ""
					if form.asWebVTT {
						wantKept = !logged
					}

					got, err := app.copySubtitleTrack(resolvedNow(app, ref))

					must.NoErr(t, err, "copySubtitleTrack")
					// A request waiting on the read is answered from it: with its
					// WebVTT, kept or not, or by converting the Matroska copy that
					// is kept or, failing that, the longest one set aside.
					wantVTT, wantSetAside := "", tt.wantSetAside[read]
					if form.asWebVTT {
						wantVTT, wantSetAside = tt.reads[read].output, ""
					}
					must.Eq(t, fmt.Sprintf("WebVTT of read %d", read+1), string(got.cues), wantVTT)
					must.Eq(t, fmt.Sprintf("WebVTT of read %d marked cut short", read+1), got.cutShort, form.asWebVTT && logged)
					kept := app.cachedSubtitleTrack(resolvedNow(app, ref)) != ""
					must.Eq(t, fmt.Sprintf("kept after read %d", read+1), kept, wantKept)
					setAside, cutShortCopies := cutShortCopy(t, app, ref)
					must.Eq(t, fmt.Sprintf("set aside after read %d", read+1), setAside, wantSetAside)
					wantCopies := min(len(wantSetAside), 1)
					if tt.leavesEarlierCopy && read >= tt.beforeRead && !form.asWebVTT {
						wantCopies++
					}
					must.Eq(t, fmt.Sprintf("copies set aside after read %d", read+1), cutShortCopies, wantCopies)
					requireNoTemporaryFiles(t, filepath.Dir(expectedCachePath(t, app, ref)))
				}
			})
		}
	}
}

// A copy invalidated while it was read is of a file the scanner has since
// looked at again, so its size is nothing to compare the next read with.
func TestCopySubtitleTrack_AReadInvalidatedMeanwhileIsNotRemembered(t *testing.T) {
	const cutShort = "File ended prematurely"
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	elsewhere := t.TempDir()
	app.FFmpeg = &loggedReadsFFmpeg{
		fakeFFmpeg: &fakeFFmpeg{},
		reads:      []loggedRead{{"half", cutShort}, {"half", cutShort}, {"half", cutShort}},
		during: func(read int) {
			if read == 0 {
				// Stops every copy being made from being published, and
				// leaves this one's directory alone.
				app.removeSubtitleTrackCacheRoot(elsewhere)
			}
		},
	}

	for read, wantKept := range []bool{false, false, true} {
		_, err := app.copySubtitleTrack(resolvedNow(app, ref))
		app.Wait.Wait()

		must.NoErr(t, err, "copySubtitleTrack")
		kept := app.cachedSubtitleTrack(resolvedNow(app, ref)) != ""
		must.Eq(t, fmt.Sprintf("kept after read %d", read+1), kept, wantKept)
	}
}

// The request converts an unkept copy against the start time of the file its
// path leads to. A link pointed at another file during the read would have it
// answer with the first file's cues on the second's timeline, so the request
// reads the file its path now leads to, as it would on finding no kept copy.
func TestSubtitleWebVTT_DoesNotConvertACutShortCopyOfAFileThePathHasLeft(t *testing.T) {
	tests := []struct {
		name                     string
		linkMoves                bool
		wantCopyConversions      int
		wantMediaFileConversions int
	}{
		{name: "the link stays", wantCopyConversions: 1},
		{name: "the link is pointed at another file", linkMoves: true, wantMediaFileConversions: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
			asked := sourcePath + ".asked"
			other := sourcePath + ".other"
			must.NoErr(t, os.Rename(sourcePath, asked), "move the source behind a link")
			must.NoErr(t, os.WriteFile(other, []byte("another film's bytes"), 0o644), "write the other file")
			must.NoErr(t, os.Symlink(asked, sourcePath), "point the link")
			base := &fakeFFmpeg{}
			// The second read is the media file's own conversion, when it comes to it.
			fake := &loggedReadsFFmpeg{fakeFFmpeg: base, reads: []loggedRead{{"half", "File ended prematurely"}, {output: "WEBVTT\n"}}}
			if tt.linkMoves {
				fake.during = func(read int) {
					if read == 0 {
						must.NoErr(t, os.Remove(sourcePath), "remove the link")
						must.NoErr(t, os.Symlink(other, sourcePath), "point the link at the other file")
					}
				}
			}
			app.FFmpeg = fake
			app.Ffprobe = startTimeProbe{startTime: "0.000000"}

			recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()

			must.Status(t, recorder, http.StatusOK)
			must.Eq(t, "conversions of the unkept copy", len(base.CachedSubtitleCalls()), tt.wantCopyConversions)
			must.Eq(t, "reads of the media file for a copy or WebVTT", int(fake.calls.Load()), 1+tt.wantMediaFileConversions)
		})
	}
}

// The copy set aside lies beside where the kept one would, so it is found only
// as that one would be: not after the link was pointed elsewhere, the scanner
// invalidated the file, or the transcode directory moved, even there and back.
// No stream is served from it.
func TestCutShortSubtitleTrack_IsFoundOnlyAsAKeptCopyWouldBe(t *testing.T) {
	tests := []struct {
		name      string
		afterRead func(t *testing.T, app *Application, ref subtitleTrackRef, other string)
		wantFound bool
	}{
		{name: "nothing changed", wantFound: true},
		{
			name: "the link is pointed at another file",
			afterRead: func(t *testing.T, _ *Application, ref subtitleTrackRef, other string) {
				must.NoErr(t, os.Remove(ref.SourcePath), "remove the link")
				must.NoErr(t, os.Symlink(other, ref.SourcePath), "point the link at the other file")
			},
		},
		{
			name: "the scanner invalidated the file",
			afterRead: func(_ *testing.T, app *Application, ref subtitleTrackRef, _ string) {
				app.invalidateSubtitleTrackCache(ref.Kind, ref.FileID)
				app.Wait.Wait()
			},
		},
		{
			name: "the transcode directory moved",
			afterRead: func(t *testing.T, app *Application, _ subtitleTrackRef, _ string) {
				moved := *app.CurrentSettings()
				moved.TranscodeDir = filepath.Join(t.TempDir(), "moved")
				app.SetSettings(&moved)
			},
		},
		{
			name: "the transcode directory moved away and back",
			afterRead: func(t *testing.T, app *Application, _ subtitleTrackRef, _ string) {
				away := *app.CurrentSettings()
				back := away
				away.TranscodeDir = filepath.Join(t.TempDir(), "moved")
				app.SetSettings(&away)
				app.removeSubtitleTrackCacheRoot(back.TranscodeDir)
				app.SetSettings(&back)
				app.removeSubtitleTrackCacheRoot(away.TranscodeDir)
				app.Wait.Wait()
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
			asked := sourcePath + ".asked"
			other := sourcePath + ".other"
			must.NoErr(t, os.Rename(sourcePath, asked), "move the source behind a link")
			must.NoErr(t, os.WriteFile(other, []byte("another film's bytes"), 0o644), "write the other file")
			must.NoErr(t, os.Symlink(asked, sourcePath), "point the link")
			app.FFmpeg = &loggedReadsFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, reads: []loggedRead{{"half", "File ended prematurely"}}}
			ref := resolvedNow(app, testTrackRef(movieID, sourcePath))
			_, err := app.copySubtitleTrack(ref)
			must.NoErr(t, err, "copySubtitleTrack")
			setAside := app.convertibleSubtitleTrack(ref)
			wantSetAside := expectedCachePath(t, app, ref) + subtitleTrackCutShortExt
			must.Eq(t, "copy set aside by the read FFmpeg complained about", setAside, wantSetAside)
			forStreams := app.cachedSubtitleTrack(ref)
			must.Eq(t, "copy a stream is served from", forStreams, "")
			if tt.afterRead != nil {
				tt.afterRead(t, app, ref, other)
			}

			found := app.convertibleSubtitleTrack(ref) != ""

			must.Eq(t, "found", found, tt.wantFound)
		})
	}
}

// The copy a WebVTT request makes is of the whole media file. When FFmpeg
// logged an error reading it the copy is not kept, and the request converts
// the one set aside instead of reading the file a second time. A scheduled copy
// of such a read, which no viewer waits on, converts nothing.
func TestSubtitleWebVTT_AnswersFromTheCopyItCouldNotKeep(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks, extractTrackDiagnostics: "File ended prematurely"}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	ref := testTrackRef(movieID, sourcePath)

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()

	must.Status(t, recorder, http.StatusOK)
	must.Eq(t, "body, the copy's conversion", recorder.Body.String(), "WEBVTT\n\nNOTE from the cached track\n")
	must.Eq(t, "reads of the media file for a copy", len(fake.ExtractTrackCalls()), 1)
	must.Eq(t, "conversions of the media file", fake.SubtitleCallCount(), 0)
	kept := app.cachedSubtitleTrack(resolvedNow(app, ref))
	must.Eq(t, "copy kept from a read FFmpeg complained about", kept, "")
	setAside := expectedCachePath(t, app, ref) + subtitleTrackCutShortExt
	must.Eq(t, "copies converted", fmt.Sprint(fake.CachedSubtitleCalls()), fmt.Sprint([]string{setAside}))
	requireNoTemporaryFiles(t, filepath.Dir(expectedCachePath(t, app, ref)))

	// The media file has changed size since, so this read is compared with none.
	must.NoErr(t, os.WriteFile(sourcePath, []byte("another version of the media file"), 0o644), "rewrite the source")
	app.cacheSubtitleTrack(resolvedNow(app, ref))

	must.Eq(t, "reads of the media file after a scheduled copy", len(fake.ExtractTrackCalls()), 2)
	must.Eq(t, "conversions of the copy after a scheduled copy", len(fake.CachedSubtitleCalls()), 1)
}

// The copy's file time says when it was set aside, not when FFmpeg last wrote
// it: a lookup that began before then must not take it for one set aside long
// before the source it found.
func TestCopySubtitleTrack_MarksACopySetAsideWithWhenItWas(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	longAgo := time.Now().Add(-time.Hour)
	fake := &fakeFFmpeg{
		extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
			err := copyingTracks(ctx, params)
			if err != nil {
				return err
			}
			return os.Chtimes(params.OutputPath, longAgo, longAgo)
		},
		extractTrackDiagnostics: "File ended prematurely",
	}
	app.FFmpeg = fake
	ref := testTrackRef(movieID, sourcePath)

	_, err := app.copySubtitleTrack(resolvedNow(app, ref))
	must.NoErr(t, err, "copy")

	setAside, err := os.Stat(expectedCachePath(t, app, ref) + subtitleTrackCutShortExt)
	must.NoErr(t, err, "copy set aside")
	if time.Since(setAside.ModTime()) > time.Minute {
		t.Fatalf("copy set aside at %v, want about now", setAside.ModTime())
	}
}

// A read that gave less than one before it has lost cues the file can give.
// Its copy is dropped, and the request that waited on it converts the longer
// one set aside before, as it would have the copy kept from that read.
func TestSubtitleWebVTT_ConvertsTheLongestCopyWhenItsOwnReadGaveLess(t *testing.T) {
	const cutShort = "File ended prematurely"
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	base := &fakeFFmpeg{}
	reads := &loggedReadsFFmpeg{fakeFFmpeg: base, reads: []loggedRead{{"three quarters", cutShort}, {"half", cutShort}}}
	app.FFmpeg = reads
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	ref := testTrackRef(movieID, sourcePath)
	_, err := app.copySubtitleTrack(resolvedNow(app, ref))
	must.NoErr(t, err, "a stream's copy, cut short")

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()

	must.Status(t, recorder, http.StatusOK)
	must.Eq(t, "reads of the media file", int(reads.calls.Load()), 2)
	setAside, cutShortCopies := cutShortCopy(t, app, ref)
	must.Eq(t, "copy set aside", setAside, "three quarters")
	must.Eq(t, "copies set aside", cutShortCopies, 1)
	longest := expectedCachePath(t, app, ref) + subtitleTrackCutShortExt
	must.Eq(t, "copies converted", fmt.Sprint(base.CachedSubtitleCalls()), fmt.Sprint([]string{longest}))
	requireNoTemporaryFiles(t, filepath.Dir(expectedCachePath(t, app, ref)))
}

// keptMeanwhileFFmpeg keeps the copy set aside, as a read that ended at that
// moment and gave as many bytes would, when it is asked to convert it.
type keptMeanwhileFFmpeg struct {
	*fakeFFmpeg
}

func (f keptMeanwhileFFmpeg) ExtractCachedSubtitleAsWebVTT(ctx context.Context, cachePath string, sourceStartSec float64) ([]byte, error) {
	setAside := strings.HasSuffix(cachePath, subtitleTrackCutShortExt)
	if !setAside {
		return f.fakeFFmpeg.ExtractCachedSubtitleAsWebVTT(ctx, cachePath, sourceStartSec)
	}
	err := os.Rename(cachePath, strings.TrimSuffix(cachePath, subtitleTrackCutShortExt))
	if err != nil {
		return nil, err
	}
	return nil, os.ErrNotExist
}

// A copy is kept, and the one set aside removed, under the request that had
// just chosen the one set aside. The request converts the kept copy then: the
// media file, read again, could give fewer cues than either.
func TestSubtitleWebVTT_ConvertsTheCopyKeptWhileItTurnedToTheOneSetAside(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks, extractTrackDiagnostics: "File ended prematurely"}
	app.FFmpeg = keptMeanwhileFFmpeg{fake}
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	ref := testTrackRef(movieID, sourcePath)

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()

	must.Status(t, recorder, http.StatusOK)
	must.Eq(t, "body, the kept copy's conversion", recorder.Body.String(), "WEBVTT\n\nNOTE from the cached track\n")
	kept := expectedCachePath(t, app, ref)
	must.Eq(t, "copies converted", fmt.Sprint(fake.CachedSubtitleCalls()), fmt.Sprint([]string{kept}))
	must.Eq(t, "conversions of the media file", fake.SubtitleCallCount(), 0)
}

// replacedSourceFFmpeg holds the first conversion until a second one starts,
// and gives the two different cues.
type replacedSourceFFmpeg struct {
	*fakeFFmpeg
	calls         atomic.Int32
	firstStarted  chan struct{}
	secondStarted chan struct{}
	noSecond      atomic.Bool
}

func newReplacedSourceFFmpeg() *replacedSourceFFmpeg {
	return &replacedSourceFFmpeg{
		fakeFFmpeg:    &fakeFFmpeg{},
		firstStarted:  make(chan struct{}),
		secondStarted: make(chan struct{}),
	}
}

func (f *replacedSourceFFmpeg) ExtractSubtitleAsWebVTT(context.Context, string, int64) ([]byte, string, error) {
	first := f.calls.Add(1) == 1
	if !first {
		close(f.secondStarted)
		return []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nreplacement\n"), "", nil
	}
	close(f.firstStarted)
	select {
	case <-f.secondStarted:
	case <-time.After(5 * time.Second):
		f.noSecond.Store(true)
	}
	return []byte("WEBVTT\n\n00:01.000 --> 00:02.000\nreplaced\n"), "", nil
}

func (f *replacedSourceFFmpeg) waitForFirst(t *testing.T) {
	t.Helper()
	select {
	case <-f.firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the first read never started")
	}
}

// A request made after an unrelated file's invalidation has a WebVTT generation
// of its own and caches what it is handed, so it must not be handed the cues a
// read still running took from the file before a replacement.
func TestCopySubtitleTrack_DoesNotJoinTheReadOfASourceReplacedSince(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
	ref := resolvedNow(app, testTrackRef(movieID, sourcePath))
	ref.AsWebVTT = true
	fake := newReplacedSourceFFmpeg()
	app.FFmpeg = fake
	beforeReplacement := make(chan []byte, 1)
	go func() {
		vtt, _ := app.copySubtitleTrack(ref)
		beforeReplacement <- vtt.cues
	}()
	fake.waitForFirst(t)
	replaceSourceKeepingSizeAndTime(t, sourcePath)

	copied, err := app.copySubtitleTrack(ref)

	must.NoErr(t, err)
	got := copied.cues
	first := <-beforeReplacement
	if fake.noSecond.Load() {
		t.Fatal("no read of the replacement started while the read of the file before it ran")
	}
	if !strings.Contains(string(first), "replaced\n") {
		t.Fatalf("the read that began before the replacement returned %q", first)
	}
	if !strings.Contains(string(got), "replacement\n") {
		t.Fatalf("request after the replacement was answered with %q, want the replacement's cues", got)
	}
	kept, readErr := os.ReadFile(expectedCachePath(t, app, ref))
	must.NoErr(t, readErr, "read the kept WebVTT")
	if string(kept) != string(got) {
		t.Fatalf("kept WebVTT = %q, want the replacement's", kept)
	}
}

// The same for two requests in one WebVTT generation, which share an extraction
// only for the same version of the source.
func TestSubtitleWebVTT_ARequestAfterAReplacementDoesNotWaitOnTheReadBeforeIt(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
	fake := newReplacedSourceFFmpeg()
	app.FFmpeg = fake
	beforeReplacement := make(chan *httptest.ResponseRecorder, 1)
	go func() { beforeReplacement <- serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "") }()
	fake.waitForFirst(t)
	replaceSourceKeepingSizeAndTime(t, sourcePath)

	got := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")

	first := <-beforeReplacement
	app.Wait.Wait()
	if fake.noSecond.Load() {
		t.Fatal("no read of the replacement started while the read of the file before it ran")
	}
	if !strings.Contains(first.Body.String(), "replaced\n") {
		t.Fatalf("the request from before the replacement was answered with %q", first.Body.String())
	}
	if !strings.Contains(got.Body.String(), "replacement\n") {
		t.Fatalf("request after the replacement was answered with %q, want the replacement's cues", got.Body.String())
	}
}

// A library root may be relative, and then so is the path FFmpeg is given. It
// must lead where the stored path leads from the directory the process is in:
// $PWD may name that directory by a link, beside which "../" finds another file.
// And FFmpeg must not read a name such as file:title.mkv as a protocol and a path.
func TestCopySubtitleTrack_GivesFFmpegARelativeSourceItReadsAsThatFile(t *testing.T) {
	tests := []struct {
		name   string
		stored string
	}{
		{name: "above a working directory reached by a link", stored: "../movies/title.mkv"},
		{name: "a name that reads as a protocol", stored: "file:title.mkv"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
			app.FFmpeg = fake
			movieID, _ := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
			base, err := filepath.EvalSymlinks(t.TempDir())
			must.NoErr(t, err, "resolve the temporary directory")
			for _, dir := range []string{"real/server", "real/movies", "linked/movies"} {
				must.NoErr(t, os.MkdirAll(filepath.Join(base, dir), 0o755), "make "+dir)
			}
			workDir := filepath.Join(base, "linked/server")
			must.NoErr(t, os.Symlink(filepath.Join(base, "real/server"), workDir), "link the working directory")
			asked := filepath.Join(base, "real/server", tt.stored)
			must.NoErr(t, os.WriteFile(asked, []byte("media bytes"), 0o644), "write the source")
			beside := filepath.Join(base, "linked/movies/title.mkv")
			must.NoErr(t, os.WriteFile(beside, []byte("other bytes"), 0o644), "write the file beside the link")
			changeWorkingDirectory(t, workDir)
			// os.Getwd answers with $PWD when it names the working directory.
			t.Setenv("PWD", workDir)
			ref := resolvedNow(app, testTrackRef(movieID, tt.stored))

			_, err = app.copySubtitleTrack(ref)

			must.NoErr(t, err)
			calls := fake.ExtractTrackCalls()
			if len(calls) != 1 {
				t.Fatalf("extract calls = %+v, want one", calls)
			}
			given := calls[0].SourcePath
			readsAsAPath := filepath.IsAbs(given) || strings.HasPrefix(given, "."+string(filepath.Separator))
			if !readsAsAPath {
				t.Fatalf("FFmpeg was given %q, which it may read as a protocol", given)
			}
			givenInfo, err := os.Stat(given)
			must.NoErr(t, err, "stat the path FFmpeg was given")
			want, err := os.Stat(asked)
			must.NoErr(t, err, "stat the source")
			if !os.SameFile(givenInfo, want) {
				t.Fatalf("FFmpeg was given %s, which is not %s", given, asked)
			}
		})
	}
}

// A copy that resolved its source before the stored path was pointed at another
// file still looks up, and prunes, by the stored path, as every other caller
// does. By the file it resolved, it would remove the copy since made of the
// file the path leads to now.
func TestExtractSubtitleTrackToCache_LooksUpByTheStoredPath(t *testing.T) {
	app := setupTestApp(t)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	earlier := sourcePath + ".earlier"
	must.NoErr(t, os.Rename(sourcePath, earlier), "move the source behind a link")
	resolvedEarlier, err := os.Stat(earlier)
	must.NoErr(t, err, "stat the earlier target")
	current := sourcePath + ".current"
	must.NoErr(t, os.WriteFile(current, []byte("media bytes"), 0o644), "write the current target")
	must.NoErr(t, os.Symlink(current, sourcePath), "point the link at the current target")
	ref := resolvedNow(app, testTrackRef(movieID, sourcePath))
	currentCopy := expectedCachePath(t, app, ref)
	writeCachedTrack(t, currentCopy, time.Now())
	transcodeRoot := app.hlsTranscodeRoot()
	generation, admitted := app.admitSubtitleTrackRef(ref, transcodeRoot)
	if !admitted {
		t.Fatal("the track cache refused the ref")
	}

	_, err = app.extractSubtitleTrackToCache(ref, transcodeRoot, generation, earlier, resolvedEarlier)

	must.NoErr(t, err)
	if len(fake.ExtractTrackCalls()) != 0 {
		t.Fatalf("extract calls = %+v, want none: the path's file has a copy", fake.ExtractTrackCalls())
	}
	_, statErr := os.Stat(currentCopy)
	must.NoErr(t, statErr, "the copy of the file the path leads to now")
}

// linkedSourceFFmpeg converts to the bytes of the file at the path it is given,
// read between before and after.
type linkedSourceFFmpeg struct {
	*fakeFFmpeg
	before func()
	after  func()
}

func (f *linkedSourceFFmpeg) ExtractSubtitleAsWebVTT(_ context.Context, path string, _ int64) ([]byte, string, error) {
	f.before()
	read, err := os.ReadFile(path)
	f.after()
	return append([]byte("WEBVTT\n\n00:01.000 --> 00:02.000\n"), read...), "", err
}

// FFmpeg opens the path it is given. A link pointed at another file while it
// reads, and back before the copy is checked, must not leave that file's cues
// under the name of the file the request asked for.
func TestCopySubtitleTrack_ReadsTheFileItsPathLedToWhenTheCopyBegan(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
	asked := sourcePath + ".asked"
	other := sourcePath + ".other"
	must.NoErr(t, os.Rename(sourcePath, asked), "move the source behind a link")
	must.NoErr(t, os.WriteFile(other, []byte("other bytes"), 0o644), "write the other file")
	pointAt := func(target string) {
		_ = os.Remove(sourcePath)
		must.NoErr(t, os.Symlink(target, sourcePath), "point the link")
	}
	pointAt(asked)
	ref := resolvedNow(app, testTrackRef(movieID, sourcePath))
	ref.AsWebVTT = true
	app.FFmpeg = &linkedSourceFFmpeg{
		fakeFFmpeg: &fakeFFmpeg{},
		before:     func() { pointAt(other) },
		after:      func() { pointAt(asked) },
	}

	copied, err := app.copySubtitleTrack(ref)

	must.NoErr(t, err)
	vtt := copied.cues
	if !strings.HasSuffix(string(vtt), "media bytes") {
		t.Fatalf("converted %q, want the cues of the file the path led to", vtt)
	}
	kept, readErr := os.ReadFile(expectedCachePath(t, app, ref))
	must.NoErr(t, readErr, "read the kept WebVTT")
	if string(kept) != string(vtt) {
		t.Fatalf("kept WebVTT = %q, want %q", kept, vtt)
	}
}

// The direct read would run the same conversion on the same file.
func TestSubtitleWebVTT_AFailedConversionToKeepIsNotRunAgain(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &webVTTReadFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, err: errors.New("Invalid data found when processing input")}
	app.FFmpeg = fake
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
	kept := testTrackRef(movieID, sourcePath)
	kept.AsWebVTT = true
	keptPath := expectedCachePath(t, app, kept)

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()

	must.Status(t, recorder, http.StatusInternalServerError)
	if fake.SubtitleCallCount() != 1 {
		t.Fatalf("media file conversions = %d, want 1", fake.SubtitleCallCount())
	}
	requireNoFile(t, keptPath)
	requireNoTemporaryFiles(t, filepath.Dir(keptPath))
}

// A request makes no copy of a mov_text track, but a stream may have left
// one. The lookup must name it by the same plan as the stream: under
// another name it would miss the copy and remove it as stale.
func TestSubtitleWebVTT_ConvertsTheSubRipCopyAStreamLeft(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mp4", "mov_text")
	ref := testTrackRef(movieID, sourcePath)
	ref.ConvertToSubRip = true
	cachePath := expectedCachePath(t, app, ref)
	writeCachedTrack(t, cachePath, time.Now())

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()

	converted := fake.CachedSubtitleCalls()
	if recorder.Code != http.StatusOK || len(converted) != 1 || converted[0] != cachePath {
		t.Fatalf("status %d, copy conversions %v, want the stream's copy converted", recorder.Code, converted)
	}
	if len(fake.ExtractTrackCalls()) != 0 || fake.SubtitleCallCount() != 0 {
		t.Fatalf("copies %d, media file conversions %d, want neither", len(fake.ExtractTrackCalls()), fake.SubtitleCallCount())
	}
	_, err := os.Stat(cachePath)
	must.NoErr(t, err, "the stream's copy is gone")
}

// The copy has its own budget; a file that takes longer to read than the
// WebVTT budget is exactly the one that needs the copy.
func TestSubtitleWebVTT_CopyMayOutlastTheExtractionBudget(t *testing.T) {
	previous := subtitleExtractTimeout
	subtitleExtractTimeout = 250 * time.Millisecond
	t.Cleanup(func() { subtitleExtractTimeout = previous })
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		select {
		case <-time.After(2 * subtitleExtractTimeout):
		case <-ctx.Done():
			return ctx.Err()
		}
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, _ := insertSubtitleStreamMovie(t, app, "mkv", "subrip")

	recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
	app.Wait.Wait()

	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), cachedTrackVTT) || fake.SubtitleCallCount() != 0 {
		t.Fatalf("response = %d %q, media file conversions %d", recorder.Code, recorder.Body.String(), fake.SubtitleCallCount())
	}
}

// A browser gives up on a track that takes minutes; the request it sends next
// must find the same read still going, not start the file again.
func TestSubtitleWebVTT_ARetryJoinsTheCopyItsFirstRequestStarted(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	release, open := releaseCopiesAtCleanup(t)
	started := make(chan struct{}, 2)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- struct{}{}
		<-release
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, _ := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	router := authenticatedRouter(t, app, viewer.ID)
	path := fmt.Sprintf("/api/movies/%d/subtitles/0/web.vtt", movieID)

	ctx, cancel := context.WithCancel(context.Background())
	firstServed := make(chan struct{})
	go func() {
		router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx))
		close(firstServed)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the copy never started")
	}
	cancel()
	select {
	case <-firstServed:
	case <-time.After(5 * time.Second):
		t.Fatal("the canceled request kept waiting on the copy")
	}

	retry := httptest.NewRecorder()
	retryServed := make(chan struct{})
	go func() {
		router.ServeHTTP(retry, httptest.NewRequest(http.MethodGet, path, nil))
		close(retryServed)
	}()
	select {
	case <-started:
		t.Fatal("the retry read the media file again")
	case <-retryServed:
		t.Fatalf("the retry was answered before the copy finished: %d %q", retry.Code, retry.Body.String())
	case <-time.After(100 * time.Millisecond):
	}
	open()
	select {
	case <-retryServed:
	case <-time.After(5 * time.Second):
		t.Fatal("the retry was never answered")
	}
	app.Wait.Wait()

	if retry.Code != http.StatusOK || !strings.Contains(retry.Body.String(), cachedTrackVTT) {
		t.Fatalf("retry = %d %q", retry.Code, retry.Body.String())
	}
	if len(fake.ExtractTrackCalls()) != 1 || fake.SubtitleCallCount() != 0 {
		t.Fatalf("copies %d, media file conversions %d, want one shared copy", len(fake.ExtractTrackCalls()), fake.SubtitleCallCount())
	}
}

// Someone is waiting for these cues, so the copy takes no slot; a copy of the
// same track queued for a stream then finds it made.
func TestSubtitleWebVTT_CopiesWithoutWaitingForACopySlot(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &fakeFFmpeg{extractTrackFunc: copyingTracks}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	app.SubtitleTrackExtractSlot <- struct{}{}
	app.SubtitleTrackSmallExtractSlot <- struct{}{}
	freeSlots := sync.OnceFunc(func() {
		<-app.SubtitleTrackExtractSlot
		<-app.SubtitleTrackSmallExtractSlot
	})
	t.Cleanup(freeSlots)
	startCopy(app, ref)

	served := make(chan *httptest.ResponseRecorder, 1)
	go func() { served <- serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "") }()
	var recorder *httptest.ResponseRecorder
	select {
	case recorder = <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("the request waited for a copy slot")
	}

	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), cachedTrackVTT) {
		t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
	}
	freeSlots()
	app.Wait.Wait()
	if len(fake.ExtractTrackCalls()) != 1 || fake.SubtitleCallCount() != 0 {
		t.Fatalf("copies %d, media file conversions %d, want the one copy the request made",
			len(fake.ExtractTrackCalls()), fake.SubtitleCallCount())
	}
}

func TestSubtitleWebVTT_JoinsACopyAlreadyBeingMadeForAStream(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	release, open := releaseCopiesAtCleanup(t)
	started := make(chan struct{}, 2)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- struct{}{}
		<-release
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	cachePath := expectedCachePath(t, app, ref)
	startCopy(app, ref)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream's copy never started")
	}

	served := make(chan *httptest.ResponseRecorder, 1)
	go func() { served <- serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "") }()
	select {
	case <-started:
		t.Fatal("the request read the media file beside the copy being made")
	case recorder := <-served:
		t.Fatalf("the request was answered before the copy finished: %d %q", recorder.Code, recorder.Body.String())
	case <-time.After(100 * time.Millisecond):
	}
	open()
	recorder := awaitSubtitleResponse(t, served)
	app.Wait.Wait()

	converted := fake.CachedSubtitleCalls()
	if recorder.Code != http.StatusOK || len(converted) != 1 || converted[0] != cachePath {
		t.Fatalf("status %d, copy conversions %v, want the published copy converted", recorder.Code, converted)
	}
	if len(fake.ExtractTrackCalls()) != 1 || fake.SubtitleCallCount() != 0 {
		t.Fatalf("copies %d, media file conversions %d", len(fake.ExtractTrackCalls()), fake.SubtitleCallCount())
	}
}

// A scan commits many files while people watch. Another file's invalidation
// starts a new WebVTT generation, but it must neither repeat the read of this
// file nor cost the copy its place in the cache.
func TestSubtitleWebVTT_AnotherFilesInvalidationNeitherRepeatsNorRefusesTheCopy(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	release, open := releaseCopiesAtCleanup(t)
	started := make(chan struct{}, 2)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- struct{}{}
		<-release
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	serve := func() <-chan *httptest.ResponseRecorder {
		served := make(chan *httptest.ResponseRecorder, 1)
		go func() { served <- serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "") }()
		return served
	}

	before := serve()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the copy never started")
	}
	app.invalidateCommittedMovie(movieID + 100)
	after := serve()
	select {
	case <-started:
		t.Fatal("the request made after another file's invalidation read the media file again")
	case recorder := <-after:
		t.Fatalf("the request was answered before the copy finished: %d %q", recorder.Code, recorder.Body.String())
	case <-time.After(100 * time.Millisecond):
	}
	open()
	for _, served := range []<-chan *httptest.ResponseRecorder{before, after} {
		recorder := awaitSubtitleResponse(t, served)
		if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), cachedTrackVTT) {
			t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
		}
	}
	app.Wait.Wait()

	if len(fake.ExtractTrackCalls()) != 1 || fake.SubtitleCallCount() != 0 {
		t.Fatalf("copies %d, media file conversions %d, want one read of the media file",
			len(fake.ExtractTrackCalls()), fake.SubtitleCallCount())
	}
	content, err := os.ReadFile(cachePath)
	if err != nil || string(content) != "copied track" {
		t.Fatalf("published copy = %q, %v", content, err)
	}
	requireNoTemporaryFiles(t, filepath.Dir(cachePath))
}

// A copy begun before the file's own invalidation may have read the file the
// scanner has since replaced, and one begun before the cache moved writes
// where no caller looks: both are refused, so joining either would only wait
// for a copy that cannot be used.
func TestCopySubtitleTrack_DoesNotJoinACopyThatWillBeRefused(t *testing.T) {
	tests := []struct {
		name   string
		refuse func(t *testing.T, app *Application, ref subtitleTrackRef)
	}{
		{
			name: "the file was invalidated",
			refuse: func(t *testing.T, app *Application, ref subtitleTrackRef) {
				app.invalidateSubtitleTrackCache(ref.Kind, ref.FileID)
				app.Wait.Wait()
			},
		},
		{
			name: "the transcode directory moved",
			refuse: func(t *testing.T, app *Application, ref subtitleTrackRef) {
				moved := *app.CurrentSettings()
				moved.TranscodeDir = filepath.Join(t.TempDir(), "moved")
				app.SetSettings(&moved)
			},
		},
	}
	entries := []struct {
		name     string
		makeCopy func(*Application, subtitleTrackRef)
	}{
		{name: "a request's copy", makeCopy: func(app *Application, ref subtitleTrackRef) { _, _ = app.copySubtitleTrack(ref) }},
		// The second takes the slot the first, a small source, left free.
		{name: "a scheduled copy", makeCopy: (*Application).cacheSubtitleTrack},
	}
	for _, tt := range tests {
		for _, entry := range entries {
			t.Run(tt.name+"/"+entry.name, func(t *testing.T) {
				// The removal would race the second copy for its directory.
				previous := removeSubtitleTrackCacheDir
				removeSubtitleTrackCacheDir = func(string) error { return nil }
				t.Cleanup(func() { removeSubtitleTrackCacheDir = previous })
				app := setupTestApp(t)
				release, open := releaseCopiesAtCleanup(t)
				started := make(chan struct{}, 2)
				fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
					started <- struct{}{}
					<-release
					return copyingTracks(ctx, params)
				}}
				app.FFmpeg = fake
				movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
				ref := testTrackRef(movieID, sourcePath)
				waitStart := func(label string) {
					t.Helper()
					select {
					case <-started:
					case <-time.After(5 * time.Second):
						t.Fatalf("%s never started", label)
					}
				}

				var copies sync.WaitGroup
				copies.Go(func() { entry.makeCopy(app, ref) })
				waitStart("the first copy")
				tt.refuse(t, app, ref)
				afterwards := resolvedNow(app, ref)
				copies.Go(func() { entry.makeCopy(app, afterwards) })
				waitStart("a copy of its own for the caller that came afterwards")
				open()
				copies.Wait()

				if len(fake.ExtractTrackCalls()) != 2 {
					t.Fatalf("copies = %d, want two", len(fake.ExtractTrackCalls()))
				}
				cachePath := expectedCachePath(t, app, afterwards)
				content, err := os.ReadFile(cachePath)
				if err != nil || string(content) != "copied track" {
					t.Fatalf("the newer copy was not published: %q, %v", content, err)
				}
				requireNoTemporaryFiles(t, filepath.Dir(cachePath))
			})
		}
	}
}

// A request that resolved the file before a rescan can still hold the path it
// had then, which another file may since have taken; a request for the path
// the file has now must not wait on that read.
func TestCopySubtitleTrack_SharesOnlyAReadOfTheSamePathAndPlan(t *testing.T) {
	tests := []struct {
		name   string
		differ func(t *testing.T, ref *subtitleTrackRef)
	}{
		{
			name: "another path",
			differ: func(t *testing.T, ref *subtitleTrackRef) {
				dir, err := filepath.EvalSymlinks(t.TempDir())
				must.NoErr(t, err, "resolve the temporary directory")
				ref.SourcePath = filepath.Join(dir, "moved source.mkv")
				err = os.WriteFile(ref.SourcePath, []byte("media bytes"), 0o644)
				must.NoErr(t, err, "write the moved source")
			},
		},
		{
			name:   "another plan",
			differ: func(t *testing.T, ref *subtitleTrackRef) { ref.ConvertToSubRip = true },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			release, open := releaseCopiesAtCleanup(t)
			started := make(chan ffmpeg.SubtitleExtractParams, 2)
			app.FFmpeg = &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
				started <- params
				<-release
				return copyingTracks(ctx, params)
			}}
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
			earlier := testTrackRef(movieID, sourcePath)
			current := earlier
			tt.differ(t, &current)
			waitStart := func(want subtitleTrackRef) {
				t.Helper()
				select {
				case params := <-started:
					if params.SourcePath != want.SourcePath || params.ConvertToSubRip != want.ConvertToSubRip {
						t.Fatalf("copy read %+v, want the read of %+v", params, want)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("no copy of its own started for %+v", want)
				}
			}

			app.Wait.Go(func() { app.copySubtitleTrack(earlier) })
			waitStart(earlier)
			app.Wait.Go(func() { app.copySubtitleTrack(current) })
			waitStart(current)
			open()
		})
	}
}

// Requests for the same cues share one extraction, and the first one's copy
// goes to the directory the cache had then: a request made after the move
// that joined it would wait for a copy that is refused and then for a read of
// the media file, and the new directory would be left without a copy.
func TestSubtitleWebVTT_ARequestAfterTheTranscodeDirectoryMovedMakesItsOwnCopy(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	release, open := releaseCopiesAtCleanup(t)
	started := make(chan ffmpeg.SubtitleExtractParams, 2)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- params
		<-release
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	serve := func() <-chan *httptest.ResponseRecorder {
		served := make(chan *httptest.ResponseRecorder, 1)
		go func() { served <- serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "") }()
		return served
	}
	waitStart := func(label string, root string) {
		t.Helper()
		select {
		case params := <-started:
			if !strings.HasPrefix(params.OutputPath, subtitleTrackCacheRoot(root)) {
				t.Fatalf("%s writes %s, want it under %s", label, params.OutputPath, root)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s never started", label)
		}
	}

	oldRoot := app.hlsTranscodeRoot()
	before := serve()
	waitStart("the first request's copy", oldRoot)
	moved := *app.CurrentSettings()
	moved.TranscodeDir = filepath.Join(t.TempDir(), "moved")
	app.SetSettings(&moved)
	app.removeSubtitleTrackCacheRoot(oldRoot)
	after := serve()
	waitStart("a copy of its own for the request made after the move", moved.TranscodeDir)
	open()
	must.Status(t, awaitSubtitleResponse(t, before), http.StatusOK)
	recorder := awaitSubtitleResponse(t, after)
	app.Wait.Wait()

	if recorder.Code != http.StatusOK || !strings.Contains(recorder.Body.String(), cachedTrackVTT) {
		t.Fatalf("response after the move = %d %q", recorder.Code, recorder.Body.String())
	}
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
	content, err := os.ReadFile(cachePath)
	if err != nil || string(content) != "copied track" {
		t.Fatalf("copy in the new directory = %q, %v", content, err)
	}
	requireNoTemporaryFiles(t, filepath.Dir(cachePath))
	requireNoFile(t, subtitleTrackCacheRoot(oldRoot))
}

// The direct read leaves no copy and has the shorter budget. A request made
// once the removal is over can copy the track, so it must not wait on the read
// of one refused during it.
func TestSubtitleWebVTT_ARequestTheCacheAdmitsDoesNotJoinARefusedOnesDirectRead(t *testing.T) {
	// Set before the app, so the hook is restored after its removals are waited for.
	removing := make(chan struct{})
	removed := make(chan struct{})
	previous := removeSubtitleTrackCacheDir
	removeSubtitleTrackCacheDir = func(dir string) error {
		close(removing)
		<-removed
		return os.RemoveAll(dir)
	}
	t.Cleanup(func() { removeSubtitleTrackCacheDir = previous })
	app := setupTestApp(t)
	t.Cleanup(sync.OnceFunc(func() { close(removed) }))
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	fake := &blockingSubtitleFFmpeg{
		fakeFFmpeg: &fakeFFmpeg{extractTrackFunc: copyingTracks},
		started:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	t.Cleanup(sync.OnceFunc(func() { close(fake.release) }))
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	ref := testTrackRef(movieID, sourcePath)
	serve := func() <-chan *httptest.ResponseRecorder {
		served := make(chan *httptest.ResponseRecorder, 1)
		go func() { served <- serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "") }()
		return served
	}
	await := func(label string, reached <-chan struct{}) {
		t.Helper()
		select {
		case <-reached:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s never started", label)
		}
	}

	app.invalidateCommittedMovie(movieID)
	await("the removal of the file's copies", removing)
	refused := serve()
	await("the refused request's read of the media file", fake.started)
	removed <- struct{}{}
	// The removal runs in app.Wait, which the blocked read holds as well.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, admitted := app.admitSubtitleTrackRef(resolvedNow(app, ref), app.hlsTranscodeRoot())
		if admitted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the invalidation never finished removing the file's copies")
		}
		time.Sleep(time.Millisecond)
	}
	admitted := awaitSubtitleResponse(t, serve())

	if admitted.Code != http.StatusOK || !strings.Contains(admitted.Body.String(), cachedTrackVTT) {
		t.Fatalf("response of the admitted request = %d %q, want the cues of its own copy", admitted.Code, admitted.Body.String())
	}
	cachePath := expectedCachePath(t, app, ref)
	content, err := os.ReadFile(cachePath)
	if err != nil || string(content) != "copied track" {
		t.Fatalf("copy of the admitted request = %q, %v", content, err)
	}
	if len(fake.ExtractTrackCalls()) != 1 {
		t.Fatalf("copies = %d, want the one the admitted request made", len(fake.ExtractTrackCalls()))
	}
	fake.release <- struct{}{}
	must.Status(t, awaitSubtitleResponse(t, refused), http.StatusOK)
}

// The request's copy is refused once the file is rescanned, and it then
// looks for one again. Its plan is the replaced file's: looking under that
// name would remove, as stale, the copy a stream made with the plan the file
// has now.
func TestSubtitleWebVTT_ARequestFromBeforeARescanKeepsTheCopyMadeAfterIt(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	release, open := releaseCopiesAtCleanup(t)
	started := make(chan struct{}, 1)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		started <- struct{}{}
		<-release
		return copyingTracks(ctx, params)
	}}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")

	served := make(chan *httptest.ResponseRecorder, 1)
	go func() { served <- serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "") }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the copy never started")
	}
	app.invalidateCommittedMovie(movieID)
	current := resolvedNow(app, testTrackRef(movieID, sourcePath))
	current.ConvertToSubRip = true
	// The removal runs in app.Wait, which the blocked copy holds as well.
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, removed := app.admitSubtitleTrackRef(current, app.hlsTranscodeRoot())
		if removed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the invalidation never finished removing the file's copies")
		}
		time.Sleep(time.Millisecond)
	}
	cachePath := expectedCachePath(t, app, current)
	writeCachedTrack(t, cachePath, time.Now())
	open()
	recorder := awaitSubtitleResponse(t, served)
	app.Wait.Wait()

	must.Status(t, recorder, http.StatusOK)
	if fake.SubtitleCallCount() != 1 {
		t.Fatalf("media file conversions = %d, want the request answered from the media file", fake.SubtitleCallCount())
	}
	if app.cachedSubtitleTrack(current) != cachePath {
		t.Fatal("the request from before the rescan removed the copy made after it")
	}
	requireNoTemporaryFiles(t, filepath.Dir(cachePath))
}

// Shutdown stops the copy; the request must not answer it by starting a read
// of the whole media file.
func TestSubtitleWebVTT_ShutdownDuringItsCopyStartsNoOtherRead(t *testing.T) {
	app := setupTestApp(t)
	viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
	started := make(chan struct{}, 1)
	fake := &fakeFFmpeg{extractTrackFunc: func(ctx context.Context, params ffmpeg.SubtitleExtractParams) error {
		_ = os.WriteFile(params.OutputPath, []byte("half a track"), 0o644)
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}}
	app.FFmpeg = fake
	app.Ffprobe = startTimeProbe{startTime: "0.000000"}
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "subrip")
	cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))

	served := make(chan *httptest.ResponseRecorder, 1)
	go func() { served <- serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "") }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the copy never started")
	}
	app.HLS.beginShutdown()
	var recorder *httptest.ResponseRecorder
	select {
	case recorder = <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not end the request")
	}
	app.Wait.Wait()

	must.Status(t, recorder, http.StatusInternalServerError)
	if fake.SubtitleCallCount() != 0 || len(fake.CachedSubtitleCalls()) != 0 {
		t.Fatalf("media file conversions %d, copy conversions %d, want neither after shutdown began",
			fake.SubtitleCallCount(), len(fake.CachedSubtitleCalls()))
	}
	requireNoFile(t, cachePath)
	requireNoTemporaryFiles(t, filepath.Dir(cachePath))
}

// A read to keep that shutdown stopped ends as the shutdown, not as a
// conversion that failed.
func TestConvertSubtitleToWebVTT_ShutdownDuringTheReadToKeepIsTheShutdown(t *testing.T) {
	app := setupTestApp(t)
	movieID, sourcePath := insertSubtitleStreamMovie(t, app, "mkv", "webvtt")
	ref := resolvedNow(app, testTrackRef(movieID, sourcePath))
	ref.AsWebVTT = true
	fake := &blockingSubtitleFFmpeg{fakeFFmpeg: &fakeFFmpeg{}, started: make(chan struct{}), release: make(chan struct{})}
	app.FFmpeg = fake
	failed := make(chan error, 1)
	go func() {
		_, _, err := app.convertSubtitleToWebVTT(ref, true)
		failed <- err
	}()
	select {
	case <-fake.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the read never started")
	}

	app.HLS.beginShutdown()
	close(fake.release)

	err := <-failed
	if !errors.Is(err, errHLSShuttingDown) {
		t.Fatalf("error = %v, want errHLSShuttingDown", err)
	}
	if !fake.canceled.Load() || fake.SubtitleCallCount() != 0 {
		t.Fatalf("read canceled = %v, other reads = %d, want the one read canceled and none after it",
			fake.canceled.Load(), fake.SubtitleCallCount())
	}
}

func TestSubtitleWebVTT_ReadsTheMediaFileWhenNoCopyCanBeConverted(t *testing.T) {
	tests := []struct {
		name            string
		codec           string
		container       string
		fake            *fakeFFmpeg
		prepare         func(t *testing.T, app *Application)
		wantCopies      int
		wantConversions int
		wantPublished   bool
	}{
		{
			name:  "no transcode directory",
			codec: "subrip",
			fake:  &fakeFFmpeg{extractTrackFunc: copyingTracks},
			prepare: func(t *testing.T, app *Application) {
				settings := *app.CurrentSettings()
				settings.TranscodeDir = ""
				app.SetSettings(&settings)
				app.Config.TranscodeDir = ""
			},
		},
		{
			name:  "track with no stored codec, so no Matroska plan",
			codec: "",
			fake:  &fakeFFmpeg{extractTrackFunc: copyingTracks},
		},
		{
			// For mov_text the SubRip in between drops text the direct read keeps.
			name:      "codec the copy converts to SubRip",
			codec:     "mov_text",
			container: "mp4",
			fake:      &fakeFFmpeg{extractTrackFunc: copyingTracks},
		},
		{
			// Read through the container's index, so nothing is kept.
			name:      "WebVTT outside Matroska",
			codec:     "webvtt",
			container: "mp4",
			fake:      &fakeFFmpeg{extractTrackFunc: copyingTracks},
		},
		{
			name:  "copy failed",
			codec: "subrip",
			fake: &fakeFFmpeg{extractTrackFunc: func(context.Context, ffmpeg.SubtitleExtractParams) error {
				return errors.New("read error")
			}},
			wantCopies: 1,
		},
		{
			name:  "copy reached the size cap",
			codec: "subrip",
			fake:  &fakeFFmpeg{extractTrackFunc: copyingTracks},
			prepare: func(t *testing.T, app *Application) {
				previous := subtitleTrackCacheMaxBytes
				subtitleTrackCacheMaxBytes = int64(len("copied track"))
				t.Cleanup(func() { subtitleTrackCacheMaxBytes = previous })
			},
			wantCopies: 1,
		},
		{
			// Kept all the same: a stream may still be able to use it.
			name:            "the copy would not convert",
			codec:           "subrip",
			fake:            &fakeFFmpeg{extractTrackFunc: copyingTracks, cachedSubtitleErr: errors.New("Invalid data found when processing input")},
			wantCopies:      1,
			wantConversions: 1,
			wantPublished:   true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := setupTestApp(t)
			viewer := createTestUser(t, app, "Viewer", "viewer@example.com", false)
			app.FFmpeg = tt.fake
			app.Ffprobe = startTimeProbe{startTime: "0.000000"}
			container := tt.container
			if container == "" {
				container = "mkv"
			}
			movieID, sourcePath := insertSubtitleStreamMovie(t, app, container, tt.codec)
			cachePath := expectedCachePath(t, app, testTrackRef(movieID, sourcePath))
			if tt.prepare != nil {
				tt.prepare(t, app)
			}

			recorder := serveSubtitleWebVTTWithQuery(t, app, viewer.ID, movieID, "0", "")
			app.Wait.Wait()

			if recorder.Code != http.StatusOK || recorder.Body.String() != "WEBVTT\n" || tt.fake.SubtitleCallCount() != 1 {
				t.Fatalf("response = %d %q, media file conversions %d",
					recorder.Code, recorder.Body.String(), tt.fake.SubtitleCallCount())
			}
			copies, conversions := len(tt.fake.ExtractTrackCalls()), len(tt.fake.CachedSubtitleCalls())
			if copies != tt.wantCopies || conversions != tt.wantConversions {
				t.Fatalf("copies %d, copy conversions %d, want %d and %d", copies, conversions, tt.wantCopies, tt.wantConversions)
			}
			_, err := os.Stat(cachePath)
			published := err == nil
			if published != tt.wantPublished {
				t.Fatalf("copy published = %v (stat error %v), want %v", published, err, tt.wantPublished)
			}
			// None of these tracks keeps its WebVTT: the media file's conversion
			// is not a whole-file read for them, or a Matroska copy stands in.
			kept, globErr := filepath.Glob(filepath.Join(filepath.Dir(cachePath), "*"+subtitleTrackWebVTTExt))
			must.NoErr(t, globErr)
			if len(kept) != 0 {
				t.Fatalf("WebVTT kept in the track cache: %v", kept)
			}
			requireNoTemporaryFiles(t, filepath.Dir(cachePath))
		})
	}
}
