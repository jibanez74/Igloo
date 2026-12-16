package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"igloo/cmd/internal/ffmpeg"
)

// Keeps a single-track Matroska copy of each streamed subtitle track (a seek
// reloads the stream from its start). Named by stream index, source size and
// mtime, so a changed source simply misses, and by the codec plan, so a copy a
// request made with the plan of the file's rows before a rescan is not served.
const (
	subtitleTrackCacheDirName       = "igloo-subtitle-cache"
	subtitleTrackCacheRetention     = 30 * 24 * time.Hour
	subtitleTrackCacheSweepInterval = 24 * time.Hour
	subtitleTrackExtractTimeout     = 3 * time.Hour
	subtitleTrackCacheExt           = ".mkv"
	subtitleTrackSubRipSuffix       = "-srt"
	subtitleTrackTempExt            = ".tmp"
)

// Far above any real track; keeps a copy from eating the transcode directory's
// free space for HLS.
var subtitleTrackCacheMaxBytes int64 = 512 << 20

var removeSubtitleTrackCacheDir = os.RemoveAll

// A TV opens and drops a stream on every start at a position; copying a track
// only glanced at wastes a full file read.
var subtitleTrackCacheGate = 30 * time.Second

// Copies run one at a time to keep network-share reads sequential, but a 50 GB
// remux then held up every other track; sources under this size use a second slot.
var subtitleTrackSmallSourceBytes int64 = 8 << 30

type subtitleTrackRef struct {
	Kind            mediaKind
	FileID          int64
	StreamIndex     int64
	SourcePath      string
	ConvertToSubRip bool
}

func (ref subtitleTrackRef) String() string {
	return fmt.Sprintf("%s:%d:%d", ref.Kind, ref.FileID, ref.StreamIndex)
}

func subtitleTrackCacheRoot(transcodeRoot string) string {
	return filepath.Join(transcodeRoot, subtitleTrackCacheDirName)
}

func subtitleTrackCacheDir(transcodeRoot string, kind mediaKind, fileID int64) string {
	return filepath.Join(subtitleTrackCacheRoot(transcodeRoot), string(kind), fmt.Sprint(fileID))
}

func subtitleTrackCachePath(transcodeRoot string, ref subtitleTrackRef, info fs.FileInfo) string {
	plan := ""
	if ref.ConvertToSubRip {
		plan = subtitleTrackSubRipSuffix
	}
	name := fmt.Sprintf("%d-%d-%d%s%s", ref.StreamIndex, info.Size(), info.ModTime().UnixNano(), plan, subtitleTrackCacheExt)
	return filepath.Join(subtitleTrackCacheDir(transcodeRoot, ref.Kind, ref.FileID), name)
}

func (app *Application) cachedSubtitleTrack(ref subtitleTrackRef) string {
	transcodeRoot := app.hlsTranscodeRoot()
	if strings.TrimSpace(transcodeRoot) == "" {
		return ""
	}
	info, err := os.Stat(ref.SourcePath)
	if err != nil {
		return ""
	}
	cachePath := subtitleTrackCachePath(transcodeRoot, ref, info)
	if app.subtitleTrackCacheDirRemoving(filepath.Dir(cachePath)) {
		return ""
	}
	removeStaleSubtitleTrackCopies(filepath.Dir(cachePath), ref.StreamIndex, filepath.Base(cachePath))

	cached, err := os.Stat(cachePath)
	if err != nil {
		return ""
	}
	if cached.Size() == 0 || !cached.Mode().IsRegular() {
		return ""
	}
	now := time.Now()
	err = os.Chtimes(cachePath, now, now)
	if err != nil {
		app.Logger.Warn("could not mark cached subtitle track used", "track", ref.String(), "error", err)
	}
	return cachePath
}

func removeStaleSubtitleTrackCopies(dir string, streamIndex int64, keep string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	prefix := fmt.Sprintf("%d-", streamIndex)
	for _, entry := range entries {
		name := entry.Name()
		isCopyOfStream := strings.HasPrefix(name, prefix) && strings.HasSuffix(name, subtitleTrackCacheExt)
		if isCopyOfStream && name != keep {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// Must be called from the request goroutine so app.Wait counts the waiter before
// shutdown waits.
func (app *Application) scheduleSubtitleTrackCache(streamCtx context.Context, ref subtitleTrackRef) {
	if app.HLS.shuttingDown() {
		return
	}
	app.Wait.Go(func() {
		timer := time.NewTimer(subtitleTrackCacheGate)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-streamCtx.Done():
			return
		}
		app.cacheSubtitleTrack(ref)
	})
}

func (app *Application) cacheSubtitleTrack(ref subtitleTrackRef) {
	_, _, _ = app.SubtitleTrackCacheGroup.Do(ref.String(), func() (any, error) {
		release, ok := app.acquireSubtitleTrackExtractSlot(ref)
		if !ok {
			return nil, nil
		}
		defer release()

		app.copySubtitleTrack(ref)
		return nil, nil
	})
}

// A WebVTT request copies here without the gate or a slot, since a viewer is
// waiting for its cues; a scheduled copy of the same track joins that read. The
// key holds the path and plan a request resolved, so one that read the file's
// rows before a rescan shares nothing, and the directory's generation, so no
// caller waits on a copy an invalidation or a moved cache already refused.
func (app *Application) copySubtitleTrack(ref subtitleTrackRef) {
	transcodeRoot := app.hlsTranscodeRoot()
	if strings.TrimSpace(transcodeRoot) == "" {
		return
	}
	dir := subtitleTrackCacheDir(transcodeRoot, ref.Kind, ref.FileID)
	generation := app.subtitleTrackCacheGeneration(dir)
	key := fmt.Sprintf("%s:%d:%t:g%d:%s", dir, ref.StreamIndex, ref.ConvertToSubRip, generation, ref.SourcePath)
	_, _, _ = app.SubtitleTrackCopyGroup.Do(key, func() (any, error) {
		app.extractSubtitleTrackToCache(ref, transcodeRoot, generation)
		return nil, nil
	})
}

// Large sources take only the main slot; smaller ones take whichever frees first.
func (app *Application) acquireSubtitleTrackExtractSlot(ref subtitleTrackRef) (func(), bool) {
	main := app.SubtitleTrackExtractSlot
	small := app.SubtitleTrackSmallExtractSlot
	releaseMain := func() { <-main }
	releaseSmall := func() { <-small }

	info, err := os.Stat(ref.SourcePath)
	if err != nil || info.Size() >= subtitleTrackSmallSourceBytes {
		select {
		case main <- struct{}{}:
			return releaseMain, true
		case <-app.HLS.shutdownContext().Done():
			return nil, false
		}
	}

	select {
	case small <- struct{}{}:
		return releaseSmall, true
	default:
	}
	select {
	case small <- struct{}{}:
		return releaseSmall, true
	case main <- struct{}{}:
		return releaseMain, true
	case <-app.HLS.shutdownContext().Done():
		return nil, false
	}
}

// generation is the one the caller keyed the copy on, read before anything here.
func (app *Application) extractSubtitleTrackToCache(ref subtitleTrackRef, transcodeRoot string, generation uint64) {
	cached := app.cachedSubtitleTrack(ref)
	if cached != "" {
		return
	}
	dir := subtitleTrackCacheDir(transcodeRoot, ref.Kind, ref.FileID)
	before, err := os.Stat(ref.SourcePath)
	if err != nil {
		return
	}
	freeBytes, err := freeDiskBytes(transcodeRoot)
	lowOnSpace := err == nil && freeBytes < hlsMinFreeTranscodeBytes
	if lowOnSpace {
		app.Logger.Warn("not caching subtitle track: transcode directory is nearly full",
			"track", ref.String(), "free_bytes", freeBytes)
		return
	}

	cachePath := subtitleTrackCachePath(transcodeRoot, ref, before)
	err = os.MkdirAll(filepath.Dir(cachePath), 0o755)
	if err != nil {
		app.Logger.Warn("could not create subtitle track cache directory", "track", ref.String(), "error", err)
		return
	}
	temp, err := os.CreateTemp(filepath.Dir(cachePath), fmt.Sprintf("%d-*%s", ref.StreamIndex, subtitleTrackTempExt))
	if err != nil {
		app.Logger.Warn("could not create subtitle track cache file", "track", ref.String(), "error", err)
		return
	}
	tempPath := temp.Name()
	_ = temp.Close()
	defer func() { _ = os.Remove(tempPath) }()

	ctx, cancel := context.WithTimeout(app.HLS.shutdownContext(), subtitleTrackExtractTimeout)
	defer cancel()
	startedAt := time.Now()
	err = app.FFmpeg.ExtractSubtitleMatroska(ctx, ffmpeg.SubtitleExtractParams{
		SourcePath:      ref.SourcePath,
		StreamIndex:     ref.StreamIndex,
		ConvertToSubRip: ref.ConvertToSubRip,
		OutputPath:      tempPath,
		MaxBytes:        subtitleTrackCacheMaxBytes,
	})
	if err != nil {
		shuttingDown := app.HLS.shuttingDown()
		if !shuttingDown {
			app.Logger.Warn("subtitle track cache extraction failed", "track", ref.String(), "error", err)
		}
		return
	}
	copied, err := os.Stat(tempPath)
	if err != nil {
		return
	}
	if copied.Size() >= subtitleTrackCacheMaxBytes {
		app.Logger.Warn("not caching subtitle track: it is larger than the cache allows",
			"track", ref.String(), "max_bytes", subtitleTrackCacheMaxBytes)
		return
	}

	// A source rewritten meanwhile, or a moved transcode directory, leaves an
	// unreachable copy.
	after, err := os.Stat(ref.SourcePath)
	sourceUnchanged := err == nil && after.Size() == before.Size() && after.ModTime().Equal(before.ModTime())
	rootUnchanged := app.hlsTranscodeRoot() == transcodeRoot
	if !sourceUnchanged || !rootUnchanged {
		return
	}
	// Only the scanner tells apart a source replaced with the same size and mtime,
	// and its invalidation may have removed this directory. Holding the lock across
	// the rename makes an invalidation either stop it or remove what it published.
	app.SubtitleTrackCacheMu.Lock()
	invalidated := app.SubtitleTrackCacheGeneration+app.SubtitleTrackCacheInvalidations[dir] != generation
	if !invalidated {
		err = os.Rename(tempPath, cachePath)
	}
	app.SubtitleTrackCacheMu.Unlock()
	if invalidated {
		return
	}
	if err != nil {
		app.Logger.Warn("could not publish cached subtitle track", "track", ref.String(), "error", err)
		return
	}

	size := int64(0)
	published, statErr := os.Stat(cachePath)
	if statErr == nil {
		size = published.Size()
	}
	app.Logger.Info("subtitle track cached",
		"track", ref.String(),
		"bytes", size,
		"duration_ms", time.Since(startedAt).Milliseconds(),
	)
}

// Changes when the file's copies are invalidated or the whole cache is. Another
// file's invalidation leaves it alone: a scan commits many, and each would
// otherwise cost every copy in progress its read of a whole media file.
func (app *Application) subtitleTrackCacheGeneration(dir string) uint64 {
	app.SubtitleTrackCacheMu.Lock()
	defer app.SubtitleTrackCacheMu.Unlock()
	return app.SubtitleTrackCacheGeneration + app.SubtitleTrackCacheInvalidations[dir]
}

// Stops every copy being made from being published; call it before scheduling
// the removal it announces.
func (app *Application) advanceSubtitleTrackCacheGeneration() {
	app.SubtitleTrackCacheMu.Lock()
	defer app.SubtitleTrackCacheMu.Unlock()
	app.SubtitleTrackCacheGeneration++
}

func (app *Application) subtitleTrackCacheDirRemoving(dir string) bool {
	app.SubtitleTrackCacheMu.Lock()
	defer app.SubtitleTrackCacheMu.Unlock()
	return app.SubtitleTrackCacheRemoving[dir] > 0
}

// Also stops copies in progress from being published (they may have read the old
// file). Deletion runs off the caller's goroutine because the scanner calls this
// holding its lock; until it is done copies are not served, since a source
// replaced with the same size and mtime would find its old copy.
func (app *Application) invalidateSubtitleTrackCache(kind mediaKind, fileID int64) {
	transcodeRoot := app.hlsTranscodeRoot()
	if strings.TrimSpace(transcodeRoot) == "" {
		return
	}
	dir := subtitleTrackCacheDir(transcodeRoot, kind, fileID)
	app.SubtitleTrackCacheMu.Lock()
	if app.SubtitleTrackCacheInvalidations == nil {
		app.SubtitleTrackCacheInvalidations = make(map[string]uint64)
	}
	app.SubtitleTrackCacheInvalidations[dir]++
	if app.SubtitleTrackCacheRemoving == nil {
		app.SubtitleTrackCacheRemoving = make(map[string]int)
	}
	app.SubtitleTrackCacheRemoving[dir]++
	app.SubtitleTrackCacheMu.Unlock()

	app.Wait.Go(func() {
		err := removeSubtitleTrackCacheDir(dir)
		if err != nil {
			app.Logger.Warn("could not remove cached subtitle tracks", "path", dir, "error", err)
		}
		app.SubtitleTrackCacheMu.Lock()
		app.SubtitleTrackCacheRemoving[dir]--
		if app.SubtitleTrackCacheRemoving[dir] == 0 {
			delete(app.SubtitleTrackCacheRemoving, dir)
		}
		app.SubtitleTrackCacheMu.Unlock()
	})
}

func (app *Application) removeSubtitleTrackCacheRoot(transcodeRoot string) {
	if strings.TrimSpace(transcodeRoot) == "" {
		return
	}
	app.advanceSubtitleTrackCacheGeneration()
	root := subtitleTrackCacheRoot(transcodeRoot)
	app.Wait.Go(func() {
		err := os.RemoveAll(root)
		if err != nil {
			app.Logger.Warn("could not remove the old subtitle track cache", "path", root, "error", err)
		}
	})
}

func (app *Application) runSubtitleTrackCacheSweeper(ctx context.Context) {
	ticker := time.NewTicker(subtitleTrackCacheSweepInterval)
	defer ticker.Stop()

	for {
		app.sweepSubtitleTrackCache(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (app *Application) sweepSubtitleTrackCache(now time.Time) {
	transcodeRoot := app.hlsTranscodeRoot()
	if strings.TrimSpace(transcodeRoot) == "" {
		return
	}
	root := subtitleTrackCacheRoot(transcodeRoot)
	var dirs []string
	removed := 0
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			missingRoot := errors.Is(err, fs.ErrNotExist) && path == root
			if missingRoot {
				return fs.SkipAll
			}
			return nil
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		age := now.Sub(info.ModTime())
		isCopy := strings.HasSuffix(path, subtitleTrackCacheExt)
		isTemp := strings.HasSuffix(path, subtitleTrackTempExt)
		expired := (isCopy && age > subtitleTrackCacheRetention) || (isTemp && age > subtitleTrackExtractTimeout)
		if expired {
			removeErr := os.Remove(path)
			if removeErr == nil {
				removed++
			}
		}
		return nil
	})
	if walkErr != nil {
		app.Logger.Warn("could not sweep the subtitle track cache", "path", root, "error", walkErr)
	}

	// Deepest first, so an emptied file directory lets its kind directory go too.
	slices.Reverse(dirs)
	for _, dir := range dirs {
		_ = os.Remove(dir)
	}
	if removed > 0 {
		app.Logger.Info("swept the subtitle track cache", "removed", removed)
	}
}
